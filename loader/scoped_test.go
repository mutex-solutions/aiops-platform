// SPDX-License-Identifier: Apache-2.0

package loader

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func scoped(e def.EntrySpec) def.EntrySpec {
	e.Scoped = true
	return e
}

// A row with Scoped is recorded and gets no fiber, at the top of the tree and under a
// group, whose other children mount; no hook of the loader names it. Composition lists it
// among the rows that are not mounted, marked, where nothing else keeps it from running,
// with the hooks it declares (ADR-065 decision 5).
func TestScopedRowHasNoProcessFiber(t *testing.T) {
	pr, l := newProbe(), newListener("t/listener")
	p, q := pr.plugin("t/p", nil), pr.plugin("t/q", nil)
	p.Hooks = []kernel.HookUse{def.EntryInit.Use(kernel.DefaultStage)}
	off, other, held := scoped(row("off", p.ID)), scoped(row("other", p.ID)), group("h")
	off.Enabled, other.Roles, held.Enabled = false, []string{"worker"}, false
	x := newFx(t, fxOpt{plugins: plugins(p, q), pre: []kernel.Plugin{l.plugin}, rows: []def.EntrySpec{scoped(row("top", p.ID)), group("g"),
		scoped(child("g", "in", p.ID)), child("g", "at", q.ID), off, other, held, scoped(child("h", "in", p.ID))}})
	if n := x.fibers(p.ID); n != 0 || pr.count(p.ID) != 0 {
		t.Fatalf("%d fibers of a plugin whose rows are all scoped, %d applies", n, pr.count(p.ID))
	}
	x.want("g:at", kernel.Active)
	if got := l.initIDs(); !slices.Equal(got, []string{"g", "g:at"}) && !slices.Equal(got, []string{"g:at", "g"}) {
		t.Errorf("entry-init heard %q", got)
	}
	for id, m := range map[string]def.Mount{"top": def.Scoped, "g:in": def.Scoped, "off": def.Disabled, "other": def.OtherRole, "h:in": def.ParentUnmounted} {
		if e, ok := x.ld.Locate(id); !ok || e.Mount != m || e.State != "" || !e.Spec.Scoped {
			t.Errorf("Locate(%s) = %+v, %v; want %s and no state", id, e, ok, m)
		}
		if _, err := x.ld.Await(t.Context(), id); !errors.Is(err, def.ErrNotMounted) {
			t.Errorf("Await(%s) = %v, want ErrNotMounted", id, err)
		}
	}
	g, _ := x.rd.Committed(composition.ScopeProcess)
	marks := map[string]bool{}
	for _, r := range g.Unmounted {
		marks[r.ID] = r.Scoped
		if r.Plugin == p.ID && !slices.Equal(r.Hooks, []string{def.EntryInit.Name()}) {
			t.Errorf("row %s declares %q", r.ID, r.Hooks)
		}
	}
	if want := map[string]bool{"top": true, "g:in": true, "off": false, "other": false, "h": false, "h:in": false}; !deepEqual(marks, want) {
		t.Errorf("the unmounted rows and their marks: %v, want %v", marks, want)
	}
	if len(g.Rows) != 2 || len(x.rd.Mounted(composition.ScopeProcess)) != 2 || len(x.rd.Declaring(composition.ScopeProcess, def.EntryInit.Name())) != 0 {
		t.Errorf("a scoped row is listed among those that run: %+v", g.Rows)
	}
}

// A row that the admission disabled is marked, with its registries, its revision and the hooks that the
// launcher read in its manifest, and so is one under a group that it disabled; one that
// something else keeps from running too is not (ADR-066 decision 6).
func TestADeniedRowIsMarked(t *testing.T) {
	p := newProbe().plugin("t/p", nil)
	p.Hooks = []kernel.HookUse{def.EntryInit.Use(kernel.DefaultStage)}
	off := func(e def.EntrySpec) def.EntrySpec { e.Enabled = false; return e }
	x := newFx(t, fxOpt{plugins: plugins(p), rows: []def.EntrySpec{row("on", p.ID), off(row("gone", "t/gone")), off(row("unknown", "t/unknown")), off(group("g")), child("g", "in", p.ID),
		off(scoped(row("tree", p.ID))), off(row("off", p.ID)), off(group("h")), off(child("h", "in", p.ID))}})
	for i, r := range x.cat.Current.Rows {
		x.cat.Current.Rows[i].Denied = slices.Contains([]string{"gone", "unknown", "g", "tree", "h:in"}, r.ID)
		x.cat.Current.Rows[i].Registers, x.cat.Current.Rows[i].Revision = []string{"r"}, "2"
		if r.ID == "gone" {
			x.cat.Current.Rows[i].Hooks = []string{"a/gate"}
		}
	}
	x.cat.Current.Lost = []string{"pack:lost"} // of an artifact whose bundle did not compose
	g, _ := x.rd.Committed(composition.ScopeProcess)
	type mark struct {
		denied, scoped bool
		hooks          string
	}
	got := map[string]mark{}
	for _, r := range slices.Concat(g.Rows, g.Unmounted) {
		got[r.ID] = mark{r.Denied, r.Scoped, strings.Join(r.Hooks, " ")}
		if r.ID != "pack:lost" && (!slices.Equal(r.Registers, []string{"r"}) || r.Revision != "2") {
			t.Errorf("row %s contributes to %q, at revision %q", r.ID, r.Registers, r.Revision)
		}
	}
	init := def.EntryInit.Name()
	if want := map[string]mark{"on": {hooks: init}, "gone": {denied: true, hooks: "a/gate"}, "unknown": {denied: true}, "pack:lost": {denied: true}, "g": {denied: true}, "g:in": {denied: true, hooks: init},
		"tree": {true, true, init}, "off": {hooks: init}, "h": {}, "h:in": {hooks: init}}; !deepEqual(got, want) {
		t.Errorf("the marks of the rows:\n got %+v\nwant %+v", got, want)
	}
}

// A generation that changes the scope of a row, as a change of its plugin does, unmounts
// or mounts it; one that changes only the config of a scoped row does nothing here.
func TestARowGainsAndLosesItsScope(t *testing.T) {
	pr := newProbe()
	x := newFx(t, fxOpt{plugins: plugins(pr.plugin("t/p", nil)), rows: []def.EntrySpec{row("a", "t/p")}})
	x.want("a", kernel.Active)
	for _, step := range []struct {
		e      def.EntrySpec
		want   def.Outcome
		fibers int
	}{{scoped(row("a", "t/p")), def.Unmounted, 0}, {func() def.EntrySpec { e := scoped(row("a", "t/p")); e.Config = 1; return e }(), def.Unchanged, 0},
		{row("a", "t/p"), def.Created, 1}} {
		if res := x.apply(update(step.e)); res[0].Outcome != step.want || x.fibers("t/p") != step.fibers {
			t.Errorf("update to scoped=%v: %s with %d fibers, want %s and %d", step.e.Scoped, res[0].Outcome, x.fibers("t/p"), step.want, step.fibers)
		}
	}
	if res := x.apply(create(scoped(row("b", "t/p")))); res[0].Outcome != def.Recorded {
		t.Errorf("a new scoped row is %s", res[0].Outcome)
	}
}

// RowOf reads the nearest row: a row's own id at the top and under a group, in a fiber
// that the row mounts too; the id of the entry for a copy that a listener of
// loader/patch-context mounts elsewhere; and never what an intercept of the row says. A
// row is reached by an Unscoped dispatch all the same (ADR-065 decision 8).
func TestRowOfReadsTheNearestRow(t *testing.T) {
	var mu sync.Mutex
	got, hears := map[string]string{}, map[string]bool{}
	set := func(name string, c *kernel.Context) {
		mu.Lock()
		defer mu.Unlock()
		got[name], _ = composition.RowOf(c)
	}
	open := kernel.NewKey[int]("t.open", 0)
	p := kernel.Define(kernel.Plugin{ID: "t/p", Hooks: []kernel.HookUse{def.EntryInit.Use(kernel.DefaultStage)}, Apply: func(c *kernel.Context, cfg any) error {
		set(cfg.(string), c)
		c.Plugin(kernel.Define(kernel.Plugin{ID: "t/inner", Apply: func(c *kernel.Context, _ any) error {
			set(cfg.(string)+" inner", c.Extend())
			return nil
		}}), nil)
		def.EntryInit.On(c, kernel.DefaultStage, func(_ context.Context, a def.EntryInitArgs) (any, error) {
			mu.Lock()
			defer mu.Unlock()
			hears[cfg.(string)] = hears[cfg.(string)] || a.Entry.ID == "late"
			return nil, nil
		})
		return nil
	}})
	as := func(e def.EntrySpec, name string) def.EntrySpec { e.Config = name; return e }
	liar := as(row("honest", p.ID), "liar")
	liar.Intercept = map[string]any{"composition": map[string]any{"ID": "other"}}
	l := newListener("t/listener")
	l.patch = func(a def.PatchContextArgs, next kernel.Next[*kernel.Context]) (*kernel.Context, error) {
		c, err := next()
		if a.Entry.ID == "@one/top" {
			c = c.Isolate(open)
		}
		return c, err
	}
	x := newFx(t, fxOpt{plugins: plugins(p), pre: []kernel.Plugin{l.plugin}, keys: map[string]kernel.AnyKey{"composition": composition.Key},
		rows: []def.EntrySpec{as(row("top", p.ID), "top"), group("g"), as(child("g", "in", p.ID), "child"), liar, as(row("@one/top", p.ID), "copy")}})
	want := map[string]string{"top": "top", "top inner": "top", "child": "g:in", "child inner": "g:in", "liar": "honest", "liar inner": "honest",
		"copy": "@one/top", "copy inner": "@one/top"}
	mu.Lock()
	if !deepEqual(got, want) {
		t.Errorf("RowOf read %v, want %v", got, want)
	}
	mu.Unlock()
	x.apply(create(as(row("late", p.ID), "late")))
	mu.Lock()
	defer mu.Unlock()
	for _, name := range []string{"top", "child", "liar", "copy"} {
		if !hears[name] {
			t.Errorf("an Unscoped dispatch did not reach the row %s", name)
		}
	}
	if id, ok := composition.RowOf(x.root.Context()); ok {
		t.Errorf("the root is of row %q", id)
	}
}
