// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the durable definition: what every provider of
// durable.Key and durable.PurgeKey and the fake must do (ADR-064 decision 9; ADR-042). It
// composes rows around the provider and holds it to what a registrant and the caller of a
// purge see: when a namespace is created, what a commit leaves, what refuses a purge, what
// a purge calls and names, and what the next leader finds. That a purge leaves every other
// namespace untouched is for the suite of each kind's provider. It imports the standard
// library, sdk/kernel, the definition and that of tenants only.
package conformance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Row is a row of the composition around the provider, and the kinds that the manifest of
// its plugin declares, of kv and blob alone.
type Row struct {
	ID, Plugin string
	Origin     string // the artifact whose group holds the row, "" for none
	Kinds      []durable.Kind
	Unmounted  bool // disabled, or of a role that this process does not run
}

// Site is a provider on a root of its own, ACTIVE, and the composition around it, empty at
// first. A row with the plugin id conformance/registrant provides kv and blob.
type Site struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	// Compose runs an operation that passes and commits rows, and returns once the
	// provider has followed it.
	Compose func(rows ...Row) error
	// Candidate mounts rows in place of those mounted now, as an operation that is not
	// judged yet does.
	Candidate func(rows ...Row) error
	// Successor mounts the next leader on the store of the provider, which has left.
	Successor func() *kernel.Fiber
}

// Mount makes a site.
type Mount func(t *testing.T) *Site

const (
	one  = "acme/one"
	pack = "acme/pack"
)

// call is one call of a reconciler.
type call struct {
	kind   durable.Kind
	op     durable.Operation
	scope  string
	tenant string
}

// Run runs the suite, each case on a provider of its own.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "durable", "obligations", "guard")
	row := Row{ID: "row", Plugin: one, Kinds: []durable.Kind{durable.KindKV}}
	held := []durable.Dropped{{Kind: durable.KindKV, Name: one}}
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "durable.O1 a purge calls the reconciler of each declared kind for that scope and tenant alone", func(t *testing.T) {
			u := use(t, mount)
			u.compose(row)
			u.declare(durable.KindKV)
			u.declare(durable.KindBlob)
			u.compose()
			u.calls()
			if got, err := u.p.Purge(t.Context(), one, "default"); err != nil || !slices.Equal(got, held) {
				t.Errorf("Purge = %v, %v; want %v, what the registry held", got, err, held)
			}
			u.want(call{durable.KindBlob, durable.OpPurge, one, "default"}, call{durable.KindKV, durable.OpPurge, one, "default"})
			// Of a scope that the registry does not hold, or holds no more.
			for _, scope := range []string{one, "acme/unknown"} {
				if got, err := u.p.Purge(t.Context(), scope, "default"); err != nil || len(got) != 0 {
					t.Errorf("Purge of %s with nothing recorded = %v, %v; want nothing", scope, got, err)
				}
			}
			for _, args := range [][2]string{{"", "default"}, {one, ""}} {
				if _, err := u.p.Purge(t.Context(), args[0], args[1]); !errors.Is(err, durable.ErrSpec) {
					t.Errorf("Purge(%q, %q) = %v, want ErrSpec", args[0], args[1], err)
				}
			}
		})

		rec.Run(t, "durable.O2 a kind has one reconciler, and a purge names a recorded kind with none and calls nothing", func(t *testing.T) {
			u := use(t, mount)
			u.compose(Row{ID: "row", Plugin: one, Kinds: []durable.Kind{durable.KindKV, durable.KindBlob}})
			u.declare(durable.KindKV)
			if err := u.d.Declare(u.registrant, durable.KindKV, func(context.Context, durable.Operation, string) error { return nil }); !errors.Is(err, durable.ErrKindTaken) {
				t.Errorf("second Declare = %v, want ErrKindTaken", err)
			}
			for what, err := range map[string]error{
				"a nil reconciler": u.d.Declare(u.registrant, durable.KindBlob, nil),
				"no kind":          u.d.Declare(u.registrant, "", func(context.Context, durable.Operation, string) error { return nil }),
			} {
				if !errors.Is(err, durable.ErrSpec) {
					t.Errorf("Declare of %s = %v, want ErrSpec", what, err)
				}
			}
			u.compose()
			u.calls()
			if _, err := u.p.Purge(t.Context(), one, "default"); !errors.Is(err, durable.ErrNoReconciler) || !strings.Contains(err.Error(), "blob") {
				t.Errorf("Purge with no reconciler of blob = %v, want ErrNoReconciler naming it", err)
			}
			u.want()
			u.declare(durable.KindBlob)
			if got, err := u.p.Purge(t.Context(), one, "default"); err != nil || len(got) != 2 {
				t.Errorf("Purge with both = %v, %v; want both kinds", got, err)
			}
		})

		rec.Run(t, "durable.O3 a registration leaves with the registrant's fiber", func(t *testing.T) {
			u := use(t, mount)
			u.compose(row)
			sub := u.site.Root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/registrant", Inject: []kernel.Dep{kernel.Need(durable.Key)},
				Apply: func(c *kernel.Context, _ any) error {
					return durable.Key.Of(c).Declare(c, durable.KindKV, func(context.Context, durable.Operation, string) error { return nil })
				}}), nil)
			deftest.Active(t, sub)
			deftest.Dispose(t, u.site.Root, sub)
			u.compose()
			if _, err := u.p.Purge(t.Context(), one, "default"); !errors.Is(err, durable.ErrNoReconciler) {
				t.Errorf("Purge after the registrant left = %v, want ErrNoReconciler", err)
			}
			u.declare(durable.KindKV) // the kind is free again
		})

		rec.Run(t, "durable.O4 a purge that fails keeps its records, and the same call finishes it", func(t *testing.T) {
			u := use(t, mount)
			u.compose(row)
			u.declare(durable.KindKV)
			u.compose()
			u.fail = errors.New("boom")
			if _, err := u.p.Purge(t.Context(), one, "default"); !errors.Is(err, u.fail) {
				t.Errorf("Purge = %v, want the reconciler's error", err)
			}
			u.fail = nil
			ended, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := u.p.Purge(ended, one, "default"); !errors.Is(err, context.Canceled) {
				t.Errorf("Purge with a context that ended = %v, want its error", err)
			}
			if got, err := u.p.Purge(t.Context(), one, "default"); err != nil || !slices.Equal(got, held) {
				t.Errorf("Purge again = %v, %v; want %v", got, err, held)
			}
		})

		rec.Run(t, "durable.O5 a scope with a row in the composition is refused", func(t *testing.T) {
			u := use(t, mount)
			u.declare(durable.KindKV)
			in := row
			in.Origin = pack
			off := row
			off.Unmounted = true
			refused := func(scope string) {
				t.Helper()
				if _, err := u.p.Purge(t.Context(), scope, "default"); !errors.Is(err, durable.ErrInUse) || !strings.Contains(err.Error(), "row") {
					t.Errorf("Purge of %s = %v, want ErrInUse naming the row", scope, err)
				}
			}
			u.compose(row)
			refused(one)
			u.compose(off)
			refused(one)
			u.compose(in) // its schema and its job kinds stay the plugin's
			refused(pack)
			refused(one)
			u.compose()
			if err := u.site.Candidate(row); err != nil {
				t.Fatal(err)
			}
			refused(one)
			u.compose()
			for _, c := range u.calls() {
				if c.op == durable.OpPurge {
					t.Errorf("a refused purge called %+v", c)
				}
			}
			if _, err := u.p.Purge(t.Context(), pack, "default"); err != nil {
				t.Errorf("Purge once no row is left = %v", err)
			}
		})

		rec.Run(t, "durable.O6 a namespace is created for a mounted row before its verdict, whichever comes first", func(t *testing.T) {
			u := use(t, mount)
			u.declare(durable.KindKV)
			if err := u.site.Candidate(row); err != nil {
				t.Fatal(err)
			}
			u.want(call{durable.KindKV, durable.OpCreate, one, "default"})
			u.compose(Row{ID: "row", Plugin: one, Origin: pack, Kinds: []durable.Kind{durable.KindBlob}})
			u.want()
			u.declare(durable.KindBlob)
			u.want(call{durable.KindBlob, durable.OpCreate, pack, "default"})
		})

		rec.Run(t, "durable.O7 a commit deletes nothing: disable keeps, remove keeps, purge drops", func(t *testing.T) {
			u := use(t, mount)
			u.declare(durable.KindKV)
			u.compose(row)
			off := row
			off.Unmounted = true
			u.compose(off)
			u.compose()
			u.want(call{durable.KindKV, durable.OpCreate, one, "default"})
			if got, err := u.p.Purge(t.Context(), one, "default"); err != nil || !slices.Equal(got, held) {
				t.Errorf("Purge = %v, %v; want %v", got, err, held)
			}
			u.want(call{durable.KindKV, durable.OpPurge, one, "default"})
			u.compose(row) // the plugin installed again owns a namespace again
			u.want(call{durable.KindKV, durable.OpCreate, one, "default"})
			u.compose()
			if got, err := u.p.Purge(t.Context(), one, "default"); err != nil || !slices.Equal(got, held) {
				t.Errorf("Purge after a second install = %v, %v; want %v", got, err, held)
			}
		})

		rec.Run(t, "durable.O8 the next leader knows what the last one recorded and creates what it left", func(t *testing.T) {
			u := use(t, mount)
			u.compose(row, Row{ID: "gone", Plugin: "acme/gone", Kinds: []durable.Kind{durable.KindBlob}})
			u.compose(row)
			deftest.Dispose(t, u.site.Root, u.site.Provider)
			u.site.Provider = u.site.Successor()
			for _, f := range u.fibers {
				deftest.Active(t, f) // the consumers mount again
			}
			if _, err := u.p.Purge(t.Context(), "acme/gone", "default"); !errors.Is(err, durable.ErrNoReconciler) || !strings.Contains(err.Error(), "blob") {
				t.Errorf("Purge of a scope of the last leader = %v, want ErrNoReconciler naming blob", err)
			}
			u.declare(durable.KindKV)
			u.want(call{durable.KindKV, durable.OpCreate, one, "default"})
		})
	})

	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "durable.G1 after release the keys and values fail with ErrInactive", func(t *testing.T) {
			u := use(t, mount)
			deftest.Dispose(t, u.site.Root, u.site.Provider)
			if err := deftest.ReadError(func() { durable.Key.Of(u.c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("durable.Key after release = %v, want ErrInactive", err)
			}
			if err := deftest.ReadError(func() { durable.PurgeKey.Of(u.c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("durablePurge.Key after release = %v, want ErrInactive", err)
			}
			if err := u.d.Declare(u.registrant, durable.KindKV, func(context.Context, durable.Operation, string) error { return nil }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Declare after release = %v, want ErrInactive", err)
			}
			if _, err := u.p.Purge(t.Context(), one, "default"); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Purge after release = %v, want ErrInactive", err)
			}
		})

		rec.Run(t, "durable.G2 no side door", func(t *testing.T) {
			u := use(t, mount)
			if doors := deftest.SideDoors[durable.Durable](u.d); len(doors) > 0 {
				t.Errorf("the provided durable value has methods outside durable.Durable: %v", doors)
			}
			if doors := deftest.SideDoors[durable.Purge](u.p); len(doors) > 0 {
				t.Errorf("the provided durablePurge value has methods outside durable.Purge: %v", doors)
			}
		})
	})
}

// user is the consumers of one site: a registrant of kv and blob, and a caller of a purge.
type user struct {
	t          *testing.T
	site       *Site
	c          *kernel.Context
	registrant *kernel.Context
	d          durable.Durable
	p          durable.Purge

	fibers []*kernel.Fiber

	mu   sync.Mutex
	made []call
	fail error // what the reconcilers answer
}

func use(t *testing.T, mount Mount) *user {
	t.Helper()
	u := &user{t: t, site: mount(t)}
	for _, p := range []kernel.Plugin{
		{ID: "conformance/registrant", Inject: []kernel.Dep{kernel.Need(durable.Key)},
			Apply: func(c *kernel.Context, _ any) error { u.registrant, u.d = c, durable.Key.Of(c); return nil }},
		{ID: "conformance/durable-consumer", Inject: []kernel.Dep{kernel.Need(durable.Key), kernel.Need(durable.PurgeKey)},
			Apply: func(c *kernel.Context, _ any) error { u.c, u.p = c, durable.PurgeKey.Of(c); return nil }},
	} {
		f := u.site.Root.Plugin(kernel.Define(p), nil)
		deftest.Active(t, f)
		u.fibers = append(u.fibers, f)
	}
	return u
}

func (u *user) compose(rows ...Row) {
	u.t.Helper()
	if err := u.site.Compose(rows...); err != nil {
		u.t.Fatal(err)
	}
}

// declare registers a reconciler of kind that keeps each call.
func (u *user) declare(kind durable.Kind) {
	u.t.Helper()
	if err := u.d.Declare(u.registrant, kind, func(ctx context.Context, op durable.Operation, scope string) error {
		h, _ := tenants.FromContext(ctx)
		u.mu.Lock()
		defer u.mu.Unlock()
		u.made = append(u.made, call{kind, op, scope, h.Tenant()})
		return u.fail
	}); err != nil {
		u.t.Fatalf("Declare %s = %v", kind, err)
	}
}

// calls returns the calls since it was asked last.
func (u *user) calls() []call {
	u.mu.Lock()
	defer u.mu.Unlock()
	made := u.made
	u.made = nil
	return made
}

// want compares the calls since they were asked for last, in the order of their kinds.
func (u *user) want(want ...call) {
	u.t.Helper()
	got := u.calls()
	slices.SortStableFunc(got, func(a, b call) int { return strings.Compare(string(a.kind), string(b.kind)) })
	if !slices.Equal(got, want) {
		u.t.Errorf("the reconcilers were called with %+v, want %+v", got, want)
	}
}
