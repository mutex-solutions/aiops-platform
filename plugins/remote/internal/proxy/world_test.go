// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"

	aiopsremote "github.com/mutex-solutions/aiops-platform/plugins/remote"
	"github.com/mutex-solutions/aiops-platform/plugins/remote/internal/proxy"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	echoersfake "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	sidecarsfake "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The world of the tests of the proxy: a kernel of kerneltest with the fakes of sidecars
// and launch and the recording dispatcher of echoers, a throwaway home with the kernel's
// pair and the pin of acme/echo, a scripted handshake entry of the gate, and a scripted
// instance of acme/echo over TLS on the loopback. The proxy value is the one of New on
// the defined value of plugins/remote, and it dials with kernelside.Dial and the short
// Timings below. The module sdk/remote cannot use the pair function of the operations
// plugin, and a plugin imports no other plugin, so the tests make their own pairs, in the
// form of ADR-041 decision 20.

const id = "acme/echo"

// short are the Timings of the tests, which run on kernel deadlines of 10 s.
var short = kernelside.Timings{Handshake: 800 * time.Millisecond, UpdateConfig: 500 * time.Millisecond, Ping: 150 * time.Millisecond,
	Pong: time.Second, Deactivate: 500 * time.Millisecond, Budget: 1500 * time.Millisecond, FirstWait: 20 * time.Millisecond,
	LastWait: 100 * time.Millisecond, Held: 400 * time.Millisecond, LossWindow: time.Minute}

// adapters is the table of the tests: echoers, through its generated kernel half.
var adapters = []proxy.Adapter{{Definition: remoteechoers.Definition, Key: echoers.Key, Label: echoers.Label,
	Register: func(c *kernel.Context, name string, _ []byte, call remote.Invoker, effect uint64) error {
		return echoers.Key.Of(c).Register(c, name, remoteechoers.NewEchoer(call, effect))
	}}}

// pair is a key pair and its certificate.
type pair struct {
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
}

func newPair(t testing.TB, uri string, eku x509.ExtKeyUsage) pair {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(uri)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: uri}, URIs: []*url.URL{u},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{eku}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return pair{key, cert}
}

func (p pair) certPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p.cert.Raw})
}

func (p pair) fingerprint() string {
	sum := sha256.Sum256(p.cert.Raw)
	return hex.EncodeToString(sum[:])
}

// gate is the scripted handshake entry: each function, when it is set, judges.
type gate struct {
	mu                 sync.Mutex
	verdict            func() error
	register, callback func(definition string) error
	digests            []string
}

func (g *gate) ValidID(string) error { return nil }

func (g *gate) Verdict(_, _ []uint32, digest string, _ []string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.digests = append(g.digests, digest)
	if g.verdict != nil {
		return g.verdict()
	}
	return nil
}

func (g *gate) Register(definition, _, _ string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.register != nil {
		return g.register(definition)
	}
	return nil
}

func (g *gate) Callback(definition string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.callback != nil {
		return g.callback(definition)
	}
	return nil
}

// denial is a denial of the gate, which names its check as boot's does.
type denial struct {
	check  int
	reason string
}

func (d denial) Error() string  { return fmt.Sprintf("gate check %d: %s", d.check, d.reason) }
func (d denial) GateCheck() int { return d.check }

// logs is the log of the kernel, which a test reads.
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

type world struct {
	t            testing.TB
	root         *kernel.Root
	side         *sidecarsfake.Sidecars
	echo         *echoersfake.Registry
	tenants      *tenantsfake.Fake
	gate         *gate
	logs         *logs
	home         string
	kernel       pair
	instance     pair
	timings      kernelside.Timings
	load         time.Duration                                 // the proxy's load deadline, by default the kernel's
	callbacks    []proxy.Callback                              // the definitions marked callback that the value may serve
	dialed       func(ctx context.Context, c *kernelside.Conn) // unless nil, runs after each dial that connects, before it returns
	dialing      func()                                        // unless nil, runs at the start of each dial, before kernelside.Dial
	reconnectEnd func(time.Time)                               // unless nil, receives the end of each reconnect budget
	reason       atomic.Pointer[string]                        // what the proxy reported to this mount
}

// newWorld makes the world, whose kernel takes opts, with the line of acme/echo unset.
func newWorld(t testing.TB, opts ...kerneltest.Option) *world { return build(t, nil, opts) }

// build makes the world with the provider of sidecars lines provides, or the fake where
// lines is nil.
func build(t testing.TB, lines *lines, opts []kerneltest.Option) *world {
	t.Helper()
	return buildWith(t, lines, kernel.Plugin{}, opts)
}

// buildWith makes the world of build with the dispatcher of echoers that echo provides,
// or the recording one where echo has no Apply, whose registry w.echo then holds.
func buildWith(t testing.TB, lines *lines, echo kernel.Plugin, opts []kerneltest.Option) *world {
	t.Helper()
	w := &world{t: t, gate: &gate{}, logs: &logs{}, home: t.TempDir(), timings: short,
		kernel:   newPair(t, "aiops://kernel", x509.ExtKeyUsageClientAuth),
		instance: newPair(t, "aiops://plugin/"+id, x509.ExtKeyUsageServerAuth)}
	log := kerneltest.WithConfig(func(c *kernel.Config) {
		c.LogHandler = slog.NewTextHandler(w.logs, &slog.HandlerOptions{Level: slog.LevelDebug})
	})
	// Capture the deadline after the case's options have taken effect.
	limits := kerneltest.WithConfig(func(c *kernel.Config) { w.load = c.LoadDeadline })
	w.root = kerneltest.New(t, slices.Concat([]kerneltest.Option{log}, opts, []kerneltest.Option{limits})...)
	var sp kernel.Plugin
	if lines == nil {
		w.side, sp = sidecarsfake.New()
		w.side.Recheck = func() { _ = w.root.Notify(context.Background(), sidecars.Key) }
	} else {
		sp = lines.plugin()
	}
	l, lp := launchfake.New()
	l.Flags = map[string]string{"home": w.home}
	l.HandshakeFn = func([]byte) (launch.HandshakeEntry, error) { return w.gate, nil }
	if echo.Apply == nil {
		w.echo, echo = echoersfake.New()
	}
	var tp kernel.Plugin
	w.tenants, tp = tenantsfake.New()
	kerneltest.Mount(w.root, sp, lp, echo, tp)
	key, err := x509.MarshalECPrivateKey(w.kernel.key)
	if err != nil {
		t.Fatal(err)
	}
	w.write("remote/kernel/key.pem", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: key}))
	w.write("remote/kernel/cert.pem", w.kernel.certPEM())
	w.write("remote/pins/"+id+"/cert.pem", w.instance.certPEM())
	return w
}

// absent returns an address of the loopback where nothing listens, held until the test ends by a socket
// that is bound to it and never listens: a dial there is refused, and no other socket of the host takes the
// port. A listener that names it may have it, as often as it likes, since both have SO_REUSEADDR, which
// net.Listen sets.
func absent(t testing.TB) string {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	if err := errors.Join(syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1), syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}})); err != nil {
		t.Fatal(err)
	}
	sa, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("127.0.0.1:%d", sa.(*syscall.SockaddrInet4).Port)
}

// The port of an instance that is down waits for it, and no other socket of the host takes it.
func TestAnInstanceThatIsDownKeepsItsPort(t *testing.T) {
	w := newWorld(t)
	in := w.serve(&instance{}, &w.instance, "a1")
	w.want(w.mount(nil), kernel.Active) // so the server has its listener, which Stop closes before it returns
	in.srv.Stop()
	other := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error { // as a connection has it, which shares no port
		var err error
		return errors.Join(c.Control(func(fd uintptr) { err = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 0) }), err)
	}}
	if l, err := other.Listen(t.Context(), "tcp", in.addr); err == nil {
		l.Close()
		t.Error("another socket has the port of an instance that is down")
	}
	w.serve(in, &w.instance, "a2")
}

// write writes a file of the home.
func (w *world) write(rel string, b []byte) {
	w.t.Helper()
	p := filepath.Join(w.home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// manifest is the kept manifest of acme/echo, which registers echoers.
func manifest() plugin.Manifest {
	return plugin.Manifest{ManifestVersion: "1.0", ID: id, Version: "1.2.3", Runtimes: []string{"remote"},
		Generated: plugin.Generated{Registers: []plugin.KeyRef{{Key: "echoers", Major: 0}},
			ConfigSchema: map[string]any{"type": "object", "properties": map[string]any{"greeting": map[string]any{"type": "string"}}}}}
}

// value is the proxy value of acme/echo.
func (w *world) value() kernel.Plugin {
	w.t.Helper()
	tm := w.timings
	opts := proxy.Options{Adapters: adapters, Release: "v0.9.0", Timings: tm, Limits: w.limits(), Callbacks: w.callbacks,
		Report: func(text string) { w.reason.Store(&text) },
		Dial: func(ctx context.Context, endpoint string, files kernelside.Files) (*kernelside.Conn, error) {
			if w.dialing != nil {
				w.dialing()
			}
			c, err := kernelside.Dial(ctx, endpoint, files, tm)
			if err == nil && w.dialed != nil {
				w.dialed(ctx, c)
			}
			return c, err
		}}
	if w.reconnectEnd != nil {
		proxy.SetReconnectEnd(&opts, w.reconnectEnd)
	}
	v, err := proxy.New(aiopsremote.Plugin, []byte("the kept plugin.yaml"), manifest(), plugin.ContributionSet{Registries: []kernel.AnyKey{echoers.Key}}, opts)
	if err != nil {
		w.t.Fatal(err)
	}
	return v
}

// limits is what the process gives the proxy: its load deadline and the defaults of the
// bounds of telemetry.
func (w *world) limits() launch.RemoteLimits {
	return launch.RemoteLimits{Load: w.load, Series: 200, AttributeKeys: 8, ValueBytes: 128, ExportsPerSecond: 5, RecordsPerExport: 1000}
}

// mount mounts the proxy value with the config cfg.
func (w *world) mount(cfg any) *kernel.Fiber { return w.root.Plugin(w.value(), cfg) }

func (w *world) wantReason(want string) {
	w.t.Helper()
	got := w.reason.Load()
	if got == nil {
		w.t.Fatal("no report from the proxy")
	}
	if *got != want {
		w.t.Errorf("the mount received %q, want %q", *got, want)
	}
}

// until polls cond until it holds, for up to 5 s.
func until(t testing.TB, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("after 5 s: %s", what)
		}
	}
}

// state is the state of f.
func (w *world) state(f *kernel.Fiber) kernel.State {
	st, err := f.State(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	return st
}

// want waits up to 5 s until f is in st.
func (w *world) want(f *kernel.Fiber, st kernel.State) {
	w.t.Helper()
	for end := time.Now().Add(5 * time.Second); w.state(f) != st; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatalf("after 5 s the proxy is %s, want %s: %s", w.state(f), st, w.snapshot(f).Error)
		}
	}
}

func (w *world) snapshot(f *kernel.Fiber) kernel.FiberSnapshot {
	ss, err := w.root.Snapshots(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	for _, s := range ss {
		if s.ID == f.ID() {
			return s
		}
	}
	return kernel.FiberSnapshot{}
}

// failed waits until f is FAILED, and returns its error, the first of the diagnostics
// that the snapshot joins.
func (w *world) failed(f *kernel.Fiber) string {
	w.t.Helper()
	w.want(f, kernel.Failed)
	said, _, _ := strings.Cut(w.snapshot(f).Error, "\n")
	return said
}

// states is the states that the events of the kernel give f.
func (w *world) states(f *kernel.Fiber) []kernel.State {
	events, err := w.root.Events(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	var out []kernel.State
	for _, e := range events {
		if e.Kind == "state" && e.Fiber == f.ID() {
			out = append(out, e.State)
		}
	}
	return out
}

// next is the next value of ch; after 10 s with none it fails t.
func next[T any](t testing.TB, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("the instance did not get there")
		panic("unreachable")
	}
}

// session is the plugin's end of a session.
type session = grpc.BidiStreamingServer[remotev0.KernelFrame, remotev0.PluginFrame]

// instance is the scripted instance of acme/echo: a TLS server of the handshake call, the
// session and the service Echoer, with the instance's pair and the kernel's certificate
// as the one it accepts, or another pair or none (plaintext) where the test says.
type instance struct {
	addr     string
	accepted atomic.Int32
	hellos   atomic.Int32
	opened   atomic.Int32
	// hello, unless it is nil, ends the nth Hello call, from 1, with its error; refuse,
	// unless it is nil, ends each session with its error before the session reads Open;
	// play plays the nth session, from 1, and returns when the plugin ends it; identify
	// edits the Identify of each session. A nil play activates with OK and holds the
	// session.
	hello    func(ctx context.Context, n int) error
	majors   []uint32 // nil for the majors of the test binary
	refuse   func() error
	play     func(n int, p *peer) error
	identify func(*remotev0.Identify)
	echo     func(ctx context.Context)       // unless nil, each call of Echo runs it before it answers
	other    grpc.StreamHandler              // unless nil, serves each call of a service that the instance does not name
	heard    atomic.Pointer[handshake.Hello] // the last Hello of the kernel
	opens    chan *remotev0.Open
	echoes   chan echoCall
	srv      *grpc.Server
}

// echoCall is a call of Echo that the instance served: its message and metadata.
type echoCall struct {
	msg, activation, effect string
}

type counting struct {
	net.Listener
	n *atomic.Int32
}

func (l counting) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.n.Add(1)
	}
	return c, err
}

// serve serves in over TLS with the pair own, or in plaintext where own is nil, on the
// address of in where it has one, and sets the line of acme/echo to its address with
// attempt.
func (w *world) serve(in *instance, own *pair, attempt string) *instance {
	w.t.Helper()
	if in.addr == "" {
		in.addr = absent(w.t)
	}
	lis, err := net.Listen("tcp", in.addr)
	if err != nil {
		w.t.Fatal(err)
	}
	in.opens, in.echoes = make(chan *remotev0.Open, 64), make(chan echoCall, 64)
	var opts []grpc.ServerOption
	if own != nil {
		kernel := w.kernel.cert.Raw
		opts = append(opts, grpc.Creds(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAnyClientCert,
			Certificates: []tls.Certificate{{Certificate: [][]byte{own.cert.Raw}, PrivateKey: own.key}},
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
				if len(raw) == 0 || !bytes.Equal(raw[0], kernel) {
					return errors.New("not the kernel's certificate")
				}
				return nil
			}})))
	}
	if in.other != nil {
		opts = append(opts, grpc.UnknownServiceHandler(in.other))
	}
	srv := grpc.NewServer(opts...)
	in.srv = srv
	handshake.RegisterHandshakeServer(srv, in)
	remotev0.RegisterRemoteServer(srv, in)
	remoteechoers.RegisterEchoerServer(srv, echoServer{in})
	go srv.Serve(counting{lis, &in.accepted})
	w.t.Cleanup(srv.Stop)
	if w.side != nil {
		w.side.Set(id, in.addr, attempt)
	}
	return in
}

// lines is a provider of sidecars that a test moves: its availability check admits while
// ready holds, and Endpoint answers ErrNotReady until a lookup that ready takes, or else
// line, with no recheck of its own. held, unless it is nil, runs after each report.
type lines struct {
	mu      sync.Mutex
	admit   bool
	ready   func(lookup int) bool
	line    sidecars.Endpoint
	lookups int
	reports int
	slow    time.Duration // unless zero, each lookup takes this long
	held    func()
}

func (l *lines) set(admit bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.admit = admit
}

// count is the lookups and the reports so far.
func (l *lines) count() (int, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lookups, l.reports
}

func (l *lines) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/lines", Provides: []kernel.AnyKey{sidecars.Key}, Apply: func(c *kernel.Context, _ any) error {
		return sidecars.Key.Provide(c, l, kernel.Available(func(*kernel.Context) bool {
			l.mu.Lock()
			defer l.mu.Unlock()
			return l.admit
		}))
	}})
}

func (l *lines) Endpoint(string) (sidecars.Endpoint, error) {
	l.mu.Lock()
	l.lookups++
	ready, line, slow := l.ready(l.lookups), l.line, l.slow
	l.mu.Unlock()
	if slow > 0 {
		time.Sleep(slow)
	}
	if !ready {
		return sidecars.Endpoint{}, sidecars.ErrNotReady
	}
	return line, nil
}

func (l *lines) Report(string, string) {
	l.mu.Lock()
	l.reports++
	held := l.held
	l.mu.Unlock()
	if held != nil {
		held()
	}
}

func (in *instance) Hello(ctx context.Context, h *handshake.Hello) (*handshake.Hello, error) {
	in.heard.Store(h)
	n := int(in.hellos.Add(1))
	if in.hello != nil {
		if err := in.hello(ctx, n); err != nil {
			return nil, err
		}
	}
	majors := in.majors
	if majors == nil {
		majors = remote.Majors()
	}
	return &handshake.Hello{Majors: majors, Kind: handshake.Kind_PLUGIN, Diagnostics: map[string]string{"sdk": "scripted"}}, nil
}

func (in *instance) Session(s session) error {
	if in.refuse != nil {
		if err := in.refuse(); err != nil {
			return err
		}
	}
	f, err := s.Recv()
	if err != nil {
		return err
	}
	in.opens <- f.GetOpen()
	ident := &remotev0.Identify{Plugin: id, Version: "1.2.3", ManifestDigest: "sha256:" + strings.Repeat("ab", 32),
		Definitions: []string{"echoers@0.2"}, Features: []string{"x-later"}}
	if in.identify != nil {
		in.identify(ident)
	}
	p := &peer{s: s, open: f.GetOpen(), frames: make(chan *remotev0.KernelFrame, 256), done: make(chan struct{})}
	if _, err := p.send(&remotev0.PluginFrame{Re: f.Id, Message: &remotev0.PluginFrame_Identify{Identify: ident}}); err != nil {
		return err
	}
	go p.read()
	n := int(in.opened.Add(1))
	if in.play == nil {
		if p.activate(nil) == nil {
			return nil
		}
		return p.hold()
	}
	return in.play(n, p)
}

type echoServer struct{ in *instance }

func (e echoServer) Echo(ctx context.Context, r *remoteechoers.EchoRequest) (*remoteechoers.EchoReply, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	e.in.echoes <- echoCall{r.GetMsg(), strings.Join(md.Get(remote.MetadataActivation), ","), strings.Join(md.Get(remote.MetadataEffect), ",")}
	if e.in.echo != nil {
		e.in.echo(ctx)
	}
	return &remoteechoers.EchoReply{Result: "remote:" + r.GetMsg()}, nil
}

// peer is the plugin's end of one session. Its reader answers each Ping with Pong unless
// silent, each Deactivate with Deactivated unless deaf, and each UpdateConfig with
// ConfigUpdated and the status updated unless mute, and hands every other frame, and
// those, to frames.
type peer struct {
	s       session
	open    *remotev0.Open
	mu      sync.Mutex
	next    uint64
	frames  chan *remotev0.KernelFrame
	done    chan struct{}
	silent  atomic.Bool
	deaf    atomic.Bool
	mute    atomic.Bool
	updated atomic.Pointer[remotev0.Status]
}

// send sends f with the next id, and returns that id.
func (p *peer) send(f *remotev0.PluginFrame) (uint64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.next++
	f.Id = p.next
	return f.Id, p.s.Send(f)
}

func (p *peer) read() {
	defer close(p.done)
	for {
		f, err := p.s.Recv()
		if err != nil {
			return
		}
		switch m := f.Message.(type) {
		case *remotev0.KernelFrame_Ping:
			if !p.silent.Load() {
				p.send(&remotev0.PluginFrame{Re: f.Id, Message: &remotev0.PluginFrame_Pong{Pong: &remotev0.Pong{}}})
			}
			continue
		case *remotev0.KernelFrame_Deactivate:
			if !p.deaf.Load() {
				p.send(&remotev0.PluginFrame{Re: f.Id, Message: &remotev0.PluginFrame_Deactivated{Deactivated: &remotev0.Deactivated{Activation: m.Deactivate.Activation}}})
			}
		case *remotev0.KernelFrame_UpdateConfig:
			if p.mute.Load() {
				break
			}
			p.send(&remotev0.PluginFrame{Re: f.Id, Message: &remotev0.PluginFrame_ConfigUpdated{ConfigUpdated: &remotev0.ConfigUpdated{Activation: m.UpdateConfig.Activation, Status: p.updated.Load()}}})
		}
		p.frames <- f
	}
}

// await is the next frame of the kernel that match takes, or nil once the session has
// ended or after 10 s.
func (p *peer) await(match func(*remotev0.KernelFrame) bool) *remotev0.KernelFrame {
	end := time.After(10 * time.Second)
	for {
		select {
		case f := <-p.frames:
			if match(f) {
				return f
			}
		case <-p.done:
			select {
			case f := <-p.frames:
				if match(f) {
					return f
				}
				continue
			default:
			}
			return nil
		case <-end:
			return nil
		}
	}
}

// activate reads Activate and answers Activated with st, or does not answer when st is
// unset and before returns false; it returns the Activate.
func (p *peer) activate(st *remotev0.Status, before ...func() bool) *remotev0.Activate {
	f := p.await(func(f *remotev0.KernelFrame) bool { return f.GetActivate() != nil })
	if f == nil {
		return nil
	}
	for _, b := range before {
		if !b() {
			return f.GetActivate()
		}
	}
	p.send(&remotev0.PluginFrame{Re: f.Id, Message: &remotev0.PluginFrame_Activated{Activated: &remotev0.Activated{Activation: f.GetActivate().Activation, Status: st}}})
	return f.GetActivate()
}

// result sends f and returns the status of the Result that answers it, or nil.
func (p *peer) result(f *remotev0.PluginFrame) *remotev0.Status {
	n, err := p.send(f)
	if err != nil {
		return nil
	}
	r := p.await(func(r *remotev0.KernelFrame) bool { return r.GetResult() != nil && r.Re == n })
	if r == nil {
		return nil
	}
	if r.GetResult().GetStatus() == nil {
		return &remotev0.Status{}
	}
	return r.GetResult().GetStatus()
}

// register sends a Register of a contribution of echoers@0.2 named name, with effect, and
// returns the status of its Result.
func (p *peer) register(definition, name string, effect uint64) *remotev0.Status {
	return p.result(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Register{Register: &remotev0.Register{Activation: p.open.Activation, EffectId: effect,
		Definition: definition, Kind: &remotev0.Register_Contribution_{Contribution: &remotev0.Register_Contribution{Name: name}}}}})
}

// hold holds the session until the kernel ends it.
func (p *peer) hold() error {
	<-p.done
	return nil
}

// bye waits for the Bye of the kernel and returns its status, or nil.
func (p *peer) bye() *remotev0.Status {
	if f := p.await(func(f *remotev0.KernelFrame) bool { return f.GetBye() != nil }); f != nil {
		return f.GetBye().GetStatus()
	}
	return nil
}

// reason is the code and the reason of st.
func reason(st *remotev0.Status) string {
	if st == nil {
		return "no status"
	}
	return strconv.Itoa(int(st.GetCode())) + "/" + st.GetReason()
}
