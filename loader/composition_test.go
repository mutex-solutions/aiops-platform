// SPDX-License-Identifier: Apache-2.0

package loader

import (
	"context"
	"slices"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Applying the loader batch precedes the verdict. Neither mounting a new
// listener nor replacing the old one changes the committed generation.
func TestCompositionFollowsCommitNotTheCandidateBatch(t *testing.T) {
	old := newProbe().plugin("t/old", nil)
	old.Hooks = []kernel.HookUse{def.EntryInit.Use(kernel.DefaultStage)}
	next := newProbe().plugin("t/next", nil)
	next.Hooks = []kernel.HookUse{def.PatchContext.Use(kernel.DefaultStage)}
	initial := row("slot", old.ID)
	initial.Origin = "acme/old"
	x := newFx(t, fxOpt{plugins: plugins(old, next), rows: []def.EntrySpec{initial}})
	commit := func(d byte, rows ...def.EntrySpec) {
		t.Helper()
		c := launch.Composition{Digest: launch.Digest{d}}
		for _, s := range rows {
			c.Rows = append(c.Rows, launch.Row{ID: s.ID, Plugin: s.Plugin, Parent: s.Parent, Origin: s.Origin, Enabled: s.Enabled, Roles: s.Roles})
		}
		x.cat.ComposeFn = func(context.Context) (launch.Composition, error) { return c, nil }
		if _, err := x.cat.Compose(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := x.cat.Commit(c); err != nil {
			t.Fatal(err)
		}
	}
	commit(1, initial)
	replacement := row("slot", next.ID)
	added := row("added", next.ID)
	x.apply(update(replacement), create(added))
	const scope = composition.ScopeProcess
	if m := x.rd.Mounted(scope); len(m) != 2 || m[0].Plugin != next.ID || m[0].State != kernel.Active {
		t.Fatalf("mounted candidate: %+v", m)
	}
	g, ok := x.rd.Committed(scope)
	if !ok || len(g.Rows) != 1 || g.Rows[0].Plugin != old.ID || g.Rows[0].Origin != initial.Origin || g.Rows[0].Fiber != 0 || g.Rows[0].State != kernel.Pending {
		t.Fatalf("committed slot must not borrow the candidate's identity or fiber: %+v", g.Rows)
	}
	if len(x.rd.Declaring(scope, def.EntryInit.Name())) != 1 || len(x.rd.Declaring(scope, def.PatchContext.Name())) != 0 {
		t.Fatal("candidate changed the committed listeners")
	}
	x.apply(remove("added"), update(initial))
	commit(1, initial)
	if g, _ := x.rd.Committed(scope); len(g.Rows) != 1 || g.Rows[0].State != kernel.Active || g.Rows[0].Plugin != old.ID {
		t.Fatalf("restored generation: %+v", g.Rows)
	}
	x.apply(update(replacement), create(added))
	commit(2, added, replacement)
	if g, _ := x.rd.Committed(scope); len(g.Rows) != 2 || g.Rows[0].ID != "added" || g.Rows[1].State != kernel.Active || len(x.rd.Declaring(scope, def.PatchContext.Name())) != 2 {
		t.Fatalf("committed candidate: %+v", g.Rows)
	}
	x.apply(remove("slot"), remove("added"))
	if g, _ := x.rd.Committed(scope); len(g.Rows) != 2 || len(x.rd.Mounted(scope)) != 0 {
		t.Fatal("early deletion before commit")
	}
	commit(3)
	if g, ok := x.rd.Committed(scope); !ok || len(g.Rows) != 0 {
		t.Fatalf("empty commit: %+v, %v", g, ok)
	}
}

// A row that is composed and not mounted is listed apart, with its origin, so a reader
// tells it from a removed row, which is in neither list (ADR-042 decision 3). A candidate
// that mounts a fiber under the id of one changes nothing before its commit.
func TestCommittedListsUnmounted(t *testing.T) {
	off, w := row("off", "t/a"), row("w", "t/a")
	off.Enabled, off.Origin, w.Roles = false, "acme/off", []string{"worker"}
	g := group("g")
	g.Enabled, g.Origin = false, "acme/pack"
	inner := group("g:in")
	inner.Parent = "g"
	x := newFx(t, fxOpt{plugins: plugins(newProbe().plugin("t/a", nil)),
		rows: []def.EntrySpec{row("on", "t/a"), off, g, inner, child("g:in", "c", "t/a"), w, row("gone", "t/a")}})
	x.cat.Current.Rows = slices.DeleteFunc(x.cat.Current.Rows, func(r launch.Row) bool { return r.ID == "gone" })
	check := func(when string) {
		t.Helper()
		gen, _ := x.rd.Committed(composition.ScopeProcess)
		if len(gen.Rows) != 1 || gen.Rows[0].ID != "on" {
			t.Errorf("%s: rows %+v, want on alone", when, gen.Rows)
		}
		want := []composition.Row{
			{ID: "off", Plugin: "t/a", Origin: "acme/off", State: kernel.Pending},
			{ID: "g", Plugin: def.GroupPlugin, Origin: "acme/pack", State: kernel.Pending},
			{ID: "g:in", Plugin: def.GroupPlugin, Parent: "g", Origin: "acme/pack", State: kernel.Pending},
			{ID: "g:in:c", Plugin: "t/a", Parent: "g:in", Origin: "acme/pack", State: kernel.Pending},
			{ID: "w", Plugin: "t/a", State: kernel.Pending, Elsewhere: true},
		}
		if !deepEqual(gen.Unmounted, want) {
			t.Errorf("%s: unmounted %+v\nwant %+v", when, gen.Unmounted, want)
		}
	}
	check("at boot")
	off.Enabled = true
	x.apply(update(off))
	if m := x.rd.Mounted(composition.ScopeProcess); !slices.ContainsFunc(m, func(r composition.Row) bool { return r.ID == "off" && r.Fiber != 0 }) {
		t.Fatalf("the candidate did not mount off: %+v", m)
	}
	check("under a candidate that enables off")
}

func TestMountedPendingRowInheritsTheArtifactOfItsGroup(t *testing.T) {
	g := group("g")
	g.Origin, g.Inject = "acme/pack", []string{"gate"}
	inner := group("g:inner")
	inner.Parent = "g"
	r := child("g:inner", "consumer", "t/user")
	r.Origin = "other/ignored"
	x := newFx(t, fxOpt{plugins: plugins(newProbe().plugin(r.Plugin, nil)), keys: map[string]kernel.AnyKey{"gate": kernel.NewKey[int]("gate", 0)}, rows: []def.EntrySpec{g, inner, r}})
	rows := x.rd.Mounted(composition.ScopeProcess)
	if len(rows) != 3 || rows[2].State != kernel.Pending || rows[2].Fiber != 0 {
		t.Fatalf("expected pending child with no fiber: %+v", rows)
	}
	for _, got := range rows {
		if got.Origin != "acme/pack" {
			t.Fatalf("row %s: no inherited origin acme/pack", got.ID)
		}
	}
}

func TestCompositionServesTheMountedRows(t *testing.T) {
	gate := kernel.NewKey[int]("gate", 0)
	p := newProbe()
	hooked := kernel.Define(kernel.Plugin{ID: "t/hooked",
		Hooks: []kernel.HookUse{def.EntryInit.Use(kernel.DefaultStage), def.PatchContext.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			return c.Effect("registered", func() (kernel.Disposer, error) { return func(context.Context) error { return nil }, nil })
		}})
	g := group("g")
	g.Inject = []string{"gate"}
	off, other, bad := row("off", "t/a"), row("w", "t/a"), row("bad", "t/missing")
	off.Enabled, other.Roles = false, []string{"worker"}
	x := newFx(t, fxOpt{plugins: plugins(hooked, p.plugin("t/a", nil)), keys: map[string]kernel.AnyKey{"gate": gate},
		rows: []def.EntrySpec{row("r", "t/hooked"), g, child("g", "k", "t/a"), off, other, bad}})

	gen, ok := x.rd.Committed(composition.ScopeProcess)
	if !ok || gen.Scope != composition.ScopeProcess {
		t.Fatalf("Committed = %+v, %v", gen, ok)
	}
	var ids []string
	state := map[string]kernel.State{}
	for _, r := range gen.Rows {
		ids = append(ids, r.ID)
		state[r.ID] = r.State
	}
	if !slices.Equal(ids, []string{"r", "g", "g:k", "bad"}) {
		t.Fatalf("rows %v: a row that is not mounted must not be listed", ids)
	}
	if state["r"] != kernel.Active || state["g"] != kernel.Pending || state["g:k"] != kernel.Pending || state["bad"] != kernel.Failed {
		t.Errorf("states %v", state)
	}
	r := gen.Rows[0]
	if r.Fiber == 0 || r.Fiber == gen.Rows[3].Fiber {
		t.Errorf("row r must carry its own fiber id: %d and %d", r.Fiber, gen.Rows[3].Fiber)
	}
	if r.Plugin != "t/hooked" || !slices.Equal(r.Hooks, []string{"loader/entry-init", "loader/patch-context"}) || !slices.Contains(r.Registrations, "registered") {
		t.Errorf("row r: %+v", r)
	}
	if k := gen.Rows[2]; k.Parent != "g" || len(k.Hooks) != 0 {
		t.Errorf("row g:k: %+v", k)
	}
	if got := x.rd.Declaring(composition.ScopeProcess, "loader/entry-init"); len(got) != 1 || got[0].ID != "r" {
		t.Errorf("Declaring = %v", got)
	}
	if got := x.rd.Declaring(composition.ScopeProcess, "nope"); len(got) != 0 {
		t.Errorf("Declaring(nope) = %v", got)
	}
	// What the reader returns is a copy, and the tenant scope has no generation at S1.
	gen.Rows[0].ID = "changed"
	if again, _ := x.rd.Committed(composition.ScopeProcess); again.Rows[0].ID != "r" {
		t.Error("the reader hands out its own rows")
	}
	if _, ok := x.rd.Committed(composition.ScopeTenant); ok {
		t.Error("tenant scope has a generation")
	}
	if got := x.rd.Declaring(composition.ScopeTenant, "loader/entry-init"); len(got) != 0 {
		t.Errorf("Declaring on the tenant scope = %v", got)
	}
}

// The generation shows the data of a group, which is for whoever reads it, and the config of no
// plugin.
func TestCommittedShowsTheDataOfAGroup(t *testing.T) {
	p := newProbe().plugin("t/child", nil)
	roles := row("child", p.ID).Roles
	x := newFx(t, fxOpt{plugins: plugins(p), rows: []def.EntrySpec{row("child", p.ID)}})
	c := launch.Composition{Digest: launch.Digest{1}, Rows: []launch.Row{
		{ID: "group", Plugin: def.GroupPlugin, Enabled: true, Roles: roles, Config: map[string]any{"harness": "x"}},
		{ID: "plain", Plugin: def.GroupPlugin, Enabled: true, Roles: roles, Config: []any{}},
		{ID: "child", Plugin: p.ID, Enabled: true, Roles: roles, Config: map[string]any{"token": "SECRET"}},
	}}
	x.cat.ComposeFn = func(context.Context) (launch.Composition, error) { return c, nil }
	if _, err := x.cat.Compose(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := x.cat.Commit(c); err != nil {
		t.Fatal(err)
	}
	g, _ := x.rd.Committed(composition.ScopeProcess)
	if len(g.Rows) != 3 || g.Rows[0].Config["harness"] != "x" || g.Rows[1].Config != nil || g.Rows[2].Config != nil {
		t.Errorf("the generation is %+v, want the data of the first row alone", g.Rows)
	}
}
