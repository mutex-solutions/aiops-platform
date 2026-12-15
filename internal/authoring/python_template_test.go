// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/templates"
)

// The Python template of each registry whose definition is marked contrib, as the
// toolbox renders it (ADR-061 decision 51; ADR-063 decisions 19 and 60; G4-D24 to
// G4-D27): plugin.toml and no plugin.yaml, the package under the name of the plugin and
// its test, the four dependency files, a Containerfile on the base image by digest, the
// notices, one disabled row, a README, a LICENSE and the shared workflow with the
// interpreter's branch. A registry with no remote contribution has no Python form.
//
// The cases fail until the template lands, and each is marked expected to fail with why
// (ADR-063 decision 29; the marks of the template job of T4).

// pyRegistries are the registries whose definition is marked contrib, which are the ones
// with a Python template, read from each definition.yaml as the remote Go form's cases
// read them.
func pyRegistries(t testing.TB) []string {
	t.Helper()
	var regs []string
	for _, reg := range templates.Registries {
		src, err := os.ReadFile(filepath.Join("..", "..", "sdk", "def", reg, "v0", "definition.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "\nremote: contrib\n") {
			regs = append(regs, reg)
		}
	}
	return regs
}

// pythonTemplate returns the files of the Python template of reg for the plugin
// acme/stamper-utc, whose package is acme_stamper_utc, at the SDK version v0.3.0.
func pythonTemplate(t testing.TB, reg string) map[string][]byte {
	t.Helper()
	files, err := Tools{SDK: "v0.3.0"}.Template(context.Background(), launch.TemplateRequest{
		Registry: reg, ID: "acme/stamper-utc", Lang: "python", Runtime: "remote"})
	if err != nil {
		t.Fatalf("%s: %v", reg, err)
	}
	return files
}

// pyCommon are the files of the Python template that every registry writes, by slash
// path, before the registry's own.
var pyCommon = []string{
	".github/workflows/check.yml", ".gitignore", "Containerfile", "LICENSE", "NOTICE", "README.md",
	"THIRD_PARTY_LICENSES/cpython-LICENSE.txt", "THIRD_PARTY_LICENSES/debian-13-packages.txt",
	"THIRD_PARTY_LICENSES/expat-COPYING", "THIRD_PARTY_LICENSES/mpdecimal-COPYRIGHT.txt",
	"THIRD_PARTY_LICENSES/pip-LICENSE.txt",
	"bundle.yaml", "constraints-test.txt", "constraints.txt", "plugin.toml",
	"requirements-test.txt", "requirements.txt",
}

// The files of the Python template: the common ones, the fixtures of the registry and the
// package and its test under the name of the plugin. No plugin.yaml is among them:
// aiops-sdk manifest writes the whole of it (ADR-048 decision 26).
func TestPythonTemplateFiles(t *testing.T) {
	for _, reg := range pyRegistries(t) {
		files := pythonTemplate(t, reg)
		want := slices.Sorted(slices.Values(slices.Concat(pyCommon,
			[]string{"fixtures/" + reg + "/README.md", "acme_stamper_utc/__init__.py", "acme_stamper_utc/__main__.py", "tests/test_acme_stamper_utc.py"})))
		if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, want) {
			t.Errorf("%s writes %v, want %v", reg, got, want)
		}
	}
}

// plugin.toml holds the keys of ADR-048 decision 25 that a Python plugin writes, the
// entrypoint `python -m <pkg>`, the runtime remote alone and the [python] table's module,
// which is the package's __main__ (ADR-061 decision 51).
func TestPythonTemplateManifest(t *testing.T) {
	for _, reg := range pyRegistries(t) {
		files := pythonTemplate(t, reg)
		if _, ok := files["plugin.yaml"]; ok {
			t.Errorf("%s writes a plugin.yaml; aiops-sdk manifest writes the whole of it", reg)
		}
		manifest := string(files["plugin.toml"])
		for _, w := range []string{
			`manifestVersion = "1.0"`, `id = "acme/stamper-utc"`, `version = "0.1.0"`, `title = "Stamper Utc"`,
			`license = "Apache-2.0"`, `publisher = {id = "acme"}`, `stability = "experimental"`,
			`scope = ["process"]`, `runtimes = ["remote"]`, `entrypoint = "python -m acme_stamper_utc"`,
		} {
			if !strings.Contains(manifest, w) {
				t.Errorf("%s: plugin.toml lacks %q:\n%s", reg, w, manifest)
			}
		}
		if !strings.Contains(manifest, "[python]\nmodule = \"acme_stamper_utc.__main__\"\n") {
			t.Errorf("%s: plugin.toml does not name the package's __main__:\n%s", reg, manifest)
		}
	}
}

// The package's __main__ declares one contribution of the registry with the config class
// whose name defaults to the plugin's, the registration under config.name, one method per
// call of the registry raising NotImplementedError('not implemented'), and serve() under
// its guard; the package's __init__ declares nothing (ADR-041 decision 29; ADR-048
// decisions 31 and 47; ADR-061 decision 51; G4-D11).
func TestPythonTemplatePackage(t *testing.T) {
	for _, reg := range pyRegistries(t) {
		files := pythonTemplate(t, reg)
		module := string(files["acme_stamper_utc/__main__.py"])
		for _, w := range []string{
			"from dataclasses import dataclass", "from aiops_sdk import contributes",
			"from aiops_sdk.defs import " + reg + "_v0", "@dataclass", "class Config:",
			`name: str = "stamper-utc"`, "@contributes(" + reg + "_v0.DEFINITION, config=Config)",
			"def registration_name(self, config):", "return config.name",
			`raise NotImplementedError("not implemented")`,
			"if __name__ == \"__main__\":\n    from aiops_sdk import serve\n\n    serve()",
		} {
			if !strings.Contains(module, w) {
				t.Errorf("%s: __main__ lacks %q:\n%s", reg, w, module)
			}
		}
		src, err := os.ReadFile(filepath.Join("..", "..", "sdk", "def", reg, "v0", reg+".proto"))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			if rpc, ok := strings.CutPrefix(line, "  rpc "); ok {
				method := strings.ToLower(rpc[:strings.Index(rpc, "(")])
				if !strings.Contains(module, "\n    def "+method+"(self, ctx, ") {
					t.Errorf("%s: __main__ has no stub for the call %s:\n%s", reg, method, module)
				}
			}
		}
		if init := string(files["acme_stamper_utc/__init__.py"]); strings.Contains(init, "@contributes(") {
			t.Errorf("%s: __init__ declares the contribution, which ADR-061 decision 51 puts in __main__:\n%s", reg, init)
		}
		test := string(files["tests/test_acme_stamper_utc.py"])
		if !strings.Contains(test, "from aiops_sdk.testing import host") || !strings.Contains(test, `with host(plugin=".") as h:`) ||
			!strings.Contains(test, "h.run_conformance()") {
			t.Errorf("%s: the test does not run the suite through host():\n%s", reg, test)
		}
	}
}

// The dependency files (G4-D26): requirements.txt names aiops-sdk at the version of the
// SDK, requirements-test.txt its testing extra, and the two hashed files hold the package
// lines of python/constraints.txt, the run-time ones in constraints.txt and the test ones
// in constraints-test.txt.
func TestPythonTemplateDependencies(t *testing.T) {
	pin, err := os.ReadFile(filepath.Join("..", "..", "python", "constraints.txt"))
	if err != nil {
		t.Fatal(err)
	}
	runtime, testPins := splitPins(t, string(pin))
	for _, reg := range pyRegistries(t) {
		files := pythonTemplate(t, reg)
		if got := pinLines(string(files["constraints.txt"])); !slices.Equal(got, runtime) {
			t.Errorf("%s: constraints.txt = %q, want the run-time pins %q", reg, got, runtime)
		}
		if got := pinLines(string(files["constraints-test.txt"])); !slices.Equal(got, testPins) {
			t.Errorf("%s: constraints-test.txt = %q, want the test pins %q", reg, got, testPins)
		}
		if got, want := strings.TrimSpace(string(files["requirements.txt"])), "aiops-sdk==0.3.0"; got != want {
			t.Errorf("%s: requirements.txt = %q, want %q", reg, got, want)
		}
		if got, want := strings.TrimSpace(string(files["requirements-test.txt"])), "aiops-sdk[testing]==0.3.0"; got != want {
			t.Errorf("%s: requirements-test.txt = %q, want %q", reg, got, want)
		}
		if strings.Contains(string(files["constraints.txt"]), "pytest") {
			t.Errorf("%s: the image's constraints name the test runner", reg)
		}
	}
}

// The Containerfile is the base image by its linux/amd64 manifest digest, which the
// register entry names, and installs from wheels/ offline and under hashes: the run-time
// pins, then aiops-sdk with --no-deps, then pip check (G4-D24 and G4-D25).
func TestPythonTemplateContainerfile(t *testing.T) {
	e := baseImage(t)
	file := string(pythonTemplate(t, "stampers")["Containerfile"])
	for _, w := range []string{"COPY . /plugin", "WORKDIR /plugin",
		"RUN pip install --no-index --find-links wheels --only-binary=:all: --require-hashes --no-deps -r constraints.txt",
		"RUN pip install --no-index --find-links wheels --no-deps -r requirements.txt", "RUN pip check"} {
		if !strings.Contains(file, w) {
			t.Errorf("the Containerfile lacks %q:\n%s", w, file)
		}
	}
	expectfail.Run(t, "the register entry names a bare digest and not the full reference of the Containerfile", func(t testing.TB) {
		if !strings.Contains(file, "FROM "+e.Images[0].Ref) {
			t.Errorf("the Containerfile lacks %q:\n%s", "FROM "+e.Images[0].Ref, file)
		}
		repo, digest, ok := strings.Cut(e.Images[0].Ref, "@")
		if !ok || repo != "docker.io/library/python" || !strings.HasPrefix(digest, "sha256:") || e.Images[0].Key != "the base image of the Containerfile of the template" {
			t.Errorf("the entry python-base-image names %+v, want docker.io/library/python@sha256:<digest> under the name of the build file", e.Images)
		}
	})
}

// The notices: NOTICE is python/'s, byte for byte, and THIRD_PARTY_LICENSES holds one text
// per item of the base image entry's contains, its first line naming the item, the image
// and the layer digest that it was read from (G4-D32; licence record 12.6).
// The entry's aggregate licence is the exact set of terms of its contains, in no order.
func TestPythonTemplateNotices(t *testing.T) {
	notice, err := os.ReadFile(filepath.Join("..", "..", "python", "NOTICE"))
	if err != nil {
		t.Fatal(err)
	}
	e := baseImage(t)
	files := pythonTemplate(t, "echoers")
	if !bytes.Equal(files["NOTICE"], notice) {
		t.Errorf("NOTICE is not python/NOTICE")
	}
	repo, digestPart, hasDigest := strings.Cut(e.Images[0].Ref, "@")
	digest := e.Images[0].Ref
	if hasDigest {
		digest = digestPart
	}
	expectfail.Run(t, "the register entry names a bare digest and the notices do not carry the image reference", func(t testing.TB) {
		if !hasDigest || repo != "docker.io/library/python" || !strings.HasPrefix(digest, "sha256:") {
			t.Errorf("the entry python-base-image names %+v, want docker.io/library/python@sha256:<digest> for its notice headers", e.Images)
		}
	})
	texts := map[string]string{}
	for name, text := range files {
		if strings.HasPrefix(name, "THIRD_PARTY_LICENSES/") {
			texts[name] = string(text)
		}
	}
	if len(texts) != len(e.Contains) {
		t.Errorf("THIRD_PARTY_LICENSES holds %d texts, and the base image's contains names %d items", len(texts), len(e.Contains))
	}
	for _, c := range e.Contains {
		found := false
		for name, text := range texts {
			first := strings.SplitN(text, "\n", 2)[0]
			if !strings.Contains(first, c.Package) {
				continue
			}
			found = true
			for _, w := range []string{digest, "sha256:", "licence record 12.6"} {
				if !strings.Contains(first, w) {
					t.Errorf("%s begins %q, which names no %q", name, first, w)
				}
			}
		}
		if !found {
			t.Errorf("THIRD_PARTY_LICENSES holds no text for the item %q of the base image's contains", c.Package)
		}
	}
	ids := strings.Split(e.Licence, " AND ")
	slices.Sort(ids)
	want := append(slices.Clone(wantPipLicence), "LicenseRef-debian-13-package-database")
	slices.Sort(want)
	if !slices.Equal(ids, want) {
		t.Errorf("%s: the register records the aggregate licence %q, want all of %q", e.ID, e.Licence, want)
	}
}

// The third layer of the pinned image puts pip's licence directly under dist-info
// (licence record 12.6). The example's copy is checked by TestPythonExampleMatchesTheTemplate.
func TestPythonPipNoticeNamesItsMember(t *testing.T) {
	const member = "usr/local/lib/python3.12/site-packages/pip-25.0.1.dist-info/LICENSE.txt"
	notice := pythonTemplate(t, "stampers")["THIRD_PARTY_LICENSES/pip-LICENSE.txt"]
	header, _, _ := strings.Cut(string(notice), "\n")
	if !strings.Contains(header, member) {
		t.Errorf("pip notice names %q, want the layer member %s", header, member)
	}
}

// The image's wheel omits its vendors' licence files. The digest covers the
// 21 texts from the matching source release with their version and path headings
// (licence record 12.6.1). A missing or truncated text must fail the template job.
// The digest stops at ## Additional notices, which heads the author files of pip and
// Pygments. That tail has a digest of its own, because trimming it in the template and
// the example together leaves both this digest and the example's comparison intact.
func TestPythonPipNoticeCarriesTheVendorTexts(t *testing.T) {
	const want = "81055ce48b1510d4afdf4bdf637a6d82903e45171a3204b798e4895448d5c378"
	const authorsWant = "68c9bd875916ce9bb2f7341eacd5a2100433888dd64502460b1711563ac2c820"
	notice := pythonTemplate(t, "stampers")["THIRD_PARTY_LICENSES/pip-LICENSE.txt"]
	start := bytes.Index(notice, []byte("## CacheControl 0.14.1: cachecontrol/LICENSE.txt\n"))
	end := bytes.Index(notice, []byte("## Additional notices\n"))
	if start < 0 || end <= start {
		t.Error("pip notice lacks the vendor texts of pip 25.0.1")
	} else if sum := sha256.Sum256(notice[start:end]); hex.EncodeToString(sum[:]) != want {
		t.Errorf("pip vendor texts: SHA-256 %x, want %s", sum, want)
	}
	// Under that heading are pip's AUTHORS.txt from the wheel, SHA-256
	// 1eace90552df4f5941b61a907e20e555e16483ae6127b650bef5a1a2af8102c0, and Pygments'
	// AUTHORS from the matching source release, SHA-256
	// 444102887ca434ca85baa124dfae803cdbd67ba8ab4943aaa24ebb13712fb73c, with the
	// headings that name them (licence record 12.6.1).
	if end < 0 || end+len("## Additional notices\n") >= len(notice) {
		t.Error("pip notice lacks the author files of pip and Pygments")
	} else if sum := sha256.Sum256(notice[end:]); hex.EncodeToString(sum[:]) != authorsWant {
		t.Errorf("pip additional notices: SHA-256 %x, want %s", sum, authorsWant)
	}
	for _, c := range baseImage(t).Contains {
		if c.Package != "pip 25.0.1" {
			continue
		}
		ids := strings.Split(c.Licence, " AND ")
		slices.Sort(ids)
		if !slices.Equal(ids, wantPipLicence) {
			t.Errorf("%s: the register records the licence %q, want all of %q", c.Package, c.Licence, wantPipLicence)
		}
		return
	}
	t.Error("the base image entry lists no pip 25.0.1")
}

// wantPipLicence are the licence terms of the entry's pip 25.0.1 item, the terms of the
// vendor texts its notice carries (licence record 12.6.1), sorted for the set comparison.
var wantPipLicence = []string{"0BSD", "Apache-2.0", "BSD-2-Clause", "BSD-3-Clause", "ISC", "MIT", "MPL-2.0", "Python-2.0.1"}

// The shared workflow sets the interpreter up where the Go template pins the toolchain:
// actions/setup-python at its commit, with python-version 3.12.16, and no setup-go
// (G4-D27).
func TestPythonTemplateWorkflow(t *testing.T) {
	file := string(pythonTemplate(t, "stampers")[".github/workflows/check.yml"])
	for _, w := range []string{"actions/setup-python@6d4fd22b20465ccc0f7354476588e8df7c9ca0e0", `python-version: "3.12.16"`, "aiopsctl plugin check ./"} {
		if !strings.Contains(file, w) {
			t.Errorf("the workflow lacks %q:\n%s", w, file)
		}
	}
	if strings.Contains(file, "setup-go") {
		t.Errorf("the workflow of a Python plugin sets a Go toolchain up:\n%s", file)
	}
	for _, w := range []string{
		"--require-hashes -r constraints.txt -r constraints-test.txt",
		"pip install --no-index --find-links wheels -r requirements-test.txt",
		"- name: tests\n        run: pytest tests\n        env:\n          AIOPSCTL: aiopsctl",
	} {
		if !strings.Contains(file, w) {
			t.Errorf("the workflow lacks %q:\n%s", w, file)
		}
	}
}

// bundle.yaml inserts one disabled row of the plugin, in the roles that a row of a remote
// plugin states.
func TestPythonTemplateRow(t *testing.T) {
	for _, reg := range pyRegistries(t) {
		row := string(pythonTemplate(t, reg)["bundle.yaml"])
		if !strings.Contains(row, "plugin: acme/stamper-utc") || !strings.Contains(row, "roles: [api, worker]") ||
			!strings.Contains(row, "enabled: false") || strings.Count(row, "plugin:") != 1 {
			t.Errorf("%s: bundle.yaml is not one disabled row of the plugin:\n%s", reg, row)
		}
	}
}

// The version that a Python plugin requires of aiops-sdk is the mapping of the Go SDK
// version by ADR-041 decision 34 (G4-D5): its cases are python/tests/data/versions.json,
// which the build backend's test reads too, and v0.0.0, the version of this repository,
// is 0.0.0. A form that the rule refuses fails the template, naming the release.
func TestPyVersion(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "python", "tests", "data", "versions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Cases []struct {
			Release string `json:"release"`
			Version string `json:"version"`
			Refused bool   `json:"refused"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(src, &cases); err != nil {
		t.Fatal(err)
	}
	cases.Cases = append(cases.Cases, struct {
		Release string `json:"release"`
		Version string `json:"version"`
		Refused bool   `json:"refused"`
	}{Release: "v0.0.0", Version: "0.0.0"})
	for _, c := range cases.Cases {
		files, err := Tools{SDK: c.Release}.Template(context.Background(), launch.TemplateRequest{
			Registry: "echoers", ID: "acme/echo-loud", Lang: "python", Runtime: "remote"})
		switch {
		case c.Refused && (err == nil || !strings.Contains(err.Error(), c.Release)):
			t.Errorf("the template at the release %s = %d files, %v; want a refusal that names the release", c.Release, len(files), err)
		case !c.Refused && (err != nil || strings.TrimSpace(string(files["requirements.txt"])) != "aiops-sdk=="+c.Version):
			t.Errorf("the template at the release %s = %q, %v; want requirements.txt aiops-sdk==%s", c.Release,
				strings.TrimSpace(string(files["requirements.txt"])), err, c.Version)
		}
	}
}

// The example examples/stamper-remote holds the dependency and licence files that the
// template writes for its id, and its NOTICE is python/'s (G4-D52; ADR-041 decision 34): a
// pin moves only with the reading of its register entry, so the image and the notices of
// the example move with the template's, and a bump that misses one fails this case.
func TestPythonExampleMatchesTheTemplate(t *testing.T) {
	files, err := Tools{SDK: "v0.0.0"}.Template(context.Background(), launch.TemplateRequest{
		Registry: "stampers", ID: "example/stamper-remote", Lang: "python", Runtime: "remote"})
	if err != nil {
		t.Fatalf("the template of the example: %v", err)
	}
	dir := filepath.Join("..", "..", "examples", "stamper-remote")
	for _, name := range []string{"constraints.txt", "constraints-test.txt", "requirements.txt", "requirements-test.txt",
		"NOTICE", "Containerfile", "THIRD_PARTY_LICENSES/cpython-LICENSE.txt", "THIRD_PARTY_LICENSES/debian-13-packages.txt",
		"THIRD_PARTY_LICENSES/expat-COPYING", "THIRD_PARTY_LICENSES/mpdecimal-COPYRIGHT.txt", "THIRD_PARTY_LICENSES/pip-LICENSE.txt"} {
		onDisk, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			t.Errorf("the example holds no %s: %v", name, err)
			continue
		}
		if !bytes.Equal(onDisk, files[name]) {
			t.Errorf("the example's %s differs from the template's:\n%s\n--- the template:\n%s", name, onDisk, files[name])
		}
	}
	notice, err := os.ReadFile(filepath.Join("..", "..", "python", "NOTICE"))
	if err != nil {
		t.Fatal(err)
	}
	if onDisk, err := os.ReadFile(filepath.Join(dir, "NOTICE")); err != nil || !bytes.Equal(onDisk, notice) {
		t.Errorf("the example's NOTICE is not python/'s: %v", err)
	}
}

// splitPins splits the package lines of a pin file into the run-time ones and the test
// ones, by the packages of the testing extra of ADR-063 decision 18.
func splitPins(t testing.TB, pin string) (runtime, test []string) {
	t.Helper()
	for _, l := range pinLines(pin) {
		switch name, _, _ := strings.Cut(l, "=="); name {
		case "pytest", "iniconfig", "packaging", "pluggy", "pygments":
			test = append(test, l)
		case "":
		default:
			runtime = append(runtime, l)
		}
	}
	if len(runtime) == 0 || len(test) == 0 {
		t.Fatalf("python/constraints.txt holds %d run-time and %d test pins", len(runtime), len(test))
	}
	return runtime, test
}

// pinLines returns the package lines of a pin file: its logical lines, with the comment
// lines and the blank ones left out.
func pinLines(s string) []string {
	var out []string
	var cur strings.Builder
	for _, l := range strings.Split(s, "\n") {
		line := strings.TrimSpace(l)
		if line == "" || strings.HasPrefix(line, "#") || (cur.Len() == 0 && strings.HasPrefix(line, "--")) {
			continue
		}
		if strings.HasSuffix(line, "\\") {
			cur.WriteString(strings.TrimSuffix(line, "\\") + " ")
			continue
		}
		cur.WriteString(line)
		out = append(out, strings.TrimSpace(cur.String()))
		cur.Reset()
	}
	return out
}

// item is one entry of the block that a register entry holds under contains: the package
// it names, its version, its licence and the file of THIRD_PARTY_LICENSES that carries its
// text.
type item struct {
	Package, Version, Licence string
}

// baseEntry is the register entry of the base image that the template's Containerfile
// names, as the register reads it (ADR-054 decision 32; G4-D25): the digest of its image,
// its aggregate licence, the name the build file holds it under, and the items of
// contains.
type baseEntry struct {
	ID       string
	Licence  string
	Images   []struct{ Ref, Key string }
	Contains []item
}

// baseImage returns the entry python-base-image of the upstream register, read from its
// block of the file: images, one line of a flow map, and contains, one block item per text
// that the template carries.
func baseImage(t testing.TB) baseEntry {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "tools", "upstream-components.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	field := func(s, prefix, suffix string) string {
		_, after, ok := strings.Cut(s, prefix)
		if !ok {
			return ""
		}
		value, _, _ := strings.Cut(after, suffix)
		return value
	}
	var e baseEntry
	lines := strings.Split(string(src), "\n")
	begin := slices.IndexFunc(lines, func(l string) bool { return l == "  - id: python-base-image" })
	if begin < 0 {
		t.Fatalf("the upstream register holds no entry python-base-image")
	}
	e.ID = "python-base-image"
	end := len(lines)
	if next := slices.IndexFunc(lines[begin+1:], func(l string) bool { return strings.HasPrefix(l, "  - id: ") }); next >= 0 {
		end = begin + 1 + next
	}
	for i := begin + 1; i < end; i++ {
		switch {
		case strings.HasPrefix(lines[i], "    licence: "):
			e.Licence = strings.TrimPrefix(lines[i], "    licence: ")
		case strings.HasPrefix(lines[i], "    images:") && i+1 < end:
			e.Images = append(e.Images, struct{ Ref, Key string }{
				Ref: field(lines[i+1], `{ref: "`, `"`), Key: field(lines[i+1], ", key: ", "}")})
			i++
		case strings.HasPrefix(lines[i], "    contains:"):
			for j := i + 1; j < end && strings.HasPrefix(lines[j], "      - package: "); j++ {
				it := item{Package: strings.TrimPrefix(lines[j], "      - package: ")}
				for j+1 < end && strings.HasPrefix(lines[j+1], "        ") {
					kv := strings.TrimSpace(lines[j+1])
					switch {
					case strings.HasPrefix(kv, "version: "):
						it.Version = strings.TrimPrefix(kv, "version: ")
					case strings.HasPrefix(kv, "licence: "):
						it.Licence = strings.TrimPrefix(kv, "licence: ")
					}
					j++
				}
				e.Contains = append(e.Contains, it)
				i = j
			}
		}
	}
	if e.ID != "python-base-image" || e.Licence == "" || len(e.Images) != 1 || len(e.Contains) == 0 {
		t.Fatalf("the upstream register holds no entry python-base-image with its aggregate licence, one image and its contains: %+v", e)
	}
	return e
}

// The Python template's workflow runs the plugin's own test, and the example's workflow is
// the template's, rendered for the example (ADR-061 decision 51; ADR-063 decision 19; the
// first confirmation round's repair). The round's first repair put the pytest step after
// the branch that the Python form opens, so every Go and connector workflow ran it, and
// the example's workflow was not written again.
func TestPythonTemplateRunsItsTestAndTheExampleMatches(t *testing.T) {
	files := pythonTemplate(t, "stampers")
	w := string(files[".github/workflows/check.yml"])
	if !strings.Contains(w, "- name: tests\n        run: pytest tests\n        env:\n          AIOPSCTL: aiopsctl") {
		t.Errorf("the Python workflow runs no pytest step:\n%s", w)
	}
	example, err := (Tools{SDK: "v0.0.0"}).Template(t.Context(), launch.TemplateRequest{
		Registry: "stampers", ID: "example/stamper-remote", Lang: "python", Runtime: "remote"})
	if err != nil {
		t.Fatalf("the template of the example: %v", err)
	}
	onDisk, err := os.ReadFile(filepath.Join("..", "..", "examples", "stamper-remote", ".github", "workflows", "check.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(onDisk, example[".github/workflows/check.yml"]) {
		t.Errorf("the example's workflow differs from the template's:\n%s\n--- the template:\n%s", onDisk, example[".github/workflows/check.yml"])
	}
}
