// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// base is a register that passes U7 against the inputs of baseInputs.
const base = `
entries:
  - id: lib
    names: [lib]
    form: library
    behind: none
    modules: [example.org/lib]
    pin: v1.0.0
    licence: MIT
    verdict: ok
    modes: [link]
    evidence:
      - {source: example.org/lib@v1.0.0 LICENSE, read: 2026-11-23, version: v1.0.0}
    mark: needs-approval
    contains:
      - {module: example.org/dep, version: v0.2.0, licence: BSD-3-Clause}
    default: true
  - id: river-like
    names: [river-like]
    form: library
    behind: jobs
    plugins: [jobs-river]
    bundle: aiops-jobs-river
    modules: [example.org/mpl]
    pin: v0.5.0
    licence: MPL-2.0
    verdict: ok-with-conditions
    modes: [link]
    conditions:
      - {condition: one NOTICE line with the source URL and the version, row: L8}
    evidence:
      - {source: example.org/mpl@v0.5.0 LICENSE, read: 2026-11-23, version: v0.5.0}
    mark: needs-approval
    default: false
  - id: tool
    names: [tool]
    form: process
    behind: none
    pin: v8.0.0
    licence: MIT
    verdict: ok
    modes: [tool]
    evidence:
      - {source: https://example.org/tool/LICENSE, read: 2026-11-23, version: v8.0.0}
    mark: needs-approval
    default: false
  - id: store
    role: metrics-store
    names: [store]
    form: process
    behind: none
    images:
      - {ref: "example.org/store@sha256:0000000000000000000000000000000000000000000000000000000000000000", key: store}
    licence: AGPL-3.0-only
    verdict: ok-with-conditions
    modes: [pull]
    conditions:
      - {condition: run unmodified as a separate process, row: L2}
    evidence:
      - {source: https://example.org/store/LICENSE, read: 2026-11-23, version: v3.2.4}
    mark: never
    default: true
  - id: refused
    names: [refused]
    form: process
    behind: none
    licence: LicenseRef-Refused-EULA
    verdict: replace-or-rebuild
    modes: [none]
    evidence:
      - {source: licence record §2.1, read: 2026-11-11, version: default branch}
    mark: never
    default: false
exceptions:
  - {item: the Go language and SPDX identifiers, tokens: [go, golang, spdx], places: [every place], source: ADR-054 decision 21}
baseProviders: [jobs-river]
`

func baseInputs() inputs {
	return inputs{
		graph:        map[string]string{"example.org/lib": "v1.0.0", "example.org/dep": "v0.2.0", "example.org/mpl": "v0.5.0"},
		builds:       map[string][]string{"example.org/lib": {"v1.0.0"}, "example.org/dep": {"v0.2.0"}},
		dist:         map[string]string{"dist/dist.yaml": "modules: [aiops/clock]\n"},
		sec32:        []string{"gateway", "metrics-store"},
		agplBoundary: []string{"metrics-store"},
		record:       map[string]string{"gateway": "Apache-2.0"},
	}
}

func run(t testing.TB, src string, in inputs) []string {
	t.Helper()
	r, err := parse([]byte(src))
	if err != nil {
		return []string{err.Error()}
	}
	return check(r, in)
}

func TestBasePasses(t *testing.T) {
	if got := run(t, base, baseInputs()); len(got) != 0 {
		t.Fatalf("U7 failed the base register:\n%s", strings.Join(got, "\n"))
	}
	// A tool that an image definition bakes in, with its entry of mode ship at that pin
	// (ADR-054 decision 12).
	ship := strings.Replace(base, "modes: [tool]", "role: builder\n    modes: [tool, ship]\n    sbom: the image SBOM\n    source: THIRD_PARTY_LICENSES/ of the image", 1)
	in := baseInputs()
	in.bakes = []baked{{Definition: "dist/builder/image.yaml", Entry: "tool", Version: "v8.0.0"}}
	if got := run(t, ship, in); len(got) != 0 {
		t.Fatalf("U7 failed a baked-in tool with its ship entry:\n%s", strings.Join(got, "\n"))
	}
}

// ADR-054 decision 48 (Q13 (a)), and its note at decision 3: role is not required of an
// entry whose modes are only tool, none or user-installs, since nothing of the project
// ships or deploys such a program; the check follows with the first such entry, the
// container runtime of lane X3. A process of another mode still needs one.
func TestNoRoleForAProgramThatNothingDeploys(t *testing.T) {
	src := strings.Replace(base, "modes: [tool]", "modes: [tool, user-installs]", 1)
	if got := run(t, src, baseInputs()); len(got) != 0 {
		t.Errorf("U7 fails a process of the modes tool and user-installs with no role:\n%s", strings.Join(got, "\n"))
	}
	src = strings.Replace(base, "modes: [tool]", "modes: [tool, pull]", 1)
	if got := run(t, src, baseInputs()); !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "tool: role is required") }) {
		t.Errorf("U7 passes a process of the mode pull with no role: %q", got)
	}
}

// U7 reads the module graph of each Go module of the repository (ADR-054 decision 28):
// the six that a release serves, the two remote modules among them from S2b (ADR-044
// decision 28), and the directory of every go.mod of the tree outside testdata/.
func TestModulesOfTheRepository(t *testing.T) {
	root := filepath.Join("..", "..")
	for _, dir := range []string{".", "sdk", "sdk/kernel", "sdk/testkit", "sdk/remote", "sdk/remotehost"} {
		if _, err := os.Stat(filepath.Join(root, dir, "go.mod")); err != nil || !slices.Contains(modules, dir) {
			t.Errorf("U7 reads no module graph of %s: %v", dir, err)
		}
	}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && p != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata"):
			return filepath.SkipDir
		case d.Name() == "go.mod":
			if dir, _ := filepath.Rel(root, filepath.Dir(p)); !slices.Contains(modulesOf(root), filepath.ToSlash(dir)) {
				t.Errorf("U7 reads no module graph of %s, which holds a go.mod", dir)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The go.mod of each module of the repository holds the directives module, go, toolchain,
// require and replace alone: an ignore drops a package from the build and the tests of its
// module (ADR-063 decision 37), a tool keeps a require that no code needs, and an exclude,
// a godebug or a retract changes what the module builds, and no decision admits one.
// kernelcheck modfile holds the four modules that it reads to this, and this test holds
// all six, the root module and sdk/testkit among them.
func TestGoModDirectives(t *testing.T) {
	for _, m := range modulesOf(filepath.Join("..", "..")) {
		out, err := exec.Command("go", "mod", "edit", "-json", filepath.Join("..", "..", m, "go.mod")).Output()
		if err != nil {
			t.Fatalf("%s/go.mod: %v", m, err)
		}
		var all map[string]json.RawMessage
		if err := json.Unmarshal(out, &all); err != nil {
			t.Fatal(err)
		}
		for k, v := range all {
			if !slices.Contains([]string{"Module", "Go", "Toolchain", "Require", "Replace"}, k) && string(v) != "null" {
				t.Errorf("%s/go.mod: %s directives, which no decision admits", m, strings.ToLower(k))
			}
		}
	}
}

// U7 reads the module that the build of each module of the repository takes, as the
// build takes it (ADR-054 decisions 6 and 28): a module outside the repository at its
// pin and from no replacement, which would build another module than the one whose
// licence was read; a module of the repository from its own directory and no copy
// (ADR-060 decision 54), so that no module's tests run against code that no check reads;
// and a module whose path merely starts with the path of the repository as any other
// module of another project, which needs an entry (ADR-054 decisions 5 and 18). It reads
// no workspace: no step of make check or CI builds in one.
func TestGatherReadsTheBuild(t *testing.T) {
	const other = modPath + "-other"
	reg, err := parse([]byte(`
entries:
  - id: mid
    names: [mid]
    form: library
    behind: none
    modules: [example.org/mid]
    pin: v0.1.0
    licence: MIT
    verdict: ok
    modes: [link]
    evidence:
      - {source: example.org/mid@v0.1.0 LICENSE, read: 2026-12-03, version: v0.1.0}
    mark: needs-approval
    default: false
`))
	if err != nil {
		t.Fatal(err)
	}
	// tree writes the six modules of a repository whose root module imports
	// example.org/mid, which imports the look-alike module, each a directory outside the
	// tree that the root go.mod replaces in, as a dependency comes from the module cache.
	tree := func(t testing.TB) (root, ext string) {
		root, ext = t.TempDir(), t.TempDir()
		files := map[string]string{
			"ext/mid/go.mod":   "module example.org/mid\n\ngo 1.26.0\n\nrequire " + other + " v0.1.0\n",
			"ext/mid/mid.go":   "package mid\n\nimport _ \"" + other + "\"\n",
			"ext/other/go.mod": "module " + other + "\n\ngo 1.26.0\n",
			"ext/other/o.go":   "package other\n",
			"root/go.mod": "module " + modPath + "\n\ngo 1.26.0\n\nrequire (\n\texample.org/mid v0.1.0\n\t" + other + " v0.1.0 // indirect\n)\n\n" +
				"replace (\n\texample.org/mid => " + filepath.Join(ext, "mid") + "\n\t" + other + " => " + filepath.Join(ext, "other") + "\n)\n",
			"root/tools/x/x.go": "package x\n\nimport _ \"example.org/mid\"\n",
		}
		for _, m := range modules[1:] {
			files["root/"+m+"/go.mod"] = "module " + modPath + "/" + m + "\n\ngo 1.26.0\n"
			files["root/"+m+"/x.go"] = "package x\n"
		}
		for _, f := range []string{decisionsFile, "docs/design/licence-audit-2026-11.md"} {
			b, err := os.ReadFile(filepath.Join("..", "..", f))
			if err != nil {
				t.Fatal(err)
			}
			files["root/"+f] = string(b)
		}
		for name, body := range files {
			p := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(name, "root/")))
			if dir, ok := strings.CutPrefix(name, "ext/"); ok {
				p = filepath.Join(ext, filepath.FromSlash(dir))
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return root, ext
	}
	findings := func(t testing.TB, root string) string {
		in, err := gather(root)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(check(reg, in), "\n")
	}
	t.Setenv("GOWORK", "") // the go command finds a go.work above the directory it runs in
	for _, tc := range []struct {
		name string
		body func(t testing.TB)
	}{
		{"a look-alike module path", func(t testing.TB) {
			root, _ := tree(t)
			if got := findings(t, root); !strings.Contains(got, other+" v0.1.0: no entry has it in modules or contains") {
				t.Errorf("U7 finds\n%s\nwant %s with no entry", got, other)
			}
		}},
		{"a replacement in a go.mod", func(t testing.TB) {
			root, ext := tree(t)
			if got, want := findings(t, root), "example.org/mid v0.1.0: the build of . takes it from "+filepath.Join(ext, "mid"); !strings.Contains(got, want) {
				t.Errorf("U7 finds\n%s\nwant %q", got, want)
			}
		}},
		{"a module of the repository from a copy", func(t testing.TB) {
			root, _ := tree(t)
			for name, body := range map[string]string{
				"sdk/remote/go.mod":                 "module " + modPath + "/sdk/remote\n\ngo 1.26.0\n\nrequire " + modPath + "/sdk/kernel v0.0.0\n\nreplace " + modPath + "/sdk/kernel => ./testdata/kernel\n",
				"sdk/remote/x.go":                   "package x\n\nimport _ \"" + modPath + "/sdk/kernel\"\n",
				"sdk/remote/testdata/kernel/go.mod": "module " + modPath + "/sdk/kernel\n\ngo 1.26.0\n",
				"sdk/remote/testdata/kernel/k.go":   "package kernel\n",
			} {
				p := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got, want := findings(t, root), modPath+"/sdk/kernel: the build of sdk/remote takes it from "+filepath.Join(root, "sdk", "remote", "testdata", "kernel"); !strings.Contains(got, want) {
				t.Errorf("U7 finds\n%s\nwant %q", got, want)
			}
		}},
		{"a workspace that replaces a dependency", func(t testing.TB) {
			root, ext := tree(t)
			for name, body := range map[string]string{
				filepath.Join(ext, "fork", "go.mod"):  "module example.org/mid\n\ngo 1.26.0\n\nrequire example.org/extra v0.1.0\n",
				filepath.Join(ext, "fork", "mid.go"):  "package mid\n\nimport _ \"example.org/extra\"\n",
				filepath.Join(ext, "extra", "go.mod"): "module example.org/extra\n\ngo 1.26.0\n",
				filepath.Join(ext, "extra", "e.go"):   "package extra\n",
				filepath.Join(root, "go.work"): "go 1.26.0\n\nuse (\n\t.\n\t./sdk\n\t./sdk/kernel\n\t./sdk/testkit\n\t./sdk/remote\n\t./sdk/remotehost\n)\n\n" +
					"replace (\n\texample.org/mid => " + filepath.Join(ext, "fork") + "\n\texample.org/extra => " + filepath.Join(ext, "extra") + "\n)\n",
			} {
				if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := findings(t, root); strings.Contains(got, "example.org/extra") || strings.Contains(got, filepath.Join(ext, "fork")) {
				t.Errorf("U7 reads the workspace:\n%s", got)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.body(t) })
	}
}

// make check and the test job of CI build every module outside any workspace, as the
// builder does (ADR-044), so that a go.work file in or above the tree takes no module
// of a build elsewhere than its go.mod says.
func TestNoWorkspaceInStep(t *testing.T) {
	for file, re := range map[string]*regexp.Regexp{
		"Makefile":                 regexp.MustCompile(`(?m)^export GOWORK :?= off$`),
		".github/workflows/ci.yml": regexp.MustCompile(`(?m)^  GOWORK: "off"$`),
	} {
		b, err := os.ReadFile(filepath.Join("..", "..", file))
		if err != nil {
			t.Fatal(err)
		}
		if !re.Match(b) {
			t.Errorf("%s does not set GOWORK=off for every step", file)
		}
	}
}

// gather reads what each image definition under dist/ bakes in: at S2a, the toolchain
// that the builder image holds (ADR-054 decision 12; ADR-044 decision 4).
func TestGatherBakes(t *testing.T) {
	root := filepath.Join("..", "..")
	var bakes []baked
	for _, f := range []string{"dist/builder/image.yaml"} {
		b, err := readBakes(root, f)
		if err != nil {
			t.Fatal(err)
		}
		bakes = append(bakes, b...)
	}
	if want := (baked{Definition: "dist/builder/image.yaml", Entry: "go-toolchain", Version: "go1.26.8"}); !slices.Contains(bakes, want) {
		t.Errorf("the bakes of the builder image %+v lack %+v", bakes, want)
	}
}

// Each case breaks one clause of ADR-054 decision 12 and U7 names it.
func TestEachClauseFails(t *testing.T) {
	edit := func(old, new string) string {
		if !strings.Contains(base, old) {
			t.Fatalf("base holds no %q", old)
		}
		return strings.Replace(base, old, new, 1)
	}
	for _, c := range []struct {
		name, src, want string
		in              func(*inputs)
	}{
		{name: "unknown key", src: edit("    form: library\n", "    form: library\n    colour: red\n"), want: "colour"},
		{name: "missing required key", src: edit("    mark: needs-approval\n    contains:", "    contains:"), want: "lib: mark is required"},
		{name: "value outside an enumeration", src: edit("verdict: ok\n    modes: [tool]", "verdict: fine\n    modes: [tool]"), want: "tool: verdict"},
		{name: "mode outside the list", src: edit("modes: [tool]", "modes: [borrow]"), want: "tool: mode"},
		{name: "id twice", src: edit("  - id: tool\n", "  - id: lib\n"), want: "lib: id is not unique"},
		{name: "process with no role", src: edit("    role: metrics-store\n", ""), want: "store: role is required"},
		{name: "conditions missing", src: edit("    conditions:\n      - {condition: run unmodified as a separate process, row: L2}\n", ""), want: "store: verdict ok-with-conditions needs conditions"},
		{name: "evidence missing", src: edit("    evidence:\n      - {source: https://example.org/tool/LICENSE, read: 2026-11-23, version: v8.0.0}\n", ""), want: "tool: evidence is required"},
		{name: "OR with no elected", src: edit("licence: MIT\n    verdict: ok\n    modes: [tool]", "licence: MIT OR GPL-2.0-only\n    verdict: ok\n    modes: [tool]"), want: "tool: licence holds OR"},
		{name: "unverified", src: edit("verdict: ok\n    modes: [tool]", "verdict: unverified\n    modes: [tool]"), want: "tool: unverified"},
		{name: "default not ok", src: edit("verdict: ok\n    modes: [link]\n    evidence:\n      - {source: example.org/lib", "verdict: optional-plugin-only\n    modes: [link]\n    evidence:\n      - {source: example.org/lib"), want: "lib: default"},
		{name: "refused entry in a dist file", src: base, in: func(i *inputs) { i.dist["dist/dist.yaml"] = "modules: [refused]\n" }, want: "refused: a replace-or-rebuild entry appears in dist/dist.yaml"},
		{name: "AGPL with modules", src: edit("    licence: AGPL-3.0-only\n", "    modules: [example.org/store]\n    licence: AGPL-3.0-only\n"), want: "store: an AGPL entry has modules"},
		{name: "ship with no sbom", src: edit("modes: [pull]", "modes: [ship]"), want: "store: a ship entry needs sbom and source"},
		{name: "linked licence outside L7", src: edit("licence: MIT\n    verdict: ok\n    modes: [link]", "licence: GPL-2.0-only\n    verdict: ok\n    modes: [link]"), want: "lib: linked licence GPL-2.0-only is outside L7"},
		{name: "MPL-2.0 with no condition of L7 or L8", src: edit("row: L8", "row: L3"), want: "river-like: MPL-2.0 needs a condition"},
		{name: "module with no entry", src: base, in: func(i *inputs) { i.graph["example.org/new"] = "v1.0.0" }, want: "example.org/new v1.0.0: no entry"},
		{name: "pin moved in the graph", src: base, in: func(i *inputs) { i.graph["example.org/lib"] = "v1.1.0" }, want: "example.org/lib: the build selects v1.1.0, the pin is v1.0.0"},
		{name: "pin moved in a build list", src: base, in: func(i *inputs) { i.builds["example.org/lib"] = []string{"v1.0.0", "v1.2.0"} }, want: "example.org/lib: the build selects v1.2.0, the pin is v1.0.0"},
		{name: "contains moved", src: base, in: func(i *inputs) { i.graph["example.org/dep"] = "v0.3.0" }, want: "example.org/dep: the build selects v0.3.0, the pin is v0.2.0"},
		{name: "AGPL component outside the boundary list", src: base, in: func(i *inputs) { i.agplBoundary = nil }, want: "metrics-store: AGPL"},
		{name: "AGPL from the licence record", src: base, in: func(i *inputs) { i.record["gateway"] = "AGPL-3.0-only; Apache-2.0 sub-trees" }, want: "gateway: AGPL"},
		{name: "baked-in tool with no ship entry", src: base, in: func(i *inputs) {
			i.bakes = []baked{{Definition: "dist/builder/image.yaml", Entry: "tool", Version: "v8.0.0"}}
		}, want: "dist/builder/image.yaml bakes in tool v8.0.0: no entry of mode ship at that pin"},
		{name: "baked-in tool at another pin", src: edit("modes: [tool]", "role: builder\n    modes: [tool, ship]\n    sbom: the image SBOM\n    source: THIRD_PARTY_LICENSES/ of the image"), in: func(i *inputs) {
			i.bakes = []baked{{Definition: "dist/builder/image.yaml", Entry: "tool", Version: "v8.1.0"}}
		}, want: "dist/builder/image.yaml bakes in tool v8.1.0: no entry of mode ship at that pin"},
		{name: "baked-in tool with no entry", src: base, in: func(i *inputs) {
			i.bakes = []baked{{Definition: "dist/builder/image.yaml", Entry: "absent", Version: "v1.0.0"}}
		}, want: "dist/builder/image.yaml bakes in absent v1.0.0: no entry of mode ship at that pin"},
	} {
		in := baseInputs()
		if c.in != nil {
			c.in(&in)
		}
		got := run(t, c.src, in)
		if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, c.want) }) {
			t.Errorf("%s: want a finding with %q, got:\n%s", c.name, c.want, strings.Join(got, "\n"))
		}
	}
}

// U7 holds each version that an entry records for a module, in its modules or in its
// contains, to what the builds select, and not only that of the last entry in the file
// that records it: the contains of sigstore-go records grpc-go, protobuf-go and
// golang.org/x/net at the pins of their own entries (ADR-054 decisions 6 and 28). Two
// entries that record one module at different versions fail even where no build
// selects it.
func TestEveryRecordedVersionIsHeld(t *testing.T) {
	src := strings.Replace(base, "{module: example.org/dep, version: v0.2.0, licence: BSD-3-Clause}",
		"{module: example.org/dep, version: v0.1.0, licence: BSD-3-Clause}\n      - {module: example.org/gone, version: v1.0.0, licence: MIT}", 1)
	src = strings.Replace(src, "    mark: needs-approval\n    default: false\n  - id: tool",
		"    mark: needs-approval\n    contains:\n      - {module: example.org/dep, version: v0.2.0, licence: BSD-3-Clause}\n"+
			"      - {module: example.org/gone, version: v1.1.0, licence: MIT}\n    default: false\n  - id: tool", 1)
	if src == base {
		t.Fatal("the edit of base matched nothing")
	}
	got := run(t, src, baseInputs())
	for _, want := range []string{
		"example.org/dep: the build selects v0.2.0, the pin is v0.1.0 in the entry lib",
		"example.org/gone: lib records v1.0.0, river-like records v1.1.0",
	} {
		if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, want) }) {
			t.Errorf("want a finding with %q, got:\n%s", want, strings.Join(got, "\n"))
		}
	}
	if slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "in the entry river-like") }) {
		t.Errorf("a finding on the record that the build selects:\n%s", strings.Join(got, "\n"))
	}
}

// A data set that a shipped artifact embeds has an entry of form content that names
// the embedded file (ADR-054 decisions 5 and 12): at S2a the SPDX list data, which
// aiopsctl embeds as internal/authoring/spdx.txt and internal/builder/spdx-corpus.tar.gz.
// An entry's names may be empty only for a contract that an item of exceptions covers
// (ADR-054 decision 3): an empty list elsewhere leaves U1 nothing to look for.
func TestEmptyNamesOnlyForAContract(t *testing.T) {
	src := strings.Replace(base, "    names: [tool]\n", "    names: []\n", 1)
	if src == base {
		t.Fatal("base holds no names of tool")
	}
	if got := run(t, src, baseInputs()); !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "tool: names") }) {
		t.Errorf("U7 passes a process entry with an empty names list: %q", got)
	}
	contract := strings.Replace(base, "  - id: tool\n    names: [tool]\n    form: process\n    behind: none\n    pin: v8.0.0\n    licence: MIT\n    verdict: ok\n    modes: [tool]\n",
		"  - id: contract\n    names: []\n    form: contract\n    behind: none\n    licence: MIT\n    verdict: ok\n    modes: [none]\n", 1)
	contract = strings.Replace(contract, "exceptions:\n", "exceptions:\n  - {item: the contract, tokens: [contract], places: [sdk/], source: ADR-054 decision 3}\n", 1)
	if contract == base || !strings.Contains(contract, "tokens: [contract]") {
		t.Fatal("base holds no tool entry to make a contract of")
	}
	if got := run(t, contract, baseInputs()); len(got) != 0 {
		t.Errorf("U7 fails a contract whose empty names list an item of exceptions lists:\n%s", strings.Join(got, "\n"))
	}
}

func TestEmbeddedDataSetNeedsAContentEntry(t *testing.T) {
	root := embedTree(t)
	t.Setenv("GOWORK", "")
	in := baseInputs()
	embedded, err := readEmbedded(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(embedded, "cmd/aiops/data.txt") {
		t.Fatalf("readEmbedded reads %v, want cmd/aiops/data.txt", embedded)
	}
	in.embedded = embedded
	got := run(t, base, in)
	if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "cmd/aiops/data.txt") }) {
		t.Errorf("U7 passes a register with no entry for the embedded data set cmd/aiops/data.txt: %q", got)
	}
}

// A content set has an entry when an entry of form content names its directory or its
// embedded file (ADR-054 decisions 5 and 12). Evidence of a library, or any entry of
// another form, does not cover an embedded data set; and a field names a path as a whole
// path or a directory that holds it, never as a substring of another path.
func TestEmbeddedDataSetNamedByAContentEntry(t *testing.T) {
	in := baseInputs()
	in.embedded = []string{"cmd/aiops/data.txt"}
	library := strings.Replace(base, "example.org/lib@v1.0.0 LICENSE", "cmd/aiops/data.txt and example.org/lib@v1.0.0 LICENSE", 1)
	if library == base {
		t.Fatal("base holds no library evidence")
	}
	if got := run(t, library, in); !slices.ContainsFunc(got, func(s string) bool {
		return strings.Contains(s, "cmd/aiops/data.txt: no entry names this embedded data set")
	}) {
		t.Errorf("U7 accepts cmd/aiops/data.txt named only in the evidence of a library: %q", got)
	}
	for _, tc := range []struct {
		evidence string
		want     bool
	}{
		{"cmd/aiops/data.txt", true},
		{"cmd/aiops", true},
		{"cmd/aiops/", true},
		{"xcmd/aiops/data.txt", false},
		{"other/cmd/aiops/data.txt", false},
		{"cmd/aiops/data.txt.bak", false},
	} {
		got := run(t, contentRegister(tc.evidence), in)
		if found := slices.ContainsFunc(got, func(s string) bool {
			return strings.Contains(s, "cmd/aiops/data.txt: no entry names this embedded data set")
		}); found == tc.want {
			t.Errorf("content entry with evidence %q: finding %v, want found=%v (all: %q)", tc.evidence, found, !tc.want, got)
		}
	}
}

// contentRegister adds a form content entry whose evidence names the given path text to
// base, which names no embedded file.
func contentRegister(evidence string) string {
	entry := "  - id: content\n    names: [content]\n    form: content\n    behind: none\n    licence: MIT\n    verdict: ok\n    modes: [copy]\n" +
		"    evidence:\n      - {source: \"" + evidence + "\", read: 2026-12-15, version: v1}\n    mark: needs-approval\n    default: false\n"
	src := strings.Replace(base, "exceptions:\n", entry+"exceptions:\n", 1)
	if src == base {
		panic("base holds no exceptions list")
	}
	return src
}

// embedTree writes a repository that embeds one data set of another project: cmd/aiops
// carries //go:embed data.txt, and the register is base, which names no embedded file.
func embedTree(t testing.TB) string {
	t.Helper()
	root := depsRepo(t, base, "", depsRecord)
	files := map[string]string{
		"cmd/aiops/main.go":  "package main\n\nimport _ \"embed\"\n\n//go:embed data.txt\nvar data string\n\nfunc main() { _ = data }\n",
		"cmd/aiops/data.txt": "a data set of another project\n",
	}
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// nestedEmbedTree writes a repository whose cmd/aiops imports a package of the nested
// module sdk/remote, which embeds a data set of another project. The register is base,
// which names no embedded file.
func nestedEmbedTree(t testing.TB) string {
	t.Helper()
	root := depsRepo(t, base, "", depsRecord)
	files := map[string]string{
		"go.mod": "module " + modPath + "\n\ngo 1.26.0\n\nrequire " + modPath + "/sdk/remote v0.0.0\n\nreplace " + modPath + "/sdk/remote => ./sdk/remote\n",
		"cmd/aiops/main.go": "package main\n\nimport (\n\t_ \"embed\"\n\t_ \"" + modPath + "/sdk/remote\"\n)\n\n" +
			"//go:embed data.txt\nvar data string\n\nfunc main() { _ = data }\n",
		"cmd/aiops/data.txt":  "a data set of another project\n",
		"sdk/remote/x.go":     "package x\n\nimport _ \"embed\"\n\n//go:embed data.txt\nvar data string\n",
		"sdk/remote/data.txt": "a data set of another project\n",
	}
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// A //go:embed of a package of a nested module of the repository is embedded in the
// shipped binary as much as one of the root module, and an unclassified file there fails
// U7 (ADR-054 decisions 5 and 12).
func TestNestedModuleEmbeddedFileIsClassified(t *testing.T) {
	t.Setenv("GOWORK", "")
	root := nestedEmbedTree(t)
	embedded, err := readEmbedded(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(embedded, "sdk/remote/data.txt") {
		t.Errorf("readEmbedded returns %v, want sdk/remote/data.txt", embedded)
	}
	if err := runCheck(root, false); err == nil || !strings.Contains(err.Error(), "sdk/remote/data.txt") {
		t.Errorf("U7 on a nested module that embeds an unclassified file: %v, want a finding naming sdk/remote/data.txt", err)
	}
}

// A module under contrib/ is a module of the repository: a file that it embeds is in
// aiops-contrib and needs an entry, its own manifest aside, and U7 holds each module that
// its tests alone build to the register too (ADR-054 decisions 5, 12 and 28; ADR-044,
// addition of 2026-12-23 for S6a).
func TestContribModuleIsRead(t *testing.T) {
	t.Setenv("GOWORK", "")
	root := depsRepo(t, base, "", depsRecord)
	const hello = modPath + "/contrib/hello"
	for name, body := range map[string]string{
		"go.mod":                              "module " + modPath + "\n\ngo 1.26.0\n\nrequire " + hello + " v0.0.0\n\nreplace " + hello + " => ./contrib/hello\n",
		"cmd/aiops-contrib/main.go":           "package main\n\nimport _ \"" + hello + "\"\n\nfunc main() {}\n",
		"contrib/hello/go.mod":                "module " + hello + "\n\ngo 1.26.0\n\nrequire example.org/extra v0.1.0\n\nreplace example.org/extra => ./testdata/extra\n",
		"contrib/hello/plugin.go":             "package hello\n\nimport _ \"embed\"\n\n//go:embed data.txt\nvar data string\n\n//go:embed plugin.yaml\nvar manifest string\n",
		"contrib/hello/plugin_test.go":        "package hello\n\nimport _ \"example.org/extra\"\n",
		"contrib/hello/plugin.yaml":           "id: contrib/hello\n",
		"contrib/hello/data.txt":              "a data set of another project\n",
		"contrib/hello/testdata/extra/go.mod": "module example.org/extra\n\ngo 1.26.0\n",
		"contrib/hello/testdata/extra/x.go":   "package extra\n",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(body), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	err := runCheck(root, false)
	if err == nil {
		t.Fatal("U7 passes a contrib module with an embedded data set and a test dependency of no entry")
	}
	for _, want := range []string{"contrib/hello/data.txt: no entry names this embedded data set", "example.org/extra v0.1.0: no entry has it"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("U7 finds\n%v\nwant %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "contrib/hello/plugin.yaml: no entry") {
		t.Errorf("U7 wants an entry for the manifest of a contrib plugin: %v", err)
	}
}

// Every file that a //go:embed of the package graph of aiops or aiopsctl embeds is
// first-party by its pattern or covered by an entry that names it (ADR-054 decisions 5,
// 6 and 12): a new embedded file that is neither fails U7 naming it, and the embedded
// files of the repository pass.
func TestEveryEmbeddedFileIsClassified(t *testing.T) {
	root := embedTree(t)
	t.Setenv("GOWORK", "")
	err := runCheck(root, false)
	if err == nil || !strings.Contains(err.Error(), "cmd/aiops/data.txt") {
		t.Errorf("U7 on a tree that embeds an unclassified file: %v, want a finding naming cmd/aiops/data.txt", err)
	}
	embedded, err := readEmbedded(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"internal/authoring/spdx.txt", "internal/builder/spdx-corpus.tar.gz", "internal/builder/stdnotices.txt", "plugins/web/assets/fonts/plex-sans.woff2"} {
		if !slices.Contains(embedded, want) {
			t.Errorf("readEmbedded of the repository returns %v, which lacks %s", embedded, want)
		}
	}
	for _, foreign := range []string{"plugins/web/assets/fonts/plex-sans.woff2", "plugins/web/assets/other.woff2"} {
		if isFirstPartyEmbedded(foreign) {
			t.Errorf("%s passes as a file of our own", foreign)
		}
	}
	if bad := check(repositoryRegister(t), inputs{embedded: embedded}); len(bad) > 0 {
		t.Errorf("U7 fails the embedded files of the repository:\n%s", strings.Join(bad, "\n"))
	}
}

// Quoted patterns and directory walks follow the build, not the source's
// spelling. Files excluded by the build are not part of the shipped data set.
func TestRegisterReadsOnlyTheFilesGoEmbeds(t *testing.T) {
	root := embedTree(t)
	dir := filepath.Join(root, "cmd", "aiops")
	if err := os.Mkdir(filepath.Join(dir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"main.go": `package main
import "embed"
//go:embed "release notes.txt" data
var files embed.FS
func main() { _ = files }
`,
		"release notes.txt": "notes",
		"data/version":      "release",
		"data/.draft":       "not shipped",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	err := runCheck(root, false)
	if err == nil || !strings.Contains(err.Error(), "cmd/aiops/release notes.txt") ||
		!strings.Contains(err.Error(), "cmd/aiops/data/version") || strings.Contains(err.Error(), "cmd/aiops/data/.draft") {
		t.Errorf("want findings for the two shipped files only, got %v", err)
	}
}

// The modules build list of each signed distribution manifest, dist/distribution.yaml,
// is held to the entries as the go.mod build lists are (ADR-054 decisions 6 and 12): a
// path with no entry and a version that differs from its entry's pin or contains
// version both fail.
func TestDistributionModulesHeld(t *testing.T) {
	in := baseInputs()
	in.dist["dist/distribution.yaml"] = "modules:\n" +
		"  - {path: example.org/lib, version: v1.1.0}\n" +
		"  - {path: example.org/dep, version: v0.3.0}\n" +
		"  - {path: example.org/new, version: v1.0.0}\n"
	got := run(t, base, in)
	for _, want := range []string{
		"example.org/lib: the build selects v1.1.0, the pin is v1.0.0",
		"example.org/dep: the build selects v0.3.0, the pin is v0.2.0",
		"example.org/new v1.0.0: no entry",
	} {
		if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, want) }) {
			t.Errorf("want a finding with %q, got:\n%s", want, strings.Join(got, "\n"))
		}
	}
}

// elected is one side of an OR group, and the ids checked against the modes are the AND
// terms with each OR group replaced by its elected side (ADR-054 decisions 3, 4 and 12):
// an elected id outside the OR sides fails, and an LGPL AND term still fails L7 beside
// an OR group.
func TestElectedSideAndAndTerms(t *testing.T) {
	outside := strings.Replace(base, "licence: MIT\n    verdict: ok\n    modes: [link]",
		"licence: Apache-2.0 AND MIT AND (Apache-2.0 OR GPL-2.0-or-later)\n    elected: MIT\n    verdict: ok\n    modes: [link]", 1)
	if outside == base {
		t.Fatal("base holds no lib licence")
	}
	if got := run(t, outside, baseInputs()); !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "lib: licence holds OR") }) {
		t.Errorf("U7 accepts elected MIT, which is no side of the OR group: %q", got)
	}
	lgpl := strings.Replace(base, "licence: MIT\n    verdict: ok\n    modes: [link]",
		"licence: MIT AND LGPL-2.1-only AND (Apache-2.0 OR GPL-2.0-or-later)\n    elected: Apache-2.0\n    verdict: ok\n    modes: [link]", 1)
	if got := run(t, lgpl, baseInputs()); !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "lib: linked licence LGPL-2.1-only is outside L7") }) {
		t.Errorf("U7 drops the LGPL AND term beside an OR group: %q", got)
	}
}

// The licence of an entry is an SPDX expression (ADR-054 decision 3), and an entry that
// breaks decision 3 or holds OR with no elected fails U7 (decision 12): a malformed
// expression is itself a failure that names the entry, with no fallback to its flat ids.
func TestMalformedLicenceExpressionIsRejected(t *testing.T) {
	for _, expr := range []string{"Apache-2.0 OR", "(MIT AND"} {
		src := strings.Replace(base, "licence: MIT\n    verdict: ok\n    modes: [link]",
			"licence: "+expr+"\n    verdict: ok\n    modes: [link]", 1)
		if got := run(t, src, baseInputs()); !slices.ContainsFunc(got, func(s string) bool {
			return strings.Contains(s, "lib: licence is not an SPDX expression")
		}) {
			t.Errorf("U7 accepts the malformed licence %q of lib: %q", expr, got)
		}
	}
}

// The licence of an entry is an SPDX expression (ADR-054 decision 3), and decision 12
// fails an entry that breaks decision 3: a character outside an SPDX id, an operator or
// a parenthesis is a lexical error, not something licenceTokens skips, so neither MIT/
// nor MIT, nor MIT!AND Apache-2.0 becomes a valid expression.
func TestLicenceLexicalErrorsAreRejected(t *testing.T) {
	for _, expr := range []string{"MIT/", "MIT,", "MIT!AND Apache-2.0", "Apache-2.0 OR, MIT"} {
		if _, ok := parseLicenceExpr(expr); ok {
			t.Errorf("parseLicenceExpr accepts the malformed licence %q", expr)
		}
		src := strings.Replace(base, "licence: MIT\n    verdict: ok\n    modes: [link]",
			"licence: "+expr+"\n    elected: MIT\n    verdict: ok\n    modes: [link]", 1)
		if src == base {
			t.Fatal("base holds no lib licence")
		}
		if got := run(t, src, baseInputs()); !slices.ContainsFunc(got, func(s string) bool {
			return strings.Contains(s, "lib: licence is not an SPDX expression")
		}) {
			t.Errorf("U7 accepts the malformed licence %q of lib: %q", expr, got)
		}
	}
}

// The licence of an entry is an SPDX expression (ADR-054 decision 3), and decision 12
// fails an entry that breaks decision 3. Every id and every WITH exception has a
// lexical form with at least one alphanumeric character, and a single trailing plus is
// allowed only on a normal licence id, not embedded and not on a LicenseRef, NONE or an
// exception: the tool entry is a process whose licence no mode filters, so U7 itself
// must reject punctuation-only ids such as ++ and malformed plus suffixes.
func TestLicenceIdsAndExceptionsHaveLexicalForm(t *testing.T) {
	edit := func(expr string) string {
		src := strings.Replace(base, "licence: MIT\n    verdict: ok\n    modes: [tool]",
			"licence: \""+expr+"\"\n    verdict: ok\n    modes: [tool]", 1)
		if src == base {
			t.Fatal("base holds no tool licence")
		}
		return src
	}
	for _, expr := range []string{
		"+", "-", ".", "++", "MIT AND ++",
		"MIT++", "MIT+Apache-2.0", "+MIT", "LicenseRef-Foo+",
		"MIT WITH +", "MIT WITH -", "MIT WITH Classpath-exception-2.0+",
	} {
		if got := run(t, edit(expr), baseInputs()); !slices.ContainsFunc(got, func(s string) bool {
			return strings.Contains(s, "tool: licence is not an SPDX expression")
		}) {
			t.Errorf("U7 accepts the malformed licence %q of tool: %q", expr, got)
		}
	}
	for _, expr := range []string{
		"GPL-2.0+", "GPL-2.0-or-later WITH GCC-exception-3.1",
		"MIT AND LicenseRef-Foo", "LicenseRef-Refused-EULA", "NONE",
	} {
		if got := run(t, edit(expr), baseInputs()); len(got) != 0 {
			t.Errorf("U7 rejects the valid licence %q of tool: %q", expr, got)
		}
	}
}

// An entry with mode pull, or a shipped upstream image, carries its images (ADR-054
// decision 3, table row images); the builder image, which the project builds itself and
// whose evidence names dist/builder/image.yaml, is exempt.
func TestImagesRequiredWhenPulledOrShipped(t *testing.T) {
	const images = "    images:\n      - {ref: \"example.org/store@sha256:0000000000000000000000000000000000000000000000000000000000000000\", key: store}\n"
	pulled := strings.Replace(base, images, "", 1)
	if pulled == base {
		t.Fatal("base holds no images of store")
	}
	if got := run(t, pulled, baseInputs()); !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "store: images") }) {
		t.Errorf("U7 passes a pull entry with no images: %q", got)
	}
	shipped := strings.Replace(pulled, "modes: [pull]", "modes: [ship]\n    sbom: the image SBOM\n    source: THIRD_PARTY_LICENSES/ of the image", 1)
	if got := run(t, shipped, baseInputs()); !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "store: images") }) {
		t.Errorf("U7 passes a shipped upstream image with no images: %q", got)
	}
}

// Each image of an entry is a reference by digest, with the role key that a chart,
// compose file or template holds it under (ADR-054 decision 3): a bare digest is no
// reference, a tag without a digest is not pinned, and the key may not be empty. The
// existing tag-and-digest, qcow2-and-digest and repository-and-digest rows stay valid.
func TestImagesAreReferencesByDigestWithAKey(t *testing.T) {
	const (
		zeros = "0000000000000000000000000000000000000000000000000000000000000000"
		row   = "    images:\n      - {ref: \"" + fullRefForTest + "\", key: store}\n"
	)
	with := func(t testing.TB, images string) string {
		t.Helper()
		src := strings.Replace(base, row, images, 1)
		if src == base {
			t.Fatal("base holds no images of store")
		}
		return src
	}
	for _, tc := range []struct{ name, images, want string }{
		{"bare digest", "    images:\n      - {ref: \"sha256:" + zeros + "\", key: store}\n", "not a reference by digest"},
		{"tag without a digest", "    images:\n      - {ref: \"example.org/store:latest\", key: store}\n", "not a reference by digest"},
		{"short digest", "    images:\n      - {ref: \"example.org/store@sha256:abc\", key: store}\n", "not a reference by digest"},
		{"empty key", "    images:\n      - {ref: \"example.org/store@sha256:" + zeros + "\", key: \"\"}\n", "has no key"},
		{"missing key", "    images:\n      - {ref: \"example.org/store@sha256:" + zeros + "\"}\n", "has no key"},
	} {
		got := run(t, with(t, tc.images), baseInputs())
		if !slices.ContainsFunc(got, func(s string) bool {
			return strings.Contains(s, "store: image") && strings.Contains(s, tc.want)
		}) {
			t.Errorf("%s: want a finding with %q, got: %q", tc.name, tc.want, got)
		}
	}
	valid := "    images:\n" +
		"      - {ref: \"postgres:16.15-trixie@sha256:" + zeros + "\", key: one}\n" +
		"      - {ref: \"Fedora-Cloud-Base-Generic-45-1.4.x86_64.qcow2@sha256:" + zeros + "\", key: two}\n" +
		"      - {ref: \"docker.io/library/python@sha256:" + zeros + "\", key: three}\n"
	if got := run(t, with(t, valid), baseInputs()); len(got) != 0 {
		t.Errorf("U7 rejects tag, qcow2 or repository references by digest: %q", got)
	}
}

// fullRefForTest is the valid image reference of base.
const fullRefForTest = "example.org/store@sha256:0000000000000000000000000000000000000000000000000000000000000000"

// The readers of 00 §3.2, of the AGPL boundary list and of the licence record find
// what the documents hold.
func TestDocumentReaders(t *testing.T) {
	root := filepath.Join("..", "..")
	dec, err := os.ReadFile(filepath.Join(root, "docs/architecture/00-decisions.md"))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := os.ReadFile(filepath.Join(root, "docs/design/licence-audit-2026-11.md"))
	if err != nil {
		t.Fatal(err)
	}
	ids, boundary := sec32(string(dec)), boundaryList(string(dec))
	for _, id := range []string{"gateway", "kernel-db", "dashboard-ui", "profiles-store"} {
		if !slices.Contains(ids, id) {
			t.Errorf("00 §3.2 ids %v lack %s", ids, id)
		}
	}
	if want := []string{"dashboard-ui", "metrics-store", "logs-store", "traces-store", "profiles-store"}; !slices.Equal(boundary, want) {
		t.Errorf("boundary list %v, want %v", boundary, want)
	}
	licences := recordLicences(string(rec))
	if !strings.HasPrefix(licences["dashboard-ui"], "AGPL") || !strings.HasPrefix(licences["gateway"], "Apache-2.0") {
		t.Errorf("record licences: dashboard-ui %q, gateway %q", licences["dashboard-ui"], licences["gateway"])
	}
}
