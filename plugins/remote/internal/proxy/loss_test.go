// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"context"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	sidecarsfake "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// never says whether the states of f never held one of bad.
func (w *world) never(f *kernel.Fiber, bad ...kernel.State) bool {
	return !slices.ContainsFunc(w.states(f), func(s kernel.State) bool { return slices.Contains(bad, s) })
}

// The life of a proxy row after its first session, and of a load that gets no answer: a
// lost session that comes back inside the reconnect budget, one that does not and its
// report, a dial at load that gets no answer, a denial and its retry, flapping, a missing
// Pong, a reconnect with no Activated, a reconnect that gets no session, an unload while
// an UpdateConfig waits, a revoked pin, ErrNotReady on a reconnect, the config of the
// next activation, the codes of a handshake that is dialled again, a loss before
// Activated late in the wait or the budget, and one report of an attempt (ADR-041
// decisions 9, 16, 17, 18, 26 and 59; ADR-063 decisions 63 and 66; answers G2-Q1 and
// G2-QE).
func TestLoss(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		run  func(t testing.TB)
	}{
		// A lost session leaves the row ACTIVE: a call fails at once with UNAVAILABLE while no
		// session holds, the next activation takes over the entry that it registers again,
		// with the next epoch, and an entry that it does not register again by Activated is
		// unwound.
		{"a session lost and back inside the budget keeps the row ACTIVE", func(t testing.TB) {
			w := newWorld(t)
			lose, release := make(chan struct{}), make(chan struct{})
			in := w.serve(&instance{
				hello: func(ctx context.Context, n int) error {
					if n == 2 {
						select {
						case <-release:
						case <-ctx.Done():
						}
					}
					return nil
				},
				play: func(n int, p *peer) error {
					if n == 1 {
						p.activate(nil, func() bool { p.register("echoers@0.2", "a", 1); p.register("echoers@0.2", "b", 2); return true })
						<-lose
						return nil
					}
					p.activate(nil, func() bool { p.register("echoers@0.2", "a", 7); return true })
					return p.hold()
				}}, &w.instance, "a1")
			f := w.mount(nil)
			w.want(f, kernel.Active)
			until(t, "the dispatcher holds a and b", func() bool { return slices.Equal(w.echo.Inventory(), []string{"a", "b"}) })
			first := next(t, in.opens)
			a, _ := w.echo.Contribution("a")
			close(lose)
			until(t, "a second Hello", func() bool { return in.hellos.Load() >= 2 })
			// No session holds until the case releases the second Hello after the call, so a
			// call that waited for one would end with the deadline of the call: the code alone
			// says that it failed at once, with no bound of the clock that a loaded host passes.
			call, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if _, err := a.Echo(call, "hi"); remote.StatusOf(err).Code != codes.Unavailable {
				t.Errorf("a call while no session holds: %v, want UNAVAILABLE at once", err)
			}
			close(release)
			second := next(t, in.opens)
			until(t, "the dispatcher holds a alone", func() bool { return slices.Equal(w.echo.Inventory(), []string{"a"}) })
			if again, _ := w.echo.Contribution("a"); again != a {
				t.Error("the second activation registered a anew; want it to take over the entry")
			}
			if r, err := a.Echo(call, "hi"); r != "remote:hi" || err != nil {
				t.Errorf("Echo after the return: %q, %v", r, err)
			}
			if c := next(t, in.echoes); c.effect != "7" || c.activation != idOf(second.GetActivation()) || second.GetActivation().GetEpoch() <= first.GetActivation().GetEpoch() {
				t.Errorf("the call carried %s and the effect %s, want the next activation %s and 7", c.activation, c.effect, idOf(second.GetActivation()))
			}
			if !w.never(f, kernel.Failed, kernel.Pending) || w.state(f) != kernel.Active {
				t.Errorf("the states %v, want ACTIVE throughout", w.states(f))
			}
		}},
		// A session that does not come back within the budget is reported with the attempt
		// value that it was dialled with; the row is PENDING, and the log holds the reason of
		// row 3 of ADR-061 decision 52 and the step.
		{"a session that does not come back is reported", func(t testing.TB) {
			w := newWorld(t)
			lose := make(chan struct{})
			w.serve(&instance{play: func(n int, p *peer) error { p.activate(nil); <-lose; return nil }}, &w.instance, "a1")
			f := w.mount(nil)
			w.want(f, kernel.Active)
			// The instance is gone: its line, with its attempt value, names an address where
			// nothing listens, which is held for the whole case so that no test beside it
			// takes the port.
			addr, _ := absent(t)
			w.side.Set(id, addr, "a1")
			close(lose)
			w.want(f, kernel.Pending)
			if r := w.side.Reports(); !slices.Equal(r, []sidecarsfake.Report{{Name: id, Attempt: "a1"}}) || !w.never(f, kernel.Failed) {
				t.Errorf("the reports %v and the states %v, want one of a1 and never FAILED", r, w.states(f))
			}
			if l := w.logs.String(); !strings.Contains(l, `the instance of acme/echo did not answer: run \"aiopsctl plugin start acme/echo\"`) || !strings.Contains(l, "step=reconnect") {
				t.Errorf("the log holds no reason of row 3 and no step:\n%s", l)
			}
		}},
		// A dial at load that gets no answer within the handshake wait is reported before
		// the load deadline, with no error: the row is PENDING and never FAILED, under the
		// limits of the release with the zero Timings, and under those of the test
		// distribution with shorter ones (ADR-041 decision 16).
		{"a dial at load that gets no answer is PENDING", func(t testing.TB) {
			for _, c := range []struct {
				load time.Duration
				tm   kernelside.Timings
			}{{10 * time.Second, kernelside.Timings{}}, {time.Second, kernelside.Timings{Handshake: 400 * time.Millisecond, FirstWait: 20 * time.Millisecond}}} {
				w := newWorld(t, kerneltest.WithDeadlines(c.load, 10*time.Second, 10*time.Second))
				w.timings = c.tm
				lis, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { lis.Close() })
				go func() {
					for {
						conn, err := lis.Accept()
						if err != nil {
							return
						}
						t.Cleanup(func() { conn.Close() })
					}
				}()
				w.side.Set(id, lis.Addr().String(), "a2")
				start := time.Now()
				f := w.mount(nil)
				until(t, "a report", func() bool { return len(w.side.Reports()) > 0 })
				if d := time.Since(start); d >= c.load || w.side.Reports()[0] != (sidecarsfake.Report{Name: id, Attempt: "a2"}) {
					t.Errorf("under a load deadline of %v the report %v came after %v", c.load, w.side.Reports(), d)
				}
				w.want(f, kernel.Pending)
				w.wantReason(`the instance of acme/echo did not answer: run "aiopsctl plugin start acme/echo"`)
				if !w.never(f, kernel.Failed) || w.snapshot(f).Error != "" {
					t.Errorf("the states %v and the error %q, want never FAILED", w.states(f), w.snapshot(f).Error)
				}
			}
		}},
		// A refused dial at load is tried again inside the handshake wait: an instance that
		// starts to listen within it gets one session, the row is ACTIVE and nothing is
		// reported (ADR-041 decision 18).
		{"a refused dial at load is tried again within the handshake wait", func(t testing.TB) {
			addr, free := absent(t)
			l := &lines{admit: true, ready: func(int) bool { return true }, line: sidecars.Endpoint{Address: addr, Attempt: "a1"}}
			w := build(t, l, nil)
			f := w.mount(nil)
			until(t, "a lookup after a refused dial", func() bool { n, _ := l.count(); return n >= 2 })
			free()
			in := w.serve(&instance{addr: addr}, &w.instance, "a1")
			w.want(f, kernel.Active)
			if _, reports := l.count(); reports != 0 || in.opened.Load() != 1 || !w.never(f, kernel.Failed, kernel.Pending) {
				t.Errorf("%d reports, %d sessions and the states %v, want none, 1 and ACTIVE throughout", reports, in.opened.Load(), w.states(f))
			}
		}},
		// The wait before a dial goes on from the last wait after a loss of a session that
		// was not held, doubling from FirstWait to LastWait, and returns to zero only after a
		// held session (ADR-041 decision 18). A session is held from its Activate, so Held
		// stays well above the round trip of an Activate under -race and load, which counts
		// a session that closes at its Activated as held otherwise.
		{"the wait before a dial returns to zero only after a held session", func(t testing.TB) {
			w := newWorld(t)
			w.timings.FirstWait, w.timings.LastWait, w.timings.Held, w.timings.Budget = 100*time.Millisecond, 800*time.Millisecond, 1500*time.Millisecond, 3*time.Second
			var mu sync.Mutex
			var hellos, lost []time.Time
			in := w.serve(&instance{
				hello: func(context.Context, int) error {
					mu.Lock()
					hellos = append(hellos, time.Now())
					mu.Unlock()
					return nil
				},
				play: func(n int, p *peer) error {
					p.activate(nil)
					switch {
					case n == 6:
						time.Sleep(1700 * time.Millisecond) // past Timings.Held
					case n > 6:
						return p.hold()
					}
					mu.Lock()
					lost = append(lost, time.Now())
					mu.Unlock()
					return nil
				}}, &w.instance, "a1")
			f := w.mount(nil)
			// The waits and the held session take about 3.2 s, and each dial its own time.
			for end := time.Now().Add(20 * time.Second); in.opened.Load() < 7; time.Sleep(5 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("after 20 s %d sessions, want 7", in.opened.Load())
				}
			}
			mu.Lock()
			defer mu.Unlock()
			var gaps []time.Duration // from the loss of each session to the next dial
			for i := range lost {
				gaps = append(gaps, hellos[i+1].Sub(lost[i]))
			}
			// The waits are 0, 100, 200, 400 and 800 ms, each with a fifth of jitter, and 0
			// after the held session; a dial adds its own time to each, so the case reads the
			// least that each grown wait can be, and a bound well under the last for the wait
			// after the held session.
			if gaps[2] < 150*time.Millisecond || gaps[3] < 300*time.Millisecond || gaps[4] < 600*time.Millisecond || gaps[5] >= 500*time.Millisecond {
				t.Errorf("the waits before each dial after a loss %v, want them growing to 800 ms, and back to zero after the held sixth session", gaps)
			}
			if !w.never(f, kernel.Failed, kernel.Pending) {
				t.Errorf("the states %v, want ACTIVE throughout", w.states(f))
			}
		}},
		// A denial fails the proxy, and the retry of restart-policy dials again, so an
		// instance that is admitted then is picked up (ADR-041 decision 18).
		{"a denial is FAILED and a retry recovers it", func(t testing.TB) {
			w := newWorld(t)
			var deny atomic.Bool
			deny.Store(true)
			w.gate.verdict = func() error {
				if deny.Load() {
					return denial{3, "no common major"}
				}
				return nil
			}
			w.serve(&instance{}, &w.instance, "a1")
			f := w.mount(nil)
			w.failed(f)
			deny.Store(false)
			if err := f.Update(ctx, nil); err != nil {
				t.Fatal(err)
			}
			w.want(f, kernel.Active)
		}},
		// A peer that completes the handshake and the activation and closes fails the proxy
		// as flapping at the eighth such loss within the window; sessions that are held do
		// not count. Held stays well above the round trip of an Activate under load, as in
		// the case of the wait after a held session.
		{"flapping", func(t testing.TB) {
			w := newWorld(t)
			w.timings.Held = 2 * time.Second
			in := w.serve(&instance{play: func(_ int, p *peer) error { p.activate(nil); return nil }}, &w.instance, "a1")
			f := w.mount(nil)
			if said := w.failed(f); said != "the instance of acme/echo lost 8 sessions within 1m0s, none of them held: flapping" || in.opened.Load() != 8 {
				t.Errorf("the reason %q after %d sessions, want flapping after 8", said, in.opened.Load())
			}
			w = newWorld(t)
			w.timings.Held = 100 * time.Millisecond
			in = w.serve(&instance{play: func(n int, p *peer) error {
				p.activate(nil)
				if n > 10 {
					return p.hold()
				}
				time.Sleep(150 * time.Millisecond)
				return nil
			}}, &w.instance, "a1")
			f = w.mount(nil)
			until(t, "the eleventh session", func() bool { return in.opened.Load() == 11 })
			w.want(f, kernel.Active)
			if !w.never(f, kernel.Failed) {
				t.Errorf("the states %v after 10 held sessions lost, want never FAILED", w.states(f))
			}
		}},
		// A peer that completes the handshake, reads Activate and closes with no Activated
		// loses a session that was ACTIVE on the wire and not held, at load as on a
		// reconnect: the eighth such loss within the window fails the proxy as flapping, and
		// none is reported, or logged, as an instance that did not answer (ADR-041
		// decisions 9, 18 and 37). At load the budget runs from the first dial and a loss
		// does not start it again, so the eight sessions there would race the short budget
		// of 1.5 s under load; the case holds the count of losses, so its budget is the
		// window of that count, which ends the case first where the losses are slow.
		{"a peer that closes after Activate fails as flapping", func(t testing.TB) {
			for _, reconnect := range []bool{false, true} {
				w := newWorld(t)
				w.timings.Held, w.timings.Budget = 2*time.Second, w.timings.LossWindow
				in := w.serve(&instance{play: func(n int, p *peer) error {
					if reconnect && n == 1 {
						p.activate(nil)
						return nil
					}
					p.activate(nil, func() bool { return false })
					return nil
				}}, &w.instance, "a1")
				f := w.mount(nil)
				said := w.failed(f)
				if said != "the instance of acme/echo lost 8 sessions within 1m0s, none of them held: flapping" || in.opened.Load() != 8 ||
					len(w.side.Reports()) != 0 || strings.Contains(w.logs.String(), "did not answer") || !w.never(f, kernel.Pending) {
					t.Errorf("on a reconnect %v: the reason %q after %d sessions, the reports %v and the states %v; want flapping after 8, no report and never PENDING",
						reconnect, said, in.opened.Load(), w.side.Reports(), w.states(f))
				}
			}
		}},
		// A Pong that does not come loses the session, and the proxy dials again.
		{"a missing Pong is a loss", func(t testing.TB) {
			w := newWorld(t)
			in := w.serve(&instance{play: func(n int, p *peer) error {
				p.silent.Store(n == 1)
				p.activate(nil)
				return p.hold()
			}}, &w.instance, "a1")
			f := w.mount(nil)
			until(t, "the second session", func() bool { return in.opened.Load() == 2 })
			w.want(f, kernel.Active)
			if !w.never(f, kernel.Failed, kernel.Pending) {
				t.Errorf("the states %v, want ACTIVE throughout", w.states(f))
			}
		}},
		// A reconnect whose Activated never comes fails the proxy at the bound of its
		// activation, the end of the budget, and not before it.
		{"a reconnect with no Activated fails at its bound", func(t testing.TB) {
			w := newWorld(t)
			var lost atomic.Int64
			w.serve(&instance{play: func(n int, p *peer) error {
				if n == 1 {
					p.activate(nil)
					lost.Store(time.Now().UnixNano())
					return nil
				}
				p.activate(nil, func() bool { return false })
				return p.hold()
			}}, &w.instance, "a1")
			f := w.mount(nil)
			said := w.failed(f)
			if d := time.Since(time.Unix(0, lost.Load())); said != "the instance of acme/echo sent no Activated by the bound of its activation" ||
				d < short.Budget-300*time.Millisecond || d > short.Budget+time.Second {
				t.Errorf("the reason %q after %v from the loss, want no Activated at the end of the budget of %v", said, d, short.Budget)
			}
		}},
		// A Hello that the instance's transport refuses with RESOURCE_EXHAUSTED and no reason
		// is a dial that got no session: the proxy dials again and counts no loss (ADR-041
		// decisions 61 and 65). Flapping is at the second loss, so a loss counted for the
		// refused Hello beside that of the first session would fail the proxy.
		{"a reconnect that gets no session is dialled again", func(t testing.TB) {
			w := newWorld(t)
			w.timings.Losses = 2
			in := w.serve(&instance{
				hello: func(_ context.Context, n int) error {
					if n == 2 {
						return status.Error(codes.ResourceExhausted, "busy")
					}
					return nil
				},
				play: func(n int, p *peer) error {
					p.activate(nil)
					if n == 1 {
						return nil
					}
					return p.hold()
				}}, &w.instance, "a1")
			f := w.mount(nil)
			until(t, "the second session", func() bool { return in.opened.Load() == 2 })
			w.want(f, kernel.Active)
			if in.hellos.Load() != 3 || !w.never(f, kernel.Failed, kernel.Pending) {
				t.Errorf("%d Hello calls and the states %v, want 3 and ACTIVE throughout", in.hellos.Load(), w.states(f))
			}
		}},
		// The unload closes the session of a step in flight, so an UpdateConfig that gets no
		// answer ends with a session that the unload closed: no loss, which the proxy neither
		// logs as a lost session nor counts toward flapping (ADR-041 decisions 17 and 18).
		// Each of twelve rounds would read the end at random as a loss otherwise.
		{"an unload while an UpdateConfig waits is no loss", func(t testing.TB) {
			for i := range 12 {
				w := newWorld(t)
				w.timings.UpdateConfig = 5 * time.Second
				updates := make(chan *remotev0.KernelFrame, 1)
				w.serve(&instance{play: func(_ int, p *peer) error {
					p.mute.Store(true)
					p.activate(nil)
					updates <- p.await(func(f *remotev0.KernelFrame) bool { return f.GetUpdateConfig() != nil })
					return p.hold()
				}}, &w.instance, "a1")
				f := w.mount(map[string]any{"greeting": "hi"})
				w.want(f, kernel.Active)
				if _, err := w.root.Batch(ctx, kernel.CommitOp(f, map[string]any{"greeting": "bye"})); err != nil {
					t.Fatal(err)
				}
				if next(t, updates) == nil {
					t.Fatal("the instance read no UpdateConfig")
				}
				if err := f.Dispose(ctx); err != nil {
					t.Fatal(err)
				}
				f.Await(ctx)
				if s := w.logs.String(); strings.Contains(s, "the session with a remote instance was lost") {
					t.Fatalf("round %d: the unload while an UpdateConfig waits logged a lost session:\n%s", i+1, s)
				}
			}
		}},
		// A dial that finds no pin opens no connection and fails the proxy with the reason
		// revoked, never as an instance that did not answer (ADR-041 decision 26; ADR-061
		// decision 52, its bullet on where each identity case falls).
		{"a dial with no pin fails with revoked", func(t testing.TB) {
			w := newWorld(t)
			in := w.serve(&instance{}, &w.instance, "a1")
			os.Remove(filepath.Join(w.home, "remote/pins", id, "cert.pem"))
			said := w.failed(w.mount(nil))
			if !strings.HasPrefix(said, "no pin of acme/echo at ") || !strings.HasSuffix(said, " (revoked)") || in.accepted.Load() != 0 || len(w.side.Reports()) != 0 {
				t.Errorf("the reason %q after %d connections and the reports %v, want revoked, no connection and no report", said, in.accepted.Load(), w.side.Reports())
			}
			w.wantReason("the pin of acme/echo is absent (revoked)")
		}},
		// A pin that is deleted, or replaced, ends the session at a liveness check with Bye
		// with revoked, and the proxy fails (ADR-041 decision 26). The bound of one liveness
		// interval is the kernel side's, which TestRevokedAtTheLivenessCheck holds.
		{"a revoked pin fails the proxy with revoked", func(t testing.TB) {
			for _, revoke := range []func(w *world){
				func(w *world) { os.Remove(filepath.Join(w.home, "remote/pins", id, "cert.pem")) },
				func(w *world) {
					w.write("remote/pins/"+id+"/cert.pem", newPair(w.t, "aiops://plugin/"+id, 0).certPEM())
				},
			} {
				w := newWorld(t)
				byes := make(chan *remotev0.Status, 1)
				w.serve(&instance{play: func(_ int, p *peer) error { p.activate(nil); byes <- p.bye(); return nil }}, &w.instance, "a1")
				f := w.mount(nil)
				w.want(f, kernel.Active)
				revoke(w)
				if said := w.failed(f); said != "the pin of acme/echo is absent, or is not the certificate that its session was opened with (revoked)" {
					t.Errorf("the reason %q, want revoked", said)
				}
				if b := next(t, byes); b.GetReason() != remote.ReasonRevoked {
					t.Errorf("the Bye %v, want revoked", b)
				}
			}
		}},
		// On a reconnect a lookup that answers ErrNotReady counts as a dial that got no
		// answer, and no report names it: the row is PENDING once the provider's check
		// refuses it (answer G2-Q1).
		{"ErrNotReady on a reconnect", func(t testing.TB) {
			w := newWorld(t)
			lose := make(chan struct{})
			w.serve(&instance{play: func(n int, p *peer) error { p.activate(nil); <-lose; return nil }}, &w.instance, "a1")
			f := w.mount(nil)
			w.want(f, kernel.Active)
			w.side.Remove(id)
			close(lose)
			w.want(f, kernel.Pending)
			if r := w.side.Reports(); len(r) != 0 || !w.never(f, kernel.Failed) {
				t.Errorf("the reports %v and the states %v, want none and never FAILED", r, w.states(f))
			}
		}},
		// A ConfigUpdated with an error ends the session, and the Activate of the next
		// activation carries the committed config (ADR-041 decision 16).
		{"the next Activate carries the committed config", func(t testing.TB) {
			w := newWorld(t)
			acts := make(chan *remotev0.Activate, 2)
			w.serve(&instance{play: func(n int, p *peer) error {
				if n == 1 {
					p.updated.Store(&remotev0.Status{Code: uint32(codes.FailedPrecondition), Message: "no"})
					acts <- p.activate(nil)
					p.bye()
					return nil
				}
				acts <- p.activate(nil)
				return p.hold()
			}}, &w.instance, "a1")
			f := w.mount(map[string]any{"greeting": "hi"})
			w.want(f, kernel.Active)
			if _, err := w.root.Batch(ctx, kernel.CommitOp(f, map[string]any{"greeting": "bye"})); err != nil {
				t.Fatal(err)
			}
			if a, b := next(t, acts), next(t, acts); string(a.GetConfig()) != `{"greeting":"hi"}` || string(b.GetConfig()) != `{"greeting":"bye"}` {
				t.Errorf("the Activates carried %s and %s, want the config of the row, then the committed one", a.GetConfig(), b.GetConfig())
			}
			w.want(f, kernel.Active)
		}},
		// The count of flapping holds the losses within LossWindow alone: seven losses that
		// were not held, then a held session that outlasts the window, then losses again,
		// fail the proxy at the eighth loss within one window, the sixteenth session, and
		// not before (ADR-041 decision 18). Held stays well above the round trip of an
		// Activate under load, and the window well above eight sessions that close at once.
		{"the losses of flapping leave the window", func(t testing.TB) {
			w := newWorld(t)
			w.timings.Held, w.timings.LossWindow = 1500*time.Millisecond, 4*time.Second
			in := w.serve(&instance{play: func(n int, p *peer) error {
				p.activate(nil)
				if n == 8 {
					time.Sleep(4500 * time.Millisecond) // held, and past the window
				}
				return nil
			}}, &w.instance, "a1")
			f := w.mount(nil)
			for end := time.Now().Add(30 * time.Second); w.state(f) != kernel.Failed && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			}
			if said, _, _ := strings.Cut(w.snapshot(f).Error, "\n"); said != "the instance of acme/echo lost 8 sessions within 4s, none of them held: flapping" || in.opened.Load() != 16 {
				t.Errorf("the reason %q after %d sessions, want flapping after 16: 7 losses, a held session past the window and 8 losses", said, in.opened.Load())
			}
		}},
		// A Register that comes after Activated, for a name that the earlier activation held
		// and the new one did not register again before Activated, is registered: it waits
		// for the unwind of the old entry, which holds the name in the dispatcher until its
		// child fiber is disposed (ADR-041 decisions 9 and 18). The dispatcher of the case
		// holds a name until the case lets its unregistration end, 100 ms after it starts.
		{"a Register after Activated of a name that the earlier activation held", func(t testing.TB) {
			d := &slow{names: map[string]bool{}, release: make(chan struct{}), leaving: make(chan string, 8)}
			var once sync.Once
			let := func() { once.Do(func() { close(d.release) }) }
			w := buildWith(t, nil, d.plugin(), nil)
			t.Cleanup(let)
			lose, got := make(chan struct{}), make(chan *remotev0.Status, 1)
			w.serve(&instance{play: func(n int, p *peer) error {
				if n == 1 {
					p.activate(nil, func() bool { p.register("echoers@0.2", "a", 1); return true })
					<-lose
					return nil
				}
				p.activate(nil)
				if next(t, d.leaving) != "a" {
					t.Error("the unwind of another name started")
				}
				time.AfterFunc(100*time.Millisecond, let)
				got <- p.register("echoers@0.2", "a", 1)
				return p.hold()
			}}, &w.instance, "a1")
			f := w.mount(nil)
			w.want(f, kernel.Active)
			until(t, "the dispatcher holds a", func() bool { return d.holds("a") })
			close(lose)
			if st := next(t, got); reason(st) != "0/" {
				t.Errorf("the Register after Activated got %s %q, want OK", reason(st), st.GetMessage())
			}
			if w.want(f, kernel.Active); !d.holds("a") {
				t.Error("after the Register the dispatcher holds no a")
			}
		}},
		// A lookup that answers ErrNotReady at the end of the handshake wait at load, or of
		// the budget on a reconnect, while the check of the provider still admits the proxy,
		// as when the line came back between that lookup and the check, leaves the row
		// neither LOADING nor ACTIVE with no session: the proxy looks the endpoint up again
		// and reports the line that came back, as decision 18 reports an instance that did
		// not answer, so the provider holds it, its check refuses the proxy, the row is
		// PENDING and the next offer brings it back (ADR-041 decision 18, decided under the
		// owner's delegation of 2026-12-05).
		{"a line back after the last lookup is reported", func(t testing.TB) {
			for _, reconnect := range []bool{false, true} {
				var back atomic.Bool
				l := &lines{admit: true, ready: func(n int) bool { return reconnect && n == 1 || back.Load() }}
				w := build(t, l, nil)
				// The provider holds a reported instance and asks for the check, which refuses.
				l.held = func() { l.set(false); _ = w.root.Notify(context.Background(), sidecars.Key) }
				lose := make(chan struct{})
				in := w.serve(&instance{play: func(n int, p *peer) error {
					p.activate(nil)
					if reconnect && n == 1 {
						<-lose
						return nil
					}
					return p.hold()
				}}, &w.instance, "a1")
				l.mu.Lock()
				l.line = sidecars.Endpoint{Address: in.addr, Attempt: "a1"}
				l.mu.Unlock()
				f := w.mount(nil)
				over := short.Handshake // the wait at load, from the mount
				if reconnect {
					w.want(f, kernel.Active)
					close(lose)
					over = short.Budget // the budget, from the loss
				}
				time.Sleep(over + 400*time.Millisecond)
				if _, reports := l.count(); reports != 0 {
					t.Fatalf("on a reconnect %v: %d reports while the lookups answered ErrNotReady, want none", reconnect, reports)
				}
				back.Store(true)
				until(t, "a report of the line that came back", func() bool { _, reports := l.count(); return reports == 1 })
				const want = `the instance of acme/echo did not answer: run "aiopsctl plugin start acme/echo"`
				got := ""
				if p := w.reason.Load(); p != nil {
					got = *p
				}
				if got != want {
					t.Fatalf("on a reconnect %v: the mount reason %q after sidecars.Report of the line that came back, want %q", reconnect, got, want)
				}
				w.want(f, kernel.Pending)
				step := "load"
				if reconnect {
					step = "reconnect"
				}
				var reports []string
				for line := range strings.Lines(w.logs.String()) {
					if strings.Contains(line, " reported to sidecars,") {
						reports = append(reports, line)
					}
				}
				if len(reports) != 1 || !strings.Contains(reports[0], "step="+step) {
					t.Fatalf("%s: want one report with the step, got %q", step, reports)
				}
				expectfail.Run(t, "the log of a report after a recheck omits the no-answer reason", func(t testing.TB) {
					if !strings.Contains(reports[0], `reason="the instance of acme/echo did not answer: run \"aiopsctl plugin start acme/echo\""`) {
						t.Errorf("%s: the report omits the no-answer reason: %s", step, reports[0])
					}
				})
				l.set(true) // the next offer
				if err := w.root.Notify(context.Background(), sidecars.Key); err != nil {
					t.Fatal(err)
				}
				w.want(f, kernel.Active)
				if !w.never(f, kernel.Failed) {
					t.Errorf("on a reconnect %v: the states %v, want never FAILED", reconnect, w.states(f))
				}
			}
		}},
		// A report names the attempt that the proxy dialled. Where plugin enable writes a
		// line with a new attempt between the last lookup and the report, at load or at the
		// end of a reconnect budget, the provider holds nothing for the reported attempt and
		// its check admits the proxy again: the proxy looks the endpoint up after its report
		// and reports the line whose attempt replaced the reported one, so the provider
		// holds it, its check refuses the proxy, the row is PENDING and never FAILED, and
		// the next offer loads it (ADR-041 decision 18; decided under the owner's
		// delegation of 2026-12-05).
		{"a line whose attempt replaced the reported one is reported", func(t testing.TB) {
			for _, reconnect := range []bool{false, true} {
				w := newWorld(t)
				lose := make(chan struct{})
				in := w.serve(&instance{play: func(n int, p *peer) error {
					p.activate(nil)
					if reconnect && n == 1 {
						<-lose
						return nil
					}
					return p.hold()
				}}, &w.instance, "a1")
				deaf, dialled := hanging(t)
				dial := "a2"
				var f *kernel.Fiber
				if reconnect {
					// A dial is bounded by the handshake wait too, so with a longer wait than
					// the budget the dial of the address that does not answer is the last.
					w.timings.Handshake = 2 * short.Budget
					f = w.mount(nil)
					w.want(f, kernel.Active)
					dial = "a1"
					w.side.Set(id, deaf, dial)
					close(lose)
				} else {
					w.side.Set(id, deaf, dial)
					f = w.mount(nil)
				}
				until(t, "a dial of the address that does not answer", func() bool { return dialled.Load() > 0 })
				w.side.Set(id, in.addr, "b3") // plugin enable, before the report
				w.want(f, kernel.Pending)
				if r := w.side.Reports(); !slices.Equal(r, []sidecarsfake.Report{{Name: id, Attempt: dial}, {Name: id, Attempt: "b3"}}) {
					t.Errorf("on a reconnect %v: the reports %v, want %s and then b3", reconnect, r, dial)
				}
				w.side.Set(id, in.addr, "c4") // the next offer
				if err := w.root.Notify(context.Background(), sidecars.Key); err != nil {
					t.Fatal(err)
				}
				w.want(f, kernel.Active)
				if !w.never(f, kernel.Failed) {
					t.Errorf("on a reconnect %v: the states %v, want never FAILED", reconnect, w.states(f))
				}
			}
		}},
		// An entry that a handover unwinds stays awaited by a Register of its definition and
		// name after a second handover, while its unregistration runs: the third activation
		// registers after Activated a name that the first held and the second did not
		// register (ADR-041 decisions 9 and 18). An UpdateConfig on the third session says
		// that its handover has run, since the proxy forwards a commit on the session of
		// the last handover.
		{"a Register after Activated of a name held two activations before", func(t testing.TB) {
			d := &slow{names: map[string]bool{}, release: make(chan struct{}), leaving: make(chan string, 8)}
			var once sync.Once
			let := func() { once.Do(func() { close(d.release) }) }
			w := buildWith(t, nil, d.plugin(), nil)
			t.Cleanup(let)
			lose, third, got := make(chan struct{}), make(chan struct{}), make(chan *remotev0.Status, 1)
			w.serve(&instance{play: func(n int, p *peer) error {
				switch n {
				case 1:
					p.activate(nil, func() bool { p.register("echoers@0.2", "a", 1); return true })
					<-lose
					return nil
				case 2: // the session ends once its handover unwinds a
					p.activate(nil)
					if next(t, d.leaving) != "a" {
						t.Error("the second handover unwound another name than a")
					}
					return nil
				}
				p.activate(nil)
				close(third)
				if p.await(func(f *remotev0.KernelFrame) bool { return f.GetUpdateConfig() != nil }) == nil {
					t.Error("no UpdateConfig on the third session")
				}
				time.AfterFunc(100*time.Millisecond, let)
				got <- p.register("echoers@0.2", "a", 1)
				return p.hold()
			}}, &w.instance, "a1")
			f := w.mount(nil)
			w.want(f, kernel.Active)
			until(t, "the dispatcher holds a", func() bool { return d.holds("a") })
			close(lose)
			next(t, third)
			if _, err := w.root.Batch(ctx, kernel.CommitOp(f, map[string]any{"greeting": "hi"})); err != nil {
				t.Fatal(err)
			}
			if st := next(t, got); reason(st) != "0/" {
				t.Errorf("the Register of a after the Activated of the third activation got %s %q, want OK", reason(st), st.GetMessage())
			}
			if w.want(f, kernel.Active); !d.holds("a") {
				t.Error("after the Register the dispatcher holds no a")
			}
		}},
		// A config of the row that a frame of 4 MiB cannot carry fails the proxy with a
		// reason that names the config, at load and at a commit: the transport of the kernel
		// side refuses its own Activate or UpdateConfig over the bound, so it is not a bound
		// that the instance passed (ADR-041 decision 19, its note of 2026-12-01; ADR-061
		// decision 52).
		{"a config over the bound of a frame", func(t testing.TB) {
			big := map[string]any{"greeting": strings.Repeat("x", 5<<20)}
			for _, commit := range []bool{false, true} {
				w := newWorld(t)
				in := w.serve(&instance{}, &w.instance, "a1")
				var f *kernel.Fiber
				if commit {
					f = w.mount(map[string]any{"greeting": "hi"})
					w.want(f, kernel.Active)
					if _, err := w.root.Batch(ctx, kernel.CommitOp(f, big)); err != nil {
						t.Fatal(err)
					}
				} else {
					f = w.mount(big)
				}
				if said := w.failed(f); !strings.HasPrefix(said, "the config of acme/echo, of 5242") || !strings.HasSuffix(said, " bytes, is larger than a frame of the remote protocol carries, 4 MiB") {
					t.Errorf("at a commit %v: the reason %q after %d sessions, want the config named", commit, said, in.opened.Load())
				}
			}
		}},
		// An authenticated instance that refuses the Hello, or the session, with a code that
		// no instance that does not answer or is busy gives and no reason that the kernel
		// knows fails the proxy with a reason of row 5 of ADR-061 decision 52 that names the
		// code, read on the code alone, and is never reported as an instance that did not
		// answer (ADR-041 decisions 10 and 18; decided under the owner's delegation of
		// 2026-12-05).
		{"a handshake refused with a code alone fails the proxy", func(t testing.TB) {
			for code, named := range map[codes.Code]string{codes.PermissionDenied: "PermissionDenied", codes.InvalidArgument: "InvalidArgument",
				codes.Unimplemented: "Unimplemented", codes.Internal: "Unknown or Internal"} {
				for _, at := range []string{"Hello", "session"} {
					w := newWorld(t)
					refuse := func() error { return status.Error(code, "refused by the instance") }
					in := &instance{refuse: refuse}
					if at == "Hello" {
						in = &instance{hello: func(context.Context, int) error { return refuse() }}
					}
					w.serve(in, &w.instance, "a1")
					said := w.failed(w.mount(nil))
					if want := "the instance of acme/echo refused the handshake with the code " + named + " and no reason that the kernel knows"; said != want ||
						len(w.side.Reports()) != 0 || strings.Contains(w.logs.String(), "did not answer") {
						t.Errorf("a %s refused with %s: the reason %q and the reports %v, want %q and none", at, code, said, w.side.Reports(), want)
					}
				}
			}
		}},
		// A Hello or a session that the instance refuses with UNAVAILABLE, DEADLINE_EXCEEDED
		// or CANCELLED and no reason, as an instance that restarts during the Hello gives,
		// is no refusal: the proxy dials again, and the row is ACTIVE with no report (the
		// twelfth addition under ADR-041 decision 35, its note at decision 10).
		{"a handshake refused with a code of an instance that is not there is dialled again", func(t testing.TB) {
			for _, code := range []codes.Code{codes.Unavailable, codes.DeadlineExceeded, codes.Canceled} {
				for _, at := range []string{"Hello", "session"} {
					w := newWorld(t)
					refuse := func(n int) error {
						if n == 1 {
							return status.Error(code, "refused by the instance")
						}
						return nil
					}
					in := &instance{hello: func(_ context.Context, n int) error { return refuse(n) }}
					if at == "session" {
						var sessions atomic.Int32
						in = &instance{refuse: func() error { return refuse(int(sessions.Add(1))) }}
					}
					w.serve(in, &w.instance, "a1")
					f := w.mount(nil)
					w.want(f, kernel.Active)
					if in.hellos.Load() != 2 || len(w.side.Reports()) != 0 || !w.never(f, kernel.Failed, kernel.Pending) {
						t.Errorf("a %s refused once with %s: %d Hello calls, the reports %v and the states %v; want 2, none and never FAILED or PENDING",
							at, code, in.hellos.Load(), w.side.Reports(), w.states(f))
					}
				}
			}
		}},
		// A session lost before Activated was ACTIVE on the wire, so the dial after it has a
		// handshake wait of its own at load, and a reconnect budget of its own on a
		// reconnect: a loss late in the wait, or in the budget, and then a Hello slower than
		// what was left of it, still bring the row ACTIVE, with no report (ADR-041 decisions
		// 9 and 18).
		{"a loss before Activated starts the wait or the budget again", func(t testing.TB) {
			for _, reconnect := range []bool{false, true} {
				w := newWorld(t)
				w.timings.Handshake, w.timings.Budget = 2*time.Second, 4*time.Second
				// The instance closes the session that it does not activate this long after its
				// Activate, and then takes slow over the next Hello.
				late, slow, sessions := 1500*time.Millisecond, time.Second, int32(2)
				if reconnect {
					late, slow, sessions = 2800*time.Millisecond, 1500*time.Millisecond, 3
				}
				in := w.serve(&instance{
					hello: func(ctx context.Context, n int) error {
						if n == int(sessions) {
							select {
							case <-time.After(slow):
							case <-ctx.Done():
							}
						}
						return nil
					},
					play: func(n int, p *peer) error {
						switch {
						case reconnect && n == 1:
							p.activate(nil)
							return nil
						case n == int(sessions)-1:
							p.activate(nil, func() bool { time.Sleep(late); return false })
							return nil
						}
						p.activate(nil)
						return p.hold()
					}}, &w.instance, "a1")
				f := w.mount(nil)
				for end := time.Now().Add(15 * time.Second); in.opened.Load() < sessions && len(w.side.Reports()) == 0 && time.Now().Before(end); {
					time.Sleep(5 * time.Millisecond)
				}
				if in.opened.Load() != sessions || len(w.side.Reports()) != 0 {
					t.Fatalf("on a reconnect %v: %d sessions and the reports %v, want %d and none", reconnect, in.opened.Load(), w.side.Reports(), sessions)
				}
				w.want(f, kernel.Active)
				if !w.never(f, kernel.Failed, kernel.Pending) || strings.Contains(w.logs.String(), "did not answer") {
					t.Errorf("on a reconnect %v: the states %v, want never FAILED or PENDING and no instance that did not answer:\n%s", reconnect, w.states(f), w.logs)
				}
			}
		}},
		// After a report the proxy reports a line only where its attempt is not the one that
		// it reported last, so a provider that goes on admitting the proxy after the report
		// of a line hears of that attempt once (ADR-041 decision 18, its note of 2026-12-07).
		{"a line is reported once for its attempt", func(t testing.TB) {
			var back atomic.Bool
			l := &lines{admit: true, ready: func(int) bool { return back.Load() }, line: sidecars.Endpoint{Address: "127.0.0.1:7", Attempt: "a1"}}
			w := build(t, l, nil)
			w.mount(nil)
			until(t, "the end of the wait at load with no line", func() bool { return strings.Contains(w.logs.String(), "the proxy made no dial") })
			back.Store(true)
			until(t, "a report of the line that came back", func() bool { _, reports := l.count(); return reports > 0 })
			lookups, _ := l.count()
			until(t, "ten lookups after the report", func() bool { n, _ := l.count(); return n >= lookups+10 })
			if _, reports := l.count(); reports != 1 {
				t.Errorf("%d reports of the attempt a1 in ten lookups after the first, want one", reports)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.run(t) })
	}
}

// hanging returns an address of the loopback that accepts each connection and never
// answers, and the count of the connections that it accepted.
func hanging(t testing.TB) (string, *atomic.Int32) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lis.Close() })
	n := new(atomic.Int32)
	go func() {
		for {
			conn, err := lis.Accept()
			if err != nil {
				return
			}
			n.Add(1)
			t.Cleanup(func() { conn.Close() })
		}
	}()
	return lis.Addr().String(), n
}

// slow is a dispatcher of echoers that holds each name until a case lets its
// unregistration end, and says on leaving when one starts.
type slow struct {
	mu      sync.Mutex
	names   map[string]bool
	release chan struct{}
	leaving chan string
}

func (d *slow) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/slow-echoers", Provides: []kernel.AnyKey{echoers.Key}, Apply: func(c *kernel.Context, _ any) error {
		return echoers.Key.Provide(c, d)
	}})
}

func (d *slow) Register(c *kernel.Context, name string, _ echoers.Echoer) error {
	return c.Effect(echoers.Label(name), func() (kernel.Disposer, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.names[name] {
			return nil, echoers.ErrName
		}
		d.names[name] = true
		return func(context.Context) error {
			d.leaving <- name
			<-d.release
			d.mu.Lock()
			defer d.mu.Unlock()
			delete(d.names, name)
			return nil
		}, nil
	})
}

func (d *slow) Echo(context.Context, string, string) (string, error) { return "", echoers.ErrUnknown }

func (d *slow) Inventory() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Sorted(maps.Keys(d.names))
}

func (d *slow) holds(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.names[name]
}
