// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The S2a clauses of the gate (ADR-060 decisions 14 to 17 and 31): one table case per
// denial clause of checks 1, 2, 4, 5, 6 and 10, of the signed and fake parts of check 7
// and of the installed-artifact clause of check 8, each on the inputs of boot, and the
// clauses each entry point does not evaluate.

const (
	echoRegisters = "registers: [{key: echoers, major: 0}]"
	echoRequires  = `requires: {pluginApi: "0.1", definitions: {echoers: ["0.2"]}}`
	echoAttested  = `{"echoers": {"version": "0.2", "suite": 1, "halves": ["obligations", "guard"]}}`
	servedDefs    = `{echoers: [{version: "0.2", suite: 1, remote: contrib, classes: {echoers: {provider: open, consumer: open}}}],
  toy: [{version: "0.2", compatibleFrom: "0.1", suite: 0, remote: "no", classes: {toy.store: {provider: open, consumer: open}, toy.secret: {provider: open, consumer: signed}},
    hooks: {toy/signed: {stages: [default], access: signed, remote: "no"}}}],
  stable: [{version: "1.3", suite: 2, remote: "no", classes: {stable.k: {provider: open, consumer: open}}}]}`
)

// packManifestText is the manifest of the pack id: no code, feeding echoers.
func packManifestText(id string) string {
	return manifestText(id, "runtimes: []", "uses: -", "provides: -", "registers: -", "hooks: -", "configSchema: -", "durable: -",
		`requires: {definitions: {echoers: ["0.2"]}}`)
}

// inprocRan and remoteRan are the runtimes in which the suites of a statement of
// in-process code and of remote code ran, an extra field of statementOf (ADR-020
// decision 42).
const (
	inprocRan = `, "runtimes": ["inproc"]`
	remoteRan = `, "runtimes": ["remote"]`
)

// statementOf writes a statement of subject name at the digest sha256:<hex>, with the
// JSON of definitions and the extra fields of the predicate.
func statementOf(name, hex, definitions, extra string) string {
	return fmt.Sprintf(`{"_type": %q, "subject": [{"name": %q, "digest": {"sha256": %q}}], "predicateType": %q, "predicate": {"definitions": %s%s}}`,
		statementType, name, hex, AttestationType, definitions, extra)
}

// gateFix is what boot holds in one case: the signed manifest, the installed artifacts,
// trust.yaml, the bundles of the profile by name, and the other inputs.
type gateFix struct {
	dist    *testDist
	arts    map[string]Artifact
	trust   Trust
	bundles map[string]string
	in      GateInput
	min     string
	// disabled composes without the patch that enables the artifacts' rows, as install,
	// plugin check and plugin gate --against compose.
	disabled bool
	// unbuilt is an installed in-process plugin that the module table does not hold yet;
	// the signed manifest does not list it either.
	unbuilt string
	code    map[string]launch.Durable // what the code of a plugin of the module table declares
}

// newGateFix is a clean case: the rows plain, user and prov of in-process plugins of the
// module table, e1 of the pack acme/pack, which inserts a row of the first-party
// instantiable aiops/echo, and e2 of the in-process artifact acme/echoer, both enabled
// by the profile layer, as plugin enable writes it. Each artifact's rows mount under its
// group, so they compose as pack:e1 and echoer:e2 (ADR-047 decision 5).
func newGateFix() *gateFix {
	d := newTestDist()
	d.definitions = servedDefs
	d.add(manifestText("o/plain"), "")
	d.add(manifestText("o/user", "uses: [{key: toy.store, major: 0, as: need}]", `requires: {pluginApi: "0.1", definitions: {toy: ["0.1"]}}`),
		`{"toy": {"version": "0.1"}}`)
	d.add(manifestText("o/prov", "provides: [{key: toy.store, major: 0}]", `requires: {pluginApi: "0.1", definitions: {toy: ["0.2"]}}`),
		`{"toy": {"version": "0.2", "suite": 0}}`)
	d.add(manifestText("aiops/echo", "instantiable: true", echoRegisters, echoRequires), echoAttested)
	echoer := manifestText("acme/echoer", echoRegisters, echoRequires)
	d.add(echoer, echoAttested)
	return &gateFix{dist: d,
		arts: map[string]Artifact{
			"acme/pack": {ID: "acme/pack", Digest: "sha256:" + hexA,
				Kept: Kept{Manifest: []byte(packManifestText("acme/pack")), Bundle: []byte("- insert:\n    - {id: e1, plugin: aiops/echo, enabled: false, config: {reply: hi}}\n")},
				Record: Record{Kind: "artifact", Digest: "sha256:" + hexA, Signer: keyP256ID, ID: "acme/pack", Version: "0.1.0",
					Attestation: []byte(statementOf("acme/pack@0.1.0", hexA, `{"echoers": {"version": "0.2", "suite": 1, "halves": ["obligations"]}}`,
						`, "scenario": {"name": "echo", "version": 1, "halves": ["kernel"]}`))}},
			"acme/echoer": {ID: "acme/echoer", Digest: "sha256:" + hexB,
				Kept: Kept{Manifest: []byte(echoer), Bundle: []byte("- insert:\n    - {id: e2, plugin: acme/echoer, enabled: false}\n")},
				Record: Record{Kind: "artifact", Digest: "sha256:" + hexB, Signer: keyP256ID, ID: "acme/echoer", Version: "0.1.0",
					Runtimes: []string{"inproc"}, Module: &GoModule{Path: testModule}, Attestation: []byte(statementOf("acme/echoer@0.1.0", hexB, echoAttested, inprocRan))}},
		},
		trust:   Trust{Signers: []TrustSigner{{KeyID: keyP256ID, IDs: []string{"acme/*"}, Runtimes: []string{"inproc"}, Signed: []string{"toy/signed"}}}},
		bundles: map[string]string{"b": rows("id: plain, plugin: o/plain", "id: user, plugin: o/user", "id: prov, plugin: o/prov")},
		in:      GateInput{Entry: EntryBoot, Tie: map[string]Tie{"acme/echoer": {Module: GoModule{Path: testModule}}}},
	}
}

// art edits the installed artifact id.
func (fx *gateFix) art(id string, edit func(a *Artifact)) {
	a := fx.arts[id]
	edit(&a)
	fx.arts[id] = a
}

// reserve moves the pack acme/pack to the plugin id id, signed by keyP256ID.
func (fx *gateFix) reserve(id string) {
	a := fx.arts["acme/pack"]
	delete(fx.arts, "acme/pack")
	a.ID, a.Record.ID, a.Kept.Manifest = id, id, []byte(packManifestText(id))
	a.Record.Attestation = []byte(strings.Replace(string(a.Record.Attestation), "acme/pack@", id+"@", 1))
	fx.arts[id] = a
}

// run composes the profile, whose bundles are b and each installed artifact's, and runs
// the gate on it.
func (fx *gateFix) run(t testing.TB) GateResult {
	t.Helper()
	home := fstest.MapFS{"bundles/b/bundle.yaml": {Data: []byte(fx.bundles["b"])}}
	ids := slices.Sorted(maps.Keys(fx.arts))
	for id := range fx.bundles {
		if id != "b" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		data, ok := fx.bundles[id]
		if !ok {
			data = string(fx.arts[id].Kept.Bundle)
		}
		home["bundles/"+id+"/bundle.yaml"] = &fstest.MapFile{Data: []byte(data)}
	}
	home["profiles/p/profile.yaml"] = &fstest.MapFile{Data: []byte("bundles: [b, " + strings.Join(ids, ", ") + "]")}
	patch := File{FS: fstest.MapFS{"enable.yml": {Data: []byte("- {id: pack:e1, enabled: true}\n- {id: echoer:e2, enabled: true}\n")}}, Path: "enable.yml"}
	patches := []File{patch}
	if fx.disabled {
		patches = nil
	}
	c, _, err := Compose(Sources{Profile: "p", Home: home, Bundles: home, Patches: patches}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	c.MinStability = fx.min
	d, err := ReadDistribution("distribution.yaml", fx.dist.text())
	if err != nil {
		t.Fatal(err)
	}
	in := fx.in
	in.Dist, in.Bindings, in.Trust, in.Artifacts, in.Mods = &d, d.Bindings(), &fx.trust, fx.arts, ModuleTable{}
	if in.Entry == EntryBuild || in.Entry == EntryCheck || in.Entry == EntryOffline {
		in.Trust = nil // these entry points have no trust.yaml
	}
	// The module table holds a Go value of each plugin whatever the signed manifest lists.
	for _, id := range []string{"o/plain", "o/user", "o/prov", "aiops/echo", "aiops/user", "acme/echoer"} {
		if id == fx.unbuilt {
			continue
		}
		in.Mods[id] = ModuleEntry{ID: id}
		if m, err := ReadManifest(id, d.Plugins[id].Manifest, ManifestLenient); err == nil {
			in.Mods[id] = m.Entry()
		}
	}
	for id, d := range fx.code {
		in.Mods[id] = ModuleEntry{ID: id, Durable: d}
	}
	return GateWith(c, in)
}

// openLines lists, sorted, the row results that the entry point did not evaluate.
func openLines(g GateResult) []string {
	var out []string
	for _, s := range g.Slots {
		for _, f := range s.Open {
			out = append(out, fmt.Sprintf("%d %s %s open", s.N, f.Row, f.Rule))
		}
	}
	slices.Sort(out)
	return out
}

func TestAuthorAPICompatibilityAtBoot(t *testing.T) {
	for _, tc := range []struct {
		need, served string
		want         bool
	}{
		{"0.6", "0.6", true},
		{"0.7", "0.7", true},
		{"0.6", "0.7", true},
		{"0.5", "0.7", false},
		{"0.7", "0.6", false},
		{"0.6", "0.8", false},
	} {
		t.Run(tc.need+" on "+tc.served, func(t *testing.T) {
			requires := fmt.Sprintf(`requires: {pluginApi: %q, definitions: {}}`, tc.need)
			m, err := ReadManifest("plugin.yaml", []byte(manifestText("o/plain", requires)), ManifestLenient)
			if err != nil {
				t.Fatal(err)
			}
			g := gate{in: GateInput{Entry: EntryBoot, Dist: &Distribution{Serves: Serves{PluginAPI: tc.served}}}}
			got := g.versions(ComposedRow{Row: Row{ID: "plain"}}, &subject{man: m}, "o/plain")
			if tc.want {
				if len(got) != 0 {
					t.Errorf("check 1 denied compatible author API: %v", got)
				}
			} else if len(got) != 1 || got[0].Check != CheckManifest || got[0].Rule != RuleAuthorAPI {
				t.Errorf("check 1 did not deny incompatible author API: %v", got)
			}
		})
	}
}

func TestGateS2aChecksAtBoot(t *testing.T) {
	every := func(check int, rule Rule) []string {
		var out []string
		for _, r := range []string{"pack:e1", "echoer:e2", "plain", "prov", "user"} {
			out = append(out, fmt.Sprintf("%d %s %s stop=false", check, r, rule))
		}
		return out
	}
	art := func(name, digest, defs, extra string) []byte { return []byte(statementOf(name, digest, defs, extra)) }
	for _, tc := range []struct {
		name string
		edit func(fx *gateFix)
		want []string
	}{
		{"clean", func(*gateFix) {}, nil},
		// Check 1.
		{"no manifest in the signed manifest", func(fx *gateFix) { delete(fx.dist.plugins, "o/plain") },
			[]string{"1 plain manifest stop=false", "5 plain module stop=false"}},
		{"a malformed manifest", func(fx *gateFix) {
			fx.dist.plugins["o/plain"] = [2]string{manifestText("o/plain", "stability: bogus"), "-"}
		}, []string{"1 plain manifest stop=false"}},
		// No step runs a suite in wasm, so no statement names it, and check 10 denies too
		// (ADR-020 decision 42).
		{"wasm", func(fx *gateFix) { fx.dist.add(manifestText("o/plain", "runtimes: [inproc, wasm]"), "") },
			[]string{"1 plain author-api stop=false", "10 plain attestation stop=false"}},
		{"another author API", func(fx *gateFix) {
			fx.dist.add(manifestText("o/plain", `requires: {pluginApi: "0.2", definitions: {}}`), "")
		}, []string{"1 plain author-api stop=false"}},
		// Check 2.
		{"a major not served", func(fx *gateFix) {
			fx.dist.add(manifestText("o/plain", `requires: {pluginApi: "0.1", definitions: {toy: ["1.0"]}}`), `{"toy": {"version": "1.0"}}`)
		}, []string{"2 plain unserved-definition stop=false"}},
		{"a minor below compatibleFrom", func(fx *gateFix) {
			fx.dist.add(manifestText("o/plain", `requires: {pluginApi: "0.1", definitions: {toy: ["0.0"]}}`), `{"toy": {"version": "0.0"}}`)
		}, []string{"2 plain unserved-definition stop=false"}},
		{"a minor above the served one at major 0", func(fx *gateFix) {
			fx.dist.add(manifestText("o/plain", `requires: {pluginApi: "0.1", definitions: {toy: ["0.3"], echoers: ["0.2"]}}`),
				`{"toy": {"version": "0.3"}, "echoers": {"version": "0.2"}}`)
		}, []string{"2 plain unserved-definition stop=false"}},
		{"a stable minor above the served one", func(fx *gateFix) {
			fx.dist.add(manifestText("o/plain", `requires: {pluginApi: "0.1", definitions: {stable: ["1.4"]}}`), `{"stable": {"version": "1.4"}}`)
		}, []string{"2 plain unserved-definition stop=false"}},
		{"a stable minor below the served one", func(fx *gateFix) {
			fx.dist.add(manifestText("o/plain", `requires: {pluginApi: "0.1", definitions: {stable: ["1.2"]}}`), `{"stable": {"version": "1.2"}}`)
		}, nil},
		{"a definition not served", func(fx *gateFix) {
			fx.dist.add(manifestText("o/plain", `requires: {pluginApi: "0.1", definitions: {nothere: ["0.1"]}}`), `{"nothere": {"version": "0.1"}}`)
		}, []string{"2 plain unserved-definition stop=false"}},
		// Check 4.
		{"below minStability", func(fx *gateFix) {
			fx.dist.add(manifestText("o/plain", "stability: experimental"), "")
			fx.min = "preview"
		}, []string{"4 plain stability stop=false"}},
		{"at minStability", func(fx *gateFix) { fx.min = "ga" }, nil},
		// Check 5.
		{"the embedded manifest is not trusted", func(fx *gateFix) { fx.in.Trusted = errors.New("no record") }, every(5, RuleModule)},
		{"a module that does not tie", func(fx *gateFix) { fx.in.Tie["o/plain"] = Tie{Err: errors.New("another sum")} },
			[]string{"5 plain module stop=false"}},
		{"kept files that differ", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) { a.Err = &Error{Rule: RuleKept, Msg: "x"} })
		}, []string{"5 pack:e1 kept stop=false"}},
		{"a broken record", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) { a.Err = &Error{Rule: RuleRecord, Msg: "x"} })
		}, []string{"5 pack:e1 record stop=false"}},
		{"no record", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) { a.Err = &Error{Rule: RuleMissing, Msg: "x"} })
		}, []string{"5 pack:e1 signer stop=false"}},
		{"not installed", func(fx *gateFix) {
			fx.bundles["acme/pack"] = string(fx.arts["acme/pack"].Kept.Bundle)
			delete(fx.arts, "acme/pack")
		}, []string{"5 pack:e1 signer stop=false"}},
		{"content that differs from the lock", func(fx *gateFix) { fx.art("acme/pack", func(a *Artifact) { a.Content = "sha256:" + hexC }) },
			[]string{"5 pack:e1 kept stop=false"}},
		{"a record of another id", func(fx *gateFix) { fx.art("acme/pack", func(a *Artifact) { a.Record.ID = "acme/other" }) },
			[]string{"5 pack:e1 record stop=false"}},
		{"a signer that trust.yaml does not list", func(fx *gateFix) { fx.trust.Signers[0].IDs = []string{"beta/*"} },
			[]string{"5 pack:e1 signer stop=false", "5 echoer:e2 signer stop=false"}},
		{"a signer not listed for the runtime", func(fx *gateFix) { fx.trust.Signers[0].Runtimes = nil },
			[]string{"5 echoer:e2 signer stop=false"}},
		{"an exact id", func(fx *gateFix) { fx.trust.Signers[0].IDs = []string{"acme/echoer", "acme/pack"} }, nil},
		{"unsigned", func(fx *gateFix) { fx.art("acme/pack", func(a *Artifact) { a.Record.Signer = Unsigned }) },
			[]string{"5 pack:e1 signer stop=false"}},
		{"unsigned and allowed", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) { a.Record.Signer = Unsigned })
			fx.trust.AllowUnsigned = []string{"acme/pack"}
		}, nil},
		{"an unsigned pack under a reserved owner, though allowUnsigned lists it", func(fx *gateFix) {
			fx.reserve("contrib/pack")
			fx.art("contrib/pack", func(a *Artifact) { a.Record.Signer = Unsigned })
			fx.trust.AllowUnsigned = []string{"contrib/pack"}
		}, []string{"5 pack:e1 signer stop=false"}},
		{"a module the trusted manifest does not list", func(fx *gateFix) {
			fx.art("acme/echoer", func(a *Artifact) { a.Record.Module = &GoModule{Path: "example.com/acme", Version: "v0.1.0", Sum: sumA} })
		}, []string{"5 echoer:e2 module stop=false", "10 echoer:e2 attestation stop=false"}},
		// Check 6.
		{"a licence outside the allow-list", func(fx *gateFix) {
			fx.dist.modules = "[{path: " + testModule + ", licence: Apache-2.0}, {path: x.test/gpl, version: v1.0.0, sum: \"" + sumA + "\", licence: GPL-3.0-only OR (MIT AND BUSL-1.1)}]"
		}, every(6, RuleLicence)},
		{"an accepted licence", func(fx *gateFix) {
			fx.dist.modules = "[{path: " + testModule + ", licence: Apache-2.0}, {path: x.test/gpl, version: v1.0.0, sum: \"" + sumA + "\", licence: (GPL-3.0-only WITH Classpath-exception-2.0) OR BUSL-1.1}]"
			fx.dist.accept = "[GPL-3.0-only]"
		}, nil},
		{"an acceptance in the release", func(fx *gateFix) { fx.dist.accept = "[GPL-3.0-only]"; fx.in.BuiltIn = true }, every(6, RuleLicence)},
		// Check 7.
		{"a fake in the package graph", func(fx *gateFix) { fx.dist.packages = "[example.test/def/x/fake]" }, every(7, RuleFake)},
		{"sdk/testkit in the package graph", func(fx *gateFix) {
			fx.dist.packages = "[github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest]"
		}, every(7, RuleFake)},
		{"a signed key of a plugin that is not first-party", func(fx *gateFix) {
			fx.dist.bindings = "{consumers: {toy.secret: [o/user]}}"
			fx.dist.add(manifestText("o/user", "uses: [{key: toy.secret, major: 0, as: need}]", `requires: {pluginApi: "0.1", definitions: {toy: ["0.1"]}}`),
				`{"toy": {"version": "0.1"}}`)
		}, []string{"7 user signed-class stop=false"}},
		// An entry is the plugin of its key, never the id its manifest declares
		// (07-c4-plugin-sdk.md:571), so a manifest of another id is malformed.
		{"a signed key of a module-table entry whose manifest names a first-party id", func(fx *gateFix) {
			fx.dist.bindings = "{consumers: {toy.secret: [o/user]}}"
			m := manifestText("aiops/user", "uses: [{key: toy.secret, major: 0, as: need}]", `requires: {pluginApi: "0.1", definitions: {toy: ["0.1"]}}`)
			fx.dist.plugins["o/user"] = [2]string{m, attest(m, `{"toy": {"version": "0.1"}}`)}
		}, []string{"1 user manifest stop=false"}},
		{"a signed key of a first-party plugin", func(fx *gateFix) {
			fx.dist.bindings = "{consumers: {toy.secret: [aiops/user]}}"
			fx.dist.add(manifestText("aiops/user", "uses: [{key: toy.secret, major: 0, as: need}]", `requires: {pluginApi: "0.1", definitions: {toy: ["0.1"]}}`),
				`{"toy": {"version": "0.1"}}`)
			fx.bundles["b"] = rows("id: user, plugin: aiops/user")
		}, nil},
		{"a signed hook of an installed artifact whose signer is trusted for it", func(fx *gateFix) { fx.signedEchoer() }, nil},
		{"a signed hook of an installed artifact whose signer is not trusted for it", func(fx *gateFix) {
			fx.signedEchoer()
			fx.trust.Signers[0].Signed = nil
		}, []string{"7 echoer:e2 signed-class stop=false"}},
		{"a contributor to harnesses that dials", func(fx *gateFix) {
			fx.dist.add(manifestText("o/user", "registers: [{key: harnesses, major: 0}]", "uses: [{key: dialer, major: 0, as: need}]"), "")
		}, []string{"7 user reach stop=false"}},
		{"a contributor to another registry that dials", func(fx *gateFix) {
			fx.dist.add(manifestText("o/user", "registers: [{key: tools, major: 0}]", "uses: [{key: dialer, major: 0, as: need}]"), "")
		}, nil},
		// Check 8.
		{"a patch in an installed bundle", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) {
				a.Kept.Bundle = append(a.Kept.Bundle, "- {id: e1, config: {reply: ho}}\n"...)
			})
		}, []string{"8 pack:e1 installed-artifact stop=false"}},
		{"an installed row inserted enabled", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) { a.Kept.Bundle = []byte("- insert:\n    - {id: e1, plugin: aiops/echo}\n") })
		}, []string{"8 pack:e1 installed-artifact stop=false"}},
		{"an installed row of a plugin that is neither its own nor instantiable", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) {
				a.Kept.Bundle = []byte("- insert:\n    - {id: e1, plugin: o/plain, enabled: false}\n")
			})
		}, []string{"8 pack:e1 installed-artifact stop=false"}},
		{"an installed row of a first-party plugin that is not instantiable", func(fx *gateFix) {
			fx.dist.add(manifestText("aiops/echo", echoRegisters, echoRequires), echoAttested)
		}, []string{"8 pack:e1 installed-artifact stop=false"}},
		{"an installed row that sets required", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) {
				a.Kept.Bundle = []byte("- insert:\n    - {id: e1, plugin: aiops/echo, enabled: false, required: true}\n")
			})
		}, []string{"8 pack:e1 installed-artifact stop=true"}},
		// ADR-047 decision 19: the field is denied whatever value it holds.
		{"an installed row that sets required: false", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) {
				a.Kept.Bundle = []byte("- insert:\n    - {id: e1, plugin: aiops/echo, enabled: false, required: false}\n")
			})
		}, []string{"8 pack:e1 installed-artifact stop=false"}},
		{"an installed row that sets empty inject, intercept and isolate and group: false", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) {
				a.Kept.Bundle = []byte("- insert:\n    - {id: e1, plugin: aiops/echo, enabled: false, inject: [], intercept: {}, isolate: [], group: false}\n")
			})
		}, []string{"8 pack:e1 installed-artifact stop=false"}},
		{"an installed row with an env reference", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) {
				a.Kept.Bundle = []byte("- insert:\n    - {id: e1, plugin: aiops/echo, enabled: false, config: {k: \"${env:AIOPS_REF_K}\"}}\n")
			})
		}, []string{"8 pack:e1 installed-artifact stop=false"}},
		{"an installed row with a file reference", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) {
				a.Kept.Bundle = []byte("- insert:\n    - {id: e1, plugin: aiops/echo, enabled: false, config: {k: \"${file:k}\"}}\n")
			})
		}, []string{"8 pack:e1 installed-artifact stop=false"}},
		{"an installed row with a secret reference", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) {
				a.Kept.Bundle = []byte("- insert:\n    - {id: e1, plugin: aiops/echo, enabled: false, config: {k: \"${secret:k}\"}}\n")
			})
		}, nil},
		{"a group that takes the id of a row composed before it", func(fx *gateFix) {
			fx.bundles["b"] = rows("id: plain, plugin: o/plain", "id: user, plugin: o/user", "id: prov, plugin: o/prov", "id: pack, plugin: o/plain")
		}, []string{"8 acme/pack group-clash stop=false"}},
		// The loader's row id and a required row id are not an artifact's to take.
		{"a group that takes the loader's reserved row id", func(fx *gateFix) { fx.reserve("acme/loader") },
			[]string{"8 acme/loader group-clash stop=false"}},
		{"a group that takes the id of a required row", func(fx *gateFix) { fx.dist.bindings = "{required: {rows: [pack]}}" },
			[]string{"8 pack group-clash stop=true"}},
		// An artifact of the release's own first-party module, as step 7 of plugin check packs
		// one, stands in for nothing; one whose manifest differs from the module's does.
		{"an artifact of the release's own module whose group takes the id of its required row", func(fx *gateFix) {
			fx.reserve("aiops/pack")
			fx.dist.add(packManifestText("aiops/pack"), `{"echoers": {"version": "0.2"}}`)
			fx.dist.bindings = "{required: {rows: [pack]}}"
		}, []string{"5 pack:e1 signer stop=false"}},
		{"an artifact of a first-party id whose manifest is not the module's, whose group takes the id of a required row", func(fx *gateFix) {
			fx.reserve("aiops/pack")
			fx.dist.add(manifestText("aiops/pack"), "")
			fx.dist.bindings = "{required: {rows: [pack]}}"
		}, []string{"5 pack:e1 signer stop=false", "8 pack group-clash stop=true"}},
		// The release signed no manifest for the id, so there is none for the artifact's to
		// equal (the owner's answer of 2026-11-26).
		{"a bundle under a first-party id that the release does not list, whose group takes the id of a required row", func(fx *gateFix) {
			fx.bundles["aiops/pack"] = string(fx.arts["acme/pack"].Kept.Bundle)
			delete(fx.arts, "acme/pack")
			fx.dist.bindings = "{required: {rows: [pack]}}"
		}, []string{"5 pack:e1 signer stop=false", "8 pack group-clash stop=true"}},
		// ADR-047 decisions 6 and 18: a kept bundle that does not compose inserts no row,
		// and the artifact is denied by the check its kept files fail.
		{"a kept bundle.yaml that differs from the artifact and does not compose", func(fx *gateFix) {
			fx.bundles["acme/pack"] = "- insert:\n    - {id: e1}\n"
			fx.art("acme/pack", func(a *Artifact) { a.Err = &Error{Rule: RuleKept, Msg: "bundle.yaml does not hash to its layer"} })
		}, []string{"5 acme/pack kept stop=false"}},
		{"a kept bundle.yaml of the artifact that does not compose", func(fx *gateFix) {
			fx.bundles["acme/pack"] = "- insert:\n    - {id: e1}\n"
			fx.art("acme/pack", func(a *Artifact) { a.Kept.Bundle = []byte(fx.bundles["acme/pack"]) })
		}, []string{"8 acme/pack installed-artifact stop=false"}},
		{"an installed bundle that does not parse", func(fx *gateFix) {
			fx.bundles["acme/pack"] = string(fx.arts["acme/pack"].Kept.Bundle)
			fx.art("acme/pack", func(a *Artifact) { a.Kept.Bundle = []byte("{}") })
		}, []string{"8 pack:e1 installed-artifact stop=false"}},
		// Check 10.
		{"no statement", func(fx *gateFix) { fx.dist.plugins["o/plain"] = [2]string{manifestText("o/plain"), "-"} },
			[]string{"10 plain attestation stop=false"}},
		{"a statement that does not read", func(fx *gateFix) { fx.dist.plugins["o/plain"] = [2]string{manifestText("o/plain"), "{}"} },
			[]string{"10 plain attestation stop=false"}},
		{"a statement of another plugin", func(fx *gateFix) {
			m := manifestText("o/plain")
			fx.dist.plugins["o/plain"] = [2]string{m, strings.Replace(attest(m, ""), "o/plain@", "o/other@", 1)}
		}, []string{"10 plain attestation stop=false"}},
		{"a statement of another digest", func(fx *gateFix) {
			fx.dist.plugins["o/plain"] = [2]string{manifestText("o/plain"), attest(manifestText("o/plain", "title: u"), "")}
		}, []string{"10 plain attestation stop=false"}},
		{"a statement that omits a definition version", func(fx *gateFix) {
			fx.dist.add(manifestText("o/user", "uses: [{key: toy.store, major: 0, as: need}]", `requires: {pluginApi: "0.1", definitions: {toy: ["0.1"]}}`), "")
		}, []string{"10 user attestation stop=false"}},
		{"a statement that names another definition version", func(fx *gateFix) {
			fx.dist.add(manifestText("o/user", "uses: [{key: toy.store, major: 0, as: need}]", `requires: {pluginApi: "0.1", definitions: {toy: ["0.1"]}}`),
				`{"toy": {"version": "0.2"}}`)
		}, []string{"10 user attestation stop=false"}},
		{"a statement that lacks the suite of a definition provided", func(fx *gateFix) {
			fx.dist.add(manifestText("o/prov", "provides: [{key: toy.store, major: 0}]", `requires: {pluginApi: "0.1", definitions: {toy: ["0.2"]}}`),
				`{"toy": {"version": "0.2"}}`)
		}, []string{"10 prov attestation stop=false"}},
		// Decision 55: an attestation passes when it names the served revision.
		{"a statement of suite revision 0 for a definition served at 1", func(fx *gateFix) {
			fx.dist.add(manifestText("aiops/echo", "instantiable: true", echoRegisters, echoRequires), `{"echoers": {"version": "0.2", "suite": 0}}`)
		}, []string{"10 pack:e1 attestation stop=false"}},
		{"a statement of a positive suite revision for a definition served at 0", func(fx *gateFix) {
			fx.dist.add(manifestText("o/prov", "provides: [{key: toy.store, major: 0}]", `requires: {pluginApi: "0.1", definitions: {toy: ["0.2"]}}`),
				`{"toy": {"version": "0.2", "suite": 7}}`)
		}, []string{"10 prov attestation stop=false"}},
		{"a pack's statement of a stale suite revision of a registry it feeds", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) {
				a.Record.Attestation = art("acme/pack@0.1.0", hexA, `{"echoers": {"version": "0.2", "suite": 0}}`, `, "scenario": {"name": "echo", "version": 1, "halves": ["kernel"]}`)
			})
		}, []string{"10 pack:e1 attestation stop=false"}},
		{"a pack's statement that lacks the suite of a registry it feeds", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) {
				a.Record.Attestation = art("acme/pack@0.1.0", hexA, `{"echoers": {"version": "0.2"}}`, `, "scenario": {"name": "echo", "version": 1, "halves": ["kernel"]}`)
			})
		}, []string{"10 pack:e1 attestation stop=false"}},
		{"a pack's statement with no scenario", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) { a.Record.Attestation = art("acme/pack@0.1.0", hexA, echoAttested, "") })
		}, []string{"10 pack:e1 attestation stop=false"}},
		{"a pack's statement of another digest", func(fx *gateFix) {
			fx.art("acme/pack", func(a *Artifact) { a.Record.Attestation = art("acme/pack@0.1.0", hexC, echoAttested, "") })
		}, []string{"10 pack:e1 attestation stop=false"}},
		// ADR-020 decisions 9 and 10: the signed manifest holds statements for first-party
		// and test-distribution entries only; the install record of a third-party
		// in-process artifact is its attestation.
		{"a third-party in-process entry with no statement in the signed manifest", func(fx *gateFix) {
			fx.dist.plugins["acme/echoer"] = [2]string{fx.dist.plugins["acme/echoer"][0], "-"}
		}, nil},
		{"a third-party in-process entry with no statement anywhere", func(fx *gateFix) {
			fx.dist.plugins["acme/echoer"] = [2]string{fx.dist.plugins["acme/echoer"][0], "-"}
			fx.art("acme/echoer", func(a *Artifact) { a.Record.Attestation = nil })
		}, []string{"10 echoer:e2 attestation stop=false"}},
		{"an in-process artifact that pins another module than the binary runs", func(fx *gateFix) {
			fx.in.Tie["acme/echoer"] = Tie{Module: GoModule{Path: testModule, Version: "v0.2.0", Sum: sumA}}
		}, []string{"10 echoer:e2 attestation stop=false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newGateFix()
			tc.edit(fx)
			g := fx.run(t)
			got, want := slices.Sorted(slices.Values(gateLines(g))), slices.Sorted(slices.Values(tc.want))
			if !equalLines(got, want) || len(openLines(g)) > 0 {
				t.Fatalf("failures\n got %q\nwant %q\nopen %q", got, want, openLines(g))
			}
			for _, f := range slices.Concat(g.Slots[CheckTrust-1].Fails, g.Slots[CheckAttestation-1].Fails) {
				if !strings.Contains(f.Reason, "row ") && !strings.Contains(f.Row, "/") { // an artifact none of whose rows was inserted
					t.Errorf("reason %q names no row", f.Reason)
				}
			}
		})
	}
}

// withRuntimes adds the runtimes in which the suites ran, the JSON list list, to the
// predicate of the statement st.
func withRuntimes(st, list string) string {
	return strings.TrimSuffix(st, "}}") + `, "runtimes": ` + list + "}}"
}

// Check 10 holds the runtimes in which the suites of a statement ran to the runtimes
// that the manifest of its subject lists (ADR-020 decision 42): a statement with no list,
// and one whose list lacks a runtime of the manifest, are denied at plugin install, plugin
// gate --against, profile render and boot, on a plugin of the module table, an installed
// in-process artifact and a remote artifact alike. A pack's statement carries none.
func TestCheck10ReadsTheRuntimesOfAStatement(t *testing.T) {
	entries := []Entry{EntryInstall, EntryOffline, EntryRender, EntryBoot}
	plain := manifestText("o/plain")
	bare := statementOf("o/plain@0.1.0", strings.TrimPrefix(digestOf([]byte(plain)), "sha256:"), "{}", "") // no list
	for _, c := range []struct {
		name string
		edit func(fx *gateFix)
		row  string // the row that check 10 denies, "" for none
	}{
		{"the runtimes of the manifest", func(fx *gateFix) {
			fx.dist.plugins["o/plain"] = [2]string{plain, withRuntimes(bare, `["inproc"]`)}
			fx.art("acme/echoer", func(a *Artifact) {
				a.Record.Attestation = []byte(withRuntimes(statementOf("acme/echoer@0.1.0", hexB, echoAttested, ""), `["inproc"]`))
			})
		}, ""},
		{"a statement with no list", func(fx *gateFix) { fx.dist.plugins["o/plain"] = [2]string{plain, bare} }, "plain"},
		{"a list that lacks the runtime", func(fx *gateFix) {
			fx.dist.plugins["o/plain"] = [2]string{plain, withRuntimes(bare, `["remote"]`)}
		}, "plain"},
		{"an artifact with no list", func(fx *gateFix) {
			fx.art("acme/echoer", func(a *Artifact) {
				a.Record.Attestation = []byte(statementOf("acme/echoer@0.1.0", hexB, echoAttested, ""))
			})
		}, "echoer:e2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, entry := range entries {
				fx := newGateFix()
				fx.in.Entry = entry
				c.edit(fx)
				g := fx.run(t)
				for _, row := range []string{"plain", "echoer:e2", "pack:e1"} {
					r := g.Result(CheckAttestation, row)
					if denied := r.Status == StatusFail; denied != (row == c.row) || denied && !strings.Contains(r.Reason, "ADR-020 decision 42") {
						t.Errorf("%s at %s: check 10 on %s gives %+v", c.name, entry, row, r)
					}
				}
			}
		})
	}
	for _, c := range []struct {
		name, list string
		denied     bool
	}{{"a remote artifact listing remote", `["remote"]`, false}, {"a remote artifact with no list", "", true},
		{"a remote artifact listing inproc", `["inproc"]`, true}} {
		t.Run(c.name, func(t *testing.T) {
			for _, entry := range entries {
				fx := newRemoteFix(remoteText("acme/echo"))
				st := statementOf("acme/echo@0.1.0", strings.TrimPrefix(fx.digest, "sha256:"), "{}", "")
				if c.list != "" {
					st = withRuntimes(st, c.list)
				}
				fx.home["verified/"+strings.Replace(fx.digest, ":", "-", 1)+"/attestation.json"].Data = []byte(st)
				got := slotFails(fx.gateAt(t, entry), CheckAttestation, "echo:e1")
				if c.denied != (len(got) == 1 && strings.Contains(got[0], "ADR-020 decision 42")) || !c.denied && len(got) > 0 {
					t.Errorf("%s at %s: check 10 gives %q", c.name, entry, got)
				}
			}
		})
	}
}

// The denial of check 10 for an in-process artifact that pins other code than the binary
// runs names both modules with their sums, which the clause compares (ADR-020 decision
// 12).
func TestGateNamesBothModulesOfATieDenial(t *testing.T) {
	fx := newGateFix()
	other := "h1:" + strings.Repeat("A", 43) + "="
	fx.art("acme/echoer", func(a *Artifact) { a.Record.Module = &GoModule{Path: testModule, Version: "v0.1.0", Sum: sumA} })
	fx.in.Tie["acme/echoer"] = Tie{Module: GoModule{Path: testModule, Version: "v0.2.0", Sum: other}}
	r := fx.run(t).Result(CheckAttestation, "echoer:e2")
	if r.Status != StatusFail || !strings.Contains(r.Reason, "pins "+testModule+" v0.1.0 "+sumA) || !strings.Contains(r.Reason, "runs "+testModule+" v0.2.0 "+other) {
		t.Fatalf("Result(10, echoer:e2) = %+v", r)
	}
}

// Check 5 denies an artifact with no module whose id is under a reserved owner unless its
// signer is the release key the binary carries (ADR-048 decision 14), which signs the packs
// under contrib/ and none under aiops/ (ADR-067 decision 20).
func TestGateReservedOwners(t *testing.T) {
	for _, tc := range []struct {
		id, release string
		reserved    bool
	}{
		{"aiops/pack", "", true},
		{"contrib/pack", "another key", true},
		{"aiops/pack", keyP256ID, false},
		{"acme/pack", "", false},
	} {
		fx := newGateFix()
		fx.reserve(tc.id)
		fx.in.ReleaseKey = tc.release
		f, denied := fx.run(t).Denial("pack:e1")
		if got := strings.Contains(f.Reason, "ADR-048 decision 14"); got != tc.reserved || denied != (tc.id != "acme/pack") || denied && f.Check != CheckTrust {
			t.Errorf("%s with the release key %q: denied %v by %+v", tc.id, tc.release, denied, f)
		}
	}
}

// The release key signs the data packs under contrib/, which no entry of trust.yaml names: check 5
// admits one whose recorded signer is that key, with no signer listed, and what its index requires
// holds for it too. A pack under aiops/ has no such signer (ADR-067 decision 20; ADR-020 decision 49).
func TestGateAdmitsAContribPackOfTheReleaseKey(t *testing.T) {
	for _, tc := range []struct{ id, release, index, want string }{
		{"contrib/pack", keyP256ID, "", ""},
		{"contrib/pack", "another key", "", "is not the release key the binary carries"},
		{"contrib/pack", keyP256ID, "gone", "which indexes of trust.yaml does not name"},
		{"aiops/pack", keyP256ID, "", "is under aiops/"},
	} {
		fx := newGateFix()
		fx.reserve(tc.id)
		fx.trust.Signers = nil
		fx.in.ReleaseKey = tc.release
		fx.art(tc.id, func(a *Artifact) { a.Record.Index = tc.index })
		f, denied := fx.run(t).Denial("pack:e1")
		if denied != (tc.want != "") || denied && (f.Check != CheckTrust || !strings.Contains(f.Reason, tc.want)) {
			t.Errorf("%+v: denied %v by %+v", tc, denied, f)
		}
	}
}

// A group clash leaves the artifact out, names it, the group's id and check 8, and keeps
// the row composed before it (ADR-047 decision 6). The artifact is a row of the result,
// so a live generation lists it among the denied rows.
func TestGateGroupClashIsNamed(t *testing.T) {
	fx := newGateFix()
	fx.bundles["b"] = rows("id: pack, plugin: o/plain")
	g := fx.run(t)
	want := `warning: the installed artifact acme/pack is left out: gate check 8 (Layer rules), rule group-clash: the group "pack" of the installed artifact acme/pack takes the id of a row composed before it or of the loader's row, so none of its rows is inserted (ADR-047 decision 6)`
	if d := (Admission{Gate: g}).Diagnostics(); !slices.Contains(d, want) || g.Result(CheckLayerRules, "acme/pack").Status != StatusFail ||
		g.Result(CheckLayerRules, "pack").Status != StatusPass {
		t.Fatalf("%q", d)
	}
}

// signedEchoer makes acme/echoer listen on toy/signed, a hook of the signed class.
func (fx *gateFix) signedEchoer() {
	m := manifestText("acme/echoer", echoRegisters, "hooks: [{hook: toy/signed, stage: default}]",
		`requires: {pluginApi: "0.1", definitions: {echoers: ["0.2"], toy: ["0.2"]}}`)
	defs := `{"echoers": {"version": "0.2", "suite": 1, "halves": ["obligations", "guard"]}, "toy": {"version": "0.2"}}`
	fx.dist.add(m, defs)
	fx.art("acme/echoer", func(a *Artifact) {
		a.Kept.Manifest, a.Record.Attestation = []byte(m), []byte(statementOf("acme/echoer@0.1.0", hexB, defs, inprocRan))
	})
}

// Each entry point evaluates the clauses its inputs decide and reports each other as
// not evaluated, with the reason (ADR-060 decision 17): the whole check, a clause of
// it, or, for the signed clause where no signer is recorded, the row it would judge
// (ADR-020 decision 30, reading 3). Checks 3 and 9 leave the clauses that need a
// connection or a profile with tenants, and dist build both whole (ADR-063 decision 16).
// An entry point given no module tie reports the tie clauses of checks 5 and 10 as not
// evaluated.
func TestGateEntryPoints(t *testing.T) {
	for _, tc := range []struct {
		entry   Entry
		noTie   bool
		skipped []int    // checks not evaluated at all
		clauses []string // "<check> <clause>" not evaluated
		open    []string
	}{
		{EntryBuild, true, []int{3, 4, 5, 8, 9, 10}, []string{"7 signed"}, []string{"7 user signed-class open"}},
		{EntryCheck, false, []int{4, 6}, []string{"3 digest", "3 registrations", "5 module", "5 signer", "7 signed", "9 profile"},
			[]string{"5 echoer:e2 signer open", "5 pack:e1 signer open", "7 user signed-class open"}},
		{EntryOffline, false, []int{4, 5, 6}, []string{"3 digest", "3 registrations", "7 signed", "9 profile"}, []string{"7 user signed-class open"}},
		{EntryInstall, false, []int{6}, []string{"3 digest", "3 registrations", "5 module", "9 profile"}, nil},
		{EntryInstallUsed, false, nil, []string{"3 digest", "3 registrations", "9 profile"}, nil},
		{EntryInstallUsed, true, nil, []string{"3 digest", "3 registrations", "5 tie", "9 profile", "10 tie"}, nil},
		{EntryBoot, false, nil, []string{"3 digest", "3 registrations", "9 profile"}, nil},
		{EntryRender, true, nil, []string{"3 digest", "3 registrations", "5 tie", "9 profile", "10 tie"}, nil},
	} {
		t.Run(string(tc.entry), func(t *testing.T) {
			fx := newGateFix()
			fx.dist.add(manifestText("o/user", "uses: [{key: toy.secret, major: 0, as: need}]", `requires: {pluginApi: "0.1", definitions: {toy: ["0.1"]}}`),
				`{"toy": {"version": "0.1"}}`)
			fx.dist.bindings = "{consumers: {toy.secret: [o/user]}}"
			fx.in.Entry = tc.entry
			if tc.noTie {
				fx.in.Tie = nil
			}
			g := fx.run(t)
			var clauses []string
			for _, s := range g.Slots {
				skipped := slices.Contains(tc.skipped, s.N)
				if s.Evaluated == skipped || !s.Evaluated && s.Reason == "" {
					t.Errorf("check %d: evaluated %v, reason %q", s.N, s.Evaluated, s.Reason)
				}
				for _, c := range s.Clauses {
					name, why, _ := strings.Cut(c, ": ")
					clauses = append(clauses, fmt.Sprintf("%d %s", s.N, name))
					if why == "" {
						t.Errorf("clause %q has no reason", c)
					}
				}
			}
			if !equalLines(clauses, tc.clauses) || !equalLines(openLines(g), tc.open) {
				t.Fatalf("clauses %q, open %q", clauses, openLines(g))
			}
			if len(tc.open) > 0 {
				if p := partial(g.Slots[CheckKeyHookClass-1]); !strings.Contains(p, "1 row results not evaluated") {
					t.Errorf("dump of check 7: %q", p)
				}
				if r := g.Result(CheckKeyHookClass, "user"); r.Status != StatusNotEvaluated || !strings.Contains(r.Reason, "reading 3") {
					t.Errorf("Result(7, user) = %+v", r)
				}
			}
			if r := g.Result(CheckAttestation, "plain"); slices.Contains(tc.skipped, CheckAttestation) != (r.Status == StatusNotEvaluated) || g.Entry != tc.entry {
				t.Errorf("Result(10, plain) = %+v at %s", r, g.Entry)
			}
		})
	}
}

// Install, plugin check and plugin gate --against compose the artifact's rows disabled,
// and boot holds them disabled until plugin enable: the gate evaluates the artifact on
// every row its bundle inserted, enabled or not (ADR-060 decision 17). A disabled row
// that no artifact inserted runs no code, and only check 8, which runs on every row,
// evaluates it; Result says so for the others.
func TestGateEvaluatesDisabledArtifactRows(t *testing.T) {
	for _, tc := range []struct {
		entry Entry
		want  []string
	}{
		{EntryInstall, []string{"2 pack:e1 unserved-definition stop=false", "5 pack:e1 signer stop=false", "10 pack:e1 attestation stop=false"}},
		{EntryOffline, []string{"2 pack:e1 unserved-definition stop=false", "10 pack:e1 attestation stop=false"}},
		{EntryBoot, []string{"2 pack:e1 unserved-definition stop=false", "5 pack:e1 signer stop=false", "10 pack:e1 attestation stop=false"}},
	} {
		t.Run(string(tc.entry), func(t *testing.T) {
			fx := newGateFix()
			fx.in.Entry, fx.disabled = tc.entry, true
			fx.bundles["b"] += "    - {id: off, plugin: o/plain, enabled: false}\n"
			fx.art("acme/pack", func(a *Artifact) {
				a.Kept.Manifest = []byte(strings.Replace(packManifestText("acme/pack"), `["0.2"]`, `["0.9"]`, 1))
				a.Record.Signer, a.Record.Attestation = Unsigned, nil
			})
			g := fx.run(t)
			if got := gateLines(g); !equalLines(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(tc.want))) || g.Pass {
				t.Fatalf("failures %q, pass %v", got, g.Pass)
			}
			if r := g.Result(CheckAttestation, "pack:e1"); r.Status != StatusFail {
				t.Errorf("Result(10, pack:e1) = %+v", r)
			}
			if r := g.Result(CheckManifest, "off"); r.Status != StatusNotEvaluated || !strings.Contains(r.Reason, "disabled") {
				t.Errorf("Result(1, off) = %+v", r)
			}
			if r := g.Result(CheckLayerRules, "off"); r.Status != StatusPass {
				t.Errorf("Result(8, off) = %+v", r)
			}
		})
	}
}

// Install of in-process code before the rebuild evaluates the artifact: its rows are
// judged on its own manifest, check 7 included, and the module clause of check 5 is not
// evaluated, so a valid artifact passes and install answers rebuild-required (ADR-060
// decision 17). After dist use, and at boot, a plugin the module table does not hold
// fails that clause.
func TestGateInstallBeforeTheRebuild(t *testing.T) {
	secret := func(fx *gateFix) {
		m := manifestText("acme/echoer", echoRegisters, "uses: [{key: toy.secret, major: 0, as: need}]",
			`requires: {pluginApi: "0.1", definitions: {echoers: ["0.2"], toy: ["0.2"]}}`)
		fx.dist.bindings = "{consumers: {toy.secret: [o/user]}}"
		fx.art("acme/echoer", func(a *Artifact) {
			a.Kept.Manifest = []byte(m)
			a.Record.Attestation = []byte(statementOf("acme/echoer@0.1.0", hexB,
				`{"echoers": {"version": "0.2", "suite": 1, "halves": ["obligations", "guard"]}, "toy": {"version": "0.2"}}`, inprocRan))
		})
	}
	for _, tc := range []struct {
		name  string
		entry Entry
		edit  func(fx *gateFix)
		want  []string
		open  []string
	}{
		{"a valid artifact", EntryInstall, nil, nil, []string{"5 echoer:e2 module open"}},
		{"an artifact outside a consumer binding", EntryInstall, secret,
			[]string{"7 echoer:e2 consumer-binding stop=false", "7 echoer:e2 signed-class stop=false"}, []string{"5 echoer:e2 module open"}},
		{"after dist use", EntryInstallUsed, nil, []string{"5 echoer:e2 module stop=false"}, nil},
		{"at boot", EntryBoot, nil, []string{"5 echoer:e2 module stop=false"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newGateFix()
			fx.in.Entry, fx.disabled, fx.unbuilt = tc.entry, true, "acme/echoer"
			delete(fx.dist.plugins, fx.unbuilt)
			if tc.edit != nil {
				tc.edit(fx)
			}
			g := fx.run(t)
			got := slices.Sorted(slices.Values(gateLines(g)))
			if !equalLines(got, tc.want) || !equalLines(openLines(g), tc.open) || g.Pass != (len(tc.want) == 0) {
				t.Fatalf("failures %q, open %q, pass %v", got, openLines(g), g.Pass)
			}
			if r := g.Result(CheckTrust, "echoer:e2"); tc.open != nil && (r.Status != StatusNotEvaluated || !strings.Contains(r.Reason, "rebuild-required")) {
				t.Errorf("Result(5, echoer:e2) = %+v", r)
			}
		})
	}
}

// A row of an installed in-process plugin that no artifact bundle inserted, such as one
// an operator layer adds, is judged on the record that install made for its plugin id
// as a row the bundle inserted is: check 5 on its signer and check 10 on the module tie
// (ADR-020 decision 12).
func TestGateJudgesARowWithNoOriginOnItsPluginsArtifact(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(fx *gateFix)
		want []string
	}{
		{"clean", func(*gateFix) {}, nil},
		{"another module than the binary runs", func(fx *gateFix) {
			fx.in.Tie["acme/echoer"] = Tie{Module: GoModule{Path: testModule, Version: "v0.2.0", Sum: sumA}}
		}, []string{"10 direct attestation stop=false", "10 echoer:e2 attestation stop=false"}},
		{"a signer outside trust.yaml", func(fx *gateFix) { fx.trust.Signers[0].IDs = []string{"beta/*"} },
			[]string{"5 direct signer stop=false", "5 echoer:e2 signer stop=false", "5 pack:e1 signer stop=false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newGateFix()
			fx.bundles["b"] += "    - {id: direct, plugin: acme/echoer}\n"
			tc.edit(fx)
			got := slices.Sorted(slices.Values(gateLines(fx.run(t))))
			if !equalLines(got, slices.Sorted(slices.Values(tc.want))) {
				t.Fatalf("failures %q", got)
			}
		})
	}
}

func TestLicensed(t *testing.T) {
	for e, want := range map[string]bool{
		"MIT": true, "Apache-2.0 AND MIT": true, "GPL-2.0-only": false, "GPL-2.0-or-later OR BSD-3-Clause": true,
		"(MIT OR GPL-2.0-only) AND ISC": true, "MIT AND (GPL-2.0-only OR LGPL-2.1-only)": false, "GPL-2.0+": false,
		"": false, "MIT AND": false, "LicenseRef-x": false,
		// Every licence that L7 allows, PostgreSQL among them (register exception item of
		// 2026-11-26).
		"PostgreSQL": true, "PostgreSQL AND MIT": true, "Unicode-DFS-2016": true, "Unicode-3.0": true, "BlueOak-1.0.0": true,
		"Zlib": true, "0BSD": true, "BSD-2-Clause": true,
	} {
		if got := Licensed(e, nil); got != want {
			t.Errorf("Licensed(%q) = %v", e, got)
		}
	}
	if !Licensed("LicenseRef-x OR GPL-3.0-only", []string{"LicenseRef-x"}) {
		t.Error("an accepted id is refused")
	}
}

// An admitted row that uses a deprecated major gets a warning, never a denial
// (08-profiles-roadmap-adrs.md:510; ADR-060 decision 9, owner answer of 2026-11-25): at
// boot and profile render as a diagnostic, at the other entry points in the reason of
// check 2's pass. A row that another check denies gets none.
func TestGateWarnsOfADeprecatedMajor(t *testing.T) {
	fx := newGateFix()
	fx.dist.definitions = strings.Replace(servedDefs, `{echoers: [{version: "0.2",`,
		`{echoers: [{version: "0.2", deprecated: {since: "0.2.0", removeNotBefore: "2027-06-01", successor: v1},`, 1)
	fx.art("acme/echoer", func(a *Artifact) { a.Err = &Error{Rule: RuleKept, Msg: "x"} })
	g := fx.run(t)
	if f, denied := g.Denial("pack:e1"); denied || len(g.Slots[CheckDefinitions-1].Fails) > 0 {
		t.Fatalf("a deprecated major denies: %+v", f)
	}
	var rows []string
	for _, w := range g.Warnings {
		rows = append(rows, w.Row)
		for _, s := range []string{"echoers 0.2", "deprecated since 0.2.0", "not before 2027-06-01", "successor is v1"} {
			if w.Check != CheckDefinitions || w.Rule != RuleDeprecated || !strings.Contains(w.Reason, s) {
				t.Errorf("warning %+v: want check 2, rule %s and %q", w, RuleDeprecated, s)
			}
		}
	}
	if !slices.Equal(slices.Compact(rows), []string{"pack:e1"}) {
		t.Errorf("warned rows %v: want pack:e1 alone, since check 5 denies echoer:e2 and the other rows use no deprecated major", rows)
	}
	if d := (Admission{Gate: g}).Diagnostics(); !slices.ContainsFunc(d, func(l string) bool {
		return strings.HasPrefix(l, `warning: row "pack:e1" uses a deprecated major: gate check 2`)
	}) {
		t.Errorf("the diagnostics hold no warning of pack:e1:\n%s", strings.Join(d, "\n"))
	}
	v := verdictOf(g, map[string]bool{"pack:e1": true}, false)
	if !slices.ContainsFunc(v.Clauses, func(c launch.Clause) bool {
		return c.Check == CheckDefinitions && c.Outcome == launch.OutcomePass && strings.Contains(c.Reason, "deprecated since 0.2.0")
	}) {
		t.Errorf("the verdict %+v: want check 2 to pass with the warning as its reason", v.Clauses)
	}
}

// The distribution's bindings are the release's with each entry a site added.
func TestDistributionBindingsMergeTheSite(t *testing.T) {
	d := Distribution{
		Release: DistManifest{Providers: []Binding{{Key: "a", Plugins: []string{"o/x"}}}, SealedHooks: []HookListeners{{Hook: "h", Plugins: []string{"o/x"}}},
			RequiredKeys: []string{"a"}, RequiredRows: []string{"r"}},
		Site: DistManifest{Providers: []Binding{{Key: "a", Plugins: []string{"o/y"}}, {Key: "b", Plugins: []string{"o/y"}}},
			Consumers: []Binding{{Key: "c", Plugins: []string{"o/y"}}}, SealedHooks: []HookListeners{{Hook: "h", Plugins: []string{"o/y"}}},
			RequiredKeys: []string{"b"}},
	}
	got := d.Bindings()
	want := DistManifest{Providers: []Binding{{Key: "a", Plugins: []string{"o/x", "o/y"}}, {Key: "b", Plugins: []string{"o/y"}}},
		Consumers: []Binding{{Key: "c", Plugins: []string{"o/y"}}}, SealedHooks: []HookListeners{{Hook: "h", Plugins: []string{"o/x", "o/y"}}},
		RequiredKeys: []string{"a", "b"}, RequiredRows: []string{"r"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

// Check 1 holds a definition-owned entry to the name that the definition fixes and to the
// namespace that the code of the plugin refers to (ADR-064 decision 26).
func TestDefinitionOwnedEntryIsHeldToTheDefinition(t *testing.T) {
	entry := func(change ...string) string { return strings.NewReplacer(change...).Replace(ownedEntry("events")) }
	code := func(entries ...any) ModuleTable {
		return ModuleTable{"acme/stateful": {ID: "acme/stateful", Durable: launch.Durable{Entries: entries}}}
	}
	same := map[string]any{"kind": "definitionOwned", "key": "events", "name": "events_outbox", "version": int64(1), "digest": strings.Repeat("a", 64)}
	other := maps.Clone(same)
	other["digest"] = strings.Repeat("b", 64)
	later := maps.Clone(same)
	later["version"] = int64(2)
	for _, c := range []struct {
		name  string
		entry string
		mods  ModuleTable
		want  string // none when empty
	}{
		{"as the code declares it", entry(), code(same), ""},
		{"with no code to read", entry(), nil, ""},
		{"another name", entry("events_outbox", "events_other"), nil, `fixes "events_outbox"`},
		{"a key that owns no namespace", ownedEntry("other"), nil, `"other" owns no namespace`},
		{"another digest", entry(), code(other), "differs from the one that the code declares"},
		{"another version", entry(), code(later), "differs from the one that the code declares"},
		{"code that declares none", entry(), code([]any{}...), "differs from the one that the code declares"},
	} {
		m := durablePlug(c.entry)
		m.Provides = append(m.Provides, ManifestKey{Key: "events", Major: 0}, ManifestKey{Key: "other", Major: 0})
		res := runDurableClause(t, m, c.mods)
		if c.want == "" && len(res) != 0 || c.want != "" && !containsReason(res, c.want) {
			t.Errorf("%s: %+v, want %q", c.name, res, c.want)
		}
	}
}

// remoteDurable returns the manifest of the remote plugin acme/echo with the durable
// entries, once the reader takes it.
func remoteDurable(t testing.TB, entries ...string) string {
	t.Helper()
	m := remoteText("acme/echo", "durable: ["+strings.Join(entries, ", ")+"]")
	if _, err := ReadManifest("plugin.yaml", []byte(m), ManifestStrict); err != nil {
		t.Fatal(err)
	}
	return m
}

// remoteDurableDenials returns, by entry point, what the gate denies of the remote plugin
// acme/echo with the durable entries: plugin check, plugin gate --against and install
// through the toolbox, as their commands ask it, and boot and profile render on a home that
// holds the artifact. Each denial is "<check> <reason>".
func remoteDurableDenials(t *testing.T, entries ...string) map[Entry][]string {
	t.Helper()
	remoteDurable(t, entries...)
	return remoteDenials(t, "durable: ["+strings.Join(entries, ", ")+"]")
}

// remoteDenials is remoteDurableDenials for the lines set of the manifest.
func remoteDenials(t *testing.T, set ...string) map[Entry][]string {
	t.Helper()
	b := newBox(t)
	b.extra["clean/profiles/p/profile.yaml"] = &fstest.MapFile{Data: []byte("bundles: [b]")}
	b.extra["clean/bundles/b/bundle.yaml"] = &fstest.MapFile{Data: []byte(boxBundle)}
	tb := b.start(t, nil)
	man, _, att, digest := artifact("acme/echo", append([]string{"runtimes: [remote]", "requires: {remoteProtocol: [0], definitions: {}}"}, set...)...)
	own := []byte("- insert:\n    - {id: e1, plugin: acme/echo, roles: [api], enabled: false}\n")
	out := map[Entry][]string{}
	for _, q := range []launch.GateRequest{
		{Entry: string(EntryCheck), Manifest: man, Bundle: own, Attestation: att, Digest: digest, Signer: "throwaway"},
		{Entry: string(EntryOffline), Manifest: man, Bundle: own, Attestation: att, Digest: digest, Against: b.opt.Signed},
		{Entry: string(EntryInstall), Manifest: man, Bundle: own, Attestation: att, Digest: digest, Signer: Unsigned, Home: "/x/clean", Profile: "p"},
	} {
		v, err := tb.Gate(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		out[Entry(q.Entry)] = []string{}
		for _, c := range v.Clauses {
			if c.Outcome == launch.OutcomeDeny && c.Check != CheckTrust { // the home of the install trusts no signer
				out[Entry(q.Entry)] = append(out[Entry(q.Entry)], fmt.Sprint(c.Check, " ", c.Reason))
			}
		}
	}
	for _, entry := range []Entry{EntryBoot, EntryRender} {
		out[entry] = []string{}
		for _, s := range newRemoteFix(remoteText("acme/echo", set...)).gateAt(t, entry).Slots {
			for _, f := range s.Fails {
				out[entry] = append(out[entry], fmt.Sprint(f.Check, " ", f.Reason))
			}
		}
	}
	return out
}

// The durable list of remote code holds a kv prefix, a blob prefix and a secret scope
// (ADR-064 decision 26), and every entry point of the gate that reads one admits it.
func TestRemoteDurableAdmitsThreeKinds(t *testing.T) {
	for entry, got := range remoteDurableDenials(t, "{kind: kv}", "{kind: blob}", "{kind: secretScope}") {
		if len(got) != 0 {
			t.Errorf("at %s: %q", entry, got)
		}
	}
}

// Check 9 refuses any other kind in the durable list of remote code and names it, at every
// entry point that reads one. The clauses of checks 1 and 7 on a schema, a sidecar and a
// definition-owned namespace are those of in-process code (ADR-064 decision 26).
func TestCheck9RefusesRemoteSchemaAndJobKinds(t *testing.T) {
	for _, c := range []struct{ entry, kind string }{
		{`{kind: schema, version: 1, migrator: false, migrations: [{kind: expand, version: 1}], catalog: "` + strings.Repeat("a", 64) + `", platformTables: []}`, "schema"},
		{`{kind: schema, version: 1, migrator: true, line: main, migrations: [{kind: contract, version: 1}], catalog: "` + strings.Repeat("a", 64) + `", platformTables: [t]}`, "schema"},
		{"{kind: jobKind, name: work, class: reconcile}", "jobKind work"},
		{ownedEntry("events"), "definitionOwned events_outbox"},
		{"{kind: sidecar, name: engine}", "sidecar engine"},
		{"{kind: external, name: backend}", "external backend"},
	} {
		for entry, got := range remoteDurableDenials(t, "{kind: kv}", c.entry) {
			if len(got) != 1 || !strings.HasPrefix(got[0], "9 ") || !strings.Contains(got[0], "durable holds "+c.kind+":") {
				t.Errorf("%s at %s: %q, want one denial of check 9 that names it", c.kind, entry, got)
			}
		}
	}
}

// Remote code that uses a store declares the kind of state that it keeps there, or no
// registry names the state and a purge finds none on record (ADR-048, its note of 2026-12-23
// on the callbacks of S3).
func TestCheck9RefusesStateThatRemoteCodeDoesNotDeclare(t *testing.T) {
	for key, kind := range map[string]string{"kv": "kv", "blob": "blob", "secrets": "secretScope"} {
		uses, want := "uses: [{key: "+key+", major: 0, as: need}]", "uses "+key+", and durable holds no "+kind
		has := func(denials []string) bool {
			return slices.ContainsFunc(denials, func(d string) bool { return strings.HasPrefix(d, "9 ") && strings.Contains(d, want) })
		}
		without, with := remoteDenials(t, uses, "durable: []"), remoteDenials(t, uses, "durable: [{kind: "+kind+"}]")
		for entry, got := range without {
			if !has(got) {
				t.Errorf("%s at %s: %q, want check 9 to say %q", key, entry, got, want)
			}
		}
		for entry, got := range with {
			if has(got) {
				t.Errorf("%s at %s is refused with its kind declared: %q", key, entry, got)
			}
		}
	}
}

// A row of a locked remote plugin that is not under the group of its artifact has no
// origin, by which moduleTable tells one remote plugin from another, so admission refuses
// it and names it (ADR-064 decision 3). A required one stops the boot. The row that the
// bundle of the artifact inserted is admitted beside it, and a row of an installed
// in-process plugin that no bundle inserted stays admitted.
func TestRemoteRowOutsideItsGroupIsRefused(t *testing.T) {
	for _, required := range []bool{false, true} {
		for _, entry := range []Entry{EntryBoot, EntryRender} {
			fx := newRemoteFix(remoteText("acme/echo"))
			fx.home["bundles/b/bundle.yaml"].Data = []byte(rows("id: plain, plugin: o/plain", "id: prov, plugin: o/prov",
				fmt.Sprintf("id: stray, plugin: acme/echo, required: %v", required)))
			g := fx.gateAt(t, entry)
			if lines := gateLines(g); !slices.Equal(lines, []string{fmt.Sprintf("8 stray installed-artifact stop=%v", required)}) || g.Refused != required {
				t.Errorf("at %s, required %v: %q, refused %v", entry, required, lines, g.Refused)
				continue
			}
			if f, _ := g.Denial("stray"); !strings.Contains(f.Reason, `row "stray"`) || !strings.Contains(f.Reason, "acme/echo") || !strings.Contains(f.Reason, `group "echo"`) {
				t.Errorf("at %s: the denial %q does not name the row, the plugin and the group", entry, f.Reason)
			}
		}
	}
}

// A remote contributor to harnesses declares no network either, and one that lists no way out passes.
func TestReaches(t *testing.T) {
	registers, network := []ManifestKey{{launch.Fenced, 0}}, &ManifestCapabilities{Network: []string{"api.example.com"}}
	for _, c := range []struct {
		m    Manifest
		want int
	}{
		{Manifest{Registers: registers, Runtimes: []string{"inproc"}}, 0}, {Manifest{Registers: registers, Runtimes: []string{"remote"}, Capabilities: network}, 1},
		{Manifest{Registers: registers, Runtimes: []string{"inproc"}, Capabilities: network}, 0}, {Manifest{Runtimes: []string{"remote"}, Capabilities: network}, 0},
		{Manifest{Registers: registers, Runtimes: []string{"inproc", "remote"}, Capabilities: network, Uses: []ManifestUse{{Key: "dialer", As: "want"}}}, 2},
	} {
		if got := reaches(c.m); len(got) != c.want {
			t.Errorf("reaches(%+v) = %q, want %d reasons", c.m, got, c.want)
		}
	}
}
