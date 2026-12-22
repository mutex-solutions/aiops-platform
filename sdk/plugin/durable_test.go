// SPDX-License-Identifier: Apache-2.0

package plugin_test

import (
	"reflect"
	"strings"
	"testing"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

type durableRow struct {
	ID string `sql:"id"`
}

func TestGenerateDefaultsDurableToAnEmptyList(t *testing.T) {
	g, err := plugin.Generate(plugin.Define(plugin.Spec[config]{ID: "test/durable-default"}))
	if err != nil {
		t.Fatal(err)
	}
	if g.Durable == nil || len(g.Durable) != 0 {
		t.Fatalf("Durable = %#v, want an empty non-nil list", g.Durable)
	}
}

func TestGenerateCarriesSpecDurable(t *testing.T) {
	spec := durable.Spec{
		Schema: &durable.Schema{
			Version:    1,
			Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: "create table rows (id text);"}},
			Catalog:    sql.Catalog{Operations: []sql.OperationDecl{sql.Insert[durableRow, durableRow]("insert_row", "rows")}},
		},
		KV:       true,
		JobKinds: []durable.JobKind{{Name: "work", Class: durable.QueueReconcile}},
	}
	g, err := plugin.Generate(plugin.Define(plugin.Spec[config]{ID: "test/durable-carriage", Durable: spec}))
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Durable) != 3 {
		t.Fatalf("Durable has %d entries, want 3: %#v", len(g.Durable), g.Durable)
	}
	schema, _ := g.Durable[0].(map[string]any)
	if schema["kind"] != "schema" || schema["version"] != int64(1) {
		t.Errorf("schema entry = %#v", schema)
	}
	if got, _ := schema["catalog"].(string); len(got) != 64 {
		t.Errorf("catalog digest = %q, want 64 hex digits", got)
	}
	if !reflect.DeepEqual(g.Durable[1:], []any{
		map[string]any{"kind": "kv"},
		map[string]any{"kind": "jobKind", "name": "work", "class": "reconcile"},
	}) {
		t.Errorf("entries = %#v", g.Durable[1:])
	}
}

func TestGenerateRefusesInvalidSpecDurable(t *testing.T) {
	for name, spec := range map[string]durable.Spec{
		"migration gap": {Schema: &durable.Schema{Version: 2, Migrations: []durable.Migration{{Version: 2, Kind: durable.MigrationExpand, SQL: "x"}}}},
		"bad class":     {JobKinds: []durable.JobKind{{Name: "work", Class: "later"}}},
	} {
		_, err := plugin.Generate(plugin.Define(plugin.Spec[config]{ID: "test/durable-bad", Durable: spec}))
		if err == nil || !strings.Contains(err.Error(), "durable") {
			t.Errorf("%s: Generate = %v, want a durable error", name, err)
		}
	}
}

func TestDurableModuleCarriesSchemaCatalogAndEntries(t *testing.T) {
	spec := durable.Spec{
		Schema: &durable.Schema{
			Version:    1,
			Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: "create table rows (id text);"}},
			Catalog:    sql.Catalog{Operations: []sql.OperationDecl{sql.Insert[durableRow, durableRow]("insert_row", "rows")}},
		},
		KV: true,
	}
	p := plugin.Define(plugin.Spec[config]{ID: "test/durable-module", Durable: spec})
	d, err := plugin.DurableModule(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Entries) != 2 {
		t.Fatalf("Entries = %#v, want 2", d.Entries)
	}
	got, ok := d.Catalog.(sql.Catalog)
	if !ok || len(got.Operations) != 1 || !reflect.DeepEqual(got.Operations, spec.Schema.Catalog.Operations) {
		t.Fatalf("Catalog = %#v, want the schema's sql.Catalog", d.Catalog)
	}
	if d.Migrations == nil {
		t.Fatal("Migrations = nil")
	}
	if got := plugin.DurableOf(p); len(got.JobKinds) != len(spec.JobKinds) || got.Schema == nil || got.Schema.Version != 1 {
		t.Fatalf("DurableOf = %#v", got)
	}
}

func TestDurableModuleOfNonDefineIsZero(t *testing.T) {
	p := kernel.Define(kernel.Plugin{ID: "test/plain"})
	d, err := plugin.DurableModule(p)
	if err != nil {
		t.Fatal(err)
	}
	if d.Entries != nil || d.Migrations != nil || d.Catalog != nil || d.Migrator != nil {
		t.Fatalf("DurableModule(non-Define) = %#v, want zero", d)
	}
	if got := plugin.DurableOf(p); got.Schema != nil || got.KV || got.Blob {
		t.Fatalf("DurableOf(non-Define) = %#v, want zero", got)
	}
}
