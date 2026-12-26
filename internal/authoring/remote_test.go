// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// repoFile is the absolute path of p, a slash path below the root of the repository.
func repoFile(t testing.TB, p string) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", "..", filepath.FromSlash(p)))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

// shortDir is a new directory of the test in the temporary directory of the system, whose
// path leaves room below it for the socket of a run, which a Unix socket path of at most
// 107 bytes bounds, as the directory of t.TempDir, named by the test, does not.
func shortDir(t testing.TB) string {
	t.Helper()
	d, err := os.MkdirTemp("", "aiops-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

// children returns the processes of name that this process started and has not reaped.
func children(name string) []int {
	var out []int
	tasks, _ := filepath.Glob("/proc/self/task/*/children")
	for _, task := range tasks {
		b, _ := os.ReadFile(task)
		for _, p := range strings.Fields(string(b)) {
			comm, err := os.ReadFile("/proc/" + p + "/comm")
			if pid, _ := strconv.Atoi(p); err == nil && strings.TrimSpace(string(comm)) == name && !slices.Contains(out, pid) {
				out = append(out, pid)
			}
		}
	}
	return out
}

// watch records, until stop, the processes of name that this process starts and the mode
// of each run directory of the binary that drives a remote process under tmp.
func watch(tmp, name string) (stop func() (pids []int, modes []fs.FileMode)) {
	done, out := make(chan struct{}), make(chan struct{})
	var pids []int
	var modes []fs.FileMode
	go func() {
		defer close(out)
		for {
			for _, p := range children(name) {
				if !slices.Contains(pids, p) {
					pids = append(pids, p)
				}
			}
			runs, _ := filepath.Glob(filepath.Join(tmp, "aiopsctl-remote-*"))
			for _, r := range runs {
				if st, err := os.Stat(r); err == nil && !slices.Contains(modes, st.Mode().Perm()) {
					modes = append(modes, st.Mode().Perm())
				}
			}
			select {
			case <-done:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	return func() ([]int, []fs.FileMode) { close(done); <-out; return pids, modes }
}

// The binary that drives a remote process, suites/runtime-remote.test, runs steps 4 and 5
// of plugin check in the runtime remote on the entrypoint of the plugin as a local process
// (ADR-044 decisions 31 to 34, 37, 42 and 44; ADR-063 decision 17). An aiopsctl built in
// the repository compiles its test in the root module through a build overlay, judged
// against the signed manifest that --against names, here that of the test distribution,
// and the remote example examples/echoer-remote, which has no go.mod of its own, has its
// first word compiled from ./cmd/echoer-remote inside the root module (G3-D36).
func TestSuiteInTheRuntimeRemote(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the cases read the processes of the run from /proc")
	}
	signed, err := os.ReadFile(repoFile(t, "dist/distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	against := repoFile(t, "test/dist/distribution.yaml")
	raw, err := os.ReadFile(against)
	if err != nil {
		t.Fatal(err)
	}
	d, err := boot.ReadDistribution("test/dist/distribution.yaml", raw)
	if err != nil {
		t.Fatal(err)
	}
	tl := Tools{Signed: signed}
	echoer, prober, silent := repoFile(t, "examples/echoer-remote"), repoFile(t, "internal/authoring/testdata/prober"), repoFile(t, "internal/authoring/testdata/silent")
	step4 := launch.SuiteRequest{Dir: echoer, Runtime: "remote", Against: against}
	step5 := step4
	step5.Definitions, step5.Halves = map[string]string{"echoers": "0.2"}, []string{"obligations"}

	for _, tc := range []struct {
		name string
		body func(t testing.TB)
	}{
		{"steps 4 and 5 each run a process of their own and report a SuiteReport", func(t testing.TB) {
			tmp := shortDir(t)
			t.Setenv("TMPDIR", tmp)
			stop := watch(tmp, "echoer-remote")
			r4, err4 := tl.Suite(t.Context(), step4)
			r5, err5 := tl.Suite(t.Context(), step5)
			pids, modes := stop()
			if err4 != nil || len(r4.Definitions) != 1 || r4.Definitions[0].Name != "" || len(r4.Definitions[0].Failed) > 0 {
				t.Errorf("step 4: %+v, %v; want one result with no name and no failure", r4, err4)
			}
			rev := d.Serves.Definitions["echoers"][0].Suite
			if err5 != nil || len(r5.Definitions) != 1 || r5.Definitions[0].Name != "echoers" || r5.Definitions[0].Revision != rev ||
				!slices.Equal(r5.Definitions[0].Halves, []string{"obligations"}) || len(r5.Definitions[0].Failed)+len(r5.Definitions[0].Skipped) > 0 {
				t.Errorf("step 5: %+v, %v; want echoers at revision %d, the half obligations and no failure", r5, err5, rev)
			}
			if len(pids) != 2 || len(children("echoer-remote")) > 0 {
				t.Errorf("the runs started the entrypoint as %v, and %v are left; want a process of its own for each run, and none left", pids, children("echoer-remote"))
			}
			if !slices.Equal(modes, []fs.FileMode{0o700}) {
				t.Errorf("the run directories had the modes %v, want 0700", modes)
			}
		}},
		{"the run directory is gone after a pass, a failure and a cancel", func(t testing.TB) {
			tmp := shortDir(t)
			t.Setenv("TMPDIR", tmp)
			defer func(b time.Duration) { listenBound = b }(listenBound)
			listenBound = time.Minute
			left := func(when string) {
				if runs, _ := filepath.Glob(filepath.Join(tmp, "aiopsctl-*")); len(runs) > 0 || len(children("silent")) > 0 {
					t.Errorf("after %s the run left %v and the processes %v", when, runs, children("silent"))
				}
			}
			if _, err := tl.Suite(t.Context(), step4); err != nil {
				t.Errorf("step 4: %v", err)
			}
			left("a pass")
			bad := step4
			bad.Dir = prober // its callback is not served against the embedded manifest
			bad.Against = ""
			if r, err := tl.Suite(t.Context(), bad); err != nil || len(r.Definitions) == 0 || len(r.Definitions[0].Failed) == 0 {
				t.Errorf("step 4 of a plugin that fails: %+v, %v", r, err)
			}
			left("a failure")
			ctx, cancel := context.WithCancel(t.Context())
			go func() {
				for end := time.Now().Add(time.Minute); len(children("silent")) == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
				}
				cancel()
			}()
			quiet := step4
			quiet.Dir = silent
			if _, err := tl.Suite(ctx, quiet); !errors.Is(err, context.Canceled) {
				t.Errorf("a cancelled run: %v, want context.Canceled", err)
			}
			left("a cancel")
		}},
		{"a file at the socket before the start fails the run", func(t testing.TB) {
			run := shortDir(t)
			sock := filepath.Join(run, filepath.FromSlash(runSocket))
			if err := errors.Join(os.Mkdir(filepath.Dir(sock), 0o700), os.WriteFile(sock, nil, 0o600)); err != nil {
				t.Fatal(err)
			}
			if _, err := start(t.Context(), run, echoer, []string{"true"}); err == nil || !strings.Contains(err.Error(), "a file is at the socket "+sock) {
				t.Errorf("a start with a file at the socket: %v", err)
			}
		}},
		{"a run directory with no socket fails and dials nothing else", func(t testing.TB) {
			run := shortDir(t)
			bin := filepath.Join(run, "runtime-remote.test")
			if err := tl.remoteBinary(t.Context(), echoer, raw, bin); err != nil {
				t.Fatal(err)
			}
			kept, err := os.ReadFile(filepath.Join(echoer, "plugin.yaml"))
			if err = errors.Join(err, os.WriteFile(filepath.Join(run, runManifest), kept, 0o600), os.WriteFile(filepath.Join(run, runSigned), raw, 0o600),
				os.Mkdir(filepath.Join(run, "socket"), 0o700)); err != nil {
				t.Fatal(err)
			}
			decoy, err := net.Listen("unix", filepath.Join(run, "socket", "other.sock"))
			if err != nil {
				t.Fatal(err)
			}
			defer decoy.Close()
			var mu sync.Mutex
			accepted := 0
			go func() {
				for {
					c, err := decoy.Accept()
					if err != nil {
						return
					}
					mu.Lock()
					accepted++
					mu.Unlock()
					c.Close()
				}
			}()
			r, err := runBinary(t.Context(), run, bin, "^TestActivation$")
			mu.Lock()
			defer mu.Unlock()
			if err != nil || len(r.Definitions) != 1 || len(r.Definitions[0].Failed) == 0 || accepted > 0 {
				t.Errorf("a run with no socket: %+v, %v, %d connections to another socket; want step 4 failing and none", r, err, accepted)
			}
		}},
		{"the injects of the proxy fiber are sidecars, cmdline and the handshake entry of boot", func(t testing.TB) {
			run := shortDir(t)
			bin := filepath.Join(run, "runtime-remote.test")
			if err := tl.remoteBinary(t.Context(), echoer, raw, bin); err != nil {
				t.Fatal(err)
			}
			kept, err := os.ReadFile(filepath.Join(echoer, "plugin.yaml"))
			args := []string{"./echoer-remote"}
			// A kept plugin.yaml that is not the one that the process serves: boot's entry
			// denies the digest with check 3, which no fake of the gate key would.
			if err = errors.Join(err, os.WriteFile(filepath.Join(run, runManifest), append(kept, "# another plugin.yaml\n"...), 0o600),
				os.WriteFile(filepath.Join(run, runSigned), raw, 0o600), os.Mkdir(filepath.Join(run, "socket"), 0o700), entry(t.Context(), echoer, run, args)); err != nil {
				t.Fatal(err)
			}
			stop, err := start(t.Context(), run, echoer, args)
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			r, err := runBinary(t.Context(), run, bin, "^TestActivation$")
			if err != nil || len(r.Definitions) != 1 || !slices.ContainsFunc(r.Definitions[0].Failed, func(f string) bool {
				return strings.Contains(f, "gate check 3: Identify.manifest_digest is not ")
			}) {
				t.Errorf("step 4 with another kept plugin.yaml: %+v, %v; want the denial of boot's handshake entry", r, err)
			}
		}},
		{"against test/dist the callback of probe is served through its fake", func(t testing.TB) {
			q := step4
			q.Dir = prober
			r, err := tl.Suite(t.Context(), q)
			if err != nil || len(r.Definitions) != 1 || len(r.Definitions[0].Failed) > 0 {
				t.Errorf("step 4 of acme/prober against test/dist: %+v, %v; want a pass", r, err)
			}
			q.Against = ""
			r, err = tl.Suite(t.Context(), q)
			if err != nil || len(r.Definitions) != 1 || !slices.ContainsFunc(r.Definitions[0].Failed, func(f string) bool { return strings.Contains(f, "callback") }) {
				t.Errorf("step 4 of acme/prober against the release, which serves no probe: %+v, %v; want the refusal of the callback", r, err)
			}
		}},
		{"outside the root module the answer is ErrNotCarried naming suites/runtime-remote.test", func(t testing.TB) {
			dir := t.TempDir()
			kept, err := os.ReadFile(filepath.Join(echoer, "plugin.yaml"))
			if err = errors.Join(err, os.WriteFile(filepath.Join(dir, "plugin.yaml"), kept, 0o600)); err != nil {
				t.Fatal(err)
			}
			q := step4
			q.Dir = dir
			if _, err := tl.Suite(t.Context(), q); !errors.Is(err, launch.ErrNotCarried) || !strings.Contains(err.Error(), "suites/runtime-remote.test") {
				t.Errorf("Suite outside the root module: %v", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.body(t) })
	}
}

// A fault of the author's process fails the step with its output, in the report that the
// step words, and is no error of aiopsctl: an entrypoint that ends before it listens, one
// that does not listen within the bound, and a ./cmd/<name> that does not compile, each
// one failure of step 4 (ADR-044 decisions 33 and 37; ADR-061 decision 53).
func TestSuiteReportsAFaultOfTheProcess(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the cases start the processes of the fixtures")
	}
	signed, err := os.ReadFile(repoFile(t, "dist/distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	tl := Tools{Signed: signed}
	defer func(b time.Duration) { listenBound = b }(listenBound)
	listenBound = 2 * time.Second
	for _, c := range []struct{ fixture, want, output string }{
		{"quitter", "ended before it listened on ", "quitter: config missing"},
		{"silent", "did not listen on ", "within 2s: silent: up, and no socket"},
		{"broken", "go build ./cmd/broken in ", "undefined: undefinedThing"},
	} {
		q := launch.SuiteRequest{Dir: repoFile(t, "internal/authoring/testdata/"+c.fixture), Runtime: "remote", Against: repoFile(t, "test/dist/distribution.yaml")}
		r, err := tl.Suite(t.Context(), q)
		if err != nil || len(r.Definitions) != 1 || len(r.Definitions[0].Failed) != 1 || !strings.Contains(r.Definitions[0].Failed[0], c.want) ||
			!strings.Contains(r.Definitions[0].Failed[0], c.output) {
			t.Errorf("step 4 of acme/%s: %+v, %v; want one failure that holds %q and the output %q", c.fixture, r, err, c.want, c.output)
		}
	}
}

// Step 5, the suites, names why the proxy fiber failed where its cases failed: for a kept
// plugin.yaml that is not the one that the instance serves, the denial with check 3 and
// both digests, the kept one and the one that the instance sent, as plugin verify of a
// suited definition runs it (ADR-020 decision 34; ADR-061 decision 54).
func TestSuitesNameTheFailureOfTheProxy(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the case starts the process of the example")
	}
	signed, err := os.ReadFile(repoFile(t, "dist/distribution.yaml"))
	raw, rerr := os.ReadFile(repoFile(t, "test/dist/distribution.yaml"))
	echoer := repoFile(t, "examples/echoer-remote")
	served, serr := os.ReadFile(filepath.Join(echoer, "plugin.yaml"))
	if err = errors.Join(err, rerr, serr); err != nil {
		t.Fatal(err)
	}
	run := shortDir(t)
	bin := filepath.Join(run, "runtime-remote.test")
	if err := (Tools{Signed: signed}).remoteBinary(t.Context(), echoer, raw, bin); err != nil {
		t.Fatal(err)
	}
	kept := append(slices.Clone(served), "# another plugin.yaml\n"...)
	args := []string{"./echoer-remote"}
	if err := errors.Join(os.WriteFile(filepath.Join(run, runManifest), kept, 0o600), os.WriteFile(filepath.Join(run, runSigned), raw, 0o600),
		os.Mkdir(filepath.Join(run, "socket"), 0o700), entry(t.Context(), echoer, run, args)); err != nil {
		t.Fatal(err)
	}
	stop, err := start(t.Context(), run, echoer, args)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	sent, keptDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(served)), fmt.Sprintf("sha256:%x", sha256.Sum256(kept))
	r, err := runBinary(t.Context(), run, bin, "^TestSuites$/^(echoers)$")
	if err != nil || len(r.Definitions) != 1 || r.Definitions[0].Name != "echoers" || !slices.ContainsFunc(r.Definitions[0].Failed, func(f string) bool {
		return strings.Contains(f, "gate check 3: ") && strings.Contains(f, keptDigest) && strings.Contains(f, sent)
	}) {
		t.Errorf("the suites with another kept plugin.yaml: %+v, %v; want the denial with check 3 naming %s and %s", r, err, keptDigest, sent)
	}
}

// A suite that needs payloads of the sender, as that of signals, reads those of the plugin's own
// directory fixtures/ in the runtime remote too, and a plugin that has none fails its obligations
// with a line that says where they are read (ADR-044 decision 33, its note of 2026-12-24).
func TestTheSuiteOfAParserReadsItsFixtures(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the case starts the process of the example")
	}
	raw, err := os.ReadFile(repoFile(t, "test/dist/distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := repoFile(t, "examples/signal-ingest-remote")
	for fixtures, ok := range map[string]bool{filepath.Join(dir, "fixtures"): true, filepath.Join(t.TempDir(), "none"): false} {
		rep, err := Tools{Signed: raw}.Suite(t.Context(), launch.SuiteRequest{Dir: dir, Runtime: "remote", Fixtures: fixtures, Definitions: map[string]string{"signals": "0.1"}, Halves: []string{"obligations"}})
		if err != nil || len(rep.Definitions) != 1 || rep.Definitions[0].Name != "signals" || (len(rep.Definitions[0].Failed) == 0) != ok || ok && !slices.Equal(rep.Definitions[0].Halves, []string{"obligations"}) {
			t.Errorf("the suite with the fixtures of %s: %+v, %v; want it passed: %v", fixtures, rep, err, ok)
		}
	}
}

// The fixture acme/prober embeds a copy of its plugin.yaml in its main, so that the
// handshake names the digest of the file that the run keeps.
func TestTheProberEmbedsItsManifest(t *testing.T) {
	a, err := os.ReadFile(filepath.Join("testdata", "prober", "plugin.yaml"))
	b, berr := os.ReadFile(filepath.Join("testdata", "prober", "cmd", "prober", "plugin.yaml"))
	if err != nil || berr != nil || string(a) != string(b) {
		t.Errorf("testdata/prober/cmd/prober/plugin.yaml is not testdata/prober/plugin.yaml: %v, %v", err, berr)
	}
}
