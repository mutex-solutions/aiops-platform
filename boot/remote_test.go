// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loaderdef "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The resolution of a remote row (ADR-063 decisions 12 and 41): boot resolves a row
// whose plugin the module table does not hold in plugins.lock and the files install
// kept, where the module table holds the proxy plugin RemoteID, whose code runs remote
// code; a plugin that is neither in the table nor locked is a warning for an optional
// row and a stop for a required one; and the launcher hands the loader the function
// that turns the kept manifest into a plugin value. The function of each test is the
// test's own: no protocol and no network.

const (
	remoteSchema = `configSchema: {$schema: "https://json-schema.org/draft/2020-12/schema", type: object, properties: {reply: {type: string, x-aiops-volatile: true}}}`
	remoteBundle = "- insert:\n    - {id: e1, plugin: acme/echo, roles: [api], enabled: false, config: {reply: hi}}\n"
	enableRemote = "- {id: echo:e1, enabled: true}\n"
	// remoteToy is the requires of a remote manifest that listens on a hook of toy, which
	// names the version whose served major marks the hook (ADR-048 decision 39).
	remoteToy = `requires: {remoteProtocol: [0], definitions: {toy: ["0.1"]}}`
)

// remoteText is the manifest of the remote plugin id: remote code that requires
// protocol major 0 and no author API (ADR-048 decision 12).
func remoteText(id string, set ...string) string {
	return manifestText(id, append([]string{"runtimes: [remote]", "requires: {remoteProtocol: [0], definitions: {}}"}, set...)...)
}

// installRemote writes into home what install keeps and records of the artifact of
// manifest with bundle, its lock entry in the profile p and the attestation of the
// artifact's digest, and returns the digest (installHome).
func installRemote(home fstest.MapFS, manifest, bundle string) string {
	d := installHome(home, manifest, bundle, "")
	m, _ := ReadManifest("t", []byte(manifest), ManifestLenient)
	home["verified/"+strings.Replace(d, ":", "-", 1)+"/attestation.json"] = &fstest.MapFile{
		Data: []byte(statementOf(m.ID+"@"+m.Version, strings.TrimPrefix(d, "sha256:"), "{}", ranOf(m)))}
	return d
}

// trustRemote lists keyP256, the signer of installHome, in trust.yaml of home for the
// ids acme/* and the runtimes, beside what the file holds.
func trustRemote(home fstest.MapFS, runtimes string) {
	home["trust.yaml"] = &fstest.MapFile{Data: []byte("signers:\n  - key: |\n" + indent(keyP256, 6) + "\n    ids: [acme/*]\n    runtimes: [" + runtimes + "]\n" +
		string(home["trust.yaml"].Data))}
}

// remoteFix is a home of the profile p and the signed manifest it trusts. The module
// table holds o/plain, o/prov, which provides toy.store, and the proxy plugin, which
// needs toy.store and remote.gate, a key that the bindings give the proxy alone. The
// home holds the installed remote artifact acme/echo, signed by a signer that
// trust.yaml lists for remote code, and the profile lists its bundle and enables its
// row. Each field may be changed before admit.
type remoteFix struct {
	dist     *testDist
	binding  DistManifest
	home     fstest.MapFS
	patch    string
	runtimes string // the runtimes that trust.yaml lists the artifact's signer for
	digest   string
	// trustEdit, when set, rewrites trust.yaml after admit lists the signer.
	trustEdit func(trust string) string
}

func newRemoteFix(manifest string) *remoteFix {
	fx := &remoteFix{dist: newTestDist(), patch: enableRemote, runtimes: "remote",
		binding: DistManifest{Consumers: []Binding{{Key: "remote.gate", Plugins: []string{RemoteID}}}}}
	fx.dist.definitions = `{toy: [{version: "0.1", suite: 1, remote: contrib, classes: {toy.store: {provider: open, consumer: open}},
  hooks: {toy/told: {stages: [early, late], access: open, remote: "yes"}}}]}`
	toyReq := `requires: {pluginApi: "0.1", definitions: {toy: ["0.1"]}}`
	fx.dist.add(manifestText("o/plain"), "")
	fx.dist.add(manifestText("o/prov", "provides: [{key: toy.store, major: 0}]", toyReq), `{"toy": {"version": "0.1", "suite": 1}}`)
	fx.dist.add(manifestText(RemoteID, "uses: [{key: remote.gate, major: 0, as: need}, {key: toy.store, major: 0, as: need}]", toyReq), `{"toy": {"version": "0.1"}}`)
	fx.home = fstest.MapFS{
		"profiles/p/profile.yaml": {Data: []byte("bundles: [b, acme/echo]")},
		"bundles/b/bundle.yaml":   {Data: []byte(rows("id: plain, plugin: o/plain", "id: prov, plugin: o/prov"))},
	}
	fx.digest = installRemote(fx.home, manifest, remoteBundle)
	return fx
}

// attest writes the attestation of the artifact acme/echo with the definitions defs.
func (fx *remoteFix) attest(defs string) {
	fx.home["verified/"+strings.Replace(fx.digest, ":", "-", 1)+"/attestation.json"].Data = []byte(statementOf("acme/echo@0.1.0",
		strings.TrimPrefix(fx.digest, "sha256:"), defs, remoteRan))
}

// admit signs the manifest, makes the home trust it and the signer of the artifact for
// remote code, and composes and admits the profile as boot does, on the module table
// that the signed manifest lists.
func (fx *remoteFix) admit(t testing.TB) (Admission, GateInput) {
	t.Helper()
	fx.dist.bindings = bindingsText(fx.binding)
	signed := fx.dist.text()
	d, err := ReadDistribution("distribution.yaml", signed)
	if err != nil {
		t.Fatal(err)
	}
	trusted, _ := trustedHome(signed)
	maps.Copy(fx.home, trusted)
	trustRemote(fx.home, fx.runtimes)
	if fx.trustEdit != nil {
		fx.home["trust.yaml"].Data = []byte(fx.trustEdit(string(fx.home["trust.yaml"].Data)))
	}
	var patches []File
	if fx.patch != "" {
		patches = []File{{FS: fstest.MapFS{"enable.yml": {Data: []byte(fx.patch)}}, Path: "enable.yml"}}
	}
	mods := d.Table()
	c, _, err := Compose(Sources{Profile: "p", Home: fx.home, Bundles: fx.home, Patches: patches}, Options{Modules: mods, Locks: lockDigests(fx.home, "p")})
	if err != nil {
		t.Fatal(err)
	}
	held := len(mods)
	in, _ := bootInput(fx.home, "p", c, mods, d, nil, nil)
	if len(mods) != held {
		t.Errorf("bootInput changed the module table it was given: %d entries, then %d", held, len(mods))
	}
	return AdmitWith(c, in, nil), in
}

// A row of a locked remote plugin resolves through plugins.lock: the gate and the
// graph read its entry from the manifest that install kept, with the stage of each
// hook placed, and the entry names the proxy plugin whose code runs it. The row waits
// for what its manifest uses and for the fixed needs of that code, which are judged
// under the proxy's id, as the binding lists name it (ADR-063 decision 41).
func TestBootResolvesARemoteRowThroughTheLock(t *testing.T) {
	fx := newRemoteFix(remoteText("acme/echo", "hooks: [{hook: toy/told, stage: late}]", remoteSchema, remoteToy))
	fx.attest(`{"toy": {"version": "0.1"}}`)
	a, in := fx.admit(t)
	if lines := gateLines(a.Gate); len(lines) != 0 || !a.Gate.Pass || a.Refused() {
		t.Fatalf("the gate: %q; errors %v", lines, a.Errors)
	}
	e, ok := in.Mods["acme/echo"]
	if !ok || e.Runs != RemoteID || e.ID != "acme/echo" || e.Module != "" || e.Plugin != nil || len(e.Provides) != 0 ||
		!slices.Equal(e.Hooks, []HookDecl{{Hook: "toy/told", Stage: 1, StageName: "late"}}) || !slices.Equal(e.Volatile, []string{"config.reply"}) {
		t.Fatalf("the entry of the locked remote plugin: %+v", e)
	}
	if in.Mods["o/plain"].Runs != "" || in.Mods[RemoteID].Runs != "" || a.Modules["acme/echo"].Runs != RemoteID {
		t.Errorf("Runs is set on a plugin of the module table, or the admission lost the entry")
	}
	if want := (Edge{From: "echo:e1", To: "prov", Key: "toy.store"}); !slices.Contains(a.Graph.Edges, want) {
		t.Errorf("the graph has no edge %+v for the fixed need of the code: %+v", want, a.Graph.Edges)
	}
	if w := fmt.Sprint(a.Warnings); !strings.Contains(w, `"echo:e1" waits for remote.gate`) {
		t.Errorf("the row does not wait for the proxy's other fixed need: %s", w)
	}
	for _, l := range a.Diagnostics() {
		if strings.Contains(l, "not in the module table") || strings.Contains(l, "rebuild") {
			t.Errorf("diagnostic %q", l)
		}
	}
}

// The hooks of the code that runs a remote row are that row's too, as the value of
// plugin.FromManifest holds them beside the hooks of its manifest, one per hook and stage,
// those of the code first (ADR-063 decision 10; 07-c4-plugin-sdk.md:1144): the hook dump
// reads them through the entry of the row, which names that code (ModuleEntry.Runs), as
// the static graph reads its fixed needs, and lists the row once at a stage that both
// hold. The sealed hook clause of check 7 judges the hooks of that code under the
// proxy's id, which the listener list of a sealed hook names, and those of the manifest
// under the row's own plugin, as the consumer binding clause judges the needs of each.
func TestARemoteRowListensOnTheHooksOfItsCode(t *testing.T) {
	fix := func(manifest, hooks string, sealed ...string) *remoteFix {
		fx := newRemoteFix(remoteText("acme/echo", manifest, remoteToy))
		fx.attest(`{"toy": {"version": "0.1"}}`)
		fx.dist.add(manifestText(RemoteID, "uses: [{key: remote.gate, major: 0, as: need}, {key: toy.store, major: 0, as: need}]", hooks,
			`requires: {pluginApi: "0.1", definitions: {toy: ["0.1"]}}`), `{"toy": {"version": "0.1"}}`)
		if sealed != nil {
			fx.dist.definitions = strings.Replace(fx.dist.definitions, "access: open", "access: sealed", 1)
			fx.binding.SealedHooks = []HookListeners{{Hook: "toy/told", Plugins: sealed}}
		}
		return fx
	}
	a, _ := fix(`hooks: [{hook: toy/told, stage: late}]`, `hooks: [{hook: toy/told, stage: early}, {hook: toy/told, stage: late}]`).admit(t)
	if lines := gateLines(a.Gate); len(lines) != 0 {
		t.Errorf("the gate: %q", lines)
	}
	dump := RenderHooks(a)
	for _, l := range []string{"stage 0 (early) plugin acme/echo row echo:e1", "stage 1 (late) plugin acme/echo row echo:e1"} {
		if strings.Count(dump, l) != 1 {
			t.Errorf("the hook dump does not list %q once:\n%s", l, dump)
		}
	}
	for _, c := range []struct {
		name, manifest string
		list           []string
		want           string // the reason of the one line of check 7, or "" for none
	}{
		{"a hook of the code, a list that names the proxy", `hooks: []`, []string{RemoteID}, ""},
		{"a hook of the code, a list that names another plugin", `hooks: []`, []string{"o/plain"}, `plugin "aiops/remote" is not in its listener list ["o/plain"]`},
		{"a hook of the manifest that the code holds too", `hooks: [{hook: toy/told, stage: early}]`, []string{RemoteID}, `plugin "acme/echo" is not in its listener list ["aiops/remote"]`},
	} {
		a, _ := fix(c.manifest, `hooks: [{hook: toy/told, stage: early}]`, c.list...).admit(t)
		lines, fails := gateLines(a.Gate), a.Gate.Slots[CheckKeyHookClass-1].Fails
		if c.want == "" && len(lines) != 0 || c.want != "" && (!slices.Equal(lines, []string{"7 echo:e1 sealed-hook stop=false"}) || !strings.Contains(fails[0].Reason, c.want)) {
			t.Errorf("%s: %q %+v, want %q", c.name, lines, fails, c.want)
		}
	}
}

// A remote row needs each registry that its manifest registers, whether uses repeats it
// or not, as the value of plugin.FromManifest needs it (ADR-048 decision 46), and the
// static graph reads the needs of that value (ADR-063 decision 10). The manifest of a
// remote plugin lists the registry in registers alone. The row has the edge to the
// provider of the registry and is among its dependants, so a restart of the provider
// restarts it; a want of the registry in uses is no want; and a required row whose
// registry has no provider is refused. A Go manifest repeats the registry in uses as a
// need.
func TestARemoteRowNeedsEachRegistryThatItRegisters(t *testing.T) {
	for name, set := range map[string][]string{
		"registers alone":           {"registers: [{key: toy.reg, major: 0}]"},
		"registers and a want":      {"registers: [{key: toy.reg, major: 0}]", "uses: [{key: toy.reg, major: 0, as: want}]"},
		"registers and uses repeat": {"registers: [{key: toy.reg, major: 0}]", "uses: [{key: toy.reg, major: 0, as: need}]"},
	} {
		for _, provided := range []bool{true, false} {
			fx := newRemoteFix(remoteText("acme/echo", append(set, `requires: {remoteProtocol: [0], definitions: {toy: ["0.1"]}}`)...))
			fx.home["verified/"+strings.Replace(fx.digest, ":", "-", 1)+"/attestation.json"].Data = []byte(statementOf("acme/echo@0.1.0",
				strings.TrimPrefix(fx.digest, "sha256:"), `{"toy": {"version": "0.1", "suite": 1, "halves": ["obligations"]}}`, remoteRan))
			fx.dist.definitions = strings.Replace(fx.dist.definitions, "toy.store: {", "toy.reg: {provider: open, consumer: open}, toy.store: {", 1)
			fx.dist.add(manifestText("o/reg", "provides: [{key: toy.reg, major: 0}]", `requires: {pluginApi: "0.1", definitions: {toy: ["0.1"]}}`), `{"toy": {"version": "0.1", "suite": 1}}`)
			fx.patch += "- {id: echo:e1, required: true}\n"
			if provided {
				fx.home["bundles/b/bundle.yaml"].Data = []byte(rows("id: plain, plugin: o/plain", "id: prov, plugin: o/prov", "id: reg, plugin: o/reg"))
			}
			a, in := fx.admit(t)
			e := in.Mods["acme/echo"]
			if n := len(slices.DeleteFunc(slices.Clone(e.Needs), func(k string) bool { return k != "toy.reg" })); n != 1 || slices.Contains(e.Wants, "toy.reg") {
				t.Errorf("%s: the entry needs %v and wants %v; want toy.reg needed once and not wanted", name, e.Needs, e.Wants)
			}
			noProvider := slices.ContainsFunc(a.Errors, func(e StaticError) bool {
				return strings.Contains(e.Msg, `row "echo:e1" needs key "toy.reg", which has no provider in the root realm`)
			})
			edge := Edge{From: "echo:e1", To: "reg", Key: "toy.reg"}
			if provided && (!slices.Contains(a.Graph.Edges, edge) || !slices.Contains(a.Graph.Dependants("reg"), "echo:e1") || noProvider) {
				t.Errorf("%s: the graph has no edge %+v, or the row is not among the dependants %v of the provider: %v", name, edge, a.Graph.Dependants("reg"), a.Errors)
			}
			if !provided && !noProvider {
				t.Errorf("%s: a required row whose registry has no provider is not refused: %v", name, a.Errors)
			}
		}
	}
}

// The gate judges what a remote row injects under two ids. A consumer-bound key that
// the manifest uses is judged under the row's own plugin, which no binding names: no
// manifest takes a key through the bindings of the proxy. A fixed need of the code is
// judged under the proxy's id (ADR-063 decisions 10 and 41; ADR-048 decision 39). Check
// 9 denies such a uses entry too, since its key is of no definition marked callback.
func TestGateJudgesTheBindingsOfARemoteRowUnderTwoIDs(t *testing.T) {
	fx := newRemoteFix(remoteText("acme/echo", "uses: [{key: remote.gate, major: 0, as: need}]"))
	a, _ := fx.admit(t)
	if lines := gateLines(a.Gate); !slices.Equal(lines, []string{"7 echo:e1 consumer-binding stop=false", "9 echo:e1 contribution-set stop=false"}) ||
		!strings.Contains(a.Gate.Slots[CheckKeyHookClass-1].Fails[0].Reason, `plugin "acme/echo" is not in its binding ["aiops/remote"]`) {
		t.Errorf("a manifest that uses the bound key: %q %+v", lines, a.Gate.Slots[CheckKeyHookClass-1].Fails)
	}
	fx = newRemoteFix(remoteText("acme/echo"))
	fx.binding.Consumers[0].Plugins = []string{"o/plain"}
	a, _ = fx.admit(t)
	if lines := gateLines(a.Gate); !slices.Equal(lines, []string{"7 echo:e1 consumer-binding stop=false"}) ||
		!strings.Contains(a.Gate.Slots[CheckKeyHookClass-1].Fails[0].Reason, `plugin "aiops/remote" is not in its binding ["o/plain"]`) {
		t.Errorf("a binding that does not name the proxy: %q %+v", lines, a.Gate.Slots[CheckKeyHookClass-1].Fails)
	}
}

// A row whose plugin is neither in the module table nor locked as remote code is not
// resolved: a warning when the row is optional, a stop when it is required, with the
// reason (08-profiles-roadmap-adrs.md:468; ADR-063 decision 12). A locked remote plugin
// is not resolved either where the module table holds no proxy plugin to run it.
func TestGateDoesNotResolveAPluginThatIsNeitherInTheTableNorLocked(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(fx *remoteFix)
		row  string
		want string
	}{
		"no artifact of the id": {func(fx *remoteFix) {
			fx.home["bundles/b/bundle.yaml"].Data = []byte(rows("id: plain, plugin: o/plain", "id: prov, plugin: o/prov", "id: none, plugin: x/none"))
		}, "none", `plugin "x/none" is not in the module table, and plugins.lock locks no remote code of that id`},
		"no proxy plugin in the module table": {func(fx *remoteFix) { delete(fx.dist.plugins, RemoteID); fx.binding = DistManifest{} },
			"echo:e1", `plugin "acme/echo" is not in the module table: plugins.lock locks it as remote code, and the module table holds no aiops/remote, whose code runs it`},
		"a kept manifest that was changed": {func(fx *remoteFix) {
			fx.home["bundles/acme/echo/plugin.yaml"].Data = []byte(remoteText("acme/echo", "title: other"))
		}, "echo:e1", `plugin "acme/echo" is not in the module table, and its installed artifact does not read: bundles/acme/echo: kept: plugin.yaml does not hash to`},
		"no lock entry": {func(fx *remoteFix) { delete(fx.home, "profiles/p/plugins.lock") },
			"echo:e1", `plugin "acme/echo" is not in the module table, and its installed artifact does not read: profiles/p/plugins.lock: kept: names no digest for acme/echo`},
	} {
		for _, required := range []bool{false, true} {
			fx := newRemoteFix(remoteText("acme/echo"))
			c.edit(fx)
			if required {
				fx.patch += "- {id: " + c.row + ", required: true}\n"
			}
			a, in := fx.admit(t)
			if _, held := in.Mods["acme/echo"]; held && c.row == "echo:e1" {
				t.Errorf("%s: the module table of the gate holds an entry of the plugin", name)
			}
			f, ok := a.Gate.Denial(c.row)
			if !ok || f.Check != checkResolve || f.Rule != RuleModuleMissing || f.Stop != required || !strings.Contains(f.Reason, c.want) {
				t.Errorf("%s, required %v: denial %+v, want %q", name, required, f, c.want)
			}
			if a.Gate.Refused != required || slices.Contains(a.Gate.Inactive, c.row) == required {
				t.Errorf("%s, required %v: refused %v, inactive %v", name, required, a.Gate.Refused, a.Gate.Inactive)
			}
			if r, _ := findRow(a.Admitted, c.row); r.Enabled {
				t.Errorf("%s: the launcher's copy keeps the row enabled", name)
			}
			want := `warning: row "` + c.row + `" is inactive: `
			if required {
				want = `error: denied: required row "` + c.row + `": `
			}
			if d := strings.Join(a.Diagnostics(), "\n"); !strings.Contains(d, want+c.want) {
				t.Errorf("%s, required %v: diagnostics\n%s", name, required, d)
			}
		}
	}
}

// A locked artifact that is no remote code, a pack, does not make its id a plugin: a
// row of that id is not resolved.
func TestGateDoesNotResolveARowOfALockedPack(t *testing.T) {
	fx := newRemoteFix(remoteText("acme/echo"))
	fx.home["profiles/p/profile.yaml"].Data = []byte("bundles: [b]")
	fx.home["bundles/b/bundle.yaml"].Data = []byte(rows("id: plain, plugin: o/plain", "id: prov, plugin: o/prov", "id: odd, plugin: acme/pack"))
	fx.patch = ""
	installRemote(fx.home, packManifestText("acme/pack"), "[]\n")
	a, in := fx.admit(t)
	f, ok := a.Gate.Denial("odd")
	if _, held := in.Mods["acme/pack"]; held || !ok || f.Check != checkResolve ||
		!strings.Contains(f.Reason, `plugin "acme/pack" is not in the module table, and plugins.lock locks no remote code of that id`) {
		t.Errorf("held %v, denial %+v", held, f)
	}
}

// A remote artifact is judged on its own manifest and record, with no rebuild clause:
// remote code needs no rebuild (08-profiles-roadmap-adrs.md:393). At boot a signer that
// trust.yaml does not list for the runtime remote is the denial, by check 5 and its
// signer rule; and no entry point reports the module clause of an in-process artifact
// before its rebuild for a remote artifact, as a failure or as not evaluated.
func TestGateJudgesARemoteArtifactWithNoRebuildClause(t *testing.T) {
	fx := newRemoteFix(remoteText("acme/echo"))
	a, _ := fx.admit(t)
	if lines := gateLines(a.Gate); len(lines) != 0 {
		t.Fatalf("a signer listed for remote code: %q", lines)
	}
	fx = newRemoteFix(remoteText("acme/echo"))
	fx.runtimes = "inproc"
	a, _ = fx.admit(t)
	if lines := gateLines(a.Gate); !slices.Equal(lines, []string{"5 echo:e1 signer stop=false"}) {
		t.Errorf("a signer listed for in-process code only: %q", lines)
	}

	for _, entry := range []Entry{EntryCheck, EntryOffline, EntryInstall, EntryInstallUsed, EntryBoot} {
		g := newGateFix()
		man := remoteText("acme/far", echoRegisters, `requires: {remoteProtocol: [0], definitions: {echoers: ["0.2"]}}`)
		g.arts["acme/far"] = Artifact{ID: "acme/far", Digest: "sha256:" + hexA,
			Kept: Kept{Manifest: []byte(man), Bundle: []byte("- insert:\n    - {id: f1, plugin: acme/far, enabled: false}\n")},
			Record: Record{Kind: "artifact", Digest: "sha256:" + hexA, Signer: keyP256ID, ID: "acme/far", Version: "0.1.0", Runtimes: []string{"remote"},
				Attestation: []byte(statementOf("acme/far@0.1.0", hexA, echoAttested, remoteRan))}}
		delete(g.arts, "acme/pack")
		g.trust.Signers[0].Runtimes = []string{"inproc", "remote"}
		g.in.Entry, g.disabled = entry, true
		res := g.run(t)
		for _, s := range res.Slots {
			for _, f := range slices.Concat(s.Fails, s.Open) {
				if f.Row == "far:f1" && f.Rule == RuleModule {
					t.Errorf("%s: check %d, rule %s on the row of the remote artifact: %s", entry, s.N, f.Rule, f.Reason)
				}
			}
		}
	}
}

// remoteRun is a run whose module table holds the proxy plugin, which needs the key
// cache, and whose Registry.Remote builds, from the manifest it is given, a copy of the
// proxy's value under the manifest's id. It records each manifest, the limits and each
// config.
type remoteRun struct {
	*fixture
	mu        sync.Mutex
	manifests [][]byte
	limits    []launch.RemoteLimits
	applied   map[string]any
	refuse    error
}

func newRemoteRun(t *testing.T, bundle string, extra ...ModuleEntry) *remoteRun {
	r := &remoteRun{applied: map[string]any{}}
	proxy := toy(toySpec{id: RemoteID, needs: []kernel.AnyKey{cacheKey}})
	r.fixture = newFixture(t, bundle, append([]ModuleEntry{proxy, toy(toySpec{id: "t/cache", provides: []kernel.AnyKey{cacheKey}})}, extra...)...)
	r.reg.Remote = func(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.manifests = append(r.manifests, manifest)
		r.limits = append(r.limits, limits)
		m, err := ReadManifest("plugin.yaml", manifest, ManifestLenient)
		if err = cmp2(err, r.refuse); err != nil {
			return kernel.Plugin{}, err
		}
		p := proxy.Plugin.(kernel.Plugin)
		p.ID = m.ID
		p.Decode = func(raw any) (any, error) {
			if tree, _ := raw.(map[string]any); tree["reply"] == "refused" {
				return nil, errors.New("reply is refused")
			}
			return raw, nil
		}
		p.Apply = func(c *kernel.Context, cfg any) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.applied[m.ID] = cfg
			_ = cacheKey.Of(c)
			return nil
		}
		return p, nil
	}
	return r
}

func cmp2(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// install writes the remote artifact acme/echo into the home of the run, lists its
// bundle in the profile and enables its row by the site patch.
func (r *remoteRun) install() string {
	manifest := remoteText("acme/echo", remoteSchema)
	d := installRemote(r.files, manifest, remoteBundle)
	r.files["profiles/p/profile.yaml"] = &fstest.MapFile{Data: []byte("bundles: [b, acme/echo]")}
	r.files["aiops.patch.yml"] = &fstest.MapFile{Data: []byte(enableRemote)}
	return d
}

// trust signs the run and lists the signer of the artifact for remote code.
func (r *remoteRun) trust() {
	r.sign()
	trustRemote(r.files, "remote")
}

const remoteRunBundle = `
- insert:
    - {id: store, plugin: t/store, roles: [api]}
    - {id: user, plugin: t/user, roles: [api]}
    - {id: cache, plugin: t/cache, roles: [api]}
`

// Boot mounts a row of a locked remote plugin: the launcher hands the loader the
// function that builds its value from the manifest that install kept, the loader
// mounts the value with the row's config, and the row is ACTIVE.
func TestRunMountsALockedRemotePlugin(t *testing.T) {
	r := newRemoteRun(t, remoteRunBundle)
	r.install()
	r.trust()
	done := make(chan int, 1)
	go func() { done <- Run(t.Context(), r.opt) }()
	r.waitReady(t, done)
	rows := rowsByID(r.lastStatus().Rows)
	if rows["echo:e1"].State != StateActive || rows["store"].State != StateActive {
		t.Fatalf("rows %+v; stderr:\n%s", rows, r.errb.String())
	}
	r.mu.Lock()
	kept := r.files["bundles/acme/echo/plugin.yaml"].Data
	if len(r.manifests) != 1 || string(r.manifests[0]) != string(kept) {
		t.Errorf("the function was given %d manifests, want the one that install kept", len(r.manifests))
	}
	if want := r.opt.Limits.Remote(); len(r.limits) != 1 || r.limits[0] != want || want.Load != r.opt.Limits.LoadDeadline || want.Series != 200 {
		t.Errorf("the function was given the limits %+v, want the effective ones %+v", r.limits, want)
	}
	if cfg, _ := r.applied["acme/echo"].(map[string]any); cfg["reply"] != "hi" {
		t.Errorf("the value was applied with %v", r.applied)
	}
	r.mu.Unlock()
	if strings.Contains(r.errb.String(), "not in the module table") {
		t.Errorf("stderr:\n%s", r.errb.String())
	}
	if code := stopAndWait(t, r.fixture, done); code != ExitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, r.errb.String())
	}
}

// A value that cannot be built fails its row and no other: a distribution whose module
// table carries no function, and a function that refuses the manifest.
func TestRunFailsTheRowOfARemotePluginWhoseValueCannotBeBuilt(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(r *remoteRun)
		want string
	}{
		"no function":        {func(r *remoteRun) { r.reg.Remote = nil }, "the module table carries no function that builds the value of remote code"},
		"a refused manifest": {func(r *remoteRun) { r.refuse = errors.New("the manifest declares a provides entry") }, "the manifest declares a provides entry"},
	} {
		r := newRemoteRun(t, remoteRunBundle)
		r.install()
		c.edit(r)
		r.trust()
		done := make(chan int, 1)
		go func() { done <- Run(t.Context(), r.opt) }()
		r.waitReady(t, done)
		rows := rowsByID(r.lastStatus().Rows)
		if rows["echo:e1"].State != StateFailed || rows["store"].State != StateActive {
			t.Errorf("%s: rows %+v", name, rows)
		}
		if !strings.Contains(r.errb.String(), c.want) {
			t.Errorf("%s: stderr holds no %q:\n%s", name, c.want, r.errb.String())
		}
		if code := stopAndWait(t, r.fixture, done); code != ExitOK {
			t.Fatalf("%s: exit %d, stderr:\n%s", name, code, r.errb.String())
		}
	}
}

// Admit checks the config of each row that a generation changes (configErrors), that of
// a row of a locked remote plugin with the Decode of the value that the loader would
// mount. A value that cannot be built leaves the config unchecked, and the generation is
// rejected with the reason, as one whose config cannot be checked is: a manifest that
// the function refuses, as plugin.FromManifest refuses a keyword that its validator
// does not read and the gate does not, and a module table that carries no function.
func TestAdmitRejectsARemoteRowWhoseValueCannotBeBuilt(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(r *remoteRun)
		want string
	}{
		"no function": {func(r *remoteRun) { r.reg.Remote = nil }, "the module table carries no function that builds the value of remote code"},
		"a refused manifest": {func(r *remoteRun) {
			r.refuse = errors.New(`configSchema: keyword "oneOf" is not read by the validator`)
		}, `keyword "oneOf"`},
	} {
		var l launched
		r := newRemoteRun(t, remoteRunBundle+"    - {id: probe, plugin: t/probe, roles: [api]}\n", probe(&l))
		bindLaunch(r.fixture, "t/probe")
		c.edit(r)
		r.trust()
		done := make(chan int, 1)
		go func() { done <- Run(t.Context(), r.opt) }()
		r.waitReady(t, done)
		l.mu.Lock()
		pc := l.profile
		l.mu.Unlock()
		r.install()
		next, err := pc.Compose(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pc.Admit(t.Context(), next); err == nil || !strings.Contains(err.Error(), `row "echo:e1"`) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: Admit of a generation that enables a remote row whose value cannot be built: %v, want the row's error %q", name, err, c.want)
		}
		if code := stopAndWait(t, r.fixture, done); code != ExitOK {
			t.Fatalf("%s: exit %d, stderr:\n%s", name, code, r.errb.String())
		}
	}
}

// A remote plugin that is installed and enabled while the process runs is admitted and
// built with no restart (08-profiles-roadmap-adrs.md:194; ADR-063 decision 12): the
// next generation resolves its row through the lock as it is then, its plan creates the
// row, the config of the row is checked by the value's own Decode, the function that
// the loader holds builds the value of an id that was not locked at boot, and the
// committed generation publishes the row with what it waits for.
func TestALockedRemotePluginIsAdmittedAndBuiltWithNoRestart(t *testing.T) {
	var l launched
	r := newRemoteRun(t, remoteRunBundle+"    - {id: probe, plugin: t/probe, roles: [api]}\n", probe(&l))
	bindLaunch(r.fixture, "t/probe")
	r.trust()
	done := make(chan int, 1)
	go func() { done <- Run(t.Context(), r.opt) }()
	r.waitReady(t, done)
	l.mu.Lock()
	pc := l.profile
	l.mu.Unlock()
	booted := pc.Committed()
	r.fixture.mu.Lock()
	build := r.fixture.remote
	r.fixture.mu.Unlock()
	if build == nil {
		t.Fatal("the launcher handed the loader no function")
	}
	if _, err := build("acme/echo", nil); !errors.Is(err, loaderdef.ErrUnknownPlugin) || !strings.Contains(err.Error(), "acme/echo") {
		t.Fatalf("before the install the function answers %v", err)
	}

	r.install()
	next, err := pc.Compose(t.Context())
	if err != nil || next.Digest == booted.Digest {
		t.Fatalf("compose: %v; the lock entry must change the digest", err)
	}
	adm, err := pc.Admit(t.Context(), next)
	if err != nil || len(adm.Denied) != 0 {
		t.Fatalf("admit: %v %+v", err, adm)
	}
	pl, err := pc.Plan(t.Context(), booted, next)
	if err != nil {
		t.Fatal(err)
	}
	acts := map[string]launch.Action{}
	for _, e := range pl.Entries {
		acts[e.ID] = e.Action
	}
	if acts["echo:e1"] != launch.ActionCreate || acts["store"] != launch.ActionUnchanged {
		t.Errorf("plan %v", acts)
	}
	p, err := build("acme/echo", nil)
	if err != nil || p.ID != "acme/echo" || p.Apply == nil {
		t.Fatalf("after the install the function builds %+v, %v", p, err)
	}

	// The committed generation publishes the row: it has no fiber, since the loader of
	// these tests mounts nothing live, and it waits for nothing that is not provided.
	if err := pc.Commit(next); err != nil {
		t.Fatal(err)
	}
	r.waitFor(t, done, func(s ProcessStatus) bool { _, ok := rowsByID(s.Rows)["echo:e1"]; return ok })

	// A config that the value's Decode refuses is refused at admission, and a change of
	// its volatile field alone is planned as a commit in place.
	r.files["aiops.patch.yml"] = &fstest.MapFile{Data: []byte("- {id: echo:e1, enabled: true, config: {reply: refused}}\n")}
	bad, err := pc.Compose(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Admit(t.Context(), bad); err == nil || !strings.Contains(err.Error(), "reply is refused") {
		t.Errorf("admit of a config that the value refuses: %v", err)
	}
	r.files["aiops.patch.yml"] = &fstest.MapFile{Data: []byte("- {id: echo:e1, enabled: true, config: {reply: again}}\n")}
	again, err := pc.Compose(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if pl, err = pc.Plan(t.Context(), next, again); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(pl.Closure, "echo:e1") || len(pl.Entries) == 0 {
		t.Errorf("a change of the volatile field alone restarts the row: closure %v", pl.Closure)
	}
	if code := stopAndWait(t, r.fixture, done); code != ExitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, r.errb.String())
	}
}

// The committed generation publishes a remote row with what it waits for: the needs of
// the code that runs the row as well as those of its manifest, which the entry of the row
// that the lock resolves holds (ModuleEntry.Runs). Here no row provides cache, which the
// proxy's code needs, so the row of the plugin installed while the process runs waits
// for it.
func TestACommittedRemoteRowIsPublishedWithWhatItWaitsFor(t *testing.T) {
	var l launched
	bundle := strings.Replace(remoteRunBundle, "    - {id: cache, plugin: t/cache, roles: [api]}\n", "", 1)
	r := newRemoteRun(t, bundle+"    - {id: probe, plugin: t/probe, roles: [api]}\n", probe(&l))
	bindLaunch(r.fixture, "t/probe")
	r.trust()
	done := make(chan int, 1)
	go func() { done <- Run(t.Context(), r.opt) }()
	r.waitReady(t, done)
	l.mu.Lock()
	pc := l.profile
	l.mu.Unlock()
	r.install()
	next, err := pc.Compose(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if adm, err := pc.Admit(t.Context(), next); err != nil || len(adm.Denied) != 0 {
		t.Fatalf("admit: %v %+v", err, adm)
	}
	// The record of a verdict names who vouched for a generation that nobody committed, and
	// says nothing of a signer for an artifact with no record (ADR-065 decision 9).
	next.Rows = append(next.Rows, launch.Row{ID: "gone", Origin: "acme/gone"})
	now, err := pc.Signed(pc.Committed())
	then, err2 := pc.Signed(next)
	if want := map[string]string{"acme/echo": keyP256ID, "acme/gone": ""}; err != nil || err2 != nil || len(now.Signers) != 0 ||
		!maps.Equal(then.Signers, want) || !strings.HasPrefix(then.Distribution, "sha256:") || then.Distribution != now.Distribution {
		t.Errorf("Signed of the committed composition = %+v, %v, and of the candidate = %+v, %v", now, err, then, err2)
	}
	if _, err := pc.Signed(launch.Composition{Digest: launch.Digest{9}}); err == nil {
		t.Error("Signed answered for a composition that nobody composed")
	}
	if err := pc.Commit(next); err != nil {
		t.Fatal(err)
	}
	var row RowStatus
	r.waitFor(t, done, func(s ProcessStatus) bool {
		var ok bool
		row, ok = rowsByID(s.Rows)["echo:e1"]
		return ok
	})
	if !slices.Contains(row.WaitsFor, "cache") {
		t.Errorf("the committed remote row is published as %+v; want it to wait for cache, the need of the code that runs it, which no row provides", row)
	}
	if code := stopAndWait(t, r.fixture, done); code != ExitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, r.errb.String())
	}
}

// The loader takes a change of a row's config for a commit in place by the volatile paths
// of the catalog's entry of the row's plugin, and the plan of a generation by those of
// the gate's entry, so the plan says what the loader does (effectOf). For a locked remote
// plugin the catalog answers with the entry that the gate reads from the manifest that
// install kept, read from the home as it is: a change of a volatile field of a remote row
// alone is a commit in place to both (ADR-063 decision 49; ADR-034 decision 21). Entries
// lists the module table, and an id that is neither in it nor locked has no entry.
func TestTheCatalogAnswersForALockedRemotePlugin(t *testing.T) {
	var l launched
	r := newRemoteRun(t, remoteRunBundle+"    - {id: probe, plugin: t/probe, roles: [api]}\n", probe(&l))
	bindLaunch(r.fixture, "t/probe")
	r.install()
	r.trust()
	done := make(chan int, 1)
	go func() { done <- Run(t.Context(), r.opt) }()
	r.waitReady(t, done)
	l.mu.Lock()
	cat := l.cat
	l.mu.Unlock()
	e, ok := cat.Lookup("acme/echo")
	_, only := loaderdef.VolatileOnly(map[string]any{"reply": "hi"}, map[string]any{"reply": "again"}, e.Volatile)
	if !ok || e.ID != "acme/echo" || !slices.Equal(e.Volatile, []string{"reply"}) || len(e.Provides) != 0 || !only {
		t.Errorf("the catalog's entry of the locked remote plugin: %+v, %v; a change of reply alone is volatile: %v", e, ok, only)
	}
	// The inventory names the version of a remote row, what the code that runs it needs and
	// who vouched for its artifact (03-c3-kernel.md:70).
	if e.Version != "0.1.0" || !slices.Contains(e.Needs, "cache") || cat.Signer("acme/echo") != keyP256ID || cat.Signer("t/cache") != "" {
		t.Errorf("the version %q, the needs %q and the signer %q of the locked remote plugin, and the signer %q of a plugin of the table",
			e.Version, e.Needs, cat.Signer("acme/echo"), cat.Signer("t/cache"))
	}
	if _, ok := cat.Lookup("x/none"); ok || slices.ContainsFunc(cat.Entries(), func(e launch.CatalogEntry) bool { return e.ID == "acme/echo" }) {
		t.Errorf("the catalog has an entry of an id that is neither in the module table nor locked, or lists the remote plugin")
	}
	if code := stopAndWait(t, r.fixture, done); code != ExitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, r.errb.String())
	}
}

// The function that the launcher hands the loader builds the value of an artifact that
// a generation admitted, and of no other (ADR-063 decision 12). The loader asks it at
// every mount of a row, a group's activation that mounts its children among them, and
// the home may have changed since the gate read it: an artifact that was installed again and that no
// generation admitted, or that the gate denies, is not built. The digest that
// plugins.lock names for the id is the one that the committed generation pinned, or
// the generation that Admit admitted last, which reload mounts before it commits it, or
// the generation that the committed one replaced, which a rollback mounts again; and
// one of those holds an enabled row of the plugin. A generation that Admit rejects is
// none of them, whatever the gate made of its rows.
func TestTheLoaderIsHandedOnlyAnArtifactThatAGenerationAdmitted(t *testing.T) {
	var l launched
	r := newRemoteRun(t, remoteRunBundle+"    - {id: probe, plugin: t/probe, roles: [api]}\n", probe(&l))
	bindLaunch(r.fixture, "t/probe")
	first := r.install()
	r.trust()
	done := make(chan int, 1)
	go func() { done <- Run(t.Context(), r.opt) }()
	r.waitReady(t, done)
	l.mu.Lock()
	pc := l.profile
	l.mu.Unlock()
	r.fixture.mu.Lock()
	build := r.fixture.remote
	r.fixture.mu.Unlock()
	given := func() string {
		r.mu.Lock()
		defer r.mu.Unlock()
		return string(r.manifests[len(r.manifests)-1])
	}
	if _, err := build("acme/echo", nil); err != nil {
		t.Fatalf("the artifact that the booted generation admitted: %v", err)
	}

	// Installed again, and no generation since.
	again := remoteText("acme/echo", remoteSchema, "title: again")
	second := installRemote(r.files, again, remoteBundle)
	if second == first {
		t.Fatal("the second artifact has the digest of the first")
	}
	refused := func(when string) {
		t.Helper()
		if _, err := build("acme/echo", nil); err == nil || !strings.Contains(err.Error(), second) || !strings.Contains(err.Error(), "no generation") {
			t.Errorf("%s the function answers %v, want a refusal that names %s", when, err, second)
		}
		if given() == again {
			t.Errorf("%s Registry.Remote was given the manifest of an artifact that no generation admitted", when)
		}
	}
	refused("after a second install and no generation")

	// A generation in which the gate denies the row does not pin the artifact.
	compose := func() launch.Composition {
		t.Helper()
		c, err := pc.Compose(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	r.sign()
	trustRemote(r.files, "inproc")
	if adm, err := pc.Admit(t.Context(), compose()); err != nil || len(adm.Denied) != 1 || adm.Denied[0].Row != "echo:e1" {
		t.Fatalf("admit with the signer listed for in-process code only: %+v, %v", adm, err)
	}
	refused("after a generation that denies the row")

	// commit commits c and waits until the run loop published the rows of the commit: the
	// loop reads the home for that, and the test writes the home after.
	commit := func(c launch.Composition) {
		t.Helper()
		r.fixture.mu.Lock()
		n := len(r.fixture.statuses)
		r.fixture.mu.Unlock()
		if err := pc.Commit(c); err != nil {
			t.Fatal(err)
		}
		r.waitFor(t, done, func(ProcessStatus) bool { return len(r.fixture.statuses) > n }) // under the fixture's lock
	}

	// A generation that Admit rejects pins nothing, though the gate admits its row: here
	// the value's Decode refuses the config of the row, which Admit reads with the value
	// of the artifact that the generation pins.
	r.sign()
	trustRemote(r.files, "remote")
	r.files["aiops.patch.yml"] = &fstest.MapFile{Data: []byte("- {id: echo:e1, enabled: true, config: {reply: refused}}\n")}
	if adm, err := pc.Admit(t.Context(), compose()); err == nil || !strings.Contains(err.Error(), "reply is refused") || len(adm.Denied) != 0 {
		t.Fatalf("admit of a config that the value refuses: %+v, %v; want its error and no row denied", adm, err)
	}
	if _, err := build("acme/echo", nil); err == nil || !strings.Contains(err.Error(), second) || !strings.Contains(err.Error(), "no generation") {
		t.Errorf("after a generation that Admit rejected the function answers %v, want a refusal that names %s", err, second)
	}
	r.files["aiops.patch.yml"] = &fstest.MapFile{Data: []byte(enableRemote)}

	// The generation that admits it pins it, before and after its commit.
	next := compose()
	if adm, err := pc.Admit(t.Context(), next); err != nil || len(adm.Denied) != 0 {
		t.Fatalf("admit: %+v, %v", adm, err)
	}
	for _, when := range []string{"admitted", "committed"} {
		if p, err := build("acme/echo", nil); err != nil || p.ID != "acme/echo" || given() != again {
			t.Fatalf("the artifact of the %s generation: %v", when, err)
		}
		commit(next)
	}

	// A generation that disables the row replaces it: a rollback mounts the row of the
	// replaced generation again. Once no generation of the three holds the row
	// enabled, nothing pins the artifact.
	for i, patch := range []string{"- {id: echo:e1, enabled: false}\n", "- {id: echo:e1, enabled: false, config: {reply: bye}}\n"} {
		r.files["aiops.patch.yml"] = &fstest.MapFile{Data: []byte(patch)}
		off := compose()
		if _, err := pc.Admit(t.Context(), off); err != nil {
			t.Fatal(err)
		}
		commit(off)
		if _, err := build("acme/echo", nil); (err == nil) != (i == 0) {
			t.Errorf("after %d generations that disable the row the function answers %v", i+1, err)
		}
	}
	if code := stopAndWait(t, r.fixture, done); code != ExitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, r.errb.String())
	}
}

// The gate of a generation judges each locked artifact at the digest that the generation
// pins, which its digest covers, and not at the one that plugins.lock names when the gate
// reads it: the function that the loader holds builds an artifact that an admitted
// generation pinned (pinned), so it builds none that the gate did not judge. Here the
// home changes between Compose and Admit, as an install may while reload runs: the
// generation pins an artifact that the gate denies, and plugins.lock names a good one
// when Admit reads it, then the denied one again when the loader asks.
func TestTheGateJudgesTheArtifactThatTheGenerationPins(t *testing.T) {
	var l launched
	r := newRemoteRun(t, remoteRunBundle+"    - {id: probe, plugin: t/probe, roles: [api]}\n", probe(&l))
	bindLaunch(r.fixture, "t/probe")
	r.install()
	r.trust()
	done := make(chan int, 1)
	go func() { done <- Run(t.Context(), r.opt) }()
	r.waitReady(t, done)
	l.mu.Lock()
	pc := l.profile
	l.mu.Unlock()
	r.fixture.mu.Lock()
	build := r.fixture.remote
	r.fixture.mu.Unlock()

	good, bad := remoteText("acme/echo", remoteSchema), remoteText("acme/echo", remoteSchema, `requires: {remoteProtocol: [0], definitions: {nothere: ["0.1"]}}`)
	pin := installRemote(r.files, bad, remoteBundle)
	next, err := pc.Compose(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	installRemote(r.files, good, remoteBundle)
	adm, err := pc.Admit(t.Context(), next)
	if err != nil || len(adm.Denied) != 1 || adm.Denied[0].Row != "echo:e1" {
		t.Errorf("Admit of the generation that pins %s, while plugins.lock names another: %+v, %v; want the row denied", pin, adm.Denied, err)
	}
	installRemote(r.files, bad, remoteBundle)
	if p, err := build("acme/echo", nil); err == nil || !strings.Contains(err.Error(), pin) {
		t.Errorf("the loader's function built %q, %v of the artifact %s that the gate never judged", p.ID, err, pin)
	}
	if code := stopAndWait(t, r.fixture, done); code != ExitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, r.errb.String())
	}
}

// Whether an installed artifact is remote code is how it is installed, and not what
// its manifest lists: one plugin value may run in either runtime
// (07-c4-plugin-sdk.md), so the manifest of in-process code may list remote beside
// inproc. In-process code has a record with its module and no entry in plugins.lock.
// Before its rebuild its row has the module clause of check 5, as the row of a manifest
// that lists inproc alone has, and an enabled row is refused by check 0 with what the
// home holds: no remote code of that id, although the module table holds the proxy
// plugin.
func TestGateTakesAnArtifactForRemoteCodeByItsInstallAndNotByItsRuntimes(t *testing.T) {
	dual := []string{"runtimes: [inproc, remote]", `requires: {pluginApi: "0.1", remoteProtocol: [0], definitions: {}}`}
	lines := map[string][]string{}
	for name, set := range map[string][]string{"inproc": nil, "dual": dual} {
		for _, patch := range []string{"", enableRemote} {
			fx := newRemoteFix(remoteText("acme/echo"))
			delete(fx.home, "profiles/p/plugins.lock")
			installRemote(fx.home, manifestText("acme/echo", set...), remoteBundle)
			if _, locked := fx.home["profiles/p/plugins.lock"]; locked {
				t.Fatalf("%s: the install of in-process code wrote a lock entry", name)
			}
			fx.patch, fx.runtimes = patch, "inproc, remote"
			a, in := fx.admit(t)
			if _, held := in.Mods["acme/echo"]; held {
				t.Errorf("%s: the module table of the gate holds an entry of in-process code that the binary does not run", name)
			}
			if patch == "" {
				lines[name] = gateLines(a.Gate)
				continue
			}
			f, ok := a.Gate.Denial("echo:e1")
			if want := `plugin "acme/echo" is not in the module table, and plugins.lock locks no remote code of that id`; !ok || f.Check != checkResolve || !strings.Contains(f.Reason, want) {
				t.Errorf("%s, the row enabled: denial %+v, want %q", name, f, want)
			}
		}
	}
	// The manifest of both runtimes is denied by check 1 too, which denies the pair until a
	// step serves it (ADR-048 decision 45).
	want := []string{"5 echo:e1 module stop=false"}
	if dual := slices.Concat([]string{"1 echo:e1 author-api stop=false"}, want); !slices.Equal(lines["inproc"], want) || !slices.Equal(lines["dual"], dual) {
		t.Errorf("the row disabled: the manifest of inproc alone gives %q and the one of both runtimes %q, want %q and %q", lines["inproc"], lines["dual"], want, dual)
	}
}
