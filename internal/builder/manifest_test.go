// SPDX-License-Identifier: Apache-2.0

package builder

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
)

// The signed distribution manifest of the test binary is the builder's (ADR-060
// decisions 20 and 28), and boot reads it: its module table is the binary's, each
// plugin with its manifest byte for byte and a statement whose subject is that
// manifest; a test plugin names its test definition at suite revision 0, with no half
// (ADR-060 decision 55); every module of the repository is listed by its path with no
// version and no sum (ADR-020 decision 28), under the licence the scan detects; and the
// pins hold the toolchain module with its sum (ADR-044 decision 16).
func TestDistributionOfTheTestBinary(t *testing.T) {
	root := filepath.Join("..", "..")
	input, err := os.ReadFile(filepath.Join(root, "test", "dist", "dist.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// Under -short the step go run ./tools/plugingen . of make check and of CI makes this comparison,
	// with the same call on the same tree, and runs the suites of each plugin once for all manifests.
	if !testing.Short() {
		out, err := Distribution(ctx, Go{Dir: root}, "./test/dist/cmd/aiops-test", input)
		if err != nil || !bytes.Equal(out, testdist.Signed) {
			t.Fatalf("%v: test/dist/distribution.yaml is not what the builder writes", err)
		}
	}
	d, err := boot.ReadDistribution("distribution.yaml", testdist.Signed)
	if err != nil {
		t.Fatal(err)
	}
	mods := testdist.Modules()
	if len(d.Plugins) != len(mods) {
		t.Fatalf("%d plugins in the manifest, %d in the module table", len(d.Plugins), len(mods))
	}
	for _, m := range mods {
		p := d.Plugins[m.Plugin.ID]
		st, err := boot.ReadAttestation(m.Plugin.ID, p.Attestation)
		if err != nil || !bytes.Equal(p.Manifest, m.Manifest) || st.Digest != fmt.Sprintf("sha256:%x", sha256.Sum256(p.Manifest)) || !strings.Contains(p.Package, "/") {
			t.Fatalf("%s: %v, statement %+v", m.Plugin.ID, err, st)
		}
		// It would name a generated test that did not run on its package (ADR-060 decision 18).
		// Both ran (ADR-065 decision 16).
		if len(st.NotRun) != 0 {
			t.Errorf("%s names %v as not run", m.Plugin.ID, st.NotRun)
		}
	}
	st, err := boot.ReadAttestation("aiops-test/toy-provider", d.Plugins["aiops-test/toy-provider"].Attestation)
	if toy := st.Definitions["toy"]; err != nil || toy.Suite == nil || *toy.Suite != 0 || toy.Halves != nil {
		t.Errorf("toy-provider attests %+v (%v)", toy, err)
	}
	// The statement of a first-party plugin names exactly the suites and the halves that
	// ran on its package (ADR-060 decisions 18 and 50): the guard half on a dispatcher,
	// the obligations half on a contribution, both halves of a provider's suite.
	for id, want := range map[string]map[string][]string{
		"aiops/example-echoer":   {"echoers": {"obligations"}},
		"aiops/example-dispatch": {"echoers": {"guard"}, "stampers": {"guard"}},
		"aiops/cli":              {"commands": {"guard"}},
		"aiops/command-plugin":   {"commands": {"obligations"}},
		"aiops/clock":            {"clock": {"obligations", "guard"}},
		"aiops/readiness":        {},
	} {
		st, err := boot.ReadAttestation(id, d.Plugins[id].Attestation)
		got := map[string][]string{}
		for name, a := range st.Definitions {
			if a.Suite != nil {
				got[name] = a.Halves
			}
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s attests the halves %v, and the suites that ran on it %v (%v)", id, got, want, err)
		}
	}
	for _, m := range d.Modules {
		if strings.HasPrefix(m.Path, rootModule) && (m.Version != "" || m.Sum != "" || m.Licence != "Apache-2.0") {
			t.Errorf("module %+v", m)
		}
	}
	if p := pinOf(d.Pins, Toolchain, ToolchainVersion); p.Sum != ToolchainSum {
		t.Errorf("the toolchain pin %+v", p)
	}
	for _, bad := range []struct{ input, main string }{{"bogus: 1", "./test/dist/cmd/aiops-test"}, {string(input), "./no/such/package"}} {
		if _, err := Distribution(ctx, Go{Dir: root}, bad.main, []byte(bad.input)); err == nil {
			t.Errorf("Distribution took %q", bad)
		}
	}
}

// A first-party plugin whose test fails has no statement: the build that would attest it
// fails with the test's lines (ADR-060 decision 50).
func TestASuiteThatFailsAttestsNothing(t *testing.T) {
	dir, err := filepath.Abs(filepath.Join("testdata", "suites", "fails"))
	if err != nil {
		t.Fatal(err)
	}
	pkg := Package{ImportPath: rootModule + "/internal/builder/testdata/suites/fails", Dir: dir, Module: Module{Path: rootModule}}
	if ran, err := suitesRan(t.Context(), Go{Dir: filepath.Join("..", "..")}, io.Discard, "", []Package{pkg}); err == nil || !strings.Contains(err.Error(), "a suite that fails") {
		t.Errorf("suitesRan = %v, %v; want the failure of the test", ran, err)
	}
}

// The statement that the builder writes for an entry of a module table names the runtime
// inproc, in which the suites ran on its package, the entry aiops/remote of the proxy
// code included (ADR-020 decisions 32 and 42).
func TestTheStatementOfAnEntryNamesInproc(t *testing.T) {
	for _, dir := range []string{"remote", "clock"} {
		src, err := os.ReadFile(filepath.Join("..", "..", "plugins", dir, "plugin.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		m, err := boot.ReadManifest(dir, src, boot.ManifestStrict)
		if err != nil {
			t.Fatal(err)
		}
		st, err := boot.ReadAttestation(dir, []byte(statement(m, src, plugingen.ServesData{}, nil)))
		if err != nil || !slices.Equal(st.Runtimes, []string{"inproc"}) {
			t.Errorf("the statement of %s names the runtimes %q (%v), want [inproc]", m.ID, st.Runtimes, err)
		}
	}
}

// A contrib plugin is attested by the suites that ran on it, and no other job runs them, so
// the manifest of a build that ran none on it, whose suite skipped, which nothing records,
// or that ran the other half alone, is refused with the plugin, the half and the definition
// (ADR-044, addition of 2026-12-23 for S6a): the guard half is what a provider owes, the
// obligations half what a contribution owes, and a plugin that is both owes both. The suite
// of a definition that is no registry records both on its provider. A plugin that the
// release attested keeps its statement.
func TestAContribPluginNeedsItsSuites(t *testing.T) {
	root := filepath.Join("..", "..")
	const registers = "registers: []"
	for _, tc := range []struct {
		name, dir, registers string
		ran                  map[string][]string // nil: a run that left the package out
		missing              string              // the half and the definition that the refusal names; "" for none
	}{
		{"a provider with no suite", "plugins/clock", registers, map[string][]string{}, "the guard half of the suite of clock"},
		{"a provider with a suite of something else", "plugins/clock", registers, map[string][]string{"kv": {"obligations", "guard"}}, "the guard half of the suite of clock"},
		{"a run that left the provider out", "plugins/clock", registers, nil, "the guard half of the suite of clock"},
		{"a provider", "plugins/clock", registers, map[string][]string{"clock": {"obligations", "guard"}}, ""},
		{"a dispatcher", "examples/dispatch", registers, map[string][]string{"echoers": {"guard"}, "stampers": {"guard"}}, ""},
		{"a dispatcher with one suite of two", "examples/dispatch", registers, map[string][]string{"echoers": {"guard"}}, "the guard half of the suite of stampers"},
		{"a dispatcher that ran as a contribution", "examples/dispatch", registers, map[string][]string{"echoers": {"obligations"}, "stampers": {"guard"}}, "the guard half of the suite of echoers"},
		{"a contribution", "examples/echoer", registers, map[string][]string{"echoers": {"obligations"}}, ""},
		{"a contribution with the guard half", "examples/echoer", registers, map[string][]string{"echoers": {"guard"}}, "the obligations half of the suite of echoers"},
		{"a dispatcher that contributes to itself", "examples/dispatch", "registers: [{key: echoers, major: 0}]", map[string][]string{"echoers": {"obligations", "guard"}, "stampers": {"guard"}}, ""},
		{"the same with the guard half alone", "examples/dispatch", "registers: [{key: echoers, major: 0}]", map[string][]string{"echoers": {"guard"}, "stampers": {"guard"}}, "the obligations half of the suite of echoers"},
		{"the same with the obligations half alone", "examples/dispatch", "registers: [{key: echoers, major: 0}]", map[string][]string{"echoers": {"obligations"}, "stampers": {"guard"}}, "the guard half of the suite of echoers"},
	} {
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(tc.dir), "plugin.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		text := strings.NewReplacer("instantiable: true\n", "", "publisher: {id: aiops}", "publisher: {id: contrib}", registers, tc.registers).Replace(string(src))
		text = regexp.MustCompile(`(?m)^id: .*$`).ReplaceAllString(text, "id: contrib/mine")
		mod := Module{Path: contribModules + "mine", Version: "v0.1.0", Sum: h1("mine"), Dir: moduleDir(t, map[string]string{"plugin.go": "package mine\n", "plugin.yaml": text})}
		sdk := Module{Path: rootModule + "/sdk", Version: "v0.1.0", Sum: h1("sdk")}
		graph := []Package{{ImportPath: mod.Path, Dir: mod.Dir, Module: mod}}
		for _, def := range []string{"clock", "echoers", "stampers"} {
			graph = append(graph, Package{ImportPath: sdk.Path + "/def/" + def + "/v0", Dir: filepath.Join(root, "sdk", "def", def, "v0"), Module: sdk})
		}
		write := func(ran Ran, attested map[string]string) error {
			_, err := Manifest{Graph: graph, Contrib: []string{mod.Path}, Ran: ran, Attested: attested,
				Licences: map[string]string{mod.Path: "Apache-2.0", sdk.Path: "Apache-2.0"}}.Write()
			return err
		}
		ran := Ran{}
		if tc.ran != nil {
			ran[mod.Path] = tc.ran
		}
		switch err := write(ran, nil); {
		case tc.missing == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.missing != "" && (err == nil || !strings.Contains(err.Error(), "contrib/mine: "+tc.missing+" did not run on it")):
			t.Errorf("%s: %v, want a refusal that names %s", tc.name, err, tc.missing)
		}
		if err := write(Ran{}, map[string]string{"contrib/mine": "the statement of the release"}); err != nil {
			t.Errorf("%s, which its release attested: %v", tc.name, err)
		}
	}
}

// What a site build adds, boot reads: the site's entries apart from the release's
// bindings, a raised pin beside the release's version, a hash checked against nothing,
// and the accepted licences (ADR-044 decisions 8, 10 and 13; ADR-060 decision 20).
func TestManifestOfASite(t *testing.T) {
	m := Module{Path: "example.test/site", Version: "v1.0.0", Sum: h1("site"), Dir: moduleDir(t, map[string]string{"x/x.go": "package x\n"})}
	release := boot.DistManifest{Consumers: []boot.Binding{{Key: "operations", Plugins: []string{"aiops/command-dist"}}}, RequiredKeys: []string{"clock"}}
	site := boot.DistManifest{Providers: []boot.Binding{{Key: "echoers", Plugins: []string{"acme/echo"}}},
		SealedHooks: []boot.HookListeners{{Hook: "internal/status", Plugins: []string{"acme/echo"}}}, RequiredRows: []string{"echo"}}
	pins := []boot.DistPin{{Path: Toolchain, Version: ToolchainVersion, Sum: ToolchainSum}, {Path: m.Path, Version: "v1.0.0", Sum: m.Sum, Release: "v0.9.0"},
		{Path: "example.test/dep", Version: "v0.1.0", GoMod: h1("dep"), Unchecked: true}}
	out, err := Manifest{Graph: []Package{pkg(m, "x")}, Licences: map[string]string{m.Path: "MPL-2.0"}, Pins: pins, Release: release, Site: site,
		Accept: []string{"MPL-2.0"}}.Write()
	if err != nil {
		t.Fatal(err)
	}
	d, err := boot.ReadDistribution("distribution.yaml", out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(d.Site.Providers) != 1 || len(d.Site.SealedHooks) != 1 || d.Site.RequiredRows[0] != "echo" || len(d.Release.Providers) != 0 || d.Release.RequiredKeys[0] != "clock" {
		t.Errorf("bindings %+v, site %+v", d.Release, d.Site)
	}
	if p := pinOf(d.Pins, m.Path, "v1.0.0"); p.Release != "v0.9.0" || !pinOf(d.Pins, "example.test/dep", "v0.1.0").Unchecked || len(d.AcceptLicenses) != 1 {
		t.Errorf("pins %+v, accepted %v", d.Pins, d.AcceptLicenses)
	}
	if _, err := (Manifest{Graph: []Package{pkg(m, "x")}}).Write(); err == nil || !strings.Contains(err.Error(), "no detected licence") {
		t.Errorf("a module with no licence: %v", err)
	}
}

// The release input lists contrib/mine as a consumer of a bound key. The manifest of a binary that
// links the plugin binds it, and that of aiops does not, whose boot would stop on it; every
// other entry is that of the input in both, one of a first-party plugin that the binary lacks
// and a provider among them, which boot still refuses (ADR-044, addition of 2026-12-24).
func TestAContribConsumerIsBoundWhereItIsLinked(t *testing.T) {
	clock, err := os.ReadFile(filepath.Join("..", "..", "plugins", "clock", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	mine := Module{Path: contribModules + "mine", Version: "v0.3.0", Sum: h1("mine"), Dir: moduleDir(t, map[string]string{"plugin.go": "package mine\n",
		"plugin.yaml": strings.NewReplacer("id: aiops/clock", "id: contrib/mine", "publisher: {id: aiops}", "publisher: {id: contrib}").Replace(string(clock))})}
	other := Module{Path: "example.test/other", Version: "v0.1.0", Sum: h1("other"), Dir: moduleDir(t, map[string]string{"x/x.go": "package x\n"})}
	input := boot.DistManifest{Providers: []boot.Binding{{Key: "sql", Plugins: []string{"contrib/mine"}}},
		Consumers: []boot.Binding{{Key: "drained", Plugins: []string{"aiops/away", "contrib/mine"}}}}
	for _, c := range []struct {
		graph []Package
		want  []string
	}{{[]Package{pkg(other, "x")}, []string{"aiops/away"}}, {[]Package{pkg(other, "x"), {ImportPath: mine.Path, Dir: mine.Dir, Module: mine}}, []string{"aiops/away", "contrib/mine"}}} {
		out, err := Manifest{Graph: c.graph, Contrib: []string{mine.Path}, Licences: map[string]string{mine.Path: "Apache-2.0", other.Path: "MIT"},
			Attested: map[string]string{"contrib/mine": "{}"}, Release: input}.Write()
		if err != nil {
			t.Fatal(err)
		}
		d, err := boot.ReadDistribution("distribution.yaml", out)
		if err != nil {
			t.Fatal(err)
		}
		if got := d.Release; !slices.Equal(got.Consumers[0].Plugins, c.want) || !slices.Equal(got.Providers[0].Plugins, []string{"contrib/mine"}) {
			t.Errorf("a binary of %d packages binds %+v, want the consumers %v", len(c.graph), got, c.want)
		}
	}
	if len(input.Consumers[0].Plugins) != 2 {
		t.Errorf("the input is changed: %+v", input)
	}
}

// serves holds what checks 3 and 9 read (ADR-044 decisions 35 and 43; ADR-063 decision
// 46): each served major carries the remote mark of its definition.yaml, and
// remoteProtocol is always written. A binary speaks the protocol exactly when its graph
// holds the kernel side, sdk/remote/kernelside, and its majors are then what Majors of
// the root package of sdk/remote in that graph returns, read from the files of that
// package, the way the writer reads each definition.yaml: [0] from the module of the
// repository, [7] from a copy whose Majors returns 7 alone, and [] from a graph without
// the kernel side. A declaration that is not one return of a literal is refused.
func TestManifestServesTheRemoteFields(t *testing.T) {
	root := filepath.Join("..", "..")
	src, err := os.ReadFile(filepath.Join(root, "sdk", "remote", "remote.go"))
	if err != nil || !strings.Contains(string(src), "return []uint32{0}") {
		t.Fatalf("the declaration of sdk/remote: %v", err)
	}
	seven := moduleDir(t, map[string]string{"remote.go": strings.Replace(string(src), "return []uint32{0}", "return []uint32{7}", 1)})
	other := moduleDir(t, map[string]string{"remote.go": strings.Replace(string(src), "return []uint32{0}", "m := []uint32{0}\n\treturn m", 1)})
	sdk := Module{Path: rootModule + "/sdk", Version: "v0.3.0", Sum: h1("sdk"), Dir: filepath.Join(root, "sdk")}
	remote := func(dir string) Module {
		return Module{Path: rootModule + "/sdk/remote", Version: "v0.3.0", Sum: h1("remote"), Dir: dir}
	}
	write := func(r Module, kernelside bool) (string, error) {
		graph := []Package{pkg(sdk, "def/echoers/v0"), {ImportPath: r.Path, Dir: r.Dir, Module: r}}
		if kernelside {
			graph = append(graph, pkg(r, "kernelside"))
		}
		out, err := Manifest{Graph: graph, Licences: map[string]string{sdk.Path: "Apache-2.0", r.Path: "Apache-2.0"}}.Write()
		if err == nil {
			_, err = boot.ReadDistribution("distribution.yaml", out)
		}
		return string(out), err
	}
	for _, c := range []struct {
		name       string
		mod        Module
		kernelside bool
		want       string
	}{
		{"the module of the repository", remote(filepath.Join(root, "sdk", "remote")), true, "  remoteProtocol: [0]\n"},
		{"a copy that speaks 7 alone", remote(seven), true, "  remoteProtocol: [7]\n"},
		{"a graph without the kernel side", remote(seven), false, "  remoteProtocol: []\n"},
	} {
		out, err := write(c.mod, c.kernelside)
		if err != nil || !strings.Contains(out, c.want) || !strings.Contains(out, "    echoers:\n      - version: \"0.2\"\n        suite: 6\n        remote: contrib\n") {
			t.Errorf("%s: %v, want %q and the mark contrib of echoers:\n%s", c.name, err, c.want, out)
		}
	}
	if _, err := write(remote(other), true); err == nil || !strings.Contains(err.Error(), "Majors") {
		t.Errorf("a declaration that is not one return of a literal: %v", err)
	}
}

// The owner check runs on what the manifest records (ADR-060 decision 22; 08:402): a
// package that holds a plugin.yaml under aiops/ or contrib/ is refused wherever it lies,
// under testdata/ too, which go builds once a package imports it, unless its module is
// one of the six that the release pipeline builds; and two packages that declare one id
// are refused, not one entry kept. A server graph that links a package under testdata/,
// a fake package or a package of sdk/testkit is refused too (ADR-060 decision 31).
func TestManifestOwners(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "plugins", "clock", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	acme := strings.NewReplacer("id: aiops/clock", "id: acme/clock", "publisher: {id: aiops}", "publisher: {id: acme}").Replace(string(src))
	sneak := Module{Path: "example.test/sneak", Version: "v0.1.0", Sum: h1("sneak"), Dir: moduleDir(t, map[string]string{
		"plugin.go": "package sneak\n", "plugin.yaml": acme, "internal/testdata/reg/plugin.yaml": string(src), "internal/testdata/reg/reg.go": "package reg\n"})}
	other := Module{Path: "example.test/other", Version: "v0.1.0", Sum: h1("other"), Dir: moduleDir(t, map[string]string{"plugin.go": "package other\n", "plugin.yaml": acme})}
	licences := map[string]string{sneak.Path: "Apache-2.0", other.Path: "Apache-2.0"}
	root := Package{ImportPath: sneak.Path, Dir: sneak.Dir, Module: sneak}
	if _, err := (Manifest{Graph: []Package{root, pkg(sneak, "internal/testdata/reg")}, Licences: licences}).Write(); err == nil ||
		!strings.Contains(err.Error(), "example.test/sneak/internal/testdata/reg declares the id aiops/clock") {
		t.Errorf("an aiops/ id outside the release, under testdata/: %v", err)
	}
	contrib := strings.NewReplacer("id: aiops/clock", "id: contrib/clock", "publisher: {id: aiops}", "publisher: {id: contrib}").Replace(string(src))
	third := Module{Path: "example.test/third", Version: "v0.1.0", Sum: h1("third"), Dir: moduleDir(t, map[string]string{"plugin.go": "package third\n", "plugin.yaml": contrib})}
	if _, err := (Manifest{Graph: []Package{{ImportPath: third.Path, Dir: third.Dir, Module: third}}, Licences: map[string]string{third.Path: "Apache-2.0"}}).Write(); err == nil ||
		!strings.Contains(err.Error(), "example.test/third declares the id contrib/clock: the owner contrib is reserved") {
		t.Errorf("a contrib/ id outside the release: %v", err)
	}
	// The owners are reserved to the six modules that the release pipeline builds, the two
	// remote modules among them from S2b; a module of the repository's path outside the
	// six is refused, as before (ADR-044 decisions 28 and 37, its guards).
	for _, m := range []string{"sdk/remote", "sdk/remotehost"} {
		own := Module{Path: rootModule + "/" + m, Version: "v0.3.0", Sum: h1(m), Dir: moduleDir(t, map[string]string{"x/x.go": "package x\n", "x/plugin.yaml": string(src)})}
		if _, err := (Manifest{Graph: []Package{pkg(own, "x")}, Licences: map[string]string{own.Path: "Apache-2.0"}}).Write(); err != nil {
			t.Errorf("the id aiops/clock in a package of %s: %v", own.Path, err)
		}
	}
	outside := Module{Path: rootModule + "/examples/remote", Version: "v0.3.0", Sum: h1("outside"), Dir: moduleDir(t, map[string]string{"plugin.go": "package remote\n", "plugin.yaml": string(src)})}
	if _, err := (Manifest{Graph: []Package{{ImportPath: outside.Path, Dir: outside.Dir, Module: outside}}, Licences: map[string]string{outside.Path: "Apache-2.0"}}).Write(); err == nil ||
		!strings.Contains(err.Error(), outside.Path+" declares the id aiops/clock: the owner aiops is reserved") {
		t.Errorf("an aiops/ id in a module of the repository's path outside the six: %v", err)
	}
	if _, err := (Manifest{Graph: []Package{root, {ImportPath: other.Path, Dir: other.Dir, Module: other}}, Licences: licences}).Write(); err == nil ||
		!strings.Contains(err.Error(), "acme/clock is declared by example.test/sneak and by example.test/other") {
		t.Errorf("one id declared twice: %v", err)
	}
	if err := NoFakes([]Package{pkg(sneak, "internal/testdata/reg")}); err == nil || !strings.Contains(err.Error(), "under testdata/") {
		t.Errorf("a package under testdata/ in the server graph: %v", err)
	}
	testkit := Module{Path: rootModule + "/sdk/testkit", Version: "v0.2.0"}
	for _, p := range []Package{pkg(sneak, "internal/fake"), {ImportPath: testkit.Path + "/kerneltest", Module: testkit}} {
		if err := NoFakes([]Package{p}); err == nil || !strings.Contains(err.Error(), "the server links "+p.ImportPath+", a fake or sdk/testkit package") {
			t.Errorf("%s in the server graph: %v", p.ImportPath, err)
		}
	}
}

// No binary of the repository links golang.org/x/net/trace, whose init registers
// /debug/requests and /debug/events on http.DefaultServeMux: gRPC reaches every binary
// through the signing library, and each build has the tag grpcnotrace (ADR-020
// decisions 6 and 27; ADR-044 decision 21). The graphs of cmd/aiops and cmd/aiopsctl
// hold no such package; make check and CI build with the tag in GOFLAGS; and the
// builder refuses a graph that holds it, so no signed manifest records one.
func TestReleaseBuildsLinkNoTrace(t *testing.T) {
	root, ctx := filepath.Join("..", ".."), context.Background()
	for _, main := range []string{"./cmd/aiops", "./cmd/aiopsctl"} {
		if _, err := Graph(ctx, Go{Dir: root}, main); err != nil {
			t.Errorf("%s: %v", main, err)
		}
	}
	tags := regexp.MustCompile(`GOFLAGS\s*(\?=|:)\s*.*-tags=grpcnotrace`)
	for _, f := range []string{"Makefile", ".github/workflows/ci.yml"} {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}
		if !tags.Match(b) {
			t.Errorf("%s sets no GOFLAGS with -tags=grpcnotrace", f)
		}
	}
	defer func(f []string) { plugingen.BuildFlags = f }(plugingen.BuildFlags)
	plugingen.BuildFlags = nil
	if _, err := Graph(ctx, Go{Dir: root, Env: append(os.Environ(), "GOFLAGS=-mod=readonly")}, "./cmd/aiops"); err == nil || !strings.Contains(err.Error(), "grpcnotrace") {
		t.Errorf("a graph with %s: %v, want a refusal that names the tag", tracePackage, err)
	}
}

// h1 is a sum of the h1 form for the text s.
func h1(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "h1:" + base64.StdEncoding.EncodeToString(sum[:])
}
