// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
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
// check and to a T3 boot of their row (ADR-060 decision 32).
func plugins(t *testing.T, repo string) []string {
	t.Helper()
	var out []string
	for _, tree := range []string{"plugins", "examples"} {
		found, err := filepath.Glob(filepath.Join(repo, tree, "*", "plugin.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range found {
			out = append(out, tree+"/"+filepath.Base(filepath.Dir(f)))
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
// steps 1 to 5 and 7 pass, step 4 reports the generated two-tenant case that did not
// run, which the attestation names (question Q7), steps 6 and 8 are not applicable, and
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
func TestPluginCheckOnEveryPlugin(t *testing.T) {
	if testing.Short() {
		t.Skip(standingRule)
	}
	repo := abs(t, filepath.Join("..", ".."))
	bin, home := builtAiopsctl(t, repo)
	against := filepath.Join(repo, "test", "dist", "distribution.yaml")
	checkEach(t, plugins(t, repo), func(t *testing.T, dir string) {
		checkOne(t, bin, home, repo, against, dir)
	})
}

func pluginCheckCommand(t testing.TB, bin, home, repo, against, dir string) *exec.Cmd {
	args := []string{"plugin", "check", "--json"}
	if strings.HasPrefix(dir, "examples/") {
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
	if dir == "examples/echoer-remote" || dir == "examples/stamper-remote" {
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
	for example, registry := range map[string]string{"examples/echoer-remote": "echoers", "examples/stamper-remote": "stampers"} {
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
	var q7 []string
	for _, d := range rep.Steps[3].Diagnostics {
		if d.Warning && strings.HasSuffix(d.Text, "skipped and did not run") {
			q7 = append(q7, strings.Fields(d.Text)[0])
		}
	}
	var pred struct{ Predicate struct{ NotRun []string } }
	if e := st.Definitions["echoers"]; e.Suite == nil || *e.Suite != 5 || !slices.Equal(e.Halves, []string{"obligations"}) ||
		json.Unmarshal(rep.Attestation, &pred) != nil || !slices.Contains(q7, "TestTwoTenants") || !slices.Equal(pred.Predicate.NotRun, q7) {
		t.Errorf("step A2: echoers %+v, the cases of Q7 that step 4 reports %v, the attestation's notRun %v", st.Definitions["echoers"], q7, pred.Predicate.NotRun)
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

// The switch of ADR-061 decision 62 in CI: the test job holds the pinned container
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
	_, rest, _ := strings.Cut(string(ci), "\n  test:\n")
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
		t.Errorf("the test job runs the pinned runtime at step %d and plugin check at step %d; want the runtime first, its environment in $GITHUB_ENV:\n%s", i, j, pinned)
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

// checkEach runs check on each plugin directory of dirs, each as a subtest of its own,
// in parallel. No check writes the tree of the repository: the tests of
// plugins/reload-socket run in a temporary working directory of their own process
// (§4 (ar) 17), and step 7 of every other check zips the module of the repository.
func checkEach(t *testing.T, dirs []string, check func(t *testing.T, dir string)) {
	for _, dir := range dirs {
		t.Run(dir, func(t *testing.T) {
			t.Parallel()
			check(t, dir)
		})
	}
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
		"plugins/reload": "reload", "plugins/reload-socket": "reload-socket", "plugins/restart-policy": "restart-policy",
		"plugins/sidecars-static": "sidecars-static", "plugins/remote": "echo:e1", "examples/dispatch": "dispatch", "examples/echoer": "echoer",
		"examples/stamper": "stamper", "examples/caller": "caller", "examples/echoer-remote": "echoer-remote:echoer-remote",
		"examples/stamper-remote": "stamper-remote:stamper-remote",
		"plugins/sql-postgres":    "sql-postgres", "plugins/sql-platform": "sql-platform",
		"plugins/durable": "durable", "plugins/kv-postgres": "kv-postgres", "plugins/limiter": "limiter", "plugins/telemetry": "telemetry", "plugins/kek-local-file": "kek-local-file", "plugins/secrets": "secrets", "plugins/blob-s3": "blob-s3", "plugins/jobs-queue": "jobs-queue", "plugins/http-server": "http-server", "plugins/events-outbox": "events-outbox", "plugins/tenant-handle": "tenant-handle"}
	cli := []string{"plugins/cli", "plugins/operations", "plugins/command-dist", "plugins/command-key", "plugins/command-plugin",
		"plugins/command-profile", "plugins/command-trust"}
	for _, dir := range plugins(t, repo) {
		if _, ok := server[dir]; !ok && !slices.Contains(cli, dir) {
			t.Errorf("%s has no row in either T3 boot of this case", dir)
		}
	}
	enable := filepath.Join(t.TempDir(), "enable.yml")
	if err := os.WriteFile(enable, []byte("- {id: echo:e1, enabled: true}\n- {id: echoer-remote:echoer-remote, enabled: true}\n"+
		"- {id: stamper-remote:stamper-remote, enabled: true}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if strings.TrimSpace(dsn) == "" {
		t.Skip("TestBootOfEachPluginsRow needs AIOPS_TEST_DSN, the DSN of the PostgreSQL test store, because the shipped group-1 rows include sql-postgres, sql-platform and durable (an embedded engine arrives in group 5)")
	}
	db, refs := storeRefs(t)
	p, err := harness.Start(t, harness.Binary(t), harness.Options{Profile: "t3", Context: t.Context(), Patches: []string{enable}, RefsDir: refs, Install: func(home string) error {
		bundle := []byte("- insert:\n    - {id: e1, plugin: aiops-test/echo, roles: [api], enabled: false, config: {note: t3}}\n")
		defs := `{"echoers": {"version": "0.2", "suite": 5}}`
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
		pydirs := `{"stampers": {"version": "0.2", "suite": 5}}`
		if err := harness.PythonRemote(t, home, "t3", filepath.Join(repo, "examples", "stamper-remote"), pydirs, pybundle); err != nil {
			return err
		}
		return writeFiles(home, map[string]string{
			"profiles/t3/profile.yaml": "bundles: [smoke, t3, aiops-test/echo, example/echoer-remote, example/stamper-remote]\n",
			"bundles/t3/bundle.yaml": "- insert:\n    - {id: reload-socket, plugin: aiops/reload-socket, roles: [api]}\n" +
				"    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api]}\n    - {id: echoer, plugin: aiops/example-echoer, roles: [api]}\n" +
				"    - {id: stamper, plugin: aiops/example-stamper, roles: [api]}\n    - {id: caller, plugin: aiops/example-caller, roles: [api]}\n" +
				"    - {id: sidecars-static, plugin: aiops/sidecars-static, roles: [api]}\n" +
				"    - {id: tenant-handle, plugin: aiops/tenant-handle, roles: [api, worker]}\n" +
				fmt.Sprintf("    - {id: sql-postgres, plugin: aiops/sql-postgres, roles: [api, worker], config: {dsn: \"${file:sql-runtime-dsn}\", rolePrefix: %q}}\n", db.RolePrefix) +
				fmt.Sprintf("    - {id: sql-platform, plugin: aiops/sql-platform, roles: [worker], config: {platformDsn: \"${file:sql-platform-dsn}\", migrationDsn: \"${file:sql-migration-dsn}\", roleAdminDsn: \"${file:sql-role-admin-dsn}\", rolePrefix: %q}}\n", db.RolePrefix) +
				fmt.Sprintf("    - {id: durable, plugin: aiops/durable, roles: [worker], config: {rolePrefix: %q}}\n", db.RolePrefix) +
				"    - {id: kv-postgres, plugin: aiops/kv-postgres, roles: [worker]}\n" +
				"    - {id: limiter, plugin: aiops/limiter, roles: [worker]}\n" +
				"    - {id: telemetry, plugin: aiops/telemetry, roles: [api]}\n" +
				"    - {id: kek-local-file, plugin: aiops/kek-local-file, roles: [worker], config: {key: \"${file:kek-key}\"}}\n" +
				"    - {id: secrets, plugin: aiops/secrets, roles: [worker]}\n" +
				"    - {id: blob-s3, plugin: aiops/blob-s3, roles: [worker], config: {endpoint: \"http://127.0.0.1:8333\", bucket: aiops-test, accessKey: id, secretKey: secret}}\n" + // it dials nothing before a call
				"    - {id: jobs-queue, plugin: aiops/jobs-queue, roles: [worker]}\n" +
				"    - {id: http-server, plugin: aiops/http-server, roles: [api], config: {listen: {public: \"127.0.0.1:0\", internal: \"127.0.0.1:0\", edge: \"127.0.0.1:0\"}}}\n" +
				"    - {id: events-outbox, plugin: aiops/events-outbox, roles: [worker]}\n",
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
		return s.Running()
	})
	if !ok {
		t.Errorf("aiops-test did not run t3 with a row of each plugin ACTIVE: %+v\n%s", s.State.Rows, p.Output())
	}

	bin, home := builtAiopsctl(t, repo)
	cmd := exec.CommandContext(t.Context(), bin, "help")
	cmd.Env = append(os.Environ(), "AIOPS_HOME="+home)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("aiopsctl help: %v\n%s", err, out)
	}
	for _, dir := range cli {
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

// storeRefs provisions one database per process and writes the files of a deployment: the
// credential files, which contain only DSNs, and kek-key, 32 random bytes. config-refs
// passes file bytes through unchanged.
func storeRefs(t *testing.T) (*sqlfake.Bundle, string) {
	t.Helper()
	db := sqlfake.New(t)
	if err := smokeboot.ApplyBootstrap(t.Context(), db.DSN, db.RolePrefix); err != nil {
		t.Fatalf("bootstrap the throwaway database roles: %v", err)
	}
	refs := t.TempDir()
	for name, principal := range map[string]string{
		"sql-runtime-dsn":    driver.PrincipalRuntimeLogin,
		"sql-platform-dsn":   driver.PrincipalPlatformLogin,
		"sql-migration-dsn":  driver.PrincipalMigrationLogin,
		"sql-role-admin-dsn": driver.PrincipalRoleAdmin,
	} {
		dsn, err := smokeboot.BootstrapDSN(db.DSN, db.RolePrefix, principal)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(refs, name), []byte(dsn), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key) // it never fails
	if err := os.WriteFile(filepath.Join(refs, "kek-key"), key, 0o600); err != nil {
		t.Fatal(err)
	}
	return db, refs
}
