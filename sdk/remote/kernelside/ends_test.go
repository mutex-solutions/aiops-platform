// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	_ "google.golang.org/grpc/encoding/gzip"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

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

// silent answers Identify and, with activated, the Activate, and then reads no frame of
// the kernel until the session ends, so the kernel's frames fill the window of the
// transport.
func silent(activated bool) *plugin {
	return &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
		if activated {
			if _, err := activate(s, ok0); err != nil {
				return err
			}
		}
		<-s.Context().Done()
		return nil
	})}
}

// big is a config larger than the windows of the transport.
var big = []byte(`"` + string(make([]byte, 3<<20)) + `"`)

// waitsForWindow says whether a callback answer of the kernel side waits in a Send of its
// stream for the window of the transport, which holds the lock of the stream's sends.
func waitsForWindow() bool {
	return goroutines("kernelside.(*Conn).callback.func", "transport.(*writeQuota).get(") > 0
}

// goroutines counts the goroutines whose stack holds each of calls.
func goroutines(calls ...string) int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	n := 0
	for _, g := range strings.Split(string(buf), "\n\n") {
		if !slices.ContainsFunc(calls, func(c string) bool { return !strings.Contains(g, c) }) {
			n++
		}
	}
	return n
}

// lateSends is the stream of a session of the kernel side, which counts in n the frames
// handed to it once its context has ended, when it can send none.
type lateSends struct {
	grpc.ClientStream
	n *atomic.Int32
}

func (s lateSends) SendMsg(m any) error {
	if s.Context().Err() != nil {
		s.n.Add(1)
	}
	return s.ClientStream.SendMsg(m)
}

// heldSends is the stream of a session of the kernel side that calls after with each frame
// once its SendMsg has returned, before the step that sends the frame resumes.
type heldSends struct {
	grpc.ClientStream
	after func(f *remotev0.KernelFrame)
}

func (s heldSends) SendMsg(m any) error {
	err := s.ClientStream.SendMsg(m)
	s.after(m.(*remotev0.KernelFrame))
	return err
}

// stalled is the kernel's end of a connection that stalls at the socket level once stall
// is closed, as the socket of a plugin process that has stopped does once its buffers are
// full: each write from then on waits until the connection is closed.
type stalled struct {
	net.Conn
	stall  <-chan struct{}
	closed chan struct{}
	once   sync.Once
}

func (s *stalled) Write(b []byte) (int, error) {
	select {
	case <-s.stall:
		<-s.closed
		return 0, net.ErrClosed
	default:
		return s.Conn.Write(b)
	}
}

func (s *stalled) Close() error {
	s.once.Do(func() { close(s.closed) })
	return s.Conn.Close()
}

// rawFrames is a codec of the plugin's server that sends the bytes that a *[]byte holds
// as they are, a frame as a plugin not written in Go may encode it, and any other message
// as proto does.
type rawFrames struct{}

func (rawFrames) Marshal(v any) ([]byte, error) {
	if b, ok := v.(*[]byte); ok {
		return *b, nil
	}
	return proto.Marshal(v.(proto.Message))
}

func (rawFrames) Unmarshal(data []byte, v any) error {
	return proto.Unmarshal(data, v.(proto.Message))
}
func (rawFrames) Name() string { return "proto" }

// sendBroken sends f, encoded, with the bytes of old replaced by those of broken, of the
// same length, as the plugin's frame.
func sendBroken(s session, f *remotev0.PluginFrame, old, broken string) error {
	b, err := proto.Marshal(f)
	if err != nil {
		return err
	}
	b = []byte(strings.Replace(string(b), old, broken, 1))
	return s.SendMsg(&b)
}

// unasked is an Activated that answers no request of the kernel.
func unasked(o *remotev0.Open) *remotev0.PluginFrame {
	return &remotev0.PluginFrame{Id: 2, Re: 99, Message: &remotev0.PluginFrame_Activated{Activated: &remotev0.Activated{Activation: o.Activation, Status: ok0}}}
}

// hold keeps the plugin's side of the session open until the kernel cancels it.
func hold(s session) error {
	<-s.Context().Done()
	return nil
}

// How the kernel side ends a handshake and a session (ADR-041 decisions 2, 5, 8, 10, 16 to
// 19, 52, 61 and 65, and the readings of the addition of 2026-12-01 under decision 35):
// it reads the reason of a refusal from the trailer aiops-reason, and one that it does not
// know as none, and tells a refusal of the transport with RESOURCE_EXHAUSTED and no
// reason, a dial that got no session, from a bound; it opens the session within the bound of the handshake, on the connection of its
// Hello; it answers Identify with its id; it sends each frame within the deadline of the
// step that sends it; it ends the handshake at its bound, the gate's verdict included; and
// it ends a session with protocol on an answer that no request waits for, an Identify
// whose re is not the id of Open and a second Identify among them, and on an effect_id
// that does not increase.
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
		// A reason that the kernel side does not know, as one that a later SDK adds to the
		// list, is read as none: the kernel side acts on the code alone (decision 10). A
		// session that the plugin ends with it is lost, a Hello or a session refused with
		// RESOURCE_EXHAUSTED and it is a dial that got no session, and an Activated that
		// refuses with it is no refusal that Deactivate returns after it.
		{"a reason that the kernel side does not know", func(t testing.TB) {
			const later = "a-later-reason"
			c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
				if _, err := activate(s, ok0); err != nil {
					return err
				}
				return refuse(func(md metadata.MD) error { s.SetTrailer(md); return nil }, codes.Unavailable, later)
			})}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`))
			if !ended(c, 5*time.Second) || !errors.Is(c.Err(), ErrLost) {
				t.Errorf("a session ended UNAVAILABLE with the reason %q: %v; want a lost session", later, c.Err())
			}
			for what, p := range map[string]*plugin{"a Hello": helloRefused(codes.ResourceExhausted, later), "a session": sessionRefused(codes.ResourceExhausted, later)} {
				if err := over(t, p, Timings{}).Handshake(timeout(t, 5*time.Second), row(nil)); !errors.Is(err, ErrNoSession) {
					t.Errorf("%s refused RESOURCE_EXHAUSTED with the reason %q: %v; want ErrNoSession", what, later, err)
				}
			}
			c = over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
				if _, err := activate(s, &remotev0.Status{Code: uint32(codes.FailedPrecondition), Reason: later, Message: "not now"}); err != nil {
					return err
				}
				return drain(s, nil)
			})}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); !isStatus(err, codes.FailedPrecondition, later) {
				t.Fatalf("an Activated with the reason %q: %v, want it returned", later, err)
			}
			if err := c.Deactivate(timeout(t, 5*time.Second)); err != nil {
				t.Errorf("Deactivate after an Activated refused with the reason %q: %v; want nil, as with no reason", later, err)
			}
		}},
		// A ConfigUpdated with an error ends the session as lost, so that the proxy dials
		// again, whatever its code and reason (decision 16): the protocol of an SDK that does
		// not expect the UpdateConfig has the same end (decision 31), and so does inactive.
		// The plugin's status is text in the error of UpdateConfig and of the session, no
		// refusal of decision 18, so Deactivate after it returns nil.
		{"a ConfigUpdated with an error that names a reason", func(t testing.TB) {
			for _, st := range []*remotev0.Status{
				{Code: uint32(codes.InvalidArgument), Reason: remote.ReasonProtocol, Message: "an UpdateConfig for a plugin with no hand-off"},
				{Code: uint32(codes.FailedPrecondition), Reason: remote.ReasonInactive, Message: "the fiber is not alive"},
			} {
				c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
					if _, err := activate(s, ok0); err != nil {
						return err
					}
					f, err := s.Recv()
					if err != nil {
						return err
					}
					s.Send(&remotev0.PluginFrame{Id: 3, Re: f.Id, Message: &remotev0.PluginFrame_ConfigUpdated{ConfigUpdated: &remotev0.ConfigUpdated{Activation: f.GetUpdateConfig().Activation, Status: st}}})
					return drain(s, nil)
				})}, Timings{UpdateConfig: 200 * time.Millisecond})
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
					t.Fatal(err)
				}
				if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
					t.Fatal(err)
				}
				what := fmt.Sprintf("a ConfigUpdated %v (%s)", codes.Code(st.Code), st.Reason)
				err := c.UpdateConfig(timeout(t, 5*time.Second), []byte(`{"a":2}`))
				var e *remote.Error
				if !errors.Is(err, ErrLost) || errors.As(err, &e) || !strings.Contains(err.Error(), st.Message) || !errors.Is(c.Err(), ErrLost) || errors.As(c.Err(), &e) {
					t.Errorf("%s: %v, the session %v; want both lost, with the status as text and no refusal", what, err, c.Err())
				}
				if err := c.Deactivate(timeout(t, 5*time.Second)); err != nil {
					t.Errorf("%s: Deactivate after it returned %v; want nil, as after any lost session", what, err)
				}
			}
		}},
		// A frame of the kernel over the bound of decision 19 is refused by its own send
		// limit, and the session ends with bound, not as a lost session, which is what the
		// step that sends it returns (decisions 18 and 19, and the note of 2026-12-01 at
		// decision 19). Each runs ten times, since the step and the reader that ends the
		// session race.
		{"an Activate over the bound", func(t testing.TB) {
			for range 10 {
				c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error { return drain(s, nil) })}, Timings{})
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
					t.Fatal(err)
				}
				err := c.Activate(timeout(t, 5*time.Second), "g1", make([]byte, remote.MessageBytes))
				if !ended(c, 5*time.Second) || !isStatus(c.Err(), codes.ResourceExhausted, remote.ReasonBound) || errors.Is(c.Err(), ErrLost) || !isStatus(err, codes.ResourceExhausted, remote.ReasonBound) {
					t.Fatalf("an Activate over 4 MiB: %#v, the session %v; want bound from both, not lost", err, c.Err())
				}
			}
		}},
		{"an UpdateConfig over the bound", func(t testing.TB) {
			for range 10 {
				c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
					if _, err := activate(s, ok0); err != nil {
						return err
					}
					return drain(s, nil)
				})}, Timings{})
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
					t.Fatal(err)
				}
				if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
					t.Fatal(err)
				}
				err := c.UpdateConfig(timeout(t, 5*time.Second), make([]byte, remote.MessageBytes))
				if !ended(c, 5*time.Second) || !isStatus(c.Err(), codes.ResourceExhausted, remote.ReasonBound) || errors.Is(err, ErrLost) || !isStatus(err, codes.ResourceExhausted, remote.ReasonBound) {
					t.Fatalf("an UpdateConfig over 4 MiB: %#v, the session %v; want bound from both, not lost", err, c.Err())
				}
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
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			go c.UpdateConfig(timeout(t, 5*time.Second), big)
			time.Sleep(200 * time.Millisecond)
			start := time.Now()
			err := c.Deactivate(timeout(t, 600*time.Millisecond))
			if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took > 1500*time.Millisecond || !closed(c) {
				t.Errorf("a Deactivate under a dispose deadline of 600ms: %v after %v, want the bound of 300ms passed and reported", err, took)
			}
		}},
		// A step waits for the send of another frame no longer than its own deadline: a
		// callback answer of 3 MiB that waits for the window of a plugin that has stopped
		// reading holds the lock of the stream's sends until its cut at Timings.Pong, and
		// Deactivate and UpdateConfig still end the session by theirs (reading 9; decisions
		// 16 and 17). Once the stream's context has ended, at the cut of the end, the answers
		// that wait for the lock behind it are not handed to the stream, which cannot send
		// them, so the end closes its side by its deadline, or within Timings.Pong of it
		// after the Bye of a bound that has passed, however many wait.
		{"a step behind a callback answer that the plugin does not read", func(t testing.TB) {
			for _, step := range []struct {
				what string
				tm   Timings
				run  func(c *Conn) error
				want error
			}{
				{"a Deactivate under a dispose deadline of 1s", Timings{}, func(c *Conn) error { return c.Deactivate(timeout(t, time.Second)) }, context.DeadlineExceeded},
				{"an UpdateConfig with a bound of 300ms", Timings{UpdateConfig: 300 * time.Millisecond}, func(c *Conn) error {
					return c.UpdateConfig(timeout(t, 5*time.Second), []byte(`{}`))
				}, ErrLost},
			} {
				r := row(nil)
				r.Callback = func(context.Context, *remotev0.Callback) ([]byte, error) { return make([]byte, 3<<20), nil }
				var late atomic.Int32
				c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
					a, err := activate(s, ok0)
					if err != nil {
						return err
					}
					for n := uint64(1); n <= 20; n++ {
						if err := s.Send(callback(a.Activation, n)); err != nil {
							return err
						}
					}
					return hold(s)
				})}, step.tm, grpc.WithStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
					s, err := streamer(ctx, desc, cc, method, opts...)
					if err != nil {
						return nil, err
					}
					return lateSends{s, &late}, nil
				}))
				if err := c.Handshake(timeout(t, 5*time.Second), r); err != nil {
					t.Fatal(err)
				}
				if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
					t.Fatal(err)
				}
				for end := time.Now().Add(5 * time.Second); !waitsForWindow(); time.Sleep(5 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatal("no callback answer waits in a Send for the window")
					}
				}
				start := time.Now()
				err := step.run(c)
				if took := time.Since(start); !errors.Is(err, step.want) || took > 1500*time.Millisecond || !ended(c, c.t.Pong+time.Second) || late.Load() != 0 {
					t.Errorf("%s, behind a callback answer that the plugin does not read: %v after %v, %d frames handed to the stream once its context had ended; want %v within it, none handed, and the connection closed", step.what, err, took, late.Load(), step.want)
				}
			}
		}},
		// Deactivate waits for Deactivated no longer than the bound that it takes as it
		// starts, the smaller of Timings.Deactivate and half the dispose deadline, which its
		// wait for the lock of the stream's sends and its send use part of: the step ends
		// within that bound, and so within the dispose deadline (decisions 16 and 17;
		// reading 9 of the addition of 2026-12-01 under decision 35). The plugin reads
		// nothing until 600ms after Deactivate starts, so a callback answer that waits for
		// its window holds that lock until then, and it never answers the Deactivate.
		{"a Deactivate whose send takes part of its bound", func(t testing.TB) {
			r := row(nil)
			r.Callback = func(context.Context, *remotev0.Callback) ([]byte, error) { return make([]byte, 256<<10), nil }
			resume := make(chan struct{})
			c := over(t, &plugin{server: []grpc.ServerOption{grpc.StaticStreamWindowSize(1 << 16)}, session: script(identify(), func(s session, _ *remotev0.Open) error {
				a, err := activate(s, ok0)
				if err != nil {
					return err
				}
				for n := uint64(1); n <= 2; n++ {
					if err := s.Send(callback(a.Activation, n)); err != nil {
						return err
					}
				}
				select {
				case <-resume:
				case <-s.Context().Done():
				}
				return drain(s, nil)
			})}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), r); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			for end := time.Now().Add(5 * time.Second); !waitsForWindow(); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("no callback answer waits in a Send for the window")
				}
			}
			start := time.Now()
			time.AfterFunc(600*time.Millisecond, func() { close(resume) })
			err := c.Deactivate(timeout(t, 2*time.Second))
			if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took > 1300*time.Millisecond || !ended(c, time.Second) {
				t.Errorf("a Deactivate under a dispose deadline of 2s whose send waits 600ms: %v after %v; want the bound of 1s passed and reported within it, and the connection closed", err, took)
			}
		}},
		// A connection that stalls at the socket level, as that of a plugin process that has
		// stopped once its socket buffers are full, holds every write of the kernel's
		// transport, the GOAWAY that grpc-go writes as the connection closes among them,
		// which it waits for up to 5 s before it closes the socket. The step that ends the
		// session, and the end for a missing Pong, still return by their own deadlines with
		// the connection closed: UpdateConfig by its bound and Timings.UpdateConfig more,
		// Deactivate within the dispose deadline, and Close at once (decisions 16 and 17;
		// reading 2 of the addition of 2026-12-01 under decision 35), but for the Bye of a
		// bound that has passed, which closes it within Timings.Pong of that bound.
		{"a step on a connection that stalls at the socket level", func(t testing.TB) {
			for _, step := range []struct {
				what   string
				tm     Timings
				run    func(c *Conn) error
				want   error
				within time.Duration
			}{
				{"an UpdateConfig with a bound of 300ms", Timings{UpdateConfig: 300 * time.Millisecond}, func(c *Conn) error {
					return c.UpdateConfig(timeout(t, 5*time.Second), []byte(`{}`))
				}, ErrLost, 1500 * time.Millisecond},
				{"a Deactivate under a dispose deadline of 1s", Timings{Pong: time.Second}, func(c *Conn) error { return c.Deactivate(timeout(t, time.Second)) }, context.DeadlineExceeded, time.Second},
				{"Close", Timings{}, func(c *Conn) error { c.Close(); return c.Err() }, ErrClosed, 500 * time.Millisecond},
				{"the end for a Pong that does not come within 300ms", Timings{Ping: 100 * time.Millisecond, Pong: 300 * time.Millisecond}, func(c *Conn) error {
					ended(c, 10*time.Second)
					return c.Err()
				}, ErrLost, 1500 * time.Millisecond},
			} {
				stall := make(chan struct{})
				c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
					if _, err := activate(s, ok0); err != nil {
						return err
					}
					for {
						f, err := s.Recv()
						if err != nil {
							return nil
						}
						if f.GetPing() != nil {
							s.Send(&remotev0.PluginFrame{Re: f.Id, Message: &remotev0.PluginFrame_Pong{Pong: &remotev0.Pong{}}})
						}
					}
				}), kernel: func(conn net.Conn) net.Conn { return &stalled{Conn: conn, stall: stall, closed: make(chan struct{})} }}, step.tm)
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
					t.Fatal(err)
				}
				if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
					t.Fatal(err)
				}
				close(stall)
				start := time.Now()
				err := step.run(c)
				if took := time.Since(start); !errors.Is(err, step.want) || took > step.within || !ended(c, c.t.Pong+time.Second) {
					t.Errorf("%s, on a connection that stalls at the socket level: %v after %v, the connection closed: %v; want %v within %v and closed", step.what, err, took, closed(c), step.want, step.within)
				}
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
		// The gate's verdict is inside the handshake bound: one that has not come back
		// when the bound passes fails the handshake, as the bound does (decision 16;
		// reading 8).
		{"a verdict that has not come back at the bound", func(t testing.TB) {
			c := over(t, &plugin{}, Timings{Handshake: 300 * time.Millisecond})
			p := row(nil)
			p.Verdict = func(context.Context, Identity) error { time.Sleep(1500 * time.Millisecond); return nil }
			start := time.Now()
			err := c.Handshake(timeout(t, 5*time.Second), p)
			if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took > time.Second || !ended(c, time.Second) {
				t.Errorf("a verdict that ignores the bound of 300ms: %v after %v, the connection closed: %v; want the bound passed and closed", err, took, closed(c))
			}
		}},
		// The kernel side checks the re of each Activated, ConfigUpdated and Deactivated:
		// one that answers no request that waits for it is a broken rule, Bye with
		// protocol and the proxy fails, and no answer is held for a later request
		// (decisions 8 and 18; reading 3). So is an Identify that no Open waits for, one
		// whose re is not the id of Open or a second Identify of the session (reading 3 of
		// the second owner answers of 2026-12-01 on group 1, under decision 35): the
		// handshake returns that refusal.
		{"an answer that no request waits for", func(t testing.TB) {
			activated := func(re uint64, o *remotev0.Open) *remotev0.PluginFrame {
				return &remotev0.PluginFrame{Id: 2, Re: re, Message: &remotev0.PluginFrame_Activated{Activated: &remotev0.Activated{Activation: o.Activation, Status: ok0}}}
			}
			again := func(id uint64) *remotev0.PluginFrame {
				return &remotev0.PluginFrame{Id: id, Message: &remotev0.PluginFrame_Identify{Identify: identify()}}
			}
			activates := func(c *Conn) error { return c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)) }
			for _, tc := range []struct {
				what   string
				plugin func(s session, o *remotev0.Open) error
				kernel func(c *Conn) error
				asks   bool // the error of kernel is that of the request that the answer does not answer
			}{
				{"an Activated before Activate", func(s session, o *remotev0.Open) error { return s.Send(activated(0, o)) }, nil, false},
				{"an Activated whose re is not the id of Activate", func(s session, o *remotev0.Open) error {
					f, err := s.Recv()
					if err != nil {
						return err
					}
					return s.Send(activated(f.Id+7, o))
				}, activates, true},
				{"a ConfigUpdated that no UpdateConfig waits for", func(s session, o *remotev0.Open) error {
					if _, err := activate(s, ok0); err != nil {
						return err
					}
					return s.Send(&remotev0.PluginFrame{Id: 3, Message: &remotev0.PluginFrame_ConfigUpdated{ConfigUpdated: &remotev0.ConfigUpdated{Activation: o.Activation, Status: ok0}}})
				}, activates, false},
				{"a Deactivated whose re is the id of UpdateConfig", func(s session, o *remotev0.Open) error {
					if _, err := activate(s, ok0); err != nil {
						return err
					}
					f, err := s.Recv()
					if err != nil {
						return err
					}
					return s.Send(&remotev0.PluginFrame{Id: 3, Re: f.Id, Message: &remotev0.PluginFrame_Deactivated{Deactivated: &remotev0.Deactivated{Activation: o.Activation}}})
				}, func(c *Conn) error {
					if err := activates(c); err != nil {
						return err
					}
					return c.UpdateConfig(timeout(t, 5*time.Second), []byte(`{}`))
				}, true},
				{"a second Identify while the verdict runs", func(s session, _ *remotev0.Open) error { return s.Send(again(2)) }, nil, false},
				{"an Identify after Activated", func(s session, _ *remotev0.Open) error {
					if _, err := activate(s, ok0); err != nil {
						return err
					}
					return s.Send(again(3))
				}, activates, false},
			} {
				frames := make(chan *remotev0.KernelFrame, 8)
				c := over(t, &plugin{session: script(identify(), func(s session, o *remotev0.Open) error {
					if err := tc.plugin(s, o); err != nil {
						return err
					}
					return drain(s, frames)
				})}, Timings{})
				// An answer before any request may end the session before Handshake returns.
				c.Handshake(timeout(t, 5*time.Second), row(nil))
				var err error
				if tc.kernel != nil {
					err = tc.kernel(c)
				}
				if !ended(c, 2*time.Second) || !isStatus(c.Err(), codes.InvalidArgument, remote.ReasonProtocol) {
					t.Errorf("%s: the session %v; want it ended with protocol", tc.what, c.Err())
					continue
				}
				if tc.asks && !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) {
					t.Errorf("%s: the request returned %v, want protocol", tc.what, err)
				}
				if got := all(frames); len(got) == 0 || got[len(got)-1].GetBye().GetStatus().GetReason() != remote.ReasonProtocol {
					t.Errorf("%s: the frames of the kernel %v, want Bye with protocol last", tc.what, got)
				}
			}
			for _, re := range []uint64{0, 99} {
				frames := make(chan *remotev0.KernelFrame, 8)
				c := over(t, &plugin{session: func(s session) error {
					if _, err := s.Recv(); err != nil {
						return err
					}
					if err := s.Send(&remotev0.PluginFrame{Id: 1, Re: re, Message: &remotev0.PluginFrame_Identify{Identify: identify()}}); err != nil {
						return err
					}
					return drain(s, frames)
				}}, Timings{})
				err := c.Handshake(timeout(t, 5*time.Second), row(nil))
				if !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) || !ended(c, 2*time.Second) || !isStatus(c.Err(), codes.InvalidArgument, remote.ReasonProtocol) {
					t.Errorf("an Identify with re %d after Open with id 1: the handshake %v, the session %v; want both ended with protocol", re, err, c.Err())
					continue
				}
				if got := all(frames); len(got) == 0 || got[len(got)-1].GetBye().GetStatus().GetReason() != remote.ReasonProtocol {
					t.Errorf("an Identify with re %d: the frames of the kernel %v, want Bye with protocol last", re, got)
				}
			}
		}},
		// effect_id increases within an activation: a Register whose id is at or below the
		// highest that the activation has sent, a repeated one among them, is a broken
		// rule, Bye with protocol and the proxy fails, and the caller is not handed it
		// (decisions 8 and 18; the bullet on effect ids and reading 4).
		{"an effect id at or below the highest", func(t testing.TB) {
			for _, tc := range []struct {
				what    string
				effects []uint64 // sent in turn: each a Register of that id, and 0 an Unregister of the id before it
				handed  []uint64
			}{
				{"an id that the activation holds", []uint64{1, 1}, []uint64{1}},
				{"an id after its Unregister", []uint64{1, 0, 1}, []uint64{1}},
				{"an id that the caller refused", []uint64{2, 2}, []uint64{2}},
				{"a lower id that was never used", []uint64{5, 3}, []uint64{5}},
			} {
				var mu sync.Mutex
				var handed []uint64
				r := row(nil)
				r.Register = func(_ context.Context, reg *remotev0.Register) error {
					mu.Lock()
					defer mu.Unlock()
					handed = append(handed, reg.EffectId)
					if reg.EffectId == 2 {
						return remote.Status{Code: codes.PermissionDenied, Reason: remote.ReasonGateCheck9, Message: "the manifest lists no such registry"}.Err()
					}
					return nil
				}
				frames := make(chan *remotev0.KernelFrame, 8)
				// The Registers go once Activate has returned. Sent at once after Activated,
				// the last could end the session before Activate reached its wait, which then
				// had both the Activated and the end ready and returned either at random.
				returned := make(chan struct{})
				c := over(t, &plugin{session: script(identify(), func(s session, o *remotev0.Open) error {
					if _, err := activate(s, ok0); err != nil {
						return err
					}
					select {
					case <-returned:
					case <-s.Context().Done():
						return nil
					}
					var fs []*remotev0.PluginFrame
					for i, e := range tc.effects {
						if e == 0 {
							fs = append(fs, unregister(o.Activation, tc.effects[i-1]))
						} else {
							fs = append(fs, register(o.Activation, e))
						}
					}
					for _, f := range fs[:len(fs)-1] {
						if _, err := result(s, f); err != nil {
							return err
						}
					}
					if err := s.Send(fs[len(fs)-1]); err != nil {
						return err
					}
					return drain(s, frames)
				})}, Timings{})
				if err := c.Handshake(timeout(t, 5*time.Second), r); err != nil {
					t.Fatal(err)
				}
				if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
					t.Fatal(err)
				}
				close(returned)
				if !ended(c, 2*time.Second) || !isStatus(c.Err(), codes.InvalidArgument, remote.ReasonProtocol) {
					t.Errorf("%s: the session %v; want it ended with protocol", tc.what, c.Err())
					continue
				}
				if got := all(frames); len(got) != 1 || got[0].GetBye().GetStatus().GetReason() != remote.ReasonProtocol {
					t.Errorf("%s: the frames of the kernel after the last Register %v, want Bye with protocol alone", tc.what, got)
				}
				mu.Lock()
				if !slices.Equal(handed, tc.handed) {
					t.Errorf("%s: the caller was handed %v, want %v", tc.what, handed, tc.handed)
				}
				mu.Unlock()
			}
		}},
		// A broken rule that the reader finds while a step waits ends the session with
		// protocol, and that is what the step returns, whatever the plugin sends after it:
		// the proxy fails (decision 18). The step waits for the plugin to end its side no
		// longer than its own deadline: the handshake bound, the load deadline, and 2 s
		// more for UpdateConfig, not Timings.Pong (readings 2 to 4 of the addition of
		// 2026-12-01 under decision 35).
		{"a broken rule during the handshake", func(t testing.TB) {
			for _, tc := range []struct {
				what    string
				session func(session) error
			}{
				{"an Activated after Identify while the verdict runs", script(identify(), func(s session, o *remotev0.Open) error {
					if err := s.Send(unasked(o)); err != nil {
						return err
					}
					return drain(s, nil)
				})},
				{"an Activated in place of Identify", func(s session) error {
					f, err := s.Recv()
					if err != nil {
						return err
					}
					if err := s.Send(unasked(f.GetOpen())); err != nil {
						return err
					}
					return hold(s)
				}},
			} {
				c := over(t, &plugin{session: tc.session}, Timings{Handshake: 300 * time.Millisecond})
				p := row(nil)
				p.Verdict = func(context.Context, Identity) error { time.Sleep(100 * time.Millisecond); return nil }
				start := time.Now()
				err := c.Handshake(timeout(t, 5*time.Second), p)
				if took := time.Since(start); !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) || took > 1500*time.Millisecond {
					t.Errorf("%s: %v after %v; want protocol within the bound of 300ms", tc.what, err, took)
				}
			}
		}},
		{"a broken rule during Activate", func(t testing.TB) {
			for _, tc := range []struct {
				what      string
				activated bool
			}{{"a repeated effect id, then Activated", true}, {"a repeated effect id, and no Activated", false}} {
				c := over(t, &plugin{session: script(identify(), func(s session, o *remotev0.Open) error {
					f, err := s.Recv()
					if err != nil {
						return err
					}
					for range 2 {
						if err := s.Send(register(o.Activation, 1)); err != nil {
							return err
						}
					}
					if !tc.activated {
						return hold(s)
					}
					if err := s.Send(&remotev0.PluginFrame{Id: 2, Re: f.Id, Message: &remotev0.PluginFrame_Activated{Activated: &remotev0.Activated{Activation: o.Activation, Status: ok0}}}); err != nil {
						return err
					}
					return drain(s, nil)
				})}, Timings{})
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				err := c.Activate(timeout(t, 500*time.Millisecond), "g1", []byte(`{}`))
				if took := time.Since(start); !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) || took > 1500*time.Millisecond {
					t.Errorf("%s: %v after %v; want protocol within the load deadline of 500ms", tc.what, err, took)
				}
			}
		}},
		{"a broken rule during UpdateConfig", func(t testing.TB) {
			for _, tc := range []struct {
				what    string
				answers bool
			}{{"a Deactivated whose re is 999, then ConfigUpdated", true}, {"a Deactivated whose re is 999, and no ConfigUpdated", false}} {
				c := over(t, &plugin{session: script(identify(), func(s session, o *remotev0.Open) error {
					if _, err := activate(s, ok0); err != nil {
						return err
					}
					f, err := s.Recv()
					if err != nil {
						return err
					}
					if err := s.Send(&remotev0.PluginFrame{Id: 3, Re: 999, Message: &remotev0.PluginFrame_Deactivated{Deactivated: &remotev0.Deactivated{Activation: o.Activation}}}); err != nil {
						return err
					}
					if !tc.answers {
						return hold(s)
					}
					if err := s.Send(&remotev0.PluginFrame{Id: 4, Re: f.Id, Message: &remotev0.PluginFrame_ConfigUpdated{ConfigUpdated: &remotev0.ConfigUpdated{Activation: o.Activation, Status: ok0}}}); err != nil {
						return err
					}
					return drain(s, nil)
				})}, Timings{UpdateConfig: 300 * time.Millisecond})
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
					t.Fatal(err)
				}
				if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				err := c.UpdateConfig(timeout(t, 5*time.Second), []byte(`{}`))
				if took := time.Since(start); !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) || errors.Is(err, ErrLost) || took > 1500*time.Millisecond {
					t.Errorf("%s: %v after %v; want protocol, not a lost session, within 300ms more", tc.what, err, took)
				}
			}
		}},
		{"a broken rule during Deactivate", func(t testing.TB) {
			for _, tc := range []struct {
				what   string
				closes bool
			}{{"a Deactivated whose re is 999, then Deactivated, and the plugin ends its side", true}, {"the same, and the plugin holds its side", false}} {
				c := over(t, &plugin{session: script(identify(), func(s session, o *remotev0.Open) error {
					if _, err := activate(s, ok0); err != nil {
						return err
					}
					f, err := s.Recv()
					if err != nil {
						return err
					}
					for _, re := range []uint64{999, f.Id} {
						if err := s.Send(&remotev0.PluginFrame{Id: 3, Re: re, Message: &remotev0.PluginFrame_Deactivated{Deactivated: &remotev0.Deactivated{Activation: o.Activation}}}); err != nil {
							return err
						}
					}
					if !tc.closes {
						return hold(s)
					}
					return drain(s, nil)
				})}, Timings{Deactivate: 500 * time.Millisecond})
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
					t.Fatal(err)
				}
				if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				err := c.Deactivate(timeout(t, 10*time.Second))
				if took := time.Since(start); !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) || took > 1500*time.Millisecond || !closed(c) {
					t.Errorf("%s: %v after %v; want protocol within the bound of 500ms and the connection closed", tc.what, err, took)
				}
			}
		}},
		// A session is lost when its stream ends without a Deactivate (decision 18). A
		// stream that the plugin ends once Deactivate has begun, after its Deactivated or
		// with none, as a plugin that exits as it disposes does, ends the session as
		// closed, so that the proxy does not dial again as it unloads.
		{"a stream that the plugin ends after Deactivate", func(t testing.TB) {
			for _, answers := range []bool{false, true, true, true, true} {
				c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
					if _, err := activate(s, ok0); err != nil {
						return err
					}
					f, err := s.Recv()
					if err != nil || !answers {
						return err
					}
					return s.Send(&remotev0.PluginFrame{Id: 3, Re: f.Id, Message: &remotev0.PluginFrame_Deactivated{Deactivated: &remotev0.Deactivated{Activation: f.GetDeactivate().Activation}}})
				})}, Timings{})
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
					t.Fatal(err)
				}
				if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
					t.Fatal(err)
				}
				err := c.Deactivate(timeout(t, 10*time.Second))
				if err != nil || !closed(c) || !errors.Is(c.Err(), ErrClosed) || errors.Is(c.Err(), ErrLost) {
					t.Errorf("a plugin that ends its side after a Deactivate, answered: %v: %v, the session %v; want nil and the session closed, not lost", answers, err, c.Err())
				}
			}
		}},
		// A refusal that ended the stream before Deactivate sends its frame, which the
		// reader has not read yet, as while a hook of the caller runs, is why the session
		// ended: Deactivate returns it in its place, and the session holds it (decision 18).
		{"a refusal that ends the stream before Deactivate sends", func(t testing.TB) {
			entered := make(chan struct{})
			r := row(nil)
			r.Register = func(context.Context, *remotev0.Register) error {
				close(entered)
				time.Sleep(300 * time.Millisecond)
				return nil
			}
			c := over(t, &plugin{session: script(identify(), func(s session, o *remotev0.Open) error {
				if _, err := activate(s, ok0); err != nil {
					return err
				}
				if err := s.Send(register(o.Activation, 1)); err != nil {
					return err
				}
				select {
				case <-entered:
				case <-s.Context().Done():
				}
				return refuse(func(md metadata.MD) error { s.SetTrailer(md); return nil }, codes.InvalidArgument, remote.ReasonProtocol)
			})}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), r); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			next(t, entered)
			time.Sleep(50 * time.Millisecond)
			err := c.Deactivate(timeout(t, 5*time.Second))
			if !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) || !isStatus(c.Err(), codes.InvalidArgument, remote.ReasonProtocol) || !closed(c) {
				t.Errorf("a Deactivate after a refusal with protocol that the reader has not read: %v, the session %v; want protocol for both and the connection closed", err, c.Err())
			}
		}},
		// A step whose caller cancels its context before the answer comes ends with
		// CANCELLED, and so does the Bye that ends the session: DEADLINE_EXCEEDED is for an
		// answer that does not come within the step's deadline (decision 10, its row of a
		// cancelled context; reading 1 of the addition of 2026-12-01 under decision 35).
		// Activate returns that status, which matches context.Canceled; UpdateConfig ends
		// the session as lost and holds the status as text.
		{"a step whose caller cancels its context", func(t testing.TB) {
			for _, step := range []struct {
				what      string
				activated bool
				run       func(c *Conn, ctx context.Context) error
				ok        func(err error) bool
			}{
				{"Activate", false, func(c *Conn, ctx context.Context) error { return c.Activate(ctx, "g1", []byte(`{}`)) },
					func(err error) bool {
						return errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
					}},
				{"UpdateConfig", true, func(c *Conn, ctx context.Context) error { return c.UpdateConfig(ctx, []byte(`{}`)) },
					func(err error) bool {
						return errors.Is(err, ErrLost) && strings.Contains(err.Error(), codes.Canceled.String()) && !strings.Contains(err.Error(), codes.DeadlineExceeded.String())
					}},
			} {
				frames := make(chan *remotev0.KernelFrame, 8)
				c := over(t, &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
					if step.activated {
						if _, err := activate(s, ok0); err != nil {
							return err
						}
					}
					return drain(s, frames)
				})}, Timings{UpdateConfig: 10 * time.Second})
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
					t.Fatal(err)
				}
				if step.activated {
					if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
						t.Fatal(err)
					}
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				time.AfterFunc(100*time.Millisecond, cancel)
				start := time.Now()
				err := step.run(c, ctx)
				took := time.Since(start)
				var bye *remotev0.Status
				for _, f := range all(frames) {
					if f.GetBye() != nil {
						bye = f.GetBye().GetStatus()
					}
				}
				if !step.ok(err) || codes.Code(bye.GetCode()) != codes.Canceled || took > 2*time.Second || !closed(c) {
					t.Errorf("%s whose context is cancelled after 100ms of 10s: %v after %v, the Bye %v; want CANCELLED for both at the cancel and the connection closed", step.what, err, took, bye)
				}
			}
		}},
		// A frame of the plugin that does not decode, as one that holds a string that is not
		// valid UTF-8, breaks the form of its message: the session ends with protocol and
		// the proxy fails, during the handshake and after Activate alike, with the peer and
		// the rule in the log and nothing of the content, as for a Hello that does not decode
		// (decisions 8, 10 and 18, and the notes of 2026-12-02 at decision 8). The decoder of
		// the transport ends the stream, so no Bye follows.
		{"a frame of the plugin that does not decode", func(t testing.TB) {
			for _, step := range []struct {
				what     string
				activate bool
				rest     func(s session, f *remotev0.KernelFrame) error
			}{
				{"an Identify", false, func(s session, f *remotev0.KernelFrame) error {
					return sendBroken(s, &remotev0.PluginFrame{Id: 1, Re: f.Id, Message: &remotev0.PluginFrame_Identify{Identify: identify()}}, "acme/echo", "acme/\xffcho")
				}},
				{"a Register after Activated", true, func(s session, f *remotev0.KernelFrame) error {
					if err := s.Send(&remotev0.PluginFrame{Id: 1, Re: f.Id, Message: &remotev0.PluginFrame_Identify{Identify: identify()}}); err != nil {
						return err
					}
					if _, err := activate(s, ok0); err != nil {
						return err
					}
					return sendBroken(s, register(f.GetOpen().Activation, 1), "echoers@0.2", "echoers@0.\xff")
				}},
			} {
				log, l := newLog()
				c := over(t, &plugin{server: []grpc.ServerOption{grpc.ForceServerCodec(rawFrames{})}, session: func(s session) error {
					f, err := s.Recv()
					if err != nil {
						return err
					}
					if err := step.rest(s, f); err != nil {
						return err
					}
					return hold(s)
				}}, Timings{})
				err := c.Handshake(timeout(t, 5*time.Second), row(log))
				if step.activate {
					if err != nil {
						t.Fatal(err)
					}
					if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
						t.Fatal(err)
					}
					if !ended(c, 5*time.Second) {
						t.Fatalf("%s that does not decode: the session runs on", step.what)
					}
					err = c.Err()
				}
				if !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) || !isStatus(c.Err(), codes.InvalidArgument, remote.ReasonProtocol) || !closed(c) {
					t.Errorf("%s that does not decode: %v, the session %v, the connection closed: %v; want protocol for both and closed", step.what, err, c.Err(), closed(c))
				}
				if s := l.String(); !strings.Contains(s, "acme/echo") || !strings.Contains(s, "does not decode") || strings.Contains(s, "UTF-8") || strings.Contains(s, "echoers") {
					t.Errorf("the log of %s that does not decode, want the peer and the rule and nothing of the content:\n%s", step.what, s)
				}
			}
		}},
		// A step whose deadline passes before its frame is sent, or while it is sent, ends
		// the session for that deadline, however late it resumes after the cut of its frame
		// has cancelled the stream: the reader does not take that end for a lost session
		// first (reading 1 of the addition of 2026-12-01 under decision 35; decisions 16 and
		// 18). Activate and the handshake end with DEADLINE_EXCEEDED, and UpdateConfig as
		// lost with DEADLINE_EXCEEDED as text. Here each send of the frame of the step
		// returns only once the session has ended, or after 2 s, so that the reader has read
		// the end of the stream before the step resumes.
		{"a deadline that passes as the frame of its step is sent", func(t testing.TB) {
			answers := &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
				if _, err := activate(s, ok0); err != nil {
					return err
				}
				return drain(s, nil)
			})}
			handshake := func(c *Conn) {
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
					t.Fatal(err)
				}
			}
			deadline := func(err error) bool { return errors.Is(err, context.DeadlineExceeded) }
			for _, step := range []struct {
				what string
				p    *plugin
				tm   Timings
				held func(f *remotev0.KernelFrame) bool
				run  func(c *Conn) error
				ok   func(err error) bool
			}{
				{"a handshake whose bound passes as Open is sent", &plugin{}, Timings{Handshake: 300 * time.Millisecond},
					func(f *remotev0.KernelFrame) bool { return f.GetOpen() != nil },
					func(c *Conn) error { return c.Handshake(timeout(t, 5*time.Second), row(nil)) }, deadline},
				{"an Activate whose deadline has passed", &plugin{}, Timings{},
					func(f *remotev0.KernelFrame) bool { return f.GetActivate() != nil },
					func(c *Conn) error {
						handshake(c)
						ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
						defer cancel()
						return c.Activate(ctx, "g1", []byte(`{}`))
					}, deadline},
				{"an Activate whose deadline passes as it is sent", &plugin{}, Timings{},
					func(f *remotev0.KernelFrame) bool { return f.GetActivate() != nil },
					func(c *Conn) error {
						handshake(c)
						return c.Activate(timeout(t, 300*time.Millisecond), "g1", []byte(`{}`))
					}, deadline},
				{"an UpdateConfig whose deadline passes as it is sent", answers, Timings{UpdateConfig: 300 * time.Millisecond},
					func(f *remotev0.KernelFrame) bool { return f.GetUpdateConfig() != nil },
					func(c *Conn) error {
						handshake(c)
						if err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`)); err != nil {
							t.Fatal(err)
						}
						return c.UpdateConfig(timeout(t, 5*time.Second), []byte(`{}`))
					}, func(err error) bool {
						return errors.Is(err, ErrLost) && strings.Contains(fmt.Sprint(err), codes.DeadlineExceeded.String()) && !strings.Contains(fmt.Sprint(err), codes.Canceled.String())
					}},
			} {
				var c *Conn
				c = over(t, step.p, step.tm, grpc.WithStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
					s, err := streamer(ctx, desc, cc, method, opts...)
					if err != nil {
						return nil, err
					}
					return heldSends{s, func(f *remotev0.KernelFrame) {
						if step.held(f) {
							select {
							case <-c.claimed:
							case <-time.After(2 * time.Second):
							}
						}
					}}, nil
				}))
				err := step.run(c)
				if !step.ok(err) || !ended(c, 2*time.Second) || !step.ok(c.Err()) || !closed(c) {
					t.Errorf("%s: %v, the session %v, the connection closed: %v; want the deadline of the step for both and closed", step.what, err, c.Err(), closed(c))
				}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.run(t) })
	}
}

// A panic of the gate's verdict is raised again on the goroutine that called Handshake,
// once the connection is closed, as it was when the verdict ran on that goroutine, so
// that the tracked work of the kernel, which runs the proxy and recovers a panic,
// recovers it; the panic of a verdict that comes back after the handshake bound is
// logged. Neither ends the kernel process. The cases run in a process of their own,
// which a panic on another goroutine would end (reading 8 of the addition of 2026-12-01
// under ADR-041 decision 35).
func TestVerdictPanic(t *testing.T) {
	const child = "AIOPS_KERNELSIDE_VERDICT_PANIC"
	if os.Getenv(child) != "" {
		panics := func(_ context.Context, id Identity) error { return errors.New(id.Definitions[3]) }
		c := over(t, &plugin{}, Timings{})
		p := row(nil)
		p.Verdict = panics
		func() {
			defer func() { fmt.Printf("within the bound: %v; closed: %v\n", recover(), closed(c)) }()
			c.Handshake(timeout(t, 5*time.Second), p)
		}()
		log, l := newLog()
		c = over(t, &plugin{}, Timings{Handshake: 200 * time.Millisecond})
		p = row(log)
		p.Verdict = func(ctx context.Context, id Identity) error {
			time.Sleep(400 * time.Millisecond)
			return panics(ctx, id)
		}
		err := c.Handshake(timeout(t, 5*time.Second), p)
		logged := false
		for end := time.Now().Add(3 * time.Second); !logged && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			logged = strings.Contains(l.String(), "index out of range [3] with length 1")
		}
		fmt.Printf("after the bound: %v; logged: %v\n", errors.Is(err, context.DeadlineExceeded), logged)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestVerdictPanic$", "-test.count=1")
	cmd.Env = append(os.Environ(), child+"=1")
	out, err := cmd.CombinedOutput()
	for _, want := range []string{"within the bound: runtime error: index out of range [3] with length 1; closed: true", "after the bound: true; logged: true"} {
		if err != nil || !strings.Contains(string(out), want) {
			t.Errorf("a verdict that panics: %v, want %q in\n%s", err, want, out)
		}
	}
}

// Close ends the session from any goroutine, while Handshake runs too, as a proxy's
// disposer may for a reconnect that is still in its handshake: the session that Close
// ends and the stream that Handshake opens are published under the lock of the Conn, so
// a Close that the plugin's side calls as the session opens is no data race. The cases
// run in a process of their own under the race detector, whose report would fail the test
// that runs them; a test binary built without it skips them. Whatever the step that it
// cuts, a Close that comes while the caller's context is live makes Handshake return
// ErrClosed, as Err has it: the close of the connection ends a Hello call in flight, which
// is not CANCELLED, the row of the caller's context alone (ADR-041 decision 10), as for a
// call that Invoke makes. That case runs in this process.
func TestCloseDuringHandshake(t *testing.T) {
	const child = "AIOPS_KERNELSIDE_CLOSE_RACE"
	if os.Getenv(child) != "" {
		for range 20 {
			conns := make(chan *Conn, 1)
			c := over(t, &plugin{session: func(s session) error {
				(<-conns).Close()
				return drain(s, nil)
			}}, Timings{})
			conns <- c
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); !errors.Is(err, ErrClosed) {
				t.Errorf("a handshake whose session Close ended returned %v, want ErrClosed", err)
			}
		}
		return
	}
	t.Run("while the plugin holds the Hello call", func(t *testing.T) {
		in := make(chan struct{})
		c := over(t, &plugin{hello: func(ctx context.Context, _ *handshake.Hello) (*handshake.Hello, error) {
			close(in)
			<-ctx.Done()
			return nil, ctx.Err()
		}}, Timings{})
		go func() {
			<-in
			c.Close()
		}()
		if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); !errors.Is(err, ErrClosed) || errors.Is(err, context.Canceled) || !errors.Is(c.Err(), ErrClosed) {
			t.Errorf("Close while the plugin holds the Hello call: Handshake returned %v, and Err is %v; want ErrClosed for both, and no CANCELLED", err, c.Err())
		}
	})
	if bi, ok := debug.ReadBuildInfo(); !ok || !slices.Contains(bi.Settings, debug.BuildSetting{Key: "-race", Value: "true"}) {
		t.Skip("the test binary is built without the race detector")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCloseDuringHandshake$", "-test.count=1")
	cmd.Env = append(os.Environ(), child+"=1")
	if out, err := cmd.CombinedOutput(); err != nil || strings.Contains(string(out), "DATA RACE") {
		t.Errorf("Close as the session opens: %v, want no race in\n%s", err, out)
	}
}

// A panic of Peer.ValidID, which runs inside the handshake bound as the verdict does,
// follows the rule of a panic of the verdict: the kernel side ends the session and closes
// the connection before the panic leaves Handshake, and then raises the same panic again
// to the caller of Handshake, so that a proxy whose tracked work recovers it and dials
// again leaves no connection and no reader behind. The case runs in a process of its own,
// as the case of the verdict does, which a panic on another goroutine would end (the owner
// answers of 2026-12-02 on group 1, under ADR-041 decision 35).
func TestValidIDPanic(t *testing.T) {
	const child = "AIOPS_KERNELSIDE_VALIDID_PANIC"
	if os.Getenv(child) != "" {
		c := over(t, &plugin{}, Timings{})
		p := row(nil)
		p.ValidID = func(string) error { panic("the validator panicked") }
		func() {
			defer func() {
				fmt.Printf("raised: %v; ended: %v; closed: %v\n", recover(), errors.Is(c.Err(), ErrClosed), closed(c))
			}()
			c.Handshake(timeout(t, 5*time.Second), p)
		}()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestValidIDPanic$", "-test.count=1")
	cmd.Env = append(os.Environ(), child+"=1")
	out, err := cmd.CombinedOutput()
	if want := "raised: the validator panicked; ended: true; closed: true"; err != nil || !strings.Contains(string(out), want) {
		t.Errorf("a validator that panics: %v, want %q in\n%s", err, want, out)
	}
}

// The receiver of the kernel side's transport refuses on receipt, before it decodes the
// message, a Hello or a frame of the plugin whose form it does not take: a compressed flag
// with the empty or the identity encoding, an encoding whose decompressor is not installed,
// a payload format that gRPC does not know, a decompression that fails and decompressed
// data that cannot be read. gRPC ends the call with INTERNAL and a text of its own for each,
// and the kernel side reads each as a message that does not decode: the handshake and the
// session end with protocol, the connection closes, and the log names the peer and the
// rule and nothing of the content (the second owner answers of 2026-12-04, answer 3, under
// ADR-041 decision 35; decisions 8, 10 and 18). The plugin speaks HTTP/2 with no library of
// gRPC, as a plugin not written in Go may, so that it sets the flag and the encoding of
// each message itself. The gzip of gRPC is registered in this binary, as any package of the
// kernel process may register it, so that a decompression can fail.
func TestFormsThatTheTransportRefuses(t *testing.T) {
	hello, _ := proto.Marshal(answer())
	identified, _ := proto.Marshal(&remotev0.PluginFrame{Id: 1, Re: 1, Message: &remotev0.PluginFrame_Identify{Identify: identify()}})
	for _, where := range []struct {
		what string
		body []byte
	}{{"a Hello", hello}, {"a frame", identified}} {
		var gz bytes.Buffer
		w := gzip.NewWriter(&gz)
		w.Write(where.body)
		w.Close()
		for _, form := range []struct {
			name, encoding string
			frame          []byte
		}{
			{"a compressed flag with the empty encoding", "", grpcFrame(1, where.body)},
			{"a compressed flag with the identity encoding", "identity", grpcFrame(1, where.body)},
			{"an encoding whose decompressor is not installed", "x-none", grpcFrame(1, where.body)},
			{"a payload format that gRPC does not know", "", grpcFrame(2, where.body)},
			{"a decompression that fails", "gzip", grpcFrame(1, where.body)},
			{"decompressed data that cannot be read", "gzip", grpcFrame(1, gz.Bytes()[:gz.Len()-8])},
		} {
			name := where.what + ": " + form.name
			t.Run(name, func(t *testing.T) {
				hello, session := httpMessage{"", grpcFrame(0, hello)}, httpMessage{form.encoding, form.frame}
				if where.what == "a Hello" {
					hello = session
				}
				log, l := newLog()
				c := overHTTP2(t, hello, session)
				err := c.Handshake(timeout(t, 5*time.Second), row(log))
				if !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) || !isStatus(c.Err(), codes.InvalidArgument, remote.ReasonProtocol) || !closed(c) {
					t.Errorf("%s: %v, the session %v, the connection closed: %v; want protocol for both and closed", name, err, c.Err(), closed(c))
				}
				if s := l.String(); !strings.Contains(s, "acme/echo") || !strings.Contains(s, where.what+" that does not decode") || strings.Contains(s, "echoers") {
					t.Errorf("the log of %s, want the peer and the rule and nothing of the content:\n%s", name, s)
				}
			})
		}
	}
}

// A message over its bound only once decompressed ends as it does when sent plain, with
// bound: a Hello over 4,096 bytes refuses the Hello, which the log names with the peer,
// the bound and the size, a first or a later frame over 4 MiB ends the session, and a
// reply over 4 MiB ends its call, and the session stays (decision 19 and its note of
// 2026-12-01). The receive limit of the kernel's transport refuses such a message after
// it decompresses it, with a text of gRPC of its own. A plugin that speaks HTTP/2 with no
// library of gRPC sends the Hello and the frames, and the server of a plugin compresses
// the reply; the gzip of gRPC is registered in this binary, as any package of the kernel
// process may register it.
func TestOverTheBoundOnceDecompressed(t *testing.T) {
	h := answer()
	h.Diagnostics["sdk"] = strings.Repeat("zebra", remote.HelloBytes)
	large, _ := proto.Marshal(h)
	plain, _ := proto.Marshal(answer())
	identified, _ := proto.Marshal(&remotev0.PluginFrame{Id: 1, Re: 1, Message: &remotev0.PluginFrame_Identify{Identify: identify()}})
	callback, _ := proto.Marshal(&remotev0.PluginFrame{Id: 2, Message: &remotev0.PluginFrame_Callback{Callback: &remotev0.Callback{Payload: make([]byte, remote.MessageBytes)}}})
	for _, tc := range []struct {
		name           string
		hello, session httpMessage
	}{
		{"a Hello", httpMessage{"gzip", grpcFrame(1, gzipped(large))}, httpMessage{}},
		{"a first frame", httpMessage{"", grpcFrame(0, plain)}, httpMessage{"gzip", grpcFrame(1, gzipped(callback))}},
		{"a later frame", httpMessage{"", grpcFrame(0, plain)}, httpMessage{"gzip", append(grpcFrame(0, identified), grpcFrame(1, gzipped(callback))...)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, l := newLog()
			c := overHTTP2(t, tc.hello, tc.session)
			err := c.Handshake(timeout(t, 5*time.Second), row(log))
			if tc.name == "a later frame" && err == nil {
				next(t, c.Done())
			}
			if !isStatus(c.Err(), codes.ResourceExhausted, remote.ReasonBound) || (err != nil || tc.name != "a later frame") && !isStatus(err, codes.ResourceExhausted, remote.ReasonBound) {
				t.Errorf("%s over its bound once decompressed: %v, the session %v; want bound for both", tc.name, err, c.Err())
			}
			if s := l.String(); tc.name == "a Hello" && (!strings.Contains(s, "acme/echo") || !strings.Contains(s, "4096 bytes") || !strings.Contains(s, "size=") || strings.Contains(s, "zebra")) {
				t.Errorf("the log of a Hello over its bound once decompressed, want the peer, the bound and the size and nothing of the content:\n%s", s)
			}
		})
	}
	t.Run("a reply", func(t *testing.T) {
		var calls atomic.Int32
		c := over(t, serving(&calls, func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
			if err := grpc.SetSendCompressor(s.Context(), "gzip"); err != nil {
				return err
			}
			return s.SendMsg(&remotev0.Result{Payload: make([]byte, remote.MessageBytes)})
		}), Timings{})
		if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
			t.Fatal(err)
		}
		err := c.Invoke(timeout(t, 5*time.Second), 1, echo, &remotev0.Result{}, new(remotev0.Result))
		if !isStatus(err, codes.ResourceExhausted, remote.ReasonBound) || calls.Load() != 1 || c.Err() != nil {
			t.Errorf("a reply over 4 MiB once decompressed: %#v, %d calls made, the session %v; want bound and the session kept", err, calls.Load(), c.Err())
		}
	})
}

// The kernel side reads as bound only the texts that a size limit of a transport writes
// on its calls. grpc-go writes "grpc: message after decompression larger than max (N vs.
// L)" only on a connection dialled with a legacy decompressor, and the connection of the
// kernel side has none, so a plugin that ends a call or its Hello with that text ends it
// as with any text of its own: the call with RESOURCE_EXHAUSTED and no reason, and the
// Hello with a dial that got no session, with no log of a Hello over its bound.
func TestNoTextOfALegacyDecompressor(t *testing.T) {
	const text = "grpc: message after decompression larger than max (%d vs. %d)"
	t.Run("a call", func(t *testing.T) {
		var calls atomic.Int32
		c := over(t, serving(&calls, func(metadata.MD, *remotev0.Result, grpc.ServerStream) error {
			return status.Errorf(codes.ResourceExhausted, text, remote.MessageBytes+1, remote.MessageBytes)
		}), Timings{})
		if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
			t.Fatal(err)
		}
		err := c.Invoke(timeout(t, 5*time.Second), 1, echo, &remotev0.Result{}, new(remotev0.Result))
		if !isStatus(err, codes.ResourceExhausted, "") || calls.Load() != 1 || c.Err() != nil {
			t.Errorf("a call that the plugin ends with the text of a legacy decompressor: %v, %d calls made, the session %v; want RESOURCE_EXHAUSTED with no reason and the session kept", err, calls.Load(), c.Err())
		}
	})
	t.Run("a Hello", func(t *testing.T) {
		log, l := newLog()
		c := over(t, &plugin{hello: func(context.Context, *handshake.Hello) (*handshake.Hello, error) {
			return nil, status.Errorf(codes.ResourceExhausted, text, remote.HelloBytes+1, remote.HelloBytes)
		}}, Timings{})
		err := c.Handshake(timeout(t, 5*time.Second), row(log))
		if !errors.Is(err, ErrNoSession) || isStatus(err, codes.ResourceExhausted, remote.ReasonBound) || strings.Contains(l.String(), "refused the Hello") {
			t.Errorf("a Hello that the plugin refuses with the text of a legacy decompressor: %v; want a dial that got no session, and no log of a Hello over its bound:\n%s", err, l.String())
		}
	})
}

// gzipped is b compressed with gzip, as the gzip of gRPC compresses a message.
func gzipped(b []byte) []byte {
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(b)
	w.Close()
	return gz.Bytes()
}

// grpcFrame is a message of gRPC as the wire carries it: its payload format, the length of
// payload in four bytes, big-endian, and payload.
func grpcFrame(format byte, payload []byte) []byte {
	return append(binary.BigEndian.AppendUint32([]byte{format}, uint32(len(payload))), payload...)
}

// httpMessage is the answer of the plugin of overHTTP2 to a call: the encoding that its
// headers name, none when it is empty, and the bytes of its body.
type httpMessage struct {
	encoding string
	body     []byte
}

// overHTTP2 serves a plugin that answers the Hello call with hello, and then the status
// OK, and the session with session once it has read the kernel's Open, which it then holds
// open until the kernel ends it, over HTTP/2 in plaintext with no library of gRPC, and
// returns the kernel side over a connection to it.
func overHTTP2(t testing.TB, hello, session httpMessage) *Conn {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	srv := &http.Server{Protocols: &protocols, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, call := session, r.URL.Path == handshake.Handshake_Hello_FullMethodName
		if call {
			m = hello
			io.Copy(io.Discard, r.Body)
		} else if head := make([]byte, 5); len(m.body) > 0 {
			// The kernel's Open first, as a plugin that keeps the protocol reads it before it
			// answers it: an Identify that the reader reads before Open is sent is an answer
			// that no request waits for.
			if _, err := io.ReadFull(r.Body, head); err == nil {
				io.CopyN(io.Discard, r.Body, int64(binary.BigEndian.Uint32(head[1:])))
			}
		}
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		if m.encoding != "" {
			w.Header().Set("Grpc-Encoding", m.encoding)
		}
		w.Write(m.body)
		http.NewResponseController(w).Flush()
		if !call {
			<-r.Context().Done()
		}
		w.Header().Set("Grpc-Status", "0")
	})}
	go srv.Serve(lis)
	cc, err := grpc.NewClient("passthrough:///plugin", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	c := Over(cc, Timings{})
	t.Cleanup(func() { c.Close(); srv.Close() })
	return c
}

// A verdict of the gate or a Peer.ValidID that calls runtime.Goexit takes the form of a
// panic of that function: it is never an admission, so no Activate can follow, and the
// kernel side closes the connection and then calls runtime.Goexit again on the goroutine
// that called Handshake, as it raises a panic of either again there. ValidID runs inside
// the handshake bound, as the verdict does: one that has not returned when the bound
// passes is a failed handshake, and the connection is closed. A runtime.Goexit of either
// that comes after the bound is logged, as a panic then is, with the function and its
// stack (the owner answers of 2026-12-04 on group 1, answer 1, under ADR-041 decision 35;
// reading 8 of the addition of 2026-12-01).
func TestGoexitInTheHandshake(t *testing.T) {
	for _, tc := range []struct {
		name           string
		edit           func(p *Peer, release <-chan struct{})
		goexit, logged bool
	}{
		{"a verdict that calls runtime.Goexit", func(p *Peer, _ <-chan struct{}) {
			p.Verdict = func(context.Context, Identity) error { runtime.Goexit(); return nil }
		}, true, false},
		{"a ValidID that calls runtime.Goexit", func(p *Peer, _ <-chan struct{}) {
			p.ValidID = func(string) error { runtime.Goexit(); return nil }
		}, true, false},
		{"a ValidID past the bound", func(p *Peer, release <-chan struct{}) {
			p.ValidID = func(string) error { <-release; return nil }
		}, false, false},
		{"a ValidID that calls runtime.Goexit past the bound", func(p *Peer, _ <-chan struct{}) {
			p.ValidID = func(string) error { time.Sleep(time.Second); runtime.Goexit(); return nil }
		}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			c := over(t, &plugin{}, Timings{Handshake: 300 * time.Millisecond})
			t.Cleanup(func() { c.Close() })
			log, l := newLog()
			p := row(log)
			tc.edit(&p, release)
			type end struct {
				err             error
				returned, raise bool
			}
			ends := make(chan end, 1)
			go func() {
				var e end
				defer func() { e.raise = recover() != nil; ends <- e }()
				e.err = c.Handshake(timeout(t, 10*time.Second), p)
				e.returned = true
			}()
			var e end
			select {
			case e = <-ends:
			case <-time.After(5 * time.Second):
				t.Fatal("Handshake has not ended 5 s after it started, with a handshake bound of 300 ms")
			}
			switch {
			case e.raise:
				t.Errorf("Handshake raised a panic, want runtime.Goexit or an error")
			case tc.goexit && e.returned:
				t.Errorf("Handshake returned %v, want runtime.Goexit called again on its goroutine", e.err)
			case !tc.goexit && (!e.returned || !errors.Is(e.err, context.DeadlineExceeded)):
				t.Errorf("Handshake: returned %v with %v, want the handshake bound", e.returned, e.err)
			}
			if !ended(c, time.Second) || c.Err() == nil {
				t.Errorf("the connection closed: %v; the session: %v", closed(c), c.Err())
			}
			logged := func() bool {
				return strings.Contains(l.String(), "after the handshake bound") && strings.Contains(l.String(), "function=Peer.ValidID") &&
					strings.Contains(l.String(), "TestGoexitInTheHandshake")
			}
			for end := time.Now().Add(3 * time.Second); tc.logged && !logged() && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			}
			if tc.logged && !logged() {
				t.Errorf("a ValidID that calls runtime.Goexit after the bound is not logged with its function and its stack:\n%s", l.String())
			}
		})
	}
}

// A panic of a hook of the caller, Peer.Register or Peer.Unregister on the reader of the
// session and Peer.Callback on the goroutine of its callback, is recovered there, logged
// with its value and its stack, and ends the session as a refusal that fails the proxy,
// INTERNAL, which the step that waits returns, and Deactivate after it; the kernel process
// goes on. So is a panic of the error that a hook returns, whose Error, As, Is or Unwrap
// remote.StatusOf calls, as the Error of a typed nil pointer may. The cases run in a
// process of their own, which a panic on another goroutine would end (the second owner
// answers of 2026-12-01 on group 1, under ADR-041 decision 35). A hook that calls
// runtime.Goexit takes the form of a panic of the hook, and so ends the session as its
// panic does (the owner answers of 2026-12-04 on group 1, answer 1). In each case the
// session ends with no Bye, and the frame whose hook ended it gets no Result: the plugin
// reads neither after that frame.
func TestHookPanic(t *testing.T) {
	const child = "AIOPS_KERNELSIDE_HOOK_PANIC"
	hooks := []string{"Register", "Unregister", "Callback"}
	if how := os.Getenv(child); how != "" {
		// Each plugin reads to the end of the stream, into after, the frames of the kernel
		// that follow the frame whose hook it triggers.
		plugins := map[string]func(s session, o *remotev0.Open, after chan<- *remotev0.KernelFrame) error{
			// While Activate waits for Activated.
			"Register": func(s session, o *remotev0.Open, after chan<- *remotev0.KernelFrame) error {
				if _, err := s.Recv(); err != nil {
					return err
				}
				if err := s.Send(register(o.Activation, 1)); err != nil {
					return err
				}
				return drain(s, after)
			},
			"Unregister": func(s session, o *remotev0.Open, after chan<- *remotev0.KernelFrame) error {
				if _, err := activate(s, ok0); err != nil {
					return err
				}
				if _, err := result(s, register(o.Activation, 1)); err != nil {
					return err
				}
				if err := s.Send(unregister(o.Activation, 1)); err != nil {
					return err
				}
				return drain(s, after)
			},
			"Callback": func(s session, o *remotev0.Open, after chan<- *remotev0.KernelFrame) error {
				if _, err := activate(s, ok0); err != nil {
					return err
				}
				if err := s.Send(callback(o.Activation, 1)); err != nil {
					return err
				}
				return drain(s, after)
			},
		}
		for _, hook := range hooks {
			boom, want := func() error { panic("the hook " + hook + " panicked") }, []string{"the hook " + hook + " panicked", "TestHookPanic"}
			switch how {
			case "error":
				var none *hookError
				boom, want = func() error { return none }, []string{"nil pointer dereference", "(*hookError).Error"}
			case "goexit":
				boom, want = func() error { runtime.Goexit(); return nil }, []string{"runtime.Goexit", "TestHookPanic"}
			}
			log, l := newLog()
			p := row(log)
			switch hook {
			case "Register":
				p.Register = func(context.Context, *remotev0.Register) error { return boom() }
			case "Unregister":
				p.Unregister = func(context.Context, uint64) error { return boom() }
			case "Callback":
				p.Callback = func(context.Context, *remotev0.Callback) ([]byte, error) { return nil, boom() }
			}
			after := make(chan *remotev0.KernelFrame, 64)
			c := over(t, &plugin{session: script(identify(), func(s session, o *remotev0.Open) error { return plugins[hook](s, o, after) })}, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), p); err != nil {
				t.Fatal(err)
			}
			err := c.Activate(timeout(t, 5*time.Second), "g1", []byte(`{}`))
			if err == nil && ended(c, 2*time.Second) {
				err = c.Deactivate(timeout(t, 5*time.Second))
			}
			logged := strings.Contains(l.String(), want[0]) && strings.Contains(l.String(), want[1])
			var answered []string
			for _, f := range all(after) {
				if f.GetBye() != nil || f.GetResult() != nil {
					answered = append(answered, f.String())
				}
			}
			fmt.Printf("%s: %v; the session: %v; closed: %v; logged: %v; a Bye or a Result after the frame: %q\n", hook,
				isStatus(err, codes.Internal, "") && !errors.Is(err, ErrLost), isStatus(c.Err(), codes.Internal, ""), closed(c), logged, answered)
		}
		return
	}
	run := func(t testing.TB, how string) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHookPanic$", "-test.count=1")
		cmd.Env = append(os.Environ(), child+"="+how)
		out, err := cmd.CombinedOutput()
		for _, hook := range hooks {
			want := hook + ": true; the session: true; closed: true; logged: true; a Bye or a Result after the frame: []"
			if err != nil || !strings.Contains(string(out), want) {
				t.Errorf("a hook that panics (%s): %v, want %q in\n%s", how, err, want, out)
			}
		}
	}
	run(t, "panic")
	run(t, "error")
	run(t, "goexit")
}

// hookError is an error whose Error reads its field, which panics on a typed nil of it.
type hookError struct{ msg string }

func (e *hookError) Error() string { return e.msg }
