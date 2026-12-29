// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/connector"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/conformance"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/conformance"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// reference is the reference pack of the first release (00-decisions.md section 7.1, leg C1).
var reference = filepath.Join(repo(), "examples", "reference-pack")

func repo() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

// compiled is the suites/ that a release build embeds in its aiopsctl, as far as a connector pack runs it: the
// binaries are compiled from what the builder writes for the instantiable plugins of the release.
var compiled struct {
	sync.Once
	dir string
	err error
}

func suites(t *testing.T) fs.FS {
	t.Helper()
	compiled.Do(func() {
		if compiled.dir, compiled.err = os.MkdirTemp("", "aiops-suites-"); compiled.err == nil {
			compiled.err = compile(compiled.dir)
		}
	})
	if compiled.err != nil {
		t.Fatal(compiled.err)
	}
	return os.DirFS(compiled.dir)
}

type failure string

func (f failure) Error() string { return string(f) }

func compile(out string) error {
	var plugins []builder.SuitePlugin
	for _, name := range []string{"notifier-webhook", "signal-ingest-generic-json", "tool-mcp"} {
		data, err := os.ReadFile(filepath.Join(repo(), "plugins", name, "plugin.yaml"))
		if err != nil {
			return err
		}
		m, err := boot.ReadManifest(name+"/plugin.yaml", data, boot.ManifestLenient)
		if err != nil {
			return err
		}
		plugins = append(plugins, builder.SuitePluginOf(dist.ModulePath+"/plugins/"+name, "Plugin", m))
	}
	revisions := map[string]int{}
	for _, reg := range []string{"notifiers", "signals", "tools"} {
		src, err := os.ReadFile(filepath.Join(repo(), "sdk", "def", reg, "v0", "definition.yaml"))
		if err != nil {
			return err
		}
		d, err := plugingen.ParseDefinition(dist.ModulePath+"/sdk/def/"+reg+"/v0", src)
		if err != nil {
			return err
		}
		revisions[reg] = d.Suite
	}
	files := builder.SuitesGo(revisions, plugins)
	for reg := range revisions {
		src, ok := files["suites/"+reg+"/suite_test.go"]
		if !ok {
			return failure("a release embeds no suite of " + reg + " for the rows of a pack")
		}
		// The file enters the module as an overlay, in a directory of its own.
		file, overlay := filepath.Join(out, reg+"_test.go"), filepath.Join(out, reg+".json")
		replace, err := json.Marshal(map[string]any{"Replace": map[string]string{filepath.Join(repo(), "test", "connector", "zz-"+reg, "zz_test.go"): file}})
		if err != nil {
			return err
		}
		for f, b := range map[string][]byte{file: src, overlay: replace} {
			if err := os.WriteFile(f, b, 0o644); err != nil {
				return err
			}
		}
		cmd := exec.Command("go", "test", "-c", "-vet=off", "-overlay", overlay, "-o", filepath.Join(out, "suites", reg+".test"), "./test/connector/zz-"+reg)
		cmd.Dir = repo()
		if b, err := cmd.CombinedOutput(); err != nil {
			return failure("go test -c of the suite of " + reg + ": " + err.Error() + "\n" + string(b))
		}
	}
	return nil
}

func TestMain(m *testing.M) {
	code := m.Run()
	if compiled.dir != "" {
		_ = os.RemoveAll(compiled.dir)
	}
	os.Exit(code)
}

// needsDatabase skips a case that boots the server where nobody gave it one.
func needsDatabase(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if dsn == "" {
		t.Skip("AIOPS_TEST_DSN is unset: the connector scenario boots the server on PostgreSQL")
	}
	return dsn
}

// desk is where an author or an operator types: a directory, and a home that trusts the release.
type desk struct {
	*testing.T
	work, home string
	release    *boot.Release
}

func newDesk(t *testing.T) *desk {
	t.Helper()
	_, signed, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	d := &desk{T: t, work: t.TempDir(), home: t.TempDir()}
	trusted.Write(t, d.home, signed)
	return d
}

type distribution struct {
	reg    boot.Registry
	signed []byte
	limits boot.Limits
}

// loaded is the one module table of this process, as a binary has one for all that it does.
var loaded = sync.OnceValues(func() (d distribution, err error) {
	d.reg, d.signed, d.limits, err = dist.Load()
	return d, err
})

// run runs the aiopsctl of the release in dir, with the suites that a release build gives it.
func (d *desk) run(dir string, args ...string) (code int, out, errOut string) {
	d.Helper()
	release, err := loaded()
	if err != nil {
		d.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code = aiopsctl.Run(d.Context(), args, aiopsctl.Process{In: strings.NewReader(""), Out: &stdout, Err: &stderr, Dir: dir, Files: os.DirFS("/"),
		Environ: []string{"PWD=" + dir, "AIOPS_HOME=" + d.home, "AIOPS_KEY_PASSWORD=test"}},
		aiopsctl.Distribution{Registry: release.reg, Signed: release.signed, Release: d.release, Limits: release.limits, Shipped: dist.Shipped(), Suites: suites(d.T)})
	return code, stdout.String(), stderr.String()
}

func (d *desk) does(dir string, args ...string) string {
	d.Helper()
	code, out, errOut := d.run(dir, args...)
	if code != 0 {
		d.Fatalf("aiopsctl %q: exit %d\n%s\n%s", args, code, out, errOut)
	}
	return strings.TrimSpace(out)
}

// TestTheReferencePackIsGreenOnDSN: the pack of examples/reference-pack goes the whole way of leg C1 with
// aiopsctl alone, no toolchain and no container runtime: plugin check passes, and in it the suite of tools on
// its row and the connector scenario on its recording; it is packed, signed and pushed; and an operator who
// trusts its author installs it into aiops-only with no rebuild and enables its row.
func TestTheReferencePackIsGreenOnDSN(t *testing.T) {
	needsDatabase(t)
	d := newDesk(t)
	d.passes(d.checks(reference))

	d.does(d.work, "key", "generate", "author")
	d.does(d.work, "trust", "add", "author.pub", "--ids", "example/*")
	artifact := filepath.Join(d.work, "artifact")
	d.does(reference, "plugin", "pack", "--out", artifact)
	d.does(d.work, "plugin", "sign", "--key", "author.key", "--out", artifact)
	spec := d.does(d.work, "plugin", "push", ocitest.New(t, ocitest.Options{}).Host+"/connector-victorialogs", "--out", artifact)
	if saying := d.does(d.work, "plugin", "verify", spec); !strings.Contains(saying, "connector scenario") {
		t.Errorf("plugin verify ran no connector scenario:\n%s", saying)
	}
	d.does(d.work, "plugin", "install", spec, "--profile", "aiops-only")
	d.does(d.work, "plugin", "enable", "connector-victorialogs:logs", "--profile", "aiops-only")
	dump := d.does(d.work, "profile", "render", "--profile", "aiops-only", "--dump")
	if i := strings.Index(dump, "row connector-victorialogs:logs plugin=aiops/tool-mcp enabled=true"); i < 0 {
		t.Errorf("the profile has no enabled row of the pack:\n%s", dump)
	}
}

func TestContribReplayRequiresTheReleaseSignatureOnDSN(t *testing.T) {
	needsDatabase(t)
	d := newDesk(t)
	dir := edit(t, "plugin.yaml", "example/connector-victorialogs", "contrib/connector-victorialogs")
	file := filepath.Join(dir, "plugin.yaml")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.WriteFile(file, []byte(strings.Replace(string(b), "{id: example}", "{id: contrib}", 1)), 0o644),
		os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/mutex-solutions/aiops-platform/contrib/connector-victorialogs\n"), 0o644)); err != nil {
		t.Fatal(err)
	}
	// Packing must replay the draft without the private key of a release.
	layout := filepath.Join(d.work, "artifact")
	d.passes(d.checks(dir))
	d.does(dir, "plugin", "pack", "--out", layout)
	d.does(d.work, "key", "generate", "other")
	_, signed, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	d.release = trusted.Release(t, signed)
	other := filepath.Join(d.work, "other-artifact")
	if err := os.CopyFS(other, os.DirFS(layout)); err != nil {
		t.Fatal(err)
	}
	d.does(d.work, "plugin", "sign", "--key", "other.key", "--out", other)
	for _, artifact := range []string{layout, other} {
		if code, _, stderr := d.run(d.work, "plugin", "verify", artifact); code != 1 || !strings.Contains(stderr, "check 5") {
			t.Errorf("verify without the release signature: exit %d, %s", code, stderr)
		}
	}
	trusted.SignPack(t, layout)
	if out := d.does(d.work, "plugin", "verify", layout); !strings.Contains(out, "connector scenario") {
		t.Errorf("verify did not run the connector scenario: %s", out)
	}
}

// report is what plugin check --json prints.
type report struct {
	Steps []struct {
		N           int
		Name        string
		Outcome     string
		Diagnostics []struct {
			Text    string
			Warning bool
		}
	}
}

func (d *desk) checks(dir string, args ...string) (code int, r report, errOut string) {
	d.Helper()
	code, out, errOut := d.run(dir, append([]string{"plugin", "check", "--json"}, args...)...)
	if err := json.Unmarshal([]byte(out), &r); err != nil || len(r.Steps) != 8 {
		d.Fatalf("plugin check: exit %d, %v\n%s\n%s", code, err, out, errOut)
	}
	return code, r, errOut
}

// passes holds a report to a pack that passes: it has no test of its own, and what it says of its effects is
// its word, so steps 4 and 6 do not apply.
func (d *desk) passes(code int, r report, errOut string) {
	d.Helper()
	for _, s := range r.Steps {
		want := "pass"
		if s.N == 4 || s.N == 6 {
			want = "not applicable"
		}
		if s.Outcome != want {
			d.Errorf("step %d, %s, is %s: %+v; want %s", s.N, s.Name, s.Outcome, s.Diagnostics, want)
		}
	}
	if code != 0 || d.Failed() {
		d.Fatalf("plugin check: exit %d\n%s", code, errOut)
	}
}

// TestAPackOfEveryRowOnDSN: a pack may have a row of each instantiable plugin. Its alert comes in the generic
// form over its own row, its MCP server has no open licence, so the pack has the names of its tools and
// describes them itself, and the suites of the three registries run on the rows.
func TestAPackOfEveryRowOnDSN(t *testing.T) {
	needsDatabase(t)
	d, dir := newDesk(t), t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "every-row"))); err != nil {
		t.Fatal(err)
	}
	d.passes(d.checks(dir, "--write"))
	b, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	for _, name := range []string{"notifiers", "signals", "tools"} {
		if !strings.Contains(string(b), "\n    "+name+": [\"0.") {
			t.Errorf("plugin.yaml requires no %s: %v\n%s", name, err, b)
		}
	}
}

// TestAFreshPackIsAWorkList: plugin new connector against the release writes a row of each instantiable
// plugin, and plugin check of what it wrote passes the static steps and fails with one line per obligation
// of the registries that the rows feed (07-c4-plugin-sdk.md section 8.3).
func TestAFreshPackIsAWorkList(t *testing.T) {
	d := newDesk(t)
	d.does(d.work, "plugin", "new", "connector", "acme/connector-tickets")
	dir := filepath.Join(d.work, "connector-tickets")
	code, r, errOut := d.checks(dir)
	if code != 1 || r.Steps[0].Outcome != "pass" || r.Steps[1].Outcome != "pass" || r.Steps[2].Outcome != "pass" || r.Steps[4].Outcome != "fail" || r.Steps[7].Outcome != "skipped" {
		t.Fatalf("plugin check of a fresh pack: exit %d, %+v\n%s", code, r.Steps, errOut)
	}
	var got, said []string
	for _, x := range r.Steps[4].Diagnostics {
		if id, ok := strings.CutSuffix(x.Text, ": the obligation failed"); ok {
			got = append(got, id)
		} else {
			said = append(said, x.Text)
		}
	}
	if want := slices.Concat(notifiers.Obligations, signals.Obligations, tools.Obligations); !slices.Equal(got, want) {
		t.Errorf("step 5 fails with the obligations\n%q\nwant\n%q", got, want)
	}
	if len(said) == 0 || !strings.Contains(said[0], "fixtures/<system>-<version>/scenario.yaml") {
		t.Errorf("step 5 does not say what to record: %q", said)
	}
	readme, err := os.ReadFile(filepath.Join(dir, "fixtures", "README.md"))
	for _, w := range []string{"scenario.yaml", "alert-firing.json", "tool-list.json", "model.cassette.jsonl", "AIOPS_SNAPSHOT=record"} {
		if !strings.Contains(string(readme), w) {
			t.Errorf("the README of the fixtures names no %s: %v", w, err)
		}
	}
}

// TestTheLintOfAPack: step 3 of plugin check refuses what no replay would show.
func TestTheLintOfAPack(t *testing.T) {
	d := newDesk(t)
	for name, c := range map[string]struct{ file, old, new, says string }{
		"no digest":                    {"bundle.yaml", `        toolListDigest: "sha256:38f3`, `        # "sha256:38f3`, "has no toolListDigest"},
		"another digest":               {"bundle.yaml", "sha256:38f3", "sha256:48f3", "and that of fixtures/victorialogs-1.53.0/tool-list.json is sha256:38f3"},
		"a tool that is not there":     {"bundle.yaml", "allow: [query,", "allow: [tail,", "allows tail, which"},
		"a runbook that is not there":  {"bundle.yaml", "runbook: runbooks/host.md", "runbook: runbooks/nope.md", "the row logs names the runbook runbooks/nope.md, and content/ has no such file"},
		"a tool that writes":           {"fixtures/victorialogs-1.53.0/tool-list.json", `"name": "query"`, `"name": "delete_logs"`, `the row logs allows delete_logs, and its name has the word "delete"`},
		"text with no open licence":    {"plugin.yaml", "    license: Apache-2.0\n", "    license: LicenseRef-Mine\n", "integrates does not state an open licence"},
		"a credential in the content":  {"content/runbooks/host.md", "# Host runbook", "https://ann:hunter22@logs.example.com # Host runbook", "content/runbooks/host.md:1: it holds what looks like a credential"},
		"a plugin of the dashboard":    {"", "content/plugin.json", "{}", "a plugin.json of the dashboard server"},
		"text without its licence":     {"fixtures/victorialogs-1.53.0/LICENSE", "", "", "and no LICENSE with the text of its licence is beside it"},
		"a rule with no id":            {"", "content/rules/x.yaml", "groups: [{rules: [{alert: A, labels: {rule_pack: x, signal_type: down}}]}]", "the rule A has no label rule_id"},
		"a rule of no type of ours":    {"", "content/rules/x.yaml", "groups: [{rules: [{alert: A, labels: {rule_id: a, rule_pack: x, signal_type: odd}}]}]", `the rule A has the signal_type "odd"`},
		"a rule that records a series": {"", "content/rules/x.yaml", "groups: [{rules: [{record: a}]}]", ""},
	} {
		t.Run(name, func(t *testing.T) {
			d := &desk{T: t, work: d.work, home: d.home}
			var dir string
			if c.file != "" {
				if dir = edit(t, c.file, c.old, c.new); name == "a tool that writes" {
					b, err := os.ReadFile(filepath.Join(dir, "bundle.yaml"))
					if err == nil {
						err = os.WriteFile(filepath.Join(dir, "bundle.yaml"), []byte(strings.Replace(string(b), "allow: [query,", "allow: [delete_logs,", 1)), 0o644)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
			} else {
				dir = edit(t, "README.md", "#", "#")
				f := filepath.Join(dir, filepath.FromSlash(c.old))
				if err := errors.Join(os.MkdirAll(filepath.Dir(f), 0o755), os.WriteFile(f, []byte(c.new), 0o644)); err != nil {
					t.Fatal(err)
				}
			}
			if c.says == "" { // the steps behind it need a database
				if ds := connector.Lint(dir); len(ds) > 0 {
					t.Errorf("the lint refuses it: %+v", ds)
				}
				return
			}
			_, r, errOut := d.checks(dir)
			if s := r.Steps[2]; s.Outcome != "fail" || !slices.ContainsFunc(s.Diagnostics, func(x struct {
				Text    string
				Warning bool
			}) bool {
				return strings.Contains(x.Text, c.says)
			}) {
				t.Errorf("step 3 is %s: %+v; want a line that says %q\n%s", s.Outcome, s.Diagnostics, c.says, errOut)
			}
		})
	}
}
