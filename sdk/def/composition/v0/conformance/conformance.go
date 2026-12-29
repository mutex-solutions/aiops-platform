// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the composition definition: what every
// provider of composition.Key and the fake must do (07-c4-plugin-sdk.md §8.2, T2
// "every provider and the fake behave the same"). The obligations half holds a
// provider to the methods of composition.Reader over a committed generation that the
// suite sets up. The guard half holds it to its release and its method set: after
// the provider's release the consumer it served is released, and a read of the key
// fails with kernel.ErrInactive; the provided value has no method outside the
// interface. composition.Reader has no error result, so a call on a Reader kept from
// before the release cannot return kernel.ErrInactive as 07-c4-plugin-sdk.md:518
// asks, and G1 proves only the read of the key; the rule waits for the definition's
// next minor. O5 checks Mounted beside Committed, and from suite revision 3 O6 checks the
// rows that are composed and not mounted and O7 the audience of the artifact rows, and from
// revision 4 O6 the mark of the rows of tenant scope with the artifacts that did not compose
// and O8 the id that a row reads, and from revision 5 O6 the mark of a row of another role. Each obligation has an id, the first word of its case's
// name. The package imports the standard library, sdk/kernel and definitions only.
package conformance

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Setup is the generation a provider is to hold as the committed one of the process
// scope: Rows in order, parents before children, each row mounted from
// Plugins[row.Plugin], or a group when its plugin is "core:group". A row carries ID,
// Plugin, Parent and the effective Origin of its top-level row. The row ids of Disabled
// are composed disabled, those of OtherRole for a role that the process does not run and
// those of Scoped at tenant scope, so neither they nor their children are mounted.
// Uncomposed are the installed artifacts whose bundle did not compose.
type Setup struct {
	Rows                        []composition.Row
	Disabled, OtherRole, Scoped []string
	Uncomposed                  []string
	Plugins                     map[string]kernel.Plugin
}

// Mount mounts a provider of composition.Key that holds s on a root of its own, and
// returns the root and the provider's fiber once the provider and every row are
// ACTIVE. The suite mounts its consumers on the root and releases the provider by
// disposing the fiber.
type Mount func(t *testing.T, s Setup) (*kernel.Root, *kernel.Fiber)

// The hooks the rows of the setup declare, owned by a key no row provides. A declaration
// is what Declaring reads; each row also listens on first, which O7 dispatches.
var (
	owner  = kernel.NewKey[int]("conformanceHooks", 0)
	first  = kernel.NewEvent[int]("conformance/first", kernel.OwnedBy(owner))
	second = kernel.NewEvent[int]("conformance/second", kernel.OwnedBy(owner))
)

// heard records the plugins that heard first, and the id that each activation of a plugin
// read, in its own context and in that of a fiber it mounted.
type heard struct {
	mu   sync.Mutex
	ids  []string
	rows map[string][2]string
}

func (h *heard) row(plugin string, at int, c *kernel.Context) {
	id, _ := composition.RowOf(c)
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.rows[plugin]
	r[at] = id
	h.rows[plugin] = r
}

// take returns what was recorded since the last take, sorted.
func (h *heard) take() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := h.ids
	h.ids = nil
	slices.Sort(ids)
	return ids
}

// setup is the generation of every case: a row, a group and a child of the group; and,
// between and after them, what is composed and not mounted: a disabled row, a row of
// another role, one of tenant scope and the children of a disabled group.
func setup(h *heard) Setup {
	p := plugin("conformance/p", h, first)
	q := plugin("conformance/q", h, first, second)
	return Setup{
		Rows: []composition.Row{
			{ID: "a", Plugin: p.ID},
			{ID: "off", Plugin: p.ID, Origin: "acme/off"},
			{ID: "g", Plugin: "core:group", Origin: "acme/pack"},
			{ID: "g:off", Plugin: p.ID, Parent: "g", Origin: "acme/pack"},
			{ID: "g:b", Plugin: q.ID, Parent: "g", Origin: "acme/pack"},
			{ID: "w", Plugin: q.ID},
			{ID: "h", Plugin: "core:group", Origin: "acme/held"},
			{ID: "h:c", Plugin: q.ID, Parent: "h", Origin: "acme/held"},
			{ID: "t", Plugin: q.ID, Origin: "acme/pack"},
			{ID: "h:t", Plugin: p.ID, Parent: "h", Origin: "acme/held"},
		},
		Disabled:   []string{"off", "g:off", "h"},
		OtherRole:  []string{"w"},
		Scoped:     []string{"t", "h:t"},
		Uncomposed: []string{"acme/gone"},
		Plugins:    map[string]kernel.Plugin{p.ID: p, q.ID: q},
	}
}

func plugin(id string, heard *heard, hooks ...*kernel.Event[int]) kernel.Plugin {
	p := kernel.Plugin{ID: id, Apply: func(c *kernel.Context, _ any) error {
		heard.row(id, 0, c)
		c.Plugin(kernel.Define(kernel.Plugin{ID: id + "-inner", Apply: func(c *kernel.Context, _ any) error {
			heard.row(id, 1, c)
			return nil
		}}), nil)
		first.On(c, kernel.DefaultStage, func(context.Context, int) (any, error) {
			heard.mu.Lock()
			defer heard.mu.Unlock()
			heard.ids = append(heard.ids, id)
			return nil, nil
		})
		return nil
	}}
	for _, h := range hooks {
		p.Hooks = append(p.Hooks, h.Use(kernel.DefaultStage))
	}
	return kernel.Define(p)
}

// row is what Committed must say of a row of the setup, State and Hooks included.
type row struct {
	ID, Plugin, Parent string
	Hooks              []string
}

var want = []row{
	{"a", "conformance/p", "", []string{first.Name()}},
	{"g", "core:group", "", nil},
	{"g:b", "conformance/q", "g", []string{first.Name(), second.Name()}},
}

// wantUnmounted is what Unmounted must say of the other rows of the setup.
var wantUnmounted = []row{
	{"off", "conformance/p", "", []string{first.Name()}},
	{"g:off", "conformance/p", "g", []string{first.Name()}},
	{"w", "conformance/q", "", []string{first.Name(), second.Name()}},
	{"h", "core:group", "", nil},
	{"h:c", "conformance/q", "h", []string{first.Name(), second.Name()}},
	{"t", "conformance/q", "", []string{first.Name(), second.Name()}},
	{"h:t", "conformance/p", "h", []string{first.Name()}},
}

// Run runs the suite, each case on a provider of its own.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "composition", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "composition.O1 committed lists the rows in order, ACTIVE, with their hooks", func(t *testing.T) {
			rd := use(t, mount).rd
			g, ok := rd.Committed(composition.ScopeProcess)
			if !ok || g.Scope != composition.ScopeProcess {
				t.Fatalf("Committed(process) = %+v, %v", g, ok)
			}
			same(t, "Committed(process)", g.Rows, want)
			for _, r := range g.Rows {
				if r.State != kernel.Active {
					t.Errorf("row %s is %s, want ACTIVE", r.ID, r.State)
				}
			}
		})

		rec.Run(t, "composition.O2 declaring lists the rows that declare the hook", func(t *testing.T) {
			rd := use(t, mount).rd
			same(t, "Declaring(first)", rd.Declaring(composition.ScopeProcess, first.Name()), []row{want[0], want[2]})
			same(t, "Declaring(second)", rd.Declaring(composition.ScopeProcess, second.Name()), want[2:])
			same(t, "Declaring of a hook no row declares", rd.Declaring(composition.ScopeProcess, "conformance/none"), nil)
		})

		rec.Run(t, "composition.O3 the tenant scope has no generation", func(t *testing.T) {
			rd := use(t, mount).rd
			if g, ok := rd.Committed(composition.ScopeTenant); ok {
				t.Errorf("Committed(tenant) = %+v, true", g)
			}
			same(t, "Declaring in the tenant scope", rd.Declaring(composition.ScopeTenant, first.Name()), nil)
		})

		rec.Run(t, "composition.O4 what it returns is a copy the caller may keep", func(t *testing.T) {
			rd := use(t, mount).rd
			g, _ := rd.Committed(composition.ScopeProcess)
			d := rd.Declaring(composition.ScopeProcess, second.Name())
			m := rd.Mounted(composition.ScopeProcess)
			for _, rows := range [][]composition.Row{g.Rows, g.Unmounted, d, m} {
				for i := range rows {
					rows[i].ID, rows[i].Plugin = "changed", "changed"
					for j := range rows[i].Hooks {
						rows[i].Hooks[j] = "changed"
					}
				}
			}
			g.Uncomposed = append(g.Uncomposed[:0], "changed")
			again, _ := rd.Committed(composition.ScopeProcess)
			if !slices.Equal(again.Uncomposed, []string{"acme/gone"}) {
				t.Errorf("Uncomposed after the caller changed what it got = %q", again.Uncomposed)
			}
			same(t, "Committed after the caller changed what it got", again.Rows, want)
			same(t, "Unmounted after the caller changed what it got", again.Unmounted, wantUnmounted)
			same(t, "Declaring after the caller changed what it got", rd.Declaring(composition.ScopeProcess, second.Name()), want[2:])
			same(t, "Mounted after the caller changed what it got", rd.Mounted(composition.ScopeProcess), want)
		})

		rec.Run(t, "composition.O5 mounted lists the rows mounted now in order", func(t *testing.T) {
			rd := use(t, mount).rd
			mounted := rd.Mounted(composition.ScopeProcess)
			same(t, "Mounted(process)", mounted, want)
			committed, _ := rd.Committed(composition.ScopeProcess)
			for _, rows := range [][]composition.Row{mounted, committed.Rows} {
				if len(rows) != 3 || rows[0].Origin != "" || rows[1].Origin != "acme/pack" || rows[2].Origin != "acme/pack" {
					t.Errorf("expected only the group and child to carry the artifact origin: %+v", rows)
				}
			}
			if rows := rd.Mounted(composition.ScopeTenant); len(rows) != 0 {
				t.Errorf("Mounted(tenant) = %+v", rows)
			}
		})

		rec.Run(t, "composition.O6 unmounted lists the composed rows with no fiber, with their origin", func(t *testing.T) {
			g, _ := use(t, mount).rd.Committed(composition.ScopeProcess)
			same(t, "Unmounted", g.Unmounted, wantUnmounted)
			if !slices.Equal(g.Uncomposed, []string{"acme/gone"}) {
				t.Errorf("Uncomposed = %q, want the artifact whose bundle did not compose", g.Uncomposed)
			}
			origins := map[string]string{"off": "acme/off", "g:off": "acme/pack", "h": "acme/held", "h:c": "acme/held", "t": "acme/pack", "h:t": "acme/held"}
			for _, r := range g.Unmounted {
				if r.Origin != origins[r.ID] || r.Fiber != 0 || r.State != kernel.Pending {
					t.Errorf("row %s: origin %q, fiber %d, state %s; want origin %q, no fiber, PENDING", r.ID, r.Origin, r.Fiber, r.State, origins[r.ID])
				}
				if want := r.ID == "t"; r.Scoped != want {
					t.Errorf("row %s: Scoped %v; want it on the row alone that its scope keeps from a fiber", r.ID, r.Scoped)
				}
				if want := r.ID == "w"; r.Elsewhere != want {
					t.Errorf("row %s: Elsewhere %v; want it on the row alone that its role keeps from a fiber", r.ID, r.Elsewhere)
				}
			}
		})

		rec.Run(t, "composition.O7 artifacts reaches the rows with an origin and no other", func(t *testing.T) {
			u := use(t, mount)
			var d kernel.EventDispatcher[int]
			deftest.Active(t, u.root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/owner", Provides: []kernel.AnyKey{owner},
				Apply: func(c *kernel.Context, _ any) error { d = first.Bind(c); return owner.Provide(c, 1) }}), nil))
			for _, c := range []struct {
				name string
				aud  kernel.Audience
				want string
			}{{"Unscoped", kernel.Unscoped, "conformance/p"}, {"Artifacts", u.rd.Artifacts(), "conformance/q"}} {
				if err := d.Emit(t.Context(), c.aud, 1); err != nil {
					t.Fatal(err)
				}
				if got := u.heard.take(); !slices.Equal(got, []string{c.want}) {
					t.Errorf("a dispatch with %s reached %v, want %s alone", c.name, got, c.want)
				}
			}
		})
	})

	rec.Run(t, "ids", func(t *testing.T) {
		rec.Run(t, "composition.O8 a row reads its own id, in a fiber that it mounts too", func(t *testing.T) {
			u := use(t, mount)
			if err := u.root.Settle(t.Context()); err != nil {
				t.Fatal(err)
			}
			u.heard.mu.Lock()
			defer u.heard.mu.Unlock()
			for plugin, id := range map[string]string{"conformance/p": "a", "conformance/q": "g:b"} {
				if got := u.heard.rows[plugin]; got != [2]string{id, id} {
					t.Errorf("the row of %s reads %q, want %q in both", plugin, got, id)
				}
			}
			if id, ok := composition.RowOf(u.c); ok {
				t.Errorf("a context of no row reads %q", id)
			}
		})
	})

	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "composition.G1 after release the key fails with ErrInactive", func(t *testing.T) {
			u := use(t, mount)
			deftest.Dispose(t, u.root, u.provider)
			if err := deftest.ReadError(func() { composition.Key.Of(u.c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("a read of the key after release = %v, want ErrInactive", err)
			}
		})

		rec.Run(t, "composition.G2 no side door", func(t *testing.T) {
			if doors := deftest.SideDoors[composition.Reader](use(t, mount).rd); len(doors) > 0 {
				t.Errorf("the provided value has methods outside composition.Reader: %v", doors)
			}
		})
	})
}

// same wants rows to be want, by id, plugin, parent and hooks, in order.
func same(t *testing.T, what string, rows []composition.Row, want []row) {
	t.Helper()
	got := make([]row, len(rows))
	for i, r := range rows {
		got[i] = row{r.ID, r.Plugin, r.Parent, r.Hooks}
	}
	if !slices.EqualFunc(got, want, func(a, b row) bool {
		return a.ID == b.ID && a.Plugin == b.Plugin && a.Parent == b.Parent && slices.Equal(a.Hooks, b.Hooks)
	}) {
		t.Errorf("%s = %+v, want %+v", what, got, want)
	}
}

// user is a consumer of the composition key on a mounted provider.
type user struct {
	root     *kernel.Root
	provider *kernel.Fiber
	c        *kernel.Context
	rd       composition.Reader
	heard    *heard
}

func use(t *testing.T, mount Mount) *user {
	t.Helper()
	u := &user{heard: &heard{rows: map[string][2]string{}}}
	u.root, u.provider = mount(t, setup(u.heard))
	_, u.c, u.rd = deftest.Consume(t, u.root, composition.Key)
	return u
}
