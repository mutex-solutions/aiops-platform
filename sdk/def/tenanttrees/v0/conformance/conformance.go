// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the tenanttrees definition: a row of tenant scope runs
// once in the tree of each active tenant that has it enabled, under the scope of that tenant,
// and what is of one tree is not seen from another (07-c4-plugin-sdk.md section 8.2; ADR-065
// decisions 4 and 5). Each case mounts a provider of its own.
package conformance

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The tenants of a Site: the first two are active, and others may be.
const (
	Acme      = "acme"
	Globex    = "globex"
	Suspended = "initech"
)

// Registry is the name of the registry that a case provides for its rows.
const Registry = "conformanceTreeRegistry"

// Row is a row of tenant scope of the committed composition.
type Row struct {
	ID        string
	Plugin    kernel.Plugin
	Registers []string // key names
	Off       []string // the tenants for which it is disabled
}

// Site is a provider under test, on a root that provides tenants, tenantMint, tenantRoots and
// composition, and what the rows are given to it by.
type Site struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
}

// Mount mounts a Site on a root of its own whose committed composition holds rows, and returns
// once each tree is mounted and what is in it has settled. A row may fail.
type Mount func(t *testing.T, rows []Row) *Site

// seen is what the rows of a case did, in no order.
type seen struct {
	mu  sync.Mutex
	all map[string]int
}

func (s *seen) add(what string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.all == nil {
		s.all = map[string]int{}
	}
	s.all[what]++
}

func (s *seen) take() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.all
	s.all = nil
	return out
}

// site is what each case reads its answers from.
type site struct {
	*Site
	trees tenanttrees.Trees
	c     *kernel.Context
}

func visit(t *testing.T, mount Mount, rows ...Row) site {
	t.Helper()
	s := mount(t, rows)
	_, c, trees := deftest.Consume(t, s.Root, tenanttrees.Key)
	_ = s.Root.Settle(t.Context()) // the copies start behind the provider; its error is that of a row, which a case may want
	return site{s, trees, c}
}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

// ours drops what a tenant of the provider's own did, such as the tenant default.
func ours(all map[string]int, prefix ...string) map[string]int {
	maps.DeleteFunc(all, func(what string, _ int) bool {
		return !slices.ContainsFunc(prefix, func(p string) bool { return len(what) >= len(p) && what[:len(p)] == p })
	})
	return all
}

// Run runs the suite on the provider that mount gives.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "tenanttrees", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "tenanttrees.O1 Ensure is nil for a tenant whose tree is mounted", func(t *testing.T) {
			s := visit(t, mount)
			for _, tenant := range []string{Acme, Globex} {
				if err := s.trees.Ensure(as(t, tenant)); err != nil {
					t.Errorf("Ensure as %s = %v", tenant, err)
				}
			}
			for _, tenant := range []string{Suspended, "nobody"} {
				if err := s.trees.Ensure(as(t, tenant)); !errors.Is(err, tenanttrees.ErrNoTree) {
					t.Errorf("Ensure as %s = %v, want ErrNoTree", tenant, err)
				}
			}
			if err := s.trees.Ensure(t.Context()); !errors.Is(err, tenants.ErrNoTenant) {
				t.Errorf("Ensure with no handle = %v, want ErrNoTenant", err)
			}
		})
		rec.Run(t, "tenanttrees.O2 a row runs once in each tree, under its tenant and its id", func(t *testing.T) {
			var ran seen
			s := visit(t, mount, Row{ID: "each", Plugin: deftest.Plugin("conformance/each", nil, nil, nil, func(c *kernel.Context) error {
				h, _ := tenants.Scope.From(c)
				row, _ := composition.RowOf(c)
				ran.add(h.Tenant() + " " + row)
				return nil
			})})
			if err := s.Root.Settle(t.Context()); err != nil { // a tree that is mounted says nothing of its copies
				t.Fatal(err)
			}
			if got, want := ours(ran.take(), Acme, Globex, Suspended, " "), map[string]int{"acme @acme/each": 1, "globex @globex/each": 1}; !maps.Equal(got, want) {
				t.Errorf("the row ran as %v, want %v", got, want)
			}
		})
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "tenanttrees.G1 a row that is off for a tenant is never called for it", func(t *testing.T) {
			disabled(t, mount)
		})
		rec.Run(t, "tenanttrees.G2 a lookup never falls through to the process", func(t *testing.T) {
			noFallThrough(t, mount)
		})
		rec.Run(t, "tenanttrees.G3 a hook for A is not seen in the tree of B", func(t *testing.T) {
			audience(t, mount)
		})
		rec.Run(t, "tenanttrees.G4 a call after release is ErrInactive, and there is no side door", func(t *testing.T) {
			s := visit(t, mount)
			if doors := deftest.SideDoors[tenanttrees.Trees](s.trees); len(doors) > 0 {
				t.Errorf("the provided value has methods outside its interface: %v", doors)
			}
			deftest.Dispose(t, s.Root, s.Provider)
			if err := s.trees.Ensure(as(t, Acme)); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Ensure after release = %v, want ErrInactive", err)
			}
			if err := deftest.ReadError(func() { _ = tenanttrees.Key.Of(s.c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("a read of the key after release = %v, want ErrInactive", err)
			}
		})
	})
}

// registry is an open key under which a case provides the function that files a contribution.
type registry func(c *kernel.Context, name, value string) error

func newRegistry() kernel.Key[registry] { return kernel.NewKey[registry](Registry, 0) }

// provide mounts the owner of a tenants.Table on the site, which the rows that need key wait for.
func provide(t *testing.T, s site, key kernel.Key[registry]) *tenants.Table[string] {
	t.Helper()
	var table *tenants.Table[string]
	deftest.Active(t, s.Root.Plugin(deftest.Plugin("conformance/registry", []kernel.Dep{kernel.Need(tenants.Key), kernel.Need(composition.Key)},
		[]kernel.AnyKey{key}, nil, func(c *kernel.Context) error {
			table = tenants.NewTable[string](c, key, tenants.Key.Of(c), composition.Key.Of(c))
			return key.Provide(c, func(c *kernel.Context, name, value string) error {
				return c.Effect(Registry+":"+name, func() (kernel.Disposer, error) { return table.Add(c, name, value) })
			})
		}), nil))
	_ = s.Root.Settle(t.Context()) // its error is that of a row, which a case may want
	return table
}

func disabled(t *testing.T, mount Mount) {
	var ran seen
	key := newRegistry()
	s := visit(t, mount, Row{ID: "each", Registers: []string{Registry}, Off: []string{Globex},
		Plugin: deftest.Plugin("conformance/each", []kernel.Dep{kernel.Need(key)}, nil, nil, func(c *kernel.Context) error {
			h, _ := tenants.Scope.From(c)
			ran.add(h.Tenant())
			return key.Of(c)(c, "page", "of "+h.Tenant())
		})})
	table := provide(t, s, key)
	if got := ours(ran.take(), Acme, Globex); !maps.Equal(got, map[string]int{Acme: 1}) {
		t.Errorf("the row ran for %v, want acme alone", got)
	}
	if e, err := table.Lookup(as(t, Acme), "page"); err != nil || e.Value != "of acme" {
		t.Errorf("Lookup as acme = %+v, %v", e, err)
	}
	if e, err := table.Lookup(as(t, Globex), "page"); !errors.Is(err, tenants.ErrDisabled) {
		t.Errorf("Lookup as globex, for which the row is off = %+v, %v; want ErrDisabled", e, err)
	}
}

func noFallThrough(t *testing.T, mount Mount) {
	key := newRegistry()
	s := visit(t, mount, Row{ID: "each", Registers: []string{Registry},
		Plugin: deftest.Plugin("conformance/each", []kernel.Dep{kernel.Need(key)}, nil, nil, func(c *kernel.Context) error {
			h, _ := tenants.Scope.From(c)
			if h.Tenant() == Globex {
				return errors.New("the client of globex has no address")
			}
			return key.Of(c)(c, "mail", "of "+h.Tenant())
		})})
	table := provide(t, s, key)
	deftest.Active(t, s.Root.Plugin(deftest.Plugin("conformance/shared", []kernel.Dep{kernel.Need(key)}, nil, nil, func(c *kernel.Context) error {
		return key.Of(c)(c, "mail", "of the process")
	}), nil))
	if e, err := table.Lookup(as(t, Acme), "mail"); err != nil || e.Value != "of acme" {
		t.Errorf("Lookup as acme = %+v, %v; want what is in its tree", e, err)
	}
	if e, err := table.Lookup(as(t, Globex), "mail"); !errors.Is(err, tenants.ErrNotMounted) {
		t.Errorf("Lookup as globex, whose copy failed = %+v, %v; want ErrNotMounted", e, err)
	}
}

func audience(t *testing.T, mount Mount) {
	owner := kernel.NewKey[int]("conformanceTreeGate", 0)
	hook := kernel.NewEvent[int]("conformance/tree-gate", kernel.OwnedBy(owner))
	var heard seen
	s := visit(t, mount, Row{ID: "listener", Plugin: deftest.Plugin("conformance/listener", nil, nil, []kernel.HookUse{hook.Use(kernel.DefaultStage)}, func(c *kernel.Context) error {
		h, _ := tenants.Scope.From(c)
		hook.On(c, kernel.DefaultStage, func(context.Context, int) (any, error) { heard.add(h.Tenant()); return nil, nil })
		return nil
	})})
	var d kernel.EventDispatcher[int]
	deftest.Active(t, s.Root.Plugin(deftest.Plugin("conformance/gate-owner", nil, []kernel.AnyKey{owner}, nil, func(c *kernel.Context) error {
		d = hook.Bind(c)
		return owner.Provide(c, 0)
	}), nil))
	_ = s.Root.Settle(t.Context()) // the listeners wait for the owner
	_, _, dir := deftest.Consume(t, s.Root, tenants.Key)
	for _, tenant := range []string{Acme, Globex} {
		to, err := dir.Audience(as(t, tenant))
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range to {
			if _, err := d.Serial(t.Context(), a, 0); err != nil {
				t.Fatal(err)
			}
		}
		if got := heard.take(); !maps.Equal(got, map[string]int{tenant: 1}) {
			t.Errorf("a dispatch for %s was heard in the trees of %v", tenant, got)
		}
	}
}
