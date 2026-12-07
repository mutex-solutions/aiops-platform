package kernelside

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

var ok0 = &remotev0.Status{} // OK

// register is a Register of a contribution of the activation id, with effect.
func register(id *remotev0.ActivationId, effect uint64) *remotev0.PluginFrame {
	return &remotev0.PluginFrame{Id: 100 + effect, Message: &remotev0.PluginFrame_Register{Register: &remotev0.Register{Activation: id, EffectId: effect,
		Definition: "echoers@0.2", Kind: &remotev0.Register_Contribution_{Contribution: &remotev0.Register_Contribution{Name: "e"}}}}}
}

func unregister(id *remotev0.ActivationId, effect uint64) *remotev0.PluginFrame {
	return &remotev0.PluginFrame{Id: 900 + effect, Message: &remotev0.PluginFrame_Unregister{Unregister: &remotev0.Unregister{Activation: id, EffectId: effect}}}
}

func callback(id *remotev0.ActivationId, n uint64) *remotev0.PluginFrame {
	return &remotev0.PluginFrame{Id: 5000 + n, Message: &remotev0.PluginFrame_Callback{Callback: &remotev0.Callback{Activation: id, Definition: "test@0.1", Method: "Ask", TimeoutMs: 5000}}}
}

// statuses runs the session of the plugin after Activated: rest returns the status of
// each Result it reads, which the test gets once the session of the plugin has run it.
func statuses(rest func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error)) (*plugin, <-chan []*remotev0.Status) {
	out := make(chan []*remotev0.Status, 1)
	return &plugin{session: script(identify(), func(s session, o *remotev0.Open) error {
		if _, err := activate(s, ok0); err != nil {
			return err
		}
		got, err := rest(s, o.Activation)
		out <- got
		if err != nil {
			return err
		}
		return drain(s, nil)
	})}, out
}

// codesOf is each status as its code and reason.
func codesOf(sts []*remotev0.Status) []string {
	var out []string
	for _, st := range sts {
		out = append(out, codes.Code(st.GetCode()).String()+"/"+st.GetReason())
	}
	return out
}

// The session of one activation on the kernel side: Open and Identify, the gate's
// verdict, the activation, the messages of the plugin, the bounds, the liveness check,
// the config update and the end (ADR-041 decisions 6 to 9, 13, 16 to 19, 59; the
// additions of 2026-11-30 under decision 35, answers 1 and 15).
func TestSession(t *testing.T) {
	another := func(id *remotev0.ActivationId, epoch uint64, replica byte) *remotev0.ActivationId {
		r := slices.Clone(id.Replica)
		r[15] ^= replica
		return &remotev0.ActivationId{Replica: r, Epoch: epoch}
	}
	marks := expectfail.Set{
		"a refused Identify, then the end of the stream": "the handshake picks at random between an Identify that came and the end of the stream after it",
	}
	for _, tc := range []struct {
		name string
		run  func(t testing.TB)
	}{
		// Open carries the caller's activation id and feature names and no record
		// (decision 6).
		{"Open", func(t testing.TB) {
			opens := make(chan *remotev0.Open, 1)
			c := over(t, &plugin{session: script(identify(), func(s session, o *remotev0.Open) error { opens <- o; return drain(s, nil) })}, Timings{})
			p := row(nil)
			p.Features = []string{"x-later"}
			if err := c.Handshake(timeout(t, 5*time.Second), p); err != nil {
				t.Fatal(err)
			}
			o := next(t, opens)
			if o.GetActivation().GetEpoch() != 7 || string(o.GetActivation().GetReplica()) != string(kept.Replica[:]) || !slices.Equal(o.Features, []string{"x-later"}) || o.Record != nil {
				t.Errorf("Open: %v, want the activation %v, the features [x-later] and no record", o, kept)
			}
		}},
		// An Identify over a bound of decision 19, the grammar of the plugin id that the
		// caller's validator holds among them, gets Bye with bound; the verdict is not
		// asked.
		{"an Identify over a bound", func(t testing.TB) {
			for _, tc := range []struct {
				what  string
				id    func(*remotev0.Identify)
				valid func(string) error
			}{
				{"a plugin id outside the grammar", func(*remotev0.Identify) {}, func(string) error { return errors.New("not an id") }},
				{"a version of 65 bytes", func(id *remotev0.Identify) { id.Version = strings.Repeat("1", 65) }, nil},
				{"65 definitions", func(id *remotev0.Identify) { id.Definitions = slices.Repeat([]string{"echoers@0.2"}, 65) }, nil},
				{"a definition of 129 bytes", func(id *remotev0.Identify) { id.Definitions = []string{strings.Repeat("d", 125) + "@0.1"} }, nil},
				{"65 feature names", func(id *remotev0.Identify) { id.Features = slices.Repeat([]string{"x"}, 65) }, nil},
				{"a feature name of 129 bytes", func(id *remotev0.Identify) { id.Features = []string{strings.Repeat("x", 129)} }, nil},
			} {
				id := identify()
				tc.id(id)
				frames := make(chan *remotev0.KernelFrame, 8)
				c := over(t, &plugin{session: script(id, func(s session, _ *remotev0.Open) error { return drain(s, frames) })}, Timings{})
				p := row(nil)
				if tc.valid != nil {
					p.ValidID = tc.valid
				}
				var asked atomic.Bool
				p.Verdict = func(context.Context, Identity) error { asked.Store(true); return nil }
				err := c.Handshake(timeout(t, 5*time.Second), p)
				if f := next(t, frames); !isStatus(err, codes.ResourceExhausted, remote.ReasonBound) || f.GetBye().GetStatus().GetReason() != remote.ReasonBound || asked.Load() || !closed(c) {
					t.Errorf("%s: %v, then %v, the verdict asked: %v; want bound, Bye with bound, no verdict", tc.what, err, f, asked.Load())
				}
			}
		}},
		// An Identify whose plugin id, or version, differs from the kept manifest gets
		// Bye with protocol, with both values logged (decision 6).
		{"an Identify that differs from the kept manifest", func(t testing.TB) {
			for _, tc := range []struct{ plugin, version, sent string }{{"acme/other", "1.2.3", "acme/other"}, {"acme/echo", "1.2.4", "1.2.4"}} {
				id := identify()
				id.Plugin, id.Version = tc.plugin, tc.version
				frames := make(chan *remotev0.KernelFrame, 8)
				log, l := newLog()
				c := over(t, &plugin{session: script(id, func(s session, _ *remotev0.Open) error { return drain(s, frames) })}, Timings{})
				err := c.Handshake(timeout(t, 5*time.Second), row(log))
				mine := map[bool]string{true: "acme/echo", false: "1.2.3"}[tc.plugin != "acme/echo"]
				if f := next(t, frames); !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) || f.GetBye().GetStatus().GetReason() != remote.ReasonProtocol ||
					!strings.Contains(l.String(), mine) || !strings.Contains(l.String(), tc.sent) {
					t.Errorf("an Identify of %s %s: %v, then %v; want protocol, Bye with protocol and both values logged:\n%s", tc.plugin, tc.version, err, f, l)
				}
			}
		}},
		// The verdict gets both Hello lists, the digest and the definitions before any
		// Activate, and a denial gets Bye with gate-check-3 and no Activate (decision 7).
		{"the verdict of the gate", func(t testing.TB) {
			frames := make(chan *remotev0.KernelFrame, 8)
			c := over(t, &plugin{
				hello: func(context.Context, *handshake.Hello) (*handshake.Hello, error) {
					h := answer()
					h.Majors = []uint32{0, 3}
					return h, nil
				},
				session: script(identify(), func(s session, _ *remotev0.Open) error { return drain(s, frames) })}, Timings{})
			p := row(nil)
			var got Identity
			p.Verdict = func(_ context.Context, id Identity) error { got = id; return errors.New("the digest differs") }
			err := c.Handshake(timeout(t, 5*time.Second), p)
			want := Identity{Kernel: []uint32{0}, Plugin: []uint32{0, 3}, Digest: identify().ManifestDigest, Definitions: []string{"echoers@0.2"}}
			if !slices.Equal(got.Kernel, want.Kernel) || !slices.Equal(got.Plugin, want.Plugin) || got.Digest != want.Digest || !slices.Equal(got.Definitions, want.Definitions) {
				t.Errorf("the verdict got %+v, want %+v", got, want)
			}
			after := all(frames)
			if !isStatus(err, codes.FailedPrecondition, remote.ReasonGateCheck3) || len(after) != 1 || after[0].GetBye().GetStatus().GetReason() != remote.ReasonGateCheck3 ||
				!strings.Contains(after[0].GetBye().GetStatus().GetMessage(), "the digest differs") {
				t.Errorf("a denial: %v, then %v; want gate-check-3 and Bye with gate-check-3 alone", err, after)
			}
		}},
		// A denial whose text is not valid UTF-8 ends the session as any denial does: Bye
		// with the code and the reason gate-check-3 and the text with U+FFFD for each byte
		// that is not valid UTF-8, and the handshake fails with the refusal, not a lost
		// session (decisions 7 and 10, the second owner answers of 2026-12-02 on group 1).
		{"a denial whose text is not valid UTF-8", func(t testing.TB) {
			frames := make(chan *remotev0.KernelFrame, 8)
			c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error { return drain(s, frames) })}, Timings{})
			p := row(nil)
			p.Verdict = func(context.Context, Identity) error { return errors.New("denied: \xff") }
			err := c.Handshake(timeout(t, 5*time.Second), p)
			after := all(frames)
			var bye *remotev0.Status
			if len(after) == 1 {
				bye = after[0].GetBye().GetStatus()
			}
			if !isStatus(err, codes.FailedPrecondition, remote.ReasonGateCheck3) || !isStatus(c.Err(), codes.FailedPrecondition, remote.ReasonGateCheck3) ||
				codes.Code(bye.GetCode()) != codes.FailedPrecondition || bye.GetReason() != remote.ReasonGateCheck3 || bye.GetMessage() != "denied: �" || !closed(c) {
				t.Errorf("a denial with a text that is not valid UTF-8: %v, the session %v, then %v; want gate-check-3, Bye with FailedPrecondition, gate-check-3 and %q alone, and closed", err, c.Err(), after, "denied: �")
			}
		}},
		// A field of the kernel's own in Hello or Open that is not valid UTF-8, the release
		// that Hello.diagnostics carries or a feature name that Open.features carries, is
		// refused before any send, with an error that names the field: Handshake sends no
		// Hello and no Open and closes the connection (decisions 6 and 10; the owner answers
		// of 2026-12-03 on group 1, under decision 35).
		{"a Hello or an Open whose fields are not valid UTF-8", func(t testing.TB) {
			for _, tc := range []struct {
				field string
				peer  func(p *Peer)
			}{
				{"aiops.remote.handshake.Hello.diagnostics", func(p *Peer) { p.Release = "v0.9.\xff" }},
				{"aiops.remote.v0.Open.features", func(p *Peer) { p.Features = []string{"x-later", "x-\xc3"} }},
			} {
				var hellos, sessions atomic.Int32
				c := over(t, &plugin{
					hello:   func(context.Context, *handshake.Hello) (*handshake.Hello, error) { hellos.Add(1); return answer(), nil },
					session: func(s session) error { sessions.Add(1); return drain(s, nil) },
				}, Timings{})
				p := row(nil)
				tc.peer(&p)
				err := c.Handshake(timeout(t, 5*time.Second), p)
				if err == nil || !strings.Contains(err.Error(), tc.field) || !strings.Contains(err.Error(), "not valid UTF-8") || hellos.Load() != 0 || sessions.Load() != 0 || !closed(c) {
					t.Errorf("a Handshake whose field %s is not valid UTF-8: %v, %d Hello and %d sessions served, closed: %v; want a refusal that names the field, nothing sent and the connection closed",
						tc.field, err, hellos.Load(), sessions.Load(), closed(c))
				}
			}
		}},
		// An Identify that does not come within the handshake bound fails the handshake
		// (decision 16), and the connection closes once the plugin has read the Bye.
		{"an Identify that does not come", func(t testing.TB) {
			c := over(t, &plugin{session: func(s session) error { return drain(s, nil) }}, Timings{Handshake: 300 * time.Millisecond})
			start := time.Now()
			err := c.Handshake(context.Background(), row(nil))
			if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took < 250*time.Millisecond || took > 2*time.Second || !ended(c, time.Second) {
				t.Errorf("an Identify that does not come: %v after %v; want the bound of 300ms passed, closed", err, took)
			}
		}},
		// Activate carries the activation, the generation and the config, and returns
		// when Activated comes with no error; an Activated with an error, or none within
		// the load deadline that it is given, fails and ends the session (decisions 9 and
		// 16).
		{"Activate", func(t testing.TB) {
			got := make(chan *remotev0.Activate, 1)
			c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
				a, err := activate(s, ok0)
				got <- a
				if err != nil {
					return err
				}
				return drain(s, nil)
			})}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{"a":1}`)); err != nil {
				t.Errorf("an Activated with no error: %v", err)
			}
			if a := next(t, got); a.GetActivation().GetEpoch() != 7 || a.GetGeneration() != "g1" || string(a.GetConfig()) != `{"a":1}` {
				t.Errorf("Activate: %v", a)
			}

			frames := make(chan *remotev0.KernelFrame, 8)
			c = over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
				if _, err := activate(s, &remotev0.Status{Code: uint32(codes.Unknown), Message: "apply failed"}); err != nil {
					return err
				}
				return drain(s, frames)
			})}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`))
			if f := next(t, frames); err == nil || err.Error() != "apply failed" || f.GetBye() == nil || !ended(c, time.Second) {
				t.Errorf("an Activated with an error: %v, then %v; want the error, Bye and the end of the session", err, f)
			}

			c = over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error { return drain(s, nil) })}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			err = c.Activate(timeout(t, 300*time.Millisecond), "g1", []byte(`{}`))
			if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took > 2*time.Second || !ended(c, time.Second) {
				t.Errorf("no Activated within the load deadline of 300ms: %v after %v; want the deadline passed and the end of the session", err, took)
			}
		}},
		// The reader hands an answer on before it ends the session at the end of the stream
		// that follows it, so an Activated that came is read, OK or with an error, also where
		// the step of Activate reaches its wait only once the session has ended, as load
		// holds it after its send (decision 9). The context of each Activate holds the step
		// there by its Done until the session has ended, and each of sixteen rounds would
		// read the end at random were the Activated not read first.
		{"an Activated that came before the end of the stream", func(t testing.TB) {
			for _, st := range []*remotev0.Status{ok0, {Code: uint32(codes.FailedPrecondition), Message: "apply failed"}} {
				for i := range 16 {
					c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
						_, err := activate(s, st)
						return err // the stream ends at once after the Activated
					})}, Timings{})
					if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
						t.Fatal(err)
					}
					err := c.Activate(heldUntil{timeout(t, 5*time.Second), c.Done()}, "g1", []byte(`{}`))
					if want := st.GetMessage(); want == "" && err != nil || want != "" && (!isStatus(err, codes.FailedPrecondition, "") || !strings.HasSuffix(err.Error(), ": "+want)) {
						t.Fatalf("round %d: an Activated with %q, then the end of the stream: %v, want the Activated read", i+1, want, err)
					}
				}
			}
		}},
		// The reader hands an Identify on before it ends the session for an end of the
		// stream that follows it, so an Identify that the kernel side refuses, and that the
		// plugin follows at once with the end of the stream, is read as that refusal and not
		// as a lost session: one over a bound, one unlike the kept manifest and one that the
		// verdict denies (decisions 6, 7, 18 and 19). A stats handler of the kernel's
		// connection holds the step that sends Open, once Open is written, until the session
		// has ended, so the handshake reaches its wait only then, and each of sixteen rounds
		// would read the end at random were the Identify not read first.
		{"a refused Identify, then the end of the stream", func(t testing.TB) {
			for _, tc := range []struct {
				what   string
				id     func(*remotev0.Identify)
				denied bool
				code   codes.Code
				reason string
			}{
				{"an Identify over a bound", func(id *remotev0.Identify) { id.Version = strings.Repeat("1", 65) }, false, codes.ResourceExhausted, remote.ReasonBound},
				{"an Identify unlike the kept manifest", func(id *remotev0.Identify) { id.Plugin = "acme/other" }, false, codes.InvalidArgument, remote.ReasonProtocol},
				{"an Identify that the verdict denies", func(*remotev0.Identify) {}, true, codes.FailedPrecondition, remote.ReasonGateCheck3},
			} {
				for i := range 16 {
					id := identify()
					tc.id(id)
					var c *Conn
					c = over(t, &plugin{session: script(id, func(session, *remotev0.Open) error { return nil })}, Timings{},
						grpc.WithStatsHandler(heldAfterOpen{func() <-chan struct{} { return c.claimed }}))
					p := row(nil)
					if tc.denied {
						p.Verdict = func(context.Context, Identity) error { return errors.New("denied") }
					}
					if err := c.Handshake(timeout(t, 5*time.Second), p); !isStatus(err, tc.code, tc.reason) || errors.Is(err, ErrLost) {
						t.Fatalf("%s, round %d, then the end of the stream: %v, want %v with %s", tc.what, i+1, err, tc.code, tc.reason)
					}
				}
			}
		}},
		// A step whose bound has passed ends the session with its Bye, which the plugin gets
		// within Timings.Pong of that bound: no Identify within the handshake bound, no
		// Activated within the load deadline and no Deactivated within the bound of
		// Deactivate (decisions 10, 16 and 17; reading 1 of the addition of 2026-12-01 under
		// decision 35). The plugin reads the frames of the kernel only once the step has
		// returned, so a Bye cut at the bound never reaches it in any of sixteen rounds.
		{"the Bye of a step whose bound has passed", func(t testing.TB) {
			shake := func(c *Conn) error { return c.Handshake(timeout(t, 5*time.Second), row(nil)) }
			for _, step := range []struct {
				what string
				tm   Timings
				// until reads the frames of the kernel up to the request that gets no answer.
				until func(s session) error
				run   func(c *Conn) error
				bye   codes.Code
			}{
				{"no Identify within the handshake bound", Timings{Handshake: 100 * time.Millisecond},
					func(s session) error { _, err := s.Recv(); return err },
					func(c *Conn) error { return c.Handshake(context.Background(), row(nil)) }, codes.DeadlineExceeded},
				{"no Activated within the load deadline", Timings{},
					script(identify(), func(s session, _ *remotev0.Open) error { _, err := s.Recv(); return err }),
					func(c *Conn) error {
						if err := shake(c); err != nil {
							return err
						}
						return c.Activate(timeout(t, 100*time.Millisecond), "g1", []byte(`{}`))
					}, codes.DeadlineExceeded},
				{"no Deactivated within its bound", Timings{Deactivate: 100 * time.Millisecond},
					script(identify(), func(s session, _ *remotev0.Open) error {
						if _, err := activate(s, ok0); err != nil {
							return err
						}
						_, err := s.Recv()
						return err
					}),
					func(c *Conn) error {
						if err := shake(c); err != nil {
							return err
						}
						if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
							return err
						}
						return c.Deactivate(timeout(t, 5*time.Second))
					}, codes.OK},
			} {
				for i := range 16 {
					var reached atomic.Bool // the plugin read the request
					returned, frames := make(chan struct{}), make(chan *remotev0.KernelFrame, 8)
					c := over(t, &plugin{session: func(s session) error {
						if err := step.until(s); err != nil {
							close(frames)
							return err
						}
						reached.Store(true)
						<-returned
						return drain(s, frames)
					}}, step.tm)
					err := step.run(c)
					close(returned)
					got := all(frames)
					if reached.Load() && (!errors.Is(err, context.DeadlineExceeded) || len(got) != 1 || got[0].GetBye() == nil || got[0].GetBye().GetStatus().GetCode() != uint32(step.bye)) {
						t.Fatalf("%s, round %d: %v, then the frames %v; want the bound passed and its Bye with %v", step.what, i+1, err, got, step.bye)
					}
				}
			}
		}},
		// A generation that is not valid UTF-8 is refused before the send, with an error
		// that names the field: no Activate is sent, the activation is not ACTIVE on the
		// wire, and the session stays, so a Deactivate after it sends the Bye alone
		// (decisions 9 and 10; the owner answers of 2026-12-03 on group 1, under decision 35).
		{"a generation that is not valid UTF-8", func(t testing.TB) {
			frames := make(chan *remotev0.KernelFrame, 8)
			c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error { return drain(s, frames) })}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			err := c.Activate(timeout(t, 5*time.Second), "g\xff1", []byte(`{}`))
			if err == nil || !strings.Contains(err.Error(), "aiops.remote.v0.Activate.generation") || !strings.Contains(err.Error(), "not valid UTF-8") || ended(c, 200*time.Millisecond) {
				t.Errorf("an Activate whose generation is not valid UTF-8: %v, the session %v; want a refusal that names the field and the session kept", err, c.Err())
			}
			if err := c.Deactivate(timeout(t, 5*time.Second)); err != nil || !closed(c) {
				t.Errorf("a Deactivate after it: %v, closed: %v; want nil and closed", err, closed(c))
			}
			if got := all(frames); len(got) != 1 || got[0].GetBye().GetStatus().GetMessage() != "deactivated" {
				t.Errorf("the frames of the kernel after Open: %v, want the Bye of the Deactivate alone", got)
			}
		}},
		// The activation has the load deadline (decision 16), which a context with no
		// deadline does not carry: such an Activate is refused before the send with
		// ErrNoDeadline, as a call is. No Activate is sent, the activation is not ACTIVE on
		// the wire, and the session stays, so a Deactivate after it sends the Bye alone.
		{"an Activate whose context has no deadline", func(t testing.TB) {
			frames := make(chan *remotev0.KernelFrame, 8)
			c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error { return drain(s, frames) })}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- c.Activate(context.Background(), "g1", []byte(`{}`)) }()
			var err error
			select {
			case err = <-done:
			case <-time.After(2 * time.Second):
				c.Close()
				t.Fatalf("an Activate whose context has no deadline has not returned after 2s: %v", <-done)
			}
			if !errors.Is(err, ErrNoDeadline) || ended(c, 200*time.Millisecond) {
				t.Errorf("an Activate whose context has no deadline: %v, the session %v; want ErrNoDeadline and the session kept", err, c.Err())
			}
			if err := c.Deactivate(timeout(t, 5*time.Second)); err != nil || !closed(c) {
				t.Errorf("a Deactivate after it: %v, closed: %v; want nil and closed", err, closed(c))
			}
			if got := all(frames); len(got) != 1 || got[0].GetBye().GetStatus().GetMessage() != "deactivated" {
				t.Errorf("the frames of the kernel after Open: %v, want the Bye of the Deactivate alone", got)
			}
		}},
		// A Register, an Unregister and a Callback count only for the activation of the
		// session while it is ACTIVE on the wire: before Activate, with another epoch or
		// replica, and after Deactivate, a Register is refused with inactive-effect and
		// the others with inactive (decision 9).
		{"another activation", func(t testing.TB) {
			early, ready := make(chan struct{}), make(chan struct{})
			out := make(chan []*remotev0.Status, 1)
			c := over(t, &plugin{session: script(identify(), func(s session, o *remotev0.Open) error {
				id := o.Activation
				var got []*remotev0.Status
				send := func(f *remotev0.PluginFrame) error {
					st, err := result(s, f)
					got = append(got, st)
					return err
				}
				defer func() { out <- got }()
				if err := send(register(id, 1)); err != nil {
					return err
				}
				close(early)
				if _, err := activate(s, ok0); err != nil {
					return err
				}
				for _, f := range []*remotev0.PluginFrame{register(another(id, 6, 0), 2), register(another(id, 7, 1), 3),
					unregister(another(id, 6, 0), 1), callback(another(id, 6, 0), 1), register(id, 4)} {
					if err := send(f); err != nil {
						return err
					}
				}
				close(ready)
				f, err := s.Recv()
				if err != nil || f.GetDeactivate() == nil {
					return errors.New("no Deactivate")
				}
				for _, f := range []*remotev0.PluginFrame{register(id, 5), unregister(id, 4), callback(id, 2)} {
					if err := send(f); err != nil {
						return err
					}
				}
				s.Send(&remotev0.PluginFrame{Id: 3, Re: f.Id, Message: &remotev0.PluginFrame_Deactivated{Deactivated: &remotev0.Deactivated{Activation: id}}})
				return drain(s, nil)
			})}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			next(t, early)
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ready:
			case <-time.After(5 * time.Second):
			}
			c.Deactivate(timeout(t, 5*time.Second))
			ie, in := "FailedPrecondition/inactive-effect", "FailedPrecondition/inactive"
			want := []string{ie, ie, ie, in, in, "OK/", ie, in, in}
			if got := codesOf(next(t, out)); !slices.Equal(got, want) {
				t.Errorf("the Results of the plugin's messages:\n%v, want\n%v", got, want)
			}
		}},
		// The 257th registration of one activation is refused with bound and the session
		// stays; one less held makes room again (decision 19).
		{"the bound on registrations", func(t testing.TB) {
			p, out := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
				var got []*remotev0.Status
				for e := uint64(1); e <= 257; e++ {
					st, err := result(s, register(id, e))
					if err != nil {
						return got, err
					}
					got = append(got, st)
				}
				for _, f := range []*remotev0.PluginFrame{unregister(id, 1), register(id, 258)} {
					st, err := result(s, f)
					if err != nil {
						return got, err
					}
					got = append(got, st)
				}
				return got, nil
			})
			c := over(t, p, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			got := codesOf(next(t, out))
			want := append(slices.Repeat([]string{"OK/"}, 256), "ResourceExhausted/bound", "OK/", "OK/")
			if !slices.Equal(got, want) || c.Err() != nil {
				t.Errorf("257 registrations, an Unregister and one more: %d Results, the last four %v, the session %v; want 256 OK, bound, OK, OK and the session kept", len(got), got[max(0, len(got)-4):], c.Err())
			}
		}},
		// The kernel side keeps the highest effect id of the activation and the ids that it
		// holds, and no record of an id once unregistered: registrations, each followed by
		// its Unregister, without end keep the session and leave no id kept. The first id
		// of an activation has no id before it, so 0 is one (decisions 8 and 19; the bullet
		// on effect ids of the addition of 2026-12-01 under decision 35).
		{"the effect ids that the kernel side keeps", func(t testing.TB) {
			p, out := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
				var got []*remotev0.Status
				for e := uint64(0); e < 300; e++ {
					for _, f := range []*remotev0.PluginFrame{register(id, e), unregister(id, e)} {
						st, err := result(s, f)
						if err != nil {
							return got, err
						}
						got = append(got, st)
					}
				}
				return got, nil
			})
			c := over(t, p, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			got := codesOf(next(t, out))
			c.mu.Lock()
			n := len(c.held)
			c.mu.Unlock()
			if !slices.Equal(got, slices.Repeat([]string{"OK/"}, 600)) || c.Err() != nil || n != 0 {
				t.Errorf("300 registrations, each unregistered: %d Results, the session %v, %d ids kept; want 600 OK, the session kept and no id kept", len(got), c.Err(), n)
			}
		}},
		// The 65th callback in flight is refused with bound and the session stays; each
		// callback is answered with the caller's payload (decisions 13 and 19).
		{"the bound on callbacks in flight", func(t testing.TB) {
			release := make(chan struct{})
			p, out := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
				for n := uint64(1); n <= 65; n++ {
					if err := s.Send(callback(id, n)); err != nil {
						return nil, err
					}
				}
				var got []*remotev0.Status
				for len(got) < 65 {
					f, err := s.Recv()
					if err != nil {
						return got, err
					}
					if r := f.GetResult(); r != nil {
						if len(got) == 0 {
							close(release)
						}
						if r.GetStatus().GetCode() == 0 && string(r.Payload) != "answer" {
							return got, errors.New("a callback answered with " + string(r.Payload))
						}
						got = append(got, r.GetStatus())
					}
				}
				return got, nil
			})
			c := over(t, p, Timings{})
			r := row(nil)
			r.Callback = func(ctx context.Context, cb *remotev0.Callback) ([]byte, error) {
				select {
				case <-release:
					return []byte("answer"), nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			if err := c.Handshake(timeout(t, 5*time.Second), r); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			got := codesOf(next(t, out))
			want := append([]string{"ResourceExhausted/bound"}, slices.Repeat([]string{"OK/"}, 64)...)
			if !slices.Equal(got, want) || c.Err() != nil {
				t.Errorf("65 callbacks in flight: %v, the session %v; want bound first, then 64 OK, and the session kept", got, c.Err())
			}
		}},
		// A callback is in flight until its Result is sent, so one whose answer waits for
		// the window of a plugin that reads no Result still counts: once the caller has
		// answered 64 such callbacks, the reader refuses the next with bound, the kernel side
		// holds no more than 64, each a goroutine and its answer, however many the plugin
		// sends, and the session stays (decision 19).
		{"the bound on callbacks whose answers wait to be sent", func(t testing.TB) {
			const sent = 100
			answered, read := make(chan struct{}), make(chan struct{})
			p, out := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
				for n := uint64(1); n <= sent; n++ {
					if n == remote.CallbacksInFlight+1 {
						<-answered
					}
					if err := s.Send(callback(id, n)); err != nil {
						return nil, err
					}
				}
				<-read
				var got []*remotev0.Status
				for len(got) < sent {
					f, err := s.Recv()
					if err != nil {
						return got, err
					}
					if r := f.GetResult(); r != nil {
						got = append(got, r.GetStatus())
					}
				}
				return got, nil
			})
			// A window of 64 KiB that does not grow, which one answer fills.
			p.server = []grpc.ServerOption{grpc.StaticStreamWindowSize(1 << 16)}
			c := over(t, p, Timings{Pong: 30 * time.Second})
			var calls atomic.Int32
			r := row(nil)
			r.Callback = func(context.Context, *remotev0.Callback) ([]byte, error) {
				if calls.Add(1) == remote.CallbacksInFlight {
					close(answered)
				}
				return make([]byte, 1<<16), nil
			}
			before := goroutines("kernelside.(*Conn).callback.func")
			if err := c.Handshake(timeout(t, 5*time.Second), r); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			// Once it refuses a callback the reader waits to send that refusal and takes no
			// more; 3 s is more than the reader takes to hand all 100 to the caller.
			for end := time.Now().Add(3 * time.Second); goroutines("kernelside.(*Conn).callback(", "kernelside.(*Conn).lock(") == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			}
			held := goroutines("kernelside.(*Conn).callback.func") - before
			close(read)
			got := codesOf(next(t, out))
			bound := len(slices.DeleteFunc(slices.Clone(got), func(s string) bool { return s != "ResourceExhausted/bound" }))
			ok := len(slices.DeleteFunc(slices.Clone(got), func(s string) bool { return s != "OK/" }))
			if held > remote.CallbacksInFlight || bound == 0 || bound+ok != sent || c.Err() != nil {
				t.Errorf("%d callbacks whose answers wait for the window of a plugin that reads no Result: %d held at once, %d answered bound and %d OK of %d Results, the session %v; want at most 64 held, at least one bound, the others OK, and the session kept",
					sent, held, bound, ok, len(got), c.Err())
			}
		}},
		// A caller's answer to a callback that would make its Result pass 4 MiB, a payload
		// or the text of an error, is not sent: the kernel side answers that callback with
		// bound and no payload, and the session stays (decision 19 and its note of
		// 2026-12-02).
		{"a callback answer over the bound", func(t testing.TB) {
			var payloads []string
			p, out := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
				var got []*remotev0.Status
				for n, method := range []string{"Big", "BigError", "Ask"} {
					f := callback(id, uint64(n+1))
					f.GetCallback().Method = method
					if err := s.Send(f); err != nil {
						return got, err
					}
					r, err := s.Recv()
					if err != nil {
						return got, err
					}
					payloads = append(payloads, string(r.GetResult().GetPayload()))
					got = append(got, r.GetResult().GetStatus())
				}
				return got, nil
			})
			c := over(t, p, Timings{})
			r := row(nil)
			r.Callback = func(_ context.Context, cb *remotev0.Callback) ([]byte, error) {
				switch cb.Method {
				case "Big":
					return make([]byte, remote.MessageBytes), nil
				case "BigError":
					return nil, errors.New(strings.Repeat("x", remote.MessageBytes))
				}
				return []byte("answer"), nil
			}
			if err := c.Handshake(timeout(t, 5*time.Second), r); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			got := codesOf(next(t, out))
			if want := []string{"ResourceExhausted/bound", "ResourceExhausted/bound", "OK/"}; !slices.Equal(got, want) || !slices.Equal(payloads, []string{"", "", "answer"}) || c.Err() != nil {
				t.Errorf("a callback answered with 4 MiB, one answered with an error of 4 MiB, then one of 6 bytes: %v, the session %v; want bound with no payload twice, then OK, and the session kept", got, c.Err())
			}
		}},
		// The text of a caller's refusal of a Register, an Unregister or a Callback crosses
		// as the message of the status of its Result, and the session stays (decisions 10
		// and 13). A string field of the message Status holds valid UTF-8 alone, so each byte
		// of the text that is not valid UTF-8 crosses as U+FFFD.
		{"a refusal whose text is not valid UTF-8", func(t testing.TB) {
			refused := errors.New("refused: \xff")
			r := row(nil)
			r.Register = func(_ context.Context, reg *remotev0.Register) error {
				if reg.EffectId == 1 {
					return refused
				}
				return nil
			}
			r.Unregister = func(context.Context, uint64) error { return refused }
			r.Callback = func(context.Context, *remotev0.Callback) ([]byte, error) { return nil, refused }
			p, out := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
				var got []*remotev0.Status
				for _, f := range []*remotev0.PluginFrame{register(id, 1), register(id, 2), unregister(id, 2), callback(id, 1)} {
					st, err := result(s, f)
					if err != nil {
						return got, err
					}
					got = append(got, st)
				}
				return got, nil
			})
			c := over(t, p, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), r); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, st := range next(t, out) {
				got = append(got, codes.Code(st.GetCode()).String()+": "+st.GetMessage())
			}
			want := []string{"Unknown: refused: \uFFFD", "OK: ", "Unknown: refused: \uFFFD", "Unknown: refused: \uFFFD"}
			if !slices.Equal(got, want) || c.Err() != nil {
				t.Errorf("a Register, an Unregister and a Callback refused with a text that is not valid UTF-8: %q, the session %v; want %q and the session kept", got, c.Err(), want)
			}
		}},
		// A refusal of a hook and a callback answer with an error whose text is not valid
		// UTF-8 keep their code and their reason: only the text changes, with U+FFFD for
		// each byte that is not valid UTF-8, as grpc-go writes the message of the status of
		// a call, and the session stays (decisions 10 and 13, the second owner answers of
		// 2026-12-02 on group 1).
		{"a refusal with a reason whose text is not valid UTF-8", func(t testing.TB) {
			r := row(nil)
			r.Register = func(context.Context, *remotev0.Register) error {
				return remote.Status{Code: codes.PermissionDenied, Reason: remote.ReasonGateCheck9, Message: "hook: \xff\xfe."}.Err()
			}
			r.Callback = func(context.Context, *remotev0.Callback) ([]byte, error) {
				return nil, remote.Status{Code: codes.FailedPrecondition, Reason: remote.ReasonInactive, Message: "answer: \xe2\x82"}.Err()
			}
			p, out := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
				var got []*remotev0.Status
				for _, f := range []*remotev0.PluginFrame{register(id, 1), callback(id, 1)} {
					st, err := result(s, f)
					if err != nil {
						return got, err
					}
					got = append(got, st)
				}
				return got, nil
			})
			c := over(t, p, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), r); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, st := range next(t, out) {
				got = append(got, codes.Code(st.GetCode()).String()+"/"+st.GetReason()+": "+st.GetMessage())
			}
			want := []string{"PermissionDenied/gate-check-9: hook: \uFFFD\uFFFD.", "FailedPrecondition/inactive: answer: \uFFFD\uFFFD"}
			if !slices.Equal(got, want) || c.Err() != nil {
				t.Errorf("a Register and a Callback refused with a code, a reason and a text that is not valid UTF-8: %q, the session %v; want %q and the session kept", got, c.Err(), want)
			}
		}},
		// A frame over 4 MiB ends the session with bound, as a failure and not a loss
		// (decision 19).
		{"a frame over the bound", func(t testing.TB) {
			p, _ := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
				f := register(id, 1)
				f.GetRegister().GetContribution().Spec = make([]byte, remote.MessageBytes)
				return nil, s.Send(f)
			})
			c := over(t, p, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`))
			if !ended(c, 5*time.Second) || !isStatus(c.Err(), codes.ResourceExhausted, remote.ReasonBound) || errors.Is(c.Err(), ErrLost) {
				t.Errorf("a frame over 4 MiB: the session %v; want it ended with bound, not lost", c.Err())
			}
		}},
		// A frame of a kind that the kernel does not know gets a Result with unknown and
		// changes nothing; unknown fields and feature names are ignored (decision 8).
		{"unknown frames, fields and features", func(t testing.TB) {
			unknown := protowire.AppendBytes(protowire.AppendTag(nil, 99, protowire.BytesType), []byte("later"))
			id := identify()
			id.Features = []string{"x-unknown"}
			id.ProtoReflect().SetUnknown(unknown)
			out := make(chan []*remotev0.Status, 1)
			c := over(t, &plugin{session: script(id, func(s session, o *remotev0.Open) error {
				if _, err := activate(s, ok0); err != nil {
					return err
				}
				odd := &remotev0.PluginFrame{Id: 40}
				odd.ProtoReflect().SetUnknown(unknown)
				reg := register(o.Activation, 1)
				reg.GetRegister().ProtoReflect().SetUnknown(unknown)
				var got []*remotev0.Status
				for _, f := range []*remotev0.PluginFrame{odd, reg} {
					st, err := result(s, f)
					if err != nil {
						return err
					}
					got = append(got, st)
				}
				out <- got
				return drain(s, nil)
			})}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatalf("an Identify with an unknown field and feature name: %v", err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			if got := codesOf(next(t, out)); !slices.Equal(got, []string{"Unimplemented/unknown", "OK/"}) || c.Err() != nil {
				t.Errorf("a frame of an unknown kind, then a Register with an unknown field: %v, the session %v; want unknown, OK and the session kept", got, c.Err())
			}
		}},
		// The kernel sends a Ping every Timings.Ping; a Pong that does not come within
		// Timings.Pong is a lost session, and a plugin that answers keeps it (decision 16).
		{"the liveness check", func(t testing.TB) {
			pongs := func(s session) error {
				for {
					f, err := s.Recv()
					if err != nil {
						return nil
					}
					if f.GetPing() != nil {
						s.Send(&remotev0.PluginFrame{Re: f.Id, Message: &remotev0.PluginFrame_Pong{Pong: &remotev0.Pong{}}})
					}
				}
			}
			tm := Timings{Ping: 50 * time.Millisecond, Pong: 100 * time.Millisecond}
			c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error { return pongs(s) })}, tm)
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			if ended(c, 500*time.Millisecond) {
				t.Errorf("a plugin that answers each Ping: the session ended with %v", c.Err())
			}
			c = over(t, &plugin{session: script(identify(), nil)}, tm)
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			if !ended(c, 2*time.Second) || !errors.Is(c.Err(), ErrLost) {
				t.Errorf("a plugin that answers no Ping: the session %v, want it lost", c.Err())
			}
		}},
		// UpdateConfig carries the committed config whole; a ConfigUpdated with no error
		// keeps the session, and one with an error, or none within Timings.UpdateConfig,
		// gets Bye and ends the session as lost, so that the proxy dials again (decisions
		// 16 and 59).
		{"UpdateConfig", func(t testing.TB) {
			for _, tc := range []struct {
				what   string
				answer *remotev0.Status // nil: no answer
				fails  bool
			}{
				{"an answer with no error", ok0, false},
				{"an answer with an error", &remotev0.Status{Code: uint32(codes.Unknown), Message: "refused"}, true},
				{"no answer", nil, true},
			} {
				updates := make(chan *remotev0.UpdateConfig, 1)
				frames := make(chan *remotev0.KernelFrame, 8)
				c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
					if _, err := activate(s, ok0); err != nil {
						return err
					}
					f, err := s.Recv()
					if err != nil {
						return err
					}
					updates <- f.GetUpdateConfig()
					if tc.answer != nil {
						s.Send(&remotev0.PluginFrame{Id: 3, Re: f.Id, Message: &remotev0.PluginFrame_ConfigUpdated{ConfigUpdated: &remotev0.ConfigUpdated{Activation: f.GetUpdateConfig().Activation, Status: tc.answer}}})
					}
					return drain(s, frames)
				})}, Timings{UpdateConfig: 200 * time.Millisecond})
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
					t.Fatal(err)
				}
				if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				err := c.UpdateConfig(timeout(t, 5*time.Second), []byte(`{"a":2}`))
				took := time.Since(start)
				if u := next(t, updates); u.GetActivation().GetEpoch() != 7 || string(u.GetConfig()) != `{"a":2}` {
					t.Errorf("%s: UpdateConfig %v, want the activation and the config", tc.what, u)
				}
				if !tc.fails {
					if err != nil || c.Err() != nil {
						t.Errorf("%s: %v, the session %v; want no error and the session kept", tc.what, err, c.Err())
					}
					continue
				}
				if f := next(t, frames); !errors.Is(err, ErrLost) || f.GetBye() == nil || !ended(c, time.Second) || !errors.Is(c.Err(), ErrLost) || took > 2*time.Second {
					t.Errorf("%s: %v after %v, then %v, the session %v; want Bye and the session lost", tc.what, err, took, f, c.Err())
				}
			}
		}},
		// Deactivate waits for Deactivated no longer than the smaller of Timings.Deactivate
		// and half the dispose deadline, and closes whether or not the answer came, once the
		// plugin has read the Bye where no answer came; Bye is the last frame of the kernel
		// (decisions 8, 16 and 17).
		{"Deactivate", func(t testing.TB) {
			for _, tc := range []struct {
				what           string
				answers        bool
				dispose        time.Duration
				least, longest time.Duration
			}{
				{"a plugin that answers", true, 10 * time.Second, 0, 300 * time.Millisecond},
				{"no answer, within its bound", false, 10 * time.Second, 350 * time.Millisecond, time.Second},
				{"no answer, within half the dispose deadline", false, 200 * time.Millisecond, 80 * time.Millisecond, 300 * time.Millisecond},
			} {
				frames := make(chan *remotev0.KernelFrame, 8)
				c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
					if _, err := activate(s, ok0); err != nil {
						return err
					}
					f, err := s.Recv()
					if err != nil {
						return err
					}
					frames <- f
					if tc.answers {
						s.Send(&remotev0.PluginFrame{Id: 3, Re: f.Id, Message: &remotev0.PluginFrame_Deactivated{Deactivated: &remotev0.Deactivated{Activation: f.GetDeactivate().Activation}}})
					}
					return drain(s, frames)
				})}, Timings{Deactivate: 400 * time.Millisecond})
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
					t.Fatal(err)
				}
				if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				err := c.Deactivate(timeout(t, tc.dispose))
				took := time.Since(start)
				if (err == nil) != tc.answers || (!tc.answers && !errors.Is(err, context.DeadlineExceeded)) || took < tc.least || took > tc.longest || !ended(c, time.Second) || !errors.Is(c.Err(), ErrClosed) {
					t.Errorf("%s: %v after %v, the session %v; want the end within [%v, %v] and closed", tc.what, err, took, c.Err(), tc.least, tc.longest)
				}
				// A plugin that ignores Deactivate gets Bye if it is still read at the bound.
				got := all(frames)
				if len(got) < 1 || got[0].GetDeactivate().GetActivation().GetEpoch() != 7 || len(got) > 2 || tc.answers && len(got) != 2 || len(got) == 2 && got[1].GetBye() == nil {
					t.Errorf("%s: the frames of the kernel after Activate: %v, want Deactivate, then Bye last", tc.what, got)
				}
			}
		}},
		// A session on which no Activate was sent holds no activation to deactivate:
		// Deactivate sends no Deactivate and waits for no Deactivated, and ends the session
		// at once with its Bye, OK with the message deactivated, the one frame after Open
		// (decisions 8, 9 and 17; the owner answers of 2026-12-03 on group 1, under decision
		// 35). The plugin answers a Deactivate as sdk/remotehost does when it holds no
		// activation, with a Result with protocol, which no Deactivated follows.
		{"a Deactivate when no Activate was sent", func(t testing.TB) {
			frames := make(chan *remotev0.KernelFrame, 8)
			c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
				defer close(frames)
				for {
					f, err := s.Recv()
					if err != nil {
						return nil
					}
					frames <- f
					if f.GetDeactivate() != nil {
						s.Send(&remotev0.PluginFrame{Id: 2, Re: f.Id, Message: &remotev0.PluginFrame_Result{Result: &remotev0.Result{
							Status: &remotev0.Status{Code: uint32(codes.InvalidArgument), Reason: remote.ReasonProtocol, Message: "a Deactivate of an activation that it does not hold"}}}})
					}
				}
			})}, Timings{Deactivate: 2 * time.Second})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			err := c.Deactivate(timeout(t, 10*time.Second))
			if took := time.Since(start); err != nil || took > time.Second || !closed(c) || !errors.Is(c.Err(), ErrClosed) {
				t.Errorf("a Deactivate with no Activate sent: %v after %v, the session %v; want nil at once, with no wait of 2s for a Deactivated, and the session closed", err, took, c.Err())
			}
			got := all(frames)
			if len(got) != 1 || got[0].GetBye() == nil || got[0].GetBye().GetStatus().GetCode() != uint32(codes.OK) || got[0].GetBye().GetStatus().GetMessage() != "deactivated" {
				t.Errorf("the frames of the kernel after Open: %v, want the Bye OK with the message deactivated alone", got)
			}
		}},
		// Each Register, Unregister and Callback that the kernel side accepts is handed
		// to the caller, whose refusal crosses with its own status, so the proxy names its
		// checks (decisions 9 and 13).
		{"the messages handed to the caller", func(t testing.TB) {
			var mu sync.Mutex
			var registered, unregistered []uint64
			var asked atomic.Value
			r := row(nil)
			r.Register = func(_ context.Context, reg *remotev0.Register) error {
				mu.Lock()
				defer mu.Unlock()
				registered = append(registered, reg.EffectId)
				if reg.EffectId == 2 {
					return remote.Status{Code: codes.PermissionDenied, Reason: remote.ReasonGateCheck9, Message: "the manifest lists no such registry"}.Err()
				}
				return nil
			}
			r.Unregister = func(_ context.Context, effect uint64) error {
				mu.Lock()
				defer mu.Unlock()
				unregistered = append(unregistered, effect)
				return nil
			}
			r.Callback = func(ctx context.Context, cb *remotev0.Callback) ([]byte, error) {
				d, _ := ctx.Deadline()
				asked.Store(time.Until(d))
				return []byte("answer:" + cb.Method), nil
			}
			payloads := make(chan string, 1)
			p, out := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
				var got []*remotev0.Status
				for _, f := range []*remotev0.PluginFrame{register(id, 1), register(id, 2), unregister(id, 1)} {
					st, err := result(s, f)
					if err != nil {
						return got, err
					}
					got = append(got, st)
				}
				cb := callback(id, 1)
				cb.GetCallback().TimeoutMs = 1500
				if err := s.Send(cb); err != nil {
					return got, err
				}
				f, err := s.Recv()
				if err != nil {
					return got, err
				}
				payloads <- string(f.GetResult().GetPayload())
				return append(got, f.GetResult().GetStatus()), nil
			})
			c := over(t, p, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), r); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			got := codesOf(next(t, out))
			if want := []string{"OK/", "PermissionDenied/gate-check-9", "OK/", "OK/"}; !slices.Equal(got, want) {
				t.Errorf("the Results: %v, want %v", got, want)
			}
			left, _ := asked.Load().(time.Duration)
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(registered, []uint64{1, 2}) || !slices.Equal(unregistered, []uint64{1}) || next(t, payloads) != "answer:Ask" || left <= time.Second || left > 1500*time.Millisecond {
				t.Errorf("handed to the caller: registered %v, unregistered %v, a callback with %v of its deadline left", registered, unregistered, left)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { marks.Run(t, tc.name, tc.run) })
	}
}
