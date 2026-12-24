// SPDX-License-Identifier: Apache-2.0

package durable_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

type row struct {
	ID string `sql:"id"`
}

func validCatalog() sql.Catalog {
	return sql.Catalog{Operations: []sql.OperationDecl{
		sql.Insert[row, row]("insert_row", "rows"),
	}}
}

func validNamespace() durable.Namespace {
	return durable.Namespace{
		Key: durable.Key, Name: "toy_outbox", Version: 1,
		Steps:        []durable.NamespaceStep{{Tables: "create table outbox (tenant_id text);", Functions: "create or replace function emit() ..."}},
		WriterRights: map[string]string{"outbox": "SELECT, INSERT"},
		Caller:       durable.ProviderRights{Execute: []string{"emit(text,text,bytea)"}, Tables: map[string]string{"outbox": "SELECT"}},
		Maintain:     durable.ProviderRights{Execute: []string{"due(text[],text[])", "head()"}},
	}
}

func validSpec(t *testing.T) durable.Spec {
	t.Helper()
	return durable.Spec{
		Schema: &durable.Schema{
			Version:        2,
			Migrations:     []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: "create table rows (id text);"}, {Version: 2, Kind: durable.MigrationExpand, SQL: "alter table rows add column note text;"}},
			Catalog:        validCatalog(),
			PlatformTables: []string{"platform_rows"},
		},
		KV:              true,
		Blob:            true,
		Secrets:         true,
		JobKinds:        []durable.JobKind{{Name: "deliver", Class: durable.QueueDeliver}, {Name: "investigate", Class: durable.QueueInvestigate}},
		Sidecars:        []durable.Sidecar{{Name: "engine"}},
		External:        []durable.External{{Name: "backend"}},
		DefinitionOwned: []durable.DefinitionOwned{{Key: durable.Key, Namespace: validNamespace()}},
	}
}

func TestKeysHaveTheDeclaredClasses(t *testing.T) {
	if pb, cb, ok := kernel.KeyClasses(durable.Key); !ok || pb || cb {
		t.Errorf("durable classes = provider-bound %v, consumer-bound %v; want open on both sides", pb, cb)
	}
	if pb, cb, ok := kernel.KeyClasses(durable.PurgeKey); !ok || pb || !cb {
		t.Errorf("durablePurge classes = provider-bound %v, consumer-bound %v; want C", pb, cb)
	}
}

func TestZeroSpecDeclaresNothing(t *testing.T) {
	got, err := (durable.Spec{}).Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 || got == nil {
		t.Fatalf("Entries = %#v; want an empty non-nil list", got)
	}
}

func TestEntriesCarryTheDeclarations(t *testing.T) {
	sp := validSpec(t)
	got, err := sp.Entries()
	if err != nil {
		t.Fatalf("Entries = %v", err)
	}
	digest, err := sp.Schema.Catalog.Digest()
	if err != nil {
		t.Fatal(err)
	}
	owned, err := validNamespace().Digest()
	if err != nil {
		t.Fatal(err)
	}
	want := []any{
		map[string]any{"kind": "schema", "version": int64(2), "migrator": false,
			"migrations": []any{map[string]any{"kind": "expand", "version": int64(1)}, map[string]any{"kind": "expand", "version": int64(2)}},
			"catalog":    digest, "platformTables": []any{"platform_rows"}},
		map[string]any{"kind": "kv"},
		map[string]any{"kind": "blob"},
		map[string]any{"kind": "jobKind", "name": "deliver", "class": "deliver"},
		map[string]any{"kind": "jobKind", "name": "investigate", "class": "investigate"},
		map[string]any{"kind": "secretScope"},
		map[string]any{"kind": "sidecar", "name": "engine"},
		map[string]any{"kind": "external", "name": "backend"},
		map[string]any{"kind": "definitionOwned", "key": "durable", "name": "toy_outbox", "version": int64(1), "digest": owned},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Entries\n got %#v\nwant %#v", got, want)
	}
	// Input order does not leak into the manifest.
	shuffled := validSpec(t)
	slices.Reverse(shuffled.JobKinds)
	slices.Reverse(shuffled.Schema.Migrations)
	if _, err := shuffled.Entries(); err == nil {
		t.Error("a reversed migration list was accepted")
	}
}

func TestSpecRefusesMalformedDeclarations(t *testing.T) {
	for name, edit := range map[string]func(*durable.Spec){
		"schema version zero":    func(s *durable.Spec) { s.Schema.Version = 0 },
		"migration gap":          func(s *durable.Spec) { s.Schema.Migrations[1].Version = 3 },
		"migration unmarked":     func(s *durable.Spec) { s.Schema.Migrations[0].Kind = "" },
		"migration unknown kind": func(s *durable.Spec) { s.Schema.Migrations[0].Kind = "later" },
		"migration no sql":       func(s *durable.Spec) { s.Schema.Migrations[0].SQL = "" },
		"migration count":        func(s *durable.Spec) { s.Schema.Migrations = s.Schema.Migrations[:1] },
		"bad catalog": func(s *durable.Spec) {
			s.Schema.Catalog = sql.Catalog{Operations: []sql.OperationDecl{sql.Insert[row, row]("bad", "Rows")}}
		},
		"bad platform table":       func(s *durable.Spec) { s.Schema.PlatformTables = []string{"Bad"} },
		"duplicate platform table": func(s *durable.Spec) { s.Schema.PlatformTables = []string{"a", "a"} },
		"job kind empty name":      func(s *durable.Spec) { s.JobKinds[0].Name = "" },
		"job kind bad name":        func(s *durable.Spec) { s.JobKinds[0].Name = "Deliver" },
		"job kind unknown class":   func(s *durable.Spec) { s.JobKinds[0].Class = "later" },
		"job kind twice":           func(s *durable.Spec) { s.JobKinds[1].Name = s.JobKinds[0].Name },
		"sidecar empty name":       func(s *durable.Spec) { s.Sidecars[0].Name = "" },
		"sidecar twice":            func(s *durable.Spec) { s.Sidecars = append(s.Sidecars, s.Sidecars[0]) },
		"external empty name":      func(s *durable.Spec) { s.External[0].Name = "" },
		"external twice":           func(s *durable.Spec) { s.External = append(s.External, s.External[0]) },
		"definition owned nil key": func(s *durable.Spec) { s.DefinitionOwned[0].Key = nil },
		"definition owned by key alone": func(s *durable.Spec) {
			s.DefinitionOwned[0].Namespace = durable.Namespace{}
		},
		"definition owned of another key": func(s *durable.Spec) { s.DefinitionOwned[0].Key = durable.PurgeKey },
		"line without a migrator":         func(s *durable.Spec) { s.Schema.Line = "main" },
		"sql beside a migrator":           func(s *durable.Spec) { s.Schema.Line, s.Schema.Migrator = "main", noMigrator },
		"migrator without a line":         func(s *durable.Spec) { migrated(s); s.Schema.Line = "" },
	} {
		sp := validSpec(t)
		edit(&sp)
		if _, err := sp.Entries(); err == nil {
			t.Errorf("%s: Entries passed", name)
		}
	}
}

func TestReconcilerOperationNames(t *testing.T) {
	if durable.OpCreate == durable.OpPurge || durable.OpCreate == "" || durable.OpPurge == "" {
		t.Errorf("operations = %q, %q", durable.OpCreate, durable.OpPurge)
	}
	if errors.Is(durable.ErrNoReconciler, nil) {
		t.Error("ErrNoReconciler is nil")
	}
}

func noMigrator(context.Context, sql.Tx, durable.MigrationStep) error { return nil }

// migrated gives the schema of s a static migrator and its line, and no SQL.
func migrated(s *durable.Spec) {
	s.Schema.Line, s.Schema.Migrator = "main", noMigrator
	for i := range s.Schema.Migrations {
		s.Schema.Migrations[i].SQL = ""
	}
}

func TestMigratorEntryNamesItsLine(t *testing.T) {
	sp := validSpec(t)
	migrated(&sp)
	got, err := sp.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if e := got[0].(map[string]any); e["line"] != "main" || e["migrator"] != true {
		t.Errorf("schema entry = %v", e)
	}
}

func TestNamespaceRefusesMalformedData(t *testing.T) {
	for name, edit := range map[string]func(*durable.Namespace){
		"no key":              func(n *durable.Namespace) { n.Key = nil },
		"bad name":            func(n *durable.Namespace) { n.Name = "Outbox" },
		"long name":           func(n *durable.Namespace) { n.Name = strings.Repeat("a", 45) },
		"version and steps":   func(n *durable.Namespace) { n.Version = 2 },
		"no version":          func(n *durable.Namespace) { n.Version, n.Steps = 0, nil },
		"empty tables":        func(n *durable.Namespace) { n.Steps[0].Tables = "" },
		"empty functions":     func(n *durable.Namespace) { n.Steps[0].Functions = "" },
		"unknown right":       func(n *durable.Namespace) { n.WriterRights["outbox"] = "SELECT, TRUNCATE" },
		"platform table":      func(n *durable.Namespace) { n.PlatformTables = []string{"outbox; drop"} },
		"table no name":       func(n *durable.Namespace) { n.Caller.Tables["outbox; drop"] = "SELECT" },
		"function no types":   func(n *durable.Namespace) { n.Caller.Execute[0] = "emit" },
		"function and a tail": func(n *durable.Namespace) { n.Maintain.Execute[0] = "due(text); drop" },
	} {
		n := validNamespace()
		if err := n.Validate(); err != nil {
			t.Fatal(err)
		}
		edit(&n)
		if err := n.Validate(); !errors.Is(err, durable.ErrSpec) {
			t.Errorf("%s: Validate = %v", name, err)
		}
	}
}

func TestNamespaceDigestCoversTheDataAlone(t *testing.T) {
	base, err := validNamespace().Digest()
	if err != nil {
		t.Fatal(err)
	}
	other := validNamespace()
	other.Key = durable.PurgeKey
	if d, _ := other.Digest(); d != base {
		t.Error("the digest covers the key")
	}
	for name, edit := range map[string]func(*durable.Namespace){
		"functions": func(n *durable.Namespace) { n.Steps[0].Functions += " " },
		"rights":    func(n *durable.Namespace) { n.Maintain.Tables = map[string]string{"outbox": "DELETE"} },
	} {
		n := validNamespace()
		edit(&n)
		if d, _ := n.Digest(); d == base {
			t.Errorf("the digest leaves out %s", name)
		}
	}
}
