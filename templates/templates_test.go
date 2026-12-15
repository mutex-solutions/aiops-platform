// SPDX-License-Identifier: Apache-2.0

package templates_test

import (
	"errors"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/templates"
)

// The files of the Go template (07-c4-plugin-sdk.md:1551-1559; ADR-060 decision 24):
// the Spec in plugin.go, one stub per method under internal/, the suite and a solo test
// in plugin_test.go, fixtures/, the hand-written half of plugin.yaml, one disabled row in
// bundle.yaml, README.md, LICENSE, go.mod and a CI workflow. plugin check --write writes
// the generated half and the two generated tests.
var goFiles = map[string][]string{
	"echoers":  {"internal/echo/echo.go", "fixtures/echoers/README.md"},
	"stampers": {"internal/stamp/stamp.go", "fixtures/stampers/README.md"},
	"commands": {"internal/command/command.go", "fixtures/commands/README.md", "fixtures/commands/run.json", "fixtures/commands/cancel.json"},
}

var common = []string{"plugin.go", "plugin_test.go", "plugin.yaml", "bundle.yaml", "README.md", "LICENSE", "go.mod", ".github/workflows/check.yml"}

func TestGoTemplates(t *testing.T) {
	if !slices.Equal(templates.Registries, []string{"commands", "echoers", "stampers"}) {
		t.Errorf("Registries = %v, want a Go template for each registry of S2a", templates.Registries)
	}
	for reg, own := range goFiles {
		d, err := templates.NewData("acme/echo-loud", "v0.3.0", false)
		if err != nil {
			t.Fatal(err)
		}
		files, err := templates.Render(reg, d)
		if err != nil {
			t.Fatalf("%s: %v", reg, err)
		}
		want := slices.Sorted(slices.Values(append(slices.Clone(common), own...)))
		if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, want) {
			t.Errorf("%s writes %v, want %v", reg, got, want)
		}
		for name, b := range files {
			if !strings.HasSuffix(name, ".go") {
				continue
			}
			if _, err := parser.ParseFile(token.NewFileSet(), name, b, parser.AllErrors); err != nil {
				t.Errorf("%s/%s does not parse: %v", reg, name, err)
			}
			if f, err := format.Source(b); err != nil || string(f) != string(b) {
				t.Errorf("%s/%s is not gofmt-formatted", reg, name)
			}
		}
		for _, w := range []string{"id: acme/echo-loud", "publisher: {id: acme}", "license: Apache-2.0", "runtimes: [inproc]", "scope: [process]"} {
			if !strings.Contains(string(files["plugin.yaml"]), w) {
				t.Errorf("%s: plugin.yaml lacks %q:\n%s", reg, w, files["plugin.yaml"])
			}
		}
		if strings.Contains(string(files["plugin.yaml"]), "requires:") {
			t.Errorf("%s: plugin.yaml holds a generated field; plugin check --write writes them", reg)
		}
		if !strings.Contains(string(files["bundle.yaml"]), "plugin: acme/echo-loud") || !strings.Contains(string(files["bundle.yaml"]), "enabled: false") {
			t.Errorf("%s: bundle.yaml is not one disabled row of the plugin:\n%s", reg, files["bundle.yaml"])
		}
		for _, w := range []string{"module example.com/acme/echo-loud", "github.com/mutex-solutions/aiops-platform/sdk v0.3.0", "github.com/mutex-solutions/aiops-platform/sdk/testkit v0.3.0"} {
			if !strings.Contains(string(files["go.mod"]), w) {
				t.Errorf("%s: go.mod lacks %q:\n%s", reg, w, files["go.mod"])
			}
		}
		if strings.Contains(string(files["go.mod"]), "replace") {
			t.Errorf("%s: go.mod holds a replace line", reg)
		}
		if !strings.Contains(string(files[".github/workflows/check.yml"]), "aiopsctl plugin check ./") {
			t.Errorf("%s: the workflow does not run the check", reg)
		}
		if !strings.Contains(string(files["README.md"]), "-race") {
			t.Errorf("%s: the README does not say that T1 runs under -race, with cgo and a C compiler", reg)
		}
		if !strings.Contains(string(files["LICENSE"]), "Apache License") {
			t.Errorf("%s: LICENSE is not Apache-2.0", reg)
		}
	}
}

// --contrib writes the owner contrib and a module of its own under contrib/ of this
// repository (08-profiles-roadmap-adrs.md:407; ADR-048 decision 23).
func TestContrib(t *testing.T) {
	d, err := templates.NewData("acme/echo-loud", "v0.3.0", true)
	if err != nil {
		t.Fatal(err)
	}
	files, err := templates.Render("echoers", d)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "contrib/echo-loud" || !strings.Contains(string(files["plugin.yaml"]), "id: contrib/echo-loud") ||
		!strings.Contains(string(files["go.mod"]), "module github.com/mutex-solutions/aiops-platform/contrib/echo-loud") {
		t.Errorf("contrib: %+v\n%s\n%s", d, files["plugin.yaml"], files["go.mod"])
	}
}

// With --contrib the Python package name is derived from the plugin id after the
// owner becomes contrib, as the package name rule of ADR-061 decision 51 reads: the
// id contrib/echo-loud gives contrib_echo_loud.
func TestContribPythonPackage(t *testing.T) {
	d, err := templates.NewData("acme/echo-loud", "v0.3.0", true)
	if err != nil {
		t.Fatal(err)
	}
	if d.PyPackage != "contrib_echo_loud" {
		t.Errorf("PyPackage = %q, want contrib_echo_loud", d.PyPackage)
	}
	d.Lang = "python"
	files, err := templates.Render("echoers", d)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := files["contrib_echo_loud/__main__.py"]; !ok {
		t.Errorf("the Python template of contrib/echo-loud writes %v, want contrib_echo_loud/__main__.py", slices.Sorted(maps.Keys(files)))
	}
}

// remoteData returns the data of the remote Go form of the plugin id.
func remoteData(t testing.TB, id string, contrib bool) templates.Data {
	d, err := templates.NewData(id, "v0.3.0", contrib)
	if err != nil {
		t.Fatal(err)
	}
	d.Remote = true
	return d
}

// The remote Go form of plugin new (ADR-061 decisions 50, 51 and 75; G3-D17): for each
// registry whose definition is marked contrib, the files of the Go template, and
// cmd/<name>/main.go, which serves the package's Plugin through sdk/remotehost with the
// generated adapter of the registry and the version of plugin.yaml as a constant, and
// Containerfile, from no base image; plugin.go embeds plugin.yaml under the marker of
// plugin vet; plugin.yaml lists the runtime remote with the entrypoint ./<name>; go.mod
// also requires the two remote modules; and the README tells the author to name a
// repository that is kept for smoke. --contrib writes the contrib owner and module. A
// registry with no remote contribution has no remote form, and the error names the
// forms that exist.
func TestRemoteGoForm(t *testing.T) {
	for _, reg := range templates.Registries {
		src, err := os.ReadFile(filepath.Join("..", "sdk", "def", reg, "v0", "definition.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		contrib := strings.Contains(string(src), "\nremote: contrib\n")
		t.Run(reg, func(t *testing.T) {
			files, err := templates.Render(reg, remoteData(t, "acme/echo-loud", false))
			if !contrib {
				if err == nil || !strings.Contains(err.Error(), "echoers and stampers") {
					t.Errorf("%s, with no remote contribution: %d files, %v; want an error that names the remote forms", reg, len(files), err)
				}
				return
			}
			if err != nil {
				t.Fatalf("%s: %v", reg, err)
			}
			want := slices.Sorted(slices.Values(append(slices.Concat(common, goFiles[reg]), "cmd/echo-loud/main.go", "Containerfile")))
			if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, want) {
				t.Errorf("%s writes %v, want %v", reg, got, want)
			}
			for name, b := range files {
				if !strings.HasSuffix(name, ".go") {
					continue
				}
				if f, err := format.Source(b); err != nil || string(f) != string(b) {
					t.Errorf("%s/%s does not parse or is not gofmt-formatted: %v\n%s", reg, name, err, b)
				}
			}
			for file, ws := range map[string][]string{
				"plugin.yaml":           {"id: acme/echo-loud", "version: 0.1.0", "runtimes: [remote]\nentrypoint: ./echo-loud\n", "scope: [process]"},
				"go.mod":                {"/sdk v0.3.0", "/sdk/kernel v0.3.0", "/sdk/testkit v0.3.0", "/sdk/remote v0.3.0", "/sdk/remotehost v0.3.0"},
				"plugin.go":             {"import (\n\t_ \"embed\"\n", "//go:embed plugin.yaml\n//kernelcheck:allow-var ", "var Manifest []byte"},
				"cmd/echo-loud/main.go": {"package main", `const version = "0.1.0"`, `"github.com/mutex-solutions/aiops-platform/sdk/remotehost"`, `"github.com/mutex-solutions/aiops-platform/sdk/remote/def/` + reg + `/v0"`, "signal.NotifyContext(", "remotehost.Serve(ctx, plug.Plugin, version, plug.Manifest, remote" + reg + ".Adapter)", "os.Exit(1)"},
				"Containerfile":         {"FROM scratch\nCOPY echo-loud /echo-loud\nWORKDIR /\n"},
				"README.md":             {"--runtime remote", "kept for smoke", "Containerfile"},
				"bundle.yaml":           {"plugin: acme/echo-loud", "enabled: false"},
			} {
				for _, w := range ws {
					if !strings.Contains(string(files[file]), w) {
						t.Errorf("%s: %s lacks %q:\n%s", reg, file, w, files[file])
					}
				}
			}
			if strings.Contains(string(files["plugin.yaml"]), "inproc") || strings.Contains(string(files["plugin.yaml"]), "requires:") {
				t.Errorf("%s: plugin.yaml lists inproc or holds a generated field:\n%s", reg, files["plugin.yaml"])
			}
		})
	}
	t.Run("contrib", func(t *testing.T) {
		files, err := templates.Render("echoers", remoteData(t, "acme/echo-loud", true))
		if err != nil || !strings.Contains(string(files["plugin.yaml"]), "id: contrib/echo-loud") ||
			!strings.Contains(string(files["go.mod"]), "module github.com/mutex-solutions/aiops-platform/contrib/echo-loud") ||
			!strings.Contains(string(files["cmd/echo-loud/main.go"]), `plug "github.com/mutex-solutions/aiops-platform/contrib/echo-loud"`) {
			t.Errorf("the remote Go form with --contrib: %v\n%s\n%s", err, files["plugin.yaml"], files["go.mod"])
		}
	})
	// The in-process form is unchanged: no main, no build file and no embed.
	d, _ := templates.NewData("acme/echo-loud", "v0.3.0", false)
	inproc, ierr := templates.Render("echoers", d)
	if _, ok := inproc["Containerfile"]; ierr != nil || ok || strings.Contains(string(inproc["plugin.go"]), "embed") {
		t.Errorf("the in-process form of echoers: %d files, %v; want no Containerfile and no embed", len(inproc), ierr)
	}
}

// The connector template writes a pack with no code: runtimes: [], a README, LICENSE,
// fixtures/README.md and the workflow; plugin new writes its bundle from the release
// (ADR-047 decision 12).
func TestConnectorTemplate(t *testing.T) {
	d, err := templates.NewData("acme/connector-example", "v0.3.0", false)
	if err != nil {
		t.Fatal(err)
	}
	files, err := templates.Render("connector", d)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".github/workflows/check.yml", "LICENSE", "README.md", "fixtures/README.md", "plugin.yaml"}
	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, want) {
		t.Errorf("connector writes %v, want %v", got, want)
	}
	if !strings.Contains(string(files["plugin.yaml"]), "runtimes: []") {
		t.Errorf("plugin.yaml of a pack:\n%s", files["plugin.yaml"])
	}
}

// The connector template reads neither the language nor the runtime: Render writes the
// same bytes for a language or a runtime value as for the default, while a code registry
// still refuses them (ADR-061 decision 50).
func TestConnectorTemplateReadsNoLanguageOrRuntime(t *testing.T) {
	base, err := templates.NewData("acme/connector-example", "v0.3.0", false)
	if err != nil {
		t.Fatal(err)
	}
	want, err := templates.Render(templates.Connector, base)
	if err != nil {
		t.Fatal(err)
	}
	expectfail.Run(t, "the connector template refuses a language or runtime value and renders different bytes", func(t testing.TB) {
		for _, c := range []struct {
			lang   string
			remote bool
		}{
			{"python", false},
			{"python", true},
			{"rust", false},
			{"go", true},
		} {
			d := base
			d.Lang, d.Remote = c.lang, c.remote
			files, err := templates.Render(templates.Connector, d)
			if err != nil || !reflect.DeepEqual(files, want) {
				t.Errorf("Render(connector, lang %q, remote %t) = %d files, %v; want the connector files of the default form", c.lang, c.remote, len(files), err)
			}
		}
	})
	for _, c := range []struct {
		registry string
		lang     string
		remote   bool
	}{
		{"echoers", "rust", false},
		{"commands", "python", false},
		{"commands", "go", true},
	} {
		d := base
		d.Lang, d.Remote = c.lang, c.remote
		if _, err := templates.Render(c.registry, d); err == nil {
			t.Errorf("Render(%s, lang %q, remote %t) = nil error; want a refusal", c.registry, c.lang, c.remote)
		}
	}
}

// The workflow of a generated plugin, its steps run as a runner runs them on a machine
// with no aiopsctl on PATH, fails before plugin check with exit 1 and a line that names
// the install of aiopsctl, and not with the 127 of a command not found
// (07-c4-plugin-sdk.md:1559).
func TestWorkflowNamesTheInstall(t *testing.T) {
	for _, reg := range []string{"echoers", templates.Connector} {
		d, err := templates.NewData("acme/echo-loud", "v0.3.0", false)
		if err != nil {
			t.Fatal(err)
		}
		files, err := templates.Render(reg, d)
		if err != nil {
			t.Fatal(err)
		}
		// The run of each step, a plain scalar on its line or a literal block below it.
		var runs []string
		lines := strings.Split(string(files[".github/workflows/check.yml"]), "\n")
		for i, l := range lines {
			indent, run, ok := strings.Cut(l, "run: ")
			if !ok || strings.Trim(indent, " -") != "" {
				continue
			}
			block := run == "|"
			for _, b := range lines[i+1:] {
				if !block || strings.TrimSpace(b) != "" && len(b)-len(strings.TrimLeft(b, " ")) <= len(indent) {
					break
				}
				run += "\n" + b
			}
			runs = append(runs, strings.TrimPrefix(run, "|"))
		}
		code, out := 0, []byte(nil)
		for _, run := range runs {
			cmd := exec.Command("/bin/bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", run)
			cmd.Dir, cmd.Env = t.TempDir(), []string{"PATH=/usr/bin:/bin"}
			out, err = cmd.CombinedOutput()
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
				break
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if code != 1 || !strings.Contains(string(out), "install") || !strings.Contains(string(out), "aiopsctl") {
			t.Errorf("%s: the workflow exits %d, printing %q; want exit 1 and a line that names the install of aiopsctl", reg, code, out)
		}
	}
}

// An unknown registry, a language other than Go, a malformed id and a reserved owner
// are refused.
func TestRefusals(t *testing.T) {
	d, _ := templates.NewData("acme/x", "v0.3.0", false)
	if _, err := templates.Render("tools", d); err == nil {
		t.Error("a registry with no template is rendered")
	}
	for _, id := range []string{"x", "Acme/x", "aiops/x", "contrib/x", "acme/"} {
		if _, err := templates.NewData(id, "v0.3.0", false); err == nil {
			t.Errorf("NewData(%q) = nil error", id)
		}
	}
}

// The Go package of a plugin is its name without hyphens, so a name that is a keyword of
// Go, as select or default, has no Go form that compiles: Render refuses the in-process
// and the remote Go form, naming the id, and the connector template, which writes no Go,
// renders it (ADR-061 decision 51).
func TestRefusesAKeywordOfGo(t *testing.T) {
	for _, name := range []string{"select", "default", "range", "go", "type"} {
		d, err := templates.NewData("acme/"+name, "v0.3.0", false)
		if err != nil {
			t.Fatal(err)
		}
		for _, remote := range []bool{false, true} {
			d.Remote = remote
			if _, err := templates.Render("echoers", d); err == nil || !strings.Contains(err.Error(), "acme/"+name) {
				t.Errorf("Render of the Go form of acme/%s, remote %t: %v; want a refusal that names the id", name, remote, err)
			}
		}
		d.Remote = false
		if _, err := templates.Render(templates.Connector, d); err != nil {
			t.Errorf("Render of the connector template of acme/%s: %v", name, err)
		}
	}
}

// The package name main names no import, so a Go form whose package name is main, as
// acme/main or acme/ma-in, does not build: Render refuses it beside the keyword guard,
// naming the id and the reason, and the connector template, which writes no Go, renders
// it (ADR-061 decision 51).
func TestRefusesThePackageMain(t *testing.T) {
	for _, id := range []string{"acme/main", "acme/ma-in"} {
		d, err := templates.NewData(id, "v0.3.0", false)
		if err != nil {
			t.Fatal(err)
		}
		for _, remote := range []bool{false, true} {
			d.Remote = remote
			if _, err := templates.Render("echoers", d); err == nil || !strings.Contains(err.Error(), id) || !strings.Contains(err.Error(), "main") {
				t.Errorf("Render of the Go form of %s, remote %t: %v; want a refusal that names the id and main", id, remote, err)
			}
		}
		d.Remote = false
		if _, err := templates.Render(templates.Connector, d); err != nil {
			t.Errorf("Render of the connector template of %s: %v", id, err)
		}
	}
}

// The Go tool builds no file of a template: every embedded file but the package's own
// carries the suffix .tmpl (07-c4-plugin-sdk.md:1549).
func TestNoTemplateFileIsGo(t *testing.T) {
	err := fs.WalkDir(templates.FS, ".", func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() && !strings.HasSuffix(p, ".tmpl") {
			t.Errorf("%s does not end in .tmpl", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A Go plugin and a connector have no test of the template to run: the check workflow of
// neither runs pytest, and only the Python form's does (ADR-061 decision 51, the first
// confirmation round's repair; ADR-060 decision 24).
func TestTheWorkflowRunsNoTestOutsideThePythonForm(t *testing.T) {
	for _, reg := range append(slices.Clone(templates.Registries), templates.Connector) {
		d, err := templates.NewData("acme/echo-loud", "v0.3.0", false)
		if err != nil {
			t.Fatal(err)
		}
		files, err := templates.Render(reg, d)
		if err != nil {
			t.Fatalf("%s: %v", reg, err)
		}
		if w := string(files[".github/workflows/check.yml"]); strings.Contains(w, "pytest") {
			t.Errorf("the %s workflow runs pytest:\n%s", reg, w)
		}
	}
}
