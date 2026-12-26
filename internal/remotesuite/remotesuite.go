// SPDX-License-Identifier: Apache-2.0

// Package remotesuite is the runner of suites/runtime-remote.test, the binary that drives
// a remote process: steps 4 and 5 of plugin check in the runtime remote (ADR-044
// decisions 31 to 33, 41 and 42; ADR-063 decision 17). Its one importer is the test file
// of that binary, which the builder writes (builder.RemoteSuiteTest) and which passes in
// what only a test imports: the kernel root of sdk/testkit, the fakes and the suites.
//
// aiopsctl starts the plugin's entrypoint and then the binary, with RunVar naming the run
// directory, in which every file of the run has a fixed name. The binary dials the socket of
// the entrypoint and nothing else. That Unix dial is code of this package alone, which the
// import check and the builder keep out of every server (ADR-044 decision 45).
package remotesuite

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/mutex-solutions/aiops-platform/boot"
	aiopsremote "github.com/mutex-solutions/aiops-platform/plugins/remote"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// The contract of the binary (ADR-044 decision 33): the one variable that it reads, and
// the files of the run directory: the copy of plugin.yaml, the signed manifest that the run
// is judged against, the seed, the socket of the entrypoint and the report.
const (
	RunVar     = "AIOPS_REMOTE_RUN"
	Manifest   = "plugin.yaml"
	Signed     = "distribution.yaml"
	SeedFile   = "seed.json"
	Socket     = "socket/plugin.sock"
	ReportFile = "report.json"
)

// The files of a run of plugin verify, which has no socket (ADR-044 decision 33, its notes;
// ADR-061 decision 76): the address of the unit, <unit name>:7443, the one that the binary
// dials, over the mutual TLS of ADR-041 decision 20 with copies of the throwaway kernel
// pair and of the pin of the instance.
const (
	Address    = "address"
	KernelKey  = "kernel/key.pem"
	KernelCert = "kernel/cert.pem"
	Pin        = "pin/cert.pem"
)

// Contrib is a definition that the served data mark contrib: its name, its served suite revision, the
// callback definitions whose fakes its suite mounts itself, the fake of its registry with the inventory of
// that fake, and the obligations half of its suite on the fiber and the root that mount gives.
type Contrib struct {
	Name     string
	Revision int
	Brings   []string
	Registry func() (kernel.Plugin, func() []string)
	Run      func(t *testing.T, mount func(t *testing.T) (*kernel.Fiber, *kernel.Root))
}

// Dispatch runs the chain of one hook of a callback definition, on the fake that Fake
// returned, as a gate does, and answers what a listener answered (ADR-063 decision 51).
type Dispatch func(ctx context.Context, msg string) (any, error)

// Callback is a definition marked callback or that owns a remote hook: what the proxy may serve of it
// (plugins/remote.Callback), where Of is set and the entry of the release does not stand, and its fake, which
// holds what the seed gives the plugin id. Fake also returns the dispatch of each remote hook (dispatchHooks).
type Callback struct {
	Definition          string
	Need, Want, Listens kernel.Dep
	Hooks               []kernel.HookUse
	Of                  func(c *kernel.Context) any
	Fake                func(id string, seed launch.Seed) (kernel.Plugin, map[string]Dispatch)
}

// Binary is what the test file hands in: the root of sdk/testkit with its load deadline; the fakes of
// sidecars, launch, and in Fakes tenants and pii, for the proxy fiber's needs, with the plugin id, boot's
// handshake entry and the tenant of the run; and the served definitions (ADR-044 decisions 32 and 42).
type Binary struct {
	Root      func(t testing.TB) (*kernel.Root, time.Duration)
	Sidecars  func(id, address, attempt string) kernel.Plugin
	Launch    func(home string, entry func(kept []byte) (launch.HandshakeEntry, error)) kernel.Plugin
	Fakes     func(tenant string) []kernel.Plugin
	Contribs  []Contrib
	Callbacks []Callback
}

// run is the run directory and what the binary reads of it: the socket, or for plugin
// verify the address of the unit; and the seed.
type run struct {
	seed                     launch.Seed
	dir, sock, addr, attempt string
	kept                     []byte
	man                      boot.Manifest
	signed                   boot.Distribution
}

func open(t testing.TB) run {
	t.Helper()
	r := run{dir: os.Getenv(RunVar)}
	if r.dir == "" {
		t.Fatalf("%s names no run directory", RunVar)
	}
	r.sock = filepath.Join(r.dir, filepath.FromSlash(Socket))
	var err error
	if r.kept, err = os.ReadFile(filepath.Join(r.dir, Manifest)); err == nil {
		r.man, err = boot.ReadManifest(Manifest, r.kept, boot.ManifestLenient)
	}
	var signed []byte
	if err == nil {
		signed, err = os.ReadFile(filepath.Join(r.dir, Signed))
	}
	if err == nil {
		r.signed, err = boot.ReadDistribution(Signed, signed)
	}
	if b, aerr := os.ReadFile(filepath.Join(r.dir, Address)); err == nil && aerr == nil {
		r.addr = strings.TrimSpace(string(b))
	}
	if b, serr := os.ReadFile(filepath.Join(r.dir, SeedFile)); err == nil && serr == nil {
		err = json.Unmarshal(b, &r.seed)
	}
	if err != nil {
		t.Fatal(err)
	}
	r.seed.Tenant = cmp.Or(r.seed.Tenant, "default")
	var a [16]byte
	_, _ = rand.Read(a[:])
	r.attempt = hex.EncodeToString(a[:])
	return r
}

// dial is the dial of the run, whatever endpoint and files the proxy names: a connection
// of its own to the one socket of the run directory, whose callbacks are recorded; or for
// plugin verify the TLS dial of the kernel side to the address of the unit, with the files
// of the run directory.
func (r run) dial(ctx context.Context, _ string, _ kernelside.Files) (*kernelside.Conn, error) {
	if r.addr != "" {
		at := func(name string) string { return filepath.Join(r.dir, filepath.FromSlash(name)) }
		return kernelside.Dial(ctx, r.addr, kernelside.Files{Plugin: r.man.ID, Key: at(KernelKey), Cert: at(KernelCert), Pin: at(Pin)}, kernelside.Timings{})
	}
	cc, err := grpc.NewClient("unix://"+r.sock, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithStreamInterceptor(r.record))
	if err != nil {
		return nil, err
	}
	return kernelside.Over(cc, kernelside.Timings{}), nil
}

// mount mounts on a root of its own the fakes of the fixed needs, those of the callbacks
// and more, and then the proxy value of the run's plugin.yaml, whose fiber it returns with
// the dispatch of each hook of a callback definition.
func (b Binary) mount(t *testing.T, r run, more ...kernel.Plugin) (*kernel.Root, *kernel.Fiber, map[string]Dispatch) {
	t.Helper()
	root, load := b.Root(t)
	ps := append(b.Fakes(r.seed.Tenant), b.Sidecars(r.man.ID, cmp.Or(r.addr, r.sock), r.attempt), b.Launch(r.dir, func(kept []byte) (launch.HandshakeEntry, error) {
		h, err := boot.NewHandshake(r.signed, kept)
		if err != nil {
			return nil, err
		}
		return named{h, fmt.Sprintf("sha256:%x", sha256.Sum256(kept))}, nil
	}))
	if len(r.seed.Secrets) > 0 && !slices.ContainsFunc(b.Callbacks, func(c Callback) bool { return c.Definition == "secrets" }) {
		fail(t, "the seed holds secrets, and the release of the run serves no callback of secrets")
		t.FailNow()
	}
	var served []aiopsremote.Callback
	dispatches := map[string]Dispatch{}
	for _, c := range b.Callbacks {
		fake, d := c.Fake(r.man.ID, r.seed)
		ps = append(ps, fake)
		for hook, fn := range d {
			dispatches[hook] = fn
		}
		if c.Of != nil {
			served = append(served, aiopsremote.Callback{Definition: c.Definition, Need: c.Need, Want: c.Want, Hooks: c.Hooks, Listens: c.Listens, Of: c.Of})
		}
	}
	for _, p := range append(ps, more...) {
		f := root.Plugin(p, nil)
		if err := f.Await(t.Context()); err != nil || state(t, f) != kernel.Active {
			fail(t, "the fake %s is %s, want ACTIVE: %v", p.ID, state(t, f), err)
			t.FailNow()
		}
	}
	limits := boot.DefaultLimits().Remote()
	limits.Load = load
	v, err := aiopsremote.Over(r.kept, limits, r.dial, served)
	if err != nil {
		fail(t, "the proxy value of %s: %v", r.man.ID, err)
		t.FailNow()
	}
	return root, root.Plugin(v, nil), dispatches
}

// session reads the callbacks of one session and the answers of the proxy off its frames.
type session struct {
	grpc.ClientStream
	tenant string
	asked  sync.Map // each Callback with no answer yet, by its frame
}

func (r run) record(ctx context.Context, d *grpc.StreamDesc, cc *grpc.ClientConn, method string, next grpc.Streamer, o ...grpc.CallOption) (grpc.ClientStream, error) {
	s, err := next(ctx, d, cc, method, o...)
	return &session{ClientStream: s, tenant: r.seed.Tenant}, err
}

func (s *session) RecvMsg(m any) error {
	err := s.ClientStream.RecvMsg(m)
	if f, ok := m.(*remotev0.PluginFrame); ok && err == nil && f.GetCallback() != nil {
		s.asked.Store(f.Id, f.GetCallback())
	}
	return err
}

func (s *session) SendMsg(m any) error {
	if f, ok := m.(*remotev0.KernelFrame); ok && f.GetResult() != nil && f.GetResult().GetStatus().GetCode() == 0 {
		if v, ok := s.asked.LoadAndDelete(f.Re); ok {
			mu.Lock()
			calls = append(calls, call(s.tenant, v.(*remotev0.Callback)))
			mu.Unlock()
		}
	}
	return s.ClientStream.SendMsg(m)
}

// call is cb with the string fields of its request, by the proto of its definition, one of
// sdk/def, which names a request by its method (ADR-041 decision 13).
func call(tenant string, cb *remotev0.Callback) launch.Call {
	name, version, _ := strings.Cut(cb.Definition, "@")
	major, _, _ := strings.Cut(version, ".")
	c, request := launch.Call{Definition: name, Tenant: tenant, Method: cb.Method}, "aiops.def."+name+".v"+major+"."+cb.Method+"Request"
	if t, err := protoregistry.GlobalTypes.FindMessageByName(protoreflect.FullName(request)); err == nil {
		in := t.New()
		_ = proto.Unmarshal(cb.Payload, in.Interface()) // it decoded where it was answered
		for i := range in.Descriptor().Fields().Len() {
			if f := in.Descriptor().Fields().Get(i); f.Kind() == protoreflect.StringKind && !f.IsList() {
				c.Args = append(c.Args, in.Get(f).String())
			}
		}
	}
	return c
}

// named is the handshake entry of a run, whose denial of a first message with another digest than the kept
// one also names the digest that the instance sent, where it is one. boot's entry, which a server shares,
// names nothing that the peer sent (ADR-020 decision 34; ADR-061 decisions 52 and 61).
type named struct {
	launch.HandshakeEntry
	kept string
}

var digest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (n named) Verdict(kernelMajors, pluginMajors []uint32, sent string, definitions []string) error {
	err := n.HandshakeEntry.Verdict(kernelMajors, pluginMajors, sent, definitions)
	if err != nil && sent != n.kept && digest.MatchString(sent) {
		return fmt.Errorf("%w: the instance sent %s", err, sent)
	}
	return err
}

func state(t testing.TB, f *kernel.Fiber) kernel.State {
	st, _ := f.State(t.Context())
	return st
}

// why is the error of the snapshot of f.
func why(ctx context.Context, root *kernel.Root, f *kernel.Fiber) string {
	ss, _ := root.Snapshots(ctx)
	for _, s := range ss {
		if s.ID == f.ID() {
			return s.Error
		}
	}
	return ""
}

// dispatchBound bounds each dispatch of a hook at step 4, fixed with the code.
var dispatchBound = 2 * time.Second

// dispatchHooks runs each hook of the run's plugin.yaml once per stage through the
// dispatch of its definition, under dispatchBound, and returns one line for each that
// fails: a hook that no served definition dispatches, one that answers nothing, one that
// errs, and one that passes its bound (ADR-063 decision 51; G4-D44). The dispatch calls the
// listener that the proxy registered, and so the callback that it makes.
func (Binary) dispatchHooks(t testing.TB, hooks []boot.ManifestHook, ds map[string]Dispatch) []string {
	t.Helper()
	var out []string
	for _, h := range hooks {
		d, ok := ds[h.Hook]
		if !ok {
			out = append(out, fmt.Sprintf("the hook %s at the stage %s: no served definition dispatches it", h.Hook, h.Stage))
			continue
		}
		ctx, cancel := context.WithTimeout(t.Context(), dispatchBound)
		answer, err := d(ctx, h.Hook+"@"+h.Stage)
		cancel()
		switch {
		case err != nil:
			out = append(out, fmt.Sprintf("the hook %s at the stage %s: %v", h.Hook, h.Stage, err))
		case answer == nil:
			out = append(out, fmt.Sprintf("the hook %s at the stage %s: no listener answered the dispatch", h.Hook, h.Stage))
		}
	}
	return out
}

// Activation is step 4 (ADR-063 decision 17): the handshake, one activation with the fakes behind the
// callbacks, a registration with each registry that the manifest lists, the dispatch of each hook that it
// lists once per stage, and the deactivation, after which no registration is left.
func (b Binary) Activation(t *testing.T) {
	r := open(t)
	var regs []kernel.Plugin
	inventories := map[string]func() []string{}
	for _, c := range b.Contribs {
		p, inv := c.Registry()
		regs, inventories[c.Name] = append(regs, p), inv
	}
	root, f, ds := b.mount(t, r, regs...)
	if err := f.Await(t.Context()); err != nil || state(t, f) != kernel.Active {
		fail(t, "the proxy of %s is %s after its activation, want ACTIVE: %s", r.man.ID, state(t, f), why(t.Context(), root, f))
		return
	}
	for _, k := range r.man.Registers {
		if inv := inventories[k.Key]; inv == nil || len(inv()) == 0 {
			fail(t, "%s lists a registration with %s, and the registry holds none after the activation", r.man.ID, k.Key)
		}
	}
	for _, line := range b.dispatchHooks(t, r.man.Hooks, ds) {
		fail(t, "%s", line)
	}
	if err := f.Dispose(t.Context()); err == nil {
		err = f.Await(t.Context())
	}
	if st := state(t, f); st != kernel.Disposed {
		fail(t, "the proxy of %s is %s after its deactivation, want DISPOSED: %s", r.man.ID, st, why(t.Context(), root, f))
	}
	for name, inv := range inventories {
		if left := inv(); len(left) > 0 {
			fail(t, "the registrations %v with %s outlive the deactivation", left, name)
		}
	}
}

// Suites is step 5: one subtest per definition marked contrib, named by the definition, the obligations half
// of its suite through its adapter, with a proxy fiber and a connection of its own for each case that the suite
// mounts (ADR-063 decision 14). Where a case failed beside a FAILED proxy, the report also says why.
func (b Binary) Suites(t *testing.T) {
	r := open(t)
	for _, c := range b.Contribs {
		b := b
		b.Callbacks = slices.DeleteFunc(slices.Clone(b.Callbacks), func(k Callback) bool { return slices.Contains(c.Brings, k.Definition) })
		t.Run(c.Name, func(t *testing.T) {
			c.Run(t, func(t *testing.T) (*kernel.Fiber, *kernel.Root) {
				root, f, _ := b.mount(t, r)
				t.Cleanup(func() { // after the context of t ends, before the root goes
					ctx := context.Background()
					if st, _ := f.State(ctx); t.Failed() && st == kernel.Failed {
						msg := fmt.Sprintf("the proxy of %s is FAILED: %s", r.man.ID, why(ctx, root, f))
						mu.Lock()
						if !slices.Contains(reasons[c.Name], msg) {
							reasons[c.Name] = append(reasons[c.Name], msg)
						}
						mu.Unlock()
					}
				})
				return f, root
			})
		})
	}
}

// What the report names: the failures of TestActivation, those of the proxy of the cases of
// TestSuites, by definition, and the callbacks that the run answered with no error.
var (
	mu       sync.Mutex
	failures []string
	reasons  = map[string][]string{}
	calls    []launch.Call
)

func fail(t testing.TB, format string, args ...any) {
	t.Helper()
	msg := fmt.Sprintf(format, args...)
	mu.Lock()
	failures = append(failures, msg)
	mu.Unlock()
	t.Error(msg)
}

// Main runs the tests of the binary with -test.v=test2json, copies its standard output on
// and reads the outcome of each test from its framed lines, then writes the report into the
// run directory, a launch.SuiteReport: for TestActivation one result with no name, which
// names each failure; for TestSuites one per definition that ran, with each failed
// obligation by its id, then why the proxy failed; and the callbacks that the run answered.
// It returns the code of m.Run, or 2 when the report cannot be written.
func (b Binary) Main(m *testing.M) int {
	r, w, err := os.Pipe()
	if err == nil {
		err = flag.Set("test.v", "test2json")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	stdout := os.Stdout
	os.Stdout = w
	done := make(chan map[string]string)
	go func() { done <- outcomes(r, stdout) }()
	code := m.Run()
	os.Stdout = stdout
	_ = w.Close()
	out := <-done
	mu.Lock()
	rep := launch.SuiteReport{Calls: calls}
	mu.Unlock()
	if o, ok := out["TestActivation"]; ok {
		res := launch.SuiteResult{}
		mu.Lock()
		res.Failed = slices.Clone(failures)
		mu.Unlock()
		if o == "FAIL" && len(res.Failed) == 0 {
			res.Failed = []string{"TestActivation"}
		}
		rep.Definitions = append(rep.Definitions, res)
	}
	for _, c := range b.Contribs {
		o, ok := out["TestSuites/"+c.Name]
		if !ok {
			continue
		}
		res := launch.SuiteResult{Name: c.Name, Revision: c.Revision, Halves: []string{"obligations"}}
		for _, name := range slices.Sorted(maps.Keys(out)) {
			id, ok := strings.CutPrefix(name, "TestSuites/"+c.Name+"/")
			switch {
			case !ok || strings.Contains(id, "/"):
			case out[name] == "FAIL":
				res.Failed = append(res.Failed, c.Name+"/"+id)
			case out[name] == "SKIP":
				res.Skipped = append(res.Skipped, c.Name+"/"+id)
			}
		}
		if o == "FAIL" && len(res.Failed) == 0 {
			res.Failed = []string{c.Name}
		}
		mu.Lock()
		res.Failed = append(res.Failed, reasons[c.Name]...)
		mu.Unlock()
		rep.Definitions = append(rep.Definitions, res)
	}
	data, err := json.Marshal(rep)
	if err == nil {
		err = os.WriteFile(filepath.Join(os.Getenv(RunVar), ReportFile), data, 0o600)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return code
}

// outcomes copies r to w and returns the outcome of each test, PASS, FAIL or SKIP, that a
// framed line of the output of -test.v=test2json gives.
func outcomes(r io.Reader, w io.Writer) map[string]string {
	out := map[string]string{}
	s := bufio.NewScanner(io.TeeReader(r, w))
	s.Buffer(nil, 1<<20)
	for s.Scan() {
		for _, o := range []string{"PASS", "FAIL", "SKIP"} {
			if rest, ok := strings.CutPrefix(s.Text(), "\x16--- "+o+": "); ok {
				name, _, _ := strings.Cut(rest, " ")
				out[name] = o
			}
		}
	}
	_, _ = io.Copy(w, r) // the rest after a line longer than the buffer
	return out
}
