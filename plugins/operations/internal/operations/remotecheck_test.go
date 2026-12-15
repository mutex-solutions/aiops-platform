// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// checkRemoteBox is remoteBox with what plugin check needs beside it: T0 and plugingen
// that find nothing, and a gate that answers the clauses of the gate of plugin check on
// an artifact, check 5 and check 10 among them, each with its deny of the Setup.
type checkRemoteBox struct {
	*remoteBox
	verdict []launch.Clause
}

func (checkRemoteBox) Vet(context.Context, string) ([]launch.Diagnostic, error) { return nil, nil }

func (checkRemoteBox) Generate(context.Context, launch.GenerateRequest) ([]launch.Diagnostic, error) {
	return nil, nil
}

// Gate records the request and answers the clauses of the gate: check 5 and check 10
// deny a request that holds no signer or no attestation, as boot's gate does, and the
// clauses of verdict are added.
func (b checkRemoteBox) Gate(_ context.Context, q launch.GateRequest) (launch.Verdict, error) {
	b.mu.Lock()
	b.gates = append(b.gates, q)
	b.mu.Unlock()
	v := launch.Verdict{Entry: q.Entry}
	for _, c := range []struct {
		n    int
		deny bool
	}{{1, false}, {3, false}, {5, q.Signer == ""}, {8, false}, {9, false}, {10, q.Attestation == nil}} {
		o := launch.OutcomePass
		if c.deny {
			o = launch.OutcomeDeny
		}
		v.Clauses = append(v.Clauses, launch.Clause{Check: c.n, Outcome: o, Reason: map[bool]string{true: "nothing to read"}[c.deny]})
	}
	v.Clauses = append(v.Clauses, b.verdict...)
	return v, nil
}

// Plugin check of remote code (ADR-061 decisions 50, 51, 53 and 62; ADR-063 decision 56;
// G3-D31): step 1 reads the manifest with no refusal of the runtime remote, and warns on
// a network entry, which install refuses; steps 4 and 5 run through Suite in the runtime
// remote, against the release of --against; step 7 packs the image through Image,
// verifies and gates, and the attestation names the runtime remote. Where Image answers
// launch.ErrNoRuntime, step 7 is not run: the gate at plugin check still reads the
// manifest and the bundle, with no artifact, and reports the clauses that read the
// signature, the digest or the attestation, checks 5 and 10, not evaluated, since no
// artifact was packed; step 7 names what the host lacks, NotRun names it, no attestation
// is signed, and Passed is true. A denial of the gate there, as of check 9 or check 8,
// fails step 7; and a build that fails for another reason fails it too, as a directory with
// no Containerfile does on every host, which plugin pack refuses (ADR-047 decision 24).
func TestCheckOfRemoteCode(t *testing.T) {
	noRuntime := fmt.Errorf("%w: docker: exec: \"docker\": executable file not found in $PATH", launch.ErrNoRuntime)
	for _, c := range []struct {
		name     string
		files    map[string]string
		imageErr error
		verdict  []launch.Clause
		want     []string // the outcome of each step
		notRun   []int
		check    func(t testing.TB, b checkRemoteBox, r def.CheckReport)
	}{
		{name: "every step", want: []string{"pass", "pass", "pass", "pass", "pass", "not applicable", "pass", "not applicable"},
			check: func(t testing.TB, b checkRemoteBox, r def.CheckReport) {
				var asked []string
				for _, q := range b.suites {
					asked = append(asked, fmt.Sprintf("%s %s %d", q.Runtime, q.Against, len(q.Definitions)))
				}
				if want := []string{"remote /rel/dist.yaml 0", "remote /rel/dist.yaml 1"}; !slices.Equal(asked, want) {
					t.Errorf("the suites ran %q; want step 4 and step 5 in the runtime remote, against the release", asked)
				}
				if len(b.images) != 1 || len(b.gates) != 1 || b.gates[0].Digest == "" || b.gates[0].Signer == "" ||
					!strings.Contains(string(r.Attestation), `"runtimes":["remote"]`) || string(b.gates[0].Attestation) != string(r.Attestation) {
					t.Errorf("step 7 built %d images and asked the gate %+v; want the artifact packed and gated, and an attestation that names the runtime remote: %s", len(b.images), b.gates, r.Attestation)
				}
			}},
		{name: "a network entry warns", files: map[string]string{"plugin.yaml": remoteManifest + "capabilities: {network: [\"config:/url\"]}\n"},
			want: []string{"pass", "pass", "pass", "pass", "pass", "not applicable", "pass", "not applicable"},
			check: func(t testing.TB, _ checkRemoteBox, r def.CheckReport) {
				if ds := r.Steps[0].Diagnostics; len(ds) != 1 || !ds[0].Warning || !strings.Contains(ds[0].Text, "config:/url") || !strings.Contains(ds[0].Text, "install refuses") {
					t.Errorf("step 1 says %+v; want one warning that names the network entry and that install refuses it", ds)
				}
			}},
		{name: "no container runtime", imageErr: noRuntime, want: []string{"pass", "pass", "pass", "pass", "pass", "not applicable", "not run", "not applicable"}, notRun: []int{7},
			check: func(t testing.TB, b checkRemoteBox, r def.CheckReport) {
				if len(b.gates) != 1 || b.gates[0].Entry != "plugin check" || len(b.gates[0].Manifest) == 0 || len(b.gates[0].Bundle) == 0 ||
					b.gates[0].Digest != "" || b.gates[0].Signer != "" || b.gates[0].Attestation != nil || string(b.gates[0].Against) != "the release" {
					t.Fatalf("the gate was asked %+v; want plugin check on the manifest and the bundle against the release, with no artifact", b.gates)
				}
				var texts []string
				for _, d := range r.Steps[6].Diagnostics {
					texts = append(texts, fmt.Sprintf("%s %v %s", d.Check, d.Warning, d.Text))
				}
				for _, w := range []string{"7 false " + noRuntime.Error() + ": the gate read the manifest; pack, sign and verify did not run",
					"5 true check 5 is not evaluated: no artifact was packed", "10 true check 10 is not evaluated: no artifact was packed"} {
					if !slices.Contains(texts, w) {
						t.Errorf("step 7 says %q; want %q", texts, w)
					}
				}
				if r.Attestation != nil || !r.Passed() {
					t.Errorf("a check whose step 7 did not run: attestation %s, passed %v; want none, and passed", r.Attestation, r.Passed())
				}
			}},
		{name: "a check 9 denial with no runtime", imageErr: noRuntime, verdict: []launch.Clause{{Check: 9, Clause: "contribution-set", Outcome: launch.OutcomeDeny, Reason: "remote code provides no key"}},
			want: []string{"pass", "pass", "pass", "pass", "pass", "not applicable", "fail", "skipped"},
			check: func(t testing.TB, _ checkRemoteBox, r def.CheckReport) {
				if !slices.ContainsFunc(r.Steps[6].Diagnostics, func(d launch.Diagnostic) bool { return d.Check == "9" && !d.Warning }) || r.Passed() || r.Attestation != nil {
					t.Errorf("step 7 %+v; want check 9 denying, and the check failed with no attestation", r.Steps[6])
				}
			}},
		{name: "a check 8 denial with no runtime", imageErr: noRuntime, verdict: []launch.Clause{{Check: 8, Clause: "one-row", Outcome: launch.OutcomeDeny, Reason: "a second row"}},
			want: []string{"pass", "pass", "pass", "pass", "pass", "not applicable", "fail", "skipped"}},
		{name: "a build that fails", imageErr: fmt.Errorf("docker buildx build: exit status 1: COPY failed"),
			want: []string{"pass", "pass", "pass", "pass", "pass", "not applicable", "fail", "skipped"},
			check: func(t testing.TB, _ checkRemoteBox, r def.CheckReport) {
				if ds := r.Steps[6].Diagnostics; len(ds) != 1 || !strings.Contains(ds[0].Text, "COPY failed") {
					t.Errorf("step 7 says %+v; want the error of the build", ds)
				}
			}},
		{name: "no bundle with no container runtime", files: map[string]string{"bundle.yaml": ""}, imageErr: noRuntime,
			want: []string{"pass", "pass", "pass", "pass", "pass", "not applicable", "fail", "skipped"}},
		{name: "no Containerfile with no container runtime", files: map[string]string{"Containerfile": "-"}, imageErr: noRuntime,
			want: []string{"pass", "pass", "pass", "pass", "pass", "not applicable", "fail", "skipped"},
			check: func(t testing.TB, b checkRemoteBox, r def.CheckReport) {
				if ds := r.Steps[6].Diagnostics; len(b.images) != 0 || len(ds) != 1 || !strings.Contains(ds[0].Text, "build file, Containerfile, at the root of the plugin directory") {
					t.Errorf("step 7 says %+v after %d images; want the refusal of plugin pack and no build", ds, len(b.images))
				}
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{}
			for name, data := range remotePlugin {
				files[name] = data
			}
			for name, data := range c.files {
				files[name] = data
				if data == "-" {
					delete(files, name)
				}
			}
			dir := pluginDir(t, files)
			if files["bundle.yaml"] == "" {
				dir = pluginDir(t, map[string]string{"plugin.yaml": files["plugin.yaml"], "Containerfile": files["Containerfile"]})
			}
			against := pluginDir(t, map[string]string{"dist.yaml": "the release"})
			b := checkRemoteBox{remoteBox: newRemoteBox(), verdict: c.verdict}
			b.imageErr = c.imageErr
			r, err := Library{Box: b}.Check(t.Context(), def.CheckRequest{Caller: caller(), Dir: dir, Against: against + "/dist.yaml"})
			if err != nil || !slices.Equal(steps(r), c.want) || !slices.Equal(r.NotRun, c.notRun) {
				t.Fatalf("Check = %q, NotRun %v, %v; want %q, NotRun %v\n%+v", steps(r), r.NotRun, err, c.want, c.notRun, r.Steps)
			}
			if c.check != nil {
				for i := range b.suites {
					b.suites[i].Against = strings.Replace(b.suites[i].Against, against, "/rel", 1)
				}
				c.check(t, b, r)
			}
		})
	}
}

// reasonBox answers step 5 with a failed obligation and a failure that is a reason of the
// run, as the binary that drives a remote process reports the failure of the proxy.
type reasonBox struct{ checkRemoteBox }

// proxyFailed is the reason of the run that reasonBox reports.
const proxyFailed = "the proxy of acme/echo-remote is FAILED: gate check 3: Identify.manifest_digest is not sha256:aa"

func (b reasonBox) Suite(ctx context.Context, q launch.SuiteRequest) (launch.SuiteReport, error) {
	if len(q.Definitions) == 0 {
		return b.checkRemoteBox.Suite(ctx, q)
	}
	var rep launch.SuiteReport
	for name := range q.Definitions {
		rep.Definitions = append(rep.Definitions, launch.SuiteResult{Name: name, Revision: 5, Halves: []string{"obligations"}, Failed: []string{name + "/register", proxyFailed}})
	}
	return rep, nil
}

// Step 5 words a failed obligation by its id and prints a reason of the run as it is, so
// that the denial of the proxy reads as itself and not as an obligation (ADR-020 decision
// 34; ADR-061 decision 54).
func TestConformanceWordsAReasonOfTheRun(t *testing.T) {
	dir := pluginDir(t, remotePlugin)
	against := pluginDir(t, map[string]string{"dist.yaml": "the release"})
	b := reasonBox{checkRemoteBox{remoteBox: newRemoteBox()}}
	r, err := Library{Box: b}.Check(t.Context(), def.CheckRequest{Caller: caller(), Dir: dir, Against: against + "/dist.yaml"})
	if err != nil || len(r.Steps) != 8 {
		t.Fatalf("Check = %+v, %v", r.Steps, err)
	}
	var texts []string
	for _, d := range r.Steps[4].Diagnostics {
		texts = append(texts, d.Text)
	}
	if r.Steps[4].Outcome != def.StepFail || !slices.Contains(texts, proxyFailed) || !slices.ContainsFunc(texts, func(s string) bool { return strings.HasSuffix(s, "/register: the obligation failed") }) {
		t.Errorf("step 5 says %q (%s); want the obligation by its id and the reason as it is", texts, r.Steps[4].Outcome)
	}
}

// activationFailureBox answers step 4 with a failure of the activation of the remote
// process and step 5 as checkRemoteBox does.
type activationFailureBox struct{ checkRemoteBox }

func (b activationFailureBox) Suite(ctx context.Context, q launch.SuiteRequest) (launch.SuiteReport, error) {
	if len(q.Definitions) == 0 {
		return launch.SuiteReport{Definitions: []launch.SuiteResult{{Failed: []string{"TestActivation"}}}}, nil
	}
	return b.checkRemoteBox.Suite(ctx, q)
}

// mixedFailureBox answers step 4 with a failed activation and a failed own test of the
// plugin.
type mixedFailureBox struct{ checkRemoteBox }

func (b mixedFailureBox) Suite(ctx context.Context, q launch.SuiteRequest) (launch.SuiteReport, error) {
	if len(q.Definitions) == 0 {
		return launch.SuiteReport{Definitions: []launch.SuiteResult{{Failed: []string{"TestActivation"}, OwnFailed: []string{"TestLoss"}}}}, nil
	}
	return b.checkRemoteBox.Suite(ctx, q)
}

func remotePluginDir(t testing.TB, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Step 4 words a failure of the activation of a remote process as a failure, and a
// failure of the plugin's own tests under -race as one under the race detector
// (s2b-report §4 (aq) 15).
func TestStep4WordsAnActivationFailureApartFromTheRaceTests(t *testing.T) {
	run := func(t testing.TB, suite launch.Toolbox, want []string) {
		t.Helper()
		dir := remotePluginDir(t, remotePlugin)
		against := remotePluginDir(t, map[string]string{"dist.yaml": "the release"})
		b := suite
		r, err := Library{Box: b}.Check(t.Context(), def.CheckRequest{Caller: caller(), Dir: dir, Against: against + "/dist.yaml"})
		if err != nil || len(r.Steps) != 8 || r.Steps[3].Outcome != def.StepFail {
			t.Fatalf("Check = %+v, %v; want step 4 failed", r.Steps, err)
		}
		var texts []string
		for _, d := range r.Steps[3].Diagnostics {
			texts = append(texts, d.Text)
		}
		if !slices.Equal(texts, want) {
			t.Errorf("step 4 says %q; want %q", texts, want)
		}
	}
	run(t, activationFailureBox{checkRemoteBox{remoteBox: newRemoteBox()}}, []string{"TestActivation failed"})
	run(t, mixedFailureBox{checkRemoteBox{remoteBox: newRemoteBox()}}, []string{"TestActivation failed", "TestLoss failed under -race"})
}
