// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the durable and durablePurge keys. It keeps the
// registry of a leader for the rows that a test composes, with one reconciler per kind as
// an effect of the registrant's fiber, and no database: it refuses, dispatches and records
// a purge as the leader does (ADR-064 decision 9; ADR-042). The registry outlives an
// activation, so a second mount of the plugin stands for the next leader. Applied schema
// versions are settable by the test. It imports the standard library, sdk/kernel, its
// definition and the fake of tenants only.
package fake

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// siteTenant is the one tenant of a site, for which a row owns its namespaces.
const siteTenant = "default"

// Row is a row of the composition and the kinds that its plugin declares.
type Row struct {
	ID, Plugin string
	Origin     string // the artifact whose group holds the row, "" for none
	Kinds      []durable.Kind
	Unmounted  bool // disabled, or of a role that this process does not run
}

func (r Row) scope() string {
	if r.Origin != "" {
		return r.Origin
	}
	return r.Plugin
}

// Fake is the in-memory durable registry.
type Fake struct {
	turn sync.Mutex // one expansion or purge at a time

	mu       sync.Mutex // guards the rest
	versions map[string]int
	rows     []Row // committed
	mounted  []Row // now, a candidate's included
	records  map[string]map[durable.Kind]bool
	cur      *activation
}

type activation struct {
	f       *Fake
	act     *kernel.Context
	kinds   map[durable.Kind]durable.Reconciler // guarded by f.mu
	created map[durable.Kind]map[string]bool    // guarded by f.mu
}

// durableView and purgeView serve the methods of their own key alone (no side door).
type (
	durableView struct{ a *activation }
	purgeView   struct{ a *activation }
)

var (
	_ durable.Durable = durableView{}
	_ durable.Purge   = purgeView{}
)

// New returns the fake and the plugin that provides durable.Key and
// durable.PurgeKey. It takes no argument, so the generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{versions: map[string]int{}, records: map[string]map[durable.Kind]bool{}}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/durable-fake",
		Provides: []kernel.AnyKey{durable.Key, durable.PurgeKey},
		Apply: func(c *kernel.Context, _ any) error {
			a := &activation{f: f, act: c, kinds: map[durable.Kind]durable.Reconciler{}, created: map[durable.Kind]map[string]bool{}}
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			if err := durable.Key.Provide(c, durableView{a}); err != nil {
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
	f.mounted = slices.DeleteFunc(slices.Clone(mounted), func(r Row) bool { return r.Unmounted })
	for _, r := range f.mounted {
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

func (v durableView) Declare(c *kernel.Context, kind durable.Kind, r durable.Reconciler) error {
	a := v.a
	leave, ok := a.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if kind == "" {
		return fmt.Errorf("%w: empty kind", durable.ErrSpec)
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
	rows, kinds := slices.Concat(f.rows, f.mounted), maps.Clone(a.kinds)
	var held []durable.Kind
	if tenant == siteTenant {
		held = slices.Sorted(maps.Keys(f.records[scope]))
	}
	f.mu.Unlock()
	for _, r := range rows {
		if r.Plugin == scope || r.Origin == scope {
			return nil, fmt.Errorf("%w: %s: row %s", durable.ErrInUse, scope, r.ID)
		}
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
