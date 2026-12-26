// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/connector"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/conformance"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
)

// checked is what plugin check --json prints.
type checked struct {
	Steps []struct {
		N           int
		Name        string
		Outcome     string
		Diagnostics []struct{ Text string }
	}
}

func (d *desk) checks(dir string, args ...string) (r checked, failed []string) {
	d.Helper()
	got := d.run(dir, append([]string{"plugin", "check", "--json"}, args...)...)
	if err := json.Unmarshal([]byte(got.Out), &r); err != nil || len(r.Steps) != 8 {
		d.Fatalf("plugin check: exit %d, %v\n%s\n%s", got.Code, err, got.Out, got.ErrOut)
	}
	for _, x := range r.Steps[4].Diagnostics {
		if id, ok := strings.CutSuffix(x.Text, ": the obligation failed"); ok {
			failed = append(failed, id)
		}
	}
	return r, failed
}

// passes holds a report to one whose steps all pass, but for those that do not apply or, of code, that a
// machine without a container runtime leaves out.
func (d *desk) passes(r checked, not ...int) {
	d.Helper()
	for _, s := range r.Steps {
		if slices.Contains(not, s.N) != (s.Outcome == "not applicable") || s.Outcome != "pass" && s.Outcome != "not applicable" {
			d.Errorf("step %d, %s, is %s: %+v", s.N, s.Name, s.Outcome, s.Diagnostics)
		}
	}
	if d.Failed() {
		d.FailNow()
	}
}

// replaces makes the directory of a template that of the example at from: the files that the author writes, and
// none that he deletes. It returns the files of the template that stayed as they were.
func (d *desk) replaces(dir, from string, edit func(name string, b []byte) []byte) (kept []string) {
	d.Helper()
	before := map[string]string{}
	each := func(root string, do func(name string, b []byte) error) {
		if err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			name, _ := filepath.Rel(root, p)
			return do(filepath.ToSlash(name), b)
		}); err != nil {
			d.Fatal(err)
		}
	}
	each(dir, func(name string, b []byte) error { before[name] = string(b); return nil })
	if err := os.RemoveAll(dir); err != nil {
		d.Fatal(err)
	}
	each(from, func(name string, b []byte) error {
		b = edit(name, b)
		if b == nil {
			return nil
		}
		if before[name] == string(b) {
			kept = append(kept, name)
		}
		to := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		return os.WriteFile(to, b, 0o644)
	})
	return kept
}

// reference is the directory of the reference pack, a data pack for a logs store outside the default stack, and
// listed what its manifest says, which an entry of an index repeats.
func reference() string { return filepath.Join(repo(), "examples", "reference-pack") }

type listed struct {
	ID, Version, Title, Description, License, Source string
	Publisher                                        struct{ ID string }
	Support                                          struct{ URL string }
	Requires                                         struct {
		Definitions map[string][]string
	}
	Integrates []map[string]any
}

func (l listed) name() string { _, name, _ := strings.Cut(l.ID, "/"); return name }

func thePack(t *testing.T) (l listed) {
	t.Helper()
	if err := yaml.Unmarshal([]byte(exitenv.Read(t, filepath.Join(reference(), "plugin.yaml"))), &l); err != nil || l.name() == "" || len(l.Integrates) != 1 {
		t.Fatalf("the manifest of the reference pack: %+v, %v", l, err)
	}
	return l
}

// TestLegC1 is leg C1, a data pack (docs/architecture/00-decisions.md section 7.1): with the aiopsctl of the
// release and nothing else on the PATH, a contributor makes a pack from the template, fills it as the reference
// pack of examples/ is, checks, packs, signs and pushes it; and an operator who trusts him installs it into
// aiops-only with no rebuild and enables its row. plugin check runs the script of leg B on the recording of the
// pack, and plugin verify runs it again on what the operator pulled.
func TestLegC1(t *testing.T) {
	r := theRelease(t)
	author, op := newDesk(t, r, ""), newDesk(t, r, "")
	pack := thePack(t)
	author.does("", "plugin", "new", "connector", pack.ID, "--plugin", "aiops/tool-mcp")
	dir := filepath.Join(author.work, pack.name())
	if first, failed := author.checks(dir); first.Steps[4].Outcome != "fail" || !slices.Equal(failed, tools.Obligations) {
		t.Errorf("the work list of a fresh pack has step 5 as %s with %q, want one line for each of %q", first.Steps[4].Outcome, failed, tools.Obligations)
	}
	author.replaces(dir, reference(), func(_ string, b []byte) []byte { return b })
	full, _ := author.checks(dir)
	author.passes(full, 4, 6) // a pack has no test of its own, and its effects are its word

	author.does("", "key", "generate", "author")
	author.does(dir, "plugin", "pack", "--out", filepath.Join(author.work, "artifact"))
	author.does("", "plugin", "sign", "--key", "author.key", "--out", "artifact")
	spec := author.does("", "plugin", "push", ocitest.New(t, ocitest.Options{}).Host+"/"+pack.name(), "--out", "artifact")

	key := filepath.Join(op.work, "author.pub")
	exitenv.Write(t, key, exitenv.Read(t, filepath.Join(author.work, "author.pub")))
	if r := op.run("", "plugin", "install", spec, "--profile", connector.Profile); r.Code != 1 || !slices.Equal(exitenv.DeniedChecks(r.Out+r.ErrOut), []int{5}) {
		t.Errorf("an operator who trusts nobody installs the pack: exit %d\n%s", r.Code, r.ErrOut)
	}
	op.does("", "trust", "add", key, "--ids", "example/*")
	op.does("", "plugin", "install", spec, "--profile", connector.Profile)
	op.does("", "plugin", "enable", pack.name()+":logs", "--profile", connector.Profile)
	if dump := op.does("", "profile", "render", "--profile", connector.Profile, "--dump"); !strings.Contains(dump, "row "+pack.name()+":logs plugin=aiops/tool-mcp enabled=true") {
		t.Errorf("the profile has no enabled row of the pack:\n%s", dump)
	}
	if said := op.does("", "plugin", "verify", spec); !strings.Contains(said, "connector scenario") {
		t.Errorf("plugin verify ran no connector scenario:\n%s", said)
	}
}

// sample is the module of contrib/ whose code a contributor writes in leg C2, and as what he names it.
const (
	sample       = "contrib/signal-ingest-sample"
	sampleID     = "acme/signal-ingest-sample"
	sampleModule = "example.com/acme/signal-ingest-sample"
	sampleRow    = "signal-ingest-sample"
)

// TestLegC2 is leg C2, code (docs/architecture/00-decisions.md section 7.1): with the SDK, the aiopsctl of the
// release and a Go toolchain, and no copy of this repository, a contributor makes a signals contribution from the
// template for a sender that repeats after a 5xx alone. It passes plugin check, enters a distribution of a site
// by dist build, dist sign and dist use, and the server of that distribution reads an alarm of the sender into
// one incident on the service that the alarm names. The code is that of contrib/signal-ingest-sample, which
// make contrib holds under its contrib id as the pull request does, and which aiops-contrib ships disabled.
func TestLegC2(t *testing.T) {
	r := theRelease(t)
	src := filepath.Join(t.TempDir(), "modules")
	modsrc.LinkTree(t, r.src, src)
	goroot := goEnv(t, "GOROOT")
	author := newDesk(t, r, filepath.Join(goroot, "bin")+":/usr/local/bin:/usr/bin:/bin", "GOPROXY=file://"+src, "GOSUMDB=off", "GOTOOLCHAIN=local",
		"GOFLAGS=-mod=mod -modcacherw", "GOMODCACHE="+t.TempDir(), "GOCACHE="+goEnv(t, "GOCACHE"))

	author.does("", "plugin", "new", "signals", sampleID, "--lang", "go")
	dir := filepath.Join(author.work, sampleRow)
	template := exitenv.Read(t, filepath.Join(dir, "go.mod"))
	if strings.Contains(template, "replace") || strings.Contains(template, "aiops-platform ") {
		t.Fatalf("the template needs a copy of this repository:\n%s", template)
	}
	author.run(dir, "plugin", "check", "--write") // which finds the stub, and writes the generated half
	// The module source has what a build needs, and not the tests of a dependency, which tidy asks for too: -e.
	author.does(dir, filepath.Join(goroot, "bin", "go"), "mod", "tidy", "-e")
	if first, failed := author.checks(dir); first.Steps[4].Outcome != "fail" || len(failed) == 0 || !contains(signals.Obligations, failed) {
		t.Errorf("the work list of a fresh contribution has step 5 as %s with %q, want lines of %q", first.Steps[4].Outcome, failed, signals.Obligations)
	}
	author.replaces(dir, filepath.Join(repo(), filepath.FromSlash(sample)), func(name string, b []byte) []byte {
		if name == "go.sum" {
			return nil
		}
		if name == "go.mod" {
			return []byte(template)
		}
		return []byte(strings.NewReplacer("github.com/mutex-solutions/aiops-platform/"+sample, sampleModule, sample, sampleID, "publisher: {id: contrib}", "publisher: {id: acme}").Replace(string(b)))
	})
	author.does(dir, "plugin", "check", "--write")
	author.does(dir, filepath.Join(goroot, "bin", "go"), "mod", "tidy", "-e")
	full, _ := author.checks(dir)
	author.passes(full, 6, 8)

	author.does("", "key", "generate", "author")
	author.does(dir, "plugin", "pack", "--out", filepath.Join(author.work, "artifact"))
	author.does("", "plugin", "sign", "--key", "author.key", "--out", "artifact")
	reg := ocitest.New(t, ocitest.Options{})
	spec := author.does("", "plugin", "push", reg.Host+"/"+sampleID, "--out", "artifact")
	modsrc.Zip(t, src, sampleModule, "v0.1.0", dir)

	// The site. Its builder reads the modules from a directory, as an air-gapped one does (ADR-044 decision 7).
	op := newDesk(t, r, "", "GOPROXY=file://"+src, "XDG_CACHE_HOME="+t.TempDir())
	exitenv.Write(t, filepath.Join(op.work, "author.pub"), exitenv.Read(t, filepath.Join(author.work, "author.pub")))
	op.does("", "trust", "add", "author.pub", "--ids", "acme/*", "--runtimes", "inproc")
	op.does("", "key", "generate", "site")
	op.does("", "trust", "add", "site.pub", "--distribution")
	lines := op.run("", "plugin", "install", spec, "--profile", connector.Profile)
	if lines.Code != 1 || !strings.Contains(lines.ErrOut, "rebuild-required") {
		t.Fatalf("the install of code answers exit %d\n%s\n%s", lines.Code, lines.Out, lines.ErrOut)
	}
	of := ""
	for _, d := range exitenv.PushLayout(t, filepath.Join(r.dir, "image"), reg.Host+"/aiops/release") {
		if m := exitenv.ManifestOf(t, filepath.Join(r.dir, "image"), d); m.Subject != nil && m.ArtifactType == "application/vnd.aiops.distribution.v1" && len(m.Annotations) > 0 {
			of = reg.Host + "/aiops/release@" + d.Digest.String()
		}
	}
	if of == "" {
		t.Fatal("the layout of the release holds no release artifact")
	}
	exitenv.Write(t, filepath.Join(op.work, "dist.yaml"), "release: "+of+"\n"+lines.Out)
	began := time.Now()
	made := op.run("", "dist", "build", "dist.yaml", "--modcache", src, "--builder", "local")
	if made.Code != 0 {
		t.Fatalf("dist build: exit %d\n%s", made.Code, made.ErrOut)
	}
	exitenv.Passed(t, made, sampleModule)
	t.Logf("dist build took %s", time.Since(began).Round(time.Second))
	image := filepath.Join(op.work, "build", "image")
	op.does("", "dist", "sign", image, "--key", "site.key")
	op.does("", "dist", "use", image)

	op.ctl = filepath.Join(op.work, "build", "aiopsctl", "aiopsctl") // that of the site
	op.does("", "plugin", "install", spec, "--profile", connector.Profile)
	op.does("", "plugin", "enable", sampleRow+":"+sampleRow, "--profile", connector.Profile)
	op.delivers(filepath.Join(op.work, "build", "aiops", "aiops"))
}

func contains(all, some []string) bool {
	return !slices.ContainsFunc(some, func(s string) bool { return !slices.Contains(all, s) })
}
