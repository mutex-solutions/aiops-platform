// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the health definition: a probe is asked at each read,
// under a deadline and with its panic contained, it leaves with its fiber, and the handle of
// For is a no-op while no provider is ACTIVE (07-c4-plugin-sdk.md sections 3.3 and 8.2). Each
// case mounts a provider of its own.
package conformance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount makes a root for the provider under test, with what that provider needs.
type Mount func(t *testing.T) *Env

// Env is one root.
type Env struct {
	Root *kernel.Root
	// Provide mounts the provider, which is ACTIVE when it returns. A case mounts it once
	// more after it disposed it.
	Provide func(t *testing.T) *kernel.Fiber
}

type suiteCase struct {
	name string
	run  func(*testing.T, *Env)
}

// Run runs the suite on the provider that mount gives.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "health", "obligations", "guard")
	for _, half := range []struct {
		name  string
		cases []suiteCase
	}{
		{"obligations", []suiteCase{
			{"health.O1 a probe leaves with its fiber", fiberLeaves},
			{"health.O2 a handle binds to each provider and is a no-op before", handle},
			{"health.O3 a panicking probe reads failed, and no answer changes a state", answers},
			{"health.O4 a probe past the deadline reads failed and holds no other", deadline},
			{"health.O5 a reading names the row of its fiber", rows},
			{"health.O6 a malformed probe and a second one of a name are refused", refused},
		}},
		{"guard", []suiteCase{
			{"health.G1 after release the key and calls fail with ErrInactive", released},
			{"health.G2 no side door", sideDoor},
		}},
	} {
		rec.Run(t, half.name, func(t *testing.T) {
			for _, c := range half.cases {
				rec.Run(t, c.name, func(t *testing.T) { c.run(t, mount(t)) })
			}
		})
	}
}

// caller is one fiber that needs health.
type caller struct {
	fiber *kernel.Fiber
	c     *kernel.Context
	r     health.Registry
}

// caller mounts a caller in the row row, or in none for "".
func (env *Env) caller(t *testing.T, row string) caller {
	t.Helper()
	var a caller
	at := env.Root.Context()
	if row != "" {
		at = at.Intercept(composition.Key, composition.RowInfo{ID: row})
	}
	a.fiber = at.Plugin(deftest.Plugin("conformance/caller", []kernel.Dep{kernel.Need(health.Key)}, nil, nil, func(c *kernel.Context) error {
		a.c, a.r = c, health.Key.Of(c)
		return nil
	}), nil)
	deftest.Active(t, a.fiber)
	return a
}

func says(st health.Status, detail string) health.Probe {
	return func(context.Context) (health.Status, string) { return st, detail }
}

func (a caller) register(t *testing.T, name string, p health.Probe) {
	t.Helper()
	if err := a.r.Register(a.c, name, p); err != nil {
		t.Fatalf("Register of %q = %v", name, err)
	}
}

// reads fails unless Read returns the readings want, whose Detail may be a part of the
// detail that is read.
func (a caller) reads(t *testing.T, want ...health.Reading) {
	t.Helper()
	got, err := a.r.Read(t.Context())
	if err != nil || !slices.EqualFunc(got, want, func(g, w health.Reading) bool {
		return g.Row == w.Row && g.Name == w.Name && g.Status == w.Status && strings.Contains(g.Detail, w.Detail) && (w.Detail != "" || g.Detail == "")
	}) {
		t.Errorf("Read = %+v, %v; want %+v", got, err, want)
	}
	names := []string{}
	for _, r := range want {
		names = append(names, r.Name)
	}
	slices.Sort(names)
	if inv := a.r.Inventory(); !slices.Equal(inv, names) {
		t.Errorf("Inventory = %q; want %q", inv, names)
	}
}

func fiberLeaves(t *testing.T, env *Env) {
	env.Provide(t)
	a, b := env.caller(t, "a"), env.caller(t, "b")
	a.register(t, "store", says(health.OK, "a"))
	b.register(t, "store", says(health.Degraded, "b"))
	b.reads(t, health.Reading{Row: "a", Name: "store", Status: health.OK, Detail: "a"},
		health.Reading{Row: "b", Name: "store", Status: health.Degraded, Detail: "b"})
	if effects, err := a.fiber.Effects(t.Context()); err != nil || !slices.Contains(effects, health.Label("store")) {
		t.Errorf("the ledger of the caller holds %q, %v; want %q", effects, err, health.Label("store"))
	}
	deftest.Dispose(t, env.Root, a.fiber)
	b.reads(t, health.Reading{Row: "b", Name: "store", Status: health.Degraded, Detail: "b"})
	if err := b.r.Register(a.c, "late", says(health.OK, "")); !errors.Is(err, kernel.ErrInactiveEffect) {
		t.Errorf("Register for a fiber that left = %v; want ErrInactiveEffect", err)
	}
	b.reads(t, health.Reading{Row: "b", Name: "store", Status: health.Degraded, Detail: "b"})
}

func handle(t *testing.T, env *Env) {
	applied, asked := 0, atomic.Int64{}
	var h *health.Handle
	f := env.Root.Plugin(deftest.Plugin("conformance/handle", []kernel.Dep{kernel.Want(health.Key)}, nil, nil, func(c *kernel.Context) error {
		applied++
		h = health.For(c)
		h.Probe("early", func(context.Context) (health.Status, string) { asked.Add(1); return health.OK, "" })
		return nil
	}), nil)
	deftest.Active(t, f) // with no provider
	h.Probe("before", says(health.OK, ""))
	if n := asked.Load(); n != 0 {
		t.Errorf("with no provider the probe was asked %d times", n)
	}
	early, before := health.Reading{Name: "early", Status: health.OK}, health.Reading{Name: "before", Status: health.OK}
	want := []health.Reading{before, early}
	for i := range 2 {
		provider := env.Provide(t)
		if err := env.Root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			h.Probe("late", says(health.Failed, "since")) // bound at once
			want = append(want, health.Reading{Name: "late", Status: health.Failed, Detail: "since"})
		}
		env.caller(t, "").reads(t, want...)
		deftest.Dispose(t, env.Root, provider)
	}
	if st, err := f.State(t.Context()); st != kernel.Active || err != nil || applied != 1 {
		t.Errorf("the plugin is %s, %v and applied %d times; want ACTIVE and once", st, err, applied)
	}
	env.Provide(t)
	deftest.Dispose(t, env.Root, f)
	env.caller(t, "").reads(t)
}

func answers(t *testing.T, env *Env) {
	env.Provide(t)
	a := env.caller(t, "a")
	a.register(t, "bad", says(health.Failed, "no store"))
	a.register(t, "panics", func(context.Context) (health.Status, string) { panic("on purpose") })
	a.register(t, "unknown", says("green", ""))
	for range 2 { // the panic of the first read ends nothing
		a.reads(t, health.Reading{Row: "a", Name: "bad", Status: health.Failed, Detail: "no store"},
			health.Reading{Row: "a", Name: "panics", Status: health.Failed, Detail: "on purpose"},
			health.Reading{Row: "a", Name: "unknown", Status: health.Failed, Detail: "green"})
	}
	deftest.Active(t, a.fiber)
}

func deadline(t *testing.T, env *Env) {
	env.Provide(t)
	a := env.caller(t, "a")
	free, calls := make(chan struct{}), atomic.Int64{}
	free1 := sync.OnceFunc(func() { close(free) })
	defer free1()
	hangs := func(context.Context) (health.Status, string) { calls.Add(1); <-free; return health.OK, "" }
	a.register(t, "hangs", hangs)
	a.register(t, "hangs-too", hangs)
	a.register(t, "waits", func(ctx context.Context) (health.Status, string) {
		<-ctx.Done() // its context ends at the deadline
		return health.Failed, "gave up"
	})
	begin := time.Now()
	for range 2 {
		got, err := a.r.Read(t.Context())
		if err != nil || len(got) != 3 || slices.ContainsFunc(got, func(r health.Reading) bool { return r.Status != health.Failed || r.Detail == "" }) {
			t.Errorf("Read = %+v, %v; want three failed readings that say why", got, err)
		}
	}
	// The three are asked at once: a read takes one deadline, not three.
	if took := time.Since(begin); took < 2*health.Deadline || took > 5*health.Deadline {
		t.Errorf("two reads took %s; want about %s", took, 2*health.Deadline)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("the two probes that hang were called %d times; want once each, since a call that runs is shared", n)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := a.r.Read(ctx); !errors.Is(err, context.Canceled) || got != nil {
		t.Errorf("Read under an ended context = %+v, %v; want its error", got, err)
	}
	free1()
}

func rows(t *testing.T, env *Env) {
	env.Provide(t)
	a, none := env.caller(t, "g:a"), env.caller(t, "")
	a.register(t, "own", says(health.OK, ""))
	var inner *kernel.Context
	deftest.Active(t, a.c.Plugin(deftest.Plugin("conformance/inner", nil, nil, nil, func(c *kernel.Context) error { inner = c; return nil }), nil))
	if err := none.r.Register(inner, "inner", says(health.OK, "")); err != nil {
		t.Fatal(err)
	}
	none.register(t, "none", says(health.OK, ""))
	a.reads(t, health.Reading{Name: "none", Status: health.OK},
		health.Reading{Row: "g:a", Name: "inner", Status: health.OK}, health.Reading{Row: "g:a", Name: "own", Status: health.OK})
}

func refused(t *testing.T, env *Env) {
	env.Provide(t)
	a := env.caller(t, "a")
	a.register(t, "store", says(health.OK, ""))
	for _, name := range []string{"", "Store", "a b", "-a", strings.Repeat("a", 65), "store"} {
		if err := a.r.Register(a.c, name, says(health.OK, "")); !errors.Is(err, health.ErrProbe) {
			t.Errorf("Register of %q = %v; want ErrProbe", name, err)
		}
	}
	if err := a.r.Register(a.c, "nil", nil); !errors.Is(err, health.ErrProbe) {
		t.Errorf("Register of no probe = %v; want ErrProbe", err)
	}
	a.reads(t, health.Reading{Row: "a", Name: "store", Status: health.OK})
}

func released(t *testing.T, env *Env) {
	provider := env.Provide(t)
	a := env.caller(t, "a")
	a.register(t, "store", says(health.OK, ""))
	deftest.Dispose(t, env.Root, provider)
	if err := deftest.ReadError(func() { health.Key.Of(a.c) }); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("the key = %v, want ErrInactive", err)
	}
	if err := a.r.Register(a.c, "other", says(health.OK, "")); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Register = %v; want ErrInactive", err)
	}
	if got, err := a.r.Read(t.Context()); !errors.Is(err, kernel.ErrInactive) || got != nil {
		t.Errorf("Read = %v, %v; want ErrInactive", got, err)
	}
	if got := a.r.Inventory(); got != nil {
		t.Errorf("Inventory = %q, want nothing", got)
	}
}

func sideDoor(t *testing.T, env *Env) {
	env.Provide(t)
	if doors := deftest.SideDoors[health.Registry](env.caller(t, "").r); len(doors) > 0 {
		t.Fatalf("provided value methods outside the definition: %v", doors)
	}
}
