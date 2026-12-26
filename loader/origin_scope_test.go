// SPDX-License-Identifier: Apache-2.0

package loader

import (
	"errors"
	"sync"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// A row whose mounted context does not own the loader key refuses the origin scope:
// buildFrom returns a stand-in whose Apply reports the scope error and leaves the
// caller context unchanged (ADR-064 decision 3).
func TestOriginScopeRefusalBecomesStandIn(t *testing.T) {
	root, _ := bareKernel(t)
	pc := root.Context()
	tr := &tree{}
	p, cfg, mc, rebuild, reason := tr.buildFrom(t.Context(), pc, def.EntrySpec{ID: "r", Plugin: "missing", Origin: "acme/pack"})
	if cfg != nil || mc != pc || rebuild || reason != nil {
		t.Fatalf("buildFrom = cfg %v mc %v rebuild %v reason %v", cfg, mc, rebuild, reason)
	}
	err := p.Apply(nil, nil)
	if !errors.Is(err, kernel.ErrScope) {
		t.Fatalf("stand-in Apply = %v, want ErrScope", err)
	}
}

// A group with an origin whose fiber may not write the scope mounts no row: one would run with
// no origin, and so with the secrets of the plugin in place of those of the artifact.
func TestAGroupThatCannotWriteItsOriginFails(t *testing.T) {
	root, _ := bareKernel(t)
	p := (&tree{}).group(def.EntrySpec{ID: "@one", Plugin: def.GroupPlugin, Origin: "acme/pack"})
	f := root.Context().Plugin(kernel.Define(p), nil) // provides no loader key
	err := f.Await(t.Context())
	if state, _ := f.State(t.Context()); err == nil || state != kernel.Failed {
		t.Errorf("the group is %s (%v), want FAILED", state, err)
	}
}

// A listener of loader/patch-context may place a group on a context of its own fiber, as
// tenant-trees does with the group of a tenant's tree, where the loader can write no scope. The
// rows of such a group have the origin of the group all the same, beside the scope that the
// listener wrote, at each activation of the group (ADR-065 decisions 5 and 7).
func TestAGroupPlacedInATreeKeepsItsOrigin(t *testing.T) {
	key := kernel.NewKey[int]("t.tenants", 0)
	tenant := kernel.NewScope[string](key)
	var at *kernel.Context
	l := newListener("t/trees")
	l.patch = func(a def.PatchContextArgs, next kernel.Next[*kernel.Context]) (*kernel.Context, error) {
		c, err := next()
		if a.Entry.ID == "@one" {
			c = at
		}
		return c, err
	}
	trees := kernel.Define(kernel.Plugin{ID: "t/directory", Provides: []kernel.AnyKey{key}, Apply: func(c *kernel.Context, _ any) error {
		err := key.Provide(c, 0)
		if err == nil {
			at, err = tenant.With(c, "one")
		}
		return err
	}})
	var mu sync.Mutex
	got := map[string][2]string{}
	p := kernel.Define(kernel.Plugin{ID: "t/p", Apply: func(c *kernel.Context, _ any) error {
		id, _ := composition.RowOf(c)
		origin, _ := def.OriginScope.From(c)
		tree, _ := tenant.From(c)
		mu.Lock()
		defer mu.Unlock()
		got[id] = [2]string{origin, tree}
		return nil
	}})
	of := func(e def.EntrySpec, origin string) def.EntrySpec { e.Origin = origin; return e }
	x := newFx(t, fxOpt{plugins: plugins(p), pre: []kernel.Plugin{trees, l.plugin}, rows: []def.EntrySpec{of(group("acme/pack"), "acme/pack"), child("acme/pack", "a", p.ID)}})
	x.apply(create(of(group("@one"), "acme/pack")), create(def.EntrySpec{ID: "@one/a", Parent: "@one", Plugin: p.ID, Enabled: true, Roles: []string{"api"}}))
	x.want("@one", kernel.Active)
	x.want("@one/a", kernel.Active)
	want := map[string][2]string{"acme/pack:a": {"acme/pack", ""}, "@one/a": {"acme/pack", "one"}}
	mu.Lock()
	if !deepEqual(got, want) {
		t.Errorf("the rows have the scopes %v, want %v", got, want)
	}
	clear(got)
	mu.Unlock()
	x.apply(restart("@one"))
	x.want("@one/a", kernel.Active)
	mu.Lock()
	if got["@one/a"] != want["@one/a"] {
		t.Errorf("after a restart of the group its row has the scopes %v", got)
	}
	mu.Unlock()
	x.apply(remove("@one"))
	x.want("acme/pack:a", kernel.Active)
	if n := x.fibers(p.ID); n != 1 {
		t.Errorf("%d rows run once the group in the tree is removed, want 1", n)
	}
}
