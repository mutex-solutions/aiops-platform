// SPDX-License-Identifier: Apache-2.0

package core

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// A run whose effect the kernel dropped, as it had not come to it when the fiber of the opener began
// to leave, has nobody to close it. The gateway keeps neither it nor the texts in it.
func TestARunThatNobodyClosesIsForgottenWithItsFiber(t *testing.T) {
	var c *kernel.Context
	f := kerneltest.New(t).Plugin(kernel.Define(kernel.Plugin{ID: "test/opener", Apply: func(own *kernel.Context, _ any) error { c = own; return nil }}), nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	clk, _ := clockfake.New()
	g := &gateway{clk: clk, wake: make(chan struct{}, 1), open: map[*run]bool{}}
	r := &run{g: g, c: c}
	r.begin(time.Hour)
	held := func() int { g.mu.Lock(); defer g.mu.Unlock(); return len(g.open) }
	if held() != 1 {
		t.Fatal("the run is not held while it is open")
	}
	if err := errors.Join(f.Dispose(t.Context()), f.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	if !g.look(t.Context()) { // as watch does until there is no run
		t.Error("nobody looks after a run of no instance")
	}
	if cause, _ := r.ended(); held() != 0 || !errors.Is(cause, llm.ErrNoRun) {
		t.Errorf("the gateway holds %d runs once the opener has left, and the run ended with %v; want none, and ErrNoRun", held(), cause)
	}
}

// watch sleeps while there is no run, and one of no instance wakes it as any other does: on a site with
// no external harness nothing else would, and what such a run left would stay.
func TestARunOfNoInstanceIsLookedAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c, own *kernel.Context
		root := kerneltest.New(t)
		mount := func(id string, to **kernel.Context) *kernel.Fiber {
			f := root.Plugin(kernel.Define(kernel.Plugin{ID: id, Apply: func(at *kernel.Context, _ any) error { *to = at; return nil }}), nil)
			if err := f.Await(t.Context()); err != nil {
				t.Fatal(err)
			}
			return f
		}
		opener := mount("test/opener", &c)
		mount("test/gateway", &own)
		clk, _ := clockfake.New()
		g := &gateway{act: own, clk: clk, wake: make(chan struct{}, 1), open: map[*run]bool{}}
		go func() { _ = g.watch(t.Context()) }()
		synctest.Wait() // it sleeps
		(&run{g: g, c: c}).begin(time.Hour)
		if err := errors.Join(opener.Dispose(t.Context()), opener.Await(t.Context())); err != nil {
			t.Fatal(err)
		}
		for range 2 { // the look that began while the run was open, and the next
			synctest.Wait()
			clk.Advance(poll)
		}
		synctest.Wait()
		g.mu.Lock()
		defer g.mu.Unlock()
		if len(g.open) != 0 {
			t.Errorf("the gateway holds %d runs after the opener has left; want none", len(g.open))
		}
	})
}
