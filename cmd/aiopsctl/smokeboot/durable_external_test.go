// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// engine is a plugin with a schema, a kv prefix and two external steps.
var engine = module{id: "acme/engine", files: []string{"CREATE TABLE entries (tenant_id text NOT NULL, id text)"}, entries: []any{
	map[string]any{"kind": "kv"}, map[string]any{"kind": "external", "name": "backend"}, map[string]any{"kind": "external", "name": "bucket"}}}

const (
	outsideQuery = `SELECT concat_ws(' ', scope, tenant, name, plugin_id, state) FROM durable.durable_namespace WHERE kind = 'external' ORDER BY 1`
	clearedQuery = `SELECT concat_ws(' ', name, state, cleared_by, cleared_at BETWEEN now() - interval '1 minute' AND now()) FROM durable.durable_namespace WHERE kind = 'external' ORDER BY 1`
)

// The registry in the database holds each external namespace of a mounted row before any step,
// under the plugin that declares it, also where its row is one of an artifact, since the plugin
// alone can purge it (ADR-064 decision 26; ADR-042 decision 11).
func TestExternalNamespaceIsRecordedOnDSN(t *testing.T) {
	s := newSite(t)
	packed := module{id: "acme/packed", origin: "acme/pack", entries: []any{map[string]any{"kind": "external", "name": "lab"}}}
	l := s.process(engine, packed)
	l.start()
	s.active(l.f)
	if got := l.launch.Waits(); len(got) != 0 {
		t.Errorf("rows wait: %v", got)
	}
	s.want("external namespaces", outsideQuery, "acme/engine default backend acme/engine active", "acme/engine default bucket acme/engine active",
		"acme/packed default lab acme/packed active")
	l.compose(engine)
	s.want("external namespaces of a removed row", outsideQuery, "acme/engine default backend acme/engine active", "acme/engine default bucket acme/engine active",
		"acme/packed default lab acme/packed detached")
}

// With the plugin detached nobody can perform its external steps, so its purge deletes nothing
// and names them, for the next leader too, until the operator has recorded each by hand (ADR-042
// decisions 4 and 11). The database says who recorded it and when.
func TestPurgeOfADetachedPluginBlocksOnDSN(t *testing.T) {
	s := newSite(t)
	l := s.process(engine)
	k := l.consume()
	l.start()
	s.active(l.f)
	s.until("the reconciler", func() bool { return len(k.called()) == 1 })
	_, purge := k.held()
	if err := purge.Cleared(t.Context(), engine.id, "default", "uid 7", "backend"); !errors.Is(err, sd.ErrInUse) {
		t.Fatalf("Cleared of a mounted plugin = %v, want ErrInUse", err)
	}
	l.compose()
	schema := `SELECT nspname::text FROM pg_namespace WHERE nspname = 'acme__engine'`
	blocked := func(names string) {
		t.Helper()
		got, err := purge.Purge(t.Context(), engine.id, "default")
		if !errors.Is(err, sd.ErrNoReconciler) || got != nil || !strings.Contains(err.Error(), "external "+names+" of acme/engine") {
			t.Fatalf("Purge = %v, %v; want ErrNoReconciler naming external %s", got, err, names)
		}
		s.want("the schema of a purge that waits", schema, "acme__engine")
	}
	blocked("[backend bucket]")
	if err := purge.Cleared(t.Context(), engine.id, "default", "uid 7", "bucket", "bukcet"); !errors.Is(err, sd.ErrNotRecorded) || !strings.Contains(err.Error(), "bukcet") {
		t.Fatalf("Cleared of a mistyped name = %v, want ErrNotRecorded naming it", err)
	}
	s.want("the records after a refusal", clearedQuery, "backend detached ", "bucket detached ")
	if err := purge.Cleared(t.Context(), engine.id, "default", "uid 7", "bucket"); err != nil {
		t.Fatal(err)
	}
	blocked("[backend]")

	s.leave(l.f)
	next := s.process()
	k = next.consume()
	next.start()
	s.active(next.f)
	s.until("the keys of the next term", func() bool { _, purge = k.held(); return purge != nil })
	blocked("[backend]")
	if err := purge.Cleared(t.Context(), engine.id, "default", "uid 8", "backend", "bucket"); err != nil {
		t.Fatal(err)
	}
	s.want("the records", clearedQuery, "backend purged uid 8 t", "bucket purged uid 7 t") // who came first stays
	want := []sd.Dropped{{Kind: sd.KindSchema, Name: "acme__engine"}, {Kind: sd.KindKV, Name: engine.id}}
	if got, err := purge.Purge(t.Context(), engine.id, "default"); err != nil || !slices.Equal(got, want) {
		t.Fatalf("Purge = %v, %v; want %v", got, err, want)
	}
	s.want("the schema", schema)

	next.compose(engine) // installed again, it may make them again
	s.want("the records of the plugin installed again", clearedQuery, "backend active ", "bucket active ")
}

// A plugin that is attached again and performs its purge steps for a tenant leaves nothing for
// the purge to wait for (ADR-042 decision 11).
func TestAnAttachedPluginPurgesItsExternalNamespacesOnDSN(t *testing.T) {
	s := newSite(t)
	var view sd.Durable
	row := kernel.Define(kernel.Plugin{ID: engine.id, Inject: []kernel.Dep{kernel.Need(sd.Key)},
		Apply: func(c *kernel.Context, _ any) error { view = sd.Key.Of(c); return nil }})
	engine := engine
	engine.plugin = &row
	l := s.process(engine)
	k := l.consume()
	l.start()
	s.active(l.f)
	s.until("the reconciler", func() bool { return len(k.called()) == 1 })
	f := l.root.Plugin(row, nil)
	s.active(f)
	as := func(tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }
	if err := view.Performed(as("acme"), sd.OpCreate, "backend"); err != nil {
		t.Fatal(err)
	}
	s.want("the records of two tenants", outsideQuery, "acme/engine acme backend acme/engine active", "acme/engine default backend acme/engine active", "acme/engine default bucket acme/engine active")
	for _, tenant := range []string{"acme", "default"} {
		if err := view.Performed(as(tenant), sd.OpPurge, "backend", "bucket"); err != nil {
			t.Fatal(err)
		}
	}
	s.want("the records after the purge steps", outsideQuery, "acme/engine acme backend acme/engine purged", "acme/engine default backend acme/engine purged", "acme/engine default bucket acme/engine purged")
	if err := errors.Join(f.Dispose(t.Context()), f.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	l.compose()
	_, purge := k.held()
	if got, err := purge.Purge(t.Context(), engine.id, "default"); err != nil || len(got) != 2 {
		t.Errorf("Purge = %v, %v; want the schema and kv", got, err)
	}
}

// A site whose registry is of version 1 keeps its records and gets the two columns.
func TestRegistryOfVersionOneIsUpgradedOnDSN(t *testing.T) {
	s := newSite(t)
	f, _ := s.lead(module{id: "acme/one", entries: []any{map[string]any{"kind": "kv"}}})
	s.active(f)
	s.leave(f)
	s.exec(`ALTER TABLE durable.durable_namespace DROP COLUMN cleared_by, DROP COLUMN cleared_at; UPDATE durable._aiops_schema_version SET version = 1`)
	f, _ = s.lead(engine)
	s.active(f)
	s.want("own version", `SELECT version::text FROM durable._aiops_schema_version`, "2")
	s.want("records", `SELECT concat_ws(' ', scope, kind, name, state, cleared_by, cleared_at) FROM durable.durable_namespace ORDER BY 1`,
		"acme/engine external backend active ", "acme/engine external bucket active ", "acme/engine kv acme/engine active ", "acme/one kv acme/one detached ")
}
