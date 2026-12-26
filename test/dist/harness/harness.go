// SPDX-License-Identifier: Apache-2.0

// Package harness is what the suites that drive the built test binary share
// (test/failure-matrix, test/recomposition): it builds test/dist/cmd/aiops-test once,
// starts it on a fresh home, reads the two files it writes (the status of the
// launcher and the state of test-state), submits a recomposition through the control
// file of test-submit, and stops and reaps it. It is test code: no shipped
// distribution links it.
//
// Remote installs a remote test plugin into a fresh home and starts its instance as the
// test's own process (ADR-063 decision 31, its note of 2026-12-05), and RemoteExample
// does so of a remote example.
//
// Nothing here sleeps to synchronise. A wait is a bounded poll of those files, and it
// ends at once when the process exits, because what a dead process wrote cannot
// change.
package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	"github.com/mutex-solutions/aiops-platform/plugins/operations"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/internal/proc"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// PollInterval is the period of every poll of the process's files.
const PollInterval = 10 * time.Millisecond

// SkipMessage is printed when a suite that runs the binary is skipped under -short.
const SkipMessage = "SKIPPED under -short: this suite builds and runs the test binary; CI runs it in the s1-suites job"

var (
	buildOnce sync.Once
	buildDir  string
	buildBin  string
	buildErr  error
)

// distDir is test/dist, found from this file so that a test runs from any directory.
func distDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Dir(filepath.Dir(file))
}

// PatchFile returns the absolute path of a file of test/dist/patches.
func PatchFile(name string) string { return filepath.Join(distDir(), "patches", name) }

// Binary builds the test binary once per test process and returns its path. A test
// that needs it under -short is skipped, loudly. Call Cleanup from TestMain.
func Binary(t testing.TB) string {
	t.Helper()
	if testing.Short() {
		t.Log(SkipMessage)
		t.Skip(SkipMessage)
	}
	buildOnce.Do(func() {
		buildDir, buildErr = os.MkdirTemp("", "aiops-test-bin-")
		if buildErr != nil {
			return
		}
		buildBin = filepath.Join(buildDir, "aiops-test")
		cmd := exec.Command("go", slices.Concat([]string{"build"}, plugingen.BuildFlags, []string{"-o", buildBin, "."})...)
		cmd.Dir = filepath.Join(distDir(), "cmd", "aiops-test")
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = fmt.Errorf("go build: %v\n%s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return buildBin
}

// remotes are the mains of remote test plugins that Remote built, by name.
var remotes = struct {
	sync.Mutex
	bins map[string]string
}{bins: map[string]string{}}

// remoteBinary builds the main package of a remote plugin in the directory dir once per
// test process, beside the test binary, and returns its path, or the error of its build:
// a fault of the plugin, not of the harness, which the caller reports.
func remoteBinary(tb testing.TB, dir string) (string, error) {
	tb.Helper()
	Binary(tb)
	remotes.Lock()
	defer remotes.Unlock()
	if p, ok := remotes.bins[dir]; ok {
		return p, nil
	}
	p := filepath.Join(buildDir, "remote-"+filepath.Base(dir))
	cmd := exec.Command("go", slices.Concat([]string{"build"}, plugingen.BuildFlags, []string{"-o", p, "."})...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("go build of the remote plugin of %s: %w\n%s", dir, err, out)
	}
	remotes.bins[dir] = p
	return p, nil
}

// Remote installs the remote test plugin of test/remotewire/cmd/<name> into home, a
// fresh home that trusts Signed, for profile, and starts its instance (ADR-063 decision
// 31, its note of 2026-12-05): its plugin.yaml, which the built main prints when it is
// given the argument manifest, with bundle, through trusted.RemoteRow, the writer of the
// code of install (ADR-020 decision 32); the pairs of its id, which the one function of
// ADR-041 decision 27 makes; and its line of the endpoint table that sidecars-static
// reads, at which the main runs as the test's own process in the TLS form, on a port of
// the loopback. The process ends with tb, which logs its output when it fails. Call it
// from Options.Install.
//
// It returns the started instance, whose Stop, Continue and Restart act on that one process,
// and the error of an install, a build of the plugin's main or a start that never listened.
func Remote(tb testing.TB, home, profile, name string, bundle []byte, definitions string) (*Instance, error) {
	tb.Helper()
	bin, err := remoteBinary(tb, filepath.Join(filepath.Dir(distDir()), "remotewire", "cmd", name))
	if err != nil {
		return nil, err
	}
	manifest, err := exec.Command(bin, "manifest").Output()
	if err != nil {
		return nil, fmt.Errorf("the plugin.yaml of %s: %w", name, err)
	}
	return remote(tb, home, profile, bin, manifest, bundle, definitions)
}

// Instance is the process of one remote test plugin started by Remote.
type Instance struct {
	process *os.Process
	again   func() *Instance // ends the process at once and starts it at the same address
}

// Stop suspends the instance without closing its sockets.
func (i *Instance) Stop() error { return i.process.Signal(syscall.SIGSTOP) }

// Continue resumes a suspended instance.
func (i *Instance) Continue() error { return i.process.Signal(syscall.SIGCONT) }

// Restart kills the instance, which says nothing more to the kernel, and starts it again at
// its address, as what supervises a unit does.
func (i *Instance) Restart() error {
	next := i.again()
	if next == nil {
		return errors.New("the instance does not listen again")
	}
	*i = *next
	return nil
}

// PythonRemote installs a Python plugin of the directory dir, whose plugin.yaml is
// committed, and starts its instance as the pinned interpreter runs it: the module of the
// manifest's entrypoint `python -m <package>`, in the plugin's own directory, with
// PYTHONPATH=<repository>/python/tests, the two variables of ADR-041 decision 23 and the
// pairs of the throwaway home. It is the harness of the cross tests of serve() and of the
// remote Python example's row (G4-D22, G4-D23), as Remote is the one of a Go plugin. Call
// it from Options.Install.
func PythonRemote(tb testing.TB, home, profile, dir, definitions string, bundle []byte) error {
	tb.Helper()
	interpreter := os.Getenv("AIOPS_PYTHON")
	if interpreter == "" {
		return fmt.Errorf("AIOPS_PYTHON is not set: the Python instance of %s needs the pinned interpreter", dir)
	}
	manifest, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if err != nil {
		return err
	}
	m := struct{ ID string }{}
	if err := yamlID(manifest, &m.ID); err != nil {
		return err
	}
	// The entrypoint is `python -m <package>`, whose module the instance runs in the
	// plugin's directory, whatever the directory is called (ADR-061 decision 51). A Python
	// plugin.yaml quotes each string value (ADR-048 decision 27), so its line is trimmed.
	entry, err := yamlField(manifest, "entrypoint")
	if err != nil {
		return err
	}
	words := strings.Fields(strings.Trim(entry, `"`))
	if len(words) != 3 || words[1] != "-m" {
		return fmt.Errorf("the entrypoint %q of %s is not `python -m <package>`", entry, dir)
	}
	module := words[2]
	// A Python plugin.yaml quotes each string value (ADR-048 decision 27), so the id of
	// the line carries its quotes into the pairs and the endpoint table.
	m.ID = strings.Trim(m.ID, `"`)
	if err := trusted.RemoteRow(tb, home, profile, trusted.Artifact{Manifest: manifest, Bundle: bundle, Definitions: definitions}); err != nil {
		return err
	}
	if err := operations.Pair(context.Background(), home, m.ID); err != nil {
		return err
	}
	repo := filepath.Dir(filepath.Dir(distDir()))
	for try := 0; try < 3; try++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		addr := l.Addr().String()
		l.Close()
		if startPython(tb, interpreter, repo, dir, module, filepath.Join(home, "remote", "instances", filepath.FromSlash(m.ID)), addr) {
			return withLine(filepath.Join(home, "remote", "sidecars.json"), m.ID, addr)
		}
	}
	return fmt.Errorf("the instance of %s does not listen", m.ID)
}

// startPython starts the Python plugin of dir as `python -B -m <module>` on addr, with
// its credential directory, and reports whether it listens within 20 s: a TLS dial at
// addr meets the instance's certificate, which no other process holds.
func startPython(tb testing.TB, interpreter, repo, dir, module, creds, addr string) bool {
	tb.Helper()
	cert, err := os.ReadFile(filepath.Join(creds, "cert.pem"))
	if err != nil {
		tb.Fatal(err)
	}
	out := &syncBuf{}
	cmd := proc.Command(context.Background(), interpreter, "-B", "-m", module)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(repo, "python", "tests"), "PYTHONDONTWRITEBYTECODE=1",
		"AIOPS_REMOTE_LISTEN="+addr, "AIOPS_REMOTE_CREDENTIALS="+creds)
	cmd.Stdout, cmd.Stderr = out, out
	child, err := proc.Start(cmd)
	if err != nil {
		tb.Fatal(err)
	}
	listened := false
	tb.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-child.Done():
			if err := child.Err(); listened && err != nil {
				tb.Errorf("the Python instance at %s ended with %v", addr, err)
			}
		case <-time.After(10 * time.Second):
			child.Kill()
		}
		if tb.Failed() {
			tb.Logf("the output of the Python instance at %s:\n%s", addr, out)
		}
	})
	if listened = child.Listening(addr, cert, 20*time.Second); !listened {
		child.Kill()
	}
	return listened
}

// RemoteExample installs the remote example of the plugin directory dir, its plugin.yaml
// and its bundle.yaml, into home for profile and starts its instance, as Remote does for
// a remote test plugin: its main is the package cmd/<name> of dir, where <name> is the
// base name of dir and the first word of its entrypoint is ./<name> (ADR-061 decision
// 51). Call it from Options.Install.
func RemoteExample(tb testing.TB, home, profile, dir, definitions string) error {
	tb.Helper()
	manifest, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if err != nil {
		return err
	}
	bundle, err := os.ReadFile(filepath.Join(dir, "bundle.yaml"))
	if err != nil {
		return err
	}
	bin, err := remoteBinary(tb, filepath.Join(dir, "cmd", filepath.Base(dir)))
	if err != nil {
		return err
	}
	_, err = remote(tb, home, profile, bin, manifest, bundle, definitions)
	return err
}

// remote writes the row of the remote plugin of manifest and bundle through
// trusted.RemoteRow, makes the pairs of its id, starts its main bin and adds its line to
// the endpoint table of home.
func remote(tb testing.TB, home, profile, bin string, manifest, bundle []byte, definitions string) (*Instance, error) {
	tb.Helper()
	m := struct{ ID string }{}
	if err := yamlID(manifest, &m.ID); err != nil {
		return nil, err
	}
	// A Python plugin.yaml quotes each string value (ADR-048 decision 27), so the id of
	// the line carries its quotes into the pairs and the endpoint table.
	m.ID = strings.Trim(m.ID, `"`)
	if err := trusted.RemoteRow(tb, home, profile, trusted.Artifact{Manifest: manifest, Bundle: bundle, Definitions: definitions}); err != nil {
		return nil, err
	}
	if err := operations.Pair(context.Background(), home, m.ID); err != nil {
		return nil, err
	}
	for try := 0; try < 3; try++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		addr := l.Addr().String()
		l.Close()
		if inst := startRemote(tb, bin, filepath.Join(home, "remote", "instances", filepath.FromSlash(m.ID)), addr); inst != nil {
			if err := withLine(filepath.Join(home, "remote", "sidecars.json"), m.ID, addr); err != nil {
				return nil, err
			}
			return inst, nil
		}
	}
	return nil, fmt.Errorf("the instance of %s does not listen", m.ID)
}

// withLine writes the endpoint table at p with a line of the plugin id at addr, beside
// the lines it holds, sorted by name (ADR-047 decision 29).
func withLine(p, id, addr string) error {
	type line struct {
		Name    string `json:"name"`
		Address string `json:"address"`
		Attempt string `json:"attempt"`
	}
	t := struct {
		TableVersion int    `json:"tableVersion"`
		Endpoints    []line `json:"endpoints"`
	}{TableVersion: 1}
	if b, err := os.ReadFile(p); err == nil {
		if err := json.Unmarshal(b, &t); err != nil {
			return err
		}
	}
	t.Endpoints = append(t.Endpoints, line{Name: id, Address: addr, Attempt: fmt.Sprintf("%032x", 1)})
	slices.SortFunc(t.Endpoints, func(a, b line) int { return strings.Compare(a.Name, b.Name) })
	b, err := json.Marshal(t)
	if err == nil {
		err = os.WriteFile(p, b, 0o600)
	}
	return err
}

// yamlID reads the top-level line id of a plugin.yaml.
func yamlID(manifest []byte, id *string) error {
	v, err := yamlField(manifest, "id")
	*id = v
	return err
}

// yamlField returns the value of the top-level key key of the manifest, as its line holds
// it.
func yamlField(manifest []byte, key string) (string, error) {
	for _, line := range bytes.Split(manifest, []byte("\n")) {
		if v, ok := bytes.CutPrefix(line, []byte(key+": ")); ok {
			return string(bytes.TrimSpace(v)), nil
		}
	}
	return "", fmt.Errorf("the plugin.yaml has no %s:\n%s", key, manifest)
}

// startRemote starts the main bin with the instance's directory creds on addr, and
// reports whether it listens within 20 s: a TLS dial at addr meets the instance's
// certificate, which no other process holds. One that ends first, as when another
// process took the port, does not, and neither does a listener of another process at
// addr.
func startRemote(tb testing.TB, bin, creds, addr string) *Instance {
	cert, err := os.ReadFile(filepath.Join(creds, "cert.pem"))
	if err != nil {
		tb.Fatal(err)
	}
	out := &syncBuf{}
	cmd := proc.Command(context.Background(), bin)
	cmd.Env = append(os.Environ(), "AIOPS_REMOTE_LISTEN="+addr, "AIOPS_REMOTE_CREDENTIALS="+creds)
	cmd.Stdout, cmd.Stderr = out, out
	child, err := proc.Start(cmd)
	if err != nil {
		tb.Fatal(err)
	}
	listened, killed := false, false
	tb.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		// A suspended instance cannot act on SIGTERM until it resumes.
		_ = cmd.Process.Signal(syscall.SIGCONT)
		select {
		case <-child.Done():
			// One that listened ends with no error on SIGTERM: exit status 66 of the race
			// detector, or 1 of an error of Serve, fails the test.
			if err := child.Err(); listened && !killed && err != nil {
				tb.Errorf("the remote instance at %s ended with %v", addr, err)
			}
		case <-time.After(10 * time.Second):
			child.Kill()
		}
		if tb.Failed() {
			tb.Logf("the output of the remote instance at %s:\n%s", addr, out)
		}
	})
	if listened = child.Listening(addr, cert, 20*time.Second); !listened {
		child.Kill()
		return nil
	}
	return &Instance{process: cmd.Process, again: func() *Instance {
		killed = true
		child.Kill()
		<-child.Done()
		return startRemote(tb, bin, creds, addr)
	}}
}

// Cleanup removes the built binary.
func Cleanup() {
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
}

// Limits are the kernel deadlines of the tests, a fault that passes one is seen within
// seconds: test/dist/limits.yaml, the file that the binary embeds, read from disk so
// that a suite and the binary cannot disagree (the binary would use them anyway;
// --limits makes it explicit).
var Limits = func() string {
	b, err := os.ReadFile(filepath.Join(distDir(), "limits.yaml"))
	if err != nil {
		panic(err) // the suites run from a checkout, where the file is beside this one
	}
	return string(b)
}()

// ReleaseLimits is dist/limits.yaml, for a process whose required set holds durable: its
// first start waits up to bootWait, 5 s by default, for what the rows declare, and on a busy
// machine the load deadline of Limits, 1 s, ends that start and with it the boot.
var ReleaseLimits = func() string {
	b, err := os.ReadFile(filepath.Join(distDir(), "..", "..", "dist", "limits.yaml"))
	if err != nil {
		panic(err) // as for Limits
	}
	return string(b)
}()

// Signed is the signed distribution manifest that the binary embeds,
// test/dist/distribution.yaml, read from disk as Limits is. Start writes the records
// by which a fresh home trusts it (test/trusted).
var Signed = func() []byte {
	b, err := os.ReadFile(filepath.Join(distDir(), "distribution.yaml"))
	if err != nil {
		panic(err) // the suites run from a checkout, where the file is beside this one
	}
	return b
}()

// Options is how a process is started.
type Options struct {
	Profile string          // default "smoke"
	Role    string          // default: not passed
	Patches []string        // --patch files, in order
	Env     []string        // extra environment variables, NAME=value
	Limits  string          // content of the --limits file; default Limits
	RefsDir string          // --refs-dir, the directory of ${file:} references; default: not passed
	Context context.Context // ends the process when done (a test timeout); default Background
	Signed  []byte          // the signed manifest that the binary embeds and the home trusts; default Signed
	Home    string          // the home of a site, which trusts its distribution already; default: a fresh one
	// Install writes more into the fresh home once it trusts the signed manifest and
	// before the process starts: what plugin install keeps (trusted.Install). Optional.
	Install func(home string) error
}

// syncBuf is the combined output of the process.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// Proc is one running (or ended) test binary.
type Proc struct {
	Home   string
	cmd    *exec.Cmd
	child  *proc.Child
	out    *syncBuf
	exited chan struct{}
	code   int
}

// Start runs the binary with a fresh home, which trusts Signed, or that of o, through the
// operations row mounted for tb (test/trusted), or on the home that o names. The caller must call Stop or Kill; a test
// registers it with t.Cleanup.
func Start(tb testing.TB, bin string, o Options) (*Proc, error) {
	home := o.Home
	if home == "" {
		var err error
		if home, err = os.MkdirTemp("", "aiops-test-home-"); err != nil {
			return nil, err
		}
	}
	lim := o.Limits
	if lim == "" {
		lim = Limits
	}
	signed := o.Signed
	if signed == nil {
		signed = Signed
	}
	if o.Home == "" {
		trusted.Write(tb, home, signed)
	}
	if o.Install != nil {
		if err := o.Install(home); err != nil {
			_ = os.RemoveAll(home) // no process for the caller to release
			return nil, err
		}
	}
	limFile := filepath.Join(home, "limits.yaml")
	if err := os.WriteFile(limFile, []byte(lim), 0o644); err != nil {
		return nil, err
	}
	profile := o.Profile
	if profile == "" {
		profile = "smoke"
	}
	args := []string{"--profile", profile, "--home", home, "--limits", limFile}
	if o.Role != "" {
		args = append(args, "--role", o.Role)
	}
	if o.RefsDir != "" {
		args = append(args, "--refs-dir", o.RefsDir)
	}
	for _, p := range o.Patches {
		args = append(args, "--patch", p)
	}
	ctx := o.Context
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := proc.Command(ctx, bin, args...)
	cmd.Env = append(os.Environ(), o.Env...)
	p, err := starts(home, cmd)
	if err != nil {
		_ = os.RemoveAll(home)
	}
	return p, err
}

// Again starts a process that has ended once more, on its home and with its arguments, and ends it
// with ctx. The files by which a Snapshot is read are those of the new process.
func (p *Proc) Again(ctx context.Context) (*Proc, error) {
	<-p.exited
	for _, name := range []string{serve.StatusFile, teststate.File, teststate.KernelFile} {
		if err := os.Remove(filepath.Join(p.RunDir(), name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	cmd := proc.Command(ctx, p.cmd.Path, p.cmd.Args[1:]...)
	cmd.Env = p.cmd.Env
	return starts(p.Home, cmd)
}

func starts(home string, cmd *exec.Cmd) (*Proc, error) {
	p := &Proc{Home: home, cmd: cmd, out: &syncBuf{}, exited: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = p.out, p.out
	// proc starts it so that it dies with this process (see package proc).
	child, err := proc.Start(cmd)
	if err != nil {
		return nil, err
	}
	p.child = child
	go func() {
		<-child.Done()
		p.code = cmd.ProcessState.ExitCode()
		close(p.exited)
	}()
	return p, nil
}

// Output is everything the process wrote to stdout and stderr, in order.
func (p *Proc) Output() string { return p.out.String() }

// Exited is closed when the process has ended and been reaped.
func (p *Proc) Exited() <-chan struct{} { return p.exited }

// Code is the exit code, -1 for a process ended by a signal. Valid after Exited.
func (p *Proc) Code() int { return p.code }

// RunDir is the runtime directory of the home.
func (p *Proc) RunDir() string { return filepath.Join(p.Home, "run") }

// Stop asks for a clean stop with SIGTERM and returns the exit code; a process that
// does not end within the bound is killed and the code is -1.
func (p *Proc) Stop(bound time.Duration) int {
	select {
	case <-p.exited:
	default:
		_ = p.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-p.exited:
		case <-time.After(bound):
			p.Kill()
			return -1
		}
	}
	return p.code
}

// Kill ends the process at once and reaps it.
func (p *Proc) Kill() {
	select {
	case <-p.exited:
	default:
		p.child.Kill()
		<-p.exited
	}
}

// Release ends the process if it still runs and removes the home.
func (p *Proc) Release() {
	p.Kill()
	_ = os.RemoveAll(p.Home)
}

// Snapshot is what the process's files said at one poll.
type Snapshot struct {
	Status      serve.Status
	HaveStatus  bool
	State       teststate.State
	HaveState   bool
	Kernel      []teststate.Fiber // the kernel's fibers (teststate.KernelFile)
	HaveKernel  bool
	Exited      bool
	Code        int
	Output      string
	SubmitError string // the error of the last submission, from the result file
}

func (p *Proc) read(name string, v any) bool {
	data, err := os.ReadFile(filepath.Join(p.RunDir(), name))
	return err == nil && json.Unmarshal(data, v) == nil
}

// TreeProblems says where the loader's mounted rows and the kernel's fibers of the
// snapshot differ (teststate.TreeProblems).
func (s Snapshot) TreeProblems() []string {
	if !s.HaveState || !s.HaveKernel {
		return []string{"the state file or the kernel's record is missing"}
	}
	return teststate.TreeProblems(s.State, s.Kernel)
}

// Snap reads the files now. When the process has ended, the files are read after it
// ended, so a snapshot with Exited holds the last word.
func (p *Proc) Snap() Snapshot {
	var s Snapshot
	select {
	case <-p.exited:
		s.Exited, s.Code = true, p.code
	default:
	}
	// The output is read first: the launcher drops readiness before it says why, so a
	// status read after the output is never older than what the output tells.
	s.Output = p.Output()
	s.HaveStatus = p.read(serve.StatusFile, &s.Status)
	s.HaveState = p.read(teststate.File, &s.State)
	s.HaveKernel = p.read(teststate.KernelFile, &s.Kernel)
	var res struct {
		Error string `json:"error"`
	}
	if p.read("submit.result.json", &res) {
		s.SubmitError = res.Error
	}
	return s
}

// Until polls until ok holds for a snapshot and returns it. It gives up at the
// deadline, and at once when the process has ended and ok does not hold for the last
// word. The bool is whether ok held.
func (p *Proc) Until(limit time.Duration, ok func(Snapshot) bool) (Snapshot, bool) {
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	tick := time.NewTicker(PollInterval)
	defer tick.Stop()
	for {
		s := p.Snap()
		if ok(s) {
			return s, true
		}
		if s.Exited {
			return s, false
		}
		select {
		case <-tick.C:
		case <-p.exited:
		case <-deadline.C:
			return p.Snap(), false
		}
	}
}

// Submit writes the control file of test-submit atomically; each distinct marker is
// one submission.
func (p *Proc) Submit(marker string) error {
	control := filepath.Join(p.RunDir(), "submit.json")
	if err := os.WriteFile(control+".tmp", []byte(marker), 0o644); err != nil {
		return err
	}
	return os.Rename(control+".tmp", control)
}

// Touch creates an empty file in the runtime directory: the trigger of a fault.
func (p *Proc) Touch(name string) error {
	return os.WriteFile(filepath.Join(p.RunDir(), name), nil, 0o644)
}

// RowState is the state of row id in the snapshot, "" when the state file does not
// hold it or it has no fiber.
func (s Snapshot) RowState(id string) string {
	r, _ := s.Row(id)
	return r.State
}

// Row returns row id of the state file, false when it does not hold it.
func (s Snapshot) Row(id string) (teststate.Row, bool) {
	for _, r := range s.State.Rows {
		if r.ID == id {
			return r, true
		}
	}
	return teststate.Row{}, false
}

// Running reports whether the launcher says it finished booting and is serving.
func (s Snapshot) Running() bool { return s.HaveStatus && s.Status.Phase == "running" && !s.Exited }

// OpDone reports whether reload finished operation id, in the state file.
func (s Snapshot) OpDone(id uint64) bool {
	op := s.State.Reload
	return op != nil && op.ID >= id && op.Status != "queued" && op.Status != "running"
}

// ReadJSON reads a JSON file of the runtime directory into v, false when it is absent
// or not whole yet.
func (p *Proc) ReadJSON(name string, v any) bool { return p.read(name, v) }
