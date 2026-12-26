// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

type digestStub struct {
	d   string
	err error
}

func (s digestStub) Digest() (string, error) { return s.d, s.err }

func launchDurable(t *testing.T, catalog any) launch.Durable {
	t.Helper()
	return launch.Durable{Catalog: catalog}
}

func TestDurableNameDerivation(t *testing.T) {
	for _, c := range []struct{ id, want string }{
		{"aiops/kv-postgres", "kv_postgres"},
		{"aiops/secrets", "secrets"},
		{"acme/kv-postgres", "acme__kv_postgres"},
		{"aiops-test/events-poll", "aiops_test__events_poll"},
	} {
		if got, err := DurableName(c.id); err != nil || got != c.want {
			t.Errorf("DurableName(%q) = %q, %v; want %q", c.id, got, err, c.want)
		}
	}
	long := "acme/" + strings.Repeat("a", 128)
	got, err := DurableName(long)
	if err != nil || len(got) != 44 {
		t.Fatalf("long DurableName = %q (%d bytes), %v", got, len(got), err)
	}
	sum := sha256.Sum256([]byte(long))
	base := "acme__" + strings.Repeat("a", 128)
	if want := base[:33] + "_" + hex.EncodeToString(sum[:])[:10]; got != want {
		t.Errorf("long DurableName = %q, want %q", got, want)
	}
	if _, err := DurableName("Bad/id"); err == nil {
		t.Error("an invalid plugin id derived a name")
	}
}

func TestDurableRoleNameBounds(t *testing.T) {
	name := strings.Repeat("a", 44)
	if r, err := DurableRoleName("a1234567890123_", 'p', name); err != nil || len(r) != 61 {
		t.Errorf("max role = %q (%d), %v", r, len(r), err)
	}
	if _, err := DurableRoleName(strings.Repeat("a", 15)+"_", 'p', "x"); err == nil {
		t.Error("a 16-byte prefix passed")
	}
	if _, err := DurableRoleName("aiops_", 'p', strings.Repeat("a", 45)); err == nil {
		t.Error("a 45-byte name passed")
	}
	for _, kind := range []byte{'p', 'm', 'w', 's'} {
		if _, err := DurableRoleName("aiops_", kind, "events_outbox"); err != nil {
			t.Errorf("kind %c: %v", kind, err)
		}
	}
	if _, err := DurableRoleName("aiops_", 'x', "name"); err == nil {
		t.Error("an unknown kind passed")
	}
}

func durableEntryText(entries ...string) string {
	return "durable:\n" + strings.Join(func() []string {
		out := make([]string, len(entries))
		for i, e := range entries {
			out[i] = "  - " + e
		}
		return out
	}(), "\n") + "\n"
}

func durablePlug(entries ...string) Manifest {
	src := manifestText("acme/stateful", "uses: [{key: platformSql, major: 0, as: need}]")
	src = strings.Replace(src, "durable: []\n", durableEntryText(entries...), 1)
	m, err := ReadManifest("plugin.yaml", []byte(src), ManifestLenient)
	if err != nil {
		panic(err)
	}
	return m
}

func runDurableClause(t testing.TB, m Manifest, mods ModuleTable) []RowResult {
	t.Helper()
	g := &gate{in: GateInput{Entry: EntryBoot, Mods: mods}, provider: map[string][]string{}}
	s := &subject{id: m.ID, man: m}
	return g.durableClauses(ComposedRow{Row: Row{ID: "r"}}, s, "plugin "+m.ID)
}

func ownedEntry(key string) string {
	return `{kind: definitionOwned, key: ` + key + `, name: ` + key + `_outbox, version: 1, digest: "` + strings.Repeat("a", 64) + `"}`
}

func TestDurableClausesPass(t *testing.T) {
	schema := `{kind: schema, version: 2, migrator: false, migrations: [{kind: expand, version: 1}, {kind: expand, version: 2}], catalog: "` + strings.Repeat("a", 64) + `", platformTables: [platform_rows]}`
	m := durablePlug(schema, `{kind: kv}`, ownedEntry("events"))
	m.Provides = append(m.Provides, ManifestKey{Key: "events", Major: 0})
	mods := ModuleTable{m.ID: {ID: m.ID, Durable: launchDurable(t, digestStub{d: strings.Repeat("a", 64)})}}
	if res := runDurableClause(t, m, mods); len(res) != 0 {
		t.Fatalf("unexpected failures: %+v", res)
	}
	// platformTables without platformSql refused.
	m2 := durablePlug(schema)
	m2.Uses = nil
	if res := runDurableClause(t, m2, nil); len(res) == 0 || !containsReason(res, "platformSql") {
		t.Fatalf("platformTables without platformSql: %+v", res)
	}
	// instantiable allows kv, blob and secretScope.
	inst := durablePlug(`{kind: kv}`, `{kind: blob}`, `{kind: secretScope}`)
	inst.Instantiable = true
	if res := runDurableClause(t, inst, nil); len(res) != 0 {
		t.Fatalf("instantiable scoped entries: %+v", res)
	}
}

func TestDurableClausesRefuse(t *testing.T) {
	base := strings.Repeat("a", 64)
	schema := func(migrator bool, migration string, catalog string) string {
		return `{kind: schema, version: 1, migrator: ` + map[bool]string{true: "true, line: main", false: "false"}[migrator] + `, migrations: [` + migration + `], catalog: "` + catalog + `", platformTables: []}`
	}
	for _, c := range []struct {
		name string
		m    Manifest
		mods ModuleTable
		want string
	}{
		{"contract migration", durablePlug(schema(false, `{kind: contract, version: 1}`, base)), nil, "contract migration"},
		{"sidecar entry", durablePlug(`{kind: sidecar, name: engine}`), nil, "sidecar"},
		{"instantiable with an external step", func() Manifest {
			m := durablePlug(`{kind: external, name: backend}`)
			m.Instantiable = true
			return m
		}(), nil, "instantiable"},
		{"catalog differs from code", durablePlug(schema(false, `{kind: expand, version: 1}`, base)), ModuleTable{"acme/stateful": {ID: "acme/stateful", Durable: launchDurable(t, digestStub{d: strings.Repeat("b", 64)})}}, "differs from the code's catalog digest"},
		{"catalog malformed", func() Manifest {
			m := durablePlug(schema(false, `{kind: expand, version: 1}`, base))
			m.Durable = []any{map[string]any{"kind": "schema", "version": int64(1), "migrator": false, "migrations": []any{map[string]any{"kind": "expand", "version": int64(1)}}, "catalog": "x", "platformTables": []any{}}}
			return m
		}(), nil, "64-digit lowercase hex"},
		{"definitionOwned not provided", durablePlug(ownedEntry("events")), nil, "provides holds that key"},
		{"derived schema equals events_outbox", func() Manifest {
			m := durablePlug(schema(false, `{kind: expand, version: 1}`, base))
			m.ID = "aiops/events-outbox"
			return m
		}(), nil, "definition-owned namespace of events"},
		{"derived schema equals audit_chain", func() Manifest {
			m := durablePlug(schema(false, `{kind: expand, version: 1}`, base))
			m.ID = "aiops/audit-chain"
			return m
		}(), nil, "definition-owned namespace of audit"},
		{"instantiable with jobKind", func() Manifest {
			m := durablePlug(`{kind: jobKind, name: work, class: reconcile}`)
			m.Instantiable = true
			return m
		}(), nil, "instantiable"},
		{"instantiable with a schema", func() Manifest {
			m := durablePlug(schema(false, `{kind: expand, version: 1}`, base))
			m.Instantiable = true
			return m
		}(), nil, "not a schema"},
		{"migration gap", func() Manifest {
			m := durablePlug(schema(false, `{kind: expand, version: 1}`, base))
			m.Durable = []any{map[string]any{"kind": "schema", "version": int64(2), "migrator": false,
				"migrations": []any{map[string]any{"kind": "expand", "version": int64(1)}, map[string]any{"kind": "expand", "version": int64(3)}},
				"catalog":    base, "platformTables": []any{}}}
			return m
		}(), nil, "contiguous"},
		{"migration unmarked", func() Manifest {
			m := durablePlug(schema(false, `{kind: expand, version: 1}`, base))
			m.Durable = []any{map[string]any{"kind": "schema", "version": int64(1), "migrator": false,
				"migrations": []any{map[string]any{"kind": "", "version": int64(1)}},
				"catalog":    base, "platformTables": []any{}}}
			return m
		}(), nil, "expand or contract"},
	} {
		res := runDurableClause(t, c.m, c.mods)
		if len(res) == 0 || !containsReason(res, c.want) {
			t.Errorf("%s: %+v, want %q", c.name, res, c.want)
		}
		for _, f := range res {
			if f.Check != CheckManifest || f.Rule != RuleDurable {
				t.Errorf("%s: result %+v", c.name, f)
			}
		}
	}
}

func containsReason(rs []RowResult, want string) bool {
	for _, r := range rs {
		if strings.Contains(r.Reason, want) {
			return true
		}
	}
	return false
}

func TestReadManifestRefusesMigrationGapAndUnmarked(t *testing.T) {
	base := strings.Repeat("a", 64)
	for _, e := range []string{
		`{kind: schema, version: 2, migrator: false, migrations: [{kind: expand, version: 1}, {kind: expand, version: 3}], catalog: "` + base + `", platformTables: []}`,
		`{kind: schema, version: 1, migrator: false, migrations: [{kind: "", version: 1}], catalog: "` + base + `", platformTables: []}`,
	} {
		if _, err := ReadManifest("plugin.yaml", []byte(durableManifest(e)), ManifestLenient); err == nil {
			t.Errorf("accepted %s", e)
		}
	}
}

func TestDurableCheck7DistributionClauses(t *testing.T) {
	// A distribution migrator is admitted only when the allowed set of jobs lists it.
	src := manifestText("acme/migrating")
	base := strings.Repeat("a", 64)
	src = strings.Replace(src, "durable: []\n", durableEntryText(`{kind: schema, version: 1, migrator: true, line: main, migrations: [{kind: expand, version: 1}], catalog: "`+base+`", platformTables: []}`), 1)
	add := func(d *Distribution, id, manifest string) {
		if d.Plugins == nil {
			d.Plugins = map[string]DistPlugin{}
		}
		d.Plugins[id] = DistPlugin{Manifest: []byte(manifest)}
	}
	d := &Distribution{}
	add(d, "acme/migrating", src)
	g := &gate{in: GateInput{Dist: d}, provider: map[string][]string{"jobs": {"other/jobs"}}, subjects: map[string]*subject{}}
	if fs := g.binaryFaults(); len(fs) == 0 || fs[0].check != CheckKeyHookClass || fs[0].rule != RuleMigrator {
		t.Fatalf("unlisted migrator: %+v", fs)
	}
	g.provider["jobs"] = []string{"acme/migrating"}
	if fs := g.binaryFaults(); len(fs) != 0 {
		t.Fatalf("listed migrator: %+v", fs)
	}
	// Two modules that derive one name are refused.
	fs := durableNameFaults([]string{oneName[0], oneName[1], oneName[0]}, DurableName)
	if len(fs) != 1 || fs[0].rule != RuleDurableName || !strings.Contains(fs[0].why, strconv.Quote(oneName[0])) || !strings.Contains(fs[0].why, strconv.Quote(oneName[1])) {
		t.Fatalf("collision faults: %+v", fs)
	}
}

// oneName are two plugin ids that derive one durable name: a long id is cut to 44 bytes, the
// last of which are a hash of 40 bits.
var oneName = [2]string{"acme/" + strings.Repeat("a", 40) + "-x499553", "acme/" + strings.Repeat("a", 40) + "-x1210168"}

// installEchoer has the artifact acme/echoer be the plugin id instead, with the lines set in
// its manifest, and leaves the plugin out of the signed manifest. Its row stays disabled, as
// install leaves it.
func (fx *gateFix) installEchoer(id string, set ...string) {
	delete(fx.dist.plugins, "acme/echoer")
	a := fx.arts["acme/echoer"]
	delete(fx.arts, "acme/echoer")
	a.ID, a.Record.ID, a.Kept.Manifest = id, id, []byte(manifestText(id, append([]string{echoRegisters, echoRequires}, set...)...))
	a.Kept.Bundle = []byte(strings.ReplaceAll(string(a.Kept.Bundle), "acme/echoer", id))
	a.Record.Attestation = []byte(strings.Replace(string(a.Record.Attestation), "acme/echoer@", id+"@", 1))
	fx.arts[id], fx.disabled = a, true
}

// A plugin whose name the release's plugins derive too: plugin check cannot know the plugins
// of the site, so it names the clause and refuses nothing, and where the plugins of the site
// are known the row is denied (ADR-064 decisions 26 and 43).
func TestAnInstalledPluginDerivesNoNameOfTheDistribution(t *testing.T) {
	for entry, want := range map[Entry]Status{EntryCheck: StatusNotEvaluated, EntryOffline: StatusFail, EntryInstall: StatusFail, EntryBoot: StatusFail} {
		fx := newGateFix()
		fx.in.Entry = entry
		fx.dist.add(manifestText(oneName[0]), "")
		fx.installEchoer(oneName[1])
		slot := fx.run(t).Slots[CheckKeyHookClass-1]
		var got []RowResult
		for _, r := range append(slot.Fails, slot.Open...) {
			if r.Rule == RuleDurableName {
				got = append(got, r)
			}
		}
		if len(got) != 1 || !strings.HasSuffix(got[0].Row, ":e2") || got[0].Status != want ||
			want == StatusNotEvaluated && !slices.ContainsFunc(slot.Clauses, func(c string) bool { return strings.Contains(c, "durable-name: the site distribution manifest") }) {
			t.Errorf("%s: %+v with the clauses %q, want one %s of check 7 for the row of the artifact", entry, got, slot.Clauses, want)
		}
	}
}

// Each clause of check 1 on a durable entry of in-process code denies the row at every entry
// point that reads the manifest of an installed plugin (ADR-064 decision 43). Those of remote
// code are TestCheck9RefusesRemoteSchemaAndJobKinds.
func TestDurableClausesAtEveryEntryPoint(t *testing.T) {
	base := strings.Repeat("a", 64)
	schema := func(version int, migrations, tables string) string {
		return fmt.Sprintf("durable: [{kind: schema, version: %d, migrator: false, migrations: [%s], catalog: %q, platformTables: [%s]}]", version, migrations, base, tables)
	}
	const one = "{kind: expand, version: 1}"
	for _, c := range []struct{ name, id, durable, want string }{
		{"a gap in the versions", "", schema(2, one+", {kind: expand, version: 3}", ""), ""},
		{"an unmarked migration", "", schema(1, `{kind: "", version: 1}`, ""), ""},
		{"a contract migration", "", schema(1, "{kind: contract, version: 1}", ""), "contract migration"},
		{"a catalog that differs from the code", "", schema(1, one, ""), "differs from the code's catalog digest"},
		{"the name of a definition-owned namespace", "aiops/events-outbox", schema(1, one, ""), "definition-owned namespace"},
		{"platform tables without platformSql", "", schema(1, one, "platform_rows"), "platformSql"},
		{"a sidecar", "", "durable: [{kind: sidecar, name: engine}]", "sidecar"},
		{"an external step of an instantiable plugin", "", "durable: [{kind: external, name: backend}]\ninstantiable: true", "instantiable"},
		{"a name of the manifest's own", "", strings.Replace(schema(1, one, ""), "version: 1,", "version: 1, name: other,", 1), `unknown field "name"`},
	} {
		id := cmp.Or(c.id, "acme/stateful")
		for _, entry := range []Entry{EntryCheck, EntryOffline, EntryInstall, EntryInstallUsed, EntryBoot, EntryRender} {
			fx := newGateFix()
			fx.in.Entry = entry
			if strings.Contains(c.name, "the code") {
				fx.code = map[string]launch.Durable{id: launchDurable(t, digestStub{d: strings.Repeat("b", 64)})}
			}
			fx.installEchoer(id, strings.Split(c.durable, "\n")...)
			if !slices.ContainsFunc(fx.run(t).Slots[CheckManifest-1].Fails, func(r RowResult) bool {
				return strings.HasSuffix(r.Row, ":e2") && strings.Contains(r.Reason, c.want)
			}) {
				t.Errorf("%s at %s: check 1 does not deny the row for it", c.name, entry)
			}
		}
	}
}

func TestDurableClausesAtTheGate(t *testing.T) {
	base := strings.Repeat("a", 64)
	// Check 1: a contract migration is refused by the gate on the row's manifest.
	fx := newGateFix()
	src := manifestText("o/plain")
	src = strings.Replace(src, "durable: []\n", durableEntryText(`{kind: schema, version: 1, migrator: false, migrations: [{kind: contract, version: 1}], catalog: "`+base+`", platformTables: []}`), 1)
	fx.dist.add(src, "")
	g := fx.run(t)
	if r := g.Result(CheckManifest, "plain"); r.Status != StatusFail || !strings.Contains(r.Reason, "contract migration") {
		t.Fatalf("contract migration at the gate: %+v", r)
	}
	// Check 7: a distribution schema entry with a migrator outside the allowed set of jobs.
	fx = newGateFix()
	msrc := manifestText("acme/migrating")
	msrc = strings.Replace(msrc, "durable: []\n", durableEntryText(`{kind: schema, version: 1, migrator: true, line: main, migrations: [{kind: expand, version: 1}], catalog: "`+base+`", platformTables: []}`), 1)
	fx.dist.add(msrc, "")
	g = fx.run(t)
	if r := g.Result(CheckKeyHookClass, "plain"); r.Status != StatusFail || r.Rule != RuleMigrator {
		t.Fatalf("unlisted migrator at the gate: %+v", r)
	}
}
