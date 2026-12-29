// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// standingRule is why the cases of standing rule 2 skip under -short: make check and the
// CI step that names them run them without it, and fail when they skip.
const standingRule = "builds aiopsctl and the test binary and runs go test inside plugin check on every plugin; make check and the CI step plugin check and T3 boot run it"

// checkReport is the report that plugin check --json prints, as this package reads it:
// a package under cmd/ imports no operations definition (ADR-061 decision 28).
type checkStep struct {
	N             int
	Name, Outcome string
	Diagnostics   []struct {
		Text    string
		Warning bool
	}
}

type checkReport struct {
	Steps       []checkStep
	Attestation []byte
	NotRun      []int
	Manifest    json.RawMessage
}

// The outcomes of a step.
const (
	stepPass          = "pass"
	stepNotApplicable = "not applicable"
	stepNotRun        = "not run"
)

// runtimeSwitch is the switch of ADR-061 decision 62: where the environment sets it to
// "required", a step that plugin check reports not run, as step 7 of remote code on a
// host with no container runtime, fails the case, and the check runs it. The CI jobs
// that hold a container runtime set it; make check needs none, and without the switch
// the case passes such a step and prints it.
const runtimeSwitch = "AIOPS_PLUGIN_CHECK_RUNTIME"

// plugins returns, by slash path from the repository root, each directory under plugins/
// and examples/ that holds a plugin.yaml: the plugins that standing rule 2 holds to plugin
// check and to a T3 boot of their row (ADR-060 decision 32). A connector pack has no code: its rows
// are of other plugins, and test/connector holds it to plugin check, with the suites that a release
// embeds, and boots its rows in the connector scenario.
func plugins(t *testing.T, repo string) []string {
	t.Helper()
	var out []string
	for _, tree := range []string{"plugins", "examples"} {
		found, err := filepath.Glob(filepath.Join(repo, tree, "*", "plugin.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range found {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			m, err := boot.ReadManifest(f, data, boot.ManifestLenient)
			if err != nil {
				t.Fatal(err)
			}
			if len(m.Runtimes) > 0 {
				out = append(out, tree+"/"+filepath.Base(filepath.Dir(f)))
			}
		}
	}
	return out
}

// builtAiopsctl builds the aiopsctl of the repository with the flags of every binary into a
// temporary directory, and returns it with a throwaway home that trusts the manifest it
// embeds: a key made in the test signs it with the code of dist sign, and trust add and
// dist use write trust.yaml, the record and current (ADR-020 decision 13; ADR-060
// decision 28).
func builtAiopsctl(t *testing.T, repo string) (bin, home string) {
	t.Helper()
	bin = filepath.Join(t.TempDir(), "aiopsctl")
	cmd := exec.Command("go", slices.Concat([]string{"build", "-trimpath"}, plugingen.BuildFlags, []string{"-o", bin, "."})...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	signed, err := os.ReadFile(filepath.Join(repo, "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	home = t.TempDir()
	trusted.Write(t, home, signed)
	return bin, home
}

// Standing rule 2 (ADR-060 decisions 32 and 36; ADR-061 decision 23): the aiopsctl
// built in the repository, on a home that trusts it with a throwaway key, runs plugin
// check on every plugin under plugins/ and examples/, the five core plugins of S1
// included, and each passes every step that applies to it. An example is checked
// against the signed manifest of the test distribution, which serves the toy
// definitions; a plugin of plugins/ against the release this aiopsctl embeds. The echoer
// of examples/ is the filled-in echoer of step A2 of the exit (ADR-060 decision 30):
// steps 1 to 5 and 7 pass, step 4 reports no generated case that did not run and the
// attestation names none, steps 6 and 8 are not applicable, and
// the report that --json prints is kept, with the attestation it would sign. The remote
// Go echoer, examples/echoer-remote, passes steps 1 to 5 in the runtime remote, and step
// 7 packs its image on the container runtime of the host, so that the attestation names
// the runtime remote; on a host with none, step 7 is not run, which passes and is
// printed unless the switch of ADR-061 decision 62, runtimeSwitch, is "required"
// (ADR-063 decision 31; G3-D15). The remote Python stamper, examples/stamper-remote, is
// held the same way (G4-D23): its step 2 writes plugin.yaml through aiops-sdk manifest,
// step 4 starts `python -m example_stamper_remote` on the pinned interpreter, and step 7
// packs its image from the base image by digest and the wheels that the Makefile filled
// (G4-D24, G4-D25).
//
// The two ledgers of test/dist/plugins are checked too: the exit of S3 packs them as an
// author does, and pack refuses what check refuses (ADR-064 decisions 33 and 42).
func TestPluginCheckOnEveryPlugin(t *testing.T) {
	if testing.Short() {
		t.Skip(standingRule)
	}
	repo := abs(t, filepath.Join("..", ".."))
	bin, home := builtAiopsctl(t, repo)
	against := filepath.Join(repo, "test", "dist", "distribution.yaml")
	checkEach(t, append(plugins(t, repo), "test/dist/plugins/ledger", "test/dist/plugins/ledger-two"), func(t *testing.T, dir string) {
		checkOne(t, bin, home, repo, against, dir)
	})
}

func pluginCheckCommand(t testing.TB, bin, home, repo, against, dir string) *exec.Cmd {
	args := []string{"plugin", "check", "--json"}
	if !strings.HasPrefix(dir, "plugins/") {
		args = append(args, "--against", against)
	}
	cmd := exec.CommandContext(t.Context(), bin, args...)
	cmd.Dir = filepath.Join(repo, filepath.FromSlash(dir))
	cmd.Env = append(os.Environ(), "AIOPS_HOME="+home)
	if dir == "plugins/operations" {
		// The package can take more than ten minutes under -race. Leave five
		// minutes of the outer 20-minute bound for the other steps and T3.
		cmd.Env = append(cmd.Env, "GOFLAGS="+strings.TrimSpace(os.Getenv("GOFLAGS")+" -timeout=15m"))
	}
	return cmd
}

// Step 4 runs go test a second time, inside aiopsctl. Exercise the Go tool
// with the child's environment rather than timing a ten-minute test (§4 (as)).
func TestOperationsPluginCheckBoundsNestedRaceTests(t *testing.T) {
	t.Setenv("GOFLAGS", "-mod=readonly -tags=grpcnotrace")
	repo := abs(t, filepath.Join("..", ".."))
	for _, dir := range []string{"plugins/operations", "plugins/clock"} {
		check := pluginCheckCommand(t, "aiopsctl", t.TempDir(), repo, "", dir)
		probe := exec.CommandContext(t.Context(), "go", "test", "-n", "-count=1", "-race", "-skip", "^TestConformance$", "./...")
		probe.Dir, probe.Env = check.Dir, check.Env
		out, err := probe.CombinedOutput()
		if err != nil {
			t.Fatalf("go test -n in %s: %v: %s", dir, err, out)
		}
		want := "-test.timeout=10m0s"
		if dir == "plugins/operations" {
			want = "-test.timeout=15m0s"
		}
		if !slices.Contains(strings.Fields(string(out)), want) {
			t.Errorf("%s: step 4 did not pass %s to the race-built tests", dir, want)
		}
	}
}

// remoteExamples are the examples of remote code, each with the registry whose suite step 5 runs on
// it: the echoer and the stamper of S2b, and the notifier of S5 in Go and in Python, which listens
// on the gate notify/pre-send too, so that step 4 asks it (ADR-066 decisions 7 and 12), and the
// parser of S8b, whose suite reads the payloads of its fixtures. The harness of S8a reaches the model and
// the tools of the suite by its callbacks alone (ADR-051 decision 14).
var remoteExamples = map[string]string{"examples/echoer-remote": "echoers", "examples/stamper-remote": "stampers",
	"examples/notifier-remote": "notifiers", "examples/notifier-remote-python": "notifiers", "examples/signal-ingest-remote": "signals",
	"examples/harness-remote": "harnesses"}

// checkOne runs plugin check in the plugin directory dir and holds it to standing rule 2.
func checkOne(t testing.TB, bin, home, repo, against, dir string) {
	cmd := pluginCheckCommand(t, bin, home, repo, against, dir)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var rep checkReport
	if jerr := json.Unmarshal(out.Bytes(), &rep); err != nil || jerr != nil || len(rep.Steps) != 8 {
		t.Fatalf("aiopsctl plugin check in %s: %v, %v; report %s\nstderr:\n%s", dir, err, jerr, out.Bytes(), errOut.Bytes())
	}
	required := os.Getenv(runtimeSwitch) == "required"
	outcomes, failures := checkOutcomes(dir, rep, required)
	for _, f := range failures {
		t.Error(f)
	}
	if remoteExamples[dir] != "" {
		remoteOne(t, dir, outcomes, rep)
	}
	if len(rep.NotRun) > 0 {
		t.Logf("%s: step %v not run, and no attestation: %s is %q", dir, rep.NotRun, runtimeSwitch, os.Getenv(runtimeSwitch))
		if required || rep.Attestation != nil {
			t.Errorf("%s: step %v not run, with the attestation %s, under %s=%q", dir, rep.NotRun, rep.Attestation, runtimeSwitch, os.Getenv(runtimeSwitch))
		}
		return
	}
	st, err := boot.ReadAttestation(dir, rep.Attestation)
	if err != nil {
		t.Fatalf("%s: the attestation it would sign: %v", dir, err)
	}
	for example, registry := range remoteExamples {
		if dir == example && (!slices.Equal(st.Runtimes, []string{"remote"}) || st.Definitions[registry].Suite == nil) {
			t.Errorf("%s: the attestation names the runtimes %v and %s %+v; want the runtime remote and the suite of %s", dir, st.Runtimes, registry, st.Definitions[registry], registry)
		}
	}
	if dir != "examples/echoer" {
		return
	}
	for n, want := range map[int]string{1: stepPass, 2: stepPass, 3: stepPass, 4: stepPass, 5: stepPass, 6: stepNotApplicable, 7: stepPass, 8: stepNotApplicable} {
		if outcomes[n] != want {
			t.Errorf("step A2: step %d is %s, want %s", n, outcomes[n], want)
		}
	}
	var skipped []string
	for _, d := range rep.Steps[3].Diagnostics {
		if d.Warning && strings.HasSuffix(d.Text, "skipped and did not run") {
			skipped = append(skipped, strings.Fields(d.Text)[0])
		}
	}
	var pred struct{ Predicate struct{ NotRun []string } }
	if e := st.Definitions["echoers"]; e.Suite == nil || *e.Suite != 6 || !slices.Equal(e.Halves, []string{"obligations"}) ||
		json.Unmarshal(rep.Attestation, &pred) != nil || len(skipped) != 0 || len(pred.Predicate.NotRun) != 0 {
		t.Errorf("step A2: echoers %+v, the cases that step 4 reports as skipped %v and the attestation's notRun %v; want none", st.Definitions["echoers"], skipped, pred.Predicate.NotRun)
	}
	kept := filepath.Join(t.TempDir(), "check.json")
	var again checkReport
	if err := os.WriteFile(kept, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(kept); err != nil || json.Unmarshal(b, &again) != nil || !bytes.Equal(again.Attestation, rep.Attestation) {
		t.Errorf("step A2: the kept --json report does not read back: %v", err)
	}
}

// checkOutcomes holds the report of plugin check on dir to standing rule 2 and returns
// the outcome of each step by number and the failures. Every step is pass or not
// applicable, except that, unless required is set, step 7 of a plugin whose manifest
// lists the runtime remote may be not run and named in NotRun (ADR-061 decision 53).
func checkOutcomes(dir string, rep checkReport, required bool) (map[int]string, []string) {
	var manifest struct{ Runtimes []string }
	remote := json.Unmarshal(rep.Manifest, &manifest) == nil && slices.Contains(manifest.Runtimes, "remote")
	outcomes := map[int]string{}
	var failures []string
	for _, s := range rep.Steps {
		notRun := s.Outcome == stepNotRun && slices.Contains(rep.NotRun, s.N) && !required && s.N == 7 && remote
		if outcomes[s.N] = s.Outcome; s.Outcome != stepPass && s.Outcome != stepNotApplicable && !notRun {
			failures = append(failures, fmt.Sprintf("%s: step %d %s: %s", dir, s.N, s.Name, s.Outcome))
		}
	}
	return outcomes, failures
}

// A not-run step passes standing rule 2 only for step 7 of a plugin whose manifest
// lists remote, and only where the runtime switch is not required (ADR-061 decision 53).
func TestCheckOutcomesNotRun(t *testing.T) {
	steps := func(notRun int) []checkStep {
		var out []checkStep
		for n := 1; n <= 8; n++ {
			outcome := stepPass
			switch n {
			case 6, 8:
				outcome = stepNotApplicable
			case 7:
				outcome = stepPass
			}
			if n == notRun {
				outcome = stepNotRun
			}
			out = append(out, checkStep{N: n, Name: "step", Outcome: outcome})
		}
		return out
	}
	for _, c := range []struct {
		name     string
		dir      string
		manifest string
		notRun   int
		required bool
		fail     bool
	}{
		{"step 6 not run of an in-process plugin", "plugins/clock", `{"runtimes":["inproc"]}`, 6, false, true},
		{"step 7 not run of an in-process plugin", "plugins/clock", `{"runtimes":["inproc"]}`, 7, false, true},
		{"step 6 not run of a remote plugin", "examples/echoer-remote", `{"runtimes":["remote"]}`, 6, false, true},
		{"step 7 not run of a remote plugin", "examples/echoer-remote", `{"runtimes":["remote"]}`, 7, false, false},
		{"step 7 not run of a remote plugin with the switch required", "examples/echoer-remote", `{"runtimes":["remote"]}`, 7, true, true},
	} {
		rep := checkReport{Steps: steps(c.notRun), NotRun: []int{c.notRun}, Manifest: json.RawMessage(c.manifest)}
		outcomes, failures := checkOutcomes(c.dir, rep, c.required)
		if got := len(failures) > 0; got != c.fail {
			t.Errorf("%s: failures %v, want fail %v", c.name, failures, c.fail)
		}
		if outcomes[c.notRun] != stepNotRun {
			t.Errorf("%s: outcome of step %d is %s, want %s", c.name, c.notRun, outcomes[c.notRun], stepNotRun)
		}
	}
}

// stepOf returns the lines of the step named name of the job of ci.yml whose block job
// holds, and its index among the steps of the job; -1 where the job has no such step.
func stepOf(job []string, name string) (int, string) {
	n := -1
	for i, l := range job {
		if !strings.HasPrefix(l, "      - ") {
			continue
		}
		n++
		if strings.TrimSpace(l) != "- name: "+name {
			continue
		}
		end := i + 1
		for end < len(job) && !strings.HasPrefix(job[end], "      - ") {
			end++
		}
		return n, strings.Join(job[i:end], "\n")
	}
	return -1, ""
}

// The switch of ADR-061 decision 62 in CI: the job plugin-check holds the pinned container
// runtime, the step "Pinned container runtime", which runs make container-runtime and
// appends the environment that it writes to $GITHUB_ENV, before the step that runs make
// plugin-check, whose environment sets the switch to "required", so that step 7 of
// plugin check of remote code runs on every commit; and the plugin-check target of the
// Makefile names the switch and says that make check needs no container runtime.
func TestTheTestJobRequiresStep7(t *testing.T) {
	repo := abs(t, filepath.Join("..", ".."))
	ci, err := os.ReadFile(filepath.Join(repo, ".github", "workflows", "ci.yml"))
	mk, merr := os.ReadFile(filepath.Join(repo, "Makefile"))
	if err != nil || merr != nil {
		t.Fatal(err, merr)
	}
	_, rest, _ := strings.Cut(string(ci), "\n  plugin-check:\n")
	var job []string
	for _, l := range strings.Split(rest, "\n") {
		if len(l) > 2 && l[2] != ' ' && strings.HasPrefix(l, "  ") {
			break
		}
		job = append(job, l)
	}
	i, pinned := stepOf(job, "Pinned container runtime")
	j, check := stepOf(job, "plugin check and T3 boot of every plugin")
	if i < 0 || j < 0 || i > j || !strings.Contains(pinned, "make container-runtime") || !strings.Contains(pinned, `>> "$GITHUB_ENV"`) {
		t.Errorf("the job plugin-check runs the pinned runtime at step %d and plugin check at step %d; want the runtime first, its environment in $GITHUB_ENV:\n%s", i, j, pinned)
	}
	if !strings.Contains(check, runtimeSwitch+": required") || !strings.Contains(check, "run: make plugin-check") {
		t.Errorf("the step of plugin check sets no %s: required:\n%s", runtimeSwitch, check)
	}
	_, target, _ := strings.Cut(string(mk), "# `make plugin-check` is standing rule 2")
	target, _, _ = strings.Cut(target, ".PHONY: plugin-check")
	if !strings.Contains(target, runtimeSwitch) || !strings.Contains(target, "needs no container runtime") {
		t.Errorf("the comment of the plugin-check target names no %s, or no make check that needs no container runtime:\n%s", runtimeSwitch, target)
	}
}

// remoteOne holds the report of plugin check on the remote Go echoer: steps 1 to 5
// pass, the suite of echoers in the runtime remote among them, steps 6 and 8 do not
// apply, and step 7 passes or, on a host with no container runtime, is not run.
func remoteOne(t testing.TB, dir string, outcomes map[int]string, rep checkReport) {
	for n, want := range map[int]string{1: stepPass, 2: stepPass, 3: stepPass, 4: stepPass, 5: stepPass, 6: stepNotApplicable, 8: stepNotApplicable} {
		if outcomes[n] != want {
			t.Errorf("%s: step %d is %s, want %s", dir, n, outcomes[n], want)
		}
	}
	if o := outcomes[7]; o != stepPass && (o != stepNotRun || !slices.Equal(rep.NotRun, []int{7})) {
		t.Errorf("%s: step 7 is %s, NotRun %v; want pass, or not run and named", dir, o, rep.NotRun)
	}
}

// checkEach runs check on each plugin directory of dirs, each as a subtest of its own, more at once
// than there are processors, since a check waits for a third of its time, and the two that take
// minutes first, so that none of them is left for the end. No check writes the tree of the
// repository: step 7 of every other check zips the module of the repository.
func checkEach(t *testing.T, dirs []string, check func(t *testing.T, dir string)) {
	long := []string{"plugins/operations", "plugins/jobs-queue"}
	rest := make(chan string, len(dirs))
	for _, first := range []bool{true, false} {
		for _, dir := range dirs {
			if slices.Contains(long, dir) == first {
				rest <- dir
			}
		}
	}
	close(rest)
	var all sync.WaitGroup
	for range runtime.GOMAXPROCS(0) * 3 / 2 {
		all.Go(func() {
			for dir := range rest {
				t.Run(dir, func(t *testing.T) { check(t, dir) })
			}
		})
	}
	all.Wait()
}

// The T3 boot of each plugin's row (ADR-060 decisions 32 and 36; 07-c4-plugin-sdk.md
// T3): the test binary, which links every plugin of plugins/ and examples/, boots on a
// home that trusts its manifest with a composition that holds a row of each plugin that
// a server runs, and every row is ACTIVE in the state that test-state writes; the built
// aiopsctl boots the cli profile, and aiopsctl help exits 0 and lists every command of
// each command row, which needs every row of aiops-cli ACTIVE, the cli row and the
// operations row among them (ADR-061 decision 31). Every plugin under plugins/ and
// examples/ is a row of one of the two. The proxy plugin, which has no row of its own,
// is the proxy row of a locked remote test plugin that the harness installs into the
// throwaway home, with its instance started as the test's own process (ADR-063 decision
// 31, its note of 2026-12-05); so is the remote example, examples/echoer-remote, whose
// row is its own. Both are written through the code of install (test/trusted.RemoteRow;
// ADR-020 decision 32).
func TestBootOfEachPluginsRow(t *testing.T) {
	if testing.Short() {
		t.Skip(standingRule)
	}
	repo := abs(t, filepath.Join("..", ".."))
	server := map[string]string{"plugins/clock": "clock", "plugins/config-refs": "refs", "plugins/readiness": "readiness",
		"plugins/reload": "reload", "plugins/reload-watch-files": "reload-watch-files", "plugins/tools-mcp-facade": "tools-mcp-facade", "plugins/restart-policy": "restart-policy",
		"plugins/sidecars-static": "sidecars-static", "plugins/identity-site-operator": "identity-site-operator", "plugins/remote": "echo:e1", "examples/dispatch": "dispatch", "examples/echoer": "echoer",
		"examples/stamper": "stamper", "examples/caller": "caller", "examples/scoped": "scoped", "examples/echoer-remote": "echoer-remote:echoer-remote",
		"examples/stamper-remote": "stamper-remote:stamper-remote", "examples/notifier-remote": "notifier-remote:notifier-remote", "examples/notifier-remote-python": "notifier-remote-python:notifier-remote-python", "examples/signal-ingest-remote": "signal-ingest-remote:signal-ingest-remote", "examples/harness-remote": "harness-remote:harness-remote",
		"plugins/sql-postgres": "sql-postgres", "plugins/sql-platform": "sql-platform",
		"plugins/durable": "durable", "plugins/kv-postgres": "kv-postgres", "plugins/limiter": "limiter", "plugins/telemetry": "telemetry", "plugins/plugin-inventory": "plugin-inventory", "plugins/plugin-index": "plugin-index", "plugins/plugin-manager": "plugin-manager", "plugins/telemetry-otlp": "telemetry-otlp", "plugins/log-export": "log-export", "plugins/kek-local-file": "kek-local-file", "plugins/secrets": "secrets", "plugins/blob-s3": "blob-s3", "plugins/jobs-queue": "jobs-queue", "plugins/http-server": "http-server", "plugins/dialer-guarded": "dialer-guarded", "plugins/events-outbox": "events-outbox", "plugins/tenant-handle": "tenant-handle", "plugins/identity": "identity", "plugins/identity-oidc": "identity-oidc", "plugins/identity-service-token": "identity-service-token", "plugins/fleet": "fleet", "plugins/fleet-agentapi": "fleet-agentapi", "plugins/fleet-sweeper": "fleet-sweeper", "plugins/fleet-composer": "fleet-composer", "plugins/metrics-query-http": "metrics-query-http", "plugins/logs-query-http": "logs-query-http",
		"plugins/fleet-template-ebpf-profiles": "fleet-template-ebpf-profiles", "plugins/fleet-template-ebpf-traces": "fleet-template-ebpf-traces", "plugins/fleet-template-host-logs": "fleet-template-host-logs", "plugins/fleet-template-host-metrics": "fleet-template-host-metrics", "plugins/fleet-template-otlp-receiver": "fleet-template-otlp-receiver", "plugins/fleet-template-self-monitoring": "fleet-template-self-monitoring",
		"plugins/llm-gateway": "llm-gateway", "plugins/llm-provider-openai-compatible": "llm-provider-openai-compatible", "plugins/llm-provider-replay": "llm-provider-replay", "plugins/pii-pseudonym": "pii-pseudonym", "plugins/audit-chain": "audit-chain", "plugins/auth": "auth", "plugins/auth-endpoints": "auth-endpoints", "plugins/auth-keys": "auth-keys", "plugins/approval": "approval", "plugins/change-hub": "change-hub", "plugins/credential-lease": "credential-lease", "plugins/approval-surface-api": "approval-surface-api", "plugins/remediation": "remediation", "plugins/verify-readback": "verify-readback", "plugins/gateway-renderer": "gateway-renderer", "plugins/stack-provisioning": "stack-provisioning", "plugins/tenant-lifecycle": "tenant-lifecycle", "plugins/update-check": "update-check", "plugins/web": "web", "plugins/tenant-directory": "tenant-directory", "plugins/tenant-trees": "tenant-trees", "plugins/admin-api": "admin-api",
		"plugins/notifier-webhook": "notifier-webhook", "plugins/notifier-email": "notifier-email", "plugins/notifications": "notifications", "plugins/signal-core": "signal-core", "plugins/signal-ingest-alert-webhook": "signal-ingest-alert-webhook", "plugins/signal-ingest-generic-json": "signal-ingest-generic-json", "plugins/signal-ingest-gitops-webhook": "signal-ingest-gitops-webhook", "plugins/signal-ingest-policyreport": "signal-ingest-policyreport", "plugins/correlate": "correlate", "plugins/storm-mode": "storm-mode", "plugins/compliance": "compliance", "plugins/chat": "chat", "plugins/chat-surface-slack": "chat-surface-slack", "plugins/chat-commands-slack": "chat-commands-slack", "plugins/identity-link-slack": "identity-link-slack", "plugins/approval-surface-slack": "approval-surface-slack", "plugins/notifier-slack": "notifier-slack", "plugins/tools": "tools", "plugins/agent-runs": "agent-runs", "plugins/ask-api": "ask-api", "plugins/casefile": "casefile", "plugins/router": "router", "plugins/annotator": "annotator", "plugins/tool-kubernetes-read": "tool-kubernetes-read", "plugins/lease-kubernetes": "lease-kubernetes", "plugins/remediation-executor-kubernetes": "remediation-executor-kubernetes", "plugins/verify-alert-cleared": "verify-alert-cleared",
		"plugins/tool-metrics-query": "tool-metrics-query", "plugins/tool-logs-query": "tool-logs-query", "plugins/tool-traces-query": "tool-traces-query", "plugins/tool-mcp": "tool-mcp", "plugins/harness-native": "harness-native", "plugins/loop-budget": "loop-budget", "plugins/loop-compaction": "loop-compaction", "plugins/loop-repeat-guard": "loop-repeat-guard", "plugins/loop-tool-failures": "loop-tool-failures", "plugins/paging": "paging", "plugins/content": "content", "plugins/tool-change-lookup": "tool-change-lookup", "plugins/tool-oncall-who": "tool-oncall-who", "plugins/tool-runbook-fetch": "tool-runbook-fetch", "plugins/context-pack": "context-pack", "plugins/rca-contract": "rca-contract"}
	cli := []string{"plugins/cli", "plugins/operations", "plugins/command-agent", "plugins/command-ask", "plugins/command-cluster", "plugins/command-audit", "plugins/command-dist", "plugins/command-findings", "plugins/command-fleet", "plugins/command-incident", "plugins/command-index", "plugins/command-key", "plugins/command-platform-health", "plugins/command-signals", "plugins/command-plugin",
		"plugins/command-profile", "plugins/command-slack", "plugins/command-trust", "plugins/command-dead-man", "plugins/command-eval", "plugins/command-change", "plugins/command-lease", "plugins/command-login"}
	// A row of tenant scope has no fiber in the process, and the saga of this site, whose gateway is away, ends
	// with no tenant. TestSmokeOfTheExternalOncallProviderOnDSN has its copies in two trees.
	// TestTheExternalHarnessOnTheBinary has that of the external harness.
	scoped := map[string]string{"plugins/on-call-provider-external": "on-call-provider-external", "plugins/harness-external": "harness-external"}
	held := []string{"plugins/command-harness"} // the aiopsctl of the test distribution alone has it, until the release ships its bundle
	for _, dir := range plugins(t, repo) {
		if server[dir] == "" && scoped[dir] == "" && !slices.Contains(cli, dir) && !slices.Contains(held, dir) {
			t.Errorf("%s has no row in either T3 boot of this case", dir)
		}
	}
	enable := filepath.Join(t.TempDir(), "enable.yml")
	if err := os.WriteFile(enable, []byte("- {id: echo:e1, enabled: true}\n- {id: echoer-remote:echoer-remote, enabled: true}\n"+
		"- {id: stamper-remote:stamper-remote, enabled: true}\n- {id: notifier-remote:notifier-remote, enabled: true}\n- {id: notifier-remote-python:notifier-remote-python, enabled: true}\n- {id: signal-ingest-remote:signal-ingest-remote, enabled: true}\n- {id: harness-remote:harness-remote, enabled: true}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	db, refs := storeRefs(t)
	p, err := harness.Start(t, harness.Binary(t), harness.Options{Profile: "t3", Context: t.Context(), Limits: harness.ReleaseLimits, Patches: []string{enable}, RefsDir: refs, Install: func(home string) error {
		bundle := []byte("- insert:\n    - {id: e1, plugin: aiops-test/echo, roles: [api], enabled: false, config: {note: t3}}\n")
		defs := `{"echoers": {"version": "0.2", "suite": 6}}`
		if _, err := harness.Remote(t, home, "t3", "echo", bundle, defs); err != nil {
			return err
		}
		if err := harness.RemoteExample(t, home, "t3", filepath.Join(repo, "examples", "echoer-remote"), defs); err != nil {
			return err
		}
		// The remote Python example's row is its own, started as the pinned interpreter
		// runs the module of its entrypoint (G4-D23).
		pybundle, err := os.ReadFile(filepath.Join(repo, "examples", "stamper-remote", "bundle.yaml"))
		if err != nil {
			return err
		}
		pydirs := `{"stampers": {"version": "0.2", "suite": 6}}`
		if err := harness.PythonRemote(t, home, "t3", filepath.Join(repo, "examples", "stamper-remote"), pydirs, pybundle); err != nil {
			return err
		}
		notified := `{"notifiers": {"version": "0.1", "suite": 1}}`
		if err := harness.RemoteExample(t, home, "t3", filepath.Join(repo, "examples", "notifier-remote"), notified); err != nil {
			return err
		}
		if err := harness.RemoteExample(t, home, "t3", filepath.Join(repo, "examples", "signal-ingest-remote"), `{"signals": {"version": "0.1", "suite": 1}}`); err != nil {
			return err
		}
		if err := harness.RemoteExample(t, home, "t3", filepath.Join(repo, "examples", "harness-remote"), `{"harnesses": {"version": "0.1", "suite": 1}, "llm": {"version": "0.1"}, "tools": {"version": "0.1"}}`); err != nil {
			return err
		}
		pynotifier, err := os.ReadFile(filepath.Join(repo, "examples", "notifier-remote-python", "bundle.yaml"))
		if err != nil {
			return err
		}
		if err := harness.PythonRemote(t, home, "t3", filepath.Join(repo, "examples", "notifier-remote-python"), notified, pynotifier); err != nil {
			return err
		}
		return writeFiles(home, map[string]string{
			"profiles/t3/profile.yaml": "bundles: [smoke, t3, aiops-test/echo, example/echoer-remote, example/stamper-remote, example/notifier-remote, example/notifier-remote-python, example/signal-ingest-remote, example/harness-remote]\n",
			"bundles/t3/bundle.yaml": "- insert:\n    - {id: identity-site-operator, plugin: aiops/identity-site-operator, roles: [api]}\n" +
				"    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api]}\n    - {id: echoer, plugin: aiops/example-echoer, roles: [api]}\n" +
				"    - {id: stamper, plugin: aiops/example-stamper, roles: [api]}\n    - {id: caller, plugin: aiops/example-caller, roles: [api]}\n" +
				"    - {id: scoped, plugin: aiops/example-scoped, roles: [api]}\n" +
				"    - {id: sidecars-static, plugin: aiops/sidecars-static, roles: [api]}\n" +
				"    - {id: tenant-handle, plugin: aiops/tenant-handle, roles: [api, worker]}\n" +
				"    - {id: identity, plugin: aiops/identity, roles: [api]}\n    - {id: identity-service-token, plugin: aiops/identity-service-token, roles: [api]}\n" +
				fmt.Sprintf("    - {id: sql-postgres, plugin: aiops/sql-postgres, roles: [api, worker], config: {dsn: \"${file:sql-runtime-dsn}\", rolePrefix: %q}}\n", db.RolePrefix) +
				fmt.Sprintf("    - {id: sql-platform, plugin: aiops/sql-platform, roles: [worker], config: {platformDsn: \"${file:sql-platform-dsn}\", migrationDsn: \"${file:sql-migration-dsn}\", roleAdminDsn: \"${file:sql-role-admin-dsn}\", rolePrefix: %q}}\n", db.RolePrefix) +
				fmt.Sprintf("    - {id: durable, plugin: aiops/durable, roles: [worker], config: {rolePrefix: %q}}\n", db.RolePrefix) +
				"    - {id: kv-postgres, plugin: aiops/kv-postgres, roles: [worker]}\n" +
				"    - {id: limiter, plugin: aiops/limiter, roles: [worker]}\n" +
				"    - {id: telemetry, plugin: aiops/telemetry, roles: [api]}\n" +
				"    - {id: plugin-inventory, plugin: aiops/plugin-inventory, roles: [api]}\n" +
				"    - {id: operations, plugin: aiops/operations, roles: [api]}\n    - {id: plugin-index, plugin: aiops/plugin-index, roles: [api]}\n    - {id: plugin-manager, plugin: aiops/plugin-manager, roles: [worker]}\n" +
				"    - {id: log-export, plugin: aiops/log-export, roles: [api]}\n    - {id: reload-watch-files, plugin: aiops/reload-watch-files, roles: [api]}\n" +
				"    - {id: telemetry-otlp, plugin: aiops/telemetry-otlp, roles: [api], config: {logs: {endpoint: \"http://127.0.0.1:1/v1/logs\"}}}\n" +
				"    - {id: kek-local-file, plugin: aiops/kek-local-file, roles: [worker], config: {key: \"${file:kek-key}\"}}\n" +
				"    - {id: secrets, plugin: aiops/secrets, roles: [worker]}\n" +
				"    - {id: pii-pseudonym, plugin: aiops/pii-pseudonym, roles: [worker]}\n" +
				"    - {id: notifications, plugin: aiops/notifications, roles: [worker]}\n" +
				"    - {id: tools, plugin: aiops/tools, roles: [worker]}\n" +
				"    - {id: tool-kubernetes-read, plugin: aiops/tool-kubernetes-read, roles: [worker], config: {pillars: [incident]}}\n" +
				"    - {id: content, plugin: aiops/content, roles: [worker]}\n    - {id: tool-change-lookup, plugin: aiops/tool-change-lookup, roles: [worker]}\n" +
				"    - {id: tool-runbook-fetch, plugin: aiops/tool-runbook-fetch, roles: [worker]}\n    - {id: tool-oncall-who, plugin: aiops/tool-oncall-who, roles: [worker]}\n" +
				"    - {id: tool-mcp, plugin: aiops/tool-mcp, roles: [worker], config: {endpoint: \"http://127.0.0.1:1/mcp\", allow: [query], effects: read, toolListDigest: \"sha256:" + strings.Repeat("0", 64) + "\"}}\n" +
				"    - {id: agent-runs, plugin: aiops/agent-runs, roles: [api, worker]}\n" +
				"    - {id: ask-api, plugin: aiops/ask-api, roles: [api]}\n" +
				"    - {id: harness-native, plugin: aiops/harness-native, roles: [worker]}\n" +
				"    - {id: loop-budget, plugin: aiops/loop-budget, roles: [worker]}\n" +
				"    - {id: loop-compaction, plugin: aiops/loop-compaction, roles: [worker]}\n" +
				"    - {id: loop-repeat-guard, plugin: aiops/loop-repeat-guard, roles: [worker]}\n" +
				"    - {id: loop-tool-failures, plugin: aiops/loop-tool-failures, roles: [worker]}\n" +
				"    - {id: tools-probe, plugin: aiops-test/tools-probe, roles: [worker], config: {pillars: [incident]}}\n" +
				"    - {id: notifier-webhook, plugin: aiops/notifier-webhook, roles: [worker], config: {receives: [incidents, approvals, digests, pages]}}\n" +
				"    - {id: notifier-email, plugin: aiops/notifier-email, roles: [worker], config: {host: \"mail.example.com\", from: \"aiops@example.com\", receives: [incidents, approvals, digests, pages]}}\n" +
				"    - {id: signal-core, plugin: aiops/signal-core, roles: [worker]}\n" +
				"    - {id: signal-ingest-alert-webhook, plugin: aiops/signal-ingest-alert-webhook, roles: [worker]}\n" +
				"    - {id: signal-ingest-generic-json, plugin: aiops/signal-ingest-generic-json, roles: [worker]}\n" +
				"    - {id: signal-ingest-gitops-webhook, plugin: aiops/signal-ingest-gitops-webhook, roles: [worker]}\n" +
				"    - {id: signal-ingest-policyreport, plugin: aiops/signal-ingest-policyreport, roles: [worker]}\n" +
				"    - {id: casefile, plugin: aiops/casefile, roles: [api, worker]}\n    - {id: router, plugin: aiops/router, roles: [worker]}\n    - {id: annotator, plugin: aiops/annotator, roles: [worker], config: {url: \"http://localhost:3000\"}}\n    - {id: paging, plugin: aiops/paging, roles: [api, worker]}\n    - {id: pages-probe, plugin: aiops-test/pages-probe, roles: [worker]}\n    - {id: on-call-provider-external, plugin: aiops/on-call-provider-external, roles: [worker], config: {endpoint: \"http://127.0.0.1:1\"}}\n    - {id: correlate, plugin: aiops/correlate, roles: [worker]}\n    - {id: storm-mode, plugin: aiops/storm-mode, roles: [worker]}\n" +
				"    - {id: context-pack, plugin: aiops/context-pack, roles: [worker]}\n    - {id: rca-contract, plugin: aiops/rca-contract, roles: [worker]}\n" +
				"    - {id: compliance, plugin: aiops/compliance, roles: [worker]}\n    - {id: chat, plugin: aiops/chat, roles: [worker]}\n" +
				"    - {id: chat-surface-slack, plugin: aiops/chat-surface-slack, roles: [worker], config: {appToken: xapp-synthetic, botToken: xoxb-synthetic, url: \"http://127.0.0.1:1\"}}\n" +
				"    - {id: chat-commands-slack, plugin: aiops/chat-commands-slack, roles: [worker]}\n    - {id: identity-link-slack, plugin: aiops/identity-link-slack, roles: [worker]}\n" +
				"    - {id: approval-surface-slack, plugin: aiops/approval-surface-slack, roles: [worker]}\n    - {id: notifier-slack, plugin: aiops/notifier-slack, roles: [worker], config: {receives: [incidents]}}\n" +
				"    - {id: blob-s3, plugin: aiops/blob-s3, roles: [worker], config: {endpoint: \"${file:s3-endpoint}\", bucket: \"${file:s3-bucket}\", accessKey: \"${file:s3-access-key}\", secretKey: \"${file:s3-secret-key}\"}}\n" +
				"    - {id: jobs-queue, plugin: aiops/jobs-queue, roles: [worker]}\n" +
				"    - {id: tenant-lifecycle, plugin: aiops/tenant-lifecycle, roles: [worker], config: {tenants: [default]}}\n" +
				"    - {id: update-check, plugin: aiops/update-check, roles: [worker]}\n" +
				"    - {id: web, plugin: aiops/web, roles: [api], config: {publicURL: \"https://aiops.example.com\", issuer: \"https://idp.example.com\", clientID: aiops, clientSecret: synthetic}}\n" +
				"    - {id: tenant-directory, plugin: aiops/tenant-directory, roles: [worker]}\n" +
				"    - {id: tenant-trees, plugin: aiops/tenant-trees, roles: [worker]}\n" +
				"    - {id: admin-api, plugin: aiops/admin-api, roles: [worker]}\n" +
				"    - {id: http-server, plugin: aiops/http-server, roles: [api], config: {listen: {public: \"127.0.0.1:0\", internal: \"127.0.0.1:0\", edge: \"127.0.0.1:0\"}}}\n" +
				"    - {id: dialer-guarded, plugin: aiops/dialer-guarded, roles: [worker]}\n" +
				"    - {id: identity-oidc, plugin: aiops/identity-oidc, roles: [worker], config: {issuer: \"https://idp.example.com\", audience: aiops, tenant: default}}\n" +
				"    - {id: events-outbox, plugin: aiops/events-outbox, roles: [worker]}\n" +
				"    - {id: audit-chain, plugin: aiops/audit-chain, roles: [worker]}\n" +
				"    - {id: auth, plugin: aiops/auth, roles: [worker]}\n" +
				"    - {id: auth-endpoints, plugin: aiops/auth-endpoints, roles: [api], config: {edgeUrl: \"https://edge.example.com\"}}\n" +
				"    - {id: auth-keys, plugin: aiops/auth-keys, roles: [worker]}\n" +
				"    - {id: approval, plugin: aiops/approval, roles: [worker], config: {tiers: {\"0\": {approvers: 1}, \"1\": {approvers: 1}, \"2\": {approvers: 1}, \"3\": {approvers: 2}}}}\n" +
				"    - {id: change-hub, plugin: aiops/change-hub, roles: [worker]}\n" +
				"    - {id: credential-lease, plugin: aiops/credential-lease, roles: [worker]}\n" +
				"    - {id: lease-static, plugin: aiops-test/lease-static, roles: [worker]}\n" +
				"    - {id: approval-surface-api, plugin: aiops/approval-surface-api, roles: [api]}\n" +
				"    - {id: remediation, plugin: aiops/remediation, roles: [worker]}\n" +
				"    - {id: verify-readback, plugin: aiops/verify-readback, roles: [worker]}\n" +
				"    - {id: verify-alert-cleared, plugin: aiops/verify-alert-cleared, roles: [worker]}\n" +
				"    - {id: lease-kubernetes, plugin: aiops/lease-kubernetes, roles: [worker]}\n" +
				"    - {id: remediation-executor-kubernetes, plugin: aiops/remediation-executor-kubernetes, roles: [worker]}\n" +
				"    - {id: executor-noop, plugin: aiops-test/executor-noop, roles: [worker]}\n" +
				"    - {id: gateway-renderer, plugin: aiops/gateway-renderer, roles: [worker]}\n" +
				"    - {id: stack-provisioning, plugin: aiops/stack-provisioning, roles: [worker], config: {gateway: \"https://127.0.0.1:1\"}}\n" +
				"    - {id: metrics-query-http, plugin: aiops/metrics-query-http, roles: [worker], config: {endpoint: \"http://127.0.0.1:9090\"}}\n" +
				"    - {id: logs-query-http, plugin: aiops/logs-query-http, roles: [worker], config: {endpoint: \"http://127.0.0.1:3100\"}}\n" +
				"    - {id: tool-metrics-query, plugin: aiops/tool-metrics-query, roles: [worker]}\n" +
				"    - {id: tool-logs-query, plugin: aiops/tool-logs-query, roles: [worker]}\n" +
				"    - {id: tool-traces-query, plugin: aiops/tool-traces-query, roles: [worker], config: {endpoint: \"http://127.0.0.1:3200\"}}\n" +
				"    - {id: fleet, plugin: aiops/fleet, roles: [api]}\n" +
				"    - {id: fleet-agentapi, plugin: aiops/fleet-agentapi, roles: [api]}\n" +
				"    - {id: fleet-sweeper, plugin: aiops/fleet-sweeper, roles: [worker]}\n" +
				"    - {id: fleet-composer, plugin: aiops/fleet-composer, roles: [api]}\n" +
				"    - {id: fleet-template-ebpf-profiles, plugin: aiops/fleet-template-ebpf-profiles, roles: [api]}\n" +
				"    - {id: fleet-template-ebpf-traces, plugin: aiops/fleet-template-ebpf-traces, roles: [api]}\n" +
				"    - {id: fleet-template-host-logs, plugin: aiops/fleet-template-host-logs, roles: [api]}\n" +
				"    - {id: fleet-template-host-metrics, plugin: aiops/fleet-template-host-metrics, roles: [api]}\n" +
				"    - {id: fleet-template-otlp-receiver, plugin: aiops/fleet-template-otlp-receiver, roles: [api]}\n" +
				"    - {id: fleet-template-self-monitoring, plugin: aiops/fleet-template-self-monitoring, roles: [api]}\n" +
				"    - {id: llm-gateway, plugin: aiops/llm-gateway, roles: [worker], config: {surface: {enabled: true}, models: [{alias: default, provider: replay, model: suite, price: {inputPerMillion: \"0\", cachedInputPerMillion: \"0\", outputPerMillion: \"0\"}, contextTokens: 8192, outputTokens: 1024}]}}\n" +
				"    - {id: llm-probe, plugin: aiops-test/llm-probe, roles: [worker]}\n" +
				"    - {id: tools-mcp-facade, plugin: aiops/tools-mcp-facade, roles: [api]}\n    - {id: harness-external, plugin: aiops/harness-external, roles: [worker]}\n" +
				"    - {id: llm-provider-openai-compatible, plugin: aiops/llm-provider-openai-compatible, roles: [worker], config: {baseURL: \"http://localhost:8000/v1\"}}\n" +
				fmt.Sprintf("    - {id: llm-provider-replay, plugin: aiops/llm-provider-replay, roles: [worker], config: {cassettes: [%q]}}\n", filepath.Join(repo, "plugins", "llm-provider-replay", "testdata", "transcript.cassette.jsonl")) +
				// An executor makes the way of a write required, and so what that needs, which a release requires anyway.
				"- {id: approval, required: true}\n- {id: sql-postgres, required: true}\n- {id: tenant-handle, required: true}\n- {id: kv-postgres, required: true}\n- {id: jobs-queue, required: true}\n" +
				"- {id: events-outbox, required: true}\n- {id: audit-chain, required: true}\n- {id: tenant-directory, required: true}\n- {id: identity, required: true}\n- {id: secrets, required: true}\n- {id: kek-local-file, required: true}\n",
		})
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Stop(10 * time.Second); _ = os.RemoveAll(p.Home) })
	s, ok := p.Until(time.Minute, func(s harness.Snapshot) bool {
		for _, row := range server {
			if s.RowState(row) != "ACTIVE" {
				return false
			}
		}
		for _, id := range scoped {
			if r, _ := s.Row(id); r.Mount != "scoped" {
				return false
			}
		}
		return s.Running()
	})
	if !ok {
		t.Errorf("aiops-test did not run t3 with a row of each plugin ACTIVE: %+v\n%s", s.State.Rows, p.Output())
	}

	lists := func(help *exec.Cmd, dirs []string) {
		t.Helper()
		out, err := help.Output()
		if err != nil {
			t.Fatalf("aiopsctl help: %v\n%s", err, out)
		}
		for _, dir := range dirs {
			var paths []struct{ Path string }
			if b, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(dir), "fixtures", "commands", "paths.json")); err == nil {
				if err := json.Unmarshal(b, &paths); err != nil {
					t.Fatal(err)
				}
			}
			for _, c := range paths {
				if !strings.Contains(string(out), c.Path) {
					t.Errorf("aiopsctl help does not list %s of %s:\n%s", c.Path, dir, out)
				}
			}
		}
	}
	bin, home := builtAiopsctl(t, repo)
	// The companion bundles of command rows, which an operator appends (ADR-061 decision 40).
	if err := writeFiles(home, map[string]string{"profiles/cli/profile.yaml": "bundles: [aiops-core, aiops-cli, aiops-stack-cli, aiops-chatops-slack-cli]\n"}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bin, "help")
	cmd.Env = append(os.Environ(), "AIOPS_HOME="+home)
	lists(cmd, cli)

	home = filepath.Join(t.TempDir(), "home")
	trusted.Write(t, home, testdist.Signed)
	bundle, err := fs.ReadFile(dist.Withheld(), "bundles/aiops-harness-external-cli/bundle.yaml")
	if err == nil {
		err = writeFiles(home, map[string]string{"profiles/cli/profile.yaml": "bundles: [aiops-core, aiops-cli, held]\n", "bundles/held/bundle.yaml": string(bundle)})
	}
	if err != nil {
		t.Fatal(err)
	}
	lists(ctl(t, map[string]string{"AIOPS_HOME": home, "PWD": home}, "help"), held)
}

// TestPythonHome writes the throwaway home that the Python job reads a manifest through
// (G4-D38, its note of 2026-12-11 at ADR-048 decision 27): the directory AIOPS_TEST_HOME
// names, which `make python` exports as AIOPS_HOME for the tests that run aiopsctl from
// outside Go. It is the home of standing rule 2, which builtAiopsctl makes too: a key
// made in the process signs the repository's distribution manifest, `trust add` makes it
// a distribution root and `dist use` records it, so an aiopsctl built in the repository
// boots on that home (ADR-020 decision 13; ADR-060 decision 28). With no variable the
// case skips, so make check needs no interpreter and writes nothing.
func TestPythonHome(t *testing.T) {
	target := os.Getenv("AIOPS_TEST_HOME")
	if target == "" {
		t.Skip("AIOPS_TEST_HOME names the home that make python hands the Python job (G4-D38)")
	}
	repo := abs(t, filepath.Join("..", ".."))
	signed, err := os.ReadFile(filepath.Join(repo, "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(target); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	trusted.Write(t, target, signed)
}

// storeRefs provisions one database per process and writes the files of a deployment, those
// of smokeboot.Refs. config-refs passes file bytes through unchanged.
func storeRefs(t *testing.T) (*sqlfake.Bundle, string) {
	t.Helper()
	db := sqlfake.New(t)
	if err := smokeboot.ApplyBootstrap(t.Context(), db.DSN, db.RolePrefix); err != nil {
		t.Fatalf("bootstrap the throwaway database roles: %v", err)
	}
	s3 := os.Getenv("AIOPS_TEST_S3")
	if s3 == "" {
		t.Fatal("AIOPS_TEST_S3 is unset: the row blob-s3 names the object test store; make test-stores starts one and names it")
	}
	files, err := smokeboot.Refs(db.DSN, db.RolePrefix, s3)
	if err != nil {
		t.Fatal(err)
	}
	refs := t.TempDir()
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(refs, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return db, refs
}
