// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/templates"
)

// Template answers the files of the template of a registry for a plugin id, and refuses
// a registry with no template, a language outside go and python, and python of a registry
// that has no Python form (ADR-060 decision 24; ADR-061 decision 51).
func TestTemplate(t *testing.T) {
	tl := Tools{SDK: "v0.3.0"}
	files, err := tl.Template(t.Context(), launch.TemplateRequest{Registry: "echoers", ID: "acme/echo", Lang: "go"})
	if err != nil || !strings.Contains(string(files["plugin.go"]), `const ID = "acme/echo"`) || !strings.Contains(string(files["go.mod"]), "sdk v0.3.0") {
		t.Fatalf("Template = %d files, %v", len(files), err)
	}
	files, err = tl.Template(t.Context(), launch.TemplateRequest{Registry: "connector", ID: "acme/connector-x"})
	if err != nil || !strings.Contains(string(files["plugin.yaml"]), "runtimes: []") {
		t.Errorf("the connector template: %v", err)
	}
	if files, err := tl.Template(t.Context(), launch.TemplateRequest{Registry: "echoers", ID: "acme/echo", Lang: "python"}); err != nil || !strings.Contains(string(files["plugin.toml"]), `entrypoint = "python -m acme_echo"`) {
		t.Errorf("Template of the Python form of echoers = %d files, %v", len(files), err)
	}
	for _, q := range []launch.TemplateRequest{{Registry: "tools", ID: "acme/x", Lang: "go"}, {Registry: "echoers", ID: "acme/x", Lang: "rust"},
		{Registry: "commands", ID: "acme/x", Lang: "python"}, {Registry: "echoers", ID: "x", Lang: "go"}} {
		if _, err := tl.Template(t.Context(), q); err == nil {
			t.Errorf("Template(%+v) = nil error", q)
		}
	}
}

// Template writes the remote Go form for the runtime remote of a registry marked contrib,
// and the in-process form for inproc or none; it refuses the remote form of commands,
// which has no remote contribution, and a runtime outside the two, and the connector
// template reads no runtime (ADR-061 decisions 50 and 51).
func TestTemplateOfTheRemoteGoForm(t *testing.T) {
	tl := Tools{SDK: "v0.3.0"}
	files, err := tl.Template(t.Context(), launch.TemplateRequest{Registry: "echoers", ID: "acme/echo", Lang: "go", Runtime: "remote"})
	if _, ok := files["cmd/echo/main.go"]; err != nil || !ok || !strings.Contains(string(files["plugin.yaml"]), "runtimes: [remote]") {
		t.Errorf("Template of the remote Go form of echoers = %d files, %v", len(files), err)
	}
	for _, q := range []launch.TemplateRequest{{Registry: "commands", ID: "acme/c", Lang: "go", Runtime: "remote"}, {Registry: "echoers", ID: "acme/w", Lang: "go", Runtime: "wasm"}} {
		if files, err := tl.Template(t.Context(), q); err == nil || !strings.Contains(err.Error(), q.Runtime) && !strings.Contains(err.Error(), q.Registry) {
			t.Errorf("Template(%+v) = %d files, %v; want an error that names the runtime or the registry", q, len(files), err)
		}
	}
	for _, q := range []launch.TemplateRequest{{Registry: "echoers", ID: "acme/echo", Lang: "go"}, {Registry: "echoers", ID: "acme/echo", Lang: "go", Runtime: "inproc"}} {
		files, err := tl.Template(t.Context(), q)
		if _, ok := files["cmd/echo/main.go"]; err != nil || ok || !strings.Contains(string(files["plugin.yaml"]), "runtimes: [inproc]") {
			t.Errorf("Template(%+v) = %d files, %v; want the in-process form", q, len(files), err)
		}
	}
	if files, err := tl.Template(t.Context(), launch.TemplateRequest{Registry: "connector", ID: "acme/connector-x", Runtime: "remote"}); err != nil || !strings.Contains(string(files["plugin.yaml"]), "runtimes: []") {
		t.Errorf("the connector template with a runtime: %v", err)
	}
}

// A connector pack reads neither the language nor the runtime: Tools.Template writes the
// same files for any language or runtime value, while a code registry refuses a language
// or runtime outside its forms (ADR-061 decision 50).
func TestTemplateConnectorReadsNoLanguageOrRuntime(t *testing.T) {
	tl := Tools{SDK: "v0.3.0"}
	want, err := tl.Template(t.Context(), launch.TemplateRequest{Registry: templates.Connector, ID: "acme/pack-x"})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []launch.TemplateRequest{
		{Lang: "python"},
		{Lang: "python", Runtime: "inproc"},
		{Lang: "python", Runtime: "remote"},
		{Lang: "go", Runtime: "remote"},
		{Lang: "rust"},
		{Runtime: "wasm"},
	} {
		q.Registry, q.ID = templates.Connector, "acme/pack-x"
		files, err := tl.Template(t.Context(), q)
		if err != nil || !reflect.DeepEqual(files, want) {
			t.Errorf("Template(%+v) = %d files, %v; want the connector files of the default form", q, len(files), err)
		}
	}
	for _, q := range []launch.TemplateRequest{
		{Registry: "echoers", ID: "acme/pack-x", Lang: "rust"},
		{Registry: "commands", ID: "acme/pack-x", Lang: "python"},
		{Registry: "echoers", ID: "acme/pack-x", Lang: "go", Runtime: "wasm"},
		{Registry: "commands", ID: "acme/pack-x", Lang: "go", Runtime: "remote"},
	} {
		if _, err := tl.Template(t.Context(), q); err == nil {
			t.Errorf("Template(%+v) = nil error; want a refusal", q)
		}
	}
}

// Vet is step 3: the import analyzer and plugin vet of the shared package on a plugin of
// any module, and for every artifact the refusal of a dashboard-server plugin.json
// (08-profiles-roadmap-adrs.md:391).
func TestVet(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":                    "module example.com/acme/echo\n\ngo 1.26.0\n",
		"plugin.yaml":               "id: acme/echo\n",
		"plugin.go":                 "package echo\n\nfunc init() {}\n",
		"content/board/plugin.json": "{}",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ds, err := Tools{}.Vet(t.Context(), dir)
	if err != nil || len(ds) != 2 {
		t.Fatalf("Vet = %+v, %v; want the init function and the plugin.json", ds, err)
	}
	for _, d := range ds {
		if d.Check != "3" || d.File == "" || d.Warning {
			t.Errorf("a finding of step 3 with no file: %+v", d)
		}
	}
	pack := t.TempDir()
	if err := os.WriteFile(filepath.Join(pack, "plugin.yaml"), []byte("id: acme/pack\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ds, err := (Tools{}).Vet(t.Context(), pack); err != nil || len(ds) != 0 {
		t.Errorf("a pack with no code: %+v, %v", ds, err)
	}
}

// Vet also holds each config example of testdata/config/*.json to the configSchema of
// the plugin's manifest, read as the launcher reads a row config (07-c4-plugin-sdk.md:1569).
func TestVetConfigExamples(t *testing.T) {
	dir := t.TempDir()
	manifest := "manifestVersion: \"1.0\"\nid: acme/echo\nversion: 0.1.0\ntitle: Echo\nlicense: Apache-2.0\npublisher: {id: acme}\n" +
		"stability: experimental\nscope: [process]\nruntimes: [inproc]\nuses: []\nprovides: []\nregisters: []\nhooks: []\n" +
		"configSchema:\n  $schema: https://json-schema.org/draft/2020-12/schema\n  additionalProperties: false\n  properties:\n    name: {type: string}\n  type: object\n" +
		"durable: []\nrequires: {pluginApi: \"0.4\", definitions: {}}\n"
	for name, body := range map[string]string{
		"go.mod":                    "module example.com/acme/echo\n\ngo 1.26.0\n",
		"plugin.yaml":               manifest,
		"plugin.go":                 "package echo\n",
		"testdata/config/good.json": `{"name": "loud"}`,
		"testdata/config/bad.json":  `{"name": 3, "extra": true}`,
		"testdata/config/ugly.json": `[`,
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ds, err := Tools{}.Vet(t.Context(), dir)
	if err != nil || len(ds) != 2 {
		t.Fatalf("Vet = %+v, %v; want bad.json and ugly.json", ds, err)
	}
	for i, f := range []string{"testdata/config/bad.json", "testdata/config/ugly.json"} {
		if ds[i].Check != "3" || ds[i].File != f {
			t.Errorf("finding %d: %+v, want one of %s", i, ds[i], f)
		}
	}
}

// Step 3 compiles the written configSchema in any language, even where the plugin has
// no config example (ADR-048 decision 35), and a Go plugin with a valid schema needs no
// example; the Python rule keeps holding.
func TestVetCompilesSchemaWithoutExamples(t *testing.T) {
	const (
		header = "manifestVersion: \"1.0\"\nid: acme/echo\nversion: 0.1.0\ntitle: Echo\nlicense: Apache-2.0\npublisher: {id: acme}\n" +
			"stability: experimental\nscope: [process]\nruntimes: [inproc]\nuses: []\nprovides: []\nregisters: []\nhooks: []\n"
		tail = "durable: []\nrequires: {pluginApi: \"0.4\", definitions: {}}\n"
		bad  = "configSchema:\n  $schema: https://json-schema.org/draft/2020-12/schema\n  type: nonsense\n"
		good = "configSchema:\n  $schema: https://json-schema.org/draft/2020-12/schema\n  additionalProperties: false\n  properties:\n    name: {type: string}\n  type: object\n"
	)
	do := func(t testing.TB) {
		pyBad := strings.Replace(pyManifest, "configSchema: {}", `configSchema: {$schema: "https://json-schema.org/draft/2020-12/schema", type: nonsense}`, 1)
		for _, c := range []struct {
			name  string
			files map[string]string
			text  string
		}{
			{"Go, an invalid schema and no example", map[string]string{
				"go.mod": "module example.com/acme/echo\n\ngo 1.26.0\n", "plugin.go": "package echo\n",
				"plugin.yaml": header + bad + tail,
			}, `type "nonsense" is not one of object, array, string, integer, number, boolean`},
			{"Go, a valid schema and no example", map[string]string{
				"go.mod": "module example.com/acme/echo\n\ngo 1.26.0\n", "plugin.go": "package echo\n",
				"plugin.yaml": header + good + tail,
			}, ""},
			{"Python, an invalid schema and no example", map[string]string{
				"plugin.toml": "id = \"acme/pyprobe\"\n", "plugin.yaml": pyBad,
			}, `type "nonsense" is not one of object, array, string, integer, number, boolean`},
		} {
			dir := t.TempDir()
			writeTree(t, dir, c.files)
			ds, err := (Tools{}).Vet(t.Context(), dir)
			if err != nil {
				t.Fatalf("Vet of %s: %v", c.name, err)
			}
			if c.text == "" {
				if len(ds) != 0 {
					t.Errorf("Vet of %s = %+v; want no finding", c.name, ds)
				}
				continue
			}
			if len(ds) != 1 || ds[0].Check != "3" || ds[0].File != "plugin.yaml" || !strings.Contains(ds[0].Text, c.text) {
				t.Errorf("Vet of %s = %+v; want one finding of step 3 on plugin.yaml holding %q", c.name, ds, c.text)
			}
		}
	}
	do(t)
}

// An instantiable plugin has a config example, the first of which plugin new connector
// writes as a row's config, and none of its examples holds a reference, which the
// bundle of an installed artifact may not (ADR-047 decision 12; check 8): step 3 denies
// one with no example on plugin.yaml and an example with a reference on its file, here
// at a field that the schema leaves open, so that the example validates. A plugin that
// is not instantiable needs no example.
func TestVetExamplesOfAnInstantiablePlugin(t *testing.T) {
	manifest := "manifestVersion: \"1.0\"\nid: aiops/echo\nversion: 0.1.0\ntitle: Echo\nlicense: Apache-2.0\npublisher: {id: aiops}\n" +
		"stability: experimental\nscope: [process]\nruntimes: [inproc]\ninstantiable: true\nuses:\n  - {key: echoers, major: 0, as: need}\nprovides: []\n" +
		"registers:\n  - {key: echoers, major: 0}\nhooks: []\n" +
		"configSchema:\n  $schema: https://json-schema.org/draft/2020-12/schema\n  properties:\n    name: {type: string}\n  type: object\n" +
		"durable: []\nrequires: {pluginApi: \"0.4\", definitions: {echoers: [\"0.2\"]}}\n"
	for _, c := range []struct {
		name       string
		files      map[string]string
		file, text string
	}{
		{"no example", map[string]string{"plugin.yaml": manifest}, "plugin.yaml", "an instantiable plugin has a config example in testdata/config/*.json"},
		{"a reference", map[string]string{"plugin.yaml": manifest, "testdata/config/env.json": `{"name": "loud", "token": "${env:TOKEN}"}`},
			"testdata/config/env.json", "a config example of an instantiable plugin holds a reference"},
		{"a file reference", map[string]string{"plugin.yaml": manifest, "testdata/config/a.json": `{"name": "loud"}`, "testdata/config/file.json": `{"token": "${file:token.txt}"}`},
			"testdata/config/file.json", "a config example of an instantiable plugin holds a reference"},
		{"not instantiable", map[string]string{"plugin.yaml": strings.Replace(manifest, "instantiable: true\n", "", 1)}, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			c.files["go.mod"], c.files["plugin.go"] = "module example.com/acme/echo\n\ngo 1.26.0\n", "package echo\n"
			for name, body := range c.files {
				p := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			ds, err := Tools{}.Vet(t.Context(), dir)
			switch {
			case err != nil:
				t.Fatal(err)
			case c.file == "" && len(ds) != 0:
				t.Errorf("Vet = %+v; want no finding", ds)
			case c.file != "" && (len(ds) != 1 || ds[0].Check != "3" || ds[0].File != c.file || !strings.Contains(ds[0].Text, c.text)):
				t.Errorf("Vet = %+v; want one finding of step 3 on %s: %s", ds, c.file, c.text)
			}
		})
	}
}

// Step 3 reads the reference rule of an instantiable plugin's example from the
// parsed config tree, so a reference written with a JSON escape or nested below
// the root is still denied, while text that only resembles one is not (ADR-047
// decision 12; ADR-048 decision 35).
func TestVetExampleReferencesInJSONStrings(t *testing.T) {
	manifest := "manifestVersion: \"1.0\"\nid: aiops/echo\nversion: 0.1.0\ntitle: Echo\nlicense: Apache-2.0\npublisher: {id: aiops}\n" +
		"stability: experimental\nscope: [process]\nruntimes: [inproc]\ninstantiable: true\nuses:\n  - {key: echoers, major: 0, as: need}\nprovides: []\n" +
		"registers:\n  - {key: echoers, major: 0}\nhooks: []\n" +
		"configSchema:\n  $schema: https://json-schema.org/draft/2020-12/schema\n  properties:\n    name: {type: string}\n  type: object\n" +
		"durable: []\nrequires: {pluginApi: \"0.4\", definitions: {echoers: [\"0.2\"]}}\n"
	ctx := t.Context()
	cases := []struct {
		name, body, file string
	}{
		{"escaped env", `{"name":"loud","token":"\u0024{env:TOKEN}"}`, "testdata/config/env.json"},
		{"escaped file", `{"name":"loud","token":"\u0024{file:token.txt}"}`, "testdata/config/file.json"},
		{"escaped brace", `{"name":"loud","token":"$\u007benv:TOKEN}"}`, "testdata/config/brace.json"},
		{"nested env", `{"name":"loud","nested":{"list":["ok","\u0024{env:TOKEN}"]}}`, "testdata/config/nested.json"},
		{"plain string", `{"name":"loud","token":"env:TOKEN"}`, ""},
		{"literal backslash", `{"name":"loud","token":"\\u0024{env:TOKEN}"}`, ""},
		{"secret reference", `{"name":"loud","token":"${secret:token}"}`, ""},
	}
	for _, c := range cases {
		dir := t.TempDir()
		files := map[string]string{
			"go.mod":                 "module example.com/acme/echo\n\ngo 1.26.0\n",
			"plugin.go":              "package echo\n",
			"plugin.yaml":            manifest,
			"testdata/config/a.json": `{"name": "loud"}`,
		}
		if c.file == "" {
			files["testdata/config/a.json"] = c.body
		} else {
			files[c.file] = c.body
		}
		for name, body := range files {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		ds, err := Tools{}.Vet(ctx, dir)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if c.file == "" {
			if len(ds) != 0 {
				t.Errorf("%s: Vet = %+v; want no finding", c.name, ds)
			}
			continue
		}
		if len(ds) != 1 || ds[0].Check != "3" || ds[0].File != c.file || !strings.Contains(ds[0].Text, "a config example of an instantiable plugin holds a reference") {
			t.Errorf("%s: Vet = %+v; want one finding of step 3 on %s holding a reference", c.name, ds, c.file)
		}
	}
}

// The lint data that aiopsctl hands to boot: the SPDX license list it embeds, licenses
// and exceptions, at the version its register entry pins; the marks of
// 00-decisions.md §8.1, each named in that paragraph; and the tier words of T7.
func TestLint(t *testing.T) {
	l := Lint()
	if d, err := (Tools{}).DenyList(t.Context()); err != nil || !slices.Equal(d.Marks, l.Marks) || !slices.Equal(d.Tiers, l.Tiers) {
		t.Errorf("the lint of an index gets %+v, %v; want the marks and the tiers of plugin check", d, err)
	}
	for _, id := range []string{"Apache-2.0", "MIT", "BSD-3-Clause", "GPL-2.0-only", "Classpath-exception-2.0", "LLVM-exception"} {
		if !l.Licenses[id] {
			t.Errorf("the SPDX list lacks %s", id)
		}
	}
	if len(l.Licenses) != 740+86 || l.Licenses["Apache"] || SPDXVersion != "3.29.0" {
		t.Errorf("the SPDX list holds %d ids at %s; want 740 licenses and 86 exceptions of 3.29.0", len(l.Licenses), SPDXVersion)
	}
	doc, err := os.ReadFile("../../docs/architecture/00-decisions.md")
	if err != nil {
		t.Fatal(err)
	}
	var marks string
	for _, line := range strings.Split(string(doc), "\n") {
		if strings.HasPrefix(line, "**Trademarks.**") {
			marks = strings.ToLower(line)
		}
	}
	if len(l.Marks) < 9 {
		t.Errorf("marks %v", l.Marks)
	}
	for _, m := range l.Marks {
		if !strings.Contains(marks, m) {
			t.Errorf("the mark %s is not named in the trademark rule of 00-decisions.md §8.1", m)
		}
	}
	for _, w := range []string{"official", "certified"} {
		if !strings.Contains(strings.Join(l.Tiers, " "), w) {
			t.Errorf("the tier words %v lack %s", l.Tiers, w)
		}
	}
}

// A pack's suite and scenario run from the test binaries that the release build embeds
// (ADR-060 decision 46); an aiopsctl that embeds none says so, and that it is not carried.
func TestPackSuiteNotCarried(t *testing.T) {
	tl := Tools{}
	dir := t.TempDir()
	if _, err := tl.Suite(t.Context(), launch.SuiteRequest{Dir: dir, Definitions: map[string]string{"echoers": "0.2"}}); !errors.Is(err, launch.ErrNotCarried) || !strings.Contains(err.Error(), "echoers") {
		t.Errorf("Suite of a pack with no embedded binary: %v", err)
	}
	if _, err := tl.Scenario(t.Context(), launch.ScenarioRequest{Dir: dir, Name: "echo"}); !errors.Is(err, launch.ErrNotCarried) || !strings.Contains(err.Error(), "echo") {
		t.Errorf("Scenario with no embedded binary: %v", err)
	}
}

// A connector pack has no code: plugin new writes its bundle.yaml after the template
// (ADR-047 decision 12), and plugin check --write writes its generated half, requires,
// from the rows at step 2 (packParity; ADR-048 decision 13), so Generate --write
// resolves no module in a pack, whose manifest may be lost or malformed, which is step
// 1's finding. bundle.yaml is the evidence of a pack there; a manifest that reads and
// claims a runtime is a plugin of code, whatever bundle sits beside it, and a directory
// of code that holds no Go source still fails the module resolution (S2b report §4
// (bn) 4).
func TestGenerateOfAPackResolvesNoModule(t *testing.T) {
	tl := Tools{SDK: "v0.3.0"}
	files, err := tl.Template(t.Context(), launch.TemplateRequest{Registry: templates.Connector, ID: "acme/pack-x"})
	if err != nil {
		t.Fatal(err)
	}
	hand := string(files["plugin.yaml"])
	requires := "\nrequires:\n  definitions: {}\n"
	bundle := []byte("- insert:\n    - {id: example-echoer, plugin: aiops/example-echoer, roles: [api, worker], enabled: false}\n")
	code, err := os.ReadFile("../../examples/echoer/plugin.yaml") // a checked-in plugin of code
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, manifest string
		malformed      bool // the strict reader denies it: step 1's finding
		bundle         bool // plugin new wrote the pack's bundle beside it
		code           bool // the module resolution runs, and its go list fails
	}{
		{"pack, a syntax error", strings.Replace(hand, "runtimes: []", "runtimes: [inproc", 1) + requires, true, true, false},
		{"pack, an invalid version", strings.Replace(hand, "version: 0.1.0", "version: 0.1", 1) + requires, true, true, false},
		{"pack, no manifest", "", true, true, false},
		{"pack, valid", hand + requires, false, true, false},
		{"code, no source", string(code), false, false, true},
		{"code, no source, with bundle", string(code), false, true, true},
	} {
		dir := t.TempDir()
		for name := range files {
			if name == "plugin.yaml" && c.manifest == "" {
				continue
			}
			b := files[name]
			if name == "plugin.yaml" {
				b = []byte(c.manifest)
			}
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if c.bundle {
			if err := os.WriteFile(filepath.Join(dir, "bundle.yaml"), bundle, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if c.manifest != "" {
			if _, err := boot.ReadManifest("plugin.yaml", []byte(c.manifest), boot.ManifestStrict); (err != nil) != c.malformed {
				t.Fatalf("%s: the strict reader = %v; want malformed %t", c.name, err, c.malformed)
			}
		}
		ds, err := (Tools{}).Generate(t.Context(), launch.GenerateRequest{Dir: dir, Write: true})
		switch {
		case err != nil:
			t.Errorf("%s: Generate --write: %v", c.name, err)
		case c.code && (len(ds) == 0 || !strings.Contains(ds[0].Text, "go list")):
			t.Errorf("%s: Generate --write = %+v; want the go list diagnostic", c.name, ds)
		case !c.code && len(ds) > 0:
			t.Errorf("%s: Generate --write = %+v; want no diagnostic", c.name, ds)
		}
	}
}
