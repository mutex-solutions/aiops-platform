// SPDX-License-Identifier: Apache-2.0

package vet

import (
	"go/build"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// put writes each file under root, by slash path.
func put(t testing.TB, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const sdk = "github.com/mutex-solutions/aiops-platform"

// Step 3 of plugin check runs the import analyzer and plugin vet of make check on a
// plugin of any module, with no checkout of this repository (ADR-060 decision 23;
// 07-c4-plugin-sdk.md:1569): the plugin directory may sit below its module root, an
// import is judged against the module's own path, and each finding names its file,
// relative to the plugin directory, and its line.
func TestModuleRunsTheAnalyzerAndVetFromAnyModuleRoot(t *testing.T) {
	root := t.TempDir()
	put(t, root, map[string]string{
		"go.mod":            "module example.com/acme\n\ngo 1.26.0\n",
		"echo/plugin.yaml":  "id: acme/echo\n",
		"other/plugin.yaml": "id: acme/other\n",
		"other/plugin.go":   "package other\n",
		"shared/shared.go":  "package shared\n",
		"echo/plugin.go": `package echo

import (
	_ "` + sdk + `/sdk/def/echoers/v0/fake"
	_ "` + sdk + `/sdk/kernel"
	_ "` + sdk + `/plugins/clock"
	_ "example.com/acme/echo/internal/client"
	_ "example.com/acme/other"
	_ "example.com/acme/shared"
)

func init() {}
`,
		"echo/extra.go":                  "package echo\n\nimport _ \"" + sdk + "/sdk/gate\"\nimport _ \"" + sdk + "/sdk/guard\"\nimport _ \"" + sdk + "/sdk/readtool\"\nimport _ \"" + sdk + "/sdk/entity\"\n",
		"echo/internal/client/client.go": "package client\n\nfunc start(f func()) { go f() }\n",
		"echo/plugin_test.go":            "package echo_test\n\nimport _ \"" + sdk + "/sdk/def/echoers/v0/fake\"\n",
		"echo/testdata/x/x.go":           "package x\n\nfunc init() {}\n",
	})
	got, err := Module(filepath.Join(root, "echo"), Std{})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, f := range got {
		if f.File == "" || f.Line == 0 {
			t.Errorf("a finding with no file or line: %+v", f)
		}
		lines = append(lines, f.String())
	}
	report := strings.Join(lines, "\n")
	for _, want := range []string{
		"plugin.go:4: imports " + sdk + "/sdk/def/echoers/v0/fake: no fake or sdk/testkit package in a non-test file",
		"plugin.go:6: imports " + sdk + "/plugins/clock: a plugin imports",
		"plugin.go:8: imports example.com/acme/other: a plugin imports",
		"plugin.go:12: init function",
		"extra.go:1: everything of a plugin but plugin.go is under internal/",
		"internal/client/client.go:3: bare go statement",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("no finding %q in:\n%s", want, report)
		}
	}
	if len(got) != 6 {
		t.Errorf("%d findings, want 6:\n%s", len(got), report)
	}
	for _, clean := range []string{"plugin.go:5:", "plugin.go:7:", "plugin.go:9:", "plugin_test.go", "testdata"} {
		if strings.Contains(report, clean) {
			t.Errorf("a finding on %s, which the rules allow:\n%s", clean, report)
		}
	}
}

// A plugin of this repository, which make check and CI hold to plugin check (ADR-060
// decision 32, standing rule 2), imports its own packages, as its external tests do,
// and no other plugin.
func TestModuleOfAPluginOfThisRepository(t *testing.T) {
	root := t.TempDir()
	put(t, root, map[string]string{
		"go.mod":                       "module " + sdk + "\n\ngo 1.26.0\n",
		"plugins/echo/plugin.yaml":     "id: aiops/echo\n",
		"plugins/echo/plugin.go":       "package echo\n\nimport _ \"" + sdk + "/plugins/echo/internal/x\"\n",
		"plugins/echo/internal/x/x.go": "package x\n",
		"plugins/echo/plugin_test.go":  "package echo_test\n\nimport (\n\t_ \"" + sdk + "/plugins/echo\"\n\t_ \"" + sdk + "/plugins/other\"\n)\n",
		"plugins/other/plugin.yaml":    "id: aiops/other\n",
		"plugins/other/plugin.go":      "package other\n",
	})
	got, err := Module(filepath.Join(root, "plugins", "echo"), Std{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].String() != "plugin_test.go:5: imports "+sdk+"/plugins/other: a plugin imports the SDK, its own packages and modules outside the platform only; never another plugin, boot, loader, cmd, test, dist (07-c4-plugin-sdk.md:34,46; 08-profiles-roadmap-adrs.md:1255)" {
		t.Errorf("findings %v, want the import of plugins/other alone", got)
	}
}

// Step 3 reads the row of U2 of the proxy plugin as make check does (ADR-054 decision
// 57; ADR-063 decisions 9 and 11): plugins/remote of this repository imports the root
// package of sdk/remote, v0, handshake, kernelside and the generated adapters, tests
// included, and never sdk/remotehost; another plugin imports neither module.
func TestModuleOfTheProxyPlugin(t *testing.T) {
	root := t.TempDir()
	imports := func(pkg string, paths ...string) string {
		s := "package " + pkg + "\n\nimport (\n"
		for _, p := range paths {
			s += "\t_ \"" + sdk + "/" + p + "\"\n"
		}
		return s + ")\n"
	}
	put(t, root, map[string]string{
		"go.mod":                         "module " + sdk + "\n\ngo 1.26.0\n",
		"plugins/remote/plugin.yaml":     "id: aiops/remote\n",
		"plugins/remote/plugin.go":       imports("remote", "sdk/remote", "sdk/remote/kernelside", "sdk/remote/def/echoers/v0"),
		"plugins/remote/internal/p/p.go": imports("p", "sdk/remote/v0", "sdk/remote/handshake"),
		"plugins/remote/plugin_test.go":  imports("remote_test", "sdk/remotehost"),
		"plugins/other/plugin.yaml":      "id: aiops/other\n",
		"plugins/other/plugin.go":        imports("other", "sdk/remote"),
	})
	for dir, want := range map[string]string{"remote": "plugin_test.go:4: imports " + sdk + "/sdk/remotehost: a plugin imports",
		"other": "plugin.go:4: imports " + sdk + "/sdk/remote: a plugin imports"} {
		got, err := Module(filepath.Join(root, "plugins", dir), Std{})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || !strings.HasPrefix(got[0].String(), want) {
			t.Errorf("plugins/%s: findings %v, want %q alone", dir, got, want)
		}
	}
}

// A plugin at its module root, as plugin new writes it, with every import the rules
// allow, has no finding.
func TestModuleOfACleanPlugin(t *testing.T) {
	root := t.TempDir()
	put(t, root, map[string]string{
		"go.mod":      "module example.com/acme/echo\n\ngo 1.26.0\n",
		"plugin.yaml": "id: acme/echo\n",
		"plugin.go": `package echo

import (
	"errors"

	_ "` + sdk + `/sdk/def/echoers/v0"
	_ "` + sdk + `/sdk/plugin"
	_ "example.com/acme/echo/internal/client"
	_ "example.org/vendor/client"
)

var ErrX = errors.New("x")
`,
		"internal/client/client.go": "package client\n",
		"plugin_test.go":            "package echo_test\n\nimport _ \"" + sdk + "/sdk/testkit/kerneltest\"\n",
	})
	got, err := Module(root, Std{})
	if err != nil || len(got) != 0 {
		t.Errorf("Module = %v, %v; want no finding", got, err)
	}
}

// Plugin vet type-checks the standard library to find a goMethods call such as
// (*sync.WaitGroup).Go. In a binary built with -trimpath, as the release aiopsctl that
// the builder runs is, build.Default.GOROOT is empty unless the environment sets it:
// the check still finds the call, or Module fails, and never skips it in silence. Std
// names the go that type-checks it, the builder's pinned toolchain in the builder, and
// one that cannot fails Module (ADR-044 decisions 2 and 16).
func TestModuleTypeChecksTheStandardLibrary(t *testing.T) {
	root := t.TempDir()
	put(t, root, map[string]string{
		"go.mod":      "module example.com/acme/echo\n\ngo 1.26.0\n",
		"plugin.yaml": "id: acme/echo\n",
		"plugin.go":   "package echo\n",
		"internal/work/work.go": `package work

import "sync"

func Run(wg *sync.WaitGroup, f func()) { wg.Go(f) }
`,
	})
	defer func(g string) { build.Default.GOROOT = g }(build.Default.GOROOT)
	build.Default.GOROOT = "" // as in a binary built with -trimpath and no GOROOT set
	got, err := Module(root, Std{})
	if err == nil && (len(got) != 1 || !strings.Contains(got[0].Text, "(*sync.WaitGroup).Go starts an untracked goroutine")) {
		t.Errorf("Module = %v, %v; want the WaitGroup.Go finding or an error", got, err)
	}
	if got, err := Module(root, Std{Go: filepath.Join(root, "no", "go")}); err == nil || !strings.Contains(err.Error(), "type-checks no standard library") {
		t.Errorf("Module with a go that does not run = %v, %v", got, err)
	}
}

// The tests of sql-postgres and sql-platform of this repository import internal/sqlsite,
// which mounts the two; no other plugin does, nor a plugin of that name elsewhere.
func TestModuleAdmitsTheMountOfTheSQLPair(t *testing.T) {
	imports := func(pkg string) string { return "package " + pkg + "\n\nimport _ \"" + sdk + "/internal/sqlsite\"\n" }
	for mod, dirs := range map[string]map[string]int{
		sdk:                {"sql-postgres": 0, "sql-platform": 0, "sql-other": 1},
		"example.com/acme": {"sql-postgres": 1},
	} {
		root := t.TempDir()
		put(t, root, map[string]string{"go.mod": "module " + mod + "\n\ngo 1.26.0\n"})
		for name, want := range dirs {
			dir := filepath.Join(root, "plugins", name)
			put(t, dir, map[string]string{"plugin.yaml": "id: acme/x\n", "plugin.go": "package x\n", "plugin_test.go": imports("x_test")})
			if got, err := Module(dir, Std{}); err != nil || len(got) != want {
				t.Errorf("%s in %s: %v, %v; want %d findings", name, mod, got, err, want)
			}
			put(t, dir, map[string]string{"plugin.go": imports("x")})
			if got, err := Module(dir, Std{}); err != nil || len(got) != want+1 {
				t.Errorf("%s in %s, outside a test: %v, %v; want %d findings", name, mod, got, err, want+1)
			}
		}
	}
}

// The go command builds and tests a package under a directory named node_modules as any
// other, so step 3 reads it as any other: a plugin that links one is judged on its code.
func TestModuleReadsNodeModules(t *testing.T) {
	root := t.TempDir()
	put(t, root, map[string]string{
		"go.mod":      "module example.test/p\n\ngo 1.26.0\n",
		"plugin.yaml": "id: acme/p\n",
		"plugin.go":   "package p\n\nimport _ \"example.test/p/internal/node_modules/x\"\n",
		"internal/node_modules/x/x.go": "package x\n\nimport (\n\t\"net\"\n\n\t_ \"" + sdk + "/sdk/remotehost\"\n)\n\n" +
			"func Open() { net.Listen(\"tcp\", \":0\") }\n",
	})
	got, err := Module(root, Std{})
	var report []string
	for _, f := range got {
		report = append(report, f.String())
	}
	for _, want := range []string{"internal/node_modules/x/x.go:6: imports " + sdk + "/sdk/remotehost", "internal/node_modules/x/x.go:9: net.Listen"} {
		if err != nil || !strings.Contains(strings.Join(report, "\n"), want) {
			t.Errorf("no finding %q: %q, %v", want, report, err)
		}
	}
}

// An import path can name a directory whose name begins with a dot, so a package under a
// directory named .claude is built once a file imports it, at the root of the plugin
// too: step 3 reads every directory of the plugin but .git and testdata.
func TestModuleReadsADirectoryNamedClaude(t *testing.T) {
	root := t.TempDir()
	listen := "package x\n\nimport \"net\"\n\nfunc Open() { net.Listen(\"tcp\", \":0\") }\n"
	put(t, root, map[string]string{
		"go.mod":                  "module example.test/p\n\ngo 1.26.0\n",
		"plugin.yaml":             "id: acme/p\n",
		"plugin.go":               "package p\n\nimport (\n\t_ \"example.test/p/.claude/x\"\n\t_ \"example.test/p/internal/.claude/x\"\n)\n",
		".claude/x/x.go":          listen,
		"internal/.claude/x/x.go": listen,
	})
	got, err := Module(root, Std{})
	var report []string
	for _, f := range got {
		report = append(report, f.String())
	}
	for _, want := range []string{".claude/x/x.go:5: net.Listen", "internal/.claude/x/x.go:5: net.Listen"} {
		if err != nil || !slices.ContainsFunc(report, func(f string) bool { return strings.HasPrefix(f, want) }) {
			t.Errorf("no finding %q: %q, %v", want, report, err)
		}
	}
}

// A directory with no go.mod at or above it, or a file that does not parse, is an
// error, not a finding.
func TestModuleErrors(t *testing.T) {
	root := t.TempDir()
	put(t, root, map[string]string{"p/plugin.go": "package p\n"})
	if _, err := Module(filepath.Join(root, "p"), Std{}); err == nil || !strings.Contains(err.Error(), "go.mod") {
		t.Errorf("no go.mod: %v", err)
	}
	put(t, root, map[string]string{"go.mod": "go 1.26.0\n"})
	if _, err := Module(filepath.Join(root, "p"), Std{}); err == nil || !strings.Contains(err.Error(), "module") {
		t.Errorf("a go.mod with no module line: %v", err)
	}
	put(t, root, map[string]string{"go.mod": "module example.com/p\n", "p/bad.go": "package"})
	if _, err := Module(filepath.Join(root, "p"), Std{}); err == nil {
		t.Error("a file that does not parse is no error")
	}
	if got, err := Module(filepath.Join(root, "missing"), Std{}); err == nil {
		t.Errorf("a missing directory: %v", got)
	}
}

// remoteMainSrc is the main of a remote Go plugin at cmd/echo-x/ of the module
// example.com/acme/echo-x, as the remote Go form writes it, with the extra lines body.
func remoteMainSrc(body string) string {
	return `package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	echox "example.com/acme/echo-x"
	remoteechoers "` + sdk + `/sdk/remote/def/echoers/v0"
	"` + sdk + `/sdk/remotehost"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := remotehost.Serve(ctx, echox.Plugin, "0.1.0", echox.Manifest, remoteechoers.Adapter)
	stop()
	if err != nil {
		os.Exit(1)
	}
` + body + `}
`
}

// Step 3 on a remote Go plugin (ADR-061 decision 51, its note of 2026-12-07; G3-D35;
// 07-c4-plugin-sdk.md:34, its note of that date): for a manifest whose runtimes hold
// remote, the main package at cmd/<name>/, where ./<name> is the first word of
// entrypoint, passes the layout rule, imports sdk/remotehost and
// sdk/remote/def/<name>/v<N>, its tests included, and calls signal.NotifyContext and
// os.Exit; the embed of plugin.yaml under //kernelcheck:allow-var in plugin.go passes.
// A cmd/ directory of an in-process manifest, a main at another path, those imports
// outside the main, and signal.Notify, os.Exit or a bare go elsewhere stay refused.
func TestModuleOfARemoteGoPlugin(t *testing.T) {
	remote := "id: acme/echo-x\nruntimes: [remote]\nentrypoint: ./echo-x --verbose\n"
	plugin := "package echox\n\nimport _ \"embed\"\n\n//go:embed plugin.yaml\n//kernelcheck:allow-var the bytes of plugin.yaml, embedded at build time\nvar Manifest []byte\n"
	repo, err := filepath.Abs(filepath.Join("..", "..", "examples", "echoer-remote"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		files map[string]string
		want  []string // the findings, by prefix, in any order
	}{
		{"the main of a remote manifest", map[string]string{"plugin.yaml": remote, "plugin.go": plugin, "cmd/echo-x/main.go": remoteMainSrc(""),
			"cmd/echo-x/main_test.go": "package main\n\nimport _ \"" + sdk + "/sdk/remotehost\"\n"}, nil},
		{"examples/echoer-remote of the repository", nil, nil},
		{"cmd/ of an in-process manifest", map[string]string{"plugin.yaml": "id: acme/echo-x\nruntimes: [inproc]\n", "plugin.go": "package echox\n",
			"cmd/echo-x/main.go": remoteMainSrc("")}, []string{
			"cmd/echo-x/main.go:1: everything of a plugin but plugin.go is under internal/", "cmd/echo-x/main.go:10: imports " + sdk + "/sdk/remote/def/echoers/v0",
			"cmd/echo-x/main.go:11: imports " + sdk + "/sdk/remotehost", "cmd/echo-x/main.go:15: signal.NotifyContext is forbidden", "cmd/echo-x/main.go:19: os.Exit is forbidden"}},
		{"a main at another path", map[string]string{"plugin.yaml": remote, "plugin.go": plugin, "cmd/other/main.go": remoteMainSrc("")}, []string{
			"cmd/other/main.go:1: everything of a plugin but plugin.go is under internal/", "cmd/other/main.go:10: imports " + sdk + "/sdk/remote/def/echoers/v0",
			"cmd/other/main.go:11: imports " + sdk + "/sdk/remotehost", "cmd/other/main.go:15: signal.NotifyContext is forbidden", "cmd/other/main.go:19: os.Exit is forbidden"}},
		{"those imports and calls outside the main", map[string]string{"plugin.yaml": remote,
			"plugin.go":          "package echox\n\nimport _ \"" + sdk + "/sdk/remotehost\"\n",
			"internal/x/x.go":    "package x\n\nimport (\n\t\"os\"\n\t\"os/signal\"\n\n\t_ \"" + sdk + "/sdk/remote/def/echoers/v0\"\n)\n\nfunc F() { signal.NotifyContext(nil); os.Exit(1) }\n",
			"cmd/echo-x/main.go": remoteMainSrc("\tsignal.Notify(nil)\n\tgo stop()\n")}, []string{
			"plugin.go:3: imports " + sdk + "/sdk/remotehost", "internal/x/x.go:7: imports " + sdk + "/sdk/remote/def/echoers/v0",
			"internal/x/x.go:10: signal.NotifyContext is forbidden", "internal/x/x.go:10: os.Exit is forbidden",
			"cmd/echo-x/main.go:21: signal.Notify is forbidden", "cmd/echo-x/main.go:22: bare go statement"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := repo
			if c.files != nil {
				dir = t.TempDir()
				put(t, dir, c.files)
				put(t, dir, map[string]string{"go.mod": "module example.com/acme/echo-x\n\ngo 1.26.0\n"})
			}
			got, err := Module(dir, Std{})
			var report []string
			for _, f := range got {
				report = append(report, f.String())
			}
			if err != nil || len(report) != len(c.want) {
				t.Fatalf("%s: Module = %v, %d findings; want %d:\n%s", c.name, err, len(report), len(c.want), strings.Join(report, "\n"))
			}
			for _, w := range c.want {
				if !slices.ContainsFunc(report, func(f string) bool { return strings.HasPrefix(f, w) }) {
					t.Errorf("%s: no finding %q in:\n%s", c.name, w, strings.Join(report, "\n"))
				}
			}
		})
	}
}

// A remote Go plugin whose entrypoint's first word is /<name>, a form that the grammar
// of the entrypoint admits: step 3 answers one finding that names the form of the
// entrypoint, which is ./<name> and names cmd/<name>, and not the findings that the
// main under cmd/ triggers as plugin code (ADR-048 decision 28; ADR-061 decision 51,
// its note of 2026-12-11).
func TestModuleNamesTheFormOfARemoteEntrypoint(t *testing.T) {
	plugin := "package echox\n\nimport _ \"embed\"\n\n//go:embed plugin.yaml\n//kernelcheck:allow-var the bytes of plugin.yaml, embedded at build time\nvar Manifest []byte\n"
	dir := t.TempDir()
	put(t, dir, map[string]string{"go.mod": "module example.com/acme/echo-x\n\ngo 1.26.0\n",
		"plugin.yaml":        "id: acme/echo-x\nruntimes: [remote]\nentrypoint: /echo-x --verbose\n",
		"plugin.go":          plugin,
		"cmd/echo-x/main.go": remoteMainSrc("")})
	want := "plugin.yaml:0: entrypoint /echo-x: the first word of a remote Go plugin is ./<name>, which names cmd/<name>"
	got, err := Module(dir, Std{})
	var report []string
	for _, f := range got {
		report = append(report, f.String())
	}
	if err != nil || len(report) != 1 || report[0] != want {
		t.Errorf("Module = %q, %v; want the one finding %q", report, err, want)
	}
}
