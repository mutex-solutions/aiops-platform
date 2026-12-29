// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// Run the in-process launcher on the limits embedded in the test distribution,
// just like the built binary (ADR-059 decision 39). The fault rows outlast
// these limits, while a bounded delay on the spine does not.

type buf struct {
	mu    sync.Mutex
	b     bytes.Buffer
	ready chan struct{}
	once  sync.Once
}

func (w *buf) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.b.Write(p)
	if w.ready != nil && strings.Contains(w.b.String(), "aiops: booted") {
		w.once.Do(func() { close(w.ready) })
	}
	return len(p), nil
}

func (w *buf) String() string { w.mu.Lock(); defer w.mu.Unlock(); return w.b.String() }

// proc is one launcher run in this process.
type proc struct {
	t      *testing.T
	home   string
	out    *buf
	errb   *buf
	sig    chan os.Signal
	done   chan int
	status func() serve.Status
}

func start(t *testing.T, profile string, patches ...string) *proc {
	t.Helper()
	return startEnv(t, nil, profile, patches...)
}

// startEnv is start with an environment. A patch that is an absolute path is used as
// it is; any other names a file of patches/.
func startEnv(t *testing.T, environ map[string]string, profile string, patches ...string) *proc {
	t.Helper()
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	return startDist(t, d, environ, profile, patches...)
}

// startDist is startEnv with the distribution given.
func startDist(t *testing.T, d serve.Distribution, environ map[string]string, profile string, patches ...string) *proc {
	t.Helper()
	home := t.TempDir()
	trusted.Write(t, home, d.Signed)
	return startHome(t, d, home, environ, profile, patches...)
}

// startHome is startDist on a home that the test made, which trusts d.
func startHome(t *testing.T, d serve.Distribution, home string, environ map[string]string, profile string, patches ...string) *proc {
	t.Helper()
	args := []string{"--profile", profile, "--home", home}
	for _, p := range patches {
		if !filepath.IsAbs(p) {
			p = filepath.Join("patches", p+".yml")
		}
		args = append(args, "--patch", p)
	}
	p := &proc{t: t, home: home, out: &buf{ready: make(chan struct{})}, errb: &buf{}, sig: make(chan os.Signal, 1), done: make(chan int, 1)}
	env := serve.Env{Args: args, Getenv: func(n string) string { return environ[n] }, Stdout: p.out, Stderr: p.errb, Signals: p.sig}
	go func() { p.done <- serve.Run(context.Background(), "aiops-test", env, d) }()
	return p
}

// ready waits for the process to say it is ready, or to exit.
func (p *proc) ready() {
	p.t.Helper()
	select {
	case <-p.out.ready:
	case code := <-p.done:
		p.t.Fatalf("exited with %d before it was ready; stderr:\n%s", code, p.errb.String())
	}
}

// stop sends SIGTERM and returns the exit code.
func (p *proc) stop() int {
	p.sig <- syscall.SIGTERM
	return <-p.done
}

func (p *proc) wait() int { return <-p.done }

func (p *proc) readStatus() serve.Status {
	p.t.Helper()
	data, err := os.ReadFile(filepath.Join(p.home, "run", serve.StatusFile))
	if err != nil {
		p.t.Fatal(err)
	}
	var s serve.Status
	if err := json.Unmarshal(data, &s); err != nil {
		p.t.Fatal(err)
	}
	return s
}

func (p *proc) readState() teststate.State {
	p.t.Helper()
	data, err := os.ReadFile(filepath.Join(p.home, "run", teststate.File))
	if err != nil {
		p.t.Fatal(err)
	}
	var s teststate.State
	if err := json.Unmarshal(data, &s); err != nil {
		p.t.Fatal(err)
	}
	return s
}

func TestDistributionHoldsTheReleaseTablePlusTheTestPlugins(t *testing.T) {
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	// The release table (16, with the proxy plugin and sidecars-static of S2b), the S1
	// test plugins (15), the provider of the test definition probe of S2b (ADR-063
	// decision 51), the four toy plugins of the S2a test release (ADR-060 decision 38) and
	// the scoped one of S3 (ADR-064 decision 26),
	// and tenant-handle with its toy consumer tenant-probe and toy provider tenant-rogue of S3
	// group 1 (ADR-064 decision 7), sql-postgres, sql-platform and their toy consumer sql-probe
	// (ADR-064 decision 8), plus the durable provider and its toy stateful consumer durable-toy
	// (ADR-064 decision 9), plus the kv test provider and its probe consumer of group 2
	// (ADR-064 decision 10), events-poll, the load row and the events subscriber of group 3
	// (ADR-064 decision 12), the driver of that load (decision 40), kek-local-file, secrets
	// and blob-s3 of group 4 with the consumers
	// secrets-probe and blob-probe (ADR-064 decisions 13, 14 and 16), and
	// telemetry and http-server of group 5 with their consumers telemetry-probe and http-probe
	// (ADR-064 decisions 17 and 18), the two ledgers of group 7 (ADR-064 decision 33), the
	// audit test provider and its probe consumer of S4a (ADR-045, addition of 2026-12-23 on
	// audit), dialer-guarded of S5 with its consumer dialer-probe (ADR-064 decision 19;
	// ADR-062 decision 30) and identity with identity-service-token and identity-oidc (ADR-066 decisions 2 to
	// 4), plugin-inventory and plugin-index of S6a with their consumers inventory-probe and index-probe, plugin-manager with the
	// listener manager-probe, and fleet and fleet-composer of S7
	// with their consumer fleet-probe, the six
	// rows of the fleet templates and gateway-renderer with its consumer gateway-probe
	// (04-c3-agent-fleet-gateway.md sections 2.4 and 4), and of S8a the two query rows with
	// their consumer query-probe (03-c3-kernel.md section 5) and the two providers of models
	// with the gateway that dispatches them (00-decisions.md section 2.1 row 13), its consumer
	// llm-probe, tools with its consumer tools-probe, the three tools of telemetry, tool-kubernetes-read and tool-mcp,
	// agent-runs, ask-api and command-ask, command-eval, the loop with its four rows, and of S5 pii-pseudonym
	// and notifications, the dispatcher of notifiers, with its consumer
	// notifiers-probe (ADR-066 decisions 12 to 14), and of S4a audit-chain, tenant-lifecycle
	// with its listener create-listener (ADR-065 decision 11), and tenant-directory with
	// tenants-test, its stand-in for a composition with no database, and tenant-trees with the
	// toy of tenant scope that it mounts, tenant-toy (ADR-065 decision 5), and of S5
	// change-hub, credential-lease with the mechanism lease-static, remediation with the executor
	// executor-noop and verify-readback, with their consumer changes-probe (ADR-066 decisions 1 and 8 to 10), identity-oidc,
	// notifier-webhook and notifier-email, approval with its consumers approval-surface-api and
	// approval-probe (ADR-066 decision 6); of S6a command-index, and of S4a admin-api (ADR-065 decision 14); and of S7 auth
	// with its consumer tokens-probe (ADR-068 decisions 2 to 6), fleet-agentapi (decision 34),
	// fleet-sweeper and command-fleet (decisions 36 and 37), stack-provisioning (decision 30),
	// and auth-endpoints and auth-keys (as built, 2026-12-24), of S6a plugin-manager
	// with its consumer manager-probe (ADR-067 decision 1), and of S5 command-audit (ADR-066 decision 17); and of S8b
	// signal-core with its four rows (ADR-047, the addition on signals), correlate, which it asks, storm-mode,
	// casefile, which provides the incidents that both read, router, command-incident, paging, and pages-probe, its provider,
	// remediation-executor-kubernetes, lease-kubernetes and verify-alert-cleared, context-pack and rca-contract, and
	// content with tool-change-lookup, tool-runbook-fetch and tool-oncall-who, and of the exit of S8a the harness of tenant
	// scope harness-toy and rogue-agent; and chat with its consumer chat-probe (ADR-066, the addition on chat), the six
	// rows of the two Slack bundles, and command-findings, command-signals and command-platform-health, command-change, command-lease and command-login; annotator with its consumer annotations-probe; reload-watch-files; and the toys of
	// test/policy-bypass: freeze-toy, freeze-tree, rogue-approval and rogue-consumer; and the three plugins of the
	// external harness, which the release holds back; and from 0.1.1 update-check (ADR-069), and web (ADR-072).
	if len(d.Registry.Modules) != 208 {
		t.Fatalf("%d modules", len(d.Registry.Modules))
	}
	// The test table is the release table plus the test plugins, never the other way.
	if _, ok := d.Registry.Modules["aiops/loader"]; !ok {
		t.Fatal("the release loader is missing")
	}
	// The volatile paths of toy-consumer are derived from its plugin.Volatile fields and
	// read from the marks in its manifest, note the path the S1 hand list named, so a
	// change of note or tag alone commits in place (ADR-048 decisions 9 and 18).
	if v := d.Registry.Modules["aiops-test/toy-consumer"].Volatile; !slices.Equal(v, []string{"config.note", "config.tag"}) {
		t.Fatalf("toy-consumer volatile paths %q, want [config.note config.tag]", v)
	}
	// The launcher checks every entry against its plugin and every key name against the
	// key table when it starts, so a run of any profile proves the table is consistent.
}

// The proxy of the test distribution is the factory of plugins/remote with shorter
// Timings, which may serve the test definition probe through its provider (the owner
// answers of 2026-12-05 on group 2, answers G2-Q12 and G2-QA): a remote manifest that
// uses the key probe and listens on its hooks builds a value there, and none with the
// factory of the release, which serves the callbacks of sdk/def alone.
func TestTheProxyOfTheTestDistributionServesProbe(t *testing.T) {
	d, err := Distribution()
	if err != nil || d.Registry.Remote == nil {
		t.Fatalf("the test distribution has no factory of remote values: %v", err)
	}
	kept := []byte("manifestVersion: \"1.0\"\nid: acme/probe\nversion: 0.1.0\nruntimes: [remote]\nentrypoint: ./probe\n" +
		"uses:\n  - {key: probe, major: 0, as: need}\nhooks:\n  - {hook: probe/seen, stage: late}\n  - {hook: probe/signed, stage: default}\n")
	if v, err := d.Registry.Remote(kept, d.Limits.Remote(), nil); err != nil || v.ID != "acme/probe" {
		t.Errorf("the value of a manifest that uses probe: %s, %v", v.ID, err)
	}
	if _, err := dist.Remote()(kept, d.Limits.Remote(), nil); err == nil {
		t.Error("the factory of the release built a value of a manifest that uses probe")
	}
}

// The test distribution ships its own bundles and profiles over the release's, aiops-core
// and dev among them (ADR-060 decision 27), as one file system whose walk lists both, as
// the launcher's toolbox walks it for profile init and plugin install.
func TestShipsTheReleaseFilesUnderItsOwn(t *testing.T) {
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	walk := func(fsys fs.FS) map[string]string {
		files := map[string]string{}
		err := fs.WalkDir(fsys, ".", func(p string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				var b []byte
				b, err = fs.ReadFile(fsys, p)
				files[p] = string(b)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	got := walk(d.Shipped)
	for p, data := range walk(dist.Shipped()) {
		if got[p] != data {
			t.Errorf("the test distribution ships %s as %q, the release as %q", p, got[p], data)
		}
	}
	for _, p := range []string{"limits.yaml", "bundles/smoke/bundle.yaml", "profiles/smoke/profile.yaml", "profiles/dev/profile.yaml"} {
		if _, ok := got[p]; !ok {
			t.Errorf("the test distribution ships no %s", p)
		}
	}
}

func TestSmokeProfileInProcess(t *testing.T) {
	if apart(t) {
		return
	}
	p := start(t, "smoke")
	p.ready()
	waitState(t, p, func(s teststate.State) bool { return s.Ready }) // set by the readiness row
	if s := p.readStatus(); s.Phase != "running" || !s.Ready {
		t.Fatalf("status %+v", s)
	}
	if code := p.stop(); code != boot.ExitOK {
		t.Fatalf("exit %d; stderr:\n%s", code, p.errb.String())
	}
	if s := p.readStatus(); s.Phase != "stopped" || s.Exit != 0 || s.Ready {
		t.Fatalf("final status %+v", s)
	}
	st := p.readState()
	if !st.Closing || st.Ready || len(st.Rows) != 12 || st.Digest == "" || st.Generation == 0 {
		t.Fatalf("final state %+v", st)
	}
}

// profile render composes exactly what the server composes (08-profiles-roadmap-adrs.md
// §1.5): on the signed manifest the binary embeds and the same home, its digest is the
// digest the process booted, the module of each plugin included (ADR-060 decision 20).
func TestRenderComposesWhatTheProcessBooted(t *testing.T) {
	if apart(t) {
		return
	}
	p := start(t, "smoke")
	p.ready()
	booted := p.readStatus().Digest
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	home := fstest.MapFS{}
	for _, fsys := range []fs.FS{d.Shipped, os.DirFS(p.home)} {
		err := fs.WalkDir(fsys, ".", func(name string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				var data []byte
				data, err = fs.ReadFile(fsys, name)
				home[name] = &fstest.MapFile{Data: data}
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if code := p.stop(); code != boot.ExitOK {
		t.Fatalf("exit %d; stderr:\n%s", code, p.errb.String())
	}
	man, err := boot.ReadDistribution("distribution.yaml", d.Signed)
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := boot.Render(boot.Sources{Profile: "smoke", Home: home, Bundles: home}, true, man, nil)
	if err != nil || a.Refused() {
		t.Fatalf("render: %v %v", err, a.Diagnostics())
	}
	if got := fmt.Sprintf("%x", a.Comp.Digest[:]); got != booted {
		t.Errorf("render composes %s, the process booted %s", got, booted)
	}
}

// TestSmokeStateShowsEveryRowActive reads the state file while the process runs. The
// file is written within one poll interval of a change, so a test waits for the file
// to hold the state it wants: here, ready with every row ACTIVE. The latch follows the
// required set only, so a file can say ready while an optional row, test-state itself
// among them, is still LOADING: the wait is for both.
func TestSmokeStateShowsEveryRowActive(t *testing.T) {
	p := start(t, "smoke")
	p.ready()
	waitState(t, p, func(s teststate.State) bool {
		return s.Ready && !slices.ContainsFunc(s.Rows, func(r teststate.Row) bool {
			return r.Mount != "disabled" && (r.Mount != "mounted" || r.State != "ACTIVE")
		})
	})
	if code := p.stop(); code != boot.ExitOK {
		t.Fatalf("exit %d", code)
	}
}

func TestFaultRows(t *testing.T) {
	if apart(t) {
		return
	}
	// For each patch: the exit code, or running (then the process is stopped and its
	// code is ExitOK), and a substring of stderr.
	tests := []struct {
		patch string
		code  int // -1: the process runs and stops cleanly
		want  string
	}{
		{"fail-apply.optional", -1, `"fault" is FAILED`},
		{"fail-apply.required", boot.ExitRequired, `required row "fault" is FAILED`},
		{"panic-apply.optional", -1, `"fault" is FAILED`},
		{"panic-apply.required", boot.ExitRequired, `required row "fault" is FAILED`},
		{"panic-apply-tracked.optional", -1, "panic-apply: tracked goroutine panics"},
		{"slow-apply.optional", -1, `"fault" is FAILED`},
		{"slow-apply.required", boot.ExitRequired, `required row "fault" is FAILED`},
		{"bad-config.optional", -1, "invalid config"},
		{"bad-config.required", boot.ExitRequired, "invalid config"},
		{"rogue-provider.optional", -1, `row "fault" detached as disabled`},
		{"rogue-provider.required", boot.ExitRefused, "denied"},
		{"rogue-provider.isolate", boot.ExitRefused, "static graph"},
		{"cycle", boot.ExitRefused, "static graph"},
		{"unknown-plugin.required", boot.ExitRefused, "not in the module table"},
	}
	for _, tc := range tests {
		t.Run(tc.patch, func(t *testing.T) {
			p := start(t, "smoke", tc.patch)
			var code int
			if tc.code < 0 {
				p.ready()
				code = p.stop()
				if code != boot.ExitOK {
					t.Fatalf("exit %d; stderr:\n%s", code, p.errb.String())
				}
			} else if code = p.wait(); code != tc.code {
				t.Fatalf("exit %d, want %d; stderr:\n%s", code, tc.code, p.errb.String())
			}
			if !strings.Contains(p.errb.String(), tc.want) {
				t.Fatalf("stderr lacks %q:\n%s", tc.want, p.errb.String())
			}
		})
	}
}

// TestSlowDisposeLeaksAtShutdown: a disposer that passes the dispose deadline marks the
// fiber leaked, so a stop is a replacement and not a clean exit.
func TestSlowDisposeLeaksAtShutdown(t *testing.T) {
	p := start(t, "smoke", "slow-dispose.optional")
	p.ready()
	if code := p.stop(); code != boot.ExitLeak {
		t.Fatalf("exit %d; stderr:\n%s", code, p.errb.String())
	}
}

// TestLeakyGoroutineDelaysDrain: a tracked goroutine that ignores its context holds
// the unload past the drain deadline, so the fiber is marked leaked and a stop is a
// replacement, not a clean exit (ADR-059 decision 13).
func TestLeakyGoroutineDelaysDrain(t *testing.T) {
	p := start(t, "smoke", "leaky-goroutine.optional")
	p.ready()
	if code := p.stop(); code != boot.ExitLeak || !strings.Contains(p.errb.String(), "drain deadline") {
		t.Fatalf("exit %d, want %d and the drain deadline in stderr:\n%s", code, boot.ExitLeak, p.errb.String())
	}
}

func TestSpineHasASlowButBoundedUnload(t *testing.T) {
	// A profile of the toys with config on the spine: drain and dispose delays under
	// the deadlines. The patch makes the spine slow, so the unload is the slowest of
	// the tree and still finishes.
	dir := t.TempDir()
	patch := filepath.Join(dir, "slow-spine.yml")
	if err := os.WriteFile(patch, []byte("- {id: spine, config: {workers: 3, applyDelay: 20ms, drainDelay: 30ms, disposeDelay: 40ms}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	trusted.Write(t, home, d.Signed)
	out, errb, sig := &buf{ready: make(chan struct{})}, &buf{}, make(chan os.Signal, 1)
	done := make(chan int, 1)
	go func() {
		done <- serve.Run(context.Background(), "aiops-test", serve.Env{
			Args:   []string{"--profile", "smoke", "--home", home, "--patch", patch},
			Getenv: func(string) string { return "" }, Stdout: out, Stderr: errb, Signals: sig}, d)
	}()
	select {
	case <-out.ready:
	case code := <-done:
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	sig <- syscall.SIGTERM
	if code := <-done; code != boot.ExitOK {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
}

// poll calls ok every few milliseconds until it holds, with a bound: a file written
// by a plugin cannot be waited for any other way without a dependency.
func poll(t *testing.T, what string, ok func() bool) {
	t.Helper()
	bound := time.NewTimer(30 * time.Second)
	defer bound.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for !ok() {
		select {
		case <-tick.C:
		case <-bound.C:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func waitState(t *testing.T, p *proc, ok func(teststate.State) bool) teststate.State {
	t.Helper()
	var got teststate.State
	poll(t, "the state file", func() bool {
		data, err := os.ReadFile(filepath.Join(p.home, "run", teststate.File))
		return err == nil && json.Unmarshal(data, &got) == nil && ok(got)
	})
	return got
}

func TestReferenceIsResolvedByConfigRefs(t *testing.T) {
	p := startEnv(t, map[string]string{"AIOPS_REF_NOTE": "from-env"}, "smoke", "refs")
	p.ready()
	waitState(t, p, func(s teststate.State) bool { return s.Ready })
	if code := p.stop(); code != boot.ExitOK {
		t.Fatalf("exit %d; stderr:\n%s", code, p.errb.String())
	}
	if !strings.Contains(p.errb.String(), "note=from-env") {
		t.Fatalf("the consumer did not see the resolved value; stderr:\n%s", p.errb.String())
	}
}

// TestRequiredReferenceBootsOnTheReleaseRequiredSet: a required row whose config holds a
// reference boots on a required set that, like the release one, does not list
// configRefsReady, because the launcher adds config-refs and the key to the set itself
// (ADR-059 decision 18).
func TestRequiredReferenceBootsOnTheReleaseRequiredSet(t *testing.T) {
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	if m, err := boot.ReadDistribution("distribution.yaml", d.Signed); err != nil || slices.Contains(m.Bindings().RequiredKeys, "configRefsReady") {
		t.Fatalf("the test manifest requires configRefsReady, which hides what the release requires (%v)", err)
	}
	p := startDist(t, d, map[string]string{"AIOPS_REF_NOTE": "from-env"}, "smoke", "refs.required")
	p.ready()
	waitState(t, p, func(s teststate.State) bool { return s.Ready })
	if code := p.stop(); code != boot.ExitOK {
		t.Fatalf("exit %d; stderr:\n%s", code, p.errb.String())
	}
	if !strings.Contains(p.errb.String(), "note=from-env") {
		t.Fatalf("the required row did not see the resolved value; stderr:\n%s", p.errb.String())
	}
}

func TestUnresolvedReferenceFollowsTheMatrix(t *testing.T) {
	if apart(t) {
		return
	}
	p := start(t, "smoke", "refs-unresolved.optional")
	p.ready()
	if code := p.stop(); code != boot.ExitOK || !strings.Contains(p.errb.String(), `"fault" is FAILED`) || !strings.Contains(p.errb.String(), "does not resolve") {
		t.Fatalf("exit %d; stderr:\n%s", code, p.errb.String())
	}
	p = start(t, "smoke", "refs-unresolved.required")
	if code := p.wait(); code != boot.ExitRequired || !strings.Contains(p.errb.String(), "does not resolve") {
		t.Fatalf("exit %d; stderr:\n%s", code, p.errb.String())
	}
}

// TestLiveRecomposition enables a disabled row through test-submit and the real reload,
// then a row that fails its first two applies: the generation that enables it has a failed
// verdict, so reload rolls it back (ADR-059 decision 12) instead of waiting for
// restart-policy to retry the row until it is ACTIVE, which the row does at boot.
// restart-policy keeps the short backoff of the smoke bundle, and the same generation
// replaces extra, which is slow to drain (it holds a lease of the spine for 150ms at a
// time), so the judge comes after the row could have been retried to ACTIVE: a row
// FAILED during the apply fails the verdict whatever its state when judged, and
// restart-policy holds its retries while the operation is in flight (ADR-059 decision
// 19).
func TestLiveRecomposition(t *testing.T) {
	if apart(t) {
		return
	}
	live := filepath.Join(t.TempDir(), "live.yml")
	write := func(body string) {
		if err := os.WriteFile(live, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("- {id: extra, enabled: false}\n")
	p := startEnv(t, nil, "smoke", live)
	p.ready()
	waitState(t, p, func(s teststate.State) bool { return s.Ready })
	submit := func(marker string) {
		control := filepath.Join(p.home, "run", "submit.json")
		if err := os.WriteFile(control+".tmp", []byte(marker), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(control+".tmp", control); err != nil {
			t.Fatal(err)
		}
	}
	rowState := func(s teststate.State, id string) string {
		for _, r := range s.Rows {
			if r.ID == id {
				return r.State
			}
		}
		return ""
	}

	const extra = "- {id: extra, enabled: true, config: {note: extra, callEvery: 1ms, callHold: 150ms}"
	write(extra + "}\n")
	submit("1")
	st := waitState(t, p, func(s teststate.State) bool {
		return s.Reload != nil && s.Reload.ID == 1 && s.Reload.Status != "queued" && s.Reload.Status != "running"
	})
	if st.Reload.Status != "passed" || st.Reload.Generation != 1 || st.Reload.Error != "" {
		t.Fatalf("operation %+v", st.Reload)
	}
	waitState(t, p, func(s teststate.State) bool { return rowState(s, "extra") == "ACTIVE" })

	write(extra + ", inject: [toy.store]}\n- {id: flaky, enabled: true}\n")
	submit("2")
	st = waitState(t, p, func(s teststate.State) bool {
		return s.Reload != nil && s.Reload.ID == 2 && s.Reload.Status != "queued" && s.Reload.Status != "running"
	})
	if st.Reload.Status != "rolled back" || st.Reload.Rollback == nil || st.Reload.Rollback.Error != "" ||
		st.Reload.Generation != 2 || st.Reload.Rollback.Generation != 3 {
		t.Fatalf("operation %+v", st.Reload)
	}
	waitState(t, p, func(s teststate.State) bool {
		for _, r := range s.Rows {
			if r.ID == "flaky" && r.Mount != "disabled" {
				return false // still mounted: the rollback is not done
			}
		}
		return rowState(s, "extra") == "ACTIVE" && s.Ready
	})
	if code := p.stop(); code != boot.ExitOK {
		t.Fatalf("exit %d; stderr:\n%s", code, p.errb.String())
	}
}
