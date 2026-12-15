// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// connectorBox is the toolbox of a pack: a release with one instantiable echoer, the
// connector template, and a scenario that fails when failScene is set. Gate denies an
// attestation that names no scenario.
type connectorBox struct {
	box
	sum       launch.ManifestSummary
	failScene bool
	gated     []launch.GateRequest
}

var echoer = launch.ReleasePlugin{ID: "aiops/example-echoer", Example: map[string]any{"name": "loud"},
	Feeds: map[string][]string{"echoers": {"0.2"}}}

func (b *connectorBox) Release(context.Context, string) (launch.Release, error) {
	return launch.Release{Digest: "sha256:ab", Plugins: []launch.ReleasePlugin{echoer}}, nil
}

func (b *connectorBox) Template(_ context.Context, q launch.TemplateRequest) (map[string][]byte, error) {
	if q.Registry != def.Connector {
		return nil, errors.New("no template")
	}
	return map[string][]byte{"plugin.yaml": []byte("id: acme/connector-x\nruntimes: []\n"), "README.md": []byte("a pack\n")}, nil
}

func (b *connectorBox) ReadManifest(context.Context, launch.ManifestRequest) (launch.ManifestSummary, []launch.Diagnostic, error) {
	return b.sum, nil, nil
}

func (b *connectorBox) Vet(context.Context, string) ([]launch.Diagnostic, error) { return nil, nil }

func (b *connectorBox) Suite(_ context.Context, q launch.SuiteRequest) (launch.SuiteReport, error) {
	if q.Definitions["echoers"] != "0.2" {
		return launch.SuiteReport{}, errors.New("the pack's registries are not asked")
	}
	return launch.SuiteReport{Definitions: []launch.SuiteResult{{Name: "echoers", Revision: 1, Halves: []string{"obligations"}}}}, nil
}

func (b *connectorBox) Scenario(_ context.Context, q launch.ScenarioRequest) (launch.ScenarioReport, error) {
	r := launch.ScenarioReport{Name: q.Name, Version: "1", Halves: []string{"kernel"}}
	if b.failScene {
		r.Failures = []string{"echo/reply: the row loud answered nothing"}
	}
	return r, nil
}

func (b *connectorBox) Gate(_ context.Context, q launch.GateRequest) (launch.Verdict, error) {
	b.gated = append(b.gated, q)
	v := launch.Verdict{Entry: q.Entry, Clauses: []launch.Clause{{Check: 5, Clause: "signer", Outcome: launch.OutcomeNotEvaluated, Reason: "no trust.yaml"}}}
	if !strings.Contains(string(q.Attestation), `"scenario":{"name":"echo","version":1`) {
		v.Clauses = append(v.Clauses, launch.Clause{Check: 10, Outcome: launch.OutcomeDeny, Reason: "no scenario version"})
	}
	return v, nil
}

// plugin new connector writes one disabled row per instantiable plugin of the release,
// with the first example as its config, and the requires its rows feed; a release with
// none, or a --plugin it does not serve, is refused and nothing is written (ADR-047
// decision 12).
func TestNewConnector(t *testing.T) {
	b := &connectorBox{}
	l := Library{Box: b}
	dir := filepath.Join(t.TempDir(), "pack")
	w, err := l.New(t.Context(), def.NewRequest{Registry: def.Connector, ID: "acme/connector-x", Dir: dir})
	if err != nil || len(w.Paths) != 3 {
		t.Fatalf("New = %v, %v", w, err)
	}
	bundle, _ := os.ReadFile(filepath.Join(dir, "bundle.yaml"))
	if !strings.Contains(string(bundle), `- {id: example-echoer, plugin: aiops/example-echoer, roles: [api, worker], enabled: false, config: {"name":"loud"}}`) {
		t.Errorf("bundle.yaml:\n%s", bundle)
	}
	man, _ := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if !strings.HasSuffix(string(man), packMarker+"\nrequires:\n  definitions:\n    echoers: [\"0.2\"]\n") {
		t.Errorf("plugin.yaml:\n%s", man)
	}
	other := filepath.Join(t.TempDir(), "other")
	if _, err := l.New(t.Context(), def.NewRequest{Registry: def.Connector, ID: "acme/connector-y", Dir: other, Plugins: []string{"aiops/none"}}); !errors.Is(err, def.ErrRefused) {
		t.Errorf("a plugin the release does not serve: %v", err)
	}
	if _, err := os.Stat(other); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused plugin new wrote %s", other)
	}
	if _, _, err := connectorRows(launch.Release{Digest: "sha256:cd"}, nil); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "no instantiable plugin") {
		t.Errorf("a release with no instantiable plugin: %v", err)
	}
}

// fixturesPackBox is the toolbox of a pack whose template writes a path under fixtures/, as the
// connector template does.
type fixturesPackBox struct{ connectorBox }

func (b *fixturesPackBox) Template(ctx context.Context, q launch.TemplateRequest) (map[string][]byte, error) {
	files, err := b.connectorBox.Template(ctx, q)
	if files != nil {
		files["fixtures/README.md"] = []byte("# fixtures\n")
	}
	return files, err
}

// plugin new connector reads neither --lang nor --runtime: a pack named after a path of
// its template, fixtures, is written with --runtime remote as without it (ADR-061
// decision 50).
func TestNewConnectorReadsNoRuntime(t *testing.T) {
	for _, runtime := range []string{"", "remote"} {
		dir := filepath.Join(t.TempDir(), "fixtures")
		w, err := Library{Box: &fixturesPackBox{}}.New(t.Context(), def.NewRequest{Registry: def.Connector, ID: "acme/fixtures", Runtime: runtime, Dir: dir})
		if err != nil || len(w.Paths) != 4 {
			t.Errorf("New of the pack acme/fixtures with the runtime %q = %v, %v; want its four files", runtime, w, err)
		}
	}
}

// recordingConnectorBox records each template request of a connector pack.
type recordingConnectorBox struct {
	connectorBox
	asked []launch.TemplateRequest
}

func (b *recordingConnectorBox) Template(ctx context.Context, q launch.TemplateRequest) (map[string][]byte, error) {
	b.asked = append(b.asked, q)
	return b.connectorBox.Template(ctx, q)
}

// plugin new connector reads neither --lang nor --runtime: it asks the template for no
// language and no runtime whatever flags it is given (ADR-061 decision 50).
func TestNewConnectorReadsNoLanguage(t *testing.T) {
	for _, c := range []struct{ lang, runtime string }{
		{"python", ""},
		{"python", "inproc"},
		{"rust", "wasm"},
	} {
		b := &recordingConnectorBox{}
		dir := filepath.Join(t.TempDir(), "pack")
		w, err := Library{Box: b}.New(t.Context(), def.NewRequest{Registry: def.Connector, ID: "acme/pack", Lang: c.lang, Runtime: c.runtime, Dir: dir})
		if err != nil || len(w.Paths) != 3 || len(b.asked) != 1 || b.asked[0].Lang != "" || b.asked[0].Runtime != "" {
			t.Errorf("New of connector with lang %q runtime %q = %v, %v, template asked %+v; want three files and no language or runtime at the template",
				c.lang, c.runtime, w, err, b.asked)
		}
	}
}

// templateBox answers the files of a template for any request and records each.
type templateBox struct {
	box
	asked []launch.TemplateRequest
	files map[string][]byte // what the template writes beside plugin.yaml
}

func (b *templateBox) Template(_ context.Context, q launch.TemplateRequest) (map[string][]byte, error) {
	b.asked = append(b.asked, q)
	files := map[string][]byte{"plugin.yaml": []byte("id: " + q.ID + "\n")}
	maps.Copy(files, b.files)
	return files, nil
}

// The remote Go form refuses, before its first write, a name that is the first part of
// a path that the form writes, cmd, internal or fixtures: the binary of ./cmd/<name> goes
// at ./<name> in the build context of the image, where that directory stands (ADR-048
// decision 28). The in-process form, which builds no binary, writes it.
func TestNewRefusesARemoteNameOfItsOwnDirectory(t *testing.T) {
	for _, name := range []string{"cmd", "internal", "fixtures"} {
		b := &templateBox{files: map[string][]byte{"cmd/" + name + "/main.go": nil, "internal/echo/echo.go": nil, "fixtures/echoers/README.md": nil}}
		dir := filepath.Join(t.TempDir(), name)
		w, err := Library{Box: b}.New(t.Context(), def.NewRequest{Registry: "echoers", ID: "acme/" + name, Lang: "go", Runtime: "remote", Dir: dir})
		if _, serr := os.Stat(dir); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "./cmd/"+name) || len(w.Paths) != 0 || serr == nil {
			t.Errorf("New of the remote form of acme/%s = %v, %v; want a refusal that names ./cmd/%s, and nothing written", name, w, err, name)
		}
		if _, err := (Library{Box: b}).New(t.Context(), def.NewRequest{Registry: "echoers", ID: "acme/" + name, Lang: "go", Runtime: "inproc", Dir: filepath.Join(t.TempDir(), name)}); err != nil {
			t.Errorf("New of the in-process form of acme/%s: %v", name, err)
		}
	}
}

// The Python form builds no binary at ./<name> of the build context, so a name that
// begins a path of its template, tests or fixtures, is written as any other; only the
// remote Go form, whose binary of ./cmd/<name> goes at ./<name> of the build context, is
// refused for such a name (ADR-048 decision 28; ADR-061 decisions 50 and 51). The Go
// form with no runtime, which is in process and builds no binary, writes it too.
func TestNewDoesNotRefuseThePythonFormOfANameOfItsOwnDirectory(t *testing.T) {
	expectfail.Run(t, "the remote form check refuses the Python form of acme/tests and acme/fixtures, which writes no binary at ./<name>", func(t testing.TB) {
		files := map[string][]byte{
			"tests/test_acme_tests.py":   nil,
			"fixtures/echoers/README.md": nil,
			"cmd/fixtures/main.go":       nil,
			"internal/echo/echo.go":      nil,
		}
		for _, name := range []string{"tests", "fixtures"} {
			for _, runtime := range []string{"", "remote"} {
				b := &templateBox{files: files}
				dir := filepath.Join(t.TempDir(), name+"-"+cmp.Or(runtime, "default"))
				w, err := Library{Box: b}.New(t.Context(), def.NewRequest{Registry: "echoers", ID: "acme/" + name, Lang: "python", Runtime: runtime, Dir: dir})
				if err != nil || len(w.Paths) != 5 {
					t.Errorf("New of the Python form of acme/%s at the runtime %q = %v, %v; want its five files", name, runtime, w.Paths, err)
				}
			}
			b := &templateBox{files: files}
			dir := filepath.Join(t.TempDir(), name+"-go-default")
			w, err := Library{Box: b}.New(t.Context(), def.NewRequest{Registry: "echoers", ID: "acme/" + name, Lang: "go", Dir: dir})
			if err != nil || len(w.Paths) != 5 {
				t.Errorf("New of the Go form of acme/%s with no runtime = %v, %v; want its five files", name, w.Paths, err)
			}
		}
	})
}

// plugin new passes the runtime to the template of the toolbox, takes an empty runtime
// as the language's — inproc for go and remote for python — and refuses before the first
// write a runtime outside inproc and remote and python in process (ADR-061 decision 50;
// G4-D49).
func TestNewReadsTheRuntime(t *testing.T) {
	b := &templateBox{}
	l := Library{Box: b}
	if _, err := l.New(t.Context(), def.NewRequest{Registry: "echoers", ID: "acme/r", Lang: "go", Runtime: "remote", Dir: filepath.Join(t.TempDir(), "r")}); err != nil ||
		len(b.asked) != 1 || b.asked[0].Runtime != "remote" {
		t.Errorf("New of the remote Go form: %v; the template was asked %+v, want the runtime remote", err, b.asked)
	}
	b.asked = nil
	if _, err := l.New(t.Context(), def.NewRequest{Registry: "echoers", ID: "acme/i", Lang: "go", Dir: filepath.Join(t.TempDir(), "i")}); err != nil ||
		len(b.asked) != 1 || b.asked[0].Runtime != "inproc" {
		t.Errorf("New of the Go form with no runtime: %v; the template was asked %+v, want the runtime inproc", err, b.asked)
	}
	b.asked = nil
	if _, err := l.New(t.Context(), def.NewRequest{Registry: "echoers", ID: "acme/p", Lang: "python", Dir: filepath.Join(t.TempDir(), "p")}); err != nil ||
		len(b.asked) != 1 || b.asked[0].Runtime != "remote" {
		t.Errorf("New of the Python form with no runtime: %v; the template was asked %+v, want the runtime remote", err, b.asked)
	}
	b.asked = nil
	dir := filepath.Join(t.TempDir(), "w")
	if w, err := l.New(t.Context(), def.NewRequest{Registry: "echoers", ID: "acme/w", Lang: "go", Runtime: "wasm", Dir: dir}); !errors.Is(err, def.ErrRefused) ||
		!strings.Contains(err.Error(), "wasm") || len(w.Paths) != 0 || len(b.asked) != 0 {
		t.Errorf("New of the runtime wasm = %v, %v, the template asked %+v; want a refusal that names it, before the template", w, err, b.asked)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused plugin new wrote %s", dir)
	}
	dir = filepath.Join(t.TempDir(), "py")
	if w, err := l.New(t.Context(), def.NewRequest{Registry: "echoers", ID: "acme/py", Lang: "python", Runtime: "inproc", Dir: dir}); !errors.Is(err, def.ErrRefused) ||
		!strings.Contains(err.Error(), "in process") || len(w.Paths) != 0 || len(b.asked) != 0 {
		t.Errorf("New of Python in process = %v, %v, the template asked %+v; want a refusal that names the process, before the template", w, err, b.asked)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused plugin new wrote %s", dir)
	}

}

// plugin new writes the Python template of each registry whose definition is marked
// contrib, echoers and stampers, with and without --runtime remote, whose default for the
// language is the runtime that the template is asked for (ADR-061 decision 50; G4-D49).
// A registry that has no Python form is another language's, and the toolbox refuses it.
func TestNewWritesThePythonTemplateOfEachContributedRegistry(t *testing.T) {
	for _, reg := range []string{"echoers", "stampers"} {
		for _, runtime := range []string{"", "remote"} {
			b := &templateBox{files: map[string][]byte{"plugin.toml": []byte("id = \"acme/" + reg + "\"\n")}}
			dir := filepath.Join(t.TempDir(), reg+"-"+cmp.Or(runtime, "default"))
			w, err := Library{Box: b}.New(t.Context(), def.NewRequest{Registry: reg, ID: "acme/" + reg, Lang: "python", Runtime: runtime, Dir: dir})
			if err != nil || len(b.asked) != 1 || b.asked[0].Lang != "python" || b.asked[0].Runtime != "remote" || len(w.Paths) != 2 {
				t.Errorf("New of the Python form of %s at the runtime %q = %v, %v; want the template asked for python in the runtime remote, and its two files",
					reg, runtime, w.Paths, err)
				continue
			}
			for _, p := range w.Paths {
				if _, err := os.Stat(p); err != nil {
					t.Errorf("New of the Python form of %s wrote no %s: %v", reg, p, err)
				}
			}
		}
	}
}

// connector writes the pack of TestNewConnector and returns its directory.
func connector(t *testing.T, b *connectorBox) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "pack")
	if _, err := (Library{Box: b}).New(t.Context(), def.NewRequest{Registry: def.Connector, ID: "acme/connector-x", Dir: dir}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func steps(r def.CheckReport) []string {
	var out []string
	for _, s := range r.Steps {
		out = append(out, s.Outcome)
	}
	return out
}

// A pack runs steps 1, 2, 3, 5, 7 and 8: the suite of each registry its rows feed and
// the echo scenario, which runs before step 7 so that the attestation names it; step 4
// and step 6 do not apply. A failed scenario skips step 7.
func TestCheckPack(t *testing.T) {
	sum := launch.ManifestSummary{ID: "acme/connector-x", Version: "0.1.0", Definitions: map[string][]string{"echoers": {"0.2"}}}
	b := &connectorBox{sum: sum}
	dir := connector(t, b)
	r, err := (Library{Box: b}).Check(t.Context(), def.CheckRequest{Dir: dir})
	want := []string{"pass", "pass", "pass", "not applicable", "pass", "not applicable", "pass", "pass"}
	if err != nil || !slices.Equal(steps(r), want) || !strings.Contains(string(r.Attestation), `"halves":["kernel"]`) {
		t.Fatalf("Check = %v, %s, %v; want %v and an attestation that names the scenario", steps(r), r.Attestation, err, want)
	}
	if ds := r.Steps[6].Diagnostics; len(ds) != 1 || !ds[0].Warning || !strings.Contains(ds[0].Text, "not evaluated") {
		t.Errorf("step 7 prints %+v; want each clause it does not evaluate, as a warning", ds)
	}
	if g := b.gated[0]; g.Entry != "plugin check" || g.Digest == "" || g.Signer == "" || !strings.Contains(string(g.Attestation), strings.TrimPrefix(g.Digest, "sha256:")) {
		t.Errorf("the gate request %+v", g)
	}
	b.failScene = true
	r, _ = (Library{Box: b}).Check(t.Context(), def.CheckRequest{Dir: dir})
	want = []string{"pass", "pass", "pass", "not applicable", "pass", "not applicable", "skipped", "fail"}
	if !slices.Equal(steps(r), want) || r.Attestation != nil || len(r.Steps[7].Diagnostics) != 1 {
		t.Errorf("a failed scenario: %v, %+v", steps(r), r.Steps[7])
	}
}

// Step 2 of a pack compares requires with the registries its rows feed, and with --write
// writes it.
func TestCheckPackParity(t *testing.T) {
	b := &connectorBox{sum: launch.ManifestSummary{ID: "acme/connector-x", Version: "0.1.0"}}
	dir := connector(t, b)
	r, err := (Library{Box: b}).Check(t.Context(), def.CheckRequest{Dir: dir})
	if err != nil || r.Steps[1].Outcome != def.StepFail || !strings.Contains(r.Steps[1].Diagnostics[0].Text, "--write") {
		t.Fatalf("a pack whose requires differs: %v, %+v", err, r.Steps[1])
	}
	file := filepath.Join(dir, "plugin.yaml")
	if err := os.WriteFile(file, []byte("id: acme/connector-x\nruntimes: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err = (Library{Box: b}).Check(t.Context(), def.CheckRequest{Dir: dir, Write: true})
	man, _ := os.ReadFile(file)
	if err != nil || r.Steps[1].Outcome != def.StepPass || !strings.Contains(string(man), "echoers: [\"0.2\"]") {
		t.Errorf("--write: %v, %+v\n%s", err, r.Steps[1], man)
	}
}

// checkBox is packBox with what plugin check needs beside it: a release whose
// instantiable aiops/echoer the rows of the pack feed echoers 0.2 through, and T0 and
// plugingen that find nothing.
type checkBox struct{ *packBox }

func (checkBox) Release(context.Context, string) (launch.Release, error) {
	return launch.Release{Digest: "sha256:ab", Plugins: []launch.ReleasePlugin{{ID: "aiops/echoer", Feeds: map[string][]string{"echoers": {"0.2"}}}}}, nil
}

func (checkBox) Vet(context.Context, string) ([]launch.Diagnostic, error) { return nil, nil }

func (checkBox) Generate(context.Context, launch.GenerateRequest) ([]launch.Diagnostic, error) {
	return nil, nil
}

// Step 7 runs plugin pack into a directory of its own and removes it: the gate of plugin
// check reads the digest of the OCI manifest that plugin pack writes of the same
// directory, the attestation names it, and no layout stays behind (07-c4-plugin-sdk.md:1573;
// ADR-047 decision 1).
func TestCheckStep7Packs(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	b := &packBox{sum: packSummary(), suite: &launch.SuiteReport{Definitions: []launch.SuiteResult{{Name: "echoers", Revision: 1, Halves: []string{"obligations"}}}},
		scenario: &launch.ScenarioReport{Name: "echo", Version: "1", Halves: []string{"kernel"}}}
	l := Library{Box: checkBox{b}}
	dir := pluginDir(t, pack)
	r, err := l.Check(t.Context(), def.CheckRequest{Caller: caller(), Dir: dir})
	if err != nil || r.Attestation == nil {
		t.Fatalf("Check = %v, %v", steps(r), err)
	}
	if es, _ := os.ReadDir(tmp); len(es) != 0 {
		t.Errorf("step 7 left %v in the temporary directory", es)
	}
	if _, err := os.Stat(filepath.Join(dir, "artifact")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("step 7 wrote a layout into the plugin directory: %v", err)
	}
	out := filepath.Join(t.TempDir(), "artifact")
	if _, err := l.Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: dir, Out: out}); err != nil {
		t.Fatal(err)
	}
	desc, _, _ := layout(t, out)
	var asked []string
	for _, g := range b.gates {
		asked = append(asked, g.Entry+" "+g.Digest)
	}
	if len(b.gates) != 2 || b.gates[0].Digest != desc.Digest.String() || b.gates[1].Digest != desc.Digest.String() || b.gates[0].Signer == "" {
		t.Fatalf("the gate was asked of %q; want check and pack each at the artifact %s", asked, desc.Digest)
	}
	if !strings.Contains(string(r.Attestation), `"sha256":"`+desc.Digest.Encoded()+`"`) || string(r.Attestation) != string(b.gates[1].Attestation) {
		t.Errorf("the attestation of check %s; want the one pack records, of %s", r.Attestation, desc.Digest)
	}
}

// A manifest that lists inproc and remote together fails step 1 with the words of
// ADR-048 decision 45, before any suite runs, so nothing packs or installs one: steps 2
// to 8 are skipped, and the toolbox is asked for no suite.
func TestCheckDeniesInprocWithRemoteAtStep1(t *testing.T) {
	sum := packSummary()
	sum.Runtimes = []string{"inproc", "remote"}
	b, dir := &packBox{sum: sum}, pluginDir(t, pack) // its Suite answers ErrNotCarried, which a run of step 4 returns
	r, err := Library{Box: checkBox{b}}.Check(t.Context(), def.CheckRequest{Caller: caller(), Dir: dir})
	if err != nil || len(r.Steps) != 8 || r.Steps[0].Outcome != def.StepFail || len(r.Steps[0].Diagnostics) == 0 ||
		!strings.Contains(r.Steps[0].Diagnostics[len(r.Steps[0].Diagnostics)-1].Text, "inproc and remote together") ||
		slices.ContainsFunc(r.Steps[1:], func(s def.Step) bool { return s.Outcome != def.StepSkipped }) || r.Attestation != nil {
		t.Errorf("Check of a manifest of inproc and remote = %q %+v, %v; want step 1 failed with the words of decision 45 and the others skipped", steps(r), r.Steps, err)
	}
}

// The attestation that plugin pack records for in-process code names the generated
// tests that did not run in step 4, as the one plugin check would sign does (ADR-060
// decisions 18 and 43; ADR-020 decision 9).
func TestPackOfCodeNamesWhatDidNotRun(t *testing.T) {
	sum := packSummary()
	sum.Runtimes = []string{"inproc"}
	b := &packBox{sum: sum, suite: &launch.SuiteReport{Definitions: []launch.SuiteResult{{Skipped: []string{"TestTenants"}}}},
		mod: launch.Module{Path: "example.test/echo", Sum: echoSum}}
	l := Library{Box: checkBox{b}}
	dir := pluginDir(t, map[string]string{"plugin.yaml": strings.Replace(packManifest, "runtimes: []", "runtimes: [inproc]", 1),
		"bundle.yaml": "[]\n", "go.mod": "module example.test/echo\n\ngo 1.26\n", "echo.go": "package echo\n"})
	out := filepath.Join(t.TempDir(), "artifact")
	if _, err := l.Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: dir, Out: out}); err != nil {
		t.Fatal(err)
	}
	r, err := l.Check(t.Context(), def.CheckRequest{Caller: caller(), Dir: dir})
	if err != nil || !strings.Contains(string(r.Attestation), `"notRun":["TestTenants"]`) {
		t.Fatalf("Check = %v, %s, %v; want the attestation naming TestTenants", steps(r), r.Attestation, err)
	}
	desc, _, blob := layout(t, out)
	if refs := layoutReferrers(t, out, desc, "application/vnd.in-toto+json"); len(refs) != 1 ||
		!strings.Contains(string(blob(refs[0].Layers[0])), `"notRun":["TestTenants"]`) {
		t.Errorf("the attestation that pack recorded does not name TestTenants as not run")
	}
}

// The statement that plugin check signs and plugin pack records names the runtimes in
// which step 5 ran its suites: inproc for in-process code, the one runtime in which
// Suite runs here; and a pack's statement names none (ADR-020 decision 42).
func TestPackWritesTheRuntimesInWhichStep5Ran(t *testing.T) {
	sum := packSummary()
	sum.Runtimes = []string{"inproc"}
	b := &packBox{sum: sum, suite: &launch.SuiteReport{Definitions: []launch.SuiteResult{{Name: "echoers", Revision: 1, Halves: []string{"obligations"}}}},
		mod: launch.Module{Path: "example.test/echo", Sum: echoSum}}
	l := Library{Box: checkBox{b}}
	dir := pluginDir(t, map[string]string{"plugin.yaml": strings.Replace(packManifest, "runtimes: []", "runtimes: [inproc]", 1),
		"bundle.yaml": "[]\n", "go.mod": "module example.test/echo\n\ngo 1.26\n", "echo.go": "package echo\n"})
	r, err := l.Check(t.Context(), def.CheckRequest{Caller: caller(), Dir: dir})
	if err != nil || !strings.Contains(string(r.Attestation), `"runtimes":["inproc"]`) {
		t.Errorf("Check of in-process code = %v, %s, %v; want an attestation that names the runtime inproc", steps(r), r.Attestation, err)
	}
	out := filepath.Join(t.TempDir(), "artifact")
	if _, err := l.Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: dir, Out: out}); err != nil {
		t.Fatal(err)
	}
	desc, _, blob := layout(t, out)
	if refs := layoutReferrers(t, out, desc, "application/vnd.in-toto+json"); len(refs) != 1 ||
		!strings.Contains(string(blob(refs[0].Layers[0])), `"runtimes":["inproc"]`) {
		t.Errorf("the attestation that pack recorded does not name the runtime inproc")
	}
	p := &connectorBox{sum: launch.ManifestSummary{ID: "acme/connector-x", Version: "0.1.0", Definitions: map[string][]string{"echoers": {"0.2"}}}}
	r, err = (Library{Box: p}).Check(t.Context(), def.CheckRequest{Dir: connector(t, p)})
	if err != nil || r.Attestation == nil || strings.Contains(string(r.Attestation), "runtimes") {
		t.Errorf("Check of a pack = %v, %s, %v; want an attestation that names no runtime", steps(r), r.Attestation, err)
	}
}

// Step 5 fails on a suite with a case that skipped and names each such case: the suite
// recorded no half, and no attestation names a half that mostly did not run (ADR-060
// decision 50).
func TestCheckNamesTheCasesThatSkipped(t *testing.T) {
	b := &packBox{sum: packSummary(), suite: &launch.SuiteReport{Definitions: []launch.SuiteResult{{Name: "echoers", Revision: 1,
		Skipped: []string{"echoers/reply", "echoers/stable"}}}}, scenario: &launch.ScenarioReport{Name: "echo", Version: "1", Halves: []string{"kernel"}}}
	r, err := (Library{Box: checkBox{b}}).Check(t.Context(), def.CheckRequest{Caller: caller(), Dir: pluginDir(t, pack)})
	if err != nil || len(r.Steps) != 8 || r.Steps[4].Outcome != def.StepFail || r.Attestation != nil {
		t.Fatalf("Check = %v, %v; want step 5 failing and no attestation", steps(r), err)
	}
	var texts []string
	for _, d := range r.Steps[4].Diagnostics {
		texts = append(texts, d.Text)
	}
	for _, want := range []string{"echoers/reply: the case skipped and did not run", "echoers/stable: the case skipped and did not run"} {
		if !slices.Contains(texts, want) {
			t.Errorf("step 5 says %q; want %q", texts, want)
		}
	}
}

// servesBox is checkBox whose release serves the key ready under launch and echoers
// under echoers, and whose suites record the definitions that step 5 asks for.
type servesBox struct {
	checkBox
	asked map[string]string
}

func (*servesBox) Release(context.Context, string) (launch.Release, error) {
	return launch.Release{Digest: "sha256:ab", Manifest: []byte("serves:\n  definitions:\n    echoers:\n      - version: \"0.2\"\n" +
		"        classes:\n          echoers: {provider: open, consumer: open}\n    launch:\n      - version: \"0.2\"\n" +
		"        classes:\n          ready: {provider: bound, consumer: open}\n")}, nil
}

func (b *servesBox) Suite(_ context.Context, q launch.SuiteRequest) (launch.SuiteReport, error) {
	var r launch.SuiteReport
	for name := range q.Definitions {
		b.asked = q.Definitions
		r.Definitions = append(r.Definitions, launch.SuiteResult{Name: name, Revision: 1, Halves: []string{"obligations"}})
	}
	return r, nil
}

// Step 5 maps each key that in-process code provides or registers with to the definition
// whose served classes hold it in the release it runs against, whatever the key is
// named: ready is a key of launch. A definition the plugin only consumes runs no suite
// (ADR-060 decisions 9 and 56).
func TestCheckMapsAKeyByTheServesOfTheRelease(t *testing.T) {
	sum := launch.ManifestSummary{ID: "acme/ready", Version: "0.1.0", Runtimes: []string{"inproc"}, Provides: []string{"ready"},
		Definitions: map[string][]string{"launch": {"0.2"}, "echoers": {"0.2"}}}
	b := &servesBox{checkBox: checkBox{&packBox{sum: sum}}}
	r, err := (Library{Box: b}).Check(t.Context(), def.CheckRequest{Caller: caller(), Dir: pluginDir(t, pack)})
	if err != nil || len(r.Steps) != 8 || r.Steps[4].Outcome != def.StepPass || len(b.asked) != 1 || b.asked["launch"] != "0.2" {
		t.Fatalf("Check = %v, %v; step 5 asked %v, want the suite of launch alone", steps(r), err, b.asked)
	}
}

// Step 7 packs through the refusal of a version that no registry holds as a tag, which
// plugin pack and plugin push make, and fails the step with pack's words where the
// version carries build metadata or runs past 128 bytes; oras' local layout tag admits
// both, so nothing else refuses them (ADR-047 decision 1, its note of 2026-12-10;
// ADR-048 decision 1, its note of 2026-12-10).
func TestCheckStep7RefusesAVersionNoRegistryTagHolds(t *testing.T) {
	for _, version := range []string{"0.1.0+build.1", "0.1.0-" + strings.Repeat("a", 129)} {
		sum := packSummary()
		sum.Version = version
		b := &packBox{sum: sum, suite: &launch.SuiteReport{Definitions: []launch.SuiteResult{{Name: "echoers", Revision: 1, Halves: []string{"obligations"}}}},
			scenario: &launch.ScenarioReport{Name: "echo", Version: "1", Halves: []string{"kernel"}}}
		l := Library{Box: checkBox{b}}
		r, err := l.Check(t.Context(), def.CheckRequest{Caller: caller(), Dir: pluginDir(t, pack)})
		if err != nil || len(r.Steps) != 8 || r.Steps[6].Outcome != def.StepFail ||
			!slices.ContainsFunc(r.Steps[6].Diagnostics, func(d launch.Diagnostic) bool {
				return strings.Contains(d.Text, version) && strings.Contains(d.Text, "[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}")
			}) {
			t.Errorf("Check of the version %q = %q %+v, %v; want step 7 failed with pack's words", version, steps(r), r.Steps, err)
		}
	}
}

// writeBox is the toolbox of a Python plugin: Generate writes the directory's plugin.yaml
// and answers the diagnostics it holds, as the authoring part does, and Vet stops the check
// after step 2 so that the case reads the generation alone.
type writeBox struct {
	checkBox
	diags []launch.Diagnostic
}

func (b *writeBox) Generate(_ context.Context, q launch.GenerateRequest) ([]launch.Diagnostic, error) {
	if q.Write {
		if err := os.WriteFile(filepath.Join(q.Dir, "plugin.yaml"), []byte("id: acme/echo\n"), 0o644); err != nil {
			return nil, err
		}
	}
	return b.diags, nil
}

func (b *writeBox) Vet(context.Context, string) ([]launch.Diagnostic, error) {
	return []launch.Diagnostic{{Check: "3", Text: "the case stops the check after step 2"}}, nil
}

// A Python plugin holds plugin.toml and no plugin.yaml until aiops-sdk manifest writes it:
// plugin check --write asks the toolbox to generate the directory before step 1 reads it,
// step 2 generates again and reports the diagnostics, and a stale plugin.yaml is written
// again (ADR-061 decision 51; the first confirmation round of group 4).
func TestCheckWriteGeneratesAPythonPlugin(t *testing.T) {
	do := func(tb testing.TB) {
		sum := packSummary()
		sum.Runtimes = []string{"remote"}
		box := &writeBox{checkBox: checkBox{&packBox{sum: sum}}}
		l := Library{Box: box}
		dir := tb.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "plugin.toml"), []byte("manifestVersion = \"1.0\"\nid = \"acme/echo\"\n"), 0o644); err != nil {
			tb.Fatal(err)
		}
		check := func() def.CheckReport {
			tb.Helper()
			r, err := l.Check(tb.Context(), def.CheckRequest{Caller: caller(), Dir: dir, Write: true})
			if err != nil {
				tb.Fatalf("Check: %v", err)
			}
			return r
		}
		r := check()
		if got := steps(r); len(got) < 2 || got[0] != def.StepPass || got[1] != def.StepPass {
			tb.Fatalf("a fresh Python plugin under --write: %v; want steps 1 and 2 to pass", got)
		}
		if body, err := os.ReadFile(filepath.Join(dir, "plugin.yaml")); err != nil || string(body) != "id: acme/echo\n" {
			tb.Fatalf("--write wrote %q, %v; want the manifest that Generate writes", body, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte("id: stale\n"), 0o644); err != nil {
			tb.Fatal(err)
		}
		r = check()
		if got := steps(r); got[1] != def.StepPass {
			tb.Fatalf("a stale plugin.yaml under --write: %v; want step 2 to pass", got)
		}
		if body, err := os.ReadFile(filepath.Join(dir, "plugin.yaml")); err != nil || string(body) != "id: acme/echo\n" {
			tb.Errorf("a stale plugin.yaml after --write: %q, %v; want the manifest that Generate writes", body, err)
		}
		box.diags = []launch.Diagnostic{{Check: "2", File: "plugin.yaml", Text: "the generated half differs"}}
		r = check()
		if got := steps(r); got[1] != def.StepFail || len(r.Steps[1].Diagnostics) != 1 || r.Steps[1].Diagnostics[0].Text != "the generated half differs" {
			tb.Errorf("--write with a diagnostic of Generate: %v, %+v; want step 2 to fail with it", got, r.Steps[1])
		}
	}
	do(t)
}
