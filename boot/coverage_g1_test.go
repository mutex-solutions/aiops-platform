// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// A disabled artifact bundle row is a bundle placeholder, not a profile that
// disabled the provider of a bound key (ADR-060 decision 19); a disabled row of the
// profile itself still denies.
func TestLastProviderIgnoresDisabledArtifactRows(t *testing.T) {
	art := fstest.MapFS{
		"profiles/gate/profile.yaml":   {Data: []byte("bundles: []\n")},
		"bundles/acme/art/bundle.yaml": {Data: []byte("- insert:\n    - {id: r, plugin: o/p, roles: [api], enabled: false}\n")},
	}
	c, _, err := Compose(Sources{Profile: "gate", Home: art, Bundles: art, Append: []string{"acme/art"}}, Options{Server: true})
	if err != nil {
		t.Fatal(err)
	}
	g := &gate{mods: ModuleTable{"o/p": {ID: "o/p", Provides: []string{"k"}}}, pb: map[string]bool{"k": true},
		provider: map[string][]string{"k": {"o/p"}}, mounted: map[string]bool{}}
	d := DistManifest{Providers: []Binding{{Key: "k", Plugins: []string{"o/p"}}}}
	if res := g.lastProvider(c, d); len(res) != 0 {
		t.Fatalf("disabled artifact row denied: %+v", res)
	}
	own := fstest.MapFS{
		"profiles/gate/profile.yaml": {Data: []byte("bundles: [b]\n")},
		"bundles/b/bundle.yaml":      {Data: []byte("- insert:\n    - {id: r, plugin: o/p, roles: [api], enabled: false}\n")},
	}
	c, _, err = Compose(Sources{Profile: "gate", Home: own, Bundles: own}, Options{Server: true})
	if err != nil {
		t.Fatal(err)
	}
	if res := g.lastProvider(c, d); len(res) == 0 {
		t.Fatal("disabled profile row was not denied")
	}
}

// Direct coverage of the durable readers, digest adapter and refusal branches of the
// group-1 durable clauses (ADR-064 decisions 26 and 27).
func TestDurableHelpersEdgeCases(t *testing.T) {
	if _, ok := DefinitionOwnedNamespace("other"); ok {
		t.Error("DefinitionOwnedNamespace accepted an unknown key")
	}
	schema := map[string]any{"kind": "schema", "version": int64(1), "migrator": true, "catalog": strings.Repeat("a", 64), "migrations": []any{}, "platformTables": []any{}}
	s, entries := durableEntries([]any{"not-a-map", schema, schema, map[string]any{"kind": "jobKind", "name": "work"}, map[string]any{"kind": "sidecar", "name": "s"}, map[string]any{"kind": "definitionOwned", "key": "events"}, map[string]any{"kind": "other"}})
	if s == nil || s.version != 1 || !s.migrator || len(entries) != 4 || entries[0].kind != "jobKind" || entries[2].kind != "definitionOwned" {
		t.Fatalf("durableEntries = %+v, %+v", s, entries)
	}
	for _, tc := range []struct {
		in      any
		d       string
		present bool
		err     error
	}{
		{nil, "", false, nil},
		{"abc", "abc", true, nil},
		{digestStub{d: "def", err: errors.New("boom")}, "def", true, errors.New("boom")},
		{digestStub{d: "ok"}, "ok", true, nil},
		{42, "", false, nil},
	} {
		d, present, err := durableCatalogDigest(tc.in)
		if d != tc.d || present != tc.present || (err == nil) != (tc.err == nil) {
			t.Errorf("durableCatalogDigest(%#v) = %q, %v, %v", tc.in, d, present, err)
		}
	}
}

func TestDurableClausesReaderAndDigestRefusals(t *testing.T) {
	base := strings.Repeat("a", 64)
	// DurableName failure short-circuits the clauses.
	m := durablePlug(`{kind: kv}`)
	m.ID = "Bad/id"
	if res := runDurableClause(t, m, nil); len(res) == 0 || !containsReason(res, "derived schema name") {
		t.Fatalf("invalid plugin id: %+v", res)
	}
	// Code catalog Digest() error.
	ms := durablePlug(`{kind: schema, version: 1, migrator: false, migrations: [{kind: expand, version: 1}], catalog: "` + base + `", platformTables: []}`)
	mods := ModuleTable{ms.ID: {ID: ms.ID, Durable: launchDurable(t, digestStub{d: base, err: errors.New("no digest")})}}
	if res := runDurableClause(t, ms, mods); len(res) == 0 || !containsReason(res, "does not digest") {
		t.Fatalf("digest error: %+v", res)
	}
	// Check 7 migrator refusal and allow-list.
	mm := durablePlug(`{kind: schema, version: 1, migrator: true, line: main, migrations: [{kind: expand, version: 1}], catalog: "` + base + `", platformTables: []}`)
	if res := runDurableClause(t, mm, nil); len(res) == 0 || !containsReason(res, "allowed set of jobs") {
		t.Fatalf("unlisted migrator: %+v", res)
	}
	g := &gate{in: GateInput{Entry: EntryBoot}, provider: map[string][]string{"jobs": {mm.ID}}}
	s := &subject{id: mm.ID, man: mm}
	if res := g.durableClauses(ComposedRow{Row: Row{ID: "r"}}, s, "plugin "+mm.ID); len(res) != 0 {
		t.Fatalf("listed migrator: %+v", res)
	}
	// A definitionOwned key whose definition owns no namespace.
	uk := durablePlug(`{kind: schema, version: 1, migrator: false, migrations: [{kind: expand, version: 1}], catalog: "`+base+`", platformTables: []}`, ownedEntry("other"))
	uk.Provides = append(uk.Provides, ManifestKey{Key: "other", Major: 0})
	if res := runDurableClause(t, uk, nil); len(res) != 1 || !containsReason(res, "owns no namespace") {
		t.Fatalf("unknown definitionOwned key: %+v", res)
	}
	// A definitionOwned events entry collides with the derived events_outbox name.
	ev := durablePlug(`{kind: schema, version: 1, migrator: false, migrations: [{kind: expand, version: 1}], catalog: "`+base+`", platformTables: []}`, ownedEntry("events"))
	ev.ID = "aiops/events-outbox"
	ev.Provides = append(ev.Provides, ManifestKey{Key: "events", Major: 0})
	if res := runDurableClause(t, ev, nil); len(res) == 0 || !containsReason(res, "definition-owned namespace") {
		t.Fatalf("events_outbox collision: %+v", res)
	}
	// A non-nil distribution lacking the plugin also runs the clause.
	gd := &gate{in: GateInput{Entry: EntryBoot, Dist: &Distribution{}}, provider: map[string][]string{}}
	if res := gd.durableClauses(ComposedRow{Row: Row{ID: "r"}}, &subject{id: mm.ID, man: mm}, "plugin "+mm.ID); len(res) == 0 || !containsReason(res, "allowed set of jobs") {
		t.Fatalf("distribution missing migrator: %+v", res)
	}
	// durableNameFaults ignores ids that do not derive.
	if fs := durableNameFaults([]string{"bad", "a/one", "a/two"}, func(id string) (string, error) {
		if id == "bad" {
			return "", errors.New("bad")
		}
		return "same", nil
	}); len(fs) != 1 {
		t.Fatalf("durableNameFaults = %+v", fs)
	}
}

// Check 7's migrator clause is not evaluated at plugin check when a row's installed
// artifact is not in the signed distribution manifest: the site manifest may add it
// to the allowed set of jobs. Two rows also exercise the existing-clause branch.
func TestGateMigratorNotEvaluatedAtPluginCheck(t *testing.T) {
	base := strings.Repeat("a", 64)
	mig := strings.Replace(manifestText("acme/migrating"), "durable: []\n",
		durableEntryText(`{kind: schema, version: 1, migrator: true, line: main, migrations: [{kind: expand, version: 1}], catalog: "`+base+`", platformTables: []}`), 1)
	fx := newGateFix()
	fx.in.Entry = EntryCheck
	fx.dist.add(mig, "")
	g := fx.run(t)
	for _, id := range []string{"plain", "user", "prov"} {
		r := g.Result(CheckKeyHookClass, id)
		if r.Status != StatusNotEvaluated || !strings.Contains(r.Reason, "site distribution manifest") {
			t.Errorf("Result(7, %s) = %+v", id, r)
		}
	}
	slot := g.Slots[CheckKeyHookClass-1]
	migClauses := 0
	for _, c := range slot.Clauses {
		if strings.HasPrefix(c, "migrator: ") {
			migClauses++
		}
	}
	if migClauses != 1 {
		t.Errorf("migrator clauses = %d, want 1: %q", migClauses, slot.Clauses)
	}
}

// Direct coverage of the minor launch service refusal edges.
func TestLaunchMinorRefusalEdges(t *testing.T) {
	key := kernel.NewKey[string]("bootMinorKey", 0)
	var zero kernel.Key[string]
	ds := drainedService{set: &drainedSet{cat: &catalog{}}}
	if err := ds.Register(nil, key, func(context.Context) (bool, error) { return true, nil }); err == nil {
		t.Error("Register accepted a nil key")
	}
	if err := ds.Register(nil, zero, func(context.Context) (bool, error) { return true, nil }); err == nil {
		t.Error("Register accepted an empty key")
	}
	if err := ds.Register(nil, key, nil); err == nil {
		t.Error("Register accepted a nil function")
	}
	if err := ds.Register(nil, key, func(context.Context) (bool, error) { return true, nil }); err == nil {
		t.Error("Register accepted a nil context")
	}
	var bare kernel.Context
	if err := ds.Register(&bare, key, func(context.Context) (bool, error) { return true, nil }); err == nil || !strings.Contains(err.Error(), "no caller entry") {
		t.Errorf("Register without caller entry = %v", err)
	}
	cat := &catalog{modules: map[string]launch.ModuleInfo{}, byEntry: map[kernel.Entry]string{}}
	root := kerneltest.New(t)
	av := availabilityView{root: root, cat: cat, caller: &bare}
	if err := av.Recheck(nil); err == nil || !strings.Contains(err.Error(), "no key") {
		t.Errorf("Recheck(nil) = %v", err)
	}
	if err := av.Recheck(zero); err == nil || !strings.Contains(err.Error(), "no key") {
		t.Errorf("Recheck(zero key) = %v", err)
	}
	if err := av.Recheck(key); err == nil || !strings.Contains(err.Error(), "no caller entry") {
		t.Errorf("Recheck without caller entry = %v", err)
	}
	// Inactive root.
	root2 := kerneltest.New(t)
	if err := root2.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	gone := availabilityView{root: root2, cat: cat}
	if err := gone.Withheld(nil); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Withheld after the release = %v, want ErrInactive", err)
	}
	if err := gone.Recheck(key); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Recheck on closed root = %v", err)
	}
	// A provider context exercises a missing module after a recorded entry token, the
	// nil-key provides refusal and a drained registration table of its own.
	p := kernel.Define(kernel.Plugin{ID: "t/minor", Provides: []kernel.AnyKey{key}, Apply: func(c *kernel.Context, _ any) error {
		if err := key.Provide(c, "v"); err != nil {
			return err
		}
		entry, ok := kernel.EntryOf(c)
		if !ok {
			return errors.New("no entry")
		}
		if _, ok := cat.moduleForEntry(entry); ok {
			return errors.New("moduleForEntry found a missing module")
		}
		cat.byEntry[entry] = "t/minor"
		cat.modules["t/minor"] = launch.ModuleInfo{ID: "t/minor", Provides: []string{key.Name()}}
		if got, ok := cat.provides(entry, nil); ok || got != "" {
			return errors.New("provides(nil) succeeded")
		}
		fresh := drainedService{set: &drainedSet{cat: cat, durable: map[string]string{key.Name(): "boot-minor"}, reg: map[drainedID]launch.DrainedFunc{}}}
		if err := fresh.Register(c, key, func(context.Context) (bool, error) { return true, nil }); err != nil {
			return err
		}
		if inv := fresh.Inventory(); len(inv) != 1 || inv[0] != key.Name() {
			return errors.New("inventory missing key")
		}
		return nil
	}})
	f := root.Plugin(p, nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatalf("minor plugin: %v", err)
	}
}

// The migrator clause on an installed artifact whose plugin the signed manifest does not
// hold is check 7's as well: plugin check does not evaluate it, since a site may add the
// plugin to the allowed set of jobs, and boot denies the row by check 7 (ADR-064 decisions
// 27 and 43).
func TestMigratorOfAnArtifactIsCheck7(t *testing.T) {
	for entry, want := range map[Entry]Status{EntryCheck: StatusNotEvaluated, EntryBoot: StatusFail} {
		fx := newGateFix()
		fx.in.Entry = entry
		delete(fx.dist.plugins, "acme/echoer")
		fx.art("acme/echoer", func(a *Artifact) {
			a.Kept.Manifest = []byte(strings.Replace(string(a.Kept.Manifest), "durable: []\n",
				durableEntryText(`{kind: schema, version: 1, migrator: true, line: main, migrations: [{kind: expand, version: 1}], catalog: "`+strings.Repeat("a", 64)+`", platformTables: []}`), 1))
		})
		g := fx.run(t)
		var got []RowResult
		for _, s := range g.Slots {
			for _, r := range append(s.Fails, s.Open...) {
				if r.Rule == RuleMigrator {
					got = append(got, r)
				}
			}
		}
		if len(got) != 1 || got[0].Check != CheckKeyHookClass || got[0].Row != "echoer:e2" || got[0].Status != want {
			t.Errorf("%s: %+v, want one %s of check 7 for the row of the artifact", entry, got, want)
		}
	}
}
