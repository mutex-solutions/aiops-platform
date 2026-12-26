// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/boot"
	durable "github.com/mutex-solutions/aiops-platform/plugins/durable"
	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	sqlpostgres "github.com/mutex-solutions/aiops-platform/plugins/sql-postgres"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/conformance"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	loaderfake "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0/fake"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// durableTableFn gives the durable row its moduleTable entry, including the
// catalog and schema entry that the real platformSql executor compiles.
func durableTableFn(t testing.TB) func(kernel.Entry, string) (launch.ModuleInfo, bool) {
	t.Helper()
	d, err := plugin.DurableModule(durable.Plugin)
	if err != nil {
		t.Fatalf("durable module: %v", err)
	}
	return func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: durable.ID, Scope: durable.ID, Provides: []string{"durable", "durablePurge", "kv", "blob"}, Durable: d}, true
	}
}

// TestDurableOnDSN mounts the durable leader on the real sql-platform row with
// role-specific bootstrap logins: its own schema and platform tables are applied
// through the migration login/SET LOCAL ROLE owner and the journal advisory lock is
// taken on the platform login.
func TestDurableOnDSN(t *testing.T) {
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if strings.TrimSpace(dsn) == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run the PostgreSQL durable integration case")
	}
	ctx := t.Context()
	db, err := sqlfake.Open(ctx, sqlfake.WithEnv(func(string) string { return dsn }))
	if err != nil {
		t.Fatalf("open the throwaway database: %v", err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := db.Close(cctx); err != nil {
			t.Errorf("close the throwaway database: %v", err)
		}
	}()
	if err := ApplyBootstrap(ctx, db.DSN, db.RolePrefix); err != nil {
		t.Fatalf("ApplyBootstrap: %v", err)
	}
	dsnFor := func(principal string) string {
		s, err := BootstrapDSN(db.DSN, db.RolePrefix, principal)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	root := kerneltest.New(t)
	lf, launchPlugin := launchfake.New()
	own := durableTableFn(t)
	_, tenantsPlugin := tenantsfake.New()
	comp, compPlugin := compositionfake.New()
	const module = "aiops/ledger"
	const ddl = `CREATE TABLE entries (tenant_id text NOT NULL, id text PRIMARY KEY);`
	catalog := sql.Catalog{}
	catDigest, err := catalog.Digest()
	if err != nil {
		t.Fatal(err)
	}
	// Capture this exact registered entry without running the consumer. Its real
	// activation must wait for the leader to provision its schema and roles.
	ready := make(chan sql.DB, 1)
	consumer := kernel.Define(kernel.Plugin{ID: module, Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(driver.DriverKey)}, Apply: func(c *kernel.Context, _ any) error {
		if driver.DriverKey.Of(c) == nil {
			return errors.New("missing participant driver")
		}
		ready <- sql.Key.Of(c)
		return nil
	}})
	var entry kernel.Entry
	probe := consumer
	probe.Inject = nil
	probe.Apply = func(c *kernel.Context, _ any) error { entry, _ = kernel.EntryOf(c); return nil }
	if err := kerneltest.New(t).Plugin(probe, nil).Await(ctx); err != nil {
		t.Fatal(err)
	}
	comp.Mount(composition.ScopeProcess, []composition.Row{{ID: "pending", Plugin: module, State: kernel.Pending, Origin: "acme/pack"}})
	lf.MountedFn = func() map[string]launch.MountedModule {
		return map[string]launch.MountedModule{"pending": {Entry: entry, Origin: "acme/pack"}}
	}
	lf.SchemasFn = func(e kernel.Entry, origin string) (launch.Schema, bool) {
		return launch.Schema{Migrations: fstest.MapFS{"0001_expand.sql": {Data: []byte(ddl)}}}, e == entry && origin == "acme/pack"
	}
	lf.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
		if e != entry {
			return own(e, origin)
		}
		return launch.ModuleInfo{ID: module, Scope: "acme/pack", Inject: []string{"sql", "sqlDriver"},
			Durable: launch.Durable{Catalog: catalog, Entries: []any{map[string]any{
				"kind": "schema", "version": int64(1), "catalog": catDigest, "platformTables": []any{},
				"migrations": []any{map[string]any{"version": int64(1), "kind": "expand"}},
			}}}}, true
	}
	lf.AvailabilityRecheckFn = func(k kernel.AnyKey) error { return root.Notify(ctx, k) }
	kerneltest.Mount(root, launchPlugin, tenantsPlugin, compPlugin)
	pf := root.Plugin(sqlplatform.Plugin, map[string]any{
		"platformDsn":  dsnFor(driver.PrincipalPlatformLogin),
		"migrationDsn": dsnFor(driver.PrincipalMigrationLogin),
		"roleAdminDsn": dsnFor(driver.PrincipalRoleAdmin),
		"rolePrefix":   db.RolePrefix,
	})
	if err := pf.Await(ctx); err != nil {
		t.Fatalf("sql-platform row: %v", err)
	}
	if err := root.Plugin(sqlpostgres.Plugin, map[string]any{"dsn": dsnFor(driver.PrincipalRuntimeLogin), "rolePrefix": db.RolePrefix}).Await(ctx); err != nil {
		t.Fatal(err)
	}
	waiting := root.Plugin(consumer, nil)
	if err := waiting.Await(ctx); err != nil {
		t.Fatal(err)
	}
	if state, err := waiting.State(ctx); err != nil || state != kernel.Pending {
		t.Fatalf("before leader: %s, %v", state, err)
	}
	mem := durable.NewMemory()
	df := root.Plugin(durable.NewWithMemory(mem), map[string]any{"rolePrefix": db.RolePrefix})
	if err := df.Await(ctx); err != nil {
		t.Fatalf("durable row: %v", err)
	}
	if mem.SchemaVersion(module) != 1 {
		t.Fatal("leader did not apply the mounted consumer schema before providing durable")
	}
	select {
	case client := <-ready:
		if v, err := client.SchemaVersion(ctx); err != nil || v != 1 {
			t.Fatalf("consumer version: %d %v", v, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pending consumer never activated after migration")
	}
	if err := waiting.Await(ctx); err != nil {
		t.Fatal(err)
	}
	if state, err := waiting.State(ctx); err != nil || state != kernel.Active {
		t.Fatalf("after migration: %s, %v", state, err)
	}
	owner, _ := driver.BootstrapRole(db.RolePrefix, driver.PrincipalMigrationOwner)
	conn, err := pgx.Connect(ctx, db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var secure, forced, writable, readOnlyVersion, platformMember bool
	role, _ := driver.PluginRole(db.RolePrefix, module)
	platformLogin, _ := driver.BootstrapRole(db.RolePrefix, driver.PrincipalPlatformLogin)
	const privileges = `SELECT relrowsecurity, relforcerowsecurity,
		has_table_privilege($1,'ledger.entries','INSERT'),
		NOT has_table_privilege($1,'ledger._aiops_schema_version','UPDATE'),
		pg_has_role($2,$1,'MEMBER') FROM pg_class WHERE oid='ledger.entries'::regclass`
	if err := conn.QueryRow(ctx, privileges, role, platformLogin).Scan(&secure, &forced, &writable, &readOnlyVersion, &platformMember); err != nil || !secure || !forced || !writable || !readOnlyVersion || platformMember {
		t.Fatalf("ledger: RLS=%v forced=%v insert=%v immutable version=%v platform member=%v: %v", secure, forced, writable, readOnlyVersion, platformMember, err)
	}
	for _, table := range []string{"durable_schema", "durable_namespace", "durable_owned"} {
		var tableOwner string
		if err := conn.QueryRow(ctx, `SELECT tableowner FROM pg_tables WHERE schemaname = 'durable' AND tablename = $1`, table).Scan(&tableOwner); err != nil || tableOwner != owner {
			t.Fatalf("%s owner = %q, %v; want %q", table, tableOwner, err, owner)
		}
	}
	pluginRole, err := driver.PluginRole(db.RolePrefix, durable.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ownVersionRead, ownVersionWrite bool
	if err := conn.QueryRow(ctx, `SELECT has_table_privilege($1,'durable._aiops_schema_version','SELECT'),
		has_table_privilege($1,'durable._aiops_schema_version','UPDATE')`, pluginRole).Scan(&ownVersionRead, &ownVersionWrite); err != nil || !ownVersionRead || ownVersionWrite {
		t.Fatalf("own version table read=%t write=%t: %v", ownVersionRead, ownVersionWrite, err)
	}
	var roleLogin, roleCreate, roleBypass bool
	if err := conn.QueryRow(ctx, `SELECT rolcanlogin, rolcreaterole, rolbypassrls FROM pg_roles WHERE rolname = $1`, pluginRole).Scan(&roleLogin, &roleCreate, &roleBypass); err != nil {
		t.Fatalf("durable plugin role %s: %v", pluginRole, err)
	}
	if roleLogin || roleCreate || roleBypass {
		t.Errorf("durable plugin role %s login=%v createrole=%v bypassrls=%v; want all false", pluginRole, roleLogin, roleCreate, roleBypass)
	}
	for _, p := range []string{driver.PrincipalRuntimeLogin, driver.PrincipalPlatformLogin} {
		login, err := driver.BootstrapRole(db.RolePrefix, p)
		if err != nil {
			t.Fatal(err)
		}
		var admin, inherit, set bool
		err = conn.QueryRow(ctx, `SELECT m.admin_option, m.inherit_option, m.set_option
			FROM pg_auth_members m
			JOIN pg_roles r ON r.oid = m.roleid
			JOIN pg_roles u ON u.oid = m.member
			WHERE r.rolname = $1 AND u.rolname = $2`, pluginRole, login).Scan(&admin, &inherit, &set)
		if err != nil || admin || inherit || !set {
			t.Errorf("%s membership in %s: admin=%v inherit=%v set=%v err=%v; want SET-only", p, pluginRole, admin, inherit, set, err)
		}
		var usage, tablePriv bool
		if err := conn.QueryRow(ctx, `SELECT has_schema_privilege($1, 'durable', 'USAGE')`, pluginRole).Scan(&usage); err != nil || !usage {
			t.Errorf("%s USAGE on durable = %v, %v", pluginRole, usage, err)
		}
		if err := conn.QueryRow(ctx, `SELECT has_table_privilege($1, 'durable.durable_schema', 'SELECT')`, pluginRole).Scan(&tablePriv); err != nil || !tablePriv {
			t.Errorf("%s SELECT on durable.durable_schema = %v, %v", pluginRole, tablePriv, err)
		}
	}
	digest, err := durable.OwnCatalog().Digest()
	if err != nil {
		t.Fatal(err)
	}
	var schemaName, schemaDigest, state string
	var version int
	if err := conn.QueryRow(ctx, `SELECT schema_name, version, catalog_digest, state FROM durable.durable_schema WHERE plugin_id = $1`, durable.ID).Scan(&schemaName, &version, &schemaDigest, &state); err != nil {
		t.Fatalf("durable_schema row for %s: %v", durable.ID, err)
	}
	if schemaName != "durable" || version != 2 || schemaDigest != digest || state != "active" {
		t.Errorf("durable_schema row = %q/%d/%q/%q; want durable/2/%q/active", schemaName, version, schemaDigest, state, digest)
	}
	var recordedVersion int
	var recordedDigest string
	if err := conn.QueryRow(ctx, `SELECT version, catalog_digest FROM durable._aiops_schema_version WHERE id = 1`).Scan(&recordedVersion, &recordedDigest); err != nil || recordedVersion != 2 || recordedDigest != digest {
		t.Errorf("durable schema version = %d/%q, %v; want 2/%q", recordedVersion, recordedDigest, err, digest)
	}
	if err := mem.RecordNamespace(durable.ID, "scope", "tenant", sd.KindKV, "name"); err != nil {
		t.Fatalf("RecordNamespace: %v", err)
	}
	var namespaceState string
	if err := conn.QueryRow(ctx, `SELECT state FROM durable.durable_namespace WHERE scope = 'scope' AND tenant = 'tenant' AND kind = 'kv' AND name = 'name' AND plugin_id = $1`, durable.ID).Scan(&namespaceState); err != nil || namespaceState != "active" {
		t.Fatalf("durable_namespace row = %q, %v; want active", namespaceState, err)
	}
	if err := df.Dispose(ctx); err != nil {
		t.Fatalf("dispose first durable leader: %v", err)
	}
	if err := df.Await(ctx); err != nil {
		t.Fatalf("await disposer of first durable leader: %v", err)
	}
	root2 := kerneltest.New(t)
	lf2, launchPlugin2 := launchfake.New()
	lf2.TableFn = durableTableFn(t)
	_, tenantsPlugin2 := tenantsfake.New()
	comp2, compPlugin2 := compositionfake.New()
	comp2.Commit(composition.Generation{Scope: composition.ScopeProcess})
	kerneltest.Mount(root2, launchPlugin2, tenantsPlugin2, compPlugin2)
	if err := root2.Plugin(sqlplatform.Plugin, map[string]any{
		"platformDsn":  dsnFor(driver.PrincipalPlatformLogin),
		"migrationDsn": dsnFor(driver.PrincipalMigrationLogin),
		"roleAdminDsn": dsnFor(driver.PrincipalRoleAdmin),
		"rolePrefix":   db.RolePrefix,
	}).Await(ctx); err != nil {
		t.Fatalf("sql-platform row after restart: %v", err)
	}
	mem2 := durable.NewMemory()
	if err := root2.Plugin(durable.NewWithMemory(mem2), map[string]any{"rolePrefix": db.RolePrefix}).Await(ctx); err != nil {
		t.Fatalf("second durable leader: %v", err)
	}
	var purge sd.Purge
	pc := root2.Plugin(kernel.Define(kernel.Plugin{
		ID:     "test/durable-purge",
		Inject: []kernel.Dep{kernel.Need(sd.PurgeKey)},
		Apply: func(c *kernel.Context, _ any) error {
			purge = sd.PurgeKey.Of(c)
			return nil
		},
	}), nil)
	if err := pc.Await(ctx); err != nil {
		t.Fatalf("purge consumer: %v", err)
	}
	if _, err := purge.Purge(ctx, "scope", "tenant"); !errors.Is(err, sd.ErrNoReconciler) || !strings.Contains(err.Error(), "kv") {
		t.Fatalf("Purge with no reconcilers = %v; want ErrNoReconciler naming kv", err)
	}
	if mem2.SchemaVersion(durable.ID) != 2 || len(mem2.Namespaces("scope", "tenant")) != 1 {
		t.Fatalf("registry was not reloaded: schema version %d, namespaces %v", mem2.SchemaVersion(durable.ID), mem2.Namespaces("scope", "tenant"))
	}
	if mem2.SchemaVersion(module) != 1 {
		t.Fatal("second leader lost the mounted schema version")
	}
	if err := mem2.Detach(durable.ID); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	if err := conn.QueryRow(ctx, `SELECT state FROM durable.durable_schema WHERE plugin_id = $1`, durable.ID).Scan(&state); err != nil || state != "detached" {
		t.Fatalf("durable_schema state = %q, %v; want detached", state, err)
	}
	if err := mem2.Attach(durable.ID); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if err := conn.QueryRow(ctx, `SELECT state FROM durable.durable_schema WHERE plugin_id = $1`, durable.ID).Scan(&state); err != nil || state != "active" {
		t.Fatalf("durable_schema state = %q, %v; want active", state, err)
	}
	var durableKey sd.Durable
	var declareCtx *kernel.Context
	decl := root2.Plugin(kernel.Define(kernel.Plugin{
		ID:     "test/durable-declare",
		Inject: []kernel.Dep{kernel.Need(sd.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			durableKey, declareCtx = sd.Key.Of(c), c
			return nil
		},
	}), nil)
	if err := decl.Await(ctx); err != nil {
		t.Fatalf("declare consumer: %v", err)
	}
	var gotScope, gotTenant string
	if err := durableKey.Declare(declareCtx, sd.KindKV, func(c context.Context, op sd.Operation, scope string) error {
		h, ok := tenants.FromContext(c)
		if !ok || op != sd.OpPurge {
			t.Errorf("reconciler op=%q ok=%v", op, ok)
		}
		gotTenant, gotScope = h.Tenant(), scope
		return nil
	}); err != nil {
		t.Fatalf("Declare kv: %v", err)
	}
	if _, err := purge.Purge(ctx, "scope", "tenant"); err != nil {
		t.Fatalf("Purge with reconciler: %v", err)
	}
	if gotScope != "scope" || gotTenant != "tenant" {
		t.Fatalf("reconciler got scope=%q tenant=%q; want scope/tenant", gotScope, gotTenant)
	}
	if got := mem2.Namespaces("scope", "tenant"); len(got) != 1 || got[0].State != "purged" {
		t.Fatalf("namespaces after purge = %v; want one, purged", got)
	}
	if err := conn.QueryRow(ctx, `SELECT string_agg(state, ',') FROM durable.durable_namespace WHERE scope = 'scope' AND tenant = 'tenant'`).Scan(&namespaceState); err != nil || namespaceState != "purged" {
		t.Fatalf("durable_namespace rows after purge = %q, %v; want one, purged", namespaceState, err)
	}
}

var ledger = module{id: "aiops/ledger", files: []string{"CREATE TABLE entries (tenant_id text NOT NULL, id text)"}}

// A process that finds the lock held stands by: it is ACTIVE, so a second worker boots, and
// what only a leader does is withheld. A row that needs a leader says so.
func TestStandbyIsActiveAndWithholdsDurableOnDSN(t *testing.T) {
	s := newSite(t)
	first := s.process()
	first.start()
	s.active(first.f)
	second := s.process(ledger, module{id: "aiops/plain", inject: []string{"sql"}})
	k := second.consume()
	second.start()
	s.active(second.f)
	if err := second.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if terms, purge := k.held(); terms != 0 || purge != nil {
		t.Errorf("a consumer of durable ran %d times beside a standby", terms)
	}
	if got := second.launch.Waits(); len(got) != 1 || !strings.Contains(got["row-0"], "another process leads") {
		t.Errorf("the rows wait for %q, want row-0 alone to wait for the leader", got)
	}
	s.want("schemas of the standby", `SELECT nspname::text FROM pg_namespace WHERE nspname = 'ledger'`)
	// A row that is mounted while it stands by waits for the same.
	second.compose(module{id: "aiops/plain"}, ledger)
	if got := second.launch.Waits(); len(got) != 1 || !strings.Contains(got["row-1"], "another process leads") {
		t.Errorf("after a reload the rows wait for %q, want row-1 alone", got)
	}
}

// The standby leads once the leader is gone, and makes what its own rows declare.
func TestStandbyTakesOverOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSite(t)
	first := s.process()
	first.start()
	s.active(first.f)
	second := s.process(ledger)
	k := second.consume()
	second.start()
	s.active(second.f)
	s.leave(first.f)
	s.until("the standby serves durable", func() bool { _, purge := k.held(); return purge != nil })
	if second.mem.SchemaVersion(ledger.id) != 1 || len(second.launch.Waits()) != 0 {
		t.Errorf("the new leader has the ledger at version %d and rows wait for %q", second.mem.SchemaVersion(ledger.id), second.launch.Waits())
	}
	third := s.process()
	third.start()
	s.active(third.f)
	s.active(second.f)
}

// A leader whose session ends leads again on its own, with its registry read afresh and its
// consumers mounted again: no fiber fails, and a row that comes later is served.
func TestLeaderRecoversAfterSessionLossOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSite(t)
	kv := module{id: "aiops/caller", entries: []any{map[string]any{"kind": "kv"}}}
	l := s.process(kv)
	k := l.consume()
	l.start()
	s.active(l.f)
	s.until("the first term", func() bool { terms, purge := k.held(); return terms == 1 && purge != nil })
	id := l.f.ID()
	// What another leader wrote in between counts.
	s.exec(`INSERT INTO durable.durable_schema VALUES ('acme/other', 'acme__other', 3, 'd', 'detached')`)
	s.endSession()
	s.until("the second term", func() bool { terms, purge := k.held(); return terms == 2 && purge != nil })
	s.active(l.f)
	if l.f.ID() != id || l.mem.SchemaVersion("acme/other") != 3 {
		t.Errorf("fiber %d was %d; version of the other plugin = %d, want 3", l.f.ID(), id, l.mem.SchemaVersion("acme/other"))
	}
	want := []string{"create aiops/caller", "create aiops/caller"}
	s.until("a create in each term", func() bool { return slices.Equal(k.called(), want) })
	l.compose(kv, ledger)
	if got := l.mem.SchemaVersion(ledger.id); got != 1 || len(l.launch.Waits()) != 0 {
		t.Errorf("a row of the second term has version %d and rows wait for %q", got, l.launch.Waits())
	}
}

// Operations that follow each other faster than the leader pauses between two tries do not
// put the next try off.
func TestLeaderReturnsBetweenOperationsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSite(t)
	l := s.process(ledger)
	k := l.consume()
	l.start()
	s.active(l.f)
	login, _ := s.db.BootstrapRole(driver.PrincipalPlatformLogin)
	s.exec("ALTER ROLE " + login + " NOLOGIN")
	s.endSession()
	s.until("a try in the outage", func() bool { return strings.Contains(fmt.Sprint(l.launch.Waits()), "permitted to log in") })
	s.exec("ALTER ROLE " + login + " LOGIN")
	s.until("a leader", func() bool {
		if _, err := l.candidate([]module{ledger}); err != nil {
			t.Fatal(err)
		}
		if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.RolledBack}); err != nil {
			t.Fatal(err)
		}
		_, purge := k.held()
		return purge != nil
	})
}

// A purge that meets an outage of the leader is refused with the reason, which is not that the
// process has no durable row, and the same call works once the process leads again.
func TestPurgeWhileNobodyLeadsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSite(t)
	l := s.process()
	l.start()
	s.active(l.f)
	var purge sd.Purge
	kerneltest.Mount(l.root, kernel.Define(kernel.Plugin{ID: "test/purge", Apply: func(c *kernel.Context, _ any) error {
		c.When([]kernel.Dep{kernel.Need(sd.PurgeKey)}, func(w *kernel.Context) error { purge = sd.PurgeKey.Of(w); return nil })
		return nil
	}}))
	if err := l.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	call := func() error { _, err := purge.Purge(t.Context(), "acme/gone", "default"); return err }
	if err := call(); err != nil {
		t.Fatal(err)
	}
	login, _ := s.db.BootstrapRole(driver.PrincipalPlatformLogin)
	s.exec("ALTER ROLE " + login + " NOLOGIN")
	s.endSession()
	s.until("a refusal with its reason", func() bool {
		err := call()
		if err != nil && !errors.Is(err, sd.ErrNotLeading) {
			t.Fatalf("a purge in the outage = %v, want ErrNotLeading", err)
		}
		return err != nil && strings.Contains(err.Error(), "permitted to log in")
	})
	s.exec("ALTER ROLE " + login + " LOGIN")
	s.until("a purge after the outage", func() bool { return call() == nil })
}

// A row that an outage kept from its schema gets it once the database answers again, with
// no change of the composition. The launcher names why it waits.
func TestExpansionRetriesAfterAnOutageOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSite(t)
	l := s.process()
	l.start()
	s.active(l.f)
	login, _ := s.db.BootstrapRole(driver.PrincipalMigrationLogin)
	role := pgx.Identifier{login}.Sanitize()
	s.exec("ALTER ROLE " + role + " NOLOGIN")
	s.exec("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = $1", login)
	l.compose(ledger)
	s.active(l.f)
	if got := l.launch.Waits(); l.mem.SchemaVersion(ledger.id) != 0 || len(got) != 1 || !strings.HasPrefix(got["row-0"], "durable: ") {
		t.Fatalf("during the outage the ledger has version %d and the rows wait for %q", l.mem.SchemaVersion(ledger.id), got)
	}
	s.until("a try that says what is wrong", func() bool { return strings.Contains(l.launch.Waits()["row-0"], "not permitted to log in") })
	s.exec("ALTER ROLE " + role + " LOGIN")
	s.until("the schema after the outage", func() bool { return l.mem.SchemaVersion(ledger.id) == 1 && len(l.launch.Waits()) == 0 })
}

// A candidate holds its roles until it is restored, however often the plugin comes back,
// and until the next leader finds it gone where no verdict came (ADR-064 decision 28).
func TestRestoredCandidateLosesItsRolesOnDSN(t *testing.T) {
	s := newSite(t)
	l := s.process()
	l.start()
	s.active(l.f)
	const state = `SELECT state FROM durable.durable_schema WHERE plugin_id = 'aiops/ledger'`
	held := func(what string, members ...string) {
		t.Helper()
		s.want("members "+what, membersQuery, members...)
		s.want("record "+what, state, map[bool]string{true: "detached", false: "active"}[len(members) == 0])
	}
	for _, what := range []string{"of the first candidate", "of the second"} {
		if _, err := l.candidate([]module{ledger}); err != nil {
			t.Fatal(err)
		}
		held(what, "p_ledger s_runtime_login false true false")
		l.rows(nil)
		l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
		if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.RolledBack}); err != nil {
			t.Fatal(err)
		}
		held(what + ", restored")
	}
	if _, err := l.candidate([]module{ledger}); err != nil {
		t.Fatal(err)
	}
	s.leave(l.f)
	held("after the process ended", "p_ledger s_runtime_login false true false")
	f, _ := s.lead()
	s.active(f)
	held("under the next leader")
}

// A row that comes while the first term makes others is made in that term.
func TestRowMountedDuringTheFirstTermOnDSN(t *testing.T) {
	s := newSite(t)
	in, out := make(chan struct{}), make(chan struct{})
	reached := sync.OnceFunc(func() { close(in) }) // the operation ends the pass and has the row tried again
	slow := module{id: "aiops/slow", version: 1, migrator: func(context.Context, sql.Tx, sd.MigrationStep) error {
		reached()
		<-out
		return nil
	}}
	l := s.process(slow)
	l.start()
	<-in
	time.AfterFunc(200*time.Millisecond, func() { close(out) }) // the loader waits for its listeners
	g, err := l.candidate([]module{slow, ledger})
	if err != nil {
		t.Fatal(err)
	}
	s.active(l.f)
	if err := l.commit(g); err != nil {
		t.Fatal(err)
	}
	if got := l.mem.SchemaVersion(ledger.id); got != 1 || len(l.launch.Waits()) != 0 {
		t.Errorf("the ledger has version %d and rows wait for %q", got, l.launch.Waits())
	}
}

// slowly is a module whose one version takes d, or until its context ends.
func slowly(id string, d time.Duration) module {
	return module{id: id, version: 1, migrator: func(ctx context.Context, _ sql.Tx, _ sd.MigrationStep) error {
		select {
		case <-time.After(d):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
}

// A start makes every row but the slow one, wherever that stands: a required row has all of
// the time that is left, and the optional ones share it.
func TestSlowRowTakesNoTimeOfTheOthersOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSite(t)
	slow, shared := notes("aiops/slow", func(context.Context) error { return errReset })
	var before int32
	needed, all := notes("aiops/needed", func(context.Context) error { before = shared.Load(); return nil })
	needed.required = true
	l := s.process(slow, ledger, needed)
	l.startWith(aMinute)
	s.active(l.f)
	if before != 0 || all.given() <= 30*time.Second || shared.given() > 30*time.Second {
		t.Errorf("the required row had %s after %d tries of the slow one, which had %s; want all of the minute first, and half of what is left", all.given(), before, shared.given())
	}
	if got := l.launch.Waits(); l.mem.SchemaVersion(ledger.id) != 1 || l.mem.SchemaVersion(needed.id) != 1 || len(got) != 1 || got["row-0"] == "" {
		t.Errorf("the ledger is at version %d, the required row at %d and rows wait for %q; want 1, 1 and row-0", l.mem.SchemaVersion(ledger.id), l.mem.SchemaVersion(needed.id), got)
	}
}

// The loop gives a slow row longer with each try, and no try lasts for good: a row that
// never ends holds up neither another slow one nor an operation, which leaves it alone.
func TestRowThatNeverEndsHoldsUpNothingOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSite(t)
	blocked, tries := counted("aiops/blocked")
	long := slowly("aiops/long", 1500*time.Millisecond)
	l := s.process(blocked, long)
	start := time.Now()
	l.startWith(map[string]any{"bootWait": "1s"})
	s.active(l.f)
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("the start took %s", took)
	}
	if got := l.launch.Waits(); len(got) != 2 || !strings.Contains(got["row-0"], "bootWait") {
		t.Errorf("after the start the rows wait for %q, want two for bootWait", got)
	}
	s.until("the row that takes longer than bootWait", func() bool { return l.mem.SchemaVersion(long.id) == 1 })
	begun := time.Now()
	l.compose(blocked, long, ledger)
	if took := time.Since(begun); l.mem.SchemaVersion(ledger.id) != 1 || took > 10*time.Second {
		t.Errorf("the operation took %s and left the new row at version %d", took, l.mem.SchemaVersion(ledger.id))
	}
	// Nor a row that is mounted outside an operation, as one of a group that starts late: it ends
	// the try that runs, and a mount that brings no row does not.
	mount := func(id string, mods ...module) {
		t.Helper()
		rows, before := l.rows(mods), tries.Load()
		s.until("a try of the loop", func() bool { return tries.Load() > before })
		l.comp.Mount(composition.ScopeProcess, rows)
		l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: rows})
		if err := l.loader.Create(t.Context(), loader.EntrySpec{ID: id, Plugin: "test/row", Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	var ahead int32
	late, _ := notes("aiops/late", func(context.Context) error { ahead = tries.Load() - tries.cutAt.Load(); return nil })
	mount("late", blocked, long, ledger, late)
	s.until("the late row", func() bool { return l.mem.SchemaVersion(late.id) == 1 })
	if ahead != 0 {
		t.Errorf("%d tries of the slow row ended by themselves before the late one was made; want the one that ran at its mount cut, and none after it", ahead)
	}
	mount("again", blocked, long, ledger, late)
	during := tries.Load()
	time.Sleep(time.Second)
	if n := tries.Load(); n != during {
		t.Errorf("a mount that brings no row had the loop try the slow one %d times more", n-during)
	}
}

// An operation gives all the rows that were slow before it bootWait once, however many rows
// it mounts and however long the try is that runs when it begins, and the loop leaves them
// alone until it has ended.
func TestOperationWaitsOnceForSlowRowsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSite(t)
	blocked, tries := counted("aiops/blocked")
	l := s.process(blocked)
	l.startWith(map[string]any{"bootWait": "1s"})
	s.active(l.f)
	s.until("a try of eight seconds", func() bool { return tries.given() > 4*time.Second })
	begun, before := time.Now(), tries.Load()
	mods := []module{blocked, slowly("aiops/new-1", 0), slowly("aiops/new-2", 0), slowly("aiops/new-3", 0)}
	var g composition.Generation
	for n := 2; n <= len(mods); n++ { // the loader mounts the rows one after the other
		if n == 2 {
			var err error
			if g, err = l.candidate(mods[:n]); err != nil {
				t.Fatal(err)
			}
			continue
		}
		g = composition.Generation{Scope: composition.ScopeProcess, Rows: l.rows(mods[:n])}
		l.comp.Mount(composition.ScopeProcess, g.Rows)
		if err := l.loader.Create(t.Context(), loader.EntrySpec{ID: fmt.Sprintf("new-%d", n), Plugin: "test/row", Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	during := tries.Load()
	if err := l.commit(g); err != nil {
		t.Fatal(err)
	}
	took := time.Since(begun)
	for _, m := range mods[1:] {
		if v := l.mem.SchemaVersion(m.id); v != 1 {
			t.Errorf("the operation left %s at version %d", m.id, v)
		}
	}
	if took > 6*time.Second || during > before+1 {
		t.Errorf("the operation took %s and the slow row had %d tries, want one second for one more", took, during-before)
	}
	s.until("the next try of the loop", func() bool { return tries.Load() > during })
}

// While an operation is in flight nothing that it brought is detached, neither by the tries of
// the loop for a slow row beside it nor by a term that begins meanwhile (ADR-064 decision 28).
func TestOperationKeepsTheRolesOfItsCandidateOnDSN(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		run  func(testing.TB)
	}{
		{"beside a slow row", operationKeepsItsRoles},
		{"of a leader that it restarts", operationRestartsTheLeader},
		{"of a leader that it restarts beside a long migration", operationWaitsForItsOwnRow},
		{"of a leader that lost its term", operationEndsTheFirstPass},
		{"of a leader that it brings", operationBringsTheLeader},
		{"of a leader whose term begins with it", operationMeetsANewTerm},
		{"of a leader whose first pass runs", operationMeetsTheFirstPass},
		{"of a leader that comes beside an old slow row", operationMeetsAnOldRow},
		{"that goes while the loop tries its row", rollbackMeetsTheLoop},
		{"that goes while the first pass makes its row", rollbackMeetsTheFirstPass},
		{"that brings nothing beside a first pass", operationMeetsHealthyRows},
		{"that brings nothing beside a try of the loop", operationMeetsAHealthyTry},
		{"that brings a row beside several slow ones", operationMeetsSlowRows},
		{"that brings nothing beside a late row", operationMeetsALateRow},
	} {
		t.Run(c.name, func(t *testing.T) {
			if !inOwnProcess(t) {
				c.run(t)
			}
		})
	}
}

// The operation goes on over tries of the loop, the loss of its term and a rollback that failed.
func operationKeepsItsRoles(t testing.TB) {
	s := newSite(t)
	blocked := slowly("aiops/blocked", time.Hour)
	l := s.process(blocked)
	l.startWith(map[string]any{"bootWait": "1s"})
	s.active(l.f)
	s.until("a slow row", func() bool { return len(l.launch.Waits()) == 1 })
	g, err := l.candidate([]module{blocked, ledger})
	if err != nil {
		t.Fatal(err)
	}
	keeps := s.keepsRole("p_ledger")
	time.Sleep(3 * time.Second) // the loop tries each second at first
	keeps("beside a slow row")
	s.endSession()
	s.until("the loss of the term", func() bool { return strings.Contains(fmt.Sprint(l.launch.Waits()), "session") })
	s.until("the next term", func() bool {
		return !strings.Contains(fmt.Sprint(l.launch.Waits()), "session") && len(l.launch.Waits()) == 1
	})
	keeps("in the next term")
	if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.RollbackFailed}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	keeps("after a rollback that failed")
	if err := l.commit(g); err != nil {
		t.Fatal(err)
	}
	keeps("after the commit")
}

// keepsRole returns a check that the grant of role is the one of now: one that is taken and
// given again is another row of the catalog. The one with ADMIN is of the login that made the role.
func (s *site) keepsRole(role string) func(when string) {
	s.t.Helper()
	grant := func() (oid string) {
		s.t.Helper()
		if err := s.admin.QueryRow(s.t.Context(), "SELECT coalesce(string_agg(m.oid::text, ' '), 'none') FROM pg_auth_members m JOIN pg_roles r ON r.oid = m.roleid WHERE r.rolname = $1 AND NOT m.admin_option",
			s.db.RolePrefix+role).Scan(&oid); err != nil {
			s.t.Fatal(err)
		}
		return oid
	}
	first := grant()
	return func(when string) {
		s.t.Helper()
		if got := grant(); first == "none" || got != first {
			s.t.Errorf("%s: the login holds the role of the candidate by the grant %s, and had %s", when, got, first)
		}
	}
}

// noted counts the tries of a module, and holds the time that the last one was given. A case
// reads there what the leader promises a row, which no speed of the machine changes.
type noted struct {
	atomic.Int32
	limit atomic.Int64
	cut   atomic.Int32 // the tries that ended before their time
	cutAt atomic.Int32 // the number of the last of them
}

func (n *noted) given() time.Duration { return time.Duration(n.limit.Load()) }

// counted is a module whose one version never ends, with the number of its tries.
func counted(id string) (module, *noted) {
	return notes(id, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
}

// notes is a module whose one version is run.
func notes(id string, run func(context.Context) error) (module, *noted) {
	n := &noted{}
	return module{id: id, version: 1, migrator: func(ctx context.Context, _ sql.Tx, _ sd.MigrationStep) error {
		end, bounded := ctx.Deadline()
		limit := time.Duration(math.MaxInt64)
		if bounded {
			limit = time.Until(end)
		}
		n.limit.Store(int64(limit))
		n.Add(1)
		err := run(ctx)
		if ctx.Err() != nil && (!bounded || time.Now().Before(end)) {
			n.cut.Add(1)
			n.cutAt.Store(n.Load())
		}
		return err
	}}, n
}

// errReset is of a try that says nothing of its row, and leaves the time of the pass to the others.
var errReset = errors.New("the connection was reset")

// aMinute is a bootWait that no healthy row comes near on any machine, for a case with no
// row that takes all of it.
var aMinute = map[string]any{"bootWait": "1m"}

// An operation that changes the row of durable, too, is in flight for the next activation as it
// was for the last one.
func operationRestartsTheLeader(t testing.TB) {
	s := newSite(t)
	blocked, tries := counted("aiops/blocked")
	l := s.process(blocked)
	l.startWith(map[string]any{"bootWait": "1s"})
	s.active(l.f)
	restart := func(wait string) {
		t.Helper()
		if err := l.f.Update(t.Context(), map[string]any{"rolePrefix": s.db.RolePrefix, "bootWait": wait}); err != nil {
			t.Fatal(err)
		}
		s.active(l.f)
	}
	g, err := l.candidate([]module{blocked, ledger})
	if err != nil {
		t.Fatal(err)
	}
	keeps := s.keepsRole("p_ledger")
	restart("2s")
	during := tries.Load()
	time.Sleep(3 * time.Second)
	keeps("under the next activation")
	if n := tries.Load() - during; n != 0 {
		t.Errorf("the loop tried the slow row %d times during the operation", n)
	}
	begun := time.Now()
	if err := l.commit(g); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(begun); took > time.Second {
		t.Errorf("the end of the operation took %s", took)
	}
	keeps("after the commit")
	s.until("the next try of the loop", func() bool { return tries.Load() > during })

	// What a restored candidate brought is known after two restarts, the one of the rollback
	// among them.
	extra := slowly("aiops/extra", 0)
	if g, err = l.candidate([]module{blocked, ledger, extra}); err != nil {
		t.Fatal(err)
	}
	restart("1s")
	l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: l.rows([]module{blocked, ledger}), Unmounted: g.Rows[2:]}) // composed and disabled
	restart("2s")
	if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.RolledBack}); err != nil {
		t.Fatal(err)
	}
	s.want("record", `SELECT state FROM durable.durable_schema WHERE plugin_id = 'aiops/extra'`, "detached")
}

// A row that an operation brings has no limit, also where the operation restarts the leader,
// whose first pass makes the row.
func operationWaitsForItsOwnRow(t testing.TB) {
	s := newSite(t)
	l := s.process()
	l.launch.Boot() // the start of durable waits for bootWait alone from here on
	l.startWith(map[string]any{"bootWait": "1s"})
	s.active(l.f)
	if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.Running, Stage: reload.StageApply}); err != nil {
		t.Fatal(err)
	}
	long := slowly("aiops/long", 3*time.Second)
	g := composition.Generation{Scope: composition.ScopeProcess, Rows: l.rows([]module{long})}
	l.comp.Mount(composition.ScopeProcess, g.Rows)
	if err := l.f.Update(t.Context(), map[string]any{"rolePrefix": s.db.RolePrefix, "bootWait": "1100ms"}); err != nil {
		t.Fatal(err)
	}
	s.active(l.f)
	if v, waits := l.mem.SchemaVersion(long.id), l.launch.Waits(); v != 1 || len(waits) != 0 {
		t.Errorf("the verdict finds the new row at version %d and rows that wait for %q, want 1 and none", v, waits)
	}
	if err := l.commit(g); err != nil {
		t.Fatal(err)
	}
}

// The first pass of a term ends with the operation whose rows it waits for, and the leader
// goes on without the one that never ends.
func operationEndsTheFirstPass(t testing.TB) {
	s := newSite(t)
	l := s.process()
	k := l.consume()
	l.startWith(map[string]any{"bootWait": "1s"})
	s.active(l.f)
	if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.Running, Stage: reload.StageApply}); err != nil {
		t.Fatal(err)
	}
	blocked, tries := counted("aiops/blocked")
	l.comp.Mount(composition.ScopeProcess, l.rows([]module{blocked}))
	s.endSession()
	s.until("the first pass of the next term", func() bool { return tries.Load() == 1 })
	time.Sleep(3 * time.Second) // longer than bootWait
	if _, purge := k.held(); purge != nil || tries.Load() != 1 {
		t.Errorf("the pass gave up its row before the operation ended: %d tries", tries.Load())
	}
	l.comp.Mount(composition.ScopeProcess, l.rows(nil))
	begun := time.Now()
	if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.RolledBack}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(begun); took > 2*time.Second {
		t.Errorf("the end of the operation took %s", took)
	}
	s.until("a leader", func() bool { _, purge := k.held(); return purge != nil })
}

// An operation that begins while a new term reads the registry waits for no row of its first
// pass, which would wait for the end of that operation. The row that it brings has no limit.
func operationMeetsANewTerm(t testing.TB) {
	s := newSite(t)
	blocked, long := slowly("aiops/blocked", time.Hour), slowly("aiops/long", 2*time.Second)
	l := s.process(blocked)
	l.startWith(map[string]any{"bootWait": "1s"})
	s.active(l.f)
	other, err := pgx.Connect(t.Context(), s.db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close(context.Background()) }()
	tx, err := other.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "LOCK TABLE durable.durable_schema IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	s.endSession()
	s.until("the loss of the term", func() bool { return strings.Contains(fmt.Sprint(l.launch.Waits()), "session") })
	s.until("the next term at the registry", func() bool { return s.waiting() != 0 })
	begun := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	go func() {
		begun <- errors.Join(l.reload.Progress(ctx, reload.Result{Status: reload.Running, Stage: reload.StageApply}), ctx.Err())
	}()
	time.Sleep(300 * time.Millisecond) // the operation waits by now
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-begun; err != nil {
		t.Fatalf("the operation has not begun: %v", err)
	}
	g := composition.Generation{Scope: composition.ScopeProcess, Rows: l.rows([]module{blocked, long})}
	l.comp.Mount(composition.ScopeProcess, g.Rows)
	if err := l.loader.Create(t.Context(), loader.EntrySpec{ID: "new", Plugin: "test/row", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if v := l.mem.SchemaVersion(long.id); v != 1 {
		t.Errorf("the verdict finds the new row at version %d and rows that wait for %q", v, l.launch.Waits())
	}
	if err := l.commit(g); err != nil {
		t.Fatal(err)
	}
}

// waiting counts the statements that wait for a table.
func (s *site) waiting() (n int) {
	s.t.Helper()
	if err := s.admin.QueryRow(s.t.Context(), "SELECT count(*) FROM pg_locks WHERE locktype = 'relation' AND NOT granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())").Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

// An operation that begins ends the first pass of a term as it ends a try of the loop. A row
// that the pass did not get to the end of has bootWait then, and is slow for the operation
// when that is over.
func operationMeetsTheFirstPass(t testing.TB) {
	s := newSite(t)
	const bootWait = 4 * time.Second
	blocked, tries := counted("aiops/blocked")
	l := s.process()
	l.startWith(map[string]any{"bootWait": bootWait.String()})
	s.active(l.f)
	rows := l.rows([]module{blocked})
	l.comp.Mount(composition.ScopeProcess, rows)
	l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: rows})
	s.endSession()
	s.until("the first pass of the next term", func() bool { return tries.Load() == 1 })
	begun := time.Now()
	if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.Running, Stage: reload.StageApply}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(begun); took > bootWait*3/2 {
		t.Errorf("the operation began after %s", took)
	}
	time.Sleep(2 * time.Second)
	if n := tries.Load(); n != 2 {
		t.Errorf("the slow row had %d tries more in the operation, want the one of its begin", n-1)
	}
	if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.RolledBack}); err != nil {
		t.Fatal(err)
	}
	s.until("the next try of the loop", func() bool { return tries.Load() == 3 })
}

// A leader that is new in an operation does not know which rows were slow before it. Those
// that the operation did not bring get bootWait once together, and do not hold its own.
func operationMeetsAnOldRow(t testing.TB) {
	s := newSite(t)
	first := s.process()
	first.start()
	s.active(first.f)
	var blocks atomic.Bool
	blocked, old := notes("aiops/blocked", func(ctx context.Context) error {
		if !blocks.Load() {
			return errReset
		}
		<-ctx.Done()
		return ctx.Err()
	})
	var before int32
	brought, own := notes("aiops/brought", func(context.Context) error { before = old.Load(); return nil })
	l := s.process(blocked, ledger)
	l.launch.Boot()
	l.startWith(aMinute)
	s.active(l.f)
	g, err := l.candidate([]module{blocked, ledger, brought})
	if err != nil {
		t.Fatal(err)
	}
	s.leave(first.f)
	s.until("the first pass of the next leader", func() bool { return own.Load() != 0 })
	if err := l.loader.Create(t.Context(), loader.EntrySpec{ID: "new", Plugin: "test/row", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if before != 0 || own.given() <= time.Minute || old.Load() == 0 || old.given() > 30*time.Second {
		t.Fatalf("the new row had %s after %d tries of the old one, which had %s; want no limit, 0 and half of the minute at most", own.given(), before, old.given())
	}
	if v, n := l.mem.SchemaVersion(ledger.id), l.mem.SchemaVersion(brought.id); v != 1 || n != 1 || len(l.launch.Waits()) != 1 {
		t.Errorf("the verdict finds the old row at version %d, the new one at %d and rows that wait for %q; want 1, 1 and row-0", v, n, l.launch.Waits())
	}
	// One that takes all of its time is slow for the rest of the operation.
	blocks.Store(true)
	if err := l.f.Update(t.Context(), map[string]any{"rolePrefix": s.db.RolePrefix, "bootWait": "1s"}); err != nil {
		t.Fatal(err)
	}
	s.active(l.f)
	if waits := l.launch.Waits(); !strings.Contains(waits["row-0"], "bootWait") {
		t.Errorf("the rows wait for %q, want row-0 to name bootWait", waits)
	}
	during := old.Load()
	time.Sleep(3 * time.Second)
	if n := old.Load() - during; n != 0 {
		t.Errorf("the loop tried the slow row %d times during the operation", n)
	}
	if err := l.commit(g); err != nil {
		t.Fatal(err)
	}
	s.until("the next try of the loop", func() bool { return old.Load() > during })
}

// A leader that comes with the operation heard nothing of it, and leaves what else it brought
// as it is. The end of the operation waits for no try of a slow row.
func operationBringsTheLeader(t testing.TB) {
	s := newSite(t)
	blocked, tries := counted("aiops/blocked")
	l := s.process(blocked)
	g, err := l.candidate([]module{blocked, ledger})
	if err != nil {
		t.Fatal(err)
	}
	l.startWith(map[string]any{"bootWait": "4s"})
	s.active(l.f)
	s.until("the row beside the slow one", func() bool { return l.mem.SchemaVersion(ledger.id) == 1 }) // by the loop, where its share was too short
	keeps := s.keepsRole("p_ledger")
	s.until("a try of four seconds", func() bool { return tries.given() > 3*time.Second })
	keeps("beside a slow row")
	begun := time.Now()
	if err := l.commit(g); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(begun); took > 2*time.Second {
		t.Errorf("the end of the operation took %s", took)
	}
	keeps("after the commit")
}

// restores mounts mods again, as the rollback of an operation does, and fails when the row
// that this creates waits for the leader for longer than limit.
func (l *leader) restores(limit time.Duration, mods ...module) {
	l.t.Helper()
	l.comp.Mount(composition.ScopeProcess, l.rows(mods))
	ctx, cancel := context.WithTimeout(l.t.Context(), limit)
	defer cancel()
	if err := errors.Join(l.loader.Create(ctx, loader.EntrySpec{ID: "back", Plugin: "test/row", Enabled: true}), ctx.Err()); err != nil {
		l.t.Errorf("the rollback waits for a row that has left the tree: %v", err)
	}
	if err := l.reload.Progress(l.t.Context(), reload.Result{Status: reload.RolledBack}); err != nil {
		l.t.Fatal(err)
	}
}

// A row that the operation brought fails at once, so the verdict does not wait for it, and
// the tries of the loop that follow never end by themselves. Each has a limit, and the one
// that runs when the row leaves the tree ends then.
func rollbackMeetsTheLoop(t testing.TB) {
	s := newSite(t)
	l := s.process(ledger)
	l.launch.Boot()
	l.startWith(map[string]any{"bootWait": "4s"})
	s.active(l.f)
	blocked, tries := counted("aiops/blocked")
	block := blocked.migrator
	blocked.migrator = func(ctx context.Context, tx sql.Tx, step sd.MigrationStep) error {
		if tries.Load() == 0 {
			tries.Add(1)
			return errReset
		}
		return block(ctx, tx, step)
	}
	if _, err := l.candidate([]module{ledger, blocked}); err != nil {
		t.Fatal(err)
	}
	s.until("the second try of the loop", func() bool { return tries.Load() == 3 })
	l.restores(2*time.Second, ledger)
}

// A term that begins in the operation makes the row that this one brought with no limit, and
// goes on without it once the row has left the tree.
func rollbackMeetsTheFirstPass(t testing.TB) {
	s := newSite(t)
	l := s.process(ledger)
	l.startWith(map[string]any{"bootWait": "1s"})
	s.active(l.f)
	if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.Running, Stage: reload.StageApply}); err != nil {
		t.Fatal(err)
	}
	blocked, tries := counted("aiops/blocked")
	l.comp.Mount(composition.ScopeProcess, l.rows([]module{ledger, blocked}))
	s.endSession()
	s.until("the first pass of the next term", func() bool { return tries.Load() == 1 })
	l.restores(5*time.Second, ledger)
}

// A first pass that an operation ends says nothing of the rows that it did not get to the end
// of. The verdict of the operation finds each one made that a try makes, though the operation
// mounts nothing, and the reason of the one that none does.
func operationMeetsHealthyRows(t testing.TB) {
	s := newSite(t)
	first := s.process()
	first.start()
	s.active(first.f)
	quick, begun := cutFor("aiops/quick", 1)
	slow, shared := notes("aiops/slow", func(context.Context) error { return errReset })
	l := s.process(quick, slow, ledger)
	l.launch.Boot()
	l.startWith(aMinute)
	s.active(l.f)
	s.leave(first.f)
	s.until("the first pass", func() bool { return begun.Load() == 1 })
	if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.Running, Stage: reload.StageApply}); err != nil {
		t.Fatal(err)
	}
	if begun.cut.Load() != 1 || shared.given() > 30*time.Second {
		t.Errorf("the begin of the operation ended %d tries and gave the slow row %s, want 1 and half of the minute at most", begun.cut.Load(), shared.given())
	}
	if q, v, waits := l.mem.SchemaVersion(quick.id), l.mem.SchemaVersion(ledger.id), l.launch.Waits(); q != 1 || v != 1 || len(waits) != 1 || waits["row-1"] == "" {
		t.Errorf("the verdict finds the healthy rows at version %d and %d and rows that wait for %q; want 1, 1 and row-1", q, v, waits)
	}
}

// cutFor is a module whose first tries last until something ends them, and the next one makes it.
func cutFor(id string, tries int32) (module, *noted) {
	var n *noted
	m, n := notes(id, func(ctx context.Context) error {
		if n.Load() > tries {
			return nil
		}
		<-ctx.Done()
		return ctx.Err()
	})
	return m, n
}

// A try of the loop that is ended says as little of a row that failed for an outage before,
// and is well by now. Of the rows left only those that miss something wait.
func operationMeetsAHealthyTry(t testing.TB) {
	s := newSite(t)
	quick, tries := cutFor("aiops/quick", 3)
	made := quick.migrator
	quick.migrator = func(ctx context.Context, tx sql.Tx, step sd.MigrationStep) error {
		if tries.Load() == 0 {
			tries.Add(1)
			return errReset
		}
		return made(ctx, tx, step)
	}
	l := s.process(quick, ledger)
	k := l.consume()
	l.start()
	s.active(l.f)
	s.until("the try of the loop", func() bool { return tries.Load() == 2 })
	if _, purge := k.held(); purge == nil {
		t.Fatal("no leader")
	} else if _, err := purge.Purge(t.Context(), "aiops/none", "default"); err != nil {
		t.Fatal(err)
	}
	if waits := l.launch.Waits(); len(waits) != 1 || waits["row-0"] == "" {
		t.Errorf("after a purge the rows wait for %q, want row-0 alone", waits)
	}
	s.until("the try after the purge", func() bool { return tries.Load() == 3 })
	if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.Running, Stage: reload.StageApply}); err != nil {
		t.Fatal(err)
	}
	if v, waits := l.mem.SchemaVersion(quick.id), l.launch.Waits(); v != 1 || len(waits) != 0 {
		t.Errorf("the verdict finds the row at version %d and rows that wait for %q, want 1 and none", v, waits)
	}
}

// The rows that a pass was cut for have one bootWait between them at the begin of an
// operation, however many they are, and hold no mount of it after that. The row of a remote
// plugin keeps its id, plugin and origin in an upgrade: what its new version declares is made
// before the verdict, as that of a row that the operation brings.
func operationMeetsSlowRows(t testing.TB) {
	s := newSite(t)
	first := s.process()
	first.start()
	s.active(first.f)
	const bootWait = 3 * time.Second
	var mods []module
	var tries []*noted
	for _, id := range []string{"aiops/blocked-a", "aiops/blocked-b", "aiops/blocked-c"} {
		m, n := counted(id)
		mods, tries = append(mods, m), append(tries, n)
	}
	// The first version of the second one is refused, so no pass came to the end of it.
	far, broken := module{id: "acme/one", origin: "acme/one"}, module{id: "acme/two", origin: "acme/two", entries: []any{map[string]any{"kind": "none"}}}
	l := s.process(append(slices.Clone(mods), far, broken)...)
	var made sync.Map // by scope, whether the create had time left
	kerneltest.Mount(l.root, kernel.Define(kernel.Plugin{ID: "test/kv-provider", Apply: func(c *kernel.Context, _ any) error {
		c.When([]kernel.Dep{kernel.Need(sd.Key)}, func(w *kernel.Context) error {
			return sd.Key.Of(w).Declare(w, sd.KindKV, func(ctx context.Context, _ sd.Operation, scope string) error {
				made.Store(scope, ctx.Err() == nil) // as a provider whose create asks its store
				return ctx.Err()
			})
		})
		return nil
	}}))
	l.launch.Boot()
	var pass atomic.Bool // at the first of the slow rows, which may not come to its migration in its share
	schemas := l.launch.SchemasFn
	l.launch.SchemasFn = func(e kernel.Entry, origin string) (launch.Schema, bool) {
		pass.Store(true)
		return schemas(e, origin)
	}
	l.startWith(map[string]any{"bootWait": bootWait.String()})
	s.active(l.f)
	s.leave(first.f)
	s.until("the first pass", pass.Load)
	begun := time.Now()
	if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.Running, Stage: reload.StageApply}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(begun); took > bootWait*3/2 {
		t.Errorf("the operation began after %s", took)
	}
	count := func() (n int32) {
		for _, c := range tries {
			n += c.Load()
		}
		return n
	}
	before := count()
	time.Sleep(100 * time.Millisecond) // what the loader disposes of before it mounts
	kv := []any{map[string]any{"kind": "kv"}}
	far.entries, broken.entries = kv, kv
	mods[2] = module{id: mods[2].id, entries: kv} // a slow one, whose new version has no migration
	l.comp.Mount(composition.ScopeProcess, l.rows(append(slices.Clone(mods), far, broken, ledger)))
	if err := l.loader.Create(t.Context(), loader.EntrySpec{ID: "new", Plugin: "test/row", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if n := count() - before; n != 0 { // the mount waits for one in a try alone
		t.Errorf("the slow rows had %d tries more after the begin of the operation", n)
	}
	if v, waits := l.mem.SchemaVersion(ledger.id), l.launch.Waits(); v != 1 || len(waits) != 2 {
		t.Errorf("the verdict finds the new row at version %d and rows that wait for %q, want 1 and the slow ones that did not change", v, waits)
	}
	for _, m := range []module{far, broken, mods[2]} {
		if ok, _ := made.Load(m.id); ok != true {
			t.Errorf("the verdict finds the prefix of the changed %s not made", m.id)
		}
	}
}

// A row that is mounted while the loop is at a slow one was in no pass, so nothing says why it
// waits. An operation that begins then tries it as it does a row that a pass was cut for.
func operationMeetsALateRow(t testing.TB) {
	s := newSite(t)
	blocked, tries := counted("aiops/blocked")
	var operating atomic.Bool // no try of the loop makes the late row
	quick, _ := notes("aiops/quick", func(ctx context.Context) error {
		if operating.Load() {
			return nil
		}
		<-ctx.Done()
		return ctx.Err()
	})
	l := s.process(blocked)
	l.launch.Boot()
	l.startWith(map[string]any{"bootWait": "5s"})
	s.active(l.f)
	s.until("a try of the loop", func() bool { return tries.Load() == 2 })
	rows := l.rows([]module{blocked, quick})
	l.comp.Mount(composition.ScopeProcess, rows)
	l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: rows})
	if err := l.loader.Create(t.Context(), loader.EntrySpec{ID: "late", Plugin: "test/row", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	operating.Store(true)
	if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.Running, Stage: reload.StageApply}); err != nil {
		t.Fatal(err)
	}
	if v, waits := l.mem.SchemaVersion(quick.id), l.launch.Waits(); v != 1 || len(waits) != 1 || waits["row-0"] == "" {
		t.Errorf("the verdict finds the late row at version %d and rows that wait for %q, want 1 and row-0", v, waits)
	}
}

// A row whose first try of the loop runs when an operation begins, as one of a group that
// came up after the boot, is slow for the operation as well: it waits for it once.
func TestOperationMeetsTheFirstTryOfARowOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSite(t)
	blocked, tries := counted("aiops/blocked")
	l := s.process()
	const bootWait = 2 * time.Second
	l.startWith(map[string]any{"bootWait": bootWait.String()})
	s.active(l.f)
	time.Sleep(bootWait) // what is mounted from here on is left to the loop
	rows := l.rows([]module{blocked})
	l.comp.Mount(composition.ScopeProcess, rows)
	l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: rows})
	if err := l.loader.Create(t.Context(), loader.EntrySpec{ID: "group", Plugin: "test/row", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s.until("the first try", func() bool { return tries.Load() == 1 })
	g, err := l.candidate([]module{blocked, ledger})
	if err != nil {
		t.Fatal(err)
	}
	during := tries.Load()
	if tries.cut.Load() == 0 {
		t.Error("the operation waited for the end of the try that ran")
	}
	if during > 2 || tries.given() > bootWait || l.mem.SchemaVersion(ledger.id) != 1 {
		t.Errorf("the operation gave the slow row %d tries, the last one of %s, and left the new row at version %d, want %s once and 1", during-1, tries.given(), l.mem.SchemaVersion(ledger.id), bootWait)
	}
	if err := l.commit(g); err != nil {
		t.Fatal(err)
	}
	s.until("the next try of the loop", func() bool { return tries.Load() > during })
}

// A purge ends the try of a slow row, which it would wait for, and the loop goes on after it.
func TestPurgeDoesNotWaitForASlowRowOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSite(t)
	blocked, tries := counted("aiops/blocked")
	l := s.process(blocked)
	l.startWith(map[string]any{"bootWait": "1s"})
	k := l.consume()
	s.active(l.f)
	s.until("a try of eight seconds", func() bool { return tries.given() > 4*time.Second })
	_, purge := k.held()
	begun := time.Now()
	if _, err := purge.Purge(t.Context(), "aiops/none", "default"); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(begun); took > 2*time.Second {
		t.Errorf("the purge of a scope that holds nothing took %s", took)
	}
	during := tries.Load()
	s.until("the next try of the loop", func() bool { return tries.Load() > during })
}

// What a candidate brought is detached when it is restored, also when the leader lost its
// session before the verdict, whether it leads again by then or later.
func TestRestoredCandidateOfALostTermOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	for _, later := range []bool{false, true} {
		s := newSite(t)
		l := s.process()
		k := l.consume()
		l.start()
		s.active(l.f)
		term := func(n int) {
			t.Helper()
			s.until("a term", func() bool { terms, purge := k.held(); return terms == n && purge != nil })
		}
		term(1)
		g, err := l.candidate([]module{ledger})
		if err != nil {
			t.Fatal(err)
		}
		l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: g.Rows}) // composed and disabled
		restore := func() {
			t.Helper()
			l.rows(nil)
			l.comp.Mount(composition.ScopeProcess, nil)
			if err := l.reload.Progress(t.Context(), reload.Result{Status: reload.RolledBack}); err != nil {
				t.Fatal(err)
			}
		}
		if later {
			login, _ := s.db.BootstrapRole(driver.PrincipalPlatformLogin)
			s.exec("ALTER ROLE " + pgx.Identifier{login}.Sanitize() + " NOLOGIN")
			s.endSession()
			s.until("the end of the term", func() bool { _, purge := k.held(); return purge == nil })
			restore()
			s.exec("ALTER ROLE " + pgx.Identifier{login}.Sanitize() + " LOGIN")
			term(2)
		} else {
			s.endSession()
			term(2)
			restore()
		}
		s.want("record", `SELECT state FROM durable.durable_schema WHERE plugin_id = 'aiops/ledger'`, "detached")
		s.want("members", membersQuery)
	}
}

// The leader holds a catalog to the tables in the transaction of the version.
func TestLeaderRefusesACatalogWithoutItsColumnOnDSN(t *testing.T) {
	s := newSite(t)
	bad := stateful
	bad.files = []string{"CREATE TABLE entries (tenant_id text NOT NULL, other text)"}
	l := s.process(bad)
	l.start()
	s.active(l.f)
	if got := l.launch.Waits()["row-0"]; !strings.Contains(got, "no column id") {
		t.Errorf("the row waits for %q, want the missing column", got)
	}
	s.want("tables of the version", `SELECT relname::text FROM pg_class WHERE relname = 'entries' AND relnamespace = to_regnamespace('ledger')`)
}

// The registry follows the composition once the database lets it, though the reload that
// removed the row is over.
func TestDetachIsTriedAgainAfterAnOutageOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSite(t)
	l := s.process(ledger)
	l.start()
	s.active(l.f)
	login, _ := s.db.BootstrapRole(driver.PrincipalRoleAdmin)
	role := pgx.Identifier{login}.Sanitize()
	s.exec("ALTER ROLE " + role + " NOLOGIN")
	s.exec("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = $1", login)
	l.compose()
	s.active(l.f)
	s.want("members during the outage", membersQuery, "p_ledger s_runtime_login false true false")
	if l.mem.Detached(ledger.id) {
		t.Error("the record is detached and the login still has the role")
	}
	s.exec("ALTER ROLE " + role + " LOGIN")
	s.until("the ledger is detached", func() bool { return l.mem.Detached(ledger.id) })
	s.want("members after the outage", membersQuery)
}

// What is tried again is what an outage left: a migration that was refused runs no second
// time before the composition changes.
func TestRefusedRowIsNotTriedAgainOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSite(t)
	refusals := 0
	l := s.process(
		module{id: "aiops/refused", version: 1, migrator: func(context.Context, sql.Tx, sd.MigrationStep) error {
			refusals++
			return fmt.Errorf("%w: not today", driver.ErrMigration)
		}},
		module{id: "aiops/caller", entries: []any{map[string]any{"kind": "kv"}}})
	k := l.consume()
	l.start()
	s.active(l.f)
	s.until("the reconciler", func() bool { return len(k.called()) == 1 })
	k.mu.Lock()
	k.failures = 2
	k.mu.Unlock()
	l.compose(module{id: "aiops/refused", version: 1, migrator: l.schemas[l.entries["aiops/refused"]].Migrator.(sd.Migrator)},
		module{id: "aiops/late", entries: []any{map[string]any{"kind": "kv"}}})
	if refusals != 2 {
		t.Fatalf("the migration ran %d times for two compositions", refusals)
	}
	s.until("the namespace of the other row", func() bool {
		got := l.launch.Waits()
		return len(got) == 1 && strings.Contains(got["row-0"], "not today")
	})
	if got := k.called(); refusals != 2 || len(got) != 4 {
		t.Errorf("the refused migration ran %d times, want 2, beside the calls %q", refusals, got)
	}
}

// Leadership is a lock on a session: while a migration of the old leader is in flight, the
// next one waits for its end (ADR-064 decision 9).
func TestDurableLeaderLockOnDSN(t *testing.T) {
	s := newSite(t)
	checkLeaderHandover(t, s.db, s.dsn)
}

func checkLeaderHandover(t testing.TB, db *sqlfake.Bundle, dsnFor func(string) string) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	// A test-only transaction lock lets us stop the migration after its first
	// statement without changing any production callback or timing a sleep.
	const gate = 37717
	if _, err := admin.Exec(ctx, `SELECT pg_advisory_lock($1)`, int64(gate)); err != nil {
		t.Fatal(err)
	}
	var entry kernel.Entry
	probe := kernel.Define(kernel.Plugin{ID: "aiops/handover", Apply: func(c *kernel.Context, _ any) error { entry, _ = kernel.EntryOf(c); return nil }})
	if err := kerneltest.New(t).Plugin(probe, nil).Await(ctx); err != nil {
		t.Fatal(err)
	}
	cat := sql.Catalog{}
	digest, err := cat.Digest()
	if err != nil {
		t.Fatal(err)
	}
	open := func(interrupted bool) (*kernel.Fiber, *durable.Memory) {
		root := kerneltest.New(t)
		lf, lp := launchfake.New()
		own := durableTableFn(t)
		lf.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
			if e != entry {
				return own(e, origin)
			}
			return launch.ModuleInfo{ID: probe.ID, Scope: probe.ID, Durable: launch.Durable{Catalog: cat, Entries: []any{map[string]any{
				"kind": "schema", "version": 1, "catalog": digest, "platformTables": []any{}, "migrations": []any{map[string]any{"version": 1, "kind": "expand"}},
			}}}}, true
		}
		lf.MountedFn = func() map[string]launch.MountedModule {
			return map[string]launch.MountedModule{"pending": {Entry: entry}}
		}
		lf.SchemasFn = func(kernel.Entry, string) (launch.Schema, bool) {
			ddl := `CREATE TABLE entries (tenant_id text NOT NULL);`
			if interrupted {
				ddl += ` ALTER TABLE entries ADD COLUMN abandoned boolean; SELECT pg_advisory_xact_lock(37717);`
			}
			ddl += ` ALTER TABLE entries ADD COLUMN completed boolean;`
			return launch.Schema{Migrations: fstest.MapFS{"0001_expand.sql": {Data: []byte(ddl)}}}, true
		}
		comp, cp := compositionfake.New()
		comp.Mount(composition.ScopeProcess, []composition.Row{{ID: "pending", Plugin: probe.ID, State: kernel.Pending}})
		_, tp := tenantsfake.New()
		kerneltest.Mount(root, lp, cp, tp)
		if err := root.Plugin(sqlplatform.Plugin, map[string]any{"platformDsn": dsnFor(driver.PrincipalPlatformLogin), "migrationDsn": dsnFor(driver.PrincipalMigrationLogin), "roleAdminDsn": dsnFor(driver.PrincipalRoleAdmin), "rolePrefix": db.RolePrefix}).Await(ctx); err != nil {
			t.Fatal(err)
		}
		mem := durable.NewMemory()
		return root.Plugin(durable.NewWithMemory(mem), map[string]any{"rolePrefix": db.RolePrefix}), mem
	}
	first, old := open(true)
	login, _ := db.BootstrapRole(driver.PrincipalPlatformLogin)
	migration, _ := db.BootstrapRole(driver.PrincipalMigrationLogin)
	const waiting = `SELECT EXISTS (SELECT 1 FROM pg_locks l JOIN pg_stat_activity a USING(pid)
		WHERE a.datname=current_database() AND a.usename=$1 AND l.locktype='advisory'
		AND NOT l.granted AND l.objid=$2 AND l.classid=0 AND l.objsubid=1)`
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var blocked bool
		if err := admin.QueryRow(ctx, waiting, migration, gate).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("migration did not reach the test barrier")
		}
	}
	const interrupt = `SELECT pg_terminate_backend((SELECT l.pid FROM pg_locks l JOIN pg_stat_activity a USING(pid)
		WHERE a.datname=current_database() AND a.usename=$1 AND l.locktype='advisory' AND l.granted
		AND l.objsubid=1 AND l.classid=($2::bigint >> 32)::oid AND l.objid=($2::bigint & 4294967295)::oid),3000)`
	var stopped bool
	if err := admin.QueryRow(ctx, interrupt, login, durable.LeaderLockKey).Scan(&stopped); err != nil || !stopped {
		t.Fatalf("interrupt own leader session: %v %v", stopped, err)
	}
	// Start the successor while the original transaction is still open. It
	// must wait on the handover barrier, not start competing schema DDL.
	next, mem := open(false)
	const draining = `SELECT EXISTS (SELECT 1 FROM pg_locks l JOIN pg_stat_activity a USING(pid)
		WHERE a.datname=current_database() AND a.usename=$1 AND l.locktype='advisory'
		AND NOT l.granted AND l.objsubid=2 AND l.classid=($2::bigint >> 32)::oid
		AND l.objid=($2::bigint & 4294967295)::oid)`
	bound := time.After(3 * time.Second)
	for {
		var blocked bool
		if err := admin.QueryRow(ctx, draining, login, durable.LeaderLockKey).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case <-tick.C:
		case <-bound:
			t.Fatal("successor did not wait for the in-flight migration")
		}
	}
	if _, err := admin.Exec(ctx, `SELECT pg_advisory_unlock($1)`, int64(gate)); err != nil {
		t.Fatal(err)
	}
	if err := first.Await(ctx); !errors.Is(err, kernel.ErrInactive) || old.SchemaVersion(probe.ID) != 0 {
		t.Fatalf("stale leader published migration: %v version=%d", err, old.SchemaVersion(probe.ID))
	}
	if err := next.Await(ctx); err != nil || mem.SchemaVersion(probe.ID) != 1 {
		t.Fatalf("successor: %v, version=%d", err, mem.SchemaVersion(probe.ID))
	}
	if _, err := admin.Exec(ctx, `SELECT completed FROM handover.entries LIMIT 0`); err != nil {
		t.Fatal(err)
	}
	var stale bool
	if err := admin.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_attribute WHERE attrelid='handover.entries'::regclass AND attname='abandoned' AND NOT attisdropped)`).Scan(&stale); err != nil || stale {
		t.Fatalf("stale migration survived handover: %t %v", stale, err)
	}
}

// site is one bootstrapped throwaway database whose leaders find rows mounted.
type site struct {
	t     testing.TB
	db    *sqlfake.Bundle
	admin *pgx.Conn
}

// module is the module of one mounted row, whose own fiber never runs: the leader reads
// it through the fakes of launch and composition alone.
type module struct {
	row              string // the id of the row, "" for one by its place
	id, origin       string
	required         bool
	inject, provides []string
	files            []string // the SQL of each version
	migrator         sd.Migrator
	version          int // of migrator
	catalog          sql.Catalog
	entries          []any          // beside the schema
	plugin           *kernel.Plugin // the row itself, for a test that mounts it
}

func newSite(t testing.TB) *site {
	t.Helper()
	if strings.TrimSpace(os.Getenv("AIOPS_TEST_DSN")) == "" {
		t.Skip("AIOPS_TEST_DSN is unset")
	}
	s := &site{t: t, db: sqlfake.New(t)}
	if err := ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	var err error
	if s.admin, err = pgx.Connect(t.Context(), s.db.DSN); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.admin.Close(context.Background()) })
	return s
}

// leader is one process with a durable row on the real sql-platform, and the fakes that
// stand for its launcher, its loader and its reload.
type leader struct {
	*site
	root   *kernel.Root
	f      *kernel.Fiber // of durable, not awaited
	mem    *durable.Memory
	launch *launchfake.Launcher
	comp   *compositionfake.Reader
	reload *reloadfake.Reload
	loader *loaderfake.Loader

	mu      sync.Mutex
	entries map[string]kernel.Entry // by plugin id and origin
	infos   map[kernel.Entry]launch.ModuleInfo
	schemas map[kernel.Entry]launch.Schema
	mounted map[string]launch.MountedModule
}

// lead mounts a durable leader that finds a row of each module mounted, and returns it, not
// awaited.
func (s *site) lead(mods ...module) (*kernel.Fiber, *durable.Memory) {
	s.t.Helper()
	l := s.process(mods...)
	l.start()
	return l.f, l.mem
}

// process is a process with no durable row yet, whose composition holds mods.
func (s *site) process(mods ...module) *leader {
	s.t.Helper()
	l := &leader{site: s, root: kerneltest.New(s.t), entries: map[string]kernel.Entry{}, infos: map[kernel.Entry]launch.ModuleInfo{}, schemas: map[kernel.Entry]launch.Schema{}}
	var ps [5]kernel.Plugin
	l.launch, ps[0] = launchfake.New()
	l.comp, ps[1] = compositionfake.New()
	l.reload, ps[2] = reloadfake.New()
	l.loader, ps[3] = loaderfake.New()
	_, ps[4] = tenantsfake.New()
	own := durableTableFn(s.t)
	l.launch.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if info, ok := l.infos[e]; ok {
			return info, true
		}
		return own(e, origin)
	}
	l.launch.MountedFn = func() map[string]launch.MountedModule {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.mounted
	}
	l.launch.SchemasFn = func(e kernel.Entry, _ string) (launch.Schema, bool) {
		l.mu.Lock()
		defer l.mu.Unlock()
		sc, ok := l.schemas[e]
		return sc, ok
	}
	l.launch.AvailabilityRecheckFn = func(k kernel.AnyKey) error { return l.root.Notify(context.Background(), k) }
	kerneltest.Mount(l.root, ps[:]...)
	l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: l.rows(mods)})
	if err := l.root.Plugin(sqlplatform.Plugin, map[string]any{"rolePrefix": s.db.RolePrefix, "platformDsn": s.dsn(driver.PrincipalPlatformLogin),
		"migrationDsn": s.dsn(driver.PrincipalMigrationLogin), "roleAdminDsn": s.dsn(driver.PrincipalRoleAdmin)}).Await(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	return l
}

func (s *site) dsn(principal string) string {
	s.t.Helper()
	dsn, err := BootstrapDSN(s.db.DSN, s.db.RolePrefix, principal)
	if err != nil {
		s.t.Fatal(err)
	}
	return dsn
}

// start leaves the rows all the time that they need: how long the leader waits for one is of
// the cases that set bootWait.
func (l *leader) start() { l.startWith(aMinute) }

func (l *leader) startWith(cfg map[string]any) {
	l.mem = durable.NewMemory()
	cfg = maps.Clone(cfg)
	cfg["rolePrefix"] = l.db.RolePrefix
	l.f = l.root.Plugin(durable.NewWithMemory(l.mem), cfg)
}

// rows has the launcher answer for a row of each module, and returns the rows.
func (l *leader) rows(mods []module) (rows []composition.Row) {
	l.t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.mounted = map[string]launch.MountedModule{}
	for i, m := range mods {
		entry, ok := l.entries[m.id+m.origin]
		if !ok {
			probe := kernel.Define(kernel.Plugin{ID: m.id})
			if m.plugin != nil {
				probe = *m.plugin // a copy keeps the entry
				probe.Inject = nil
			}
			probe.Apply = func(c *kernel.Context, _ any) error { entry, _ = kernel.EntryOf(c); return nil }
			if err := kerneltest.New(l.t).Plugin(probe, nil).Await(l.t.Context()); err != nil {
				l.t.Fatal(err)
			}
			l.entries[m.id+m.origin] = entry
		}
		scope := m.id
		if m.origin != "" {
			scope = m.origin
		}
		info := launch.ModuleInfo{ID: m.id, Scope: scope, Inject: m.inject, Provides: m.provides,
			Durable: launch.Durable{Catalog: m.catalog, Entries: slices.Clone(m.entries)}}
		version := max(len(m.files), m.version)
		if version != 0 {
			digest, err := m.catalog.Digest()
			if err != nil {
				l.t.Fatal(err)
			}
			e := map[string]any{"kind": "schema", "version": version, "migrator": m.migrator != nil, "catalog": digest, "platformTables": []any{}}
			files, marks := fstest.MapFS{}, []any{}
			for v := 1; v <= version; v++ {
				marks = append(marks, map[string]any{"version": v, "kind": "expand"})
				if m.migrator == nil {
					files[fmt.Sprintf("%04d_expand.sql", v)] = &fstest.MapFile{Data: []byte(m.files[v-1])}
				}
			}
			e["migrations"] = marks
			info.Durable.Entries = append(info.Durable.Entries, e)
			l.schemas[entry] = launch.Schema{Migrations: files}
			if m.migrator != nil {
				e["line"] = "main"
				l.schemas[entry] = launch.Schema{Migrator: m.migrator}
			}
		}
		l.infos[entry] = info
		id := cmp.Or(m.row, fmt.Sprintf("row-%d", i))
		l.mounted[id] = launch.MountedModule{Entry: entry, Origin: m.origin, Required: m.required}
		rows = append(rows, composition.Row{ID: id, Plugin: m.id, Origin: m.origin, State: kernel.Pending})
	}
	return rows
}

// compose runs a reload that passes and leaves the rows of mods composed.
func (l *leader) compose(mods ...module) {
	l.t.Helper()
	g, err := l.candidate(mods)
	if err := errors.Join(err, l.commit(g)); err != nil {
		l.t.Fatal(err)
	}
}

// candidate mounts a row of each module and returns the generation that holds them.
func (l *leader) candidate(mods []module) (composition.Generation, error) {
	l.t.Helper()
	ctx := l.t.Context()
	err := l.reload.Progress(ctx, reload.Result{Status: reload.Running, Stage: reload.StageApply})
	g := composition.Generation{Scope: composition.ScopeProcess, Rows: l.rows(mods)}
	l.comp.Mount(composition.ScopeProcess, g.Rows)
	return g, errors.Join(err, l.loader.Create(ctx, loader.EntrySpec{ID: fmt.Sprintf("op-%d", len(l.loader.Entries())), Plugin: "test/row", Enabled: true}))
}

func (l *leader) commit(g composition.Generation) error {
	l.comp.Commit(g)
	return l.reload.Progress(l.t.Context(), reload.Result{Status: reload.Passed})
}

// TestDurableSuiteOnDSN is the suite of durable on PostgreSQL, where the next leader reads
// from the database what the last one recorded.
func TestDurableSuiteOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	conformance.Run(t, func(t *testing.T) *conformance.Site {
		l := newSite(t).process()
		mount := func() *kernel.Fiber { l.start(); l.active(l.f); return l.f }
		candidate := func(rows []conformance.Row) (composition.Generation, error) {
			var mods []module
			var unmounted []composition.Row
			for _, r := range rows {
				if r.Unmounted {
					unmounted = append(unmounted, composition.Row{ID: r.ID, Plugin: r.Plugin, Origin: r.Origin, State: kernel.Pending})
					continue
				}
				m := module{row: r.ID, id: r.Plugin, origin: r.Origin}
				for _, k := range r.Kinds {
					m.entries = append(m.entries, map[string]any{"kind": string(k)})
				}
				for _, name := range r.External {
					m.entries = append(m.entries, map[string]any{"kind": "external", "name": name})
				}
				mods = append(mods, m)
			}
			g, err := l.candidate(mods)
			g.Unmounted = unmounted
			return g, err
		}
		registrant := func(e kernel.Entry) {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.infos[e] = launch.ModuleInfo{ID: "conformance/registrant", Provides: []string{"kv", "blob"}, Durable: launch.Durable{Entries: []any{
				map[string]any{"kind": "external", "name": "backend"}, map[string]any{"kind": "external", "name": "bucket"}}}}
		}
		return &conformance.Site{Root: l.root, Provider: mount(), Successor: mount, Registrant: registrant,
			Candidate: func(rows ...conformance.Row) error { _, err := candidate(rows); return err },
			Compose: func(rows ...conformance.Row) error {
				g, err := candidate(rows)
				return errors.Join(err, l.commit(g))
			}}
	})
}

// consume mounts a row that declares the kind kv in a When, as a provider does, and
// resolves durablePurge there. It counts the activations of the When and keeps the calls of
// the reconciler.
func (l *leader) consume() *consumer {
	l.t.Helper()
	k := &consumer{leader: l}
	kerneltest.Mount(l.root, kernel.Define(kernel.Plugin{ID: "test/kv-provider", Apply: func(c *kernel.Context, _ any) error {
		c.When([]kernel.Dep{kernel.Need(sd.Key), kernel.Need(sd.PurgeKey)}, func(w *kernel.Context) error {
			k.mu.Lock()
			k.terms, k.purge = k.terms+1, sd.PurgeKey.Of(w)
			k.mu.Unlock()
			w.Defer("term", func(context.Context) error {
				k.mu.Lock()
				defer k.mu.Unlock()
				k.purge = nil
				return nil
			})
			return sd.Key.Of(w).Declare(w, sd.KindKV, func(_ context.Context, op sd.Operation, scope string) error {
				k.mu.Lock()
				defer k.mu.Unlock()
				k.calls = append(k.calls, string(op)+" "+scope)
				if k.failures > 0 {
					k.failures--
					return errors.New("the store is away")
				}
				return nil
			})
		})
		return nil
	}}))
	return k
}

type consumer struct {
	*leader
	mu    sync.Mutex
	terms int
	purge sd.Purge // nil while the keys are withheld
	calls []string
	// failures is how many of the next calls of the reconciler fail.
	failures int
}

func (k *consumer) held() (terms int, purge sd.Purge) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.terms, k.purge
}

func (k *consumer) called() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.calls)
}

// until waits for ok, longer than a standby waits between two tries.
func (s *site) until(what string, ok func() bool) {
	s.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			s.t.Fatalf("not reached: %s", what)
		}
	}
}

// endSession ends the session that holds the lock of the leader, as a restart of
// PostgreSQL or a cut connection does.
func (s *site) endSession() {
	s.t.Helper()
	login, _ := s.db.BootstrapRole(driver.PrincipalPlatformLogin)
	var done bool
	if err := s.admin.QueryRow(s.t.Context(), `SELECT pg_terminate_backend((SELECT l.pid FROM pg_locks l JOIN pg_stat_activity a USING(pid)
		WHERE a.datname=current_database() AND a.usename=$1 AND l.locktype='advisory' AND l.granted AND l.objsubid=1
		AND l.classid=($2::bigint >> 32)::oid AND l.objid=($2::bigint & 4294967295)::oid),3000)`, login, durable.LeaderLockKey).Scan(&done); err != nil || !done {
		s.t.Fatalf("the session of the leader was not ended: %t %v", done, err)
	}
}

func (s *site) exec(query string, args ...any) {
	s.t.Helper()
	if _, err := s.admin.Exec(s.t.Context(), query, args...); err != nil {
		s.t.Fatal(err)
	}
}

// active waits for the leader and fails unless it is ACTIVE.
func (s *site) active(f *kernel.Fiber) {
	s.t.Helper()
	if err := f.Await(s.t.Context()); err != nil {
		s.t.Fatalf("durable leader: %v", err)
	}
	if st, err := f.State(s.t.Context()); err != nil || st != kernel.Active {
		s.t.Fatalf("durable leader is %s, %v; want ACTIVE", st, err)
	}
}

// leave disposes a leader, so that the next one can take the lock.
func (s *site) leave(f *kernel.Fiber) {
	s.t.Helper()
	if err := errors.Join(f.Dispose(s.t.Context()), f.Await(s.t.Context())); err != nil {
		s.t.Fatal(err)
	}
}

// want reads one column of strings and compares it with the rows wanted.
func (s *site) want(what, query string, want ...string) {
	s.t.Helper()
	rows, err := s.admin.Query(s.t.Context(), query)
	if err != nil {
		s.t.Fatalf("%s: %v", what, err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		s.t.Fatalf("%s: %v", what, err)
	}
	for i, g := range got {
		got[i] = strings.ReplaceAll(g, s.db.RolePrefix, "")
	}
	if !slices.Equal(got, want) {
		s.t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

const (
	versionsQuery = `SELECT version || ' ' || left(catalog_digest, 8) FROM ledger._aiops_schema_version`
	rlsQuery      = `SELECT relname || ' ' || relrowsecurity || ' ' || relforcerowsecurity FROM pg_class
		WHERE relnamespace = 'ledger'::regnamespace AND relkind = 'r' ORDER BY 1`
	policiesQuery = `SELECT tablename || ' ' || policyname FROM pg_policies WHERE schemaname = 'ledger' ORDER BY 1`
	// Every right of a role other than the owner on the schema, its tables and sequences.
	grantsQuery = `SELECT o.name || ' ' || g.grantee::regrole || ' ' || string_agg(g.privilege_type, ',' ORDER BY g.privilege_type)
		FROM (SELECT relname::text AS name, relowner AS owner, relacl AS acl FROM pg_class WHERE relnamespace = 'ledger'::regnamespace
			UNION ALL SELECT 'schema', nspowner, nspacl FROM pg_namespace WHERE nspname = 'ledger') o, aclexplode(o.acl) g
		WHERE g.grantee <> o.owner GROUP BY o.name, g.grantee ORDER BY 1`
	// The roles of this site alone: a server holds those of every database on it, and the
	// prefix of the site is that of the owner of the durable schema.
	membersQuery = `SELECT r.rolname || ' ' || u.rolname || ' ' || m.inherit_option || ' ' || m.set_option || ' ' || m.admin_option
		FROM pg_auth_members m JOIN pg_roles r ON r.oid = m.roleid JOIN pg_roles u ON u.oid = m.member
		WHERE split_part(r.rolname, '_', 1) = (SELECT split_part(nspowner::regrole::text, '_', 1) FROM pg_namespace WHERE nspname = 'durable')
			AND r.rolname ~ '_[pm]_' AND r.rolname !~ '_p_durable$' AND u.rolname !~ 'role_admin$' ORDER BY 1`
)

// toyLine is the line of a library with its own migrator: version 1 adds an enum value
// that version 2 uses, as River's versions 4 and 6 do, which PostgreSQL refuses in one
// transaction, and its tables carry neither tenant_id nor row-level security.
func toyLine(ran *[]sd.MigrationStep, before func(int) error) sd.Migrator {
	return func(ctx context.Context, tx sql.Tx, step sd.MigrationStep) error {
		*ran = append(*ran, step)
		raw, ok := tx.(interface{ Pgx() pgx.Tx })
		if !ok || raw.Pgx() == nil || tx.Tenant().Tenant() != "" {
			return errors.New("a migrator needs a transaction with no tenant")
		}
		if before != nil {
			if err := before(step.Version); err != nil {
				return err
			}
		}
		ddl := `CREATE TYPE state AS ENUM ('ready'); CREATE TABLE line (id bigserial PRIMARY KEY, state state NOT NULL); ALTER TYPE state ADD VALUE 'done'`
		if step.Version == 2 {
			role := pgx.Identifier{step.Role}.Sanitize()
			ddl = `ALTER TABLE line ALTER COLUMN state SET DEFAULT 'done'; CREATE TABLE leader (name text PRIMARY KEY);
				GRANT USAGE ON SCHEMA ledger TO ` + role + `; GRANT SELECT, INSERT ON line TO ` + role
		}
		_, err := raw.Pgx().Exec(ctx, ddl)
		return err
	}
}

// ADR-064 decisions 24 and 27: a schema applied by a migrator keeps what the migrator
// makes, one version in one transaction, and its participant keeps one role.
func TestMigratorSchemaKeepsItsOwnRightsOnDSN(t *testing.T) {
	s := newSite(t)
	var ran []sd.MigrationStep
	f, mem := s.lead(module{id: "aiops/ledger", inject: []string{"sqlDriver"}, provides: []string{"jobs"}, migrator: toyLine(&ran, nil), version: 2})
	s.active(f)
	role := s.db.RolePrefix + "p_ledger"
	if want := []sd.MigrationStep{{Schema: "ledger", Role: role, Version: 1}, {Schema: "ledger", Role: role, Version: 2}}; !slices.Equal(ran, want) {
		t.Fatalf("the migrator ran for %+v, want %+v", ran, want)
	}
	if mem.SchemaVersion("aiops/ledger") != 2 {
		t.Errorf("registry version = %d, want 2", mem.SchemaVersion("aiops/ledger"))
	}
	s.want("row-level security", rlsQuery, "_aiops_schema_version false false", "leader false false", "line false false")
	s.want("policies", policiesQuery)
	s.want("grants", grantsQuery, "_aiops_schema_version p_ledger SELECT", "line p_ledger INSERT,SELECT", "schema p_ledger USAGE")
	// The plugin provides jobs, so it joins the transactions of platformSql too (ADR-065 decision 10).
	s.want("memberships", membersQuery, "p_ledger s_platform_login false true false", "p_ledger s_runtime_login false true false")
	s.leave(f)
	again, _ := s.lead(module{id: "aiops/ledger", inject: []string{"sqlDriver"}, migrator: toyLine(&ran, nil), version: 2})
	s.active(again)
	if len(ran) != 2 {
		t.Errorf("a second leader ran the migrator again: %+v", ran)
	}
}

// A leader that dies between two versions of a migrator leaves the first one recorded,
// and the next leader runs the second alone.
func TestStaticMigratorOnDSN(t *testing.T) {
	s := newSite(t)
	var ran []sd.MigrationStep
	login, _ := s.db.BootstrapRole(driver.PrincipalPlatformLogin)
	killed := false
	kill := func(version int) error {
		if version != 2 || killed {
			return nil
		}
		killed = true
		var done bool
		err := s.admin.QueryRow(t.Context(), `SELECT pg_terminate_backend((SELECT l.pid FROM pg_locks l JOIN pg_stat_activity a USING(pid)
			WHERE a.datname=current_database() AND a.usename=$1 AND l.locktype='advisory' AND l.granted AND l.objsubid=1
			AND l.classid=($2::bigint >> 32)::oid AND l.objid=($2::bigint & 4294967295)::oid),3000)`, login, durable.LeaderLockKey).Scan(&done)
		if err != nil || !done {
			return fmt.Errorf("the session of the leader was not ended: %t %w", done, err)
		}
		return nil
	}
	line := module{id: "aiops/ledger", migrator: toyLine(&ran, kill), version: 2}
	first, mem := s.lead(line)
	if err := first.Await(t.Context()); !errors.Is(err, kernel.ErrInactive) {
		t.Fatalf("the leader that lost its session = %v, want ErrInactive", err)
	}
	if mem.SchemaVersion("aiops/ledger") > 1 {
		t.Fatalf("a dead leader recorded version %d", mem.SchemaVersion("aiops/ledger"))
	}
	s.want("version after the crash", `SELECT version::text FROM ledger._aiops_schema_version`, "1")
	s.want("tables after the crash", rlsQuery, "_aiops_schema_version false false", "line false false")
	next, mem := s.lead(line)
	s.active(next)
	var versions []int
	for _, step := range ran {
		versions = append(versions, step.Version)
	}
	if !slices.Equal(versions, []int{1, 2, 2}) || mem.SchemaVersion("aiops/ledger") != 2 {
		t.Fatalf("the migrator ran for %v and the registry holds %d, want [1 2 2] and 2", versions, mem.SchemaVersion("aiops/ledger"))
	}
	s.want("version after the next leader", `SELECT version::text FROM ledger._aiops_schema_version`, "2")
}

// ADR-064 decision 21 and 00:52: binary N-1 runs on schema N, and writes nothing to it.
func TestOldBinaryRunsOnNewerSchemaOnDSN(t *testing.T) {
	type row struct {
		ID string `sql:"id"`
	}
	newer := module{id: "aiops/ledger", inject: []string{"sqlDriver"},
		files:   []string{"CREATE TABLE entries (tenant_id text NOT NULL, id text PRIMARY KEY)", "CREATE TABLE notes (tenant_id text NOT NULL, id text PRIMARY KEY)"},
		catalog: sql.Catalog{Operations: []sql.OperationDecl{sql.Get[row, row]("get_note", "notes", []string{"id"})}}}
	older := newer
	older.files, older.catalog = newer.files[:1], sql.Catalog{}
	var ran []sd.MigrationStep
	line := module{id: "aiops/line", migrator: func(_ context.Context, _ sql.Tx, step sd.MigrationStep) error { ran = append(ran, step); return nil }, version: 2}
	s := newSite(t)
	f, _ := s.lead(newer, line)
	s.active(f)
	s.leave(f)
	digest, _ := newer.catalog.Digest()
	if _, err := s.admin.Exec(t.Context(), `UPDATE durable._aiops_schema_version SET version = 3, catalog_digest = 'newer'`); err != nil {
		t.Fatal(err)
	}
	line.version, ran = 1, nil
	f, mem := s.lead(older, line)
	s.active(f)
	if len(ran) != 0 {
		t.Errorf("the older binary ran the migrator: %+v", ran)
	}
	for id, want := range map[string]int{"aiops/ledger": 2, "aiops/line": 2, durable.ID: 3} {
		if got := mem.SchemaVersion(id); got != want {
			t.Errorf("registry version of %s = %d, want %d", id, got, want)
		}
	}
	s.want("version and digest", versionsQuery, "2 "+digest[:8])
	s.want("own version", `SELECT version || ' ' || catalog_digest FROM durable._aiops_schema_version`, "3 newer")
	s.want("registry", `SELECT plugin_id || ' ' || version FROM durable.durable_schema ORDER BY 1`, "aiops/durable 3", "aiops/ledger 2", "aiops/line 2")
}

// A plugin that stops injecting sqlDriver goes on with its schema, whose tables keep the
// policy of its maintenance role. An older binary that comes back, whose schema is left as
// it is, needs it (ADR-064 decisions 21, 27 and 28).
func TestPluginThatLeavesTheDriverAppliesItsNextVersionOnDSN(t *testing.T) {
	const policies = `SELECT tablename || ' ' || policyname FROM pg_policies WHERE schemaname = 'ledger' ORDER BY 1`
	m := module{id: "aiops/ledger", inject: []string{"sqlDriver"}, files: []string{"CREATE TABLE entries (tenant_id text NOT NULL, id text PRIMARY KEY)"}}
	s := newSite(t)
	f, _ := s.lead(m)
	s.active(f)
	s.leave(f)
	next := m
	next.inject, next.files = []string{"sql"}, append(slices.Clip(m.files), "CREATE TABLE more (tenant_id text NOT NULL, id text PRIMARY KEY)")
	f, mem := s.lead(next)
	s.active(f)
	s.leave(f)
	if got := mem.SchemaVersion(m.id); got != 2 {
		t.Errorf("the registry holds version %d, want 2", got)
	}
	want := []string{"entries aiops_tenant_isolation", "entries m_ledger", "more aiops_tenant_isolation"}
	s.want("policies", policies, want...)
	f, _ = s.lead(m)
	s.active(f)
	s.want("policies under the older binary", policies, want...)
	// The policy is the plugin's own in one shape alone.
	s.leave(f)
	if _, err := s.admin.Exec(t.Context(), strings.ReplaceAll("DROP POLICY own ON ledger.entries; CREATE POLICY own ON ledger.entries USING (true) WITH CHECK (true)", "own", s.db.RolePrefix+"m_ledger")); err != nil {
		t.Fatal(err)
	}
	next.files = append(slices.Clip(next.files), "SELECT 1")
	f, mem = s.lead(next)
	s.active(f)
	if got := mem.SchemaVersion(m.id); got == 3 {
		t.Error("a version was applied over a policy that admits every role")
	}
}

// ADR-064 decisions 8 and 23: a participant with no schema gets its role, a provider of
// events its maintenance role as well, which joins no transaction of platformSql as its own
// role does, and the role transaction notifies.
func TestParticipantWithoutSchemaGetsItsRoleOnDSN(t *testing.T) {
	s := newSite(t)
	if _, err := s.admin.Exec(t.Context(), "LISTEN "+driver.VersionChannel); err != nil {
		t.Fatal(err)
	}
	f, mem := s.lead(
		outboxProvider(t, "aiops/relay"),
		module{id: "aiops/chain", inject: []string{"sqlDriver"}, provides: []string{"audit"}},
		module{id: "aiops/reader", inject: []string{"sqlDriver"}},
		module{id: "aiops/caller", inject: []string{"sql"}, entries: []any{map[string]any{"kind": "kv"}}},
	)
	s.active(f)
	s.want("memberships", membersQuery, "m_relay s_runtime_login false true false",
		"p_chain s_platform_login false true false", "p_chain s_runtime_login false true false",
		"p_reader s_runtime_login false true false", "p_relay s_platform_login false true false", "p_relay s_runtime_login false true false")
	s.want("schemas", `SELECT nspname::text FROM pg_namespace WHERE nspname IN ('relay','reader','caller')`)
	s.want("registry", `SELECT plugin_id || ' ' || schema_name || ' ' || version FROM durable.durable_schema WHERE version = 0 ORDER BY 1`,
		"aiops/chain chain 0", "aiops/reader reader 0", "aiops/relay relay 0")
	if mem.SchemaVersion("aiops/reader") != 0 {
		t.Errorf("schema version of a participant with no schema = %d", mem.SchemaVersion("aiops/reader"))
	}
	told := map[string]bool{}
	for !told["relay"] || !told["reader"] {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		n, err := s.admin.WaitForNotification(ctx)
		cancel()
		if err != nil {
			t.Fatalf("the role transactions notified %v alone: %v", told, err)
		}
		told[n.Payload] = true
	}
	s.leave(f)
	again, _ := s.lead(module{id: "aiops/reader", inject: []string{"sqlDriver"}})
	s.active(again)
}

// One module that cannot be expanded costs its own row alone.
func TestBadModuleDoesNotStopTheOthersOnDSN(t *testing.T) {
	s := newSite(t)
	good := []string{"CREATE TABLE entries (tenant_id text NOT NULL, id text PRIMARY KEY)"}
	f, mem := s.lead(
		module{id: "aiops/broken", files: []string{"CREATE TABLE entries (tenant_id text NOT NULL); SELECT * FROM absent"}},
		module{id: "aiops/bare", files: []string{"CREATE TABLE entries (id text PRIMARY KEY)"}},
		module{id: "aiops/second", files: []string{good[0], "CREATE TABLE more (id text)"}},
		module{id: "aiops/ledger", files: good},
	)
	s.active(f)
	for id, want := range map[string]int{"aiops/broken": 0, "aiops/bare": 0, "aiops/second": 1, "aiops/ledger": 1} {
		if got := mem.SchemaVersion(id); got != want {
			t.Errorf("version of %s = %d, want %d", id, got, want)
		}
	}
	s.want("tables", `SELECT schemaname || '.' || tablename FROM pg_tables WHERE schemaname IN ('broken','bare','second','ledger') AND tablename !~ '^_' ORDER BY 1`,
		"ledger.entries", "second.entries")
}

// ADR-064 decision 27: each version is one migration transaction, which no file can end.
func TestMigrationCannotCommitOnDSN(t *testing.T) {
	s := newSite(t)
	f, mem := s.lead(
		module{id: "aiops/commit", files: []string{"CREATE TABLE leaked (tenant_id text NOT NULL); COMMIT;"}},
		module{id: "aiops/rollback", files: []string{"CREATE TABLE leaked (tenant_id text NOT NULL); ROLLBACK; CREATE TABLE leaked (tenant_id text NOT NULL);"}},
		module{id: "aiops/block", files: []string{"CREATE TABLE leaked (tenant_id text NOT NULL); DO $$ BEGIN COMMIT; END $$;"}},
		// What the wrapping of a file must not break: a table altered by the file that
		// makes it, a function whose body is quoted with dollars, and a comment at the end.
		module{id: "aiops/ledger", files: []string{"CREATE TABLE entries (tenant_id text NOT NULL); ALTER TABLE entries ADD COLUMN id text;\n" +
			"CREATE FUNCTION one() RETURNS int LANGUAGE plpgsql AS $$ BEGIN RETURN 1; END $$;\nSELECT 'it''s'; -- the end"}},
	)
	s.active(f)
	for _, id := range []string{"aiops/commit", "aiops/rollback", "aiops/block"} {
		if mem.SchemaVersion(id) != 0 {
			t.Errorf("%s was recorded at version %d", id, mem.SchemaVersion(id))
		}
	}
	s.want("tables", `SELECT schemaname || '.' || tablename FROM pg_tables WHERE tablename IN ('leaked','entries')`, "ledger.entries")
	s.want("version", versionsQuery, "1 4f53cda1")
}

// ADR-064 decision 9: the registry in the database holds every namespace, so the next
// leader knows those of a plugin that is mounted no more, also past one page of rows.
func TestRegistryKeepsNamespacesOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSite(t)
	f, _ := s.lead(
		module{id: "aiops/scoped", origin: "acme/one", entries: []any{map[string]any{"kind": "kv"}}},
		module{id: "aiops/scoped", origin: "acme/two", entries: []any{map[string]any{"kind": "secretScope"}}},
		module{id: "aiops/ledger", inject: []string{"events"}, files: []string{"CREATE TABLE entries (tenant_id text NOT NULL)"},
			entries: []any{map[string]any{"kind": "jobKind", "name": "scan", "class": "report"}}},
	)
	s.active(f)
	s.want("namespaces", `SELECT concat_ws(' ', scope, tenant, kind, name, plugin_id, state) FROM durable.durable_namespace ORDER BY 1`,
		"acme/one default kv acme/one aiops/scoped active", "acme/two default secrets acme/two aiops/scoped active",
		"aiops/ledger default events aiops/ledger aiops/ledger active", "aiops/ledger default jobs ledger aiops/ledger active")
	s.leave(f)
	// Three kinds in each of 7,000 scopes, so that a page of 10,000 cuts the rows of one.
	if _, err := s.admin.Exec(t.Context(), `INSERT INTO durable.durable_namespace
		SELECT 'bulk/s' || lpad(i::text, 5, '0'), 'default', kind, 'n', 'aiops/scoped', 'detached' FROM generate_series(1, 7000) i, unnest(ARRAY['blob','kv','secrets']) kind`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.admin.Exec(t.Context(), `INSERT INTO durable.durable_schema
		SELECT 'bulk/s' || i, 'bulk__s' || i, 1, 'd', 'detached' FROM generate_series(1, 10050) i`); err != nil {
		t.Fatal(err)
	}
	f, mem := s.lead()
	s.active(f)
	for _, i := range []int{1, 3333, 3334, 3335, 6667, 7000} { // both sides of each cut
		if got := mem.Namespaces(fmt.Sprintf("bulk/s%05d", i), "default"); len(got) != 3 {
			t.Fatalf("the ledger holds %d namespaces of scope %d, want 3", len(got), i)
		}
	}
	for i := 1; i <= 10050; i++ {
		if mem.SchemaVersion(fmt.Sprintf("bulk/s%d", i)) != 1 {
			t.Fatalf("the ledger holds no schema %d", i)
		}
	}
	if got := mem.Namespaces("acme/one", "default"); len(got) != 1 {
		t.Errorf("namespaces of a plugin that is mounted no more = %v", got)
	}
}

// boot holds a copy of the derivation of names, since it imports no package of sql; the
// copy agrees with the one of the driver, which the plugins use (ADR-064 decision 26).
func TestDerivedNamesAgree(t *testing.T) {
	for _, id := range []string{"aiops/kv-postgres", "acme/events-poll", "aiops-test/ev-m", "acme-corp/" + strings.Repeat("long-", 20) + "name", "aiops/" + strings.Repeat("a", 45),
		"", "aiops", "aiops/", "aiops/a--b", "aiops/a/b", "Aiops/a", "aiops/" + strings.Repeat("a", 129)} {
		want, err := driver.DerivedName(id)
		got, bootErr := boot.DurableName(id)
		if got != want || (err == nil) != (bootErr == nil) {
			t.Errorf("boot derives %q, %v of %q; the driver %q, %v", got, bootErr, id, want, err)
		}
		if err != nil {
			continue
		}
		for kind, role := range map[byte]func(string, string) (string, error){'p': driver.PluginRole, 'm': driver.MaintenanceRole} {
			want, err := role("site_", id)
			if got, bootErr := boot.DurableRoleName("site_", kind, want[len("site_p_"):]); got != want || err != nil || bootErr != nil {
				t.Errorf("boot names the role %q, %v; the driver %q, %v", got, bootErr, want, err)
			}
		}
	}
}

func TestIdleLeaderLosesLockOnDSN(t *testing.T) {
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if strings.TrimSpace(dsn) == "" {
		t.Skip("AIOPS_TEST_DSN is unset")
	}
	ctx := t.Context()
	db := sqlfake.New(t)
	if err := ApplyBootstrap(ctx, db.DSN, db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	dsnFor := func(p string) string {
		s, e := BootstrapDSN(db.DSN, db.RolePrefix, p)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	root := kerneltest.New(t)
	lf, lp := launchfake.New()
	lf.TableFn = durableTableFn(t)
	_, tp := tenantsfake.New()
	_, cp := compositionfake.New()
	kerneltest.Mount(root, lp, tp, cp)
	if err := root.Plugin(sqlplatform.Plugin, map[string]any{"platformDsn": dsnFor(driver.PrincipalPlatformLogin), "migrationDsn": dsnFor(driver.PrincipalMigrationLogin), "roleAdminDsn": dsnFor(driver.PrincipalRoleAdmin), "rolePrefix": db.RolePrefix}).Await(ctx); err != nil {
		t.Fatal(err)
	}
	mem := durable.NewMemory()
	if err := root.Plugin(durable.NewWithMemory(mem), map[string]any{"rolePrefix": db.RolePrefix}).Await(ctx); err != nil {
		t.Fatal(err)
	}
	admin, err := pgx.Connect(ctx, db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	login, _ := db.BootstrapRole(driver.PrincipalPlatformLogin)
	const interrupt = `SELECT pg_terminate_backend((SELECT l.pid FROM pg_locks l JOIN pg_stat_activity a USING(pid)
		WHERE a.datname=current_database() AND a.usename=$1 AND l.locktype='advisory' AND l.granted
		AND l.objsubid=1 AND l.classid=($2::bigint >> 32)::oid AND l.objid=($2::bigint & 4294967295)::oid),3000)`
	var stopped bool
	if err := admin.QueryRow(ctx, interrupt, login, durable.LeaderLockKey).Scan(&stopped); err != nil || !stopped {
		t.Fatalf("interrupt leader: %v %v", stopped, err)
	}
	err = mem.RecordNamespace(durable.ID, "scope", "tenant", sd.KindKV, "row")
	if !errors.Is(err, kernel.ErrInactive) {
		t.Fatalf("stale leader RecordNamespace = %v", err)
	}
	if rows := mem.Namespaces("scope", "tenant"); len(rows) != 0 {
		t.Fatalf("stale leader kept unpersisted namespace: %+v", rows)
	}
	var rows int
	if err := admin.QueryRow(ctx, `SELECT count(*) FROM durable.durable_namespace WHERE scope='scope' AND tenant='tenant'`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("stale leader persisted namespace: rows=%d %v", rows, err)
	}
}
