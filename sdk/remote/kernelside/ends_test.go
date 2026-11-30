package kernelside

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// endMarks marks the cases that the kernel side passes once it reads the reason of a
// refusal, bounds the opening of the session and each frame it sends by their own
// deadlines, holds the session to the connection of its Hello, answers Identify with its
// id and refuses a callback whose deadline has passed (ADR-063 decision 29).
var endMarks = expectfail.Set{
	"a Hello refused with no reason":                    "the kernel side reads the reason of a refusal from its trailer (ADR-041 decisions 10 and 61)",
	"a Hello refused with bound":                        "the kernel side reads the reason of a refusal from its trailer (ADR-041 decisions 10 and 61)",
	"a Hello refused with protocol":                     "the kernel side reads the reason of a refusal from its trailer (ADR-041 decisions 10 and 61)",
	"a session refused with no reason, and with bound":  "the kernel side reads the reason of a refusal from its trailer (ADR-041 decisions 10 and 61)",
	"a session refused with protocol":                   "the kernel side reads the reason of a refusal from its trailer (ADR-041 decisions 10 and 61)",
	"a session that does not open":                      "the opening of the session is not bounded by the handshake (ADR-041 decisions 16 and 52)",
	"a session on another connection than its Hello":    "the session is not held to the connection of its Hello (ADR-041 decisions 2 and 5)",
	"the answers to Identify":                           "Activate and the Bye of the handshake do not carry the id of Identify (ADR-041 decision 8)",
	"an Activate that the plugin does not read":         "a frame is sent within Timings.Pong, not its own deadline (ADR-041 decisions 16 and 17)",
	"an UpdateConfig that the plugin does not read":     "a frame is sent within Timings.Pong, not its own deadline (ADR-041 decisions 16 and 17)",
	"a Deactivate that the plugin does not read":        "a frame is sent within Timings.Pong, not its own deadline (ADR-041 decisions 16 and 17)",
	"a callback whose deadline has passed":              "a callback of timeout_ms 0 runs with no deadline (ADR-041 decision 16)",
	"a callback whose deadline does not fit a duration": "a callback of timeout_ms 0 runs with no deadline (ADR-041 decision 16)",
}

// refuse is the refusal of the plugin's server with code, and with reason in the trailer
// aiops-reason unless it is empty, as the transport refuses with none.
func refuse(set func(metadata.MD) error, code codes.Code, reason string) error {
	if reason != "" {
		set(metadata.Pairs(remote.MetadataReason, reason))
	}
	return status.Error(code, "refused")
}

// helloRefused is a plugin that refuses Hello with code and reason.
func helloRefused(code codes.Code, reason string) *plugin {
	return &plugin{hello: func(ctx context.Context, _ *handshake.Hello) (*handshake.Hello, error) {
		return nil, refuse(func(md metadata.MD) error { return grpc.SetTrailer(ctx, md) }, code, reason)
	}}
}

// sessionRefused is a plugin that answers Hello and refuses its session with code and
// reason before any frame.
func sessionRefused(code codes.Code, reason string) *plugin {
	return &plugin{session: func(s session) error {
		return refuse(func(md metadata.MD) error { s.SetTrailer(md); return nil }, code, reason)
	}}
}

// dialled are the plugins of dials, each the server of one dial in turn.
type dialled struct {
	stops []func() // each stops its server gracefully, as an instance that exits does
	dials atomic.Int32
}

// dials serves each of ps on a listener of its own and returns the kernel side over a
// connection whose n-th dial reaches the n-th plugin, with an address of its own; a dial
// past the last waits until its context ends.
func dials(t testing.TB, tm Timings, ps ...*plugin) (*Conn, *dialled) {
	t.Helper()
	d := &dialled{}
	var lis []*bufconn.Listener
	for _, p := range ps {
		l := bufconn.Listen(1 << 20)
		srv := grpc.NewServer()
		handshake.RegisterHandshakeServer(srv, p)
		remotev0.RegisterRemoteServer(srv, p)
		go srv.Serve(l)
		t.Cleanup(srv.Stop)
		lis, d.stops = append(lis, l), append(d.stops, srv.GracefulStop)
	}
	cc, err := grpc.NewClient("passthrough:///plugin", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			n := d.dials.Add(1)
			if int(n) > len(lis) {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			conn, err := lis[n-1].DialContext(ctx)
			return addrConn{conn, n}, err
		}))
	if err != nil {
		t.Fatal(err)
	}
	c := Over(cc, tm)
	t.Cleanup(func() { c.Close() })
	return c, d
}

// addrConn is a connection whose two addresses name its dial.
type addrConn struct {
	net.Conn
	n int32
}

type dialAddr string

func (a dialAddr) Network() string      { return "test" }
func (a dialAddr) String() string       { return string(a) }
func (c addrConn) LocalAddr() net.Addr  { return dialAddr(fmt.Sprint("kernel-", c.n)) }
func (c addrConn) RemoteAddr() net.Addr { return dialAddr(fmt.Sprint("plugin-", c.n)) }

// stopAfterHello is a plugin that answers Hello and stops its server gracefully, as an
// instance that exits does: the GOAWAY of its server reaches the kernel before the answer.
func stopAfterHello(stop *func()) *plugin {
	return &plugin{hello: func(context.Context, *handshake.Hello) (*handshake.Hello, error) {
		go (*stop)()
		time.Sleep(100 * time.Millisecond)
		return answer(), nil
	}}
}

// handshakeWithin runs Handshake and returns its error, or fails t when it has not
// returned within d, and closes the connection so that it does.
func handshakeWithin(t testing.TB, c *Conn, ctx context.Context, d time.Duration) (error, time.Duration) {
	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- c.Handshake(ctx, row(nil)) }()
	select {
	case err := <-done:
		return err, time.Since(start)
	case <-time.After(d):
		t.Errorf("Handshake has not returned after %v", d)
		c.Close()
		return <-done, time.Since(start)
	}
}

// silent answers Identify and, with activated, Activated at once, and then reads no
// frame of the kernel until the session ends, so the kernel's frames fill the window of
// the transport.
func silent(activated bool) *plugin {
	return &plugin{session: script(identify(), func(s session, o *remotev0.Open) error {
		if activated {
			s.Send(&remotev0.PluginFrame{Id: 2, Message: &remotev0.PluginFrame_Activated{Activated: &remotev0.Activated{Activation: o.Activation, Status: ok0}}})
		}
		<-s.Context().Done()
		return nil
	})}
}

// big is a config larger than the windows of the transport.
var big = []byte(`"` + string(make([]byte, 3<<20)) + `"`)

// How the kernel side ends a handshake and a session (ADR-041 decisions 2, 5, 8, 10, 16 to
// 19, 52, 61 and 65): it reads the reason of a refusal from the trailer aiops-reason and
// tells a refusal of the transport with RESOURCE_EXHAUSTED and no reason, a dial that got
// no session, from a bound; it opens the session within the bound of the handshake, on
// the connection of its Hello; it answers Identify with its id; and it sends each frame
// within the deadline of the step that sends it.
func TestEnds(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(t testing.TB)
	}{
		// A Hello that the transport refuses with RESOURCE_EXHAUSTED and no reason is a
		// dial that got no session, which the proxy dials again; a refusal of the plugin
		// with a reason is that refusal (decisions 10, 61 and 65).
		{"a Hello refused with no reason", func(t testing.TB) {
			c := over(t, helloRefused(codes.ResourceExhausted, ""), Timings{})
			err := c.Handshake(timeout(t, 5*time.Second), row(nil))
			if !errors.Is(err, ErrNoSession) || isStatus(err, codes.ResourceExhausted, remote.ReasonBound) || !closed(c) {
				t.Errorf("a Hello refused with RESOURCE_EXHAUSTED and no reason: %v; want ErrNoSession and the connection closed", err)
			}
		}},
		{"a Hello refused with bound", func(t testing.TB) {
			c := over(t, helloRefused(codes.ResourceExhausted, remote.ReasonBound), Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); !isStatus(err, codes.ResourceExhausted, remote.ReasonBound) || errors.Is(err, ErrNoSession) {
				t.Errorf("a Hello refused with bound: %v, want bound", err)
			}
		}},
		{"a Hello refused with protocol", func(t testing.TB) {
			c := over(t, helloRefused(codes.InvalidArgument, remote.ReasonProtocol), Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) {
				t.Errorf("a Hello refused with protocol: %v, want protocol", err)
			}
		}},
		// A frame of the kernel over the bound of decision 19 is refused by its own send
		// limit, and the session ends with bound, not as a lost session (decision 19).
		{"an Activate over the bound", func(t testing.TB) {
			c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error { return drain(s, nil) })}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			c.Activate(timeout(t, 5*time.Second), "g1", make([]byte, remote.MessageBytes))
			if !ended(c, 5*time.Second) || !isStatus(c.Err(), codes.ResourceExhausted, remote.ReasonBound) || errors.Is(c.Err(), ErrLost) {
				t.Errorf("an Activate over 4 MiB: the session %v; want it ended with bound, not lost", c.Err())
			}
		}},
		// A session that the transport refuses is told apart in the same way, whether the
		// refusal ends the Open that the kernel sends or the wait for Identify.
		{"a session refused with no reason, and with bound", func(t testing.TB) {
			for range 20 {
				c := over(t, sessionRefused(codes.ResourceExhausted, ""), Timings{})
				err := c.Handshake(timeout(t, 5*time.Second), row(nil))
				if !errors.Is(err, ErrNoSession) || errors.Is(err, ErrLost) || isStatus(err, codes.ResourceExhausted, remote.ReasonBound) {
					t.Fatalf("a session refused with RESOURCE_EXHAUSTED and no reason: %v; want ErrNoSession", err)
				}
				c = over(t, sessionRefused(codes.ResourceExhausted, remote.ReasonBound), Timings{})
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); !isStatus(err, codes.ResourceExhausted, remote.ReasonBound) || errors.Is(err, ErrNoSession) {
					t.Fatalf("a session refused with bound: %v, want bound", err)
				}
			}
		}},
		{"a session refused with protocol", func(t testing.TB) {
			for range 20 {
				c := over(t, sessionRefused(codes.InvalidArgument, remote.ReasonProtocol), Timings{})
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) || errors.Is(err, ErrLost) {
					t.Fatalf("a session refused with protocol: %v, want protocol and no lost session", err)
				}
			}
		}},
		// The session is opened within the bound of the handshake: an instance that stops
		// after Hello, whose address no longer answers, fails the handshake at its bound
		// (decisions 16 and 52).
		{"a session that does not open", func(t testing.TB) {
			var stop func()
			c, d := dials(t, Timings{Handshake: 300 * time.Millisecond}, stopAfterHello(&stop))
			stop = d.stops[0]
			err, took := handshakeWithin(t, c, timeout(t, 5*time.Second), 2*time.Second)
			if !errors.Is(err, context.DeadlineExceeded) || took > time.Second {
				t.Errorf("a session that does not open: %v after %v, want the bound of 300ms passed", err, took)
			}
		}},
		// One connection carries one Hello and its session: a session that the channel
		// would open on a connection of another dial is refused before Open, as a dial
		// that got no session (decisions 2 and 5).
		{"a session on another connection than its Hello", func(t testing.TB) {
			var stop func()
			opens := make(chan *remotev0.Open, 1)
			c, d := dials(t, Timings{}, stopAfterHello(&stop),
				&plugin{session: script(identify(), func(s session, o *remotev0.Open) error { opens <- o; return drain(s, nil) })})
			stop = d.stops[0]
			err, _ := handshakeWithin(t, c, timeout(t, 5*time.Second), 3*time.Second)
			if d.dials.Load() == 2 && (!errors.Is(err, ErrNoSession) || len(opens) != 0) {
				t.Errorf("a session on the second dial: %v, %d Open sent; want ErrNoSession and no Open", err, len(opens))
			}
		}},
		// Activate, and a Bye that ends the handshake at Identify, answer Identify: each
		// carries its id as re (decision 8).
		{"the answers to Identify", func(t testing.TB) {
			frames := make(chan *remotev0.KernelFrame, 8)
			c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error { return drain(s, frames) })}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			go c.Activate(timeout(t, 300*time.Millisecond), "g1", []byte(`{}`))
			if f := next(t, frames); f.GetActivate() == nil || f.Re != 1 {
				t.Errorf("Activate: %v, want re 1, the id of Identify", f)
			}
			frames = make(chan *remotev0.KernelFrame, 8)
			c = over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error { return drain(s, frames) })}, Timings{})
			p := row(nil)
			p.Verdict = func(context.Context, Identity) error { return errors.New("denied") }
			c.Handshake(timeout(t, 5*time.Second), p)
			if f := next(t, frames); f.GetBye() == nil || f.Re != 1 {
				t.Errorf("the Bye of a denial: %v, want re 1, the id of Identify", f)
			}
		}},
		// A frame that the plugin does not read is cut at the deadline of the step that
		// sends it, not at Timings.Pong: the load deadline for Activate, the 2 s of
		// UpdateConfig and the bound of Deactivate, which then reports that it passed
		// (decisions 16 and 17).
		{"an Activate that the plugin does not read", func(t testing.TB) {
			c := over(t, silent(false), Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			err := c.Activate(timeout(t, 500*time.Millisecond), "g1", big)
			if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took > 1500*time.Millisecond {
				t.Errorf("an Activate of 3 MiB under a load deadline of 500ms: %v after %v, want the deadline passed within it", err, took)
			}
		}},
		{"an UpdateConfig that the plugin does not read", func(t testing.TB) {
			c := over(t, silent(true), Timings{UpdateConfig: 300 * time.Millisecond})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			err := c.UpdateConfig(timeout(t, 5*time.Second), big)
			if took := time.Since(start); !errors.Is(err, ErrLost) || took > 1500*time.Millisecond {
				t.Errorf("an UpdateConfig of 3 MiB with a bound of 300ms: %v after %v, want a lost session within it", err, took)
			}
		}},
		{"a Deactivate that the plugin does not read", func(t testing.TB) {
			c := over(t, silent(true), Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			go c.Activate(timeout(t, 5*time.Second), "g1", big)
			time.Sleep(200 * time.Millisecond)
			start := time.Now()
			err := c.Deactivate(timeout(t, 600*time.Millisecond))
			if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took > 1500*time.Millisecond || !closed(c) {
				t.Errorf("a Deactivate under a dispose deadline of 600ms: %v after %v, want the bound of 300ms passed and reported", err, took)
			}
		}},
		// timeout_ms is what is left of the deadline of the plugin's call: 0 has passed,
		// and the caller's hook is not run; a value too large for a duration is the
		// longest one (decision 16).
		{"a callback whose deadline has passed", func(t testing.TB) {
			var ran atomic.Bool
			r := row(nil)
			r.Callback = func(context.Context, *remotev0.Callback) ([]byte, error) { ran.Store(true); return nil, nil }
			p, out := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
				f := callback(id, 1)
				f.GetCallback().TimeoutMs = 0
				st, err := result(s, f)
				return []*remotev0.Status{st}, err
			})
			c := over(t, p, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), r); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			if got := codesOf(next(t, out)); len(got) != 1 || got[0] != "DeadlineExceeded/" || ran.Load() {
				t.Errorf("a callback of timeout_ms 0: %v, the hook run: %v; want DEADLINE_EXCEEDED and no run", got, ran.Load())
			}
		}},
		{"a callback whose deadline does not fit a duration", func(t testing.TB) {
			left := make(chan time.Duration, 1)
			r := row(nil)
			r.Callback = func(ctx context.Context, _ *remotev0.Callback) ([]byte, error) {
				d, ok := ctx.Deadline()
				if !ok || ctx.Err() != nil {
					d = time.Time{}
				}
				left <- time.Until(d)
				return nil, nil
			}
			p, out := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
				f := callback(id, 1)
				f.GetCallback().TimeoutMs = math.MaxUint64
				st, err := result(s, f)
				return []*remotev0.Status{st}, err
			})
			c := over(t, p, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), r); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			if got, l := codesOf(next(t, out)), next(t, left); len(got) != 1 || got[0] != "OK/" || l < 24*time.Hour {
				t.Errorf("a callback of timeout_ms 2^64-1: %v, with %v left; want OK and the longest deadline", got, l)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { endMarks.Run(t, tc.name, tc.run) })
	}
}
