// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	echoersfake "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/test/remotewire/proxytest"
)

func TestMain(m *testing.M) { proxytest.Main(m, main) }

// world is a kernel on h with the recording dispatcher of echoers, the fiber of the proxy
// value of aiops-test/echo with the Timings tm mounted on it with cfg, and the dispatcher.
func world(t *testing.T, h *proxytest.Home, tm kernelside.Timings, cfg map[string]any) (*proxytest.Kernel, *kernel.Fiber, *echoersfake.Registry) {
	reg, rp := echoersfake.New()
	k := h.Kernel(t, rp)
	return k, k.Root.Plugin(proxytest.Value(t, manifest, tm), cfg), reg
}

// running is the home with the plugin process as the instance of aiops-test/echo and its
// line.
func running(t *testing.T) *proxytest.Home {
	h := proxytest.NewHome(t)
	h.Line(ID, h.Instance(ID, ""), proxytest.Attempt(1))
	return h
}

// call calls the echoer echo through the dispatcher, under a deadline of 5 s.
func call(t *testing.T, reg *echoersfake.Registry) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := reg.Echo(ctx, "echo", "x")
	if err != nil {
		t.Fatalf("Echo: %v", err)
	}
	return r
}

// until calls the echoer until its reply is want, for up to 10 s.
func until(t *testing.T, reg *echoersfake.Registry, want string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		got := call(t, reg)
		if got == want {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("after 10 s the reply is %q, want %q", got, want)
		}
	}
}

// Case 1 of the S2b part of ADR-034, its proxy half (the note of 2026-11-30 at ADR-063
// decision 30): a commit in place of the row that changes only note is handed to the
// running proxy, which forwards it whole, and a later call returns the new note, inside
// the bound of ADR-041 decision 16. The kernel runs no second Apply of the proxy, so it
// sends no second Activate, and the plugin process runs no second Apply of the plugin: the
// reply still counts one.
func TestACommitInPlaceReachesTheInstanceWithNoNewActivation(t *testing.T) {
	expectfail.Test(t, "the factory of plugins/remote is a stand-in, so no proxy value runs the remote echoer", func(t *testing.T) {
		k, f, reg := world(t, running(t), proxytest.Short, map[string]any{"note": "a", "tag": "t"})
		k.Want(f, kernel.Active)
		if got := call(t, reg); got != "a t 1 x" {
			t.Fatalf("the reply before the commit: %q, want %q", got, "a t 1 x")
		}
		if err := f.Commit(context.Background(), map[string]any{"note": "b", "tag": "t"}); err != nil {
			t.Fatal(err)
		}
		until(t, reg, "b t 1 x")
		if n := k.Loads(f); n != 1 || k.State(f) != kernel.Active {
			t.Errorf("the proxy loaded %d times and is %s after the commit, want once and ACTIVE", n, k.State(f))
		}
	})
}

// Case 8 of the S2b part of ADR-034: two commits in a row. The instance ends with the
// config of the second, and no call returns the first value once one returned the second.
func TestTwoCommitsInARowEndWithTheSecond(t *testing.T) {
	expectfail.Test(t, "the factory of plugins/remote is a stand-in, so no proxy value runs the remote echoer", func(t *testing.T) {
		k, f, reg := world(t, running(t), proxytest.Short, map[string]any{"note": "a", "tag": "t"})
		k.Want(f, kernel.Active)
		for _, note := range []string{"b", "c"} {
			if err := f.Commit(context.Background(), map[string]any{"note": note, "tag": "t"}); err != nil {
				t.Fatal(err)
			}
		}
		until(t, reg, "c t 1 x")
		for range 20 {
			if got := call(t, reg); got != "c t 1 x" {
				t.Fatalf("a call after the second value returned %q", got)
			}
		}
	})
}

// A remote that ignores Deactivate costs the disposer of the proxy its bound and no more
// (ADR-041 decision 17; ADR-063 decision 65): the plugin's disposer sleeps past the bound,
// so no Deactivated comes, and the proxy fiber is disposed once Timings.Deactivate, the
// smaller of it and half the dispose deadline of the kernel, has passed.
func TestADeafInstanceCostsTheDisposerItsBound(t *testing.T) {
	expectfail.Test(t, "the factory of plugins/remote is a stand-in, so no proxy value runs the remote echoer", func(t *testing.T) {
		k, f, _ := world(t, running(t), proxytest.Short, map[string]any{"hang": "3s"})
		k.Want(f, kernel.Active)
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := f.Dispose(ctx); err != nil {
			t.Fatal(err)
		}
		f.Await(ctx)
		took := time.Since(start)
		if st := k.State(f); st != kernel.Disposed || took < proxytest.Short.Deactivate || took > proxytest.Short.Deactivate+2*time.Second {
			t.Errorf("the proxy is %s after %v, want DISPOSED at its bound of %v", st, took, proxytest.Short.Deactivate)
		}
	})
}

// The cases of ADR-041 decision 37 that need the proxy, sidecars-static and
// sidecarsRecheck together, the last of lane E (s2b-report §3). sidecars-static runs its
// waits on the fake of clock, which each case advances once the row waits on it.

// pending waits until f has loaded n times and waits again, PENDING, on a timer of the
// clock.
func pending(t *testing.T, k *proxytest.Kernel, f *kernel.Fiber, n int) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); k.Loads(f) != n || k.State(f) != kernel.Pending || k.Clock.Pending() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("after 20 s the proxy loaded %d times and is %s with %d timers, want %d loads and PENDING on a timer: %s", k.Loads(f), k.State(f), k.Clock.Pending(), n, k.Snapshot(f).Error)
		}
	}
}

// After the report of an instance that did not answer, the row is ACTIVE again at the
// next offer once the instance answers, with no command: nothing listens at the address
// of the line when the proxy loads, so it reports the instance and is unloaded, PENDING;
// the instance then starts at that address, and 5 s on the clock later sidecars-static
// offers the line again and the proxy loads and is ACTIVE.
func TestAReportedInstanceIsActiveAgainAtTheNextOffer(t *testing.T) {
	expectfail.Test(t, "the factory of plugins/remote is a stand-in, so no proxy value runs the remote echoer", func(t *testing.T) {
		h := proxytest.NewHome(t)
		h.Pair(ID)
		addr := proxytest.Port(t)
		h.Line(ID, addr, proxytest.Attempt(1))
		k, f, _ := world(t, h, proxytest.Short, nil)
		pending(t, k, f, 1)
		h.Instance(ID, addr)
		k.Clock.Advance(5 * time.Second)
		k.Want(f, kernel.Active)
		if n := k.Loads(f); n != 2 {
			t.Errorf("the proxy loaded %d times, want twice: at its mount and at the offer", n)
		}
	})
}

// An instance that stays absent costs at most one load a minute once the wait has grown,
// with one log line for each report: the offers come 5 s, 10 s, 20 s, 40 s and 60 s after
// each report, and then every 60 s, and the proxy loads once at each.
func TestAnAbsentInstanceCostsOneLoadAMinute(t *testing.T) {
	expectfail.Test(t, "the factory of plugins/remote is a stand-in, so no proxy value runs the remote echoer", func(t *testing.T) {
		h := proxytest.NewHome(t)
		h.Pair(ID)
		h.Line(ID, proxytest.Port(t), proxytest.Attempt(1))
		tm := proxytest.Short
		tm.Handshake = 500 * time.Millisecond // no dial is answered
		k, f, _ := world(t, h, tm, nil)
		pending(t, k, f, 1)
		for i, wait := range []time.Duration{5, 10, 20, 40, 60, 60} {
			k.Clock.Advance(wait*time.Second - time.Second)
			time.Sleep(200 * time.Millisecond)
			if n := k.Loads(f); n != i+1 {
				t.Fatalf("a second before the offer at %v the proxy has loaded %d times, want %d", wait*time.Second, n, i+1)
			}
			k.Clock.Advance(time.Second)
			pending(t, k, f, i+2)
		}
		if n := strings.Count(k.Logs(), "the handshake with a remote instance got no answer"); n != 7 {
			t.Errorf("%d log lines report the instance, want one for each of the 7 loads", n)
		}
	})
}

// A name with no line is admitted within one wait after its line is written (ADR-047
// decision 63, the side of the proxy): sidecars-static refuses the proxy, whose need of
// sidecars names its id (decision 64), while the table holds no line of it, and checks the
// name again 5 s later; the line written in that wait, the proxy is ACTIVE at that check.
func TestANameWithNoLineIsAdmittedWithinOneWaitOfItsLine(t *testing.T) {
	expectfail.Test(t, "the factory of plugins/remote is a stand-in, so no proxy value runs the remote echoer", func(t *testing.T) {
		h := proxytest.NewHome(t)
		h.Line("aiops-test/other", proxytest.Port(t), proxytest.Attempt(1))
		k, f, _ := world(t, h, proxytest.Short, nil)
		pending(t, k, f, 0)
		h.Line(ID, h.Instance(ID, ""), proxytest.Attempt(1))
		k.Clock.Advance(5 * time.Second)
		k.Want(f, kernel.Active)
	})
}
