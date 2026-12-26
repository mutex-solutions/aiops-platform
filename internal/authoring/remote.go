// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/mod/modfile"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The run directory of the binary that drives a remote process, whose names the binary
// fixes (internal/remotesuite; ADR-044 decision 33), and the variable that names it.
const (
	runVar      = "AIOPS_REMOTE_RUN"
	runManifest = "plugin.yaml"
	runSigned   = "distribution.yaml"
	runSocket   = "socket/plugin.sock"
	runReport   = "report.json"
	runSeed     = "seed.json"
	runFixtures = "fixtures"
)

// listenBound is the bound within which the entrypoint opens its socket, fixed with the
// code (ADR-044 decision 33).
var listenBound = 10 * time.Second

// waitDelay bounds the wait for the output of an entrypoint that has ended and whose
// output a process outside its group holds open.
const waitDelay = 2 * time.Second

// fault is a fault of the author's process, with its output: a ./cmd/<name> that does
// not compile, an entrypoint that does not start, ends before it listens or does not
// listen within listenBound. It fails the step, and is no error of aiopsctl (ADR-044
// decisions 33 and 37).
type fault string

func (f fault) Error() string { return string(f) }

// remote is Suite in the runtime remote on a local process, plugin check (ADR-044
// decision 33; ADR-061 decisions 47, 50 and 51): step 4 with no definition and step 5 on
// the definitions of q, each one run of the binary that drives a remote process, against
// the entrypoint of the manifest in q.Dir started anew for that run, with q.Seed in the
// fakes and q.Fixtures in the run directory. The binary is the embedded one, or inside the root module of the repository the
// overlay compile of its test, judged against the signed manifest at q.Against, the embedded
// one where empty; elsewhere the answer is launch.ErrNotCarried. A fault of the author's
// process is the one failure of the report, with its output. For a Go plugin step 4 also
// runs its own tests under -race. A run with q.Image set is plugin verify's (verifyRemote).
func (t Tools) remote(ctx context.Context, q launch.SuiteRequest) (launch.SuiteReport, error) {
	if q.Image != "" {
		return t.verifyRemote(ctx, q)
	}
	signed := t.Signed
	kept, err := os.ReadFile(filepath.Join(q.Dir, "plugin.yaml"))
	if err == nil && q.Against != "" {
		signed, err = os.ReadFile(q.Against)
	}
	var m boot.Manifest
	if err == nil {
		m, err = boot.ReadManifest("plugin.yaml", kept, boot.ManifestLenient)
	}
	if err != nil {
		return launch.SuiteReport{}, err
	}
	run, err := os.MkdirTemp("", "aiopsctl-remote-")
	if err != nil {
		return launch.SuiteReport{}, err
	}
	defer os.RemoveAll(run)
	bin := filepath.Join(run, builder.RemoteBinary+".test")
	if err := t.remoteBinary(ctx, q.Dir, signed, bin); err != nil {
		return launch.SuiteReport{}, err
	}
	seed, _ := json.Marshal(q.Seed) // of strings alone
	err = errors.Join(os.WriteFile(filepath.Join(run, runManifest), kept, 0o600), os.WriteFile(filepath.Join(run, runSigned), signed, 0o600), os.WriteFile(filepath.Join(run, runSeed), seed, 0o600),
		os.Mkdir(filepath.Dir(filepath.Join(run, runSocket)), 0o700))
	files, ferr := fixtures(q.Fixtures)
	err = errors.Join(err, ferr)
	for name, data := range files {
		f := filepath.Join(run, filepath.FromSlash(name))
		err = errors.Join(err, os.MkdirAll(filepath.Dir(f), 0o700), os.WriteFile(f, data, 0o600))
	}
	args := strings.Split(m.Entrypoint, " ")
	if err == nil {
		err = entry(ctx, q.Dir, run, args)
	}
	var stop func()
	if err == nil {
		stop, err = start(ctx, run, q.Dir, args)
	}
	var f fault
	if errors.As(err, &f) {
		return launch.SuiteReport{Definitions: []launch.SuiteResult{{Failed: []string{string(f)}}}}, nil
	}
	if err != nil {
		return launch.SuiteReport{}, err
	}
	defer stop()
	test := "^TestActivation$"
	if len(q.Definitions) > 0 {
		test = "^TestSuites$/^(" + strings.Join(slices.Sorted(maps.Keys(q.Definitions)), "|") + ")$"
	}
	rep, err := runBinary(ctx, run, bin, test)
	// A directory that holds plugin.toml is the directory of a Python plugin: step 4
	// compiles none of its code and runs no Go test of it, whatever files it holds
	// (ADR-061 decision 51).
	if err != nil || len(q.Definitions) > 0 || isPython(q.Dir) || !hasGo(q.Dir) {
		return rep, err
	}
	in, stopStores, err := t.testStores(ctx, builder.DirNeeds(q.Dir), stores{}, false)
	if err != nil {
		return launch.SuiteReport{}, err
	}
	defer stopStores()
	own, err := own(ctx, q.Dir, in.env()...)
	if err != nil || len(own.Definitions) == 0 {
		return launch.SuiteReport{}, err
	}
	if len(rep.Definitions) == 0 {
		rep.Definitions = []launch.SuiteResult{{}}
	}
	r := &rep.Definitions[0]
	r.Failed, r.Skipped = append(r.Failed, own.Definitions[0].Failed...), append(r.Skipped, own.Definitions[0].Skipped...)
	r.OwnFailed = append(r.OwnFailed, own.Definitions[0].OwnFailed...)
	return rep, nil
}

// fixtures reads the files of dir, the fixtures of the plugin or "" for none, by their names in a
// run directory. A directory that is not there holds none, and a file that is no regular one is an
// error, so that a run reads nothing outside the plugin.
func fixtures(dir string) (map[string][]byte, error) {
	files := map[string][]byte{}
	if _, err := os.Stat(dir); err != nil {
		return files, nil
	}
	return files, filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		if !e.Type().IsRegular() {
			return fmt.Errorf("%s is no regular file, and the fixtures of a plugin hold no other", p)
		}
		rel, _ := filepath.Rel(dir, p)
		files[runFixtures+"/"+filepath.ToSlash(rel)], err = os.ReadFile(p)
		return err
	})
}

// remoteBinary writes the binary that drives a remote process to out: the one that this
// aiopsctl embeds, or for a plugin directory dir in the root module of the repository the
// test of builder.RemoteSuiteTest on the signed manifest signed, written into a build
// overlay, never onto disk, and compiled there with the Go toolchain at hand and the tag
// grpcnotrace (ADR-044 decision 44).
func (t Tools) remoteBinary(ctx context.Context, dir string, signed []byte, out string) error {
	name := "suites/" + builder.RemoteBinary + ".test"
	if t.Suites != nil {
		if b, err := fs.ReadFile(t.Suites, name); err == nil {
			return os.WriteFile(out, b, 0o700)
		}
	}
	mod, _ := goMod(ctx, dir)
	src, _ := os.ReadFile(mod)
	if mod == "" || modfile.ModulePath(src) != modPath {
		return fmt.Errorf("%w: %s: this aiopsctl embeds no binary %s, and %s is not in the root module of the repository, where it compiles its test; the release build compiles it into aiopsctl (ADR-044 decisions 34 and 44)",
			launch.ErrNotCarried, builder.RemoteBinary, name, dir)
	}
	d, err := boot.ReadDistribution("the signed manifest of the run", signed)
	if err != nil {
		return err
	}
	test, err := builder.RemoteSuiteTest(d)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "aiopsctl-overlay-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	root, file, overlay := filepath.Dir(mod), filepath.Join(tmp, "remote_test.go"), filepath.Join(tmp, "overlay.json")
	ovl, _ := json.Marshal(map[string]any{"Replace": map[string]string{filepath.Join(root, "suites", builder.RemoteBinary, "remote_test.go"): file}})
	if err := errors.Join(os.WriteFile(file, test, 0o600), os.WriteFile(overlay, ovl, 0o600)); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "go", "test", "-c", "-vet=off", "-tags=grpcnotrace", "-overlay", overlay, "-o", out, "./suites/"+builder.RemoteBinary)
	cmd.Dir = root
	if o, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go test -c of %s in %s: %v: %s", name, root, err, bytes.TrimSpace(o))
	}
	return nil
}

// goMod is the go.mod of the module that holds dir, "" outside any (go env GOMOD).
func goMod(ctx context.Context, dir string) (string, error) {
	cmd := exec.CommandContext(ctx, "go", "env", "GOMOD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if mod := strings.TrimSpace(string(out)); err == nil && mod != os.DevNull {
		return mod, nil
	}
	return "", err
}

// entry makes the first word of args runnable, read by no shell (G3-D36): a first word
// ./<name> of a plugin directory dir inside a Go module that holds cmd/<name> is the
// binary of ./cmd/<name>, compiled from dir into the directory bin/ of the run directory
// run, in its place. Any other first word is started as written.
func entry(ctx context.Context, dir, run string, args []string) error {
	name, ok := strings.CutPrefix(args[0], "./")
	if st, err := os.Stat(filepath.Join(dir, "cmd", name)); !ok || strings.Contains(name, "/") || err != nil || !st.IsDir() {
		return nil
	}
	if mod, err := goMod(ctx, dir); mod == "" {
		return err
	}
	out := filepath.Join(run, "bin", name)
	cmd := exec.CommandContext(ctx, "go", "build", "-o", out, "./cmd/"+name)
	cmd.Dir = dir
	if o, err := cmd.CombinedOutput(); err != nil {
		return fault(fmt.Sprintf("go build ./cmd/%s in %s, the entrypoint %s: %v: %s", name, dir, args[0], err, bytes.TrimSpace(o)))
	}
	args[0] = out
	return nil
}

// start starts args in dir with the environment of aiopsctl, no credential directory and
// AIOPS_REMOTE_LISTEN set to the socket of the run directory run, and waits up to
// listenBound for the socket. A file at the socket before the start fails the run, and so
// do a process that ends first and one that does not listen within the bound, with its
// output. The process runs in a process group of its own, and stop ends the group: a
// SIGTERM, a SIGKILL after 10 s, and a SIGKILL of what is left once the process has
// ended, so that a descendant of the entrypoint, such as the server of a wrapper script
// that does not exec it, neither outlives the run nor holds its output open; Wait waits
// at most waitDelay for that output once the process has ended (ADR-044 decision 33).
func start(ctx context.Context, run, dir string, args []string) (stop func(), _ error) {
	sock := filepath.Join(run, runSocket)
	if _, err := os.Lstat(sock); !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("a file is at the socket %s before the entrypoint starts: the run fails (ADR-044 decision 33)", sock)
	}
	var out bytes.Buffer
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, &out, &out
	cmd.SysProcAttr, cmd.WaitDelay = &syscall.SysProcAttr{Setpgid: true}, waitDelay
	cmd.Env = entrypointEnv(os.Environ(), sock)
	if err := cmd.Start(); err != nil {
		return nil, fault(fmt.Sprintf("the entrypoint %s: %v", strings.Join(args, " "), err))
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	// The group keeps its id while any member lives, so no other process has it.
	group := func(sig syscall.Signal) { _ = syscall.Kill(-cmd.Process.Pid, sig) }
	stop = func() {
		group(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			group(syscall.SIGKILL)
			<-exited
		}
		group(syscall.SIGKILL)
	}
	for end := time.Now().Add(listenBound); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(sock); err == nil {
			return stop, nil
		}
		select {
		case <-exited:
			stop()
			return nil, fault(fmt.Sprintf("the entrypoint %s ended before it listened on %s: %s", strings.Join(args, " "), sock, bytes.TrimSpace(out.Bytes())))
		case <-ctx.Done():
			stop()
			return nil, ctx.Err()
		default:
		}
		if time.Now().After(end) {
			stop()
			return nil, fault(fmt.Sprintf("the entrypoint %s did not listen on %s within %s: %s", strings.Join(args, " "), sock, listenBound, bytes.TrimSpace(out.Bytes())))
		}
	}
}

// entrypointEnv is the environment of the entrypoint: the caller's, less the two variables
// of decision 23 and less any PYTHONDONTWRITEBYTECODE, with AIOPS_REMOTE_LISTEN at sock and
// PYTHONDONTWRITEBYTECODE=1, so the interpreter of a Python plugin writes no bytecode into
// the author's plugin directory (ADR-061 decision 51, its second leaf; the second
// confirmation round of group 4).
func entrypointEnv(environ []string, sock string) []string {
	out := withoutEnv(environ, "AIOPS_REMOTE_LISTEN", "AIOPS_REMOTE_CREDENTIALS", "PYTHONDONTWRITEBYTECODE")
	return append(out, "AIOPS_REMOTE_LISTEN="+sock, "PYTHONDONTWRITEBYTECODE=1")
}

// withoutEnv returns environ without the entries of the named variables, so that a
// caller can give each of them the value that it fixes instead of keeping a duplicate.
func withoutEnv(environ []string, keys ...string) []string {
	out := make([]string, 0, len(environ))
	for _, e := range environ {
		keep := true
		for _, k := range keys {
			if strings.HasPrefix(e, k+"=") {
				keep = false
				break
			}
		}
		if keep {
			out = append(out, e)
		}
	}
	return out
}

// runBinary runs the binary bin once on the run directory run, its tests selected by
// test, and returns the report that it writes there.
func runBinary(ctx context.Context, run, bin, test string) (launch.SuiteReport, error) {
	cmd := exec.CommandContext(ctx, bin, "-test.count=1", "-test.run="+test)
	cmd.Env = append(os.Environ(), runVar+"="+run)
	o, err := cmd.CombinedOutput()
	if cerr := ctx.Err(); cerr != nil {
		return launch.SuiteReport{}, cerr
	}
	b, rerr := os.ReadFile(filepath.Join(run, runReport))
	if rerr != nil {
		return launch.SuiteReport{}, fmt.Errorf("%s wrote no report: %v: %s", filepath.Base(bin), err, bytes.TrimSpace(o))
	}
	var rep launch.SuiteReport
	return rep, json.Unmarshal(b, &rep)
}
