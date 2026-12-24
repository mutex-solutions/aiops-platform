// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the stampers definition (07-c4-plugin-sdk.md:1463).
// The obligations half is what a stamper owes; it runs on a contribution, with the
// recording fake as its dispatcher. The guard half is what a dispatcher owes; it runs
// on the real dispatcher and on the fake. Both halves carry the dispose case and the
// ErrInactive case. The guard half also holds a call in flight while its stamper's fiber
// is disposed, which the dispatcher's lease on that fiber must delay (guard-lease;
// 07-c4-plugin-sdk.md:503, M2), and keeps a registry kept from a released activation
// at ErrInactive after the next activation starts (guard-remount). From suite revision
// 2 it holds the dispatcher to the rest of the owner-side guard, per row, with a case
// for each part: the deadline, the cap on the calls in flight, the breaker and the
// fallback (07-c4-plugin-sdk.md:520; ADR-063 decision 14). From suite revision 3 it
// holds the breaker to what it counts and to its row: a call that ends with its caller's
// own context does not count, one that ends at the deadline does, a trial that succeeds
// closes it, and the names of one row share it. From suite revision 4 the row is the
// activation that registered its names, through nodes of their own: a withheld call or
// one cancelled in flight is no failure, a failed call gives back its place, a success
// ends a run of failures, a trial that fails keeps the breaker open, and a caller's later
// deadline does not lift the dispatcher's. From suite revision 5 a cancelled call ends no
// run of failures. No case reads a limit of the dispatcher: each finds it by calling, and
// takes a breaker to open after more than one failure in a row. From suite revision 6 both
// halves have the case of two tenants and that of a row that is disabled for one (ADR-060
// decision 43; ADR-065 decision 16), and the guard half holds the cap and the breaker to one
// tenant. The guard half mounts the fake of tenants on the root of the dispatcher, so a mount
// provides what else the dispatcher needs and no tenants; the calls of the older cases have
// no tenant, which the definition admits.
//
// Every case has an id. A failed case prints one line, which starts with its id, so
// plugin check and a fresh template print one line per failed obligation
// (07-c4-plugin-sdk.md:1561, :1563; ADR-060 decision 5). The package imports the
// standard library, sdk/kernel, the definition, its fake, tenants with
// its fake and the shared helpers of sdk/def/internal/deftest only.
package conformance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	stampers "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Subject is the implementation under test, made by Dispatcher or Contribution.
type Subject struct {
	fiber *kernel.Fiber
	guard bool
}

// Dispatcher names the fiber of a dispatcher under test, which provides stampers.Key, on a root
// where nothing provides tenants: Run runs the guard half on it.
func Dispatcher(f *kernel.Fiber) Subject { return Subject{fiber: f, guard: true} }

// Contribution names the fiber of a contribution under test, mounted on a root where
// nothing provides stampers.Key: Run runs the obligations half on it and mounts the
// recording fake as its dispatcher.
func Contribution(f *kernel.Fiber) Subject { return Subject{fiber: f} }

// Mount mounts the implementation under test on a root of its own and returns it with
// the root (ADR-059 decision 32). Run calls it once per case.
type Mount func(t *testing.T) (Subject, *kernel.Root)

// Obligations and Guards are the ids of the cases of each half, in the order Run runs
// them.
var (
	Obligations = ids(obligations)
	Guards      = ids(guards)
)

type check struct {
	id  string
	run func(e *env)
}

// Run runs the half that the subject of the first mount asks for, each case on a
// mount of its own; the first case runs on that first mount.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	s, root := mount(t)
	cases, setup := guards, (*env).guard
	if !s.guard {
		cases, setup = obligations, (*env).obligation
	}
	rec := deftest.Ran(t, "stampers", deftest.Half(s.guard))
	for i, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "stampers/"), func(t *testing.T) {
			if i > 0 {
				s, root = mount(t)
			}
			e := &env{t: t, id: c.id, root: root, s: s}
			setup(e)
			c.run(e)
		})
	}
}

func ids(cs []check) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.id)
	}
	return out
}

// bodies are what the obligations stamp.
var bodies = []string{"", "hello", "héllo, wörld", "two\nlines", strings.Repeat("body ", 1000)}

var obligations = []check{
	{"stampers/register", func(e *env) {
		if labels, _ := e.s.fiber.Effects(e.t.Context()); !slices.Contains(labels, stampers.Label(e.name)) {
			e.fail("the contribution's fiber does not hold the registration %q in its ledger: %v", stampers.Label(e.name), labels)
		}
		if _, err := e.reg.Stamp(e.t.Context(), e.name, "ping"); err != nil {
			e.fail("the stamper registered as %q does not answer: %v", e.name, err)
		}
	}},
	{"stampers/stamp", func(e *env) {
		for _, b := range bodies {
			if s, err := e.reg.Stamp(e.t.Context(), e.name, b); err != nil || s == "" || strings.ContainsAny(s, "\r\n") {
				e.fail("Stamp(%.20q) = %.40q, %v; want one line that is not empty", b, s, err)
			}
		}
	}},
	{"stampers/stable", func(e *env) {
		s1, err1 := e.reg.Stamp(e.t.Context(), e.name, "same")
		s2, err2 := e.reg.Stamp(e.t.Context(), e.name, "same")
		if err1 != nil || err2 != nil || s1 != s2 {
			e.fail("two stamps of one body were %q, %v and %q, %v; want one stamp twice", s1, err1, s2, err2)
		}
	}},
	{"stampers/cancel", func(e *env) {
		ctx, cancel := context.WithCancel(e.t.Context())
		cancel()
		if _, err := e.reg.Stamp(ctx, e.name, "late"); !errors.Is(err, context.Canceled) {
			e.fail("Stamp with a cancelled context = %v, want context.Canceled", err)
		}
	}},
	{"stampers/release", func(e *env) {
		x, _ := e.rec.Contribution(e.name)
		e.dispose(e.s.fiber)
		if slices.Contains(e.rec.Inventory(), e.name) {
			e.fail("the registration %q outlived the contribution's fiber", e.name)
		}
		if _, err := x.Stamp(e.t.Context(), "late"); !errors.Is(err, kernel.ErrInactive) {
			e.fail("Stamp after the contribution's fiber was disposed = %v, want kernel.ErrInactive", err)
		}
	}},
	{"stampers/two-tenants", func(e *env) {
		for _, tenant := range []string{acme, globex, acme} {
			m, other := "of "+tenant, map[string]string{acme: globex, globex: acme}[tenant]
			if r, err := e.reg.Stamp(e.as(tenant), e.name, m); err != nil || r == "" || strings.ContainsAny(r, "\r\n") || strings.Contains(r, "of "+other) {
				e.fail("Stamp(%q) as %s = %.40q, %v; want one line that is not empty and holds nothing that %s sent", m, tenant, r, err, other)
			}
		}
	}},
	{"stampers/disabled-for-tenant", func(e *env) {
		e.rec.Disable(e.rec.Row(e.name), acme)
		_, other := e.reg.Stamp(e.as(globex), e.name, "hi")
		if r, err := e.reg.Stamp(e.as(acme), e.name, "hi"); other != nil || !errors.Is(err, stampers.ErrUnknown) {
			e.fail("with the row disabled for %s Stamp = %q, %v for it and %v for %s; want stampers.ErrUnknown and an answer", acme, r, err, other, globex)
		}
	}},
}

// The tenants of the cases, both active in the fake of tenants.
const acme, globex = "acme", "globex"

var errStamp = errors.New("conformance: the stamper failed")

var guards = []check{
	{"stampers/guard-register", func(e *env) {
		_, fa := e.contribute("a", nil)
		_, fb := e.contribute("b", nil)
		if got := e.reg.Inventory(); !slices.Equal(got, []string{"a", "b"}) {
			e.fail("Inventory = %v, want [a b]", got)
		}
		la, _ := fa.Effects(e.t.Context())
		lb, _ := fb.Effects(e.t.Context())
		if !slices.Contains(la, stampers.Label("a")) || slices.Contains(la, stampers.Label("b")) || !slices.Contains(lb, stampers.Label("b")) {
			e.fail("each registration is not an effect of its own fiber: a holds %v, b holds %v", la, lb)
		}
	}},
	{"stampers/guard-dispatch", func(e *env) {
		a, _ := e.contribute("a", nil)
		b, _ := e.contribute("b", nil)
		e.contribute("bad", errStamp)
		if r, err := e.reg.Stamp(e.t.Context(), "a", "hi"); r != "a:hi" || err != nil {
			e.fail("Stamp(a) = %q, %v; want a's stamp a:hi", r, err)
		}
		if got, other := a.calls(), b.calls(); !slices.Equal(got, []string{"hi"}) || len(other) != 0 {
			e.fail("a heard %v and b heard %v; want only a, once", got, other)
		}
		if _, err := e.reg.Stamp(e.t.Context(), "bad", "hi"); !errors.Is(err, errStamp) {
			e.fail("Stamp of a failing stamper = %v, want its error unchanged", err)
		}
	}},
	{"stampers/guard-refuse", func(e *env) {
		e.contribute("a", nil)
		if _, err := e.reg.Stamp(e.t.Context(), "nope", "hi"); !errors.Is(err, stampers.ErrUnknown) {
			e.fail("Stamp of an unknown name = %v, want ErrUnknown", err)
		}
		for _, name := range []string{"", "a"} {
			if err := e.refused((&stamper{name: name}).plugin("conformance/again-" + name)); !errors.Is(err, stampers.ErrName) {
				e.fail("Register(%q) = %v, want ErrName", name, err)
			}
		}
		if r, err := e.reg.Stamp(e.t.Context(), "a", "hi"); r != "a:hi" || err != nil || !slices.Equal(e.reg.Inventory(), []string{"a"}) {
			e.fail("a refused registration changed the registry: Stamp(a) = %q, %v; Inventory = %v", r, err, e.reg.Inventory())
		}
	}},
	{"stampers/guard-effect", func(e *env) {
		f, late := e.hold()
		e.dispose(f)
		if err := e.reg.Register(late, "late", &stamper{name: "late"}); !errors.Is(err, kernel.ErrInactiveEffect) {
			e.fail("Register from a disposed fiber = %v, want kernel.ErrInactiveEffect", err)
		}
		if slices.Contains(e.reg.Inventory(), "late") {
			e.fail("a registration from a disposed fiber is listed")
		}
	}},
	{"stampers/guard-dispose", func(e *env) {
		_, fa := e.contribute("a", nil)
		e.contribute("b", nil)
		e.dispose(fa)
		_, errA := e.reg.Stamp(e.t.Context(), "a", "hi")
		r, errB := e.reg.Stamp(e.t.Context(), "b", "hi")
		if got := e.reg.Inventory(); !slices.Equal(got, []string{"b"}) || !errors.Is(errA, stampers.ErrUnknown) || r != "b:hi" || errB != nil {
			e.fail("after a's fiber was disposed: Inventory = %v, Stamp(a) = %v, Stamp(b) = %q, %v", got, errA, r, errB)
		}
	}},
	{"stampers/guard-release", func(e *env) {
		e.contribute("a", nil)
		_, live := e.hold()
		e.dispose(e.s.fiber)
		_, errCall := e.reg.Stamp(e.t.Context(), "a", "hi")
		errReg := e.reg.Register(live, "x", &stamper{name: "x"})
		if !errors.Is(errCall, kernel.ErrInactive) || !errors.Is(errReg, kernel.ErrInactive) || len(e.reg.Inventory()) != 0 {
			e.fail("after the dispatcher was disposed: Stamp = %v, Register = %v, Inventory = %v; want kernel.ErrInactive twice and nothing listed",
				errCall, errReg, e.reg.Inventory())
		}
	}},
	{"stampers/guard-lease", func(e *env) {
		x := newSlow()
		f := e.mount(x.plugin())
		reply := make(chan string, 1)
		go func() {
			r, err := e.reg.Stamp(e.t.Context(), "slow", "hi")
			if err != nil {
				r = "error: " + err.Error()
			}
			reply <- r
		}()
		select {
		case <-x.entered:
		case r := <-reply:
			e.fail("Stamp(slow) answered %q without calling the stamper", r)
		}
		if err := f.Dispose(e.t.Context()); err != nil {
			close(x.release)
			e.fail("dispose: %v", err)
		}
		select {
		case <-x.disposed:
			close(x.release)
			e.fail("the stamper's fiber was disposed while a call to it was in flight: the dispatcher holds no lease on it")
		case <-time.After(leaseWait):
		}
		close(x.release)
		if r := <-reply; r != "slow:hi" {
			e.fail("the call in flight while the stamper's fiber was disposed answered %q, want slow:hi", r)
		}
		_ = f.Await(e.t.Context())
		if st, _ := f.State(e.t.Context()); st != kernel.Disposed {
			e.fail("after the call returned the stamper's fiber is %s, want DISPOSED", st)
		}
	}},
	{"stampers/guard-remount", func(e *env) {
		old := e.reg
		_, live := e.hold()
		e.restart()
		e.contribute("up", nil)
		_, errCall := old.Stamp(e.t.Context(), "up", "hi")
		errReg := old.Register(live, "x", &stamper{name: "x"})
		if !errors.Is(errCall, kernel.ErrInactive) || !errors.Is(errReg, kernel.ErrInactive) || len(old.Inventory()) != 0 {
			e.fail("the registry of the first activation, after the second started: Stamp = %v, Register = %v, Inventory = %v; want kernel.ErrInactive twice and nothing listed",
				errCall, errReg, old.Inventory())
		}
	}},
	{"stampers/guard-side-door", func(e *env) {
		if doors := deftest.SideDoors[stampers.Registry](e.reg); len(doors) > 0 {
			e.fail("the provided registry has methods outside stampers.Registry: %v", doors)
		}
	}},
	{"stampers/guard-deadline", func(e *env) {
		e.mount(waiter.plugin("conformance/stamper-waiter"))
		if _, err := e.reg.Stamp(e.t.Context(), "waiter", "hi"); !errors.Is(err, context.DeadlineExceeded) {
			e.fail("Stamp of a stamper that answers when its context ends = %v, want context.DeadlineExceeded, the stamper's error at the dispatcher's deadline", err)
		}
		ctx, cancel := context.WithCancel(e.t.Context())
		cancel()
		if _, err := e.reg.Stamp(ctx, "waiter", "hi"); !errors.Is(err, context.Canceled) {
			e.fail("Stamp with a cancelled context = %v, want the stamper's context.Canceled unchanged", err)
		}
		far, cancel := context.WithTimeout(e.t.Context(), time.Hour)
		defer cancel()
		if _, err := e.reg.Stamp(far, "waiter", "hi"); !errors.Is(err, context.DeadlineExceeded) {
			e.fail("Stamp with a caller's context whose deadline is an hour away = %v, want context.DeadlineExceeded at the dispatcher's deadline, which a caller's later one does not lift", err)
		}
	}},
	{"stampers/guard-cap", func(e *env) {
		e.contribute("a", nil)
		f := e.flood()
		r, err := e.reg.Stamp(e.t.Context(), "a", "hi")
		for i := 0; i <= breakerBound; i++ {
			if r, err := e.reg.Stamp(e.t.Context(), "twin", "hi"); r != fallback || err != nil {
				f.drain()
				e.fail("with the calls of its row at their cap, Stamp(twin) = %q, %v; want the fallback: the cap is the row's, whose names have nodes of their own", r, err)
			}
		}
		f.drain()
		if r != "a:hi" || err != nil {
			e.fail("with the calls of another row at their cap, Stamp(a) = %q, %v; want a:hi: the cap is per row", r, err)
		}
		if r, err := e.reg.Stamp(e.t.Context(), "slow", "hi"); r != "slow:hi" || err != nil {
			e.fail("after the calls in flight returned, Stamp(slow) = %q, %v; want slow:hi: a call that returns frees its place, and a withheld call is no failure", r, err)
		}
	}},
	{"stampers/guard-breaker", func(e *env) {
		bad, _ := e.contribute("bad", errStamp)
		e.contribute("a", nil)
		if failed, heard := e.open("bad"), len(bad.calls()); failed == 0 || heard != failed {
			e.fail("%d calls in a row failed before the dispatcher withheld one, and the stamper heard %d; want 1 or more, and no call of an open breaker", failed, heard)
		}
		if r, err := e.reg.Stamp(e.t.Context(), "a", "hi"); r != "a:hi" || err != nil {
			e.fail("with the breaker of another row open, Stamp(a) = %q, %v; want a:hi: the breaker is per row", r, err)
		}
		// A trial that fails keeps the breaker open: the call right after it is withheld, which
		// one made long after it may not be, so the case tries again each rest.
		for try := 0; ; try++ {
			e.open("bad")
			heard, end := len(bad.calls()), time.Now().Add(trialWait)
			for ; len(bad.calls()) == heard && time.Now().Before(end); _, _ = e.reg.Stamp(e.t.Context(), "bad", "hi") {
				time.Sleep(trialWait / 1000)
			}
			if r, err := e.reg.Stamp(e.t.Context(), "bad", "hi"); len(bad.calls()) > heard && r == fallback && err == nil {
				break
			} else if try == rowTries || len(bad.calls()) == heard {
				e.fail("with the stamper failing, %d trials, or none within %s, each with the call right after it made; want the fallback: a trial that fails keeps the breaker open", try+1, trialWait)
			}
		}
		bad.heal()
		for end := time.Now().Add(trialWait); ; <-time.After(trialWait / 1000) {
			r, err := e.reg.Stamp(e.t.Context(), "bad", "hi")
			if r == "bad:hi" && err == nil {
				break
			}
			if r != fallback || err != nil || time.Now().After(end) {
				e.fail("with the stamper answering again Stamp = %q, %v; want the fallback, then within %s a trial call that closes the breaker", r, err, trialWait)
			}
		}
		for range 3 {
			if r, err := e.reg.Stamp(e.t.Context(), "bad", "hi"); r != "bad:hi" || err != nil {
				e.fail("after the trial call succeeded Stamp = %q, %v; want bad:hi: a trial that succeeds closes the breaker", r, err)
			}
		}
	}},
	{"stampers/guard-fallback", func(e *env) {
		f := e.flood()
		defer f.drain()
		for _, m := range bodies {
			if r, err := e.reg.Stamp(e.t.Context(), "slow", m); r != fallback || err != nil {
				e.fail("a call that the dispatcher did not make answered Stamp(%.20q) = %.40q, %v; want the fallback, the stamp %q and no error", m, r, err, fallback)
			}
		}
		if _, err := e.reg.Stamp(e.t.Context(), "nope", "hi"); !errors.Is(err, stampers.ErrUnknown) {
			e.fail("Stamp of an unknown name = %v, want ErrUnknown: only a registered name has a fallback", err)
		}
	}},
	{"stampers/guard-cancelled", func(e *env) {
		held := &stamper{name: "held", entered: make(chan struct{})}
		e.row("held", held, "a", &stamper{name: "a", err: errStamp})
		done, cancel := context.WithCancel(e.t.Context())
		cancel()
		for i := 0; i <= breakerBound; i++ {
			if r, err := e.reg.Stamp(done, "a", "hi"); !errors.Is(err, context.Canceled) {
				e.fail("call %d with a cancelled context: Stamp(a) = %q, %v; want the stamper's context.Canceled: a call that ends with its caller's own context says nothing of the row and opens no breaker", i+1, r, err)
			}
			ctx, cancel := context.WithCancel(e.t.Context())
			go func() { <-held.entered; cancel() }()
			if r, err := e.reg.Stamp(ctx, "held", "hi"); !errors.Is(err, context.Canceled) {
				e.fail("call %d that its caller cancelled in flight: Stamp(held) = %q, %v; want the stamper's context.Canceled, which opens no breaker either", i+1, r, err)
			}
		}
		for i := 0; ; i++ {
			if r, err := e.reg.Stamp(e.t.Context(), "a", "hi"); i > 0 && r == fallback && err == nil {
				break
			} else if !errors.Is(err, errStamp) || i > breakerBound {
				e.fail("call %d of a failing stamper, after %d calls that their callers cancelled and with one between each two: Stamp(a) = %q, %v; want its error, and the fallback once the breaker opens: a cancelled call opens no breaker and ends no run of failures", i+1, 2*breakerBound+2, r, err)
			}
			_, _ = e.reg.Stamp(done, "a", "hi")
		}
	}},
	{"stampers/guard-waiter", func(e *env) {
		e.mount(waiter.plugin("conformance/stamper-waiter"))
		// The calls of a round are in flight together and end together at the deadline, so
		// a round takes one deadline whatever the cap; a call over the cap is withheld and
		// fails nothing.
		for failed := 0; failed <= breakerBound; failed++ {
			out := make(chan error, capBound)
			for range capBound {
				go func() {
					_, err := e.reg.Stamp(e.t.Context(), "waiter", "hi")
					out <- err
				}()
			}
			for range capBound {
				if err := <-out; err != nil {
					failed++
				}
			}
			if r, err := e.reg.Stamp(e.t.Context(), "waiter", "hi"); r == fallback && err == nil {
				return
			}
		}
		e.fail("more than %d calls of one row ended at the dispatcher's deadline and the next was still made: a call that ends at the deadline counts towards the breaker", breakerBound)
	}},
	{"stampers/guard-row", func(e *env) {
		e.row("bad", &stamper{name: "bad", err: errStamp}, "twin", &stamper{name: "twin"})
		for i := 0; i <= max(capBound, breakerBound); i++ {
			_, errBad := e.reg.Stamp(e.t.Context(), "bad", "hi")
			if r, err := e.reg.Stamp(e.t.Context(), "twin", "hi"); !errors.Is(errBad, errStamp) || r != "twin:hi" || err != nil {
				e.fail("round %d of a row that fails every other call: Stamp(bad) = %v, then Stamp(twin) = %q, %v; want bad's error and twin:hi: a failed call gives back its place, and a success ends a run of failures", i+1, errBad, r, err)
			}
		}
		// An open breaker lets a trial through each rest, and a trial of twin succeeds and
		// closes it. So the case opens the breaker again, and fails when twin answers
		// every time.
		for range rowTries {
			e.open("bad")
			if r, err := e.reg.Stamp(e.t.Context(), "twin", "hi"); r == fallback && err == nil {
				return
			}
		}
		e.fail("with the breaker open on one name of a row, the other name of the row answered %d times of %d; want the fallback: the names that one row registered share its guard", rowTries, rowTries)
	}},
	{"stampers/guard-two-tenants", func(e *env) {
		a, _ := e.contribute("a", nil)
		mine := map[string]*stamper{acme: {name: "mine"}, globex: {name: "mine"}}
		process, only := &stamper{name: "only"}, &stamper{name: "only"}
		e.site.Row(e.t, "process-row", process.plugin("conformance/process"))
		e.site.Copy(e.t, acme, "only-row", only.plugin("conformance/only"))
		for _, tenant := range []string{acme, globex} {
			e.site.Copy(e.t, tenant, "mine-row", mine[tenant].plugin("conformance/mine"))
			_, errA := e.reg.Stamp(e.as(tenant), "a", "hi")
			r, err := e.reg.Stamp(e.as(tenant), "mine", "hi")
			if got := mine[tenant].callers(); r != "mine:hi" || errors.Join(errA, err) != nil || !slices.Equal(got, []string{tenant}) {
				e.fail("as %s Stamp(mine) = %q, %v, and the contribution in its tree was called for %v; want one call, for it", tenant, r, errors.Join(errA, err), got)
			}
		}
		if got, names := a.callers(), e.reg.Inventory(); !slices.Equal(got, []string{acme, globex}) || len(mine[acme].calls()) != 1 || !slices.Equal(names, []string{"a", "mine", "only"}) {
			e.fail("the contribution of process scope was called for %v, that of %s heard %d calls, and Inventory = %v; want each caller's own handle, one call, and each name once", got, acme, len(mine[acme].calls()), names)
		}
		_, err := e.reg.Stamp(e.as(acme), "only", "hi")
		if r, away := e.reg.Stamp(e.as(globex), "only", "hi"); err != nil || !errors.Is(away, stampers.ErrUnknown) || len(only.calls()) != 1 || len(process.calls()) != 0 {
			e.fail("Stamp(only) as %s = %v, and as %s, whose copy of the row is away, %q, %v; the one in the tree heard %d calls and that of the process %d; want ErrUnknown for %s, 1 and 0: a lookup falls through to no other contribution of the name",
				acme, err, globex, r, away, len(only.calls()), len(process.calls()), globex)
		}
		_, err = e.reg.Stamp(e.t.Context(), "mine", "hi")
		if r, own := e.reg.Stamp(e.t.Context(), "only", "hi"); !errors.Is(err, stampers.ErrUnknown) || r != "only:hi" || own != nil || len(process.calls()) != 1 {
			e.fail("with no tenant Stamp(mine) = %v and Stamp(only) = %q, %v; want ErrUnknown and the contribution of process scope: no tenant's tree is reached", err, r, own)
		}
	}},
	{"stampers/guard-disabled-for-tenant", func(e *env) {
		off, each := &stamper{name: "off"}, &stamper{name: "each"}
		e.site.Row(e.t, "off-row", off.plugin("conformance/off"))
		e.site.Row(e.t, "on-row", (&stamper{name: "on"}).plugin("conformance/on"))
		e.site.Copy(e.t, acme, "each-row", each.plugin("conformance/each"))
		e.site.Copy(e.t, globex, "each-row", (&stamper{name: "each"}).plugin("conformance/each"))
		answers := func(tenant string, names ...string) {
			for _, name := range names {
				if r, err := e.reg.Stamp(e.as(tenant), name, "hi"); r != name+":hi" || err != nil {
					e.fail("Stamp(%s) as %s, for whom the row is enabled, = %q, %v; want its answer", name, tenant, r, err)
				}
			}
		}
		answers(acme, "off", "each")
		e.site.Disable("off-row", acme)
		e.site.Disable("each-row", acme)
		for _, name := range []string{"off", "each"} {
			if r, err := e.reg.Stamp(e.as(acme), name, "hi"); !errors.Is(err, stampers.ErrUnknown) {
				e.fail("Stamp(%s) as %s, for whom the row is disabled, = %q, %v; want ErrUnknown", name, acme, r, err)
			}
		}
		if n, m := len(off.calls()), len(each.calls()); n != 1 || m != 1 {
			e.fail("the rows disabled for %s heard %d and %d calls; want the one from before each: a row that is disabled for a tenant gets no call for it", acme, n, m)
		}
		answers(acme, "on")
		answers(globex, "off", "each", "on")
	}},
	{"stampers/guard-per-tenant", func(e *env) {
		e.contribute("bad", errStamp)
		e.caller = e.as(acme)
		e.open("bad")
		if r, err := e.reg.Stamp(e.as(globex), "bad", "hi"); !errors.Is(err, errStamp) {
			e.fail("with the breaker of a row open for %s Stamp(bad) as %s = %q, %v; want the contribution's error: the breaker is per tenant", acme, globex, r, err)
		}
		f := e.flood()
		r, err := e.reg.Stamp(e.as(globex), "twin", "hi")
		f.drain()
		if r != "twin:hi" || err != nil {
			e.fail("with the calls of a row for %s at their cap Stamp(twin) as %s = %q, %v; want twin:hi: the cap is per tenant", acme, globex, r, err)
		}
	}},
}

// env is what one case runs on.
type env struct {
	t    *testing.T
	id   string
	root *kernel.Root
	s    Subject
	reg  stampers.Registry
	rec  *fake.Registry // the obligations half: the dispatcher the suite mounted
	name string         // the obligations half: the one name the contribution registered

	site   *deftest.Site   // the guard half: the root with the tenants that the suite mounted
	caller context.Context // of the calls that open and flood make
}

// as returns the context of a call for the tenant.
func (e *env) as(tenant string) context.Context { return tenantsfake.As(e.t.Context(), tenant) }

// fail ends the case with its one line.
func (e *env) fail(format string, a ...any) {
	e.t.Helper()
	e.t.Fatalf(e.id+": "+format, a...)
}

// obligation mounts the fake under the contribution and reads its one registration.
func (e *env) obligation() {
	e.t.Helper()
	rec, p := fake.New()
	e.mount(p)
	if err := e.root.Settle(e.t.Context()); err != nil {
		e.fail("the kernel did not settle: %v", err)
	}
	err := e.s.fiber.Await(e.t.Context())
	if st, _ := e.s.fiber.State(e.t.Context()); st != kernel.Active {
		e.fail("the contribution is %s with stampers served, want ACTIVE: %v", st, err)
	}
	if names := rec.Inventory(); len(names) != 1 {
		e.fail("the contribution registered %v, want one name", names)
	}
	e.reg, e.rec, e.name = rec, rec, rec.Inventory()[0]
}

// guard mounts the tenants, waits for the dispatcher and reads the registry through a
// consumer of the key.
func (e *env) guard() {
	e.t.Helper()
	e.site, e.caller = deftest.Tenants(e.t, e.root), e.t.Context()
	err := e.s.fiber.Await(e.t.Context())
	if st, _ := e.s.fiber.State(e.t.Context()); st != kernel.Active {
		e.fail("the dispatcher is %s, want ACTIVE: %v", st, err)
	}
	e.mount(kernel.Define(kernel.Plugin{ID: "conformance/probe", Inject: []kernel.Dep{kernel.Need(stampers.Key)},
		Apply: func(c *kernel.Context, _ any) error { e.reg = stampers.Key.Of(c); return nil }}))
}

// mount mounts p and fails the case unless it is ACTIVE.
func (e *env) mount(p kernel.Plugin) *kernel.Fiber {
	e.t.Helper()
	f := e.root.Plugin(p, nil)
	err := f.Await(e.t.Context())
	if st, _ := f.State(e.t.Context()); st != kernel.Active {
		e.fail("%s is %s, want ACTIVE: %v", p.ID, st, err)
	}
	return f
}

// refused mounts p and returns why it failed; it fails the case if p is ACTIVE.
func (e *env) refused(p kernel.Plugin) error {
	e.t.Helper()
	f := e.root.Plugin(p, nil)
	err := f.Await(e.t.Context())
	if st, _ := f.State(e.t.Context()); st != kernel.Failed {
		e.fail("%s is %s, want FAILED", p.ID, st)
	}
	return err
}

// contribute mounts a stamper of the suite that registers under name and stamps
// name+":"+body with err.
func (e *env) contribute(name string, err error) (*stamper, *kernel.Fiber) {
	e.t.Helper()
	x := &stamper{name: name, err: err}
	return x, e.mount(x.plugin("conformance/stamper-" + name))
}

// row mounts one row that registers x under n and y under m, y through a node that
// c.Extend returns: one activation, one row.
func (e *env) row(n string, x stampers.Stamper, m string, y stampers.Stamper) {
	e.t.Helper()
	e.mount(kernel.Define(kernel.Plugin{ID: "conformance/stamper-" + n + "-" + m, Inject: []kernel.Dep{kernel.Need(stampers.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return errors.Join(stampers.Key.Of(c).Register(c, n, x), stampers.Key.Of(c).Register(c.Extend(), m, y))
		}}))
}

// open calls name, a stamper that fails with errStamp, until the dispatcher withholds a
// call, as the open breaker of its row does, and returns how many calls failed first.
func (e *env) open(name string) int {
	e.t.Helper()
	for failed := 0; ; failed++ {
		if r, err := e.reg.Stamp(e.caller, name, "hi"); r == fallback && err == nil {
			return failed
		} else if !errors.Is(err, errStamp) || failed > breakerBound {
			e.fail("call %d in a row of a failing stamper = %q, %v; want its error unchanged, or the fallback once the breaker opens on repeated failures", failed+1, r, err)
		}
	}
}

// hold mounts a fiber that needs nothing and returns it with its context.
func (e *env) hold() (*kernel.Fiber, *kernel.Context) {
	e.t.Helper()
	var held *kernel.Context
	f := e.mount(kernel.Define(kernel.Plugin{ID: "conformance/holder",
		Apply: func(c *kernel.Context, _ any) error { held = c; return nil }}))
	return f, held
}

// restart restarts the subject's fiber, so a second activation provides the key, and
// waits until it is ACTIVE.
func (e *env) restart() {
	e.t.Helper()
	if err := e.s.fiber.Update(e.t.Context(), nil); err != nil {
		e.fail("restart: %v", err)
	}
	err := e.root.Settle(e.t.Context())
	if st, _ := e.s.fiber.State(e.t.Context()); st != kernel.Active {
		e.fail("the restarted subject is %s, want ACTIVE: %v", st, err)
	}
}

// dispose disposes f and waits until it is.
func (e *env) dispose(f *kernel.Fiber) {
	e.t.Helper()
	if err := f.Dispose(e.t.Context()); err != nil {
		e.fail("dispose: %v", err)
	}
	_ = f.Await(e.t.Context())
}

// leaseWait is how long guard-lease waits, with a call in flight, for the
// stamper's fiber to be disposed. Without a lease the kernel disposes it at once; with
// one it waits for the call, so a dispatcher that holds the lease always passes.
const leaseWait = 500 * time.Millisecond

// The bounds of the guard cases, each far above any limit a dispatcher sets: how many
// calls of one row flood starts before it says there is no cap, how many calls in a row
// open lets fail before it says there is no breaker, how long guard-breaker waits for
// the trial call of an open breaker, how often it and guard-row try again before they
// fail, and how far off a deadline is that a waiter takes for none.
const (
	capBound      = 64
	breakerBound  = 64
	trialWait     = 10 * time.Second
	rowTries      = 20
	deadlineBound = time.Minute
)

// flood is a slow stamper with its row at the cap: held calls are in flight.
type flood struct {
	x    *slow
	held int
	out  chan error
}

// flood mounts a slow stamper and calls it until the dispatcher withholds a call, which
// then answers the fallback. It fails the case when no call is withheld.
func (e *env) flood() *flood {
	e.t.Helper()
	f := &flood{x: newSlow(), out: make(chan error, capBound+1)}
	e.mount(f.x.plugin())
	for ; f.held <= capBound; f.held++ {
		reply := make(chan string, 1)
		go func() {
			r, err := e.reg.Stamp(e.caller, "slow", "hi")
			reply <- r
			f.out <- err
		}()
		select {
		case <-f.x.entered:
			continue
		case r := <-reply:
			if err, held := <-f.out, f.held; held == 0 || r != fallback || err != nil {
				f.drain()
				e.fail("with %d calls of one row in flight Stamp(slow) = %q, %v without calling the stamper; want the fallback %q at the cap, which is 1 or more", held, r, err, fallback)
			}
			return f
		}
	}
	held := f.held
	f.drain()
	e.fail("%d calls of one row are in flight at once: the dispatcher has no cap, so it withholds no call", held)
	return nil
}

// drain lets the calls in flight return and waits for them.
func (f *flood) drain() {
	close(f.x.release)
	for ; f.held > 0; f.held-- {
		<-f.out
	}
}

// fallback is the stamp of a call that the dispatcher does not make (stampers.Registry).
const fallback = "unstamped"

var errNoDeadline = errors.New("conformance: the context of the call has no deadline within a minute")

// waiter is the stamper of guard-deadline: it answers when its context ends, with
// the context's error, and at once when the context has no deadline within a minute.
var waiter = &stamper{name: "waiter", wait: true}

// slow is the stamper of guard-lease and of flood: its Stamp blocks, whatever its
// context, until release is closed, and its fiber closes disposed when its effects are
// disposed. Its row registers twin too, which answers, through a node of its own.
type slow struct{ entered, release, disposed chan struct{} }

func newSlow() *slow {
	return &slow{entered: make(chan struct{}, capBound+2), release: make(chan struct{}), disposed: make(chan struct{})}
}

func (x *slow) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/stamper-slow", Inject: []kernel.Dep{kernel.Need(stampers.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			c.Defer("conformance/disposed", func(context.Context) error { close(x.disposed); return nil })
			return errors.Join(stampers.Key.Of(c).Register(c, "slow", x), stampers.Key.Of(c).Register(c.Extend(), "twin", &stamper{name: "twin"}))
		}})
}

func (x *slow) Stamp(_ context.Context, body string) (string, error) {
	x.entered <- struct{}{}
	<-x.release
	return "slow:" + body, nil
}

// stamper is a contribution of the guard half. With wait it answers when its context
// ends, and without, at once: the context's error when the context is done. With
// entered it sends on entered, and answers when its context ends, deadline or not.
type stamper struct {
	name    string
	wait    bool
	entered chan struct{}
	mu      sync.Mutex
	err     error
	heard   []string
	under   []string // the tenant of each call heard, "" for none
}

func (x *stamper) plugin(id string) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: id, Inject: []kernel.Dep{kernel.Need(stampers.Key)},
		Apply: func(c *kernel.Context, _ any) error { return stampers.Key.Of(c).Register(c, x.name, x) }})
}

func (x *stamper) Stamp(ctx context.Context, body string) (string, error) {
	if dl, ok := ctx.Deadline(); x.wait && (!ok || time.Until(dl) > deadlineBound) {
		return "", errNoDeadline
	} else if x.wait || x.entered != nil {
		if x.entered != nil {
			x.entered <- struct{}{}
		}
		<-ctx.Done()
		return "", ctx.Err()
	} else if err := ctx.Err(); err != nil {
		return "", err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	h, _ := tenants.FromContext(ctx)
	x.heard, x.under = append(x.heard, body), append(x.under, h.Tenant())
	return x.name + ":" + body, x.err
}

// heal makes a failing stamper answer.
func (x *stamper) heal() { x.mu.Lock(); defer x.mu.Unlock(); x.err = nil }

func (x *stamper) calls() []string { x.mu.Lock(); defer x.mu.Unlock(); return slices.Clone(x.heard) }

func (x *stamper) callers() []string { x.mu.Lock(); defer x.mu.Unlock(); return slices.Clone(x.under) }
