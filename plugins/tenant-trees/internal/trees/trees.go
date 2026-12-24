// SPDX-License-Identifier: Apache-2.0

// Package trees is what tenant-trees runs: the fibers that make the tree of a tenant and
// provide its bound keys (tree.go), the entries of the loader that are the copies in it
// (copies.go), and its part in the verdict of a reload operation (judge.go).
//
// The loader mounts and restarts each copy, so a copy has what any row has: its config commits
// in place, a retry and the durable leader reach it by its entry, and composition shows it. The
// entries of a tree are "@<tenant>/<row id>", under a group that no row can name.
package trees

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	lifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// pause is the least time between two passes that nothing waits for, and what a failed pass
// waits before the next.
const pause = time.Second

// Part is what a fiber of the row's own plugin value does in a tree.
type Part func(c *kernel.Context) error

// As returns the row's own plugin value, the same entry, with p for its Apply and needs in
// place of what the value has of the same keys.
type As func(p Part, needs ...kernel.Dep) kernel.Plugin

// Memory is what the activations of one row share.
type Memory struct {
	mu    sync.Mutex
	op    *operation
	hosts map[*kernel.Fiber]bool // the host fibers that were not yet seen DISPOSED
}

func (m *Memory) hold(f *kernel.Fiber) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hosts == nil {
		m.hosts = map[*kernel.Fiber]bool{}
	}
	m.hosts[f] = true
}

func (m *Memory) held() []*kernel.Fiber {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Collect(maps.Keys(m.hosts))
}

// row is one activation of the row.
type row struct {
	c      *kernel.Context
	m      *Memory
	as     As
	loader loader.Loader
	reload reload.Reload
	rows   composition.Reader
	cat    launch.Catalog
	dir    tenants.Tenants
	mint   tenants.Mint
	roots  tenants.Roots
	log    *slog.Logger
	passes metrics.Instrument

	busy chan struct{} // held by the one pass that runs
	wake chan struct{}

	mu    sync.Mutex
	trees map[string]*tree // by tenant; written by a pass alone
}

// Apply mounts the row. The trees follow, so that no other row waits for them.
func Apply(c *kernel.Context, m *Memory, as As) error {
	r := &row{c: c, m: m, as: as, loader: loader.Key.Of(c), reload: reload.Key.Of(c), rows: composition.Key.Of(c), cat: launch.CatalogKey.Of(c),
		dir: tenants.Key.Of(c), mint: tenants.MintKey.Of(c), roots: tenants.RootsKey.Of(c), log: kernel.LoggerKey.Of(c).For(c),
		passes: metrics.For(c).Counter("aiops_tenant_trees_pass_total", "The passes that bring the tree of every tenant to the composition.", "outcome"),
		busy:   make(chan struct{}, 1), wake: make(chan struct{}, 1), trees: map[string]*tree{}}
	r.resume()
	// The trees hang on the directory and not on this fiber. Their end is asked for here and
	// waited for by the first pass of the next activation: a copy that takes its time to leave
	// would make this fiber pass its deadline too.
	c.Defer("tenant trees", func(ctx context.Context) error {
		var errs []error
		for _, f := range m.held() {
			if err := f.Dispose(ctx); !errors.Is(err, kernel.ErrExpired) {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	})
	loader.PatchContext.On(c, kernel.DefaultStage, r.place)
	reload.Operation.On(c, kernel.DefaultStage, func(_ context.Context, op reload.Result) (any, error) { r.operation(op); return nil, nil })
	lifecycle.Listen(c, lifecycle.Create, r.step)
	if err := r.reload.Judge(c, "tenant-trees", r.judge); err != nil {
		return err
	}
	c.Go("tenant trees", r.run)
	return def.Key.Provide(c, view{r})
}

// run follows the directory and the composition: once at the start, and whenever something may
// have changed that no caller waits for.
func (r *row) run(ctx context.Context) error {
	said := ""
	for {
		err := r.alone(ctx, r.follow)
		if ctx.Err() != nil {
			return nil
		}
		again := (<-chan time.Time)(nil)
		if err != nil {
			again = time.After(pause)
			if err.Error() != said {
				r.log.Warn("a tree of a tenant is not as the composition has it and is tried again", "error", err)
			}
		}
		said = ""
		if err != nil {
			said = err.Error()
		}
		select {
		case <-again:
			continue
		case <-ctx.Done():
			return nil
		case <-r.wake:
		}
		select { // a caller that asks for a tenant with no tree starts one pass in a while
		case <-time.After(pause):
		case <-ctx.Done():
			return nil
		}
	}
}

func (r *row) poke() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// alone runs fn with no other pass beside it. ctx ends with the activation, whoever's it is.
func (r *row) alone(ctx context.Context, fn func(context.Context) error) error {
	select {
	case r.busy <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-r.busy }()
	return fn(ctx)
}

// TreeError is why the tree of one tenant is not what it is to be.
type TreeError struct {
	Tenant string
	Err    error
}

func (e *TreeError) Error() string { return fmt.Sprintf("the tree of tenant %q: %v", e.Tenant, e.Err) }
func (e *TreeError) Unwrap() error { return e.Err }

// follow is one pass: it brings every tree to what the directory and the entries of the loader
// say. Its error joins those of the tenants, each a *TreeError, and that of the directory.
func (r *row) follow(ctx context.Context) (err error) {
	defer func() { // of all tenants, also where the step of one asked for it
		if ctx.Err() == nil { // a pass that its caller ended says nothing of the trees
			r.passes.Record(r.c.Std(), 1, map[bool]string{true: "ok", false: "error"}[err == nil])
		}
	}()
	if err := r.clear(ctx); err != nil {
		return err
	}
	ids, err := r.dir.List(ctx)
	if err != nil { // the directory cannot say who is there: the trees that stand are followed
		err = fmt.Errorf("the tenants of the site: %w", err)
		ids = r.standing()
	}
	errs := []error{err}
	fail := func(tenant string, err error) {
		if err != nil {
			errs = append(errs, &TreeError{tenant, err})
		}
	}
	for _, id := range r.standing() {
		if !slices.Contains(ids, id) {
			fail(id, r.remove(ctx, id))
		}
	}
	if err == nil {
		errs = append(errs, r.sweep(ctx, ids))
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		fail(id, r.bring(ctx, id))
	}
	return errors.Join(errs...)
}

// clear waits until the trees of the activations before this one are gone.
func (r *row) clear(ctx context.Context) error {
	ours := map[*kernel.Fiber]bool{}
	r.mu.Lock()
	for _, t := range r.trees {
		ours[t.host] = true
	}
	r.mu.Unlock()
	for _, f := range r.m.held() {
		if ours[f] {
			continue
		}
		if err := r.end(ctx, f); err != nil {
			return fmt.Errorf("a tree that was mounted before has not left: %w", err)
		}
	}
	return nil
}

// end disposes the host fiber f and what it mounted, and waits for it.
func (r *row) end(ctx context.Context, f *kernel.Fiber) error {
	if err := f.Dispose(ctx); err != nil && !errors.Is(err, kernel.ErrExpired) {
		return err
	}
	_ = f.Await(ctx) // a startup error is not the question
	if st, err := f.State(ctx); st != kernel.Disposed && !errors.Is(err, kernel.ErrExpired) {
		return errors.Join(fmt.Errorf("its fiber is %s", st), err, ctx.Err())
	}
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	delete(r.m.hosts, f)
	return nil
}

func (r *row) standing() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Sorted(maps.Keys(r.trees))
}

func (r *row) tree(tenant string) *tree {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.trees[tenant]
}

// bring mounts the tree of a tenant that has none, and its copies.
func (r *row) bring(ctx context.Context, tenant string) error {
	t := r.tree(tenant)
	if t != nil && t.gone(ctx) { // with the activation of the directory: so does this row, soon
		return def.ErrNoTree
	}
	if t == nil {
		h, err := r.mint.Mint(tenant)
		if err != nil {
			return err
		}
		if t, err = r.plant(h); err != nil {
			return err
		}
		r.mu.Lock()
		r.trees[tenant] = t
		r.mu.Unlock()
	}
	if err := r.settled(ctx, t); err != nil {
		if ctx.Err() == nil { // the next pass plants another one
			err = errors.Join(err, r.remove(ctx, tenant))
		}
		return err
	}
	if err := r.copies(ctx, t); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	t.ready = true
	return nil
}

// remove takes the tree of a tenant away, its entries first.
func (r *row) remove(ctx context.Context, tenant string) error {
	t := r.tree(tenant)
	if t == nil {
		return nil
	}
	r.mu.Lock()
	t.ready = false
	r.mu.Unlock()
	if err := r.drop(ctx, tenant); err != nil {
		return err
	}
	if err := r.end(ctx, t.host); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.trees, tenant)
	return nil
}

// step is the row's step in the saga that makes a tenant: its tree. The copies in it are no
// part of the saga, which waits for no row of tenant scope (ADR-065 decision 11).
func (r *row) step(ctx context.Context, s lifecycle.Step) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if !r.track("tenant trees step", func(std context.Context) { // a job outlives this activation
		select {
		case <-std.Done():
			cancel()
		case <-ctx.Done():
		}
	}) {
		return kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	if s.Undo { // whatever the directory says of the tenant by now
		return r.alone(ctx, func(ctx context.Context) error { return r.remove(ctx, h.Tenant()) })
	}
	err := r.alone(ctx, r.follow)
	none := r.ensure(h)
	if none == nil {
		return nil // what is wrong with another tree is no matter of this tenant
	}
	return errors.Join(none, err)
}

// track runs fn on a goroutine of the row, and reports false where the row is unloading, which
// Context.Go panics with.
func (r *row) track(label string, fn func(std context.Context)) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	r.c.Go(label, func(std context.Context) error { fn(std); return nil })
	return true
}

// ensure reports whether the tree of h stands with its entries.
func (r *row) ensure(h tenants.Handle) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t := r.trees[h.Tenant()]; t == nil || !t.ready || t.realm == nil {
		return fmt.Errorf("%w: %q", def.ErrNoTree, h.Tenant())
	}
	return nil
}

// view is what tenantTrees serves.
type view struct{ r *row }

func (v view) Ensure(ctx context.Context) error {
	leave, ok := v.r.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return tenants.ErrNoTenant
	}
	err := v.r.ensure(h)
	if err != nil { // another process may have made the tenant
		v.r.poke()
	}
	return err
}

// place is the listener of loader/patch-context: the group of a tree is mounted from the realm
// of the tree's bound keys, and fails where there is none, so its rows never run outside it.
func (r *row) place(_ context.Context, a loader.PatchContextArgs, next kernel.Next[*kernel.Context]) (*kernel.Context, error) {
	at, err := next()
	if err != nil || a.Entry.Parent != "" || !strings.HasPrefix(a.Entry.ID, "@") {
		return at, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for tenant, t := range r.trees {
		if t.realm != nil && a.Entry.ID == groupOf(tenant, a.Entry.Origin) {
			return t.realm, nil
		}
	}
	return nil, fmt.Errorf("%w: the group %q is of none", def.ErrNoTree, a.Entry.ID)
}
