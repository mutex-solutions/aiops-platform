// SPDX-License-Identifier: Apache-2.0

package durable

import (
	"maps"
	"testing"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

type note struct {
	ID string `sql:"id"`
}

// stateful is the module of a plugin with one table, note, that the file src makes.
func stateful(t testing.TB, id, src string) launch.ModuleInfo {
	t.Helper()
	d, err := plugin.DurableModule(plugin.Define(plugin.Spec[struct{}]{ID: id, Durable: sd.Spec{Schema: &sd.Schema{Version: 1,
		Migrations: []sd.Migration{{Version: 1, Kind: sd.MigrationExpand, SQL: src}},
		Catalog:    sql.Catalog{Operations: []sql.OperationDecl{sql.Insert[note, note]("put_note", "note")}}}},
		Apply: func(*kernel.Context, *struct{}) error { return nil }}))
	if err != nil {
		t.Fatal(err)
	}
	return launch.ModuleInfo{ID: id, Inject: []string{"sql"}, Durable: d}
}

// ADR-064 decision 18: durable counts the migrations that it runs by how they ended, a
// schema and the namespace of a definition alike. No label names either.
func TestMigrationsAreCounted(t *testing.T) {
	outbox := launch.ModuleInfo{ID: "acme/relay", Provides: []string{"events"}, Durable: launch.Durable{Entries: outboxEntries(t)}}
	for _, c := range []struct {
		outcome string
		info    launch.ModuleInfo
	}{
		{"ok", stateful(t, "acme/notes", "create table note (tenant_id text not null, id text not null);")},
		{"refused", stateful(t, "acme/broken", "create table note (id text not null);")}, // no column for the tenant
		{"ok", outbox},
	} {
		l := leadRows(t, c.info)
		runs := func() map[string]float64 { // by outcome; that of durable's own schema is there or not, as metrics came first or later
			t.Helper()
			by := map[string]float64{}
			for _, s := range l.metrics.Series() {
				if s.Name != "aiops_durable_migration_total" || s.Kind != metrics.Counter || len(s.Labels) != 2 || s.Labels[1].Key != "outcome" {
					t.Fatalf("a series of durable is %+v", s)
				}
				by[s.Labels[1].Value] = s.Value
			}
			return by
		}
		before := runs()
		l.operate(reload.Passed, l.mount(""))
		after := runs()
		before[c.outcome]++
		if !maps.Equal(after, before) {
			t.Errorf("%s: the runs by outcome are %v, want %v", c.info.ID, after, before)
		}
	}
}
