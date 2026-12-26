// SPDX-License-Identifier: Apache-2.0

// Package proxytest is what the cases share that run the proxy plugin against a remote
// test plugin as a process (the owner answers of 2026-12-05 on group 2, answer G2-Q16;
// ADR-054 decision 57, its note of that date). The test binary of a main package of
// test/remotewire/cmd/<name> runs itself again as the plugin process, in the TLS form of
// ADR-041 decision 23, with the instance's pair that the one function of decision 27
// makes in a throwaway home. A kernel of the tests holds the proxy value of Factory,
// sidecars-static, which reads the line of the instance from the endpoint table of that
// home on the fake of clock, the fake of launch, whose handshake entry is boot's on the
// signed manifest of the test distribution, and the plugins that a case adds. It is test
// code: no shipped distribution links it.
package proxytest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/plugins/operations"
	aiopsremote "github.com/mutex-solutions/aiops-platform/plugins/remote"
	sidecarsstatic "github.com/mutex-solutions/aiops-platform/plugins/sidecars-static"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/test/internal/proc"
)

// AsPlugin is the variable of the environment under which the test binary runs as the
// plugin process.
const AsPlugin = "AIOPS_REMOTEWIRE_PLUGIN"

// Main runs main when the test binary runs again as the plugin process, and the tests
// otherwise. The TestMain of a main package of the wire directory calls it.
func Main(m *testing.M, main func()) {
	if os.Getenv(AsPlugin) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// Short are the Timings of the cases, on the deadlines of kerneltest.
var Short = kernelside.Timings{Handshake: 3 * time.Second, UpdateConfig: time.Second, Ping: 300 * time.Millisecond, Pong: 2 * time.Second,
	Deactivate: time.Second, Budget: 3 * time.Second, FirstWait: 50 * time.Millisecond, LastWait: 200 * time.Millisecond, Held: 2 * time.Second}

// Home is a throwaway home: the pairs of its instances, which operations.Pair makes, the
// endpoint table that sidecars-static reads, and the last plugin process of each id.
type Home struct {
	t   testing.TB
	Dir string
	// Ports gives Instance each port of the loopback that it takes where its addr is
	// empty: Port, unless a test of the retry sets it to give first a port that another
	// process holds (s2b-report §4 (ae) 7).
	Ports  func(testing.TB) string
	mu     sync.Mutex
	lines  map[string][2]string // the address and the attempt of each name
	paired map[string]bool
	procs  map[string]*os.Process
	logs   map[string]*logs
}

// NewHome makes the home, which the test removes.
func NewHome(t testing.TB) *Home {
	return &Home{t: t, Dir: t.TempDir(), Ports: Port, lines: map[string][2]string{}, paired: map[string]bool{}, procs: map[string]*os.Process{}, logs: map[string]*logs{}}
}

// Signal sends sig to the last plugin process of id, as SIGSTOP makes an instance that
// does not read its stream.
func (h *Home) Signal(id string, sig os.Signal) {
	h.t.Helper()
	h.mu.Lock()
	p := h.procs[id]
	h.mu.Unlock()
	if err := p.Signal(sig); err != nil {
		h.t.Fatal(err)
	}
}

// Log is the output of the last plugin process of id so far.
func (h *Home) Log(id string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.logs[id].String()
}

// Pair makes the pairs of id in the home once, the kernel's on first need, the
// instance's and its pin (ADR-041 decision 27).
func (h *Home) Pair(id string) {
	h.t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.paired[id] {
		return
	}
	if err := operations.Pair(context.Background(), h.Dir, id); err != nil {
		h.t.Fatal(err)
	}
	h.paired[id] = true
}

// Line sets the line of name in the endpoint table, or removes it where addr is empty,
// and writes the table whole, by a rename.
func (h *Home) Line(name, addr, attempt string) {
	h.t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if addr == "" {
		delete(h.lines, name)
	} else {
		h.lines[name] = [2]string{addr, attempt}
	}
	type line struct {
		Name    string `json:"name"`
		Address string `json:"address"`
		Attempt string `json:"attempt"`
	}
	table := struct {
		TableVersion int    `json:"tableVersion"`
		Endpoints    []line `json:"endpoints"`
	}{TableVersion: 1, Endpoints: []line{}}
	for n, l := range h.lines {
		table.Endpoints = append(table.Endpoints, line{n, l[0], l[1]})
	}
	b, _ := json.Marshal(table)
	p := filepath.Join(h.Dir, sidecars.TableFile)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p+".tmp", b, 0o600)); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Rename(p+".tmp", p); err != nil {
		h.t.Fatal(err)
	}
}

// Attempt returns the attempt value n, 32 lower-case hexadecimal digits.
func Attempt(n int) string { return fmt.Sprintf("%032x", n) }

// Port returns an address of the loopback on which nothing listens now.
func Port(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// Absent returns an address of the loopback where nothing listens, held by a socket that
// is bound to it and does not listen until free runs or the test ends: a dial there is
// refused, and no other process, a listener of a test that runs beside this one among
// them, takes the port meanwhile, as one may take a port that Port gave back.
func Absent(t testing.TB) (addr string, free func()) {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	free = func() { once.Do(func() { syscall.Close(fd) }) }
	t.Cleanup(free)
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	sa, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("127.0.0.1:%d", sa.(*syscall.SockaddrInet4).Port), free
}

// Instance makes the pairs of id in the home where Pair has not, and starts the test
// binary again as its plugin process, with env, in the TLS form on addr, or on a free
// port of the loopback where addr is empty, and returns the address once it listens. A
// port that another process takes before the plugin process binds it is followed by
// another, up to three ports. The process ends with the test, which logs its output when
// it fails.
func (h *Home) Instance(id, addr string, env ...string) string {
	h.t.Helper()
	h.Pair(id)
	for try := 0; ; try++ {
		a := addr
		if a == "" {
			a = h.Ports(h.t)
		}
		if h.start(id, a, env) {
			return a
		}
		if addr != "" || try == 2 {
			h.t.Fatalf("the plugin process of %s does not listen on %s", id, a)
		}
	}
}

// start starts the plugin process of id on addr, and reports whether it listens within
// 20 s: a TLS dial at addr meets the instance's certificate, which no other process
// holds. One that ends first, as when another process took the port, does not, and
// neither does a listener of another process at addr. A process that listened and then
// ends with an error at the end of the test, exit status 66 of the race detector or 1 of
// an error of Serve at SIGTERM, fails the test.
func (h *Home) start(id, addr string, env []string) bool {
	creds := filepath.Join(h.Dir, "remote", "instances", filepath.FromSlash(id))
	cert, err := os.ReadFile(filepath.Join(creds, "cert.pem"))
	if err != nil {
		h.t.Fatal(err)
	}
	out := &logs{}
	cmd := proc.Command(context.Background(), os.Args[0], "-test.run=^$")
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "AIOPS_REMOTE") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(append(cmd.Env, AsPlugin+"=1", "AIOPS_REMOTE_LISTEN="+addr, "AIOPS_REMOTE_CREDENTIALS="+creds), env...)
	cmd.Stdout, cmd.Stderr = out, out
	child, err := proc.Start(cmd)
	if err != nil {
		h.t.Fatal(err)
	}
	h.mu.Lock()
	h.procs[id], h.logs[id] = cmd.Process, out
	h.mu.Unlock()
	listened := false
	h.t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		_ = cmd.Process.Signal(syscall.SIGCONT) // one that a case stopped
		select {
		case <-child.Done():
			if err := child.Err(); listened && err != nil {
				h.t.Errorf("the plugin process of %s ended with %v", id, err)
			}
		case <-time.After(20 * time.Second):
			child.Kill()
			h.t.Errorf("the plugin process of %s did not stop on SIGTERM", id)
		}
		if h.t.Failed() {
			h.t.Logf("the log of the plugin process of %s:\n%s", id, out)
		}
	})
	if listened = child.Listening(addr, cert, 20*time.Second); !listened {
		child.Kill()
	}
	return listened
}

// logs is a log that a test reads.
type logs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }

func (l *logs) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// Kernel is a kernel of a case on a home.
type Kernel struct {
	t     testing.TB
	Root  *kernel.Root
	Clock *clockfake.Clock
	logs  *logs
}

// signed is the signed manifest of the test distribution, which the binary of the test
// distribution embeds, read from its checkout.
func signed(t testing.TB) boot.Distribution {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	p := filepath.Join(filepath.Dir(file), "..", "..", "dist", "distribution.yaml")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	d, err := boot.ReadDistribution(p, b)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// load is the load deadline that Kernel and Value share (ADR-041 decision 16).
const load = 10 * time.Second

// Kernel makes a kernel of t on the home with more mounted: sidecars-static, the fake of
// clock, that of tenants and the fake of launch, whose home is h, whose handshake entry is boot's on the
// signed manifest of the test distribution and whose sidecarsRecheck notifies sidecars.
func (h *Home) Kernel(t testing.TB, more ...kernel.Plugin) *Kernel {
	t.Helper()
	return h.KernelWith(t, tenantsfake.Plugin, more...)
}

// KernelWith is Kernel with directory in place of the fake of tenants, for a suite that mounts one of its
// own beside it.
func (h *Home) KernelWith(t testing.TB, directory kernel.Plugin, more ...kernel.Plugin) *Kernel {
	t.Helper()
	k := &Kernel{t: t, logs: &logs{}}
	k.Root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) {
		c.LoadDeadline = load
		c.LogHandler = slog.NewTextHandler(k.logs, &slog.HandlerOptions{Level: slog.LevelDebug})
		c.ObserverLog = func(err error) { fmt.Fprintf(k.logs, "observer: %v\n", err) }
	}))
	d := signed(t)
	l, lp := launchfake.New()
	l.Flags = map[string]string{"home": h.Dir}
	l.HandshakeFn = func(kept []byte) (launch.HandshakeEntry, error) { return boot.NewHandshake(d, kept) }
	l.RecheckFn = func() error { return k.Root.Notify(context.Background(), sidecars.Key) }
	var cp kernel.Plugin
	k.Clock, cp = clockfake.New()
	kerneltest.Mount(k.Root, append([]kernel.Plugin{lp, cp, sidecarsstatic.Plugin, directory}, more...)...)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the log of the kernel:\n%s", k.logs)
		}
	})
	return k
}

// Logs is the log of the kernel so far.
func (k *Kernel) Logs() string { return k.logs.String() }

// Value is the proxy value of the factory of Factory with tm on kept, which may serve
// served.
func Value(t testing.TB, kept []byte, tm kernelside.Timings, served ...aiopsremote.Callback) kernel.Plugin {
	t.Helper()
	limits := boot.DefaultLimits().Remote()
	limits.Load = load
	v, err := aiopsremote.Factory(tm, served)(kept, limits, nil)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Suite is Value for the suite of a definition, whose cases call for several tenants: the
// proxy of Value hands its instance the calls for one tenant alone (ADR-065 decision 5).
func Suite(t testing.TB, kept []byte) kernel.Plugin {
	t.Helper()
	limits := boot.DefaultLimits().Remote()
	limits.Load = load
	v, err := aiopsremote.Over(kept, limits, func(ctx context.Context, endpoint string, files kernelside.Files) (*kernelside.Conn, error) {
		return kernelside.Dial(ctx, endpoint, files, Short)
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// State is the state of f.
func (k *Kernel) State(f *kernel.Fiber) kernel.State {
	st, err := f.State(context.Background())
	if err != nil {
		k.t.Fatal(err)
	}
	return st
}

// Want waits up to 20 s until f is in st.
func (k *Kernel) Want(f *kernel.Fiber, st kernel.State) {
	k.t.Helper()
	for end := time.Now().Add(20 * time.Second); k.State(f) != st; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			k.t.Fatalf("after 20 s fiber %d is %s, want %s: %s", f.ID(), k.State(f), st, k.Snapshot(f).Error)
		}
	}
}

// Snapshot is the snapshot of f.
func (k *Kernel) Snapshot(f *kernel.Fiber) kernel.FiberSnapshot {
	ss, err := k.Root.Snapshots(context.Background())
	if err != nil {
		k.t.Fatal(err)
	}
	for _, s := range ss {
		if s.ID == f.ID() {
			return s
		}
	}
	return kernel.FiberSnapshot{}
}

// Loads counts the activations of f that began: each LOADING in the events of the kernel.
func (k *Kernel) Loads(f *kernel.Fiber) int {
	events, err := k.Root.Events(context.Background())
	if err != nil {
		k.t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		if e.Kind == "state" && e.Fiber == f.ID() && e.State == kernel.Loading {
			n++
		}
	}
	return n
}
