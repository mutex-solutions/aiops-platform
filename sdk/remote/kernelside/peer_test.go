// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/test/bufconn"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// session is the plugin's end of the session.
type session = grpc.BidiStreamingServer[remotev0.KernelFrame, remotev0.PluginFrame]

// plugin is the scripted plugin peer of the tests: the generated server glue of the
// handshake call and of the session, and for any other method the service of a
// definition, served over a connection of the transport in memory. A nil hello answers
// the Hello of a plugin that speaks the majors of the module; a nil session answers Open
// with the Identify of the kept manifest and reads to the end of the stream. server
// holds options of its server, as a window of the transport of a fixed size; kernel,
// unless it is nil, wraps the kernel's end of the connection, and own, unless it is nil,
// the plugin's end of each connection that serveAt accepts.
type plugin struct {
	hello   func(context.Context, *handshake.Hello) (*handshake.Hello, error)
	session func(session) error
	call    func(method string, s grpc.ServerStream) error
	server  []grpc.ServerOption
	kernel  func(net.Conn) net.Conn
	own     func(net.Conn) net.Conn
}

func (p *plugin) Hello(ctx context.Context, h *handshake.Hello) (*handshake.Hello, error) {
	if p.hello == nil {
		return answer(), nil
	}
	return p.hello(ctx, h)
}

func (p *plugin) Session(s session) error {
	if p.session == nil {
		return script(identify(), nil)(s)
	}
	return p.session(s)
}

// answer is the Hello of a plugin that speaks the majors of the module.
func answer() *handshake.Hello {
	return &handshake.Hello{Majors: remote.Majors(), Kind: handshake.Kind_PLUGIN, Diagnostics: map[string]string{"sdk": "github.com/mutex-solutions/aiops-platform/sdk/remotehost"}}
}

// over serves p and returns the kernel side, with tm, over a connection to it made with
// opts.
func over(t testing.TB, p *plugin, tm Timings, opts ...grpc.DialOption) *Conn {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	server := slices.Clone(p.server)
	if p.call != nil {
		server = append(server, grpc.UnknownServiceHandler(func(_ any, s grpc.ServerStream) error {
			m, _ := grpc.MethodFromServerStream(s)
			return p.call(m, s)
		}))
	}
	srv := grpc.NewServer(server...)
	handshake.RegisterHandshakeServer(srv, p)
	remotev0.RegisterRemoteServer(srv, p)
	go srv.Serve(lis)
	cc, err := grpc.NewClient("passthrough:///plugin", append(opts, grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			conn, err := lis.DialContext(ctx)
			if err == nil && p.kernel != nil {
				conn = p.kernel(conn)
			}
			return conn, err
		}))...)
	if err != nil {
		t.Fatal(err)
	}
	c := Over(cc, tm)
	t.Cleanup(func() { c.Close(); srv.Stop() })
	return c
}

// kept is the row of the tests: the activation id that the kernel sends, and the id and
// the version of the kept manifest.
var kept = remote.ID{Replica: [16]byte{0xa1, 0xb2, 0xc3}, Epoch: 7}

// row is the Peer of the tests: a validator and a verdict that admit, and log.
func row(log *slog.Logger) Peer {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return Peer{Activation: kept, Plugin: "acme/echo", Version: "1.2.3", Release: "v0.9.0", Log: log,
		ValidID: func(string) error { return nil }, Verdict: func(context.Context, Identity) error { return nil }}
}

// identify is the Identify of the kept manifest.
func identify() *remotev0.Identify {
	return &remotev0.Identify{Plugin: "acme/echo", Version: "1.2.3", ManifestDigest: "sha256:" + strings.Repeat("ab", 32), Definitions: []string{"echoers@0.2"}}
}

// script is a session of the plugin that reads Open, answers it with id and goes on with
// rest, or drains the stream when rest is nil.
func script(id *remotev0.Identify, rest func(s session, open *remotev0.Open) error) func(session) error {
	return func(s session) error {
		f, err := s.Recv()
		if err != nil {
			return err
		}
		if err := s.Send(&remotev0.PluginFrame{Id: 1, Re: f.Id, Message: &remotev0.PluginFrame_Identify{Identify: id}}); err != nil {
			return err
		}
		if rest == nil {
			return drain(s, nil)
		}
		return rest(s, f.GetOpen())
	}
}

// drain reads the frames of the kernel until the end of the stream, each into frames
// unless it is nil.
func drain(s session, frames chan<- *remotev0.KernelFrame) error {
	for {
		f, err := s.Recv()
		if err != nil {
			if frames != nil {
				close(frames)
			}
			return nil
		}
		if frames != nil {
			frames <- f
		}
	}
}

// activate reads Activate and answers Activated with st.
func activate(s session, st *remotev0.Status) (*remotev0.Activate, error) {
	f, err := s.Recv()
	if err != nil {
		return nil, err
	}
	a := f.GetActivate()
	if a == nil {
		return nil, errors.New("the frame after Identify is not Activate: " + f.String())
	}
	return a, s.Send(&remotev0.PluginFrame{Id: 2, Re: f.Id, Message: &remotev0.PluginFrame_Activated{Activated: &remotev0.Activated{Activation: a.Activation, Status: st}}})
}

// result sends f and reads the Result that answers it.
func result(s session, f *remotev0.PluginFrame) (*remotev0.Status, error) {
	if err := s.Send(f); err != nil {
		return nil, err
	}
	r, err := s.Recv()
	if err != nil {
		return nil, err
	}
	if r.GetResult() == nil || r.Re != f.Id {
		return nil, errors.New("not the Result of the frame: " + r.String())
	}
	return r.GetResult().GetStatus(), nil
}

// logs is a log that a test reads.
type logs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func newLog() (*slog.Logger, *logs) {
	l := &logs{}
	return slog.New(slog.NewTextHandler(l, nil)), l
}

// timeout is a context that ends with the test, or after d.
func timeout(t testing.TB, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

// heldUntil is a context whose Done returns once ended is closed: a step that reads it
// in its wait reaches that wait only then, as a step that load holds after its send.
type heldUntil struct {
	context.Context
	ended <-chan struct{}
}

func (h heldUntil) Done() <-chan struct{} {
	<-h.ended
	return h.Context.Done()
}

// heldAfterOpen is a stats handler of the kernel's connection that holds the goroutine
// that sends Open, once Open is written, until ended is closed: the handshake reaches its
// wait for Identify only then, as a step that load holds after its send.
type heldAfterOpen struct{ ended func() <-chan struct{} }

func (h heldAfterOpen) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context   { return ctx }
func (h heldAfterOpen) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context { return ctx }
func (h heldAfterOpen) HandleConn(context.Context, stats.ConnStats)                       {}
func (h heldAfterOpen) HandleRPC(_ context.Context, s stats.RPCStats) {
	if p, ok := s.(*stats.OutPayload); ok {
		if f, ok := p.Payload.(*remotev0.KernelFrame); ok && f.GetOpen() != nil {
			<-h.ended()
		}
	}
}

// isStatus says whether err is a status of the kernel side with code and reason.
func isStatus(err error, code codes.Code, reason string) bool {
	var e *remote.Error
	return errors.As(err, &e) && e.Code == code && e.Reason == reason
}

// closed says whether the kernel side has closed its connection.
func closed(c *Conn) bool { return c.cc.GetState() == connectivity.Shutdown }

// next is the next value of ch; after 5 s with none it fails t.
func next[T any](t testing.TB, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("the plugin did not get there")
		panic("unreachable")
	}
}

// all is each value of ch until it is closed, or those that came within 5 s.
func all[T any](ch <-chan T) []T {
	var out []T
	end := time.After(5 * time.Second)
	for {
		select {
		case v, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, v)
		case <-end:
			return out
		}
	}
}

// ended waits up to d for the session to end and says whether it did.
func ended(c *Conn, d time.Duration) bool {
	select {
	case <-c.Done():
		return true
	case <-time.After(d):
		return false
	}
}
