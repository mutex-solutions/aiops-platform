// SPDX-License-Identifier: Apache-2.0

package inventory_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	harnessesfake "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var cache = kernel.NewKey[int]("cache", 0)

// reader returns the value of pluginInventory.
func (s *site) reader(t *testing.T) plugininventory.Inventory {
	t.Helper()
	var inv plugininventory.Inventory
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(plugininventory.Key)},
		Apply: func(c *kernel.Context, _ any) error { inv = plugininventory.Key.Of(c); return nil }}))
	return inv
}

// row settles the site and inspects a row.
func (s *site) row(t *testing.T, inv plugininventory.Inventory, id string) plugininventory.Row {
	t.Helper()
	s.settle(t)
	r, err := inv.Inspect(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func idle(*kernel.Context, any) error { return nil }

func store(id string) kernel.Plugin {
	return kernel.Plugin{ID: id, Provides: []kernel.AnyKey{cache}, Apply: func(c *kernel.Context, _ any) error { return cache.Provide(c, 1) }}
}

func user(id string) kernel.Plugin {
	return kernel.Plugin{ID: id, Inject: []kernel.Dep{kernel.Need(cache)}, Apply: idle}
}

// A row that restarts in place keeps its fiber, and each activation counts, also the one from
// before the inventory listened. A row that is mounted again has another fiber and starts at
// one. The two stand for the epoch, which the kernel does not export.
func TestActivationsCountEachRestart(t *testing.T) {
	for name, before := range map[string]bool{"a row from before the inventory": true, "a row from after it": false} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.launch.Modules = []launch.CatalogEntry{{ID: "test/store", Provides: []string{"cache"}}, {ID: "test/user", Needs: []string{"cache"}}}
			if !before {
				s.provide(t)
			}
			provider := s.add(launch.Row{ID: "store", Plugin: "test/store"}, "", store("test/store"))
			s.add(launch.Row{ID: "user", Plugin: "test/user"}, "", user("test/user"))
			s.settle(t)
			if before {
				s.provide(t)
			}
			inv := s.reader(t)
			first := s.row(t, inv, "user")
			if first.State != kernel.Active || first.Activations != 1 || first.Fiber == 0 {
				t.Fatalf("row = %+v; want ACTIVE, once", first)
			}
			for want := uint64(2); want < 4; want++ {
				if err := provider.Update(t.Context(), nil); err != nil {
					t.Fatal(err)
				}
				if got := s.row(t, inv, "user"); got.Fiber != first.Fiber || got.Activations != want || got.State != kernel.Active {
					t.Errorf("after a restart of its provider the row = %+v; want fiber %d, activated %d times", got, first.Fiber, want)
				}
			}
			if err := provider.Dispose(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := s.row(t, inv, "user"); got.Activations != 3 || got.State != kernel.Pending || !slices.Equal(got.WaitsFor, []string{"cache"}) {
				t.Errorf("with no provider the row = %+v; want PENDING for cache, activated 3 times", got)
			}
		})
	}
}

// What a row waits for: its own inject beside the needs of its plugin, a key that only the
// realm of another row serves, its group, the durable leader, and a provider that does not
// admit it. A key of the launcher, the kernel or the loader is none.
func TestWhatARowWaitsFor(t *testing.T) {
	s := newSite(t)
	s.launch.Modules = []launch.CatalogEntry{{ID: "test/store", Provides: []string{"cache"}}, {ID: "test/idle", Needs: []string{"logger", "catalog", "composition", "loader"}},
		{ID: "test/user", Needs: []string{"cache", "registry"}}}
	absent := kernel.NewKey[int]("absent", 0)
	needs := func(k kernel.Key[int]) kernel.Plugin {
		return kernel.Plugin{ID: "test/idle", Inject: []kernel.Dep{kernel.Need(k)}, Apply: idle}
	}
	picky := kernel.NewKey[int]("picky", 0)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/picky", Provides: []kernel.AnyKey{picky}, Apply: func(c *kernel.Context, _ any) error {
		return picky.ProvideFor(c, func(*kernel.Context) int { return 1 }, kernel.Available(func(*kernel.Context) bool { return false }))
	}}))
	s.launch.Modules = append(s.launch.Modules, launch.CatalogEntry{ID: "test/picky", Provides: []string{"picky"}})

	s.add(launch.Row{ID: "g", Plugin: "core:group", Isolate: []string{"cache"}}, "", kernel.Plugin{ID: "core:group", Apply: idle})
	s.add(launch.Row{ID: "g:store", Plugin: "test/store", Parent: "g"}, "", store("test/store"))
	s.add(launch.Row{ID: "outside", Plugin: "test/user"}, "", needs(absent)) // needs cache of the root realm
	s.add(launch.Row{ID: "g:inside", Plugin: "test/user", Parent: "g"}, "", needs(absent))
	s.add(launch.Row{ID: "inject", Plugin: "test/idle", Inject: []string{"absent", "logger"}}, "", needs(absent))
	s.add(launch.Row{ID: "held", Plugin: "core:group", Inject: []string{"absent"}}, "", needs(absent))
	s.add(launch.Row{ID: "held:child", Plugin: "test/idle", Parent: "held"}, "", kernel.Plugin{})
	s.add(launch.Row{ID: "led", Plugin: "test/idle"}, "", needs(absent))
	s.add(launch.Row{ID: "p", Plugin: "test/picky"}, "", kernel.Plugin{ID: "test/picky-row", Apply: idle})
	s.add(launch.Row{ID: "refused", Plugin: "test/idle", Inject: []string{"picky"}}, "", needs(picky))
	s.provide(t)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/leader", Inject: []kernel.Dep{kernel.Need(launch.ModuleSchemasKey)},
		Apply: func(c *kernel.Context, _ any) error {
			return launch.ModuleSchemasKey.Of(c).Waits(map[string]string{"led": "its schema is ahead"})
		}}))
	inv := s.reader(t)
	for id, want := range map[string]struct {
		waits  []string
		reason string
	}{
		"outside":    {waits: []string{"cache"}},
		"g:inside":   {reason: "does not admit"}, // the realm of g serves cache to it
		"inject":     {waits: []string{"absent"}},
		"held":       {waits: []string{"absent"}},
		"held:child": {reason: "its group held is PENDING"},
		"led":        {reason: "its schema is ahead"},
		"refused":    {reason: "does not admit"},
	} {
		got := s.row(t, inv, id)
		if got.State != kernel.Pending || !slices.Equal(got.WaitsFor, want.waits) || !strings.Contains(got.Reason, want.reason) || want.reason == "" && got.Reason != "" {
			t.Errorf("row %s is %s, waits for %q, reason %q; want PENDING, %q, %q", id, got.State, got.WaitsFor, got.Reason, want.waits, want.reason)
		}
	}
}

// Health is no state: the row whose probe answers failed, or panics, stays ACTIVE with its
// one activation, and so does the row that depends on it.
func TestHealthUnloadsNobody(t *testing.T) {
	s := newSite(t)
	s.launch.Modules = []launch.CatalogEntry{{ID: "test/store", Provides: []string{"cache"}}, {ID: "test/user", Needs: []string{"cache"}}}
	s.provide(t)
	var status atomic.Value
	status.Store(health.OK)
	p := store("test/store")
	p.Inject = []kernel.Dep{kernel.Want(health.Key)}
	apply := p.Apply
	p.Apply = func(c *kernel.Context, cfg any) error {
		health.For(c).Probe("store", func(context.Context) (health.Status, string) {
			if st := status.Load().(health.Status); st != "" {
				return st, ""
			}
			panic("on purpose")
		})
		return apply(c, cfg)
	}
	s.add(launch.Row{ID: "store", Plugin: "test/store"}, "", p)
	s.add(launch.Row{ID: "user", Plugin: "test/user"}, "", user("test/user"))
	inv := s.reader(t)
	for _, c := range []struct{ answer, want health.Status }{{health.OK, health.OK}, {health.Degraded, health.Degraded}, {health.Failed, health.Failed}, {"", health.Failed}, {health.OK, health.OK}} {
		status.Store(c.answer)
		for id, want := range map[string]health.Status{"store": c.want, "user": ""} {
			if got := s.row(t, inv, id); got.Health != want || got.State != kernel.Active || got.Activations != 1 {
				t.Errorf("with the answer %q row %s = %+v; want health %q, ACTIVE, once", c.answer, id, got, want)
			}
		}
	}
}

// A malformed declaration on the handle fails the fiber at its Apply.
func TestARefusedProbeFailsItsFiber(t *testing.T) {
	s := newSite(t)
	s.provide(t)
	ok := func(context.Context) (health.Status, string) { return health.OK, "" }
	for name, declare := range map[string]func(*health.Handle){
		"a malformed name": func(h *health.Handle) { h.Probe("Bad Name", ok) },
		"no probe":         func(h *health.Handle) { h.Probe("store", nil) },
		"a second one":     func(h *health.Handle) { h.Probe("store", ok); h.Probe("store", ok) },
	} {
		f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/bad", Inject: []kernel.Dep{kernel.Want(health.Key)},
			Apply: func(c *kernel.Context, _ any) error { declare(health.For(c)); return nil }}), nil)
		if err := f.Await(t.Context()); !errors.Is(err, health.ErrProbe) {
			t.Errorf("%s: the fiber ended with %v; want ErrProbe", name, err)
		}
	}
}

// What a harness departs from is a fact of its row, for as long as its registry is there.
func TestTheDeparturesOfAHarness(t *testing.T) {
	s := newSite(t)
	s.launch.Modules = []launch.CatalogEntry{{ID: "test/harness", Needs: []string{"harnesses"}}}
	_, runs := harnessesfake.New()
	registry := s.root.Plugin(runs, nil)
	if err := registry.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	loop := harnessesfake.NewLoop()
	loop.Is.Departures = []harnesses.Departure{harnesses.AdvisorySteps, harnesses.NoModelSteps}
	s.add(launch.Row{ID: "own-loop", Plugin: "test/harness"}, "", kernel.Plugin{ID: "test/harness", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
		Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Of(c).Register(c, "own-loop", loop) }})
	s.provide(t)
	inv := s.reader(t)
	if got := s.row(t, inv, "own-loop"); !slices.Equal(got.Departures, []string{"advisory-steps", "no-model-steps"}) {
		t.Errorf("the row departs from %q", got.Departures)
	}
	if err := registry.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := s.row(t, inv, "own-loop"); len(got.Departures) != 0 {
		t.Errorf("with no registry the row departs from %q", got.Departures)
	}
}
