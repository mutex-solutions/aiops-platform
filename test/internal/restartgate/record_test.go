// SPDX-License-Identifier: Apache-2.0

package restartgate

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

var store = kernel.NewKey[int]("restartgate/store", 1)

// restart restarts the provider of a running kernel once, with a lease open on its consumer
// for held after the request, and returns the cycle that the kernel's own events make.
func restart(t *testing.T, held time.Duration) Cycle {
	t.Helper()
	root, err := kernel.New(kernel.Config{LoadDeadline: time.Second, DrainDeadline: time.Second, DisposeDeadline: time.Second,
		ArchiveLimit: 64, EventWindow: 256, ObserverQueue: 256, OwnerInbox: 64, TerminalLimit: 64})
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close(context.Background())
	var mu sync.Mutex
	var events []Event
	if _, err := root.Observe("ledger", func(_ context.Context, e kernel.LedgerEvent) error {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, Received(e, time.Now()))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var consumer *kernel.Context
	provider := root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops/kv-postgres", Provides: []kernel.AnyKey{store}, Apply: func(c *kernel.Context, _ any) error {
		c.Defer("pool", func(context.Context) error { time.Sleep(30 * time.Millisecond); return nil })
		return store.Provide(c, 1)
	}}), nil)
	// The load needs the store, and its child is mounted anew each time.
	load := root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/load", Inject: []kernel.Dep{kernel.Need(store)}, Apply: func(c *kernel.Context, _ any) error {
		consumer = c
		c.Defer("work", func(context.Context) error { return nil })
		c.When([]kernel.Dep{kernel.Need(store)}, func(w *kernel.Context) error {
			w.Defer("child", func(context.Context) error { return nil })
			return nil
		})
		return nil
	}}), nil)
	other := root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops/clock", Apply: func(*kernel.Context, any) error { return nil }}), nil)
	for _, f := range []*kernel.Fiber{provider, load, other} {
		if err := f.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)

	leave, ok := consumer.Enter()
	if !ok {
		t.Fatal("the load takes no lease")
	}
	var gave time.Time
	released := time.AfterFunc(held, func() {
		mu.Lock()
		gave = time.Now()
		mu.Unlock()
		leave()
	})
	defer released.Stop()
	c := Cycle{N: 1, PID: 1, Requested: time.Now(), Held: Held{Tx: true, Job: true, Lease: true, Route: true, Leases: 1}, Orphans: map[string]int{}}
	for _, kind := range Orphans {
		c.Orphans[kind] = 0
	}
	if _, err := root.Batch(t.Context(), kernel.UpdateOp(provider)); err != nil {
		t.Fatal(err)
	}
	settled := root.Settle(t.Context())
	if held < time.Second { // the drain deadline
		if settled != nil {
			t.Fatal(settled)
		}
		c.Settled = time.Since(c.Requested)
	}
	if err := root.AwaitObservers(t.Context()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	c.Fibers = Fibers(events, c.Requested)
	mu.Unlock()
	time.Sleep(held) // the lease that passed its deadline is given back before the kernel closes
	mu.Lock()
	defer mu.Unlock()
	for i := range c.Fibers {
		if c.Fibers[i].Plugin == "aiops-test/load" {
			c.Fibers[i].Held, c.Fibers[i].Released = 1, gave
		}
	}
	return c
}

// The record is read from the kernel itself: the unload waits for the lease, then the fibers
// go in the order of their dependencies, and all of them are back.
func TestFibersReadsARestartOfTheKernel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := restart(t, 200*time.Millisecond)
		at := func(m time.Time) time.Duration { return m.Sub(c.Requested) }
		got := map[string]Fiber{}
		for _, f := range c.Fibers {
			got[f.Plugin] = f
		}
		load, child, provider := got["aiops-test/load"], got["aiops-test/load/when"], got["aiops/kv-postgres"]
		if len(c.Fibers) != 3 || load.ID == 0 || child.ID == 0 || provider.ID == 0 {
			t.Fatalf("the record holds %+v, want the provider, the load and its child, and no other fiber", c.Fibers)
		}
		if at(load.Unloaded) != 200*time.Millisecond {
			t.Errorf("the load was unloaded %s after the request, and held a lease for 200ms", at(load.Unloaded))
		}
		if at(provider.Drained) != 200*time.Millisecond || at(provider.Unloaded) != 230*time.Millisecond {
			t.Errorf("the provider was drained after %s and unloaded after %s, want 200ms and 30ms more for its disposer", at(provider.Drained), at(provider.Unloaded))
		}
		for _, f := range c.Fibers {
			if f.Active.Before(provider.Unloaded) || f.Leaked || f.Unloading.IsZero() || f.Unloaded.IsZero() {
				t.Errorf("fiber %+v, want it unloaded and ACTIVE again after the provider", f)
			}
		}
		judge(t, c, map[int]bool{0: true, 1: true, 2: true, 5: true})
		for i := range c.Fibers { // the same record, had the load gone on with its lease
			if c.Fibers[i].Held != 0 {
				c.Fibers[i].Released = c.Fibers[i].Drained.Add(1)
			}
		}
		judge(t, c, map[int]bool{0: true, 2: true, 5: false})
	})
}

func TestFibersShowsAFiberThatLeaks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := restart(t, 3*time.Second)
		leaked := false
		for _, f := range c.Fibers {
			leaked = leaked || f.Leaked && f.Plugin == "aiops-test/load"
		}
		if !leaked {
			t.Errorf("the load held a lease past the drain deadline, and the record is %+v", c.Fibers)
		}
		judge(t, c, map[int]bool{0: true, 1: true, 2: false, 5: false})
	})
}

func judge(t *testing.T, c Cycle, want map[int]bool) {
	t.Helper()
	cfg := testConfig()
	cfg.Cycles, cfg.Drain = 1, time.Second
	for _, b := range Evaluate(cfg, []Cycle{c}, Resources{}) {
		if pass, judged := want[b.ID]; judged && b.Pass != pass {
			t.Errorf("bound %d: pass %t, want %t: %s", b.ID, b.Pass, pass, b.Observed)
		}
	}
}

// What the events can hold beside a clean restart.
func TestFibersOfOtherEvents(t *testing.T) {
	state := func(ms int, fiber uint64, from, to kernel.State) Event {
		return Event{Fiber: fiber, Plugin: map[uint64]string{1: "a", 2: "b", 3: "b/when", 4: "b/when", 5: "c", 6: "b/when", 7: "b/when"}[fiber], Kind: "state", From: from, State: to, At: at(ms)}
	}
	got := Fibers([]Event{
		state(5, 5, kernel.Active, kernel.Unloading), // before the request
		state(10, 1, kernel.Active, kernel.Unloading),
		{Fiber: 1, Plugin: "a", Kind: "dispose-effect", Label: "pool", At: at(12)},
		{Fiber: 1, Plugin: "a", Kind: "dispose-effect", Label: "conn", At: at(15)},
		state(20, 1, kernel.Unloading, kernel.Pending),
		{Fiber: 1, Plugin: "a", Kind: "deadline", Label: "check", At: at(25)}, // no leak
		state(30, 1, kernel.Loading, kernel.Active),
		state(40, 1, kernel.Active, kernel.Unloading), // it failed right away and unloads once more
		state(50, 1, kernel.Unloading, kernel.Failed),
		state(55, 6, kernel.Pending, kernel.Unloading), // a child that waits for a key, and its successor does
		state(56, 6, kernel.Unloading, kernel.Disposed),
		state(60, 3, kernel.Active, kernel.Unloading),
		{Fiber: 3, Plugin: "b/when", Kind: "deadline", Label: "dispose", At: at(65)},
		state(70, 3, kernel.Unloading, kernel.Disposed),
		state(75, 7, "", kernel.Pending),
		state(80, 4, "", kernel.Pending),
		state(90, 4, kernel.Loading, kernel.Active),
		state(95, 5, kernel.Loading, kernel.Active),
	}, at(10))
	want := []Fiber{{ID: 1, Plugin: "a", Unloading: at(10), Drained: at(12), Unloaded: at(20)}, {ID: 3, Plugin: "b/when", Unloading: at(60), Unloaded: at(70), Active: at(90), Leaked: true}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}
