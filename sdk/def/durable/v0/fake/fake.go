// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the durable and durablePurge keys. It keeps the
// registry of a leader for the rows that a test composes, with one reconciler per kind as
// an effect of the registrant's fiber, and no database: it refuses, dispatches and records
// a purge as the leader does (ADR-064 decision 9; ADR-042). The registry outlives an
// activation, so a second mount of the plugin stands for the next leader. Applied schema
// versions are settable by the test. It imports the standard library, sdk/kernel, its
// definition, and those of tenants and composition only.
package fake

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// siteTenant is the one tenant of a site, for which a row owns its namespaces.
const siteTenant = "default"

const active = "active" // the state of an external namespace that a purge waits for

// Row is a row of the composition and the kinds that its plugin declares.
type Row struct {
	ID, Plugin string
	Origin     string // the artifact whose group holds the row, "" for none
	Kinds      []durable.Kind
	External   []string // the external namespaces that its plugin declares
	Unmounted  bool     // disabled, or of a role that this process does not run
}

func (r Row) scope() string {
	if r.Origin != "" {
		return r.Origin
	}
	return r.Plugin
}

// Fake is the in-memory durable registry, with the log of the calls of Performed.
type Fake struct {
	calllog.Log

	turn sync.Mutex // one expansion or purge at a time

	mu       sync.Mutex // guards the rest
	versions map[string]int
	rows     []Row // committed
	mounted  []Row // now, a candidate's included
	records  map[string]map[durable.Kind]bool
	external map[outside]string // the state: "active", "purged", or "cleared by <who>"
	cur      *activation
}

// outside is one external namespace of a plugin, which stays the plugin's under an artifact.
type outside struct{ scope, tenant, name string }

type activation struct {
	f       *Fake
	act     *kernel.Context
	kinds   map[durable.Kind]durable.Reconciler // guarded by f.mu
	created map[durable.Kind]map[string]bool    // guarded by f.mu
}

// durableView and purgeView serve the methods of their own key alone (no side door).
type (
	durableView struct {
		a   *activation
		row string // of the consumer, "" for one that is no row
	}
	purgeView struct{ a *activation }
)

var (
	_ durable.Durable = durableView{}
	_ durable.Purge   = purgeView{}
)

// New returns the fake and the plugin that provides durable.Key and
// durable.PurgeKey. It takes no argument, so the generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{versions: map[string]int{}, records: map[string]map[durable.Kind]bool{}, external: map[outside]string{}}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/durable-fake",
		Provides: []kernel.AnyKey{durable.Key, durable.PurgeKey},
		Apply: func(c *kernel.Context, _ any) error {
			a := &activation{f: f, act: c, kinds: map[durable.Kind]durable.Reconciler{}, created: map[durable.Kind]map[string]bool{}}
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			if err := durable.Key.ProvideFor(c, func(caller *kernel.Context) durable.Durable {
				row, _ := composition.RowOf(caller)
				return durableView{a, row}
			}); err != nil {
				return err
			}
			return durable.PurgeKey.Provide(c, purgeView{a})
		},
	})
}

// Inventory returns nothing: the fake holds no registration of its own.
func (*Fake) Inventory() []string { return nil }

// SetVersion records version as the applied schema version of scope.
func (f *Fake) SetVersion(scope string, version int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.versions[scope] = version
}

// AppliedVersion returns the applied schema version of scope, 0 for none.
func (f *Fake) AppliedVersion(scope string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.versions[scope]
}

// Compose commits rows as the composition of the process, each mounted unless it says
// otherwise, and creates what they declare. What a row that is gone owned stays recorded.
func (f *Fake) Compose(ctx context.Context, rows ...Row) error { return f.follow(ctx, rows, rows) }

// Candidate mounts rows that are not committed, and creates what they declare.
func (f *Fake) Candidate(ctx context.Context, rows ...Row) error {
	f.mu.Lock()
	committed := f.rows
	f.mu.Unlock()
	return f.follow(ctx, committed, rows)
}

func (f *Fake) follow(ctx context.Context, committed, mounted []Row) error {
	f.turn.Lock()
	defer f.turn.Unlock()
	f.mu.Lock()
	f.rows = slices.Clone(committed)
	before := f.mounted
	f.mounted = slices.DeleteFunc(slices.Clone(mounted), func(r Row) bool { return r.Unmounted })
	for _, r := range f.mounted {
		if !slices.ContainsFunc(before, func(b Row) bool { return b.Plugin == r.Plugin }) {
			for _, name := range r.External {
				f.external[outside{r.Plugin, siteTenant, name}] = active
			}
		}
		for _, k := range r.Kinds {
			if f.records[r.scope()] == nil {
				f.records[r.scope()] = map[durable.Kind]bool{}
			}
			f.records[r.scope()][k] = true
		}
	}
	a := f.cur
	f.mu.Unlock()
	if a == nil {
		return nil
	}
	return a.create(ctx)
}

// create asks the reconcilers of now for what the mounted rows need and lack.
func (a *activation) create(ctx context.Context) error {
	ctx = tenantsfake.As(ctx, siteTenant)
	a.f.mu.Lock()
	rows, kinds := slices.Clone(a.f.mounted), maps.Clone(a.kinds)
	a.f.mu.Unlock()
	for _, r := range rows {
		for _, k := range r.Kinds {
			a.f.mu.Lock()
			done := a.created[k][r.scope()]
			a.f.mu.Unlock()
			if kinds[k] == nil || done {
				continue
			}
			if err := kinds[k](ctx, durable.OpCreate, r.scope()); err != nil {
				return fmt.Errorf("create %s: %w", k, err)
			}
			a.f.mu.Lock()
			if a.created[k] == nil {
				a.created[k] = map[string]bool{}
			}
			a.created[k][r.scope()] = true
			a.f.mu.Unlock()
		}
	}
	return nil
}

// Drive calls each reconciler of now once under ctx, to purge a scope that no plugin has. What
// it answers is its own matter.
func (f *Fake) Drive(ctx context.Context) error {
	f.mu.Lock()
	var kinds map[durable.Kind]durable.Reconciler
	if f.cur != nil {
		kinds = maps.Clone(f.cur.kinds)
	}
	f.mu.Unlock()
	for _, k := range slices.Sorted(maps.Keys(kinds)) {
		within, cancel := calllog.Entry(ctx)
		_ = kinds[k](within, durable.OpPurge, "aiops-test/no-such-plugin")
		cancel()
	}
	return nil
}

func (v durableView) Declare(c *kernel.Context, kind durable.Kind, r durable.Reconciler) error {
	a := v.a
	leave, ok := a.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if kind == "" || kind == durable.KindExternal {
		return fmt.Errorf("%w: kind %q has no reconciler", durable.ErrSpec, kind)
	}
	if r == nil {
		return fmt.Errorf("%w: nil reconciler for kind %s", durable.ErrSpec, kind)
	}
	return c.Effect("durable:"+string(kind), func() (kernel.Disposer, error) {
		a.f.mu.Lock()
		if _, exists := a.kinds[kind]; exists {
			a.f.mu.Unlock()
			return nil, fmt.Errorf("%w: %s", durable.ErrKindTaken, kind)
		}
		a.kinds[kind] = r
		delete(a.created, kind)
		a.f.mu.Unlock()
		leave := func() {
			a.f.mu.Lock()
			defer a.f.mu.Unlock()
			delete(a.kinds, kind)
		}
		if err := a.create(c.Std()); err != nil {
			leave()
			return nil, err
		}
		return func(context.Context) error { leave(); return nil }, nil
	})
}

// External returns the state of each external namespace that scope has on record for tenant:
// "active", "purged", or "cleared by <who>".
func (f *Fake) External(scope, tenant string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for ns, state := range f.external {
		if ns.scope == scope && ns.tenant == tenant {
			out[ns.name] = state
		}
	}
	return out
}

// Performed knows the caller by the id of its row. Of a row that no Compose named, any name
// is one that its plugin declares, and the id of the row is the scope.
func (v durableView) Performed(ctx context.Context, op durable.Operation, names ...string) error {
	f := v.a.f
	leave, ok := v.a.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	f.Add(ctx, "Performed")
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" || op != durable.OpCreate && op != durable.OpPurge {
		return fmt.Errorf("%w: Performed needs a tenant, and create or purge", durable.ErrSpec)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	scope := v.row
	if i := slices.IndexFunc(f.mounted, func(r Row) bool { return r.ID == v.row }); i >= 0 {
		scope = f.mounted[i].Plugin
		for _, name := range names {
			if !slices.Contains(f.mounted[i].External, name) {
				return fmt.Errorf("%w: %s declares no external namespace %q", durable.ErrSpec, scope, name)
			}
		}
	}
	for _, name := range names {
		ns := outside{scope, h.Tenant(), name}
		if _, held := f.external[ns]; op == durable.OpCreate {
			f.external[ns] = active
		} else if held {
			f.external[ns] = "purged"
		}
	}
	return nil
}

func (v purgeView) Cleared(ctx context.Context, scope, tenant, by string, names ...string) error {
	f := v.a.f
	leave, ok := v.a.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if scope == "" || tenant == "" || by == "" || len(names) == 0 {
		return fmt.Errorf("%w: Cleared needs a scope, a tenant, who cleared it and a name", durable.ErrSpec)
	}
	f.turn.Lock()
	defer f.turn.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.unused(scope); err != nil {
		return err
	}
	for _, name := range names {
		if _, held := f.external[outside{scope, tenant, name}]; !held {
			return fmt.Errorf("%w: external %q of %s", durable.ErrNotRecorded, name, scope)
		}
	}
	for _, name := range names {
		if ns := (outside{scope, tenant, name}); f.external[ns] == active {
			f.external[ns] = "cleared by " + by
		}
	}
	return nil
}

// unused refuses a scope that a row of the composition uses. f.mu is held.
func (f *Fake) unused(scope string) error {
	for _, r := range slices.Concat(f.rows, f.mounted) {
		if r.Plugin == scope || r.Origin == scope {
			return fmt.Errorf("%w: %s: row %s", durable.ErrInUse, scope, r.ID)
		}
	}
	return nil
}

func (v purgeView) Purge(ctx context.Context, scope, tenant string) ([]durable.Dropped, error) {
	a, f := v.a, v.a.f
	leave, ok := a.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	if scope == "" || tenant == "" {
		return nil, fmt.Errorf("%w: Purge needs a scope and a tenant", durable.ErrSpec)
	}
	f.turn.Lock()
	defer f.turn.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	kinds, used := maps.Clone(a.kinds), f.unused(scope)
	var held []durable.Kind
	if tenant == siteTenant {
		held = slices.Sorted(maps.Keys(f.records[scope]))
	}
	var waits []string
	for ns, state := range f.external {
		if ns.scope == scope && ns.tenant == tenant && state == active {
			waits = append(waits, ns.name)
		}
	}
	f.mu.Unlock()
	if used != nil {
		return nil, used
	}
	if len(waits) != 0 {
		slices.Sort(waits)
		return nil, fmt.Errorf("%w: external %v of %s", durable.ErrNoReconciler, waits, scope)
	}
	var dropped []durable.Dropped
	for _, k := range held {
		if kinds[k] == nil {
			return nil, fmt.Errorf("%w: kind %s of %s", durable.ErrNoReconciler, k, scope)
		}
		dropped = append(dropped, durable.Dropped{Kind: k, Name: scope})
	}
	var errs []error
	for _, k := range slices.Sorted(maps.Keys(kinds)) {
		errs = append(errs, kinds[k](tenantsfake.As(ctx, tenant), durable.OpPurge, scope))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if tenant == siteTenant {
		delete(f.records, scope)
	}
	for _, scopes := range a.created {
		delete(scopes, scope)
	}
	return dropped, nil
}
