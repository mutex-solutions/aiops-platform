// SPDX-License-Identifier: Apache-2.0

package builder

import (
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// The test file of suites/runtime-remote.test is written from the signed manifest that
// the run is judged against (ADR-044 decisions 32 and 42; G3-D41): of each served major
// marked contrib the obligations half of its suite and the fake of its registry, at the
// served revision; of each marked callback its key, the hooks marked remote at each stage
// and its fake; the fakes of sidecars and launch for the fixed needs of the proxy fiber,
// and no fake of the handshake entry. The test distribution serves the callback probe and
// the release none; a served major whose package the manifest does not name gives no file.
// The builder refuses the runner, which holds the Unix dial, in the graph of every server
// it builds, of a release and of a site (decision 32, the fence).
func TestRemoteSuiteTest(t *testing.T) {
	read := func(t testing.TB, p string) boot.Distribution {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		d, err := boot.ReadDistribution(p, b)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, tc := range []struct {
		name string
		body func(t testing.TB)
	}{
		{"the test distribution serves four registries and probe", func(t testing.TB) {
			d := read(t, "test/dist/distribution.yaml")
			src, err := RemoteSuiteTest(d)
			for _, want := range []string{rootModule + "/internal/remotesuite", rootModule + "/sdk/def/launch/v0/fake", rootModule + "/sdk/def/sidecars/v0/fake",
				rootModule + "/sdk/def/echoers/v0/conformance", rootModule + "/sdk/def/echoers/v0/fake", rootModule + "/sdk/def/stampers/v0/conformance",
				rootModule + "/sdk/def/blob/v0/fake", rootModule + "/sdk/def/kv/v0/fake", rootModule + "/sdk/def/metrics/v0/fake",
				rootModule + "/sdk/def/secrets/v0/fake", rootModule + "/sdk/def/tracer/v0/fake",
				fmt.Sprintf(`{Name: "echoers", Revision: %d,`, d.Serves.Definitions["echoers"][0].Suite), fmt.Sprintf(`{Name: "notifiers", Revision: %d,`, d.Serves.Definitions["notifiers"][0].Suite), fmt.Sprintf(`{Name: "stampers", Revision: %d,`, d.Serves.Definitions["stampers"][0].Suite),
				fmt.Sprintf(`{Name: "signals", Revision: %d,`, d.Serves.Definitions["signals"][0].Suite), `.Fixtures(t, os.Getenv(remotesuite.RunVar)+"/fixtures/signals")...), root })`,
				rootModule + "/test/dist/def/probe/v0/fake", at(src, `{Definition: "probe", Need: kernel.Need(d6.Key), Want: kernel.Want(d6.Key)`),
				at(src, `d6.Raw.Use("default"), d6.Seen.Use("early"), d6.Seen.Use("late"), d6.Signed.Use("default")`), "func TestActivation(t *testing.T)", "func TestSuites(t *testing.T)"} {
				if err != nil || !strings.Contains(string(src), want) {
					t.Errorf("the test file of test/dist holds no %q (%v):\n%s", want, err, src)
				}
			}
			if strings.Contains(string(src), "HandshakeFn = func") || strings.Contains(string(src), "boot") {
				t.Errorf("the test file provides the handshake entry:\n%s", src)
			}
		}},
		{"the text passes the dispatch of each hook marked remote", func(t testing.TB) {
			src, err := RemoteSuiteTest(read(t, "test/dist/distribution.yaml"))
			for _, want := range []string{
				"Fake: func(id string, seed launch.Seed) (kernel.Plugin, map[string]remotesuite.Dispatch) {",
				at(src, `"probe/seen": func(ctx context.Context, msg string) (any, error) { return f.Dispatch(ctx, d6.Seen, msg) }`),
				at(src, `"probe/signed": func(ctx context.Context, msg string) (any, error) { return f.Dispatch(ctx, d6.Signed, msg) }`),
				at(src, `"probe/raw": func(ctx context.Context, msg string) (any, error) { return f.Dispatch(ctx, d6.Raw, msg) }`),
			} {
				if err != nil || !strings.Contains(string(src), want) {
					t.Errorf("the test file of test/dist holds no %q (%v):\n%s", want, err, src)
				}
			}
			// The release has no hook of the test definition.
			if src, err := RemoteSuiteTest(read(t, "dist/distribution.yaml")); err != nil || strings.Contains(string(src), "probe/seen") || strings.Contains(string(src), "Seen.Use") {
				t.Errorf("the test file of the release holds a hook dispatch (%v), and its serves mark no hook remote:\n%s", err, src)
			}
		}},
		{"the release serves the callbacks of kv and secrets and no probe", func(t testing.TB) {
			src, err := RemoteSuiteTest(read(t, "dist/distribution.yaml"))
			if err != nil || !strings.Contains(string(src), `{Name: "echoers"`) || !strings.Contains(string(src), `{Definition: "kv"`) || !strings.Contains(string(src), `{Definition: "secrets"`) || strings.Contains(string(src), `{Definition: "probe"`) {
				t.Errorf("the test file of the release (%v):\n%s", err, src)
			}
		}},
		{"a served major with no package of its own", func(t testing.TB) {
			d := read(t, "dist/distribution.yaml")
			d.Packages = nil
			if _, err := RemoteSuiteTest(d); err == nil || !strings.Contains(err.Error(), "the served major approval@0.1 is marked no, and the manifest names no package that ends in /def/approval/v0") {
				t.Errorf("a served major with no package: %v", err)
			}
		}},
		{"the server links the runner", func(t testing.TB) {
			p := Package{ImportPath: rootModule + "/internal/remotesuite", Module: Module{Path: rootModule, Version: "v0.3.0"}}
			if err := NoFakes([]Package{p}); err == nil || !strings.Contains(err.Error(), "the server links "+p.ImportPath+", the runner of the binary that drives a remote process") {
				t.Errorf("the runner in the server graph: %v", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.body(t) })
	}
}

// at is want, which numbers the packages of probe 6, with the number that src gives them.
func at(src []byte, want string) string {
	m := regexp.MustCompile(`\td(\d+) "[^"]*/test/dist/def/probe/v0"`).FindSubmatch(src)
	if m == nil {
		return "a package of probe"
	}
	return strings.ReplaceAll(want, "d6.", "d"+string(m[1])+".")
}

// The gates of the release that a remote plugin may listen on (ADR-066 decision 7), whatever the
// mark of their definition: the binary puts the listeners of the plugin on each through the
// adapter that the proxy uses, over the scrub of the fake of pii, and an owner asks them at step 4.
// No plugin of a manifest reaches credentials, so nothing stands for it.
func TestRemoteSuiteFileAsksTheGates(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := boot.ReadDistribution("dist/distribution.yaml", raw)
	if err != nil {
		t.Fatal(err)
	}
	src, err := RemoteSuiteTest(d)
	if err != nil {
		t.Fatal(err)
	}
	for name, gate := range map[string]string{"approval": "Gates", "changes": "PreDispatch", "notifiers": "PreSend"} {
		m := regexp.MustCompile(`\{Definition: "` + name + `", Listens: kernel\.Need\(pii\.Key\), Hooks: \[\]kernel\.HookUse\{d(\d+)\.` + gate + `\.Use\("window"\), d(\d+)\.` + gate + `\.Use\("policy"\)\}, ` +
			`Of: func\(c \*kernel\.Context\) any \{ return r(\d+)\.Listeners\(pii\.Key\.Of\(c\)\) \},\s+Fake: .* return owners\(asks\(d\d+\.Key, seed\.Tenant, d\d+\.` + gate + `, f\d+\.Asked` + gate + `\(\)\)\) \}\},`).FindSubmatch(src)
		if m == nil || string(m[1]) != string(m[2]) || string(m[1]) != string(m[3]) {
			t.Errorf("the file has no gate of %s:\n%s", name, src)
		}
	}
	if strings.Contains(string(src), `"credentials"`) {
		t.Errorf("the file serves credentials:\n%s", src)
	}
}

// callbackOf is the line of the callback definition name in src, a test file of
// suites/runtime-remote.test, up to its fake.
func callbackOf(src []byte, name string) string {
	_, rest, _ := strings.Cut(string(src), fmt.Sprintf("{Definition: %q", name))
	line, _, _ := strings.Cut(rest, "Fake:")
	return line
}

// Of each callback definition of sdk/def the binary serves the wire form that the generator
// writes, over the fake, so that step 4 answers a plugin as a server does (ADR-064 decision
// 39). kv and blob are a need or a want; secrets and tenants, which are provider-bound, a need alone; and
// metrics and tracer a want alone, which the proxy answers itself.
func TestRemoteSuiteFileServesKV(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := boot.ReadDistribution("dist/distribution.yaml", raw)
	if err != nil {
		t.Fatal(err)
	}
	src, err := RemoteSuiteTest(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := format.Source(src); err != nil {
		t.Fatalf("the file is no Go source: %v\n%s", err, src)
	}
	for name, form := range map[string][3]bool{ // the need, the want and the wire form
		"kv": {true, true, true}, "blob": {true, true, true}, "secrets": {true, false, true}, "tenants": {true, false, true}, "metrics": {false, true, false}, "tracer": {false, true, false}, "audit": {true, false, true},
		"llm": {true, false, false}, // the proxy answers it from the runs that it serves
	} {
		line := callbackOf(src, name)
		if got := [3]bool{strings.Contains(line, "Need: kernel.Need("), strings.Contains(line, "Want: kernel.Want("), strings.Contains(line, ".Serve(")}; got != form {
			t.Errorf("the entry of %s has the need, the want and the wire form %v, want %v:\n%s", name, got, form, line)
		}
		if adapter := rootModule + "/sdk/remote/def/" + name + "/v0"; !strings.Contains(string(src), strconv.Quote(adapter)) {
			t.Errorf("the file imports no %s", adapter)
		}
	}
}

// The suite of harnesses mounts the fakes of the tenants and of the models itself, on a root that has the mint
// of the run, and tools, which is marked both, has the fake of its registry and no second one.
func TestRemoteSuiteFileKnowsAHarness(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := boot.ReadDistribution("dist/distribution.yaml", raw)
	if err != nil {
		t.Fatal(err)
	}
	src, err := RemoteSuiteTest(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`{Name: "harnesses", Revision: 1, Brings: []string{"llm", "tenants"}, Registry:`, `{Name: "tools", Revision: 1, Registry:`} {
		if !strings.Contains(string(src), want) {
			t.Errorf("the file has no %s", want)
		}
	}
	if !regexp.MustCompile(`c\d+\.Contribution\(f, tenants\.MintKey\)`).Match(src) || strings.Contains(string(src), `{Definition: "tools"`) {
		t.Errorf("the suite of harnesses is not told of the mint, or tools has a second fake:\n%s", src)
	}
}

// A release build fails where its serves hold a callback definition whose fake or whose
// adapter the binary does not link (ADR-044 decision 32; ADR-064 decision 39), so no step 4
// runs with a callback that the binary cannot serve.
func TestReleaseWithACallbackAndNoFakeFails(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := boot.ReadDistribution("dist/distribution.yaml", raw)
	if err != nil {
		t.Fatal(err)
	}
	server := []Package{{ImportPath: rootModule + "/boot", Module: Module{Path: rootModule}}}
	marks := func(drop string) error {
		var graph []Package
		for _, name := range []string{"echoers", "harnesses", "notifiers", "signals", "stampers", "tools"} {
			graph = append(graph, Package{ImportPath: rootModule + "/sdk/def/" + name + "/v0/conformance", Module: Module{Path: rootModule}})
		}
		for _, name := range []string{"blob", "kv", "llm", "metrics", "secrets", "tracer", "launch", "sidecars", "tenants", "approval", "audit", "changes", "pii"} {
			graph = append(graph, Package{ImportPath: rootModule + "/sdk/def/" + name + "/v0/fake", Module: Module{Path: rootModule}})
		}
		for _, name := range []string{"approval", "audit", "blob", "changes", "echoers", "harnesses", "kv", "llm", "metrics", "notifiers", "secrets", "signals", "stampers", "tenants", "tools", "tracer"} {
			graph = append(graph, Package{ImportPath: rootModule + "/sdk/remote/def/" + name + "/v0", Module: Module{Path: rootModule}})
		}
		return remoteMarks(d, slices.DeleteFunc(graph, func(p Package) bool { return p.ImportPath == drop }), server)
	}
	if err := marks(""); err != nil {
		t.Fatalf("a binary that links what the release serves: %v", err)
	}
	if err := marks(rootModule + "/sdk/def/pii/v0/fake"); err == nil || !strings.Contains(err.Error(), "with a hook marked remote, and the binary links no "+rootModule+"/sdk/def/pii/v0/fake") {
		t.Errorf("a binary with gates and no fake of pii: %v", err)
	}
	for name, mark := range map[string]string{"approval": "no", "audit": "callback", "blob": "callback", "changes": "no", "kv": "callback", "llm": "callback", "metrics": "callback", "secrets": "callback", "tenants": "callback", "tracer": "callback"} {
		refused := func(t testing.TB, pkg string) {
			want := "the served major " + name + "@" + d.Serves.Definitions[name][0].Version + " is marked " + mark + ", and the binary links no " + pkg
			if err := marks(pkg); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("a binary with no %s: %v; want %q", pkg, err, want)
			}
		}
		refused(t, rootModule+"/sdk/def/"+name+"/v0/fake")
		refused(t, rootModule+"/sdk/remote/def/"+name+"/v0")
	}
}

// The marks of the serves fail a release build closed (ADR-044 decisions 32 and 37): the
// binary that drives a remote process links, of each served major marked contrib, its
// suite and its adapter, of each marked callback its fake, and of each definition that the
// proxy fiber injects, launch and sidecars by the requires of aiops/remote, its fake; and
// no package of a module that no other binary of the release links. A graph that links
// what the test distribution marks passes, a guard that passes on its base.
func TestTheMarksOfTheRemoteBinaryFailClosed(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "test", "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := boot.ReadDistribution("test/dist/distribution.yaml", b)
	if err != nil {
		t.Fatal(err)
	}
	pkg := func(path string) Package {
		mod := rootModule
		for _, m := range []string{"/sdk/remote", "/sdk/testkit", "/sdk/kernel", "/sdk"} {
			if strings.HasPrefix(path, rootModule+m+"/") {
				mod = rootModule + m
				break
			}
		}
		return Package{ImportPath: path, Module: Module{Path: mod}}
	}
	links := func(drop string, more ...Package) []Package {
		out := []Package{{ImportPath: "testing", Standard: true}}
		for _, p := range []string{"/internal/remotesuite", "/sdk/def/echoers/v0/conformance", "/sdk/remote/def/echoers/v0", "/sdk/def/stampers/v0/conformance",
			"/sdk/remote/def/stampers/v0", "/sdk/def/harnesses/v0/conformance", "/sdk/remote/def/harnesses/v0", "/sdk/def/tools/v0/conformance", "/sdk/remote/def/tools/v0", "/sdk/def/llm/v0/fake", "/sdk/remote/def/llm/v0", "/sdk/remote/def/approval/v0", "/sdk/remote/def/audit/v0", "/sdk/remote/def/changes/v0", "/sdk/def/approval/v0/fake", "/sdk/def/audit/v0/fake", "/sdk/def/changes/v0/fake", "/sdk/def/pii/v0/fake", "/sdk/def/notifiers/v0/conformance", "/sdk/remote/def/notifiers/v0", "/sdk/def/signals/v0/conformance", "/sdk/remote/def/signals/v0", "/sdk/remote/def/blob/v0", "/sdk/remote/def/kv/v0", "/sdk/remote/def/metrics/v0", "/sdk/remote/def/secrets/v0", "/sdk/remote/def/tenants/v0", "/sdk/remote/def/tracer/v0", "/sdk/def/blob/v0/fake", "/sdk/def/kv/v0/fake", "/sdk/def/metrics/v0/fake", "/sdk/def/secrets/v0/fake", "/sdk/def/tenants/v0/fake", "/sdk/def/tracer/v0/fake", "/test/dist/def/probe/v0/fake", "/sdk/def/launch/v0/fake", "/sdk/def/sidecars/v0/fake", "/sdk/testkit/kerneltest"} {
			if p != drop {
				out = append(out, pkg(rootModule+p))
			}
		}
		return append(out, more...)
	}
	server := []Package{pkg(rootModule + "/boot"), pkg(rootModule + "/sdk/def/echoers/v0"), pkg(rootModule + "/sdk/remote/kernelside")}
	packs := []Package{pkg(rootModule + "/sdk/testkit/kerneltest")}
	const no = "runtime-remote.test: "
	for _, tc := range []struct {
		name  string
		graph []Package
		want  string // the error holds it; empty for none
	}{
		{"a graph that links what the serves mark", links(""), ""},
		{"a contrib definition whose suite the binary lacks", links("/sdk/def/echoers/v0/conformance"),
			no + "the served major echoers@0.2 is marked contrib, and the binary links no " + rootModule + "/sdk/def/echoers/v0/conformance"},
		{"a contrib definition whose adapter the binary lacks", links("/sdk/remote/def/stampers/v0"),
			no + "the served major stampers@0.2 is marked contrib, and the binary links no " + rootModule + "/sdk/remote/def/stampers/v0"},
		{"a definition of both marks whose adapter the binary lacks", links("/sdk/remote/def/tools/v0"),
			no + "the served major tools@0.1 is marked both, and the binary links no " + rootModule + "/sdk/remote/def/tools/v0"},
		{"a callback definition whose fake the binary lacks", links("/test/dist/def/probe/v0/fake"),
			no + "the served major probe@0.1 is marked callback, and the binary links no " + rootModule + "/test/dist/def/probe/v0/fake"},
		{"a definition that the proxy fiber injects whose fake the binary lacks", links("/sdk/def/sidecars/v0/fake"),
			no + "the proxy fiber injects sidecars, and the binary links no " + rootModule + "/sdk/def/sidecars/v0/fake"},
		{"a package of a module that no other binary of the release links", links("", Package{ImportPath: "example.com/extra/x", Module: Module{Path: "example.com/extra"}}),
			no + "the binary links example.com/extra/x of the module example.com/extra, which no other binary of the release links"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := remoteMarks(d, tc.graph, server, packs); tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
			}
		})
	}
}
