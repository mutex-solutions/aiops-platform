package boot

import (
	"crypto/sha256"
	"encoding/hex"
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

func runDurableClause(t *testing.T, m Manifest, mods ModuleTable) []RowResult {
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
		{"external entry", durablePlug(`{kind: external, name: backend}`), nil, "external"},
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
		}(), nil, "definition-owned namespace"},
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
	g := &gate{in: GateInput{Dist: d}, provider: map[string][]string{"jobs": {"other/jobs"}}}
	if fs := g.binaryFaults(); len(fs) == 0 || fs[0].check != CheckKeyHookClass || fs[0].rule != RuleMigrator {
		t.Fatalf("unlisted migrator: %+v", fs)
	}
	g.provider["jobs"] = []string{"acme/migrating"}
	if fs := g.binaryFaults(); len(fs) != 0 {
		t.Fatalf("listed migrator: %+v", fs)
	}
	// Two modules deriving one name are refused (with an injected derivation to reach
	// the collision, since DurableName is injective).
	fs := durableNameFaults([]string{"a/one", "a/two", "a/one"}, func(id string) (string, error) { return "same", nil })
	if len(fs) != 1 || fs[0].rule != RuleDurableName || !strings.Contains(fs[0].why, `"a/one"`) || !strings.Contains(fs[0].why, `"a/two"`) {
		t.Fatalf("collision faults: %+v", fs)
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
