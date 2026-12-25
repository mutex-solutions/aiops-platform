// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Rows of tenant scope (ADR-065 decisions 5, 8 and 17): what the launcher marks, what the
// graph and the plan make of a marked row, and the clauses of checks 8 and 9 that read the
// scope of a manifest.

const tenantMods = `
t/tenant: {scope: [tenant], needs: [sql.Bound, jobs], hooks: [{hook: h, stage: 0, name: default}]}
t/both: {scope: [process, tenant], needs: [sql]}
t/process: {scope: [process], provides: [jobs]}
t/trees: {scope: [process], provides: [tenantTrees]}
`

const tenantBundle = `- insert:
    - {id: top, plugin: t/tenant, roles: [api]}
    - id: g
      plugin: core:group
      roles: [api]
      inject: [late]
      config: [{id: in, plugin: t/tenant, roles: [api]}, {id: at, plugin: t/process, roles: [api]}]
    - {id: both, plugin: t/both, roles: [api]}
    - {id: off, plugin: t/tenant, roles: [api], enabled: false}
    - {id: other, plugin: t/tenant, roles: [worker]}
`

// compMods is comp on a module table, with the lines of profile.yaml after bundles.
func compMods(t testing.TB, mods ModuleTable, profile, bundle string, patches ...string) Composition {
	t.Helper()
	files := fstest.MapFS{"profiles/p/profile.yaml": {Data: []byte("bundles: [b]\n" + profile)}, "bundles/b/bundle.yaml": {Data: []byte(bundle)}}
	var ps []File
	for i, p := range patches {
		name := fmt.Sprintf("patch%d.yml", i+1)
		files[name] = &fstest.MapFile{Data: []byte(p)}
		ps = append(ps, File{FS: files, Path: name})
	}
	c, _, err := Compose(Sources{Profile: "p", Home: files, Bundles: files, Patches: ps}, Options{Modules: mods, Server: true})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The launcher marks a row whose plugin's manifest says scope: [tenant], and no other, in
// the row that reload gets and in the entry that the loader mounts at boot; the mark is
// not in the digest. A marked row is not mounted, so it is no node of the graph and no
// row of the role: it is listed apart, in the hook and schema dumps too.
func TestTheLauncherMarksRowsOfTenantScope(t *testing.T) {
	mods := mustMods(t, tenantMods)
	c := compMods(t, mods, "", tenantBundle)
	want := []string{"top", "g:in", "off", "other"}
	var marked, given, launched []string
	for _, r := range c.Rows {
		if r.Scoped {
			marked = append(marked, r.ID)
		}
	}
	for _, r := range entrySpecs(c) {
		if r.Scoped {
			given = append(given, r.ID)
		}
	}
	for _, r := range launchComposition(c).Rows {
		if r.Scoped {
			launched = append(launched, r.ID)
		}
	}
	if !slices.Equal(marked, want) || !slices.Equal(given, want) || !slices.Equal(launched, want) {
		t.Errorf("marked %q, given to the loader %q, to reload %q; want %q", marked, given, launched, want)
	}
	if plain := compMods(t, mustMods(t, strings.ReplaceAll(tenantMods, "scope: [tenant], ", "")), "", tenantBundle); plain.Digest != c.Digest {
		t.Error("the mark is in the digest")
	}
	if act := ActiveRows(c, []Role{RoleAPI}); act["top"] || act["g:in"] || !act["g"] || !act["g:at"] || !act["both"] {
		t.Errorf("ActiveRows = %v", act)
	}
	a := Admit(c, mods, DistManifest{}, []Role{RoleAPI})
	if !slices.Equal(a.Graph.Active, []string{"both", "g", "g:at"}) || !slices.Equal(a.Graph.Scoped, []string{"g:in", "top"}) {
		t.Errorf("the graph mounts %q and lists %q of tenant scope", a.Graph.Active, a.Graph.Scoped)
	}
	if s := RenderHooks(a); !strings.Contains(s, "plugin t/tenant row g:in of each tenant\n") || !strings.Contains(s, "plugin t/tenant row top of each tenant\n") || strings.Contains(s, "row off") {
		t.Errorf("the hook dump:\n%s", s)
	}
	if s := RenderConfigSchema(a); !strings.Contains(s, `"g:in"`) || !strings.Contains(s, `"top"`) || strings.Contains(s, `"off"`) {
		t.Errorf("the schema dump:\n%s", s)
	}
	if s := RenderDump(a); !strings.Contains(s, "row top plugin=t/tenant enabled=true required=false group=false roles=api scope=tenant\n") || strings.Contains(s, "row both plugin=t/both enabled=true required=false group=false roles=api scope") {
		t.Errorf("the dump:\n%s", s)
	}
}

// A row of a plugin that may run at both scopes runs at process scope, as one that every
// tenant shares, until the overlay of S4b needs the choice (ADR-065 decision 5; ADR-048
// decision 22). So it injects the process form of a key.
func TestAPluginOfBothScopesRunsAtProcessScope(t *testing.T) {
	c := compMods(t, mustMods(t, tenantMods), "", tenantBundle)
	r, _ := findRow(c, "both")
	if r.Scoped || !ActiveRows(c, nil)["both"] {
		t.Errorf("the row of a plugin of both scopes: %+v", r.Row)
	}
	if got := slotFails(Gate(c, mustMods(t, tenantMods), DistManifest{}), CheckLayerRules, "both"); len(got) != 0 {
		t.Errorf("check 8 denies it: %q", got)
	}
}

// What a row of tenant scope waits for at process scope is in the grouped warning: the
// trees that mount it, and each key that has no provider there, those of its groups among
// them, but no bound view, which only a tree has.
func TestAScopedRowWaitsForItsTrees(t *testing.T) {
	mods := mustMods(t, tenantMods)
	warned := func(bundle string) string {
		a := Admit(compMods(t, mods, "", bundle), mods, DistManifest{}, []Role{RoleAPI})
		return fmt.Sprint(a.Warnings, a.Errors)
	}
	if w := warned(rows("id: a, plugin: t/tenant, roles: [api]")); !strings.Contains(w, `"a" waits for jobs, tenantTrees`) {
		t.Errorf("with no trees: %s", w)
	}
	base := rows("id: a, plugin: t/tenant, roles: [api]", "id: j, plugin: t/process, roles: [api]", "id: t, plugin: t/trees, roles: [api]")
	if w := warned(base); w != "[] []" {
		t.Errorf("with all that it needs: %s", w)
	}
	if w := warned(base + "    - {id: g, plugin: core:group, roles: [api], config: [{id: in, plugin: t/tenant, roles: [api]}], inject: [late]}\n"); !strings.Contains(w, `"g:in" waits for late`) {
		t.Errorf("in a group that waits: %s", w)
	}
}

// The status lists the copies that are in the trees behind the rows of the process, each with
// what it waits for: its row's keys, those of the groups above it and the process key below a
// bound view, that have no provider. A copy of a row that the generation has not is left out.
func TestTheStatusListsTheCopies(t *testing.T) {
	mods := mustMods(t, tenantMods)
	g, _, _ := BuildGraph(compMods(t, mods, "", tenantBundle), mods, DistManifest{}, []Role{RoleAPI})
	got := rowStates(g, StateView{Rows: map[string]State{"g": StateActive, "g:at": StateActive, "both": StatePending, "@acme/top": StateActive, "@globex/top": StatePending,
		"@acme/g:in": StatePending, "@acme/off": StateActive, "@acme": StateActive}, Providers: map[string]bool{"jobs": true}, Held: map[string]string{"@globex/top": "why"}})
	want := []RowStatus{{ID: "@acme/g:in", State: StatePending, WaitsFor: []string{"late", "sql", tenantTreesKey}},
		{ID: "@acme/top", State: StateActive, WaitsFor: []string{"sql", tenantTreesKey}}, {ID: "@globex/top", State: StatePending, WaitsFor: []string{"sql", tenantTreesKey, "why"}}}
	if len(got) != 6 || !reflect.DeepEqual(got[3:], want) {
		t.Errorf("the status lists\n%+v, want behind the three rows of the process\n%+v", got, want)
	}
}

// A required row must be ACTIVE for the process to be ready, and a row of tenant scope has
// no fiber to be so: the profile is refused, and says why.
func TestARequiredRowOfTenantScopeIsRefused(t *testing.T) {
	mods := mustMods(t, tenantMods)
	a := Admit(compMods(t, mods, "", rows("id: a, plugin: t/tenant, roles: [api], required: true")), mods, DistManifest{}, []Role{RoleAPI})
	if !a.Refused() || !strings.Contains(fmt.Sprint(a.Errors), `required row "a" is of tenant scope`) {
		t.Errorf("refused %v: %v", a.Refused(), a.Errors)
	}
}

// A generation that changes a row of tenant scope mounts and restarts nothing at process
// scope, but its config is checked as that of any row it changes (ADR-059 decision 16).
func TestAChangedRowOfTenantScopeHasNoEffectHere(t *testing.T) {
	mods := mustMods(t, tenantMods)
	one := compMods(t, mods, "", rows("id: a, plugin: t/tenant, roles: [api]"))
	two := compMods(t, mods, "", rows("id: a, plugin: t/tenant, roles: [api], config: {x: 1}"))
	g, _, _ := BuildGraph(two, mods, DistManifest{}, nil)
	if p := Diff(one, two, g); len(p.Entries) != 1 || p.Entries[0].Action != ActionUpdate || p.Entries[0].Effect != EffectNone || len(p.Closure) != 0 {
		t.Errorf("the plan: %+v", p)
	}
	if changed, _ := changedRows(one, two, nil); !changed["a"] {
		t.Error("the config of the row is not checked")
	}
}

// Admit decodes the config of a row of tenant scope. One with a secret reference is each
// tenant's own, so no dry run asks for it: the verdict on each tree finds one that does
// not resolve (ADR-065 decisions 6 and 18). With no resolver composed, no tree could
// resolve it, and the generation is rejected.
func TestAdmitChecksTheConfigOfARowOfTenantScope(t *testing.T) {
	dec := ModuleEntry{ID: "t/dec", Module: "example.test/dec", Version: "v0.1.0", Scope: []string{"tenant"}, Plugin: kernel.Define(kernel.Plugin{ID: "t/dec",
		Decode: func(raw any) (any, error) {
			if m, _ := raw.(map[string]any); m["level"] != "x" {
				return nil, errors.New("level must be x")
			}
			return raw, nil
		},
		Apply: func(*kernel.Context, any) error { return errors.New("it has no fiber at process scope") }})}
	for _, tc := range []struct{ name, base, config, want string }{
		{"decodes", secretsRow, "{level: x}", ""},
		{"does not decode", secretsRow, "{level: low}", `row "a": config: level must be x`},
		{"a reference of the site", secretsRow, `{level: x, note: "${env:AIOPS_REF_A}"}`, ""},
		{"a reference of the site, does not decode", secretsRow, `{level: low, note: "${env:AIOPS_REF_A}"}`, `row "a": config: level must be x`},
		{"a secret that the process does not hold", secretsRow, `{level: x, note: "${secret:absent}"}`, ""},
		{"a secret and no resolver", "", `{level: x, note: "${secret:held}"}`, `row "a": config: ` + noResolver},
	} {
		s := newSecretRun(t, secretBase+tc.base, nil, dec).boot(t)
		_, err := s.pc().Admit(t.Context(), s.compose(t, secretBase+tc.base+"    - {id: a, plugin: t/dec, roles: [api], config: "+tc.config+"}\n"))
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: admit = %v, want %q", tc.name, err, tc.want)
		}
		s.end(t)
	}
}

// Check 8 denies a plugin of tenant scope that injects the process form of a key that has
// a bound form, by a need, a want or the inject of its row. The bound form, a key that has
// none and the inject of a group, which a copy only waits for (00-decisions.md §5.1), pass.
func TestGate8RefusesTheProcessFormInATenantPlugin(t *testing.T) {
	for _, key := range []string{"sql", "kv", "blob", "secrets", "audit", "sidecars", "tenants"} {
		mods := mustMods(t, strings.ReplaceAll(`
t/need: {scope: [tenant], needs: [KEY]}
t/want: {scope: [tenant], wants: [KEY]}
t/bound: {scope: [tenant], needs: [KEY.Bound, jobs]}
t/both: {scope: [process, tenant], needs: [KEY]}
`, "KEY", key))
		c := compMods(t, mods, "", rows("id: need, plugin: t/need, required: true, roles: [api]", "id: want, plugin: t/want, roles: [api]",
			"id: row, plugin: t/bound, inject: ["+key+"], roles: [api]", "id: bound, plugin: t/bound, roles: [api]", "id: both, plugin: t/both, roles: [api]",
			"id: off, plugin: t/need, enabled: false, roles: [api]",
			"id: g, plugin: core:group, inject: ["+key+"], roles: [api], config: [{id: in, plugin: t/bound, roles: [api]}]"))
		g := Gate(c, mods, DistManifest{})
		if got, want := gateLines(g), []string{"8 need process-form stop=true", "8 row process-form stop=false", "8 want process-form stop=false"}; !equalLines(got, want) {
			t.Errorf("%s: %q, want %q", key, got, want)
		}
		if f, _ := g.Denial("want"); !strings.Contains(f.Reason, "process form of "+key) || !strings.Contains(f.Reason, key+".Bound") {
			t.Errorf("%s: %q", key, f.Reason)
		}
	}
}

// A key that the copies in the trees provide would be one key of the process, with the value of
// whichever copy came first. So check 8 denies a plugin of tenant scope that provides one.
func TestGate8RefusesATenantPluginThatProvidesAKey(t *testing.T) {
	mods := mustMods(t, `
t/tenant: {scope: [tenant], provides: [mine]}
t/both: {scope: [process, tenant], provides: [mine]}
`)
	c := compMods(t, mods, "", rows("id: a, plugin: t/tenant, roles: [api]", "id: b, plugin: t/both, roles: [api]", "id: off, plugin: t/tenant, enabled: false, roles: [api]"))
	g := Gate(c, mods, DistManifest{})
	if got := gateLines(g); !equalLines(got, []string{"8 a tenant-provides stop=false"}) {
		t.Errorf("%q", got)
	}
	if f, _ := g.Denial("a"); !strings.Contains(f.Reason, "provides mine") {
		t.Errorf("%q", f.Reason)
	}
}

// Remote code injects no key: its callbacks run under the tenant of its connection, and
// check 9 refuses a bound view in its uses. So check 8 leaves a remote manifest of tenant
// scope alone, and its row is not marked while one instance serves every tenant.
func TestARemoteRowOfTenantScopeIsNotMarked(t *testing.T) {
	fx := newRemoteFix(remoteText("acme/echo", "scope: [tenant]", "uses: [{key: kv, major: 0, as: need}]", "durable: [{kind: kv}]", `requires: {remoteProtocol: [0], definitions: {kv: ["0.1"]}}`))
	fx.dist.definitions = strings.TrimSuffix(fx.dist.definitions, "}") + `, kv: [{version: "0.1", suite: 1, remote: callback, classes: {kv: {provider: open, consumer: open}}}]}`
	fx.attest(`{"kv": {"version": "0.1"}}`)
	a, _ := fx.admit(t)
	if r, _ := findRow(a.Admitted, "echo:e1"); r.Scoped || !r.Enabled || len(gateLines(a.Gate)) != 0 {
		t.Errorf("the row %+v; the gate %q", r.Row, gateLines(a.Gate))
	}
	if !slices.Contains(a.Graph.Active, "echo:e1") {
		t.Errorf("the graph mounts %q", a.Graph.Active)
	}
	// Before install locks it, its manifest alone says that it is remote code.
	box := newBox(t)
	man, _, att, digest := artifact("acme/echo", "scope: [tenant]", "runtimes: [remote]", "uses: [{key: kv, major: 0, as: need}]", "requires: {remoteProtocol: [0], definitions: {}}")
	v, err := box.start(t, nil).Gate(t.Context(), launch.GateRequest{Entry: string(EntryCheck), Manifest: man, Attestation: att, Digest: digest, Signer: "throwaway",
		Bundle: []byte("- insert:\n    - {id: echo, plugin: acme/echo, enabled: false, roles: [api]}\n")})
	if got := clauseOutcomes(v); err != nil || got["8 "] != launch.OutcomePass || got["9 contribution-set"] != launch.OutcomeDeny {
		t.Errorf("plugin check: %v, %v; want check 8 to pass and check 9 to deny kv, which the box does not serve", got, err)
	}
}

// The isolate and the intercept of a group do not reach a child of tenant scope, so check
// 8 denies a group that sets either and holds one, at any depth, and its children with it.
// The settings of the row itself reach its copies.
func TestAGroupThatScopesATenantRowIsRefused(t *testing.T) {
	mods := mustMods(t, tenantMods)
	for _, c := range []struct {
		name, row string
		want      []string
	}{
		{"isolate", "id: g, plugin: core:group, roles: [api], isolate: [x], config: [{id: in, plugin: t/tenant, roles: [api]}]", []string{"8 g tenant-row-group stop=false"}},
		{"intercept", "id: g, plugin: core:group, roles: [api], intercept: {x: {y: 1}}, config: [{id: in, plugin: t/tenant, roles: [api]}]", []string{"8 g tenant-row-group stop=false"}},
		{"at depth", "id: g, plugin: core:group, roles: [api], isolate: [x], config: [{id: h, plugin: core:group, roles: [api], config: [{id: in, plugin: t/tenant, roles: [api]}]}]", []string{"8 g tenant-row-group stop=false"}},
		{"inject alone", "id: g, plugin: core:group, roles: [api], inject: [x], config: [{id: in, plugin: t/tenant, roles: [api]}]", nil},
		{"no child of tenant scope", "id: g, plugin: core:group, roles: [api], isolate: [x], config: [{id: in, plugin: t/process, roles: [api]}]", nil},
		{"the row's own", "id: in, plugin: t/tenant, roles: [api], isolate: [x], intercept: {x: {y: 1}}", nil},
	} {
		if got := gateLines(Gate(compMods(t, mods, "", rows(c.row)), mods, DistManifest{})); !equalLines(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// No layer names the row that a context belongs to: check 8 denies an intercept on
// composition, on a row or a group, whichever layer writes it (ADR-065 decision 8).
func TestInterceptOnCompositionIsRefused(t *testing.T) {
	mods := mustMods(t, tenantMods)
	for name, c := range map[string]Composition{
		"a bundle": compMods(t, mods, "", rows("id: a, plugin: t/process, roles: [api], intercept: {composition: {ID: b}}")),
		"a patch":  compMods(t, mods, "", rows("id: a, plugin: t/process, roles: [api]"), "- {id: a, intercept: {composition: {ID: b}}}"),
		"a group":  compMods(t, mods, "", rows("id: a, plugin: core:group, roles: [api], intercept: {composition: {ID: b}}, config: [{id: c, plugin: t/process, roles: [api]}]")),
	} {
		if got := gateLines(Gate(c, mods, DistManifest{})); !equalLines(got, []string{"8 a row-id stop=false"}) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// profile.yaml says multiTenant: true or false, false when absent.
func TestProfileSaysMultiTenant(t *testing.T) {
	for y, want := range map[string]bool{"": false, "multiTenant: true": true, "multiTenant: false\nminStability: preview": false} {
		if c := compMods(t, nil, y, rows("id: a, plugin: t/process, roles: [api]")); c.MultiTenant != want {
			t.Errorf("%q gives %v", y, c.MultiTenant)
		}
	}
	for _, y := range []string{"multiTenant: \"true\"", "multiTenant: 1", "multiTenant: [true]"} {
		if _, _, err := parseProfile("profile.yaml", []byte("bundles: [b]\n"+y)); err == nil || !strings.Contains(err.Error(), "multiTenant must be true or false") {
			t.Errorf("%q gives %v", y, err)
		}
	}
}

// In a profile of several tenants check 9 denies a row of remote code, whatever scope its
// manifest lists: one shared instance runs it at process scope until S4b, which brings one
// per tenant (ADR-065 decision 5). In a profile of one tenant it passes.
func TestGate9RefusesAProcessRemoteRowInAMultiTenantProfile(t *testing.T) {
	for _, scope := range []string{"[process]", "[tenant]", "[process, tenant]"} {
		for _, multi := range []bool{true, false} {
			fx := newRemoteFix(remoteText("acme/echo", "scope: "+scope))
			fx.home["profiles/p/profile.yaml"].Data = []byte(fmt.Sprintf("bundles: [b, acme/echo]\nmultiTenant: %v\n", multi))
			for _, entry := range []Entry{EntryInstall, EntryInstallUsed, EntryRender, EntryBoot} {
				g := fx.gateAt(t, entry)
				got := slotFails(g, CheckRemoteScope, "echo:e1")
				if multi && (len(got) != 1 || !strings.HasPrefix(got[0], "remote-scope: row \"echo:e1\"") || !strings.Contains(got[0], "multiTenant")) || !multi && len(got) != 0 {
					t.Errorf("scope %s, multiTenant %v at %s: check 9 gives %q", scope, multi, entry, got)
				}
				if s := g.Slots[CheckRemoteScope-1]; !s.Evaluated || len(s.Clauses) != 0 {
					t.Errorf("multiTenant %v at %s: the clauses %q are not evaluated", multi, entry, s.Clauses)
				}
			}
		}
	}
}

// With no row of remote code the profile clause of check 9 has nothing to read, in a
// profile of several tenants too, and says so.
func TestGate9NotEvaluatedWithoutARemoteRow(t *testing.T) {
	fx := newGateFix()
	g := fx.run(t)
	if s := g.Slots[CheckRemoteScope-1]; !s.Evaluated || len(s.Fails) != 0 || !slices.Equal(s.Clauses, []string{"profile: the composition holds no row of remote code"}) {
		t.Errorf("check 9: %+v", s)
	}
	c := compMods(t, mustMods(t, tenantMods), "multiTenant: true", tenantBundle)
	if g := GateWith(c, GateInput{Entry: EntryRender, Mods: mustMods(t, tenantMods), Dist: &Distribution{}}); len(g.Slots[CheckRemoteScope-1].Fails) != 0 ||
		!slices.Equal(g.Slots[CheckRemoteScope-1].Clauses, []string{"profile: the composition holds no row of remote code"}) {
		t.Errorf("check 9 of a profile of several tenants: %+v", g.Slots[CheckRemoteScope-1])
	}
}

// The manifest's scope is in the entry that the launcher reads.
func TestAnEntryHoldsTheScopeOfItsManifest(t *testing.T) {
	for _, scope := range [][]string{{"process"}, {"tenant"}, {"process", "tenant"}} {
		m, err := ReadManifest("t", []byte(manifestText("o/p", "scope: ["+strings.Join(scope, ", ")+"]")), ManifestStrict)
		if err != nil {
			t.Fatal(err)
		}
		if e := m.Entry(); !slices.Equal(e.Scope, scope) {
			t.Errorf("the entry of scope %q has %q", scope, e.Scope)
		}
	}
}

// A row whose module the binary does not hold is detached, and the committed composition says
// of it what its kept manifest says: the hooks, and also the scope and the registries, by which
// a registry holds the names of a tenant's own row against the row that every tenant shares
// (ADR-065 decision 5; ADR-066 decision 6). Remote code is not of tenant scope until S4b.
func TestADetachedRowKeepsTheScopeOfItsManifest(t *testing.T) {
	mods := mustMods(t, tenantMods)
	c := compMods(t, mods, "", rows("id: own, plugin: acme/x, roles: [api]", "id: off, plugin: acme/x, roles: [api], enabled: false", "id: gone, plugin: acme/y, roles: [api]",
		"id: far, plugin: acme/z, roles: [api]"))
	set := []string{"scope: [tenant]", "registers: [{key: mails, major: 0}]", "uses: [{key: mails, major: 0, as: need}]"}
	in := GateInput{Mods: mods, Artifacts: map[string]Artifact{
		"acme/x": {ID: "acme/x", Kept: Kept{Manifest: []byte(manifestText("acme/x", set...))}, Record: Record{Module: &GoModule{Path: "example.com/x"}}},
		"acme/z": {ID: "acme/z", Kept: Kept{Manifest: []byte(remoteText("acme/z", set...))}},
	}}
	for _, r := range launchComposition(GateWith(c, in).Admitted(c)).Rows {
		want := map[string]launch.Row{"own": {Denied: true, Scoped: true, Hooks: []string{}, Registers: []string{"mails"}}, "off": {Hooks: []string{}},
			"gone": {Denied: true}, "far": {Denied: true, Hooks: []string{}, Registers: []string{"mails"}}}[r.ID]
		if got := (launch.Row{Denied: r.Denied, Scoped: r.Scoped, Hooks: r.Hooks, Registers: r.Registers}); !reflect.DeepEqual(got, want) {
			t.Errorf("row %s: %+v, want %+v", r.ID, got, want)
		}
	}
}

// The revision of a row follows its config, and nothing else of it: a registry takes what a
// copy registered under another revision for no answer (ADR-065, the addition on T01).
func TestTheRevisionOfARowFollowsItsConfig(t *testing.T) {
	of := func(row string) string {
		return launchComposition(compMods(t, mustMods(t, tenantMods), "", rows("id: a, plugin: t/tenant, "+row))).Rows[0].Revision
	}
	a := of("roles: [api], config: {name: chat}")
	if b := of("roles: [worker], enabled: false, config: {name: chat}"); a == "" || a != b {
		t.Errorf("the revision is %q, and %q in another role", a, b)
	}
	if b := of("roles: [api], config: {name: mail}"); a == b {
		t.Errorf("the revision %q is that of another config too", a)
	}
}
