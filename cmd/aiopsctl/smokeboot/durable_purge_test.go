// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	sqlpostgres "github.com/mutex-solutions/aiops-platform/plugins/sql-postgres"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// left is what the database holds of the aiops/ledger: its schema, its roles, what depends
// on them, and the records of the registry.
var left = map[string]string{
	"schema": `SELECT nspname::text FROM pg_namespace WHERE nspname = 'ledger'`,
	"roles":  `SELECT rolname::text FROM pg_roles WHERE rolname ~ '_[pm]_ledger$' AND rolname ^@ (SELECT split_part(nspowner::regrole::text, '_', 1) FROM pg_namespace WHERE nspname = 'durable') ORDER BY 1`,
	"rights": `SELECT DISTINCT rolname::text FROM pg_shdepend d JOIN pg_roles r ON r.oid = d.refobjid WHERE refclassid = 'pg_authid'::regclass
		AND rolname ~ '_[pm]_ledger$' AND rolname ^@ (SELECT split_part(nspowner::regrole::text, '_', 1) FROM pg_namespace WHERE nspname = 'durable') ORDER BY 1`,
	"record": `SELECT concat_ws(' ', version, catalog_digest, state) FROM durable.durable_schema WHERE plugin_id = 'aiops/ledger'
		UNION ALL SELECT concat_ws(' ', tenant, kind, state) FROM durable.durable_namespace WHERE scope = 'aiops/ledger' ORDER BY 1`,
}

func (s *site) wantLeft(what string, want ...string) {
	s.t.Helper()
	s.want(what, left[what], want...)
}

type ledgerRow struct {
	ID string `sql:"id"`
}

var (
	putLedger = sql.Insert[ledgerRow, ledgerRow]("put_entry", "entries")
	getLedger = sql.Get[ledgerRow, ledgerRow]("get_entry", "entries", []string{"id"})
	// stateful is a participant with a schema, a maintenance role and a kv prefix.
	stateful = module{id: "aiops/ledger", inject: []string{"sql", "sqlDriver"}, files: []string{"CREATE TABLE entries (tenant_id text NOT NULL, id text)"},
		catalog: sql.Catalog{Operations: []sql.OperationDecl{putLedger, getLedger}}, entries: []any{map[string]any{"kind": "kv"}}}
	keeper = module{id: "aiops/keeper", inject: []string{"sqlDriver"}, files: []string{"CREATE TABLE entries (tenant_id text NOT NULL, id text)"}}
)

// runs returns stateful with a row that writes one entry and reads it again, and the
// outcome of each activation.
func runs() (module, chan error) {
	wrote := make(chan error, 4)
	row := kernel.Define(kernel.Plugin{ID: stateful.id, Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error {
			err := sql.Key.Of(c).InTx(tenantsfake.As(c.Std(), "default"), func(tx sql.Tx) error {
				if _, err := sql.Exec(c.Std(), tx, putLedger, ledgerRow{"one"}); err != nil {
					return err
				}
				_, err := sql.Exec(c.Std(), tx, getLedger, ledgerRow{"one"})
				return err
			})
			if pool, perr := driver.DriverKey.Of(c).Pool(c.Std()); perr != nil {
				err = errors.Join(err, perr)
			} else { // a pooled session keeps the role of before, which is gone
				_, perr = pool.Exec(c.Std(), "SELECT id FROM entries LIMIT 1")
				err = errors.Join(err, perr)
			}
			wrote <- err
			return err
		}})
	m := stateful
	m.plugin = &row
	return m, wrote
}

// ADR-042 decisions 3 to 7, ADR-064 decision 33: a purge drops the schema, the roles and
// every grant of a removed plugin, and nothing of another one. The registry keeps the
// purged record, and the same plugin installed again begins with version 1.
func TestDurablePurgeOnDSN(t *testing.T) {
	s := newSite(t)
	stateful, wrote := runs()
	l := s.process(stateful, keeper)
	k := l.consume()
	postgres := l.root.Plugin(sqlpostgres.Plugin, map[string]any{"dsn": s.dsn(driver.PrincipalRuntimeLogin), "rolePrefix": s.db.RolePrefix})
	if err := postgres.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	l.start()
	s.active(l.f)
	s.until("the reconciler", func() bool { return len(k.called()) == 1 })
	row := l.root.Plugin(*stateful.plugin, nil)
	if err := <-wrote; err != nil {
		t.Fatalf("the row before the purge: %v", err)
	}
	_, purge := k.held()
	if _, err := purge.Purge(t.Context(), stateful.id, "default"); !errors.Is(err, sd.ErrInUse) || !strings.Contains(err.Error(), "row-0") {
		t.Fatalf("Purge of a mounted plugin = %v, want ErrInUse naming its row", err)
	}
	if err := errors.Join(row.Dispose(t.Context()), row.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	l.compose(keeper)
	digest, _ := stateful.catalog.Digest()
	s.wantLeft("schema", "ledger")
	s.wantLeft("record", "1 "+digest+" detached", "default kv detached")
	s.want("memberships of a detached plugin", membersQuery, "m_keeper s_runtime_login false true false", "p_keeper s_runtime_login false true false")
	others := func() (out []string) {
		t.Helper()
		if err := s.admin.QueryRow(t.Context(), `SELECT array_agg(x ORDER BY x) FROM (
			SELECT o.name || g.grantee::regrole || g.privilege_type AS x FROM (SELECT relname::text AS name, relowner AS owner, relacl AS acl FROM pg_class WHERE relnamespace = 'keeper'::regnamespace
				UNION ALL SELECT 'schema', nspowner, nspacl FROM pg_namespace WHERE nspname = 'keeper') o, aclexplode(o.acl) g
			UNION ALL SELECT tablename || policyname || roles::text FROM pg_policies WHERE schemaname = 'keeper'
			UNION ALL SELECT plugin_id || version || state FROM durable.durable_schema WHERE plugin_id <> 'aiops/ledger') a`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := others()

	want := []sd.Dropped{{Kind: sd.KindSchema, Name: "ledger"}, {Kind: sd.KindKV, Name: stateful.id}}
	if got, err := purge.Purge(t.Context(), stateful.id, "default"); err != nil || !slices.Equal(got, want) {
		t.Fatalf("Purge = %v, %v; want %v", got, err, want)
	}
	s.wantLeft("schema")
	s.wantLeft("roles")
	s.wantLeft("rights")
	s.wantLeft("record", "0  purged", "default kv purged")
	if after := others(); !slices.Equal(before, after) {
		t.Errorf("the purge changed another plugin:\nbefore %q\n after %q", before, after)
	}
	if got := k.called(); !slices.Equal(got, []string{"create aiops/ledger", "purge aiops/ledger"}) {
		t.Errorf("the reconciler of kv was called with %q", got)
	}
	if got, err := purge.Purge(t.Context(), stateful.id, "default"); err != nil || len(got) != 0 {
		t.Errorf("a second Purge = %v, %v; want nothing", got, err)
	}

	l.compose(keeper, stateful)
	s.wantLeft("record", "1 "+digest+" active", "default kv active")
	row = l.root.Plugin(*stateful.plugin, nil)
	if err := <-wrote; err != nil {
		t.Fatalf("the row after the purge: %v", err)
	}
	s.active(row)
	s.want("entries of the plugin installed again", `SELECT id FROM ledger.entries`, "one")
}

// ADR-042 decision 4: a role that still holds a right fails the purge and is named with
// what it holds. The records stay, so the same call finishes the purge, and an enable
// instead applies the schema again from version 1.
func TestInterruptedPurgeOnDSN(t *testing.T) {
	s := newSite(t)
	l := s.process(stateful)
	k := l.consume()
	l.start()
	s.active(l.f)
	s.until("the reconciler", func() bool { return len(k.called()) == 1 })
	l.compose()
	_, purge := k.held()
	role, _ := driver.PluginRole(s.db.RolePrefix, stateful.id)
	digest, _ := stateful.catalog.Digest()
	s.exec("CREATE SCHEMA shared; CREATE TABLE shared.things (); GRANT SELECT ON shared.things TO " + role)
	fails := func() {
		t.Helper()
		got, err := purge.Purge(t.Context(), stateful.id, "default")
		if err == nil || got != nil || !strings.Contains(err.Error(), role) || !strings.Contains(err.Error(), "shared.things") {
			t.Fatalf("Purge with a grant left = %v, %v; want an error that names the role and the table", got, err)
		}
		s.wantLeft("schema")
		s.wantLeft("record", "1 "+digest+" detached", "default kv detached")
	}
	fails()
	l.compose(stateful) // the plugin is enabled again instead, by the same leader
	s.wantLeft("schema", "ledger")
	s.wantLeft("record", "1 "+digest+" active", "default kv active")
	l.compose()
	fails()
	s.leave(l.f) // and by the next one
	next := s.process(stateful)
	k = next.consume()
	next.start()
	s.active(next.f)
	s.wantLeft("schema", "ledger")
	s.until("the reconciler of the next term", func() bool { return len(k.called()) == 1 })
	next.compose()
	_, purge = k.held()
	fails()
	s.exec("DROP SCHEMA shared CASCADE")
	if got, err := purge.Purge(t.Context(), stateful.id, "default"); err != nil || len(got) != 2 {
		t.Fatalf("Purge once the grant is gone = %v, %v", got, err)
	}
	s.wantLeft("roles")
	s.wantLeft("record", "0  purged", "default kv purged")
}

// ADR-042 decision 4: the registry in the database follows the version table of a schema,
// also back, as an older binary finds it that enables a plugin after a purge was
// interrupted.
func TestRegistryFollowsTheVersionTableOnDSN(t *testing.T) {
	s := newSite(t)
	newer := ledger
	newer.files = append(slices.Clone(ledger.files), "CREATE TABLE more (tenant_id text NOT NULL)")
	f, _ := s.lead(newer)
	s.active(f)
	s.leave(f)
	s.exec("DROP SCHEMA ledger CASCADE")
	l := s.process(ledger)
	l.start()
	s.active(l.f)
	if got := l.launch.Waits(); l.mem.SchemaVersion(ledger.id) != 1 || len(got) != 0 {
		t.Errorf("the registry holds version %d and the rows wait for %q, want version 1 of a new schema", l.mem.SchemaVersion(ledger.id), got)
	}
	s.want("versions", versionsQuery, "1 4f53cda1")
}

// ADR-064 decision 9, ADR-042 decision 4: what the registry holds of a plugin that is gone
// decides, also after a restart, and nothing is deleted before the refusal.
func TestPurgeAfterRestartNamesTheMissingKindOnDSN(t *testing.T) {
	s := newSite(t)
	files := stateful
	files.entries = append(slices.Clone(stateful.entries), map[string]any{"kind": "blob"}, map[string]any{"kind": "secretScope"})
	f, _ := s.lead(files)
	s.active(f)
	s.leave(f)
	l := s.process()
	k := l.consume()
	l.start()
	s.active(l.f)
	s.until("the keys", func() bool { _, purge := k.held(); return purge != nil })
	if err := l.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	digest, _ := stateful.catalog.Digest()
	records := []string{"1 " + digest + " detached", "default blob detached", "default kv detached", "default secrets detached"}
	s.wantLeft("record", records...) // by the start of the term: no row uses them
	_, purge := k.held()
	if got, err := purge.Purge(t.Context(), stateful.id, "default"); !errors.Is(err, sd.ErrNoReconciler) || !strings.Contains(err.Error(), "[blob secrets]") || got != nil {
		t.Fatalf("Purge = %v, %v; want ErrNoReconciler naming blob and secrets", got, err)
	}
	s.wantLeft("schema", "ledger")
	s.wantLeft("record", records...)
	if got := k.called(); len(got) != 0 {
		t.Errorf("the refused purge called %q", got)
	}
}

// ADR-042 decision 6: a schema that another tenant still uses stays, with the roles.
func TestPurgeKeepsTheSchemaOfAnotherTenantOnDSN(t *testing.T) {
	s := newSite(t)
	l := s.process(stateful)
	k := l.consume()
	l.start()
	s.active(l.f)
	s.until("the reconciler", func() bool { return len(k.called()) == 1 })
	if err := l.mem.RecordNamespace(stateful.id, stateful.id, "tenant-b", sd.KindKV, stateful.id); err != nil {
		t.Fatal(err)
	}
	l.compose()
	_, purge := k.held()
	if got, err := purge.Purge(t.Context(), stateful.id, "tenant-b"); err != nil || !slices.Equal(got, []sd.Dropped{{Kind: sd.KindKV, Name: stateful.id}}) {
		t.Fatalf("Purge of one tenant = %v, %v; want its kv alone", got, err)
	}
	s.wantLeft("schema", "ledger")
	s.wantLeft("roles", "m_ledger", "p_ledger")
	if got, err := purge.Purge(t.Context(), stateful.id, "default"); err != nil || len(got) != 2 || got[0].Kind != sd.KindSchema {
		t.Fatalf("Purge of the last tenant = %v, %v; want the schema as well", got, err)
	}
	s.wantLeft("schema")
	s.wantLeft("roles")
}

// ADR-042 decision 6: the record of a schema names no tenant, so a purge for a tenant that
// has nothing of the plugin on record drops nothing, also of a plugin with a schema alone.
func TestPurgeForAnUnknownTenantDropsNothingOnDSN(t *testing.T) {
	s := newSite(t)
	l := s.process(ledger)
	k := l.consume()
	l.start()
	s.active(l.f)
	s.until("the keys", func() bool { _, purge := k.held(); return purge != nil })
	l.compose()
	_, purge := k.held()
	if got, err := purge.Purge(t.Context(), ledger.id, "tenant-b"); err != nil || len(got) != 0 {
		t.Errorf("Purge for a tenant with no record = %v, %v; want nothing", got, err)
	}
	s.wantLeft("schema", "ledger")
	s.wantLeft("roles", "p_ledger")
	if got, err := purge.Purge(t.Context(), ledger.id, "default"); err != nil || !slices.Equal(got, []sd.Dropped{{Kind: sd.KindSchema, Name: "ledger"}}) {
		t.Errorf("Purge for the tenant of the site = %v, %v; want the schema", got, err)
	}
	s.wantLeft("schema")
}

// A participant with no schema has roles alone. Its derived name may be that of the outbox
// that every provider of events shares, which no purge drops (ADR-042 decision 7).
func TestPurgeOfAProviderKeepsTheSharedOutboxOnDSN(t *testing.T) {
	s := newSite(t)
	entries, err := sd.Spec{DefinitionOwned: []sd.DefinitionOwned{{Key: events.Key, Namespace: events.Outbox}}}.Entries()
	if err != nil {
		t.Fatal(err)
	}
	l := s.process(module{id: "aiops/events-outbox", inject: []string{"sqlDriver"}, provides: []string{"events"}, entries: entries})
	k := l.consume()
	l.start()
	s.active(l.f)
	s.until("the keys", func() bool { _, purge := k.held(); return purge != nil })
	s.exec("CREATE SCHEMA IF NOT EXISTS events_outbox")
	l.compose()
	_, purge := k.held()
	if got, err := purge.Purge(t.Context(), "aiops/events-outbox", "default"); err != nil || !slices.Equal(got, []sd.Dropped{{Kind: sd.KindRoles, Name: "events_outbox"}}) {
		t.Fatalf("Purge = %v, %v; want the roles", got, err)
	}
	s.want("the shared outbox", `SELECT nspname::text FROM pg_namespace WHERE nspname = 'events_outbox'`, "events_outbox")
	s.want("memberships", membersQuery)
	s.want("roles", `SELECT rolname::text FROM pg_roles WHERE rolname ~ '_[pm]_events_outbox$' AND rolname ^@ (SELECT split_part(nspowner::regrole::text, '_', 1) FROM pg_namespace WHERE nspname = 'durable')`)
	s.want("registry", `SELECT plugin_id || ' ' || state FROM durable.durable_schema WHERE plugin_id <> 'aiops/durable'`, "aiops/events-outbox purged")
	s.want("providers", `SELECT plugin_id || ' ' || state FROM durable.durable_owned`, "aiops/events-outbox purged")
}

// A purge that the end of its caller cuts short deletes nothing more and can be repeated.
func TestPurgeEndsWithItsContextOnDSN(t *testing.T) {
	s := newSite(t)
	l := s.process(stateful)
	k := l.consume()
	l.start()
	s.active(l.f)
	s.until("the reconciler", func() bool { return len(k.called()) == 1 })
	l.compose()
	_, purge := k.held()
	// A reader of the table holds the drop of the schema up.
	reader, err := s.admin.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Rollback(context.Background()) }()
	if _, err := reader.Exec(t.Context(), "LOCK TABLE ledger.entries IN ACCESS SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := purge.Purge(ctx, stateful.id, "default"); done <- err }()
	s.until("the purge reached the store", func() bool { return len(k.called()) == 2 })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Purge = %v, want the end of its context", err)
	}
	if err := reader.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.wantLeft("schema", "ledger")
	if got, err := purge.Purge(t.Context(), stateful.id, "default"); err != nil || len(got) != 2 {
		t.Errorf("Purge again = %v, %v", got, err)
	}
	s.wantLeft("schema")
}
