// SPDX-License-Identifier: Apache-2.0

package guard_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/guard"
)

// desk is a dispatcher of echoers of one row, for one tenant: what it answers is the reply, or
// for a call that is not made the message itself.
type desk struct {
	g      *guard.Guard
	xs     map[string]*flaky
	tenant string
}

func (d desk) Echo(ctx context.Context, name, msg string) (out string, err error) {
	made := false
	err = d.g.Do(ctx, d.tenant, "test/flaky", held, func(ctx context.Context) error {
		made = true
		var err error
		out, err = d.xs[name].Echo(ctx, msg)
		return err
	}, "name", name)
	if !made && (errors.Is(err, guard.ErrBusy) || errors.Is(err, guard.ErrOpen)) {
		return msg, nil
	}
	return out, err
}

// held is the lease on a fiber that stays.
func held() (func(), bool) { return func() {}, true }

// flaky is an echoer of the test that fails until ok is set. It counts its calls,
// panics while boom is set, and with hold it says that it was entered and waits for
// hold to close before it answers.
type flaky struct {
	ok, boom      atomic.Bool
	heard         atomic.Int64
	entered, hold chan struct{}
}

func (f *flaky) Echo(_ context.Context, msg string) (string, error) {
	f.heard.Add(1)
	if f.boom.Load() {
		panic("boom")
	}
	if f.hold != nil {
		f.entered <- struct{}{}
		<-f.hold
	}
	if f.ok.Load() {
		return "flaky:" + msg, nil
	}
	return "", errors.New("down")
}

// logs is the log of a test, which any goroutine writes.
type logs struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// has reports whether one line of the log holds every part.
func (l *logs) has(parts ...string) bool {
	for line := range strings.SplitSeq(l.String(), "\n") {
		if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(line, p) }) {
			return true
		}
	}
	return false
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// limits reads cfg, whose defaults are those of example-dispatch.
func limits(cfg map[string]any) guard.Limits {
	count := func(name string, otherwise int) int {
		n, _ := cfg[name].(int64)
		return cmp.Or(int(n), otherwise)
	}
	wait := func(name string, otherwise time.Duration) time.Duration {
		s, _ := cfg[name].(string)
		d, _ := time.ParseDuration(s)
		return cmp.Or(d, otherwise)
	}
	return guard.Limits{Deadline: wait("deadline", 2*time.Second), InFlight: count("inFlight", 8), BreakAfter: count("breakAfter", 3), Rest: wait("rest", 5*time.Second)}
}

// world returns a desk whose guard has cfg, with an echoer for each name, and its log. The
// names are of one row, with extend or without: that the nodes of one activation are one row
// is the dispatcher's to say.
func world(t *testing.T, cfg map[string]any, extend bool, names ...string) (desk, map[string]*flaky, *logs) {
	t.Helper()
	out := &logs{}
	d := desk{xs: map[string]*flaky{}, g: guard.New(limits(cfg), time.Now, slog.New(slog.NewTextHandler(out, nil)).With("registry", "echoers"))}
	for _, n := range names {
		d.xs[n] = &flaky{}
	}
	return d, d.xs, out
}

// No caller is told that a breaker opened or closed, so the dispatcher says both in
// its log, with the registry and the name of the call (07-c4-plugin-sdk.md:1200,
// "the dispatcher falls back and the timeline says so"; the failure matrix reads the
// word breaker in the output, test/failure-matrix/matrix.yaml).
func TestBreakerIsLogged(t *testing.T) {
	reg, xs, out := world(t, map[string]any{"breakAfter": int64(2), "rest": "1ms"}, false, "flaky")
	for range 2 {
		if _, err := reg.Echo(t.Context(), "flaky", "hi"); err == nil || err.Error() != "down" {
			t.Fatalf("Echo of a failing echoer = %v, want its error", err)
		}
	}
	if !out.has("level=WARN", "breaker", "opened", "registry=echoers", "name=flaky", "error=down") {
		t.Errorf("after two failed calls in a row the log does not say that the breaker opened:\n%s", out)
	}
	xs["flaky"].ok.Store(true)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if r, err := reg.Echo(t.Context(), "flaky", "hi"); r == "flaky:hi" && err == nil {
			break
		} else if r != "hi" || err != nil || time.Now().After(end) {
			t.Fatalf("with the echoer answering again Echo = %q, %v; want the fallback, then the reply of a trial call", r, err)
		}
	}
	if !out.has("level=INFO", "breaker", "closed", "registry=echoers", "name=flaky") {
		t.Errorf("after a trial call succeeded the log does not say that the breaker closed:\n%s", out)
	}
}

// The guard is per row (07-c4-plugin-sdk.md:520): the names one row registered share
// its breaker and its cap, since the row is what fails. The row is the activation of the
// context that registered them, which every node of it shares (ADR-063 decision 14):
// one row here registers y through a node that c.Extend returns.
func TestGuardIsPerRow(t *testing.T) {
	reg, xs, _ := world(t, map[string]any{"breakAfter": int64(2), "rest": "1h"}, true, "x", "y")
	xs["y"].ok.Store(true)
	for range 2 {
		if _, err := reg.Echo(t.Context(), "x", "hi"); err == nil {
			t.Fatal("Echo of a failing echoer returned no error")
		}
	}
	held, hxs, _ := world(t, map[string]any{"inFlight": int64(1), "deadline": "1h"}, true, "x", "y")
	x := hxs["x"]
	x.ok.Store(true)
	hxs["y"].ok.Store(true)
	x.entered, x.hold = make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = held.Echo(t.Context(), "x", "hi")
	}()
	<-x.entered
	if r, err := reg.Echo(t.Context(), "y", "hi"); r != "hi" || err != nil {
		t.Errorf("with the breaker of its row open, Echo(y) = %q, %v; want the fallback hi", r, err)
	}
	if r, err := held.Echo(t.Context(), "y", "hi"); r != "hi" || err != nil || hxs["y"].heard.Load() != 0 {
		t.Errorf("with a call of its row in flight at the cap of 1, Echo(y) = %q, %v and y heard %d calls; want the fallback hi and none: the cap is per row", r, err, hxs["y"].heard.Load())
	}
	close(x.hold)
	<-done
}

// A contribution that panics fails its call and no more (07-c4-plugin-sdk.md:520, M2:
// the guard stands between a caller and a row that fails). The caller gets an error and
// no panic, the place of the call is given back, and the panic counts as a failure of
// the row, so its breaker opens and the next call is not made. The error and the log name the
// type of the value and its place in the code, and not the value, which may hold what the
// tenant gave.
func TestAPanicOfAContributionIsAFailureOfItsRow(t *testing.T) {
	reg, xs, out := world(t, map[string]any{"breakAfter": int64(2), "rest": "1h", "inFlight": int64(1)}, false, "x")
	xs["x"].boom.Store(true)
	for i := range 4 {
		var r string
		var err error
		panicked := func() (p any) {
			defer func() { p = recover() }()
			r, err = reg.Echo(t.Context(), "x", "hi")
			return nil
		}()
		switch {
		case panicked != nil:
			t.Fatalf("call %d: the panic of the echoer reached the caller: %v", i+1, panicked)
		case i < 2 && (err == nil || !strings.Contains(err.Error(), "panicked with a string at guard_test.go:") || strings.Contains(err.Error(), "boom")):
			t.Errorf("call %d: Echo = %q, %v; want an error that says the contribution panicked, with the type and the place and not the value", i+1, r, err)
		case i >= 2 && (r != "hi" || err != nil):
			t.Errorf("call %d: Echo = %q, %v; want the fallback hi: two panics in a row open the breaker", i+1, r, err)
		}
	}
	if n := xs["x"].heard.Load(); n != 2 {
		t.Errorf("the echoer heard %d calls, want 2: an open breaker makes no call", n)
	}
	if !out.has("level=WARN", "breaker", "opened", "name=x", "panicked with a string at") || out.has("boom") {
		t.Errorf("the log does not say that the breaker opened on a panic, or says with what:\n%s", out)
	}
}

// An open breaker lets one call through as a trial each rest (Config.Rest): while the
// trial is in flight a call of the row is withheld with the fallback and never reaches the
// contribution, so a row that hangs holds one place each rest and not its cap. The rest
// runs from the admission of the trial, and a call that comes later than the rest after
// it is a trial of its own, so the case measures and tries again when the machine was
// that slow.
func TestAnOpenBreakerLetsOneTrialThroughEachRest(t *testing.T) {
	const rest = 200 * time.Millisecond
	for try := 1; ; try++ {
		reg, xs, _ := world(t, map[string]any{"breakAfter": int64(2), "rest": rest.String(), "deadline": "1h"}, false, "x")
		x := xs["x"]
		for range 2 {
			if _, err := reg.Echo(t.Context(), "x", "hi"); err == nil || err.Error() != "down" {
				t.Fatalf("Echo of a failing echoer = %v, want its error", err)
			}
		}
		time.Sleep(rest)
		x.entered, x.hold = make(chan struct{}), make(chan struct{})
		start := time.Now()
		trial := make(chan struct{})
		go func() {
			defer close(trial)
			_, _ = reg.Echo(t.Context(), "x", "hi")
		}()
		select {
		case <-x.entered:
		case <-trial:
			t.Fatal("after the rest of an open breaker the call was withheld: no trial was let through")
		}
		second := make(chan string, 1)
		go func() {
			r, err := reg.Echo(t.Context(), "x", "hi")
			second <- fmt.Sprint(r, " ", err)
		}()
		var got string
		entered := false
		select {
		case got = <-second:
		case <-x.entered:
			entered = true
		}
		after := time.Since(start)
		close(x.hold)
		<-trial
		if entered {
			got = <-second
		}
		switch {
		case !entered && got == "hi <nil>":
			return
		case !entered || after < rest || try == 20:
			t.Fatalf("a call made %v after the start of the trial, while it was in flight: the echoer was entered %v, and it answered %q; want the fallback hi and no call: an open breaker lets one trial through each rest of %v",
				after, entered, got, rest)
		}
	}
}

// Rests says of a call that Do would withhold when it would not, and takes nothing.
func TestRestsIsThatOfTheOpenBreaker(t *testing.T) {
	now := time.Unix(0, 0)
	g := guard.New(guard.Limits{Deadline: time.Second, InFlight: 1, BreakAfter: 2, Rest: time.Minute}, func() time.Time { return now }, slog.New(slog.DiscardHandler))
	fail := func() error {
		return g.Do(t.Context(), "one", "row", held, func(context.Context) error { return errors.New("down") })
	}
	for i, want := range []time.Duration{0, 0, time.Minute} {
		if got := g.Rests("one", "row"); got != want {
			t.Errorf("after %d failures the row rests for %s, want %s", i, got, want)
		}
		if i < 2 {
			_ = fail()
		}
	}
	if got := g.Rests("two", "row"); got != 0 {
		t.Errorf("the row rests for %s for another tenant", got)
	}
	now = now.Add(20 * time.Second)
	if got := g.Rests("one", "row"); got != 40*time.Second {
		t.Errorf("20 seconds later the row rests for %s", got)
	}
	now = now.Add(40 * time.Second)
	if got := g.Rests("one", "row"); got != 0 || errors.Is(fail(), guard.ErrOpen) {
		t.Errorf("after the rest it is %s, and the trial is withheld", got)
	}
}

// The place of a call that is made later is one of the cap and the trial of an open breaker from the time
// that it is taken. One that is given back with no call leaves both to the next, once.
func TestAPlaceIsTakenBeforeItsCall(t *testing.T) {
	now := time.Unix(0, 0)
	g := guard.New(guard.Limits{Deadline: time.Second, InFlight: 2, BreakAfter: 1, Rest: time.Minute}, func() time.Time { return now }, slog.New(slog.DiscardHandler))
	take := func(want error) *guard.Place {
		t.Helper()
		p, err := g.Take("one", "row")
		if err != want {
			t.Errorf("Take = %v, want %v", err, want)
		}
		return p
	}
	answers := func(err error) func(context.Context) error { return func(context.Context) error { return err } }
	a, b := take(nil), take(nil)
	take(guard.ErrBusy)
	a.Leave()
	a.Leave()
	c := take(nil)
	take(guard.ErrBusy)
	c.Leave()
	down := errors.New("down")
	if err := b.Do(t.Context(), held, answers(down)); err != down {
		t.Errorf("Do = %v, want the error of the call", err)
	}
	take(guard.ErrOpen)
	now = now.Add(time.Minute)
	trial := take(nil)
	take(guard.ErrOpen)
	trial.Leave()
	late := take(nil)
	now = now.Add(time.Minute) // the call of that place is still to be made, and the next trial fails
	if err := take(nil).Do(t.Context(), held, answers(down)); err != down {
		t.Errorf("the trial = %v", err)
	}
	late.Leave()
	take(guard.ErrOpen) // it did not cut the rest short
	now = now.Add(time.Minute)
	if err := take(nil).Do(t.Context(), held, answers(nil)); err != nil {
		t.Errorf("the trial = %v", err)
	}
	take(nil).Leave()
	take(nil).Leave()
}

// Only the trial call of an open breaker closes it. A call that was admitted before the
// breaker opened and that succeeds after says nothing of the row as it is now: the
// breaker stays open for its rest, and the log does not say that it closed.
func TestOnlyATrialClosesTheBreaker(t *testing.T) {
	reg, xs, out := world(t, map[string]any{"breakAfter": int64(2), "rest": "1h", "deadline": "1h"}, false, "slow", "bad")
	slow, bad := xs["slow"], xs["bad"]
	slow.ok.Store(true)
	slow.entered, slow.hold = make(chan struct{}), make(chan struct{})
	done := make(chan string, 1)
	go func() {
		r, err := reg.Echo(t.Context(), "slow", "hi")
		done <- fmt.Sprint(r, " ", err)
	}()
	<-slow.entered
	for range 2 {
		if _, err := reg.Echo(t.Context(), "bad", "hi"); err == nil || err.Error() != "down" {
			t.Fatalf("Echo of a failing echoer = %v, want its error", err)
		}
	}
	if r, err := reg.Echo(t.Context(), "bad", "hi"); r != "hi" || err != nil {
		t.Fatalf("after two failed calls in a row Echo = %q, %v; want the fallback hi of an open breaker", r, err)
	}
	close(slow.hold)
	if got := <-done; got != "flaky:hi <nil>" {
		t.Errorf("the call in flight answered %q, want its reply", got)
	}
	if r, err := reg.Echo(t.Context(), "bad", "hi"); r != "hi" || err != nil || bad.heard.Load() != 2 {
		t.Errorf("after a call from before the breaker opened succeeded, Echo = %q, %v and the echoer heard %d calls; want the fallback hi and 2: the breaker rests for an hour",
			r, err, bad.heard.Load())
	}
	if out.has("breaker", "closed") {
		t.Errorf("the log says that the breaker closed, and no trial call was made:\n%s", out)
	}
}

// The cap and the breaker are of a tenant and a row: what one tenant does to a row takes
// nothing from another, nor from a call that has no tenant, and another row of the tenant has
// its own.
func TestABreakerOfOneTenantDoesNotOpenAnother(t *testing.T) {
	g := guard.New(guard.Limits{Deadline: time.Hour, InFlight: 1, BreakAfter: 2, Rest: time.Hour}, time.Now, slog.New(slog.DiscardHandler))
	do := func(tenant, row string, err error) error {
		return g.Do(t.Context(), tenant, row, held, func(context.Context) error { return err })
	}
	down := errors.New("down")
	for range 2 {
		if err := do("acme", "mail", down); err != down {
			t.Fatalf("a failing call = %v, want its own error", err)
		}
	}
	if err := do("acme", "mail", nil); !errors.Is(err, guard.ErrOpen) {
		t.Errorf("after two failures in a row Do = %v, want ErrOpen", err)
	}
	others := [][2]string{{"globex", "mail"}, {"", "mail"}, {"acme", "chat"}, {"acme/mail", ""}}
	for _, o := range others {
		if err := do(o[0], o[1], nil); err != nil {
			t.Errorf("with the breaker of mail open for acme, Do for %q of %q = %v", o[0], o[1], err)
		}
	}
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error)
	go func() {
		done <- g.Do(t.Context(), "acme", "page", held, func(context.Context) error { close(entered); <-release; return nil })
	}()
	<-entered
	if err := do("acme", "page", nil); !errors.Is(err, guard.ErrBusy) {
		t.Errorf("with a call in flight at the cap of 1 Do = %v, want ErrBusy", err)
	}
	if err := do("globex", "page", nil); err != nil {
		t.Errorf("with a call of acme at the cap, Do for globex = %v", err)
	}
	close(release)
	if err := errors.Join(<-done, do("acme", "page", nil)); err != nil {
		t.Errorf("the call and the one after it = %v", err)
	}
}

// A refused lease makes no call, is no failure of the row and gives its place back; the
// deadline is of the call and is a failure; the end of the caller's own context is none; and
// the lease is held for as long as the call runs.
func TestTheLeaseAndTheDeadline(t *testing.T) {
	now := time.Unix(0, 0)
	g := guard.New(guard.Limits{Deadline: 10 * time.Millisecond, InFlight: 1, BreakAfter: 1, Rest: time.Minute}, func() time.Time { return now }, slog.New(slog.DiscardHandler))
	wait := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	gone := func() (func(), bool) { return nil, false }
	for range 3 {
		if err := g.Do(t.Context(), "acme", "mail", gone, func(context.Context) error { t.Error("called with no lease"); return nil }); !errors.Is(err, guard.ErrLeaving) {
			t.Fatalf("Do of a row that is leaving = %v, want ErrLeaving", err)
		}
	}
	over, cancel := context.WithCancel(t.Context())
	cancel()
	for range 3 {
		if err := g.Do(over, "acme", "mail", held, wait); !errors.Is(err, context.Canceled) {
			t.Fatalf("Do for a caller that has gone = %v, want context.Canceled", err)
		}
	}
	leases := 0
	lease := func() (func(), bool) { leases++; return func() { leases-- }, true }
	err := g.Do(t.Context(), "acme", "mail", lease, func(ctx context.Context) error {
		if leases != 1 {
			t.Error("the call runs with no lease")
		}
		return wait(ctx)
	})
	if !errors.Is(err, context.DeadlineExceeded) || leases != 0 {
		t.Fatalf("Do of a call that hangs = %v with %d leases left, want context.DeadlineExceeded and none", err, leases)
	}
	ok := func(context.Context) error { return nil }
	now = now.Add(time.Minute - 1)
	if err := g.Do(t.Context(), "acme", "mail", held, ok); !errors.Is(err, guard.ErrOpen) {
		t.Errorf("within the rest Do = %v, want ErrOpen", err)
	}
	now = now.Add(1)
	for range 2 {
		if err := g.Do(t.Context(), "acme", "mail", held, ok); err != nil {
			t.Errorf("after the rest Do = %v, want a trial that closes the breaker", err)
		}
	}
}

// A call that heeds its context ends some seconds after the fiber of its contribution, or of its
// dispatcher, begins to unload, which is no failure of the row, and one that ends by itself by then
// ends as it would.
func TestACallEndsBehindTheUnloadOfItsFiber(t *testing.T) {
	g := guard.New(guard.Limits{Deadline: time.Minute, InFlight: 1, BreakAfter: 1, Rest: time.Hour}, time.Now, slog.New(slog.DiscardHandler))
	for i, waits := range []bool{true, true, false} {
		fiber, unload := context.WithCancel(t.Context())
		std := []context.Context{t.Context(), t.Context()}
		std[i%2] = fiber
		ctx, stop := guard.While(t.Context(), std...)
		begun := time.Now()
		err := g.Do(ctx, "acme", "row", held, func(ctx context.Context) error {
			unload()
			if waits {
				<-ctx.Done()
			}
			return ctx.Err()
		})
		stop()
		if took := time.Since(begun); waits && (!errors.Is(err, guard.ErrLeaving) || !errors.Is(err, context.Canceled) || took < time.Second || took > 8*time.Second) || !waits && err != nil {
			t.Errorf("call %d = %v after %s; want the breaker closed, and guard.ErrLeaving within seconds where it waits", i, err, took)
		}
	}
}
