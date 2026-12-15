// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"net"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	echoersfake "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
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
}

// Case 8 of the S2b part of ADR-034: two commits in a row. The instance ends with the
// config of the second, and no call returns the first value once one returned the second.
func TestTwoCommitsInARowEndWithTheSecond(t *testing.T) {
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
}

// configs counts the configs that the instance of id logged, one for each message that
// carried a config to it, an Activate or an UpdateConfig.
func configs(h *proxytest.Home, id string) int {
	return strings.Count(h.Log(id), "echo: a config of "+id+"\n")
}

// Case 4 of the S2b part of ADR-034: another row's commit. With two remote rows, a commit
// in place of the first sends the instance of the second no message: the instance of the
// first logs one more config, that of the update, and that of the second none, after a
// wait in which a message to it would have come.
func TestACommitOfOneRemoteRowSendsTheOtherInstanceNothing(t *testing.T) {
	const other = "aiops-test/echo-other"
	h := running(t)
	h.Line(other, h.Instance(other, "", IDVar+"="+other), proxytest.Attempt(1))
	k, f, reg := world(t, h, proxytest.Short, map[string]any{"note": "a", "tag": "t"})
	g := k.Root.Plugin(proxytest.Value(t, Manifest(other), proxytest.Short), map[string]any{"name": "other", "note": "o", "tag": "t"})
	k.Want(f, kernel.Active)
	k.Want(g, kernel.Active)
	n, m := configs(h, ID), configs(h, other)
	if err := f.Commit(context.Background(), map[string]any{"note": "b", "tag": "t"}); err != nil {
		t.Fatal(err)
	}
	until(t, reg, "b t 1 x")
	time.Sleep(time.Second)
	if n2, m2 := configs(h, ID), configs(h, other); n2 != n+1 || m2 != m {
		t.Errorf("after the commit of the first row its instance logged %d configs more and that of the second %d, want 1 and 0", n2-n, m2-m)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if r, err := reg.Echo(ctx, "other", "x"); err != nil || r != "o t 1 x" {
		t.Errorf("the second row answers %q, %v, want %q", r, err, "o t 1 x")
	}
}

// Case 5 of the S2b part of ADR-034: a commit that races an activation of the proxy.
// internal/config holds the first resolve of the activation of the proxy while the commit
// retains, as kernel test 3 of G13 holds it. Under Q1 (b) (ADR-034 decision 21) that
// activation resolves again, so the instance ends with the committed config by its
// Activate: a call returns the committed note, the proxy loaded once and the plugin
// applied once.
func TestACommitThatRacesAnActivationOfTheProxyReachesTheInstance(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	hold := kernel.Define(kernel.Plugin{ID: "aiops-test/hold", Hooks: []kernel.HookUse{kernel.InternalConfig.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			kernel.InternalConfig.On(c, kernel.DefaultStage, func(_ context.Context, raw any, next kernel.Next[any]) (any, error) {
				if m, ok := raw.(map[string]any); ok && m["note"] == "a" && first.CompareAndSwap(false, true) {
					close(entered)
					<-release
				}
				return next()
			})
			return nil
		}})
	reg, rp := echoersfake.New()
	k := running(t).Kernel(t, rp, hold)
	f := k.Root.Plugin(proxytest.Value(t, manifest, proxytest.Short), map[string]any{"note": "a", "tag": "t"})
	<-entered
	if err := f.Commit(context.Background(), map[string]any{"note": "b", "tag": "t"}); err != nil {
		t.Fatal(err)
	}
	close(release)
	k.Want(f, kernel.Active)
	until(t, reg, "b t 1 x")
	if n := k.Loads(f); n != 1 {
		t.Errorf("the proxy loaded %d times, want once", n)
	}
}

// Case 6 of the S2b part of ADR-034: a reload whose context ends after its batch. The
// commit is a CommitOp of a batch whose context ends once Batch returns, as that of an
// operation of reload may. Under Q1 (b) the hand-off is made before Batch returns and
// the proxy forwards it on the context of its own activation, so the instance receives
// the committed config.
func TestACommitWhoseContextEndsAfterItsBatchReachesTheInstance(t *testing.T) {
	k, f, reg := world(t, running(t), proxytest.Short, map[string]any{"note": "a", "tag": "t"})
	k.Want(f, kernel.Active)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := k.Root.Batch(ctx, kernel.CommitOp(f, map[string]any{"note": "b", "tag": "t"}))
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	until(t, reg, "b t 1 x")
}

// Case 7 of the S2b part of ADR-034: an instance that does not read its stream. The plugin
// process is stopped, so it reads nothing, and the proxy runs with a bound of
// UpdateConfig and a Pong longer than the case, so that its session outlives it. A commit
// in place of the row returns at once, with a note larger than the flow-control window of
// the stream, so that its update stays unsent. A plan of another row is then staged and
// applied while that update is still unsent, and the unload of the row, as plugin disable
// asks for it, ends the proxy inside the bound of its disposer (07:1196; ADR-041 decision
// 17).
func TestAnInstanceThatDoesNotReadItsStreamHoldsUpNothingElse(t *testing.T) {
	h := running(t)
	tm := proxytest.Short
	tm.UpdateConfig, tm.Pong = time.Minute, time.Minute
	k, f, _ := world(t, h, tm, map[string]any{"note": "a", "tag": "t"})
	k.Want(f, kernel.Active)
	h.Signal(ID, syscall.SIGSTOP)
	start := time.Now()
	if err := f.Commit(context.Background(), map[string]any{"note": strings.Repeat("n", 1<<20), "tag": "t"}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("the commit returned after %v, want at once", took)
	}
	other := k.Root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/other",
		Decode: func(raw any) (any, error) { return raw, nil }, Apply: func(*kernel.Context, any) error { return nil }}), "a")
	k.Want(other, kernel.Active)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := k.Root.Batch(ctx, kernel.UpdateOpWith(other, "b")); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); k.Loads(other) != 2 || k.State(other) != kernel.Active; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the plan of the other row did not apply: it loaded %d times and is %s", k.Loads(other), k.State(other))
		}
	}
	if st := k.State(f); st != kernel.Active || strings.Contains(k.Logs(), "was lost") {
		t.Fatalf("the proxy is %s, or lost its session, while its update was unsent", st)
	}
	start = time.Now()
	if err := f.Dispose(ctx); err != nil {
		t.Fatal(err)
	}
	f.Await(ctx)
	if took, st := time.Since(start), k.State(f); st != kernel.Disposed || took > tm.Deactivate+2*time.Second {
		t.Errorf("the proxy is %s after %v, want DISPOSED within the bound of its disposer, %v", st, took, tm.Deactivate)
	}
}

// A remote that ignores Deactivate costs the disposer of the proxy its bound and no more
// (ADR-041 decision 17; ADR-063 decision 65): the plugin's disposer sleeps past the bound,
// so no Deactivated comes, and the proxy fiber is disposed once Timings.Deactivate, the
// smaller of it and half the dispose deadline of the kernel, has passed.
func TestADeafInstanceCostsTheDisposerItsBound(t *testing.T) {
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
// offers the line again and the proxy loads and is ACTIVE. The address is held until the
// instance starts, so that no other process takes it while the case wants nothing there.
func TestAReportedInstanceIsActiveAgainAtTheNextOffer(t *testing.T) {
	h := proxytest.NewHome(t)
	h.Pair(ID)
	addr, free := proxytest.Absent(t)
	h.Line(ID, addr, proxytest.Attempt(1))
	k, f, _ := world(t, h, proxytest.Short, nil)
	pending(t, k, f, 1)
	free()
	h.Instance(ID, addr)
	k.Clock.Advance(5 * time.Second)
	k.Want(f, kernel.Active)
	if n := k.Loads(f); n != 2 {
		t.Errorf("the proxy loaded %d times, want twice: at its mount and at the offer", n)
	}
}

// An instance that stays absent costs at most one load a minute once the wait has grown,
// with one log line for each report: the offers come 5 s, 10 s, 20 s, 40 s and 60 s after
// each report, and then every 60 s, and the proxy loads once at each. The address of the
// line is held for the whole case, so that no other process takes it.
func TestAnAbsentInstanceCostsOneLoadAMinute(t *testing.T) {
	h := proxytest.NewHome(t)
	h.Pair(ID)
	addr, _ := proxytest.Absent(t)
	h.Line(ID, addr, proxytest.Attempt(1))
	tm := proxytest.Short
	tm.Handshake = 500 * time.Millisecond // no dial is answered
	k, f, _ := world(t, h, tm, nil)
	// The proxy reports either the unanswered dial or the line found on a
	// recheck if the last lookup ran past the handshake wait. Count one
	// report per load, not the separate provider notice for the first hold.
	checkReport := func(load int) {
		t.Helper()
		pending(t, k, f, load)
		n := 0
		for line := range strings.Lines(k.Logs()) {
			if strings.Contains(line, " reported to sidecars,") && strings.Contains(line, " plugin="+ID+" step=load ") {
				n++
			}
		}
		if n != load {
			t.Fatalf("%d log lines report the instance after %d loads, want one per load", n, load)
		}
	}
	checkReport(1)
	for i, wait := range []time.Duration{5, 10, 20, 40, 60, 60} {
		k.Clock.Advance(wait*time.Second - time.Second)
		time.Sleep(200 * time.Millisecond)
		if n := k.Loads(f); n != i+1 {
			t.Fatalf("a second before the offer at %v the proxy has loaded %d times, want %d", wait*time.Second, n, i+1)
		}
		k.Clock.Advance(time.Second)
		checkReport(i + 2)
	}
}

// A name with no line is admitted within one wait after its line is written (ADR-047
// decision 63, the side of the proxy): sidecars-static refuses the proxy, whose need of
// sidecars names its id (decision 64), while the table holds no line of it, and checks the
// name again 5 s later; the line written in that wait, the proxy is ACTIVE at that check.
func TestANameWithNoLineIsAdmittedWithinOneWaitOfItsLine(t *testing.T) {
	h := proxytest.NewHome(t)
	h.Line("aiops-test/other", proxytest.Port(t), proxytest.Attempt(1))
	k, f, _ := world(t, h, proxytest.Short, nil)
	pending(t, k, f, 0)
	h.Line(ID, h.Instance(ID, ""), proxytest.Attempt(1))
	k.Clock.Advance(5 * time.Second)
	k.Want(f, kernel.Active)
}

// fatal is a testing.TB whose Fatalf hands its text to the case and ends the goroutine
// that calls it.
type fatal struct {
	testing.TB
	text chan<- string
}

func (f fatal) Fatalf(format string, a ...any) { f.text <- fmt.Sprintf(format, a...); runtime.Goexit() }

// The readiness check of proxytest knows the plugin process: a listener of another
// process at the address of the instance, as one that took a port that Port gave back
// before the plugin process bound it, is not read as the plugin process, which cannot
// bind the address and ends, so Instance tries another port where it took one, and fails
// on an address given to it. The first port that Instance takes is the listener's,
// through the seam Ports of the home, and the instance listens on the next (s2b-report
// §4 (ae) 7).
func TestAListenerOfAnotherProcessIsNotTheInstance(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for c, err := l.Accept(); err == nil; c, err = l.Accept() {
			c.Close()
		}
	}()
	text := make(chan string, 1)
	h := proxytest.NewHome(fatal{t, text})
	h.Pair(ID)
	go func() { text <- "Instance returned " + h.Instance(ID, l.Addr().String()) }()
	if got, want := <-text, "does not listen on "+l.Addr().String(); !strings.Contains(got, want) {
		t.Errorf("%s with a listener of the test at the address, want a failure that says that the plugin process %s", got, want)
	}
	h = proxytest.NewHome(t)
	var took []string
	h.Ports = func(t testing.TB) string {
		a := l.Addr().String()
		if len(took) > 0 {
			a = proxytest.Port(t)
		}
		took = append(took, a)
		return a
	}
	if got := h.Instance(ID, ""); len(took) != 2 || got != took[1] {
		t.Errorf("Instance took the ports %q and returned %s; want the port of the listener of the test first, then another", took, got)
	}
}
