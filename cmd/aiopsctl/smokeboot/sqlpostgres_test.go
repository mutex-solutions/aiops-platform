// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	sqlpostgres "github.com/mutex-solutions/aiops-platform/plugins/sql-postgres"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

type pgEntry struct {
	ID   string `sql:"id"`
	Name string `sql:"name"`
}

type pgKey struct {
	ID string `sql:"id"`
}

type pgGuard struct {
	ID     string `sql:"id"`
	Amount int64  `sql:"amount"`
}

type pgListIn struct {
	Name string `sql:"name"`
}

type pgUpdate struct {
	ID   string `sql:"id"`
	Name string `sql:"name"`
}

// TestSQLPostgresOnDSN runs the sql-postgres row with the runtime login on a
// bootstrapped throwaway database: a plugin role is created and granted to the
// runtime login, migrations apply through sql-platform, and driver.InTx switches to
// the caller's plugin role and reaches the schema it owns.
func TestSQLPostgresOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if strings.TrimSpace(dsn) == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run the PostgreSQL sql-postgres integration case")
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
	rechecked := make(chan string, 8)
	lf.AvailabilityRecheckFn = func(k kernel.AnyKey) error {
		select {
		case rechecked <- k.Name():
		default:
		}
		return nil
	}
	_, tenantsPlugin := tenantsfake.New()
	_, compPlugin := compositionfake.New()
	kerneltest.Mount(root, launchPlugin, tenantsPlugin, compPlugin)
	catalog := sql.Catalog{Operations: []sql.OperationDecl{
		sql.Insert[pgEntry, pgEntry]("insert_entry", "entries"),
		sql.Upsert[pgEntry, pgEntry]("upsert_entry", "entries", []string{"id"}),
		sql.Get[pgKey, pgEntry]("get_entry", "entries", []string{"id"}),
		sql.GuardedUpdate[pgGuard, pgEntry]("guard_entry", "entries", []string{"id"}, sql.Guard{Column: "amount", Bound: "limit_amount"}),
		sql.List[pgListIn, pgEntry]("list_entries", "entries", []sql.Filter{{Column: "name", Op: sql.FilterEqual}}, []sql.Order{{Column: "id"}}, 10),
		sql.Count[pgListIn]("count_entries", "entries", []sql.Filter{{Column: "name", Op: sql.FilterEqual}}),
		sql.Update[pgUpdate, pgEntry]("update_entry", "entries", []string{"id"}, []string{"name"}),
		sql.Delete[pgKey, pgEntry]("delete_entry", "entries", []string{"id"}),
	}}
	digest, err := catalog.Digest()
	if err != nil {
		t.Fatal(err)
	}
	var declared atomic.Int64
	declared.Store(1)
	lf.TableFn = func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: "aiops/testrow", Durable: launch.Durable{Entries: []any{
			map[string]any{"kind": "schema", "version": declared.Load(), "migrations": []any{}, "catalog": digest, "platformTables": []any{}},
		}, Catalog: catalog}}, true
	}
	if err := root.Plugin(sqlplatform.Plugin, map[string]any{
		"platformDsn":  dsnFor(driver.PrincipalPlatformLogin),
		"migrationDsn": dsnFor(driver.PrincipalMigrationLogin),
		"roleAdminDsn": dsnFor(driver.PrincipalRoleAdmin),
		"rolePrefix":   db.RolePrefix,
	}).Await(ctx); err != nil {
		t.Fatalf("sql-platform row: %v", err)
	}
	var migration driver.MigrationSQL
	mc := root.Plugin(kernel.Define(kernel.Plugin{
		ID: "test/migration-consumer", Inject: []kernel.Dep{kernel.Need(driver.MigrationKey)},
		Apply: func(c *kernel.Context, _ any) error { migration = driver.MigrationKey.Of(c); return nil },
	}), nil)
	if err := mc.Await(ctx); err != nil {
		t.Fatalf("migration consumer: %v", err)
	}
	role, err := driver.RoleName(db.RolePrefix, driver.RoleKindPlugin, "testrow")
	if err != nil {
		t.Fatal(err)
	}
	runtimeLogin, _ := driver.BootstrapRole(db.RolePrefix, driver.PrincipalRuntimeLogin)
	if err := migration.RoleTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "CREATE ROLE "+pgx.Identifier{role}.Sanitize()+" NOLOGIN")
		return err
	}); err != nil {
		t.Fatalf("create role: %v", err)
	}
	if err := migration.RoleTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "GRANT "+pgx.Identifier{role}.Sanitize()+" TO "+pgx.Identifier{runtimeLogin}.Sanitize()+" WITH INHERIT FALSE, SET TRUE, ADMIN FALSE")
		return err
	}); err != nil {
		t.Fatalf("grant role: %v", err)
	}
	maintRole, err := driver.RoleName(db.RolePrefix, driver.RoleKindMaintenance, "testrow")
	if err != nil {
		t.Fatal(err)
	}
	if err := migration.RoleTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "CREATE ROLE "+pgx.Identifier{maintRole}.Sanitize()+" NOLOGIN")
		return err
	}); err != nil {
		t.Fatalf("create maintenance role: %v", err)
	}
	if err := migration.RoleTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "GRANT "+pgx.Identifier{maintRole}.Sanitize()+" TO "+pgx.Identifier{runtimeLogin}.Sanitize()+" WITH INHERIT FALSE, SET TRUE, ADMIN FALSE")
		return err
	}); err != nil {
		t.Fatalf("grant maintenance role: %v", err)
	}
	if err := migration.MigrationTx(ctx, "testrow", func(tx pgx.Tx) error {
		if _, err := driver.ApplyMigrations(ctx, driver.PGXSession(tx),
			driver.SchemaSpec{Name: "testrow", Role: role, MaintenanceRoles: []string{maintRole}},
			[]driver.Migration{{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: "CREATE TABLE entries (tenant_id text NOT NULL, id text NOT NULL, name text NOT NULL, amount integer NOT NULL DEFAULT 0, limit_amount integer NOT NULL DEFAULT 4, PRIMARY KEY (tenant_id, id));"}},
			driver.ApplyOptions{CatalogDigest: digest}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "GRANT USAGE ON SCHEMA testrow TO "+pgx.Identifier{role}.Sanitize()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA testrow TO "+pgx.Identifier{role}.Sanitize()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "GRANT USAGE ON SCHEMA testrow TO "+pgx.Identifier{maintRole}.Sanitize())
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA testrow TO "+pgx.Identifier{maintRole}.Sanitize())
		return err
	}); err != nil {
		t.Fatalf("ApplyMigrations: %v", err)
	}
	if err := root.Plugin(sqlpostgres.Plugin, map[string]any{"dsn": dsnFor(driver.PrincipalRuntimeLogin), "rolePrefix": db.RolePrefix}).Await(ctx); err != nil {
		t.Fatalf("sql-postgres row: %v", err)
	}
	// A version committed before LISTEN (or during reconnect) is never
	// replayed by PostgreSQL. Require a fresh check before sending any NOTIFY.
	checkSubscription := func(t testing.TB) {
		t.Helper()
		admin, err := pgx.Connect(ctx, db.DSN)
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close(ctx)
		for _, phase := range []string{"initial LISTEN", "reconnect"} {
			got := map[string]bool{}
			deadline := time.After(5 * time.Second)
			for !got["sql"] || !got["sqlDriver"] {
				select {
				case k := <-rechecked:
					got[k] = true
				case <-deadline:
					t.Fatalf("%s: missing availability recheck without a new notification: %v", phase, got)
				}
			}
			if phase == "initial LISTEN" {
				var stopped bool
				// Scope the interruption to this bundle's database, login and
				// sole version listener. Do not terminate any other connection.
				const stop = `SELECT pg_terminate_backend((SELECT pid FROM pg_stat_activity
					WHERE datname=current_database() AND usename=$1 AND query=$2), 3000)`
				if err := admin.QueryRow(ctx, stop, runtimeLogin, `LISTEN "aiops_schema_version"`).Scan(&stopped); err != nil || !stopped {
					t.Fatalf("interrupt own version listener: %v, %v", stopped, err)
				}
			}
		}
	}
	checkSubscription(t)
	var drv driver.Driver
	var sqlDB sql.DB
	cc := root.Plugin(kernel.Define(kernel.Plugin{
		ID: "test/sql-consumer", Inject: []kernel.Dep{kernel.Need(driver.DriverKey), kernel.Need(sql.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			drv, sqlDB = driver.DriverKey.Of(c), sql.Key.Of(c)
			return nil
		},
	}), nil)
	if err := cc.Await(ctx); err != nil {
		t.Fatalf("sql consumer: %v", err)
	}
	if sqlDB == nil || drv == nil {
		t.Fatal("sql consumer did not receive sql and sqlDriver")
	}
	if v, err := sqlDB.SchemaVersion(ctx); err != nil || v != 1 {
		t.Fatalf("SchemaVersion = %d, %v; want 1", v, err)
	}
	tctx := tenantsfake.As(ctx, "acme")
	if err := drv.InTx(tctx, func(tx sql.Tx) error {
		var current string
		if err := drv.Pgx(tx).QueryRow(tctx, "SELECT current_user").Scan(&current); err != nil {
			return err
		}
		if current != role {
			t.Errorf("current_user = %q, want %q", current, role)
		}
		if _, err := sql.Exec(tctx, tx, sql.Insert[pgEntry, pgEntry]("insert_entry", "entries"), pgEntry{ID: "a", Name: "n"}); err != nil {
			return err
		}
		if _, err := sql.Exec(tctx, tx, sql.Upsert[pgEntry, pgEntry]("upsert_entry", "entries", []string{"id"}), pgEntry{ID: "a", Name: "n2"}); err != nil {
			return err
		}
		got, err := sql.Exec(tctx, tx, sql.Get[pgKey, pgEntry]("get_entry", "entries", []string{"id"}), pgKey{ID: "a"})
		if err != nil {
			return err
		}
		if got.Name != "n2" {
			t.Errorf("get entry = %+v, want name n2", got)
		}
		if _, err := sql.Exec(tctx, tx, sql.GuardedUpdate[pgGuard, pgEntry]("guard_entry", "entries", []string{"id"}, sql.Guard{Column: "amount", Bound: "limit_amount"}), pgGuard{ID: "a", Amount: 2}); err != nil {
			return err
		}
		if _, err := sql.Exec(tctx, tx, sql.GuardedUpdate[pgGuard, pgEntry]("guard_entry", "entries", []string{"id"}, sql.Guard{Column: "amount", Bound: "limit_amount"}), pgGuard{ID: "a", Amount: 3}); !errors.Is(err, sql.ErrGuardNotHeld) {
			t.Errorf("guarded update beyond bound = %v, want ErrGuardNotHeld", err)
		}
		var amount int
		if err := drv.Pgx(tx).QueryRow(tctx, "SELECT amount FROM testrow.entries WHERE id = 'a'").Scan(&amount); err != nil {
			return err
		}
		if amount != 2 {
			t.Errorf("amount after guarded update = %d, want 2", amount)
		}
		rows, err := sql.ExecList(tctx, tx, sql.List[pgListIn, pgEntry]("list_entries", "entries", []sql.Filter{{Column: "name", Op: sql.FilterEqual}}, []sql.Order{{Column: "id"}}, 10), pgListIn{Name: "n2"})
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].ID != "a" {
			t.Errorf("list entries = %+v, want one row a", rows)
		}
		count, err := sql.Exec(tctx, tx, sql.Count[pgListIn]("count_entries", "entries", []sql.Filter{{Column: "name", Op: sql.FilterEqual}}), pgListIn{Name: "n2"})
		if err != nil {
			return err
		}
		if count != 1 {
			t.Errorf("count entries = %d, want 1", count)
		}
		updated, err := sql.Exec(tctx, tx, sql.Update[pgUpdate, pgEntry]("update_entry", "entries", []string{"id"}, []string{"name"}), pgUpdate{ID: "a", Name: "n3"})
		if err != nil {
			return err
		}
		if updated.Name != "n3" {
			t.Errorf("updated entry = %+v, want name n3", updated)
		}
		if _, err := sql.Exec(tctx, tx, sql.Insert[pgEntry, pgEntry]("insert_entry", "entries"), pgEntry{ID: "b", Name: "m"}); err != nil {
			return err
		}
		deleted, err := sql.Exec(tctx, tx, sql.Delete[pgKey, pgEntry]("delete_entry", "entries", []string{"id"}), pgKey{ID: "b"})
		if err != nil {
			return err
		}
		if deleted.Name != "m" {
			t.Errorf("deleted entry = %+v, want name m", deleted)
		}
		if _, err := sql.Exec(tctx, tx, sql.Get[pgKey, pgEntry]("get_entry", "entries", []string{"id"}), pgKey{ID: "b"}); !errors.Is(err, sql.ErrNotFound) {
			t.Errorf("get deleted entry = %v, want ErrNotFound", err)
		}
		var tenantID string
		if err := drv.Pgx(tx).QueryRow(tctx, "SELECT tenant_id FROM testrow.entries WHERE id = 'a'").Scan(&tenantID); err != nil {
			return err
		}
		if tenantID != "acme" {
			t.Errorf("row tenant_id = %q, want acme", tenantID)
		}
		if err := drv.As(tx, func(context.Context) error {
			var asUser string
			if err := drv.Pgx(tx).QueryRow(tctx, "SELECT current_user").Scan(&asUser); err != nil {
				return err
			}
			if asUser != role {
				t.Errorf("As current_user = %q, want %q", asUser, role)
			}
			return nil
		}); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("driver.InTx: %v", err)
	}
	if err := sqlDB.InTx(tctx, func(sql.Tx) error { return nil }); err != nil {
		t.Fatalf("sql.DB.InTx: %v", err)
	}
	if err := sqlDB.InTx(ctx, func(tx sql.Tx) error {
		_, err := sql.Exec(ctx, tx, sql.Get[pgKey, pgEntry]("get_entry", "entries", []string{"id"}), pgKey{ID: "a"})
		if !errors.Is(err, sql.ErrNotFound) {
			t.Errorf("get without tenant handle = %v, want ErrNotFound", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("sql.DB.InTx without handle: %v", err)
	}
	other := tenantsfake.As(ctx, "other")
	if err := sqlDB.InTx(other, func(tx sql.Tx) error {
		_, err := sql.Exec(other, tx, sql.Get[pgKey, pgEntry]("get_entry", "entries", []string{"id"}), pgKey{ID: "a"})
		if !errors.Is(err, sql.ErrNotFound) {
			t.Errorf("get under other tenant = %v, want ErrNotFound", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("sql.DB.InTx under other tenant: %v", err)
	}
	pool, err := drv.Pool(tctx)
	if err != nil {
		t.Fatalf("driver.Pool: %v", err)
	}
	defer pool.Close()
	var poolUser string
	if err := pool.QueryRow(tctx, "SELECT current_user").Scan(&poolUser); err != nil || poolUser != role {
		t.Fatalf("driver.Pool current_user = %q, %v; want %q", poolUser, err, role)
	}
	var poolRows int
	if err := pool.QueryRow(tctx, "SELECT count(*) FROM entries").Scan(&poolRows); err != nil || poolRows != 0 {
		t.Fatalf("driver.Pool entries via search_path = %d, %v; want 0 under forced RLS without tenant", poolRows, err)
	}
	if err := drv.Maintain(tctx, func(tx sql.Tx) error {
		var maintUser string
		if err := drv.Pgx(tx).QueryRow(tctx, "SELECT current_user").Scan(&maintUser); err != nil {
			return err
		}
		if maintUser != maintRole {
			t.Errorf("Maintain current_user = %q, want %q", maintUser, maintRole)
		}
		var total int
		if err := drv.Pgx(tx).QueryRow(tctx, "SELECT count(*) FROM testrow.entries").Scan(&total); err != nil {
			return err
		}
		if total != 1 {
			t.Errorf("Maintain rows = %d, want 1", total)
		}
		return nil
	}); err != nil {
		t.Fatalf("driver.Maintain: %v", err)
	}
	listener, err := drv.Listen(tctx, "aiops_test_channel")
	if err != nil {
		t.Fatalf("driver.Listen: %v", err)
	}
	defer func() { _ = listener.Close(context.Background()) }()
	if _, err := pool.Exec(tctx, "NOTIFY aiops_test_channel, 'ping'"); err != nil {
		t.Fatalf("NOTIFY: %v", err)
	}
	nctx, cancel := context.WithTimeout(tctx, 5*time.Second)
	defer cancel()
	note, err := listener.WaitForNotification(nctx)
	if err != nil || note.Channel != "aiops_test_channel" || note.Payload != "ping" {
		t.Fatalf("WaitForNotification = %+v, %v; want channel aiops_test_channel payload ping", note, err)
	}
	got := map[string]bool{}
	deadline := time.After(5 * time.Second)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for len(got) < 2 {
		select {
		case name := <-rechecked:
			got[name] = true
		case <-ticker.C:
			if _, err := pool.Exec(tctx, "SELECT pg_notify('aiops_schema_version', 'testrow')"); err != nil {
				t.Fatalf("pg_notify: %v", err)
			}
		case <-deadline:
			t.Fatalf("schema version notifications did not recheck both keys: %v", got)
		}
	}
	for _, name := range []string{"sql", "sqlDriver"} {
		if !got[name] {
			t.Errorf("availability recheck missing key %q (got %v)", name, got)
		}
	}
	declared.Store(2)
	var waited bool
	wc := root.Plugin(kernel.Define(kernel.Plugin{
		ID:     "test/real-wait-consumer",
		Inject: []kernel.Dep{kernel.Need(sql.Key)},
		Apply:  func(*kernel.Context, any) error { waited = true; return nil },
	}), nil)
	if st, err := wc.State(ctx); err != nil || st != kernel.Pending {
		t.Fatalf("consumer while declared version 2 > applied 1 = %v, %v; want PENDING", st, err)
	}
	declared.Store(1)
	if err := root.Notify(ctx, sql.Key); err != nil {
		t.Fatalf("Notify after version restored: %v", err)
	}
	until := time.Now().Add(5 * time.Second)
	for {
		st, err := wc.State(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if st == kernel.Active && waited {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("consumer after version restored = %v, waited=%v; want ACTIVE", st, waited)
		}
		time.Sleep(10 * time.Millisecond)
	}
	var committed, rolledBack bool
	if err := drv.InTx(tctx, func(tx sql.Tx) error {
		tx.AfterCommit(func() { committed = true })
		tx.OnRollback(func() { rolledBack = true })
		return nil
	}); err != nil || !committed || rolledBack {
		t.Fatalf("commit callbacks = %v/%v/%v; want true/false/nil", committed, rolledBack, err)
	}
	var afterFailed, onRollback bool
	failure := errors.New("force rollback")
	if err := drv.InTx(tctx, func(tx sql.Tx) error {
		tx.AfterCommit(func() { afterFailed = true })
		tx.OnRollback(func() { onRollback = true })
		if _, err := sql.Exec(tctx, tx, sql.Insert[pgEntry, pgEntry]("insert_entry", "entries"), pgEntry{ID: "rollback-row", Name: "rollback"}); err != nil {
			return err
		}
		return failure
	}); !errors.Is(err, failure) || afterFailed || !onRollback {
		t.Fatalf("rollback callbacks = %v/%v/%v; want false/true/failure", afterFailed, onRollback, err)
	}
	if err := drv.InTx(tctx, func(tx sql.Tx) error {
		_, err := sql.Exec(tctx, tx, sql.Get[pgKey, pgEntry]("get_entry", "entries", []string{"id"}), pgKey{ID: "rollback-row"})
		return err
	}); !errors.Is(err, sql.ErrNotFound) {
		t.Fatalf("rolled back row Get = %v; want ErrNotFound", err)
	}
}

// pgSite is a throwaway database with the real sql-postgres row on it. Module answers
// moduleTable for each module by its entry, so several plugins with schemas and roles of
// their own share the row, as on a site.
type pgSite struct {
	testing.TB
	root     *kernel.Root
	launcher *launchfake.Launcher
	db       *sqlfake.Bundle
	admin    *pgxpool.Pool // the superuser of the test server, for assertions only
	postgres *kernel.Fiber

	mu       sync.Mutex
	modules  map[kernel.Entry]launch.ModuleInfo
	mounting launch.ModuleInfo
}

// pgModule is one mounted consumer of sql and sqlDriver.
type pgModule struct {
	fiber *kernel.Fiber
	ctx   *kernel.Context
	db    sql.DB
	drv   driver.Driver
	spec  driver.SchemaSpec
}

// derived is the schema name of a plugin id (ADR-064 decision 26).
func derived(t testing.TB, id string) string {
	t.Helper()
	name, err := driver.DerivedName(id)
	if err != nil {
		t.Fatal(err)
	}
	return name
}

func needDSN(t testing.TB) {
	t.Helper()
	if strings.TrimSpace(os.Getenv("AIOPS_TEST_DSN")) == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run this case on PostgreSQL")
	}
}

// openSite makes the database, the launcher and the table of modules, and no SQL row.
func openSite(t testing.TB) *pgSite {
	t.Helper()
	s := &pgSite{TB: t, db: sqlfake.New(t), modules: map[kernel.Entry]launch.ModuleInfo{}}
	admin, err := pgxpool.New(t.Context(), s.db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	s.admin, s.root = admin, kerneltest.New(t)
	var p kernel.Plugin
	s.launcher, p = launchfake.New()
	s.launcher.TableFn = func(e kernel.Entry, _ string) (launch.ModuleInfo, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		// The availability check of a module asks before its Apply runs. Modules are
		// mounted one at a time, so an unknown entry is the one being mounted.
		if _, ok := s.modules[e]; !ok && s.mounting.ID != "" {
			s.modules[e] = s.mounting
		}
		info, ok := s.modules[e]
		return info, ok
	}
	s.launcher.AvailabilityRecheckFn = func(k kernel.AnyKey) error { return s.root.Notify(t.Context(), k) }
	kerneltest.Mount(s.root, p)
	t.Cleanup(s.tells)
	return s
}

func (s *pgSite) mountPostgres(conns ...string) {
	s.Helper()
	dsn, err := BootstrapDSN(s.db.DSN, s.db.RolePrefix, driver.PrincipalRuntimeLogin)
	if err != nil {
		s.Fatal(err)
	}
	if len(conns) > 0 {
		u, err := url.Parse(dsn)
		if err != nil {
			s.Fatal(err)
		}
		q := u.Query()
		q.Set("pool_max_conns", conns[0])
		u.RawQuery = q.Encode()
		dsn = u.String()
	}
	s.postgres = s.root.Plugin(sqlpostgres.Plugin, map[string]any{"dsn": dsn, "rolePrefix": s.db.RolePrefix})
	if err := s.postgres.Await(s.Context()); err != nil {
		s.Fatalf("sql-postgres row: %v", err)
	}
}

func newPGSite(t testing.TB) *pgSite {
	t.Helper()
	s := openSite(t)
	s.mountPostgres()
	return s
}

// mount mounts p as the module info and waits until it is ACTIVE.
func (s *pgSite) mount(p kernel.Plugin, cfg any, info launch.ModuleInfo) *kernel.Fiber {
	s.Helper()
	s.mu.Lock()
	s.mounting = info
	s.mu.Unlock()
	f := s.root.Plugin(p, cfg)
	s.waitActive(f, info.ID)
	return f
}

func (s *pgSite) waitActive(f *kernel.Fiber, name string) {
	s.Helper()
	s.until("module "+name+" ACTIVE", func() bool {
		st, err := f.State(s.Context())
		if err != nil || st == kernel.Failed {
			s.Fatalf("module %s: %s, %v", name, st, err)
		}
		return st == kernel.Active
	})
}

// unload disposes f and returns once its cleanup has ended.
func (s *pgSite) unload(f *kernel.Fiber) {
	s.Helper()
	ctx := context.Background()
	err := errors.Join(f.Dispose(ctx), f.Await(ctx))
	if st, serr := f.State(ctx); err != nil || serr != nil || st != kernel.Disposed {
		s.Errorf("unload: %s, %v", st, errors.Join(err, serr))
	}
}

func (s *pgSite) until(what string, ok func() bool) {
	s.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			s.Fatalf("not reached: %s", what)
		}
	}
}

// module provisions schema and roles for id, creates its tables with ddl and mounts a
// consumer of both keys. apply runs at the end of the consumer's Apply.
func (s *pgSite) module(id, ddl string, catalog sql.Catalog, apply ...func(*pgModule)) *pgModule {
	s.Helper()
	digest, err := catalog.Digest()
	if err != nil {
		s.Fatal(err)
	}
	m := &pgModule{}
	m.spec, _, err = s.db.ProvisionSchema(s.Context(), sqlfake.SchemaRequest{Name: derived(s, id), Maintenance: true,
		Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: ddl}}, Catalog: catalog, CatalogDigest: digest})
	if err != nil {
		s.Fatal(err)
	}
	m.fiber = s.mount(kernel.Define(kernel.Plugin{ID: id, Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error {
			m.ctx, m.db, m.drv = c, sql.Key.Of(c), driver.DriverKey.Of(c)
			for _, fn := range apply {
				fn(m)
			}
			return nil
		}}), nil, launch.ModuleInfo{ID: id, Scope: id, Durable: launch.Durable{Catalog: catalog, Entries: []any{
		map[string]any{"kind": "schema", "version": int64(1), "catalog": digest, "platformTables": []any{}}}}})
	return m
}

func (s *pgSite) count(table string) int {
	s.Helper()
	var n int
	if err := s.admin.QueryRow(context.Background(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		s.Errorf("count %s: %v", table, err)
	}
	return n
}

const tenantEntries = `CREATE TABLE entries (tenant_id text NOT NULL, id text NOT NULL, name text NOT NULL, PRIMARY KEY (tenant_id, id))`

var (
	putEntry      = sql.Insert[pgEntry, pgEntry]("put_entry", "entries")
	upsertEntry   = sql.Upsert[pgEntry, pgEntry]("upsert_entry", "entries", []string{"id"})
	getEntry      = sql.Get[pgKey, pgEntry]("get_entry", "entries", []string{"id"})
	entryCatalog  = sql.Catalog{Operations: []sql.OperationDecl{putEntry, upsertEntry, getEntry}}
	errParticular = errors.New("the participant's own error")
)

// identity is what decides which rows and which table an unqualified statement reaches.
func identity(ctx context.Context, tx pgx.Tx) (string, error) {
	var role, schemas string
	err := tx.QueryRow(ctx, "SELECT current_user, array_to_string(current_schemas(false), ',')").Scan(&role, &schemas)
	return role + " " + schemas, err
}

// TestAsRestoresTheCallersRoleOnDSN gives two participants and their caller a table of
// one name: a role or search_path left behind writes the caller's row into another
// schema (ADR-045:161; ADR-064 decisions 8 and 25).
func TestAsRestoresTheCallersRoleOnDSN(t *testing.T) {
	needDSN(t)
	s := newPGSite(t)
	outer := s.module("aiops-test/part-outer", tenantEntries, entryCatalog)
	inner := s.module("aiops-test/part-inner", tenantEntries, entryCatalog)
	caller := s.module("aiops-test/caller", tenantEntries, entryCatalog)
	want := func(m *pgModule) string { return m.spec.Role + " " + m.spec.Name }
	ctx := tenantsfake.As(t.Context(), "acme")
	raw := func(m *pgModule, tx sql.Tx, id string) error {
		t.Helper()
		p := m.drv.Pgx(tx)
		if got, err := identity(ctx, p); err != nil || got != want(m) {
			t.Errorf("inside As of %s: %q, %v; want %q", m.spec.Name, got, err, want(m))
		}
		_, err := p.Exec(ctx, "INSERT INTO entries VALUES (current_setting('aiops.tenant'), $1, 'participant')", id)
		return err
	}
	if err := caller.db.InTx(ctx, func(tx sql.Tx) error {
		before, err := identity(ctx, caller.drv.Pgx(tx))
		if err != nil {
			return err
		}
		if _, err := sql.Exec(ctx, tx, putEntry, pgEntry{ID: "first", Name: "caller"}); err != nil {
			return err
		}
		if err := outer.drv.As(tx, func(context.Context) error {
			if err := raw(outer, tx, "before"); err != nil {
				return err
			}
			if err := inner.drv.As(tx, func(context.Context) error { return raw(inner, tx, "nested") }); err != nil {
				return err
			}
			return raw(outer, tx, "after")
		}); err != nil {
			return err
		}
		if after, err := identity(ctx, caller.drv.Pgx(tx)); err != nil || after != before || before != want(caller) {
			t.Errorf("the caller runs as %q after As, %v; before it was %q, want %q", after, err, before, want(caller))
		}
		if _, err := sql.Exec(ctx, tx, getEntry, pgKey{ID: "first"}); err != nil {
			t.Errorf("the caller's own row after As: %v", err)
		}
		_, err = sql.Exec(ctx, tx, putEntry, pgEntry{ID: "second", Name: "caller"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for m, n := range map[*pgModule]int{caller: 2, outer: 2, inner: 1} {
		if got := s.count(m.spec.Name + ".entries"); got != n {
			t.Errorf("%s.entries holds %d rows, want %d", m.spec.Name, got, n)
		}
	}
}

// TestAsRestoresAfterErrorAndPanicOnDSN covers the ways out of As that are not a plain
// return, and the one where the restore itself fails.
func TestAsRestoresAfterErrorAndPanicOnDSN(t *testing.T) {
	needDSN(t)
	s := newPGSite(t)
	part := s.module("aiops-test/part", tenantEntries, entryCatalog)
	caller := s.module("aiops-test/caller", tenantEntries, entryCatalog)
	ctx := tenantsfake.As(t.Context(), "acme")
	put := func(tx sql.Tx, id string) error {
		_, err := sql.Exec(ctx, tx, putEntry, pgEntry{ID: id, Name: "caller"})
		return err
	}
	if err := caller.db.InTx(ctx, func(tx sql.Tx) error {
		if err := part.drv.As(tx, func(context.Context) error { return errParticular }); !errors.Is(err, errParticular) {
			t.Errorf("As = %v, want the error of the participant", err)
		}
		if err := put(tx, "after-error"); err != nil {
			return err
		}
		func() {
			defer func() {
				if got := recover(); got != errParticular {
					t.Errorf("As recovered %v, want the panic of the participant", got)
				}
			}()
			_ = part.drv.As(tx, func(context.Context) error { panic(errParticular) })
		}()
		return put(tx, "after-panic")
	}); err != nil {
		t.Fatal(err)
	}
	if own, other := s.count(caller.spec.Name+".entries"), s.count(part.spec.Name+".entries"); own != 2 || other != 0 {
		t.Fatalf("rows of the caller = %d in its schema, %d in the participant's; want 2 and 0", own, other)
	}
	// The statement of the participant fails, so the restore fails too. The savepoint then
	// makes the transaction usable for PostgreSQL, and nothing says under which role.
	var rolledBack, committed bool
	err := caller.db.InTx(ctx, func(tx sql.Tx) error {
		tx.OnRollback(func() { rolledBack = true })
		tx.AfterCommit(func() { committed = true })
		if err := put(tx, "poisoned"); err != nil {
			return err
		}
		raw := caller.drv.Pgx(tx)
		if _, err := raw.Exec(ctx, "SAVEPOINT s"); err != nil {
			return err
		}
		if err := part.drv.As(tx, func(context.Context) error {
			_, err := raw.Exec(ctx, "SELECT 1/0")
			return errors.Join(errParticular, err)
		}); !errors.Is(err, errParticular) {
			t.Errorf("As = %v, want the error of the participant", err)
		}
		if _, err := raw.Exec(ctx, "ROLLBACK TO SAVEPOINT s"); err != nil {
			return err
		}
		if err := put(tx, "under-an-unknown-role"); err == nil {
			t.Error("a typed operation ran in a transaction whose role is unknown")
		}
		return nil // the caller hides every failure
	})
	if err == nil || !rolledBack || committed {
		t.Errorf("InTx = %v, OnRollback %t, AfterCommit %t; want a refused commit", err, rolledBack, committed)
	}
	if n := s.count(caller.spec.Name + ".entries"); n != 2 {
		t.Errorf("the caller has %d rows, want the 2 it had", n)
	}
	if err := caller.db.InTx(ctx, func(tx sql.Tx) error { return put(tx, "next") }); err != nil {
		t.Errorf("the next transaction: %v", err)
	}
}

// holdCommit makes every COMMIT that inserted into table wait in PostgreSQL until free
// is called. The commit is then really in flight: a deferred constraint trigger runs
// inside COMMIT, and it waits for a lock that the test holds.
func (s *pgSite) holdCommit(table string) (free func()) {
	s.Helper()
	ctx := context.Background()
	conn, err := s.admin.Acquire(ctx)
	if err != nil {
		s.Fatal(err)
	}
	free = sync.OnceFunc(func() {
		if _, err := conn.Exec(ctx, "SELECT pg_advisory_unlock_all()"); err != nil {
			s.Errorf("free the commit: %v", err)
		}
		conn.Release()
	})
	s.Cleanup(free)
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(640025);
		CREATE FUNCTION public.hold_commit() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS
			$$ BEGIN PERFORM pg_advisory_xact_lock(640025); RETURN NULL; END $$;
		CREATE CONSTRAINT TRIGGER hold_commit AFTER INSERT ON `+table+` DEFERRABLE INITIALLY DEFERRED
			FOR EACH ROW EXECUTE FUNCTION public.hold_commit()`); err != nil {
		s.Fatal(err)
	}
	return free
}

// waitHeld waits until a backend of the site waits inside COMMIT; the call that opened
// the transaction reports its end on ended.
func (s *pgSite) waitHeld(ended chan error) {
	s.Helper()
	s.until("a commit that waits in PostgreSQL", func() bool {
		if len(ended) > 0 {
			s.Fatalf("the call ended before its commit was held: %v", <-ended)
		}
		var held bool
		if err := s.admin.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`).Scan(&held); err != nil {
			s.Fatal(err)
		}
		return held
	})
}

// txOpeners are the two forms in which a consumer opens a transaction of its own.
var txOpeners = map[string]func(*pgModule) func(context.Context, func(sql.Tx) error) error{
	"sql":       func(m *pgModule) func(context.Context, func(sql.Tx) error) error { return m.db.InTx },
	"sqlDriver": func(m *pgModule) func(context.Context, func(sql.Tx) error) error { return m.drv.InTx },
}

// TestUnloadWaitsForAnAdmittedCommitOnDSN unloads a consumer whose COMMIT is in flight
// (ADR-064 decision 25: the revocation returns only after a commit admitted before it
// has ended). The context of the call is the consumer's own, which the unload cancels.
func TestUnloadWaitsForAnAdmittedCommitOnDSN(t *testing.T) {
	needDSN(t)
	for name, open := range txOpeners {
		t.Run(name, func(t *testing.T) {
			s := newPGSite(t)
			m := s.module("aiops-test/caller", tenantEntries, entryCatalog)
			table := m.spec.Name + ".entries"
			free := s.holdCommit(table)
			ctx := tenantsfake.As(m.ctx.Std(), "acme")
			ended := make(chan error, 1)
			var after, rolledBack bool
			go func() {
				ended <- open(m)(ctx, func(tx sql.Tx) error {
					tx.AfterCommit(func() { after = true })
					tx.OnRollback(func() { rolledBack = true })
					_, err := sql.Exec(ctx, tx, putEntry, pgEntry{ID: "a", Name: "n"})
					return err
				})
			}()
			s.waitHeld(ended)
			unloaded := make(chan int, 1)
			go func() {
				s.unload(m.fiber)
				unloaded <- s.count(table) // what the database holds once the unload has returned
			}()
			<-ctx.Done()
			select {
			case <-unloaded:
				t.Error("the unload returned while the commit was in flight")
				unloaded <- s.count(table)
			case err := <-ended:
				t.Errorf("the call returned %v while its commit was in flight", err)
				ended <- err
			case <-time.After(200 * time.Millisecond):
			}
			free()
			if err := <-ended; err != nil || !after || rolledBack {
				t.Errorf("InTx = %v, AfterCommit %t, OnRollback %t; want the admitted commit", err, after, rolledBack)
			}
			if n := <-unloaded; n != 1 {
				t.Errorf("%d rows when the unload returned, want 1", n)
			}
		})
	}
}

// TestCommitRefusedAfterUnloadOnDSN unloads a consumer that is still inside its
// transaction, and then uses the view that it kept.
func TestCommitRefusedAfterUnloadOnDSN(t *testing.T) {
	needDSN(t)
	for name, open := range txOpeners {
		t.Run(name, func(t *testing.T) {
			s := newPGSite(t)
			m := s.module("aiops-test/caller", tenantEntries, entryCatalog)
			ctx := tenantsfake.As(m.ctx.Std(), "acme") // the unload cancels it, and the rollback still runs
			wrote, release, ended := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			var after, rolledBack bool
			var backend uint32
			go func() {
				ended <- open(m)(ctx, func(tx sql.Tx) error {
					tx.AfterCommit(func() { after = true })
					tx.OnRollback(func() { rolledBack = true })
					backend = m.drv.Pgx(tx).Conn().PgConn().PID()
					_, err := sql.Exec(ctx, tx, putEntry, pgEntry{ID: "a", Name: "n"})
					close(wrote)
					<-release
					return err
				})
			}()
			<-wrote
			unloaded := make(chan struct{})
			go func() { s.unload(m.fiber); close(unloaded) }()
			<-ctx.Done()
			select {
			case <-unloaded:
				t.Error("the unload returned while the transaction was open")
			case <-time.After(200 * time.Millisecond):
			}
			close(release)
			if err := <-ended; !errors.Is(err, kernel.ErrInactive) || after || !rolledBack {
				t.Errorf("InTx = %v, AfterCommit %t, OnRollback %t; want ErrInactive after a rollback", err, after, rolledBack)
			}
			<-unloaded
			ctx = tenantsfake.As(t.Context(), "acme")
			var state string
			if err := s.admin.QueryRow(t.Context(), "SELECT state FROM pg_stat_activity WHERE pid = $1", backend).Scan(&state); err != nil || state != "idle" {
				t.Errorf("the connection of the refused transaction is %q, %v; want it idle in the pool", state, err)
			}
			if err := open(m)(ctx, func(sql.Tx) error { t.Error("a transaction of an unloaded consumer ran"); return nil }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("a new transaction after the unload = %v, want ErrInactive", err)
			}
			if _, err := m.db.SchemaVersion(ctx); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("SchemaVersion after the unload = %v, want ErrInactive", err)
			}
			if n := s.count(m.spec.Name + ".entries"); n != 0 {
				t.Errorf("%d rows of a refused commit", n)
			}
		})
	}
}

// TestMaintainTakesNoCallerLeaseOnDSN pins the exemption of ADR-064 decision 30:
// Drained() runs from the disposer of the provider's registration, once the provider has
// quiesced, and reads every tenant's rows with Maintain.
func TestMaintainTakesNoCallerLeaseOnDSN(t *testing.T) {
	needDSN(t)
	s := newPGSite(t)
	rows, answered := -1, errors.New("the disposer did not run")
	var intake, pooled error
	count := func(m *pgModule, ctx context.Context) error {
		return m.drv.Maintain(ctx, func(tx sql.Tx) error {
			return m.drv.Pgx(tx).QueryRow(ctx, "SELECT count(*) FROM entries").Scan(&rows)
		})
	}
	m := s.module("aiops-test/provider", tenantEntries, entryCatalog, func(m *pgModule) {
		m.ctx.Defer("drained", func(ctx context.Context) error {
			intake = m.drv.InTx(ctx, func(sql.Tx) error { return nil })
			answered = count(m, ctx)
			p, err := m.drv.Pool(ctx)
			if err == nil {
				err = p.Ping(ctx)
			}
			pooled = err
			return nil
		})
	})
	for _, tenant := range []string{"acme", "other"} {
		ctx := tenantsfake.As(t.Context(), tenant)
		if err := m.drv.InTx(ctx, func(tx sql.Tx) error {
			_, err := sql.Exec(ctx, tx, putEntry, pgEntry{ID: tenant, Name: "n"})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	s.unload(m.fiber)
	if answered != nil || rows != 2 {
		t.Errorf("Maintain from the disposer = %d rows, %v; want the 2 rows of both tenants", rows, answered)
	}
	if pooled != nil { // the way of a provider with one role, as jobs
		t.Errorf("Pool from the disposer = %v", pooled)
	}
	if !errors.Is(intake, kernel.ErrInactive) {
		t.Errorf("InTx from the disposer = %v, want ErrInactive", intake)
	}
	s.unload(s.postgres)
	if err := count(m, t.Context()); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Maintain after the release of sql-postgres = %v, want ErrInactive", err)
	}
}

// TestListenLeavesNoSessionStateOnDSN: the role and the LISTEN of a listener are state
// of a session, so its connection never serves a transaction (ADR-064 decision 8, "a
// dedicated connection").
func TestListenLeavesNoSessionStateOnDSN(t *testing.T) {
	needDSN(t)
	s := newPGSite(t)
	m := s.module("aiops-test/part", tenantEntries, entryCatalog)
	ctx := tenantsfake.As(t.Context(), "acme")
	listening := func() (n int) {
		t.Helper()
		if err := s.admin.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND query = 'LISTEN "part_bell"'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	l, err := m.drv.Listen(ctx, "part_bell")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	for i := range 20 {
		if err := m.drv.InTx(ctx, func(tx sql.Tx) error {
			var channels int
			if err := m.drv.Pgx(tx).QueryRow(ctx, "SELECT count(*) FROM pg_listening_channels()").Scan(&channels); err != nil {
				return err
			}
			if channels != 0 {
				return errors.New("the connection of the transaction still listens")
			}
			return nil
		}); err != nil {
			t.Fatalf("transaction %d after a listener closed: %v", i, err)
		}
	}
	s.until("the session of the closed listener gone", func() bool { return listening() == 0 })
	if _, err := l.WaitForNotification(ctx); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("WaitForNotification after Close = %v, want ErrInactive", err)
	}
	if err := l.Close(ctx); err != nil {
		t.Errorf("a second Close: %v", err)
	}
	// Each end of a listener wakes the call that waits on it.
	calls, cancel := context.WithCancel(ctx)
	defer cancel()
	other := s.module("aiops-test/part-two", tenantEntries, entryCatalog)
	for _, end := range []struct {
		name string
		by   *pgModule
		ctx  context.Context
		do   func(driver.Listener)
	}{
		{"Close", m, ctx, func(l driver.Listener) {
			if err := l.Close(ctx); err != nil {
				t.Errorf("Close under a wait: %v", err)
			}
		}},
		{"the end of the context of Listen", m, calls, func(driver.Listener) { cancel() }},
		{"the unload of the participant", m, ctx, func(driver.Listener) { s.unload(m.fiber) }},
		{"the unload of sql-postgres", other, ctx, func(driver.Listener) { s.unload(s.postgres) }},
	} {
		l, err := end.by.drv.Listen(end.ctx, "part_bell")
		if err != nil {
			t.Fatalf("%s: Listen: %v", end.name, err)
		}
		waited := make(chan error, 1)
		go func() { _, err := l.WaitForNotification(ctx); waited <- err }()
		end.do(l)
		select {
		case err := <-waited:
			if !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("%s: WaitForNotification = %v, want ErrInactive", end.name, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s did not wake WaitForNotification", end.name)
		}
		s.until("the session gone after "+end.name, func() bool { return listening() == 0 })
	}
	if _, err := m.drv.Listen(ctx, "part_bell"); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Listen after the release = %v, want ErrInactive", err)
	}
}

// TestUpsertKeepsTwoTenantsApartOnDSN: the declared key of a tenant table is unique
// within a tenant, so two tenants upsert one id and each keeps its own row.
func TestUpsertKeepsTwoTenantsApartOnDSN(t *testing.T) {
	needDSN(t)
	s := newPGSite(t)
	m := s.module("aiops-test/caller", tenantEntries, entryCatalog)
	for _, step := range []struct{ tenant, name string }{{"acme", "one"}, {"other", "two"}, {"acme", "three"}} {
		ctx := tenantsfake.As(t.Context(), step.tenant)
		if err := m.db.InTx(ctx, func(tx sql.Tx) error {
			got, err := sql.Exec(ctx, tx, upsertEntry, pgEntry{ID: "same", Name: step.name})
			if err == nil && got.Name != step.name {
				t.Errorf("upsert of %s returned %+v", step.tenant, got)
			}
			return err
		}); err != nil {
			t.Fatalf("upsert of %s: %v", step.tenant, err)
		}
	}
	for tenant, want := range map[string]string{"acme": "three", "other": "two"} {
		ctx := tenantsfake.As(t.Context(), tenant)
		if err := m.db.InTx(ctx, func(tx sql.Tx) error {
			got, err := sql.Exec(ctx, tx, getEntry, pgKey{ID: "same"})
			if err == nil && got.Name != want {
				t.Errorf("tenant %s reads %q, want its own row %q", tenant, got.Name, want)
			}
			return err
		}); err != nil {
			t.Error(err)
		}
	}
	if n := s.count(m.spec.Name + ".entries"); n != 2 {
		t.Errorf("%d rows, want one for each tenant", n)
	}
}

// TestSameTableNameInTwoSchemasOnDSN: two plugins declare one operation on tables of one
// name and of different column types, so their statement texts are equal, and the calls
// share the connections of the runtime pool. PostgreSQL refuses a prepared statement
// whose result type changed ("cached plan must not change result type").
func TestSameTableNameInTwoSchemasOnDSN(t *testing.T) {
	needDSN(t)
	type numbered struct {
		ID   string `sql:"id"`
		Name int64  `sql:"name"`
	}
	put := sql.Insert[numbered, numbered]("put_entry", "entries")
	s := newPGSite(t)
	texts := s.module("aiops-test/texts", tenantEntries, entryCatalog)
	numbers := s.module("aiops-test/numbers", strings.Replace(tenantEntries, "name text", "name bigint", 1),
		sql.Catalog{Operations: []sql.OperationDecl{put}})
	ctx := tenantsfake.As(t.Context(), "acme")
	for _, id := range []string{"a", "b"} {
		if err := texts.db.InTx(ctx, func(tx sql.Tx) error {
			_, err := sql.Exec(ctx, tx, putEntry, pgEntry{ID: id, Name: "n"})
			return err
		}); err != nil {
			t.Errorf("the first plugin: %v", err)
		}
		if err := numbers.db.InTx(ctx, func(tx sql.Tx) error {
			got, err := sql.Exec(ctx, tx, put, numbered{ID: id, Name: 7})
			if err == nil && got.Name != 7 {
				t.Errorf("the second plugin wrote %+v", got)
			}
			return err
		}); err != nil {
			t.Errorf("the second plugin: %v", err)
		}
	}
}

// held mounts a consumer of need for the module info and does not wait for it.
func (s *pgSite) held(need kernel.Dep, info launch.ModuleInfo) *kernel.Fiber {
	s.Helper()
	s.mu.Lock()
	s.mounting = info
	s.mu.Unlock()
	f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: info.ID, Inject: []kernel.Dep{need},
		Apply: func(*kernel.Context, any) error { return nil }}), nil)
	s.settle()
	return f
}

func (s *pgSite) settle() {
	s.Helper()
	if err := s.root.Settle(s.Context()); err != nil {
		s.Fatal(err)
	}
}

// exec runs statements as the superuser, in place of the durable leader.
func (s *pgSite) exec(stmts ...string) {
	s.Helper()
	for _, q := range stmts {
		if _, err := s.admin.Exec(s.Context(), q); err != nil {
			s.Fatalf("%s: %v", q, err)
		}
	}
}

func (s *pgSite) wantState(f *kernel.Fiber, want kernel.State, when string) {
	s.Helper()
	if st, err := f.State(s.Context()); err != nil || st != want {
		s.Errorf("%s the consumer is %s, %v; want %s", when, st, err, want)
	}
}

// TestSQLDriverWaitsForRolesAndNamespacesOnDSN makes what a participant needs one statement
// at a time, as an interrupted leader would leave it: sqlDriver is withheld until both roles
// exist with the membership of the runtime login, its schema is applied and a
// definition-owned namespace holds its grants (ADR-064 decisions 8 and 23).
func TestSQLDriverWaitsForRolesAndNamespacesOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := openSite(t)
	if err := ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	s.mountPostgres()
	role := func(kind driver.RoleKind, name string) string {
		r, err := s.db.Role(kind, name)
		if err != nil {
			t.Fatal(err)
		}
		return pgx.Identifier{r}.Sanitize()
	}
	login, err := s.db.BootstrapRole(driver.PrincipalRuntimeLogin)
	if err != nil {
		t.Fatal(err)
	}
	to := " TO " + pgx.Identifier{login}.Sanitize() + " WITH INHERIT FALSE, SET TRUE"
	const outbox = "events_outbox"
	version := pgx.Identifier{outbox, driver.VersionTable}.Sanitize()
	for _, c := range []struct {
		id, name string
		entries  []any
		steps    []string // the consumer is ACTIVE after the last one alone
	}{
		{"aiops-test/plain", "aiops_test__plain", nil, []string{
			"CREATE ROLE " + role("p", "aiops_test__plain"),
			"GRANT " + role("p", "aiops_test__plain") + to,
		}},
		{"aiops-test/relay", "aiops_test__relay", []any{map[string]any{"kind": "definitionOwned", "key": "events", "name": outbox, "version": int64(2), "digest": strings.Repeat("a", 64)}}, []string{
			"CREATE ROLE " + role("p", "aiops_test__relay") + "; CREATE ROLE " + role("m", "aiops_test__relay"),
			"GRANT " + role("p", "aiops_test__relay") + to,
			"GRANT " + role("m", "aiops_test__relay") + to,
			"CREATE SCHEMA " + outbox,
			"CREATE FUNCTION " + outbox + ".emit() RETURNS void LANGUAGE sql AS ''; REVOKE ALL ON FUNCTION " + outbox + ".emit() FROM PUBLIC",
			"CREATE TABLE " + version + " (id integer PRIMARY KEY, version integer NOT NULL, catalog_digest text NOT NULL)",
			"INSERT INTO " + version + " VALUES (1, 1, '')",
			"GRANT USAGE ON SCHEMA " + outbox + " TO " + role("p", "aiops_test__relay"),
			"GRANT SELECT ON " + version + " TO " + role("p", "aiops_test__relay"),
			"UPDATE " + version + " SET version = 2",
			"GRANT USAGE ON SCHEMA " + outbox + " TO " + role("m", "aiops_test__relay"),
			"GRANT EXECUTE ON FUNCTION " + outbox + ".emit() TO " + role("p", "aiops_test__relay"),
		}},
	} {
		f := s.held(kernel.Need(driver.DriverKey), launch.ModuleInfo{ID: c.id, Scope: c.id, Durable: launch.Durable{Entries: c.entries}})
		s.wantState(f, kernel.Pending, c.id+": before its roles exist")
		for i, step := range c.steps {
			s.exec(step, "SELECT pg_notify('"+driver.VersionChannel+"', '"+c.name+"')")
			if i < len(c.steps)-1 {
				time.Sleep(50 * time.Millisecond) // the notification is on its way: nothing says that it changed no answer
				s.settle()
				s.wantState(f, kernel.Pending, c.id+": after "+step)
			}
		}
		s.waitActive(f, c.id)
	}
	// The grants leave with the commit that drops the provider, and the key with them.
	relay := s.held(kernel.Need(driver.DriverKey), launch.ModuleInfo{ID: "aiops-test/relay", Scope: "aiops-test/relay", Durable: launch.Durable{Entries: []any{
		map[string]any{"kind": "definitionOwned", "key": "events", "name": outbox, "version": int64(1), "digest": strings.Repeat("a", 64)}}}})
	s.waitActive(relay, "aiops-test/relay again")
	s.exec("REVOKE EXECUTE ON FUNCTION "+outbox+".emit() FROM "+role("p", "aiops_test__relay"), "SELECT pg_notify('"+driver.VersionChannel+"', '"+outbox+"')")
	s.until("the revoked provider PENDING", func() bool { st, _ := relay.State(t.Context()); return st == kernel.Pending })

	// A participant with a schema that SQL files made has a maintenance role as well.
	if _, _, err := s.db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: "aiops_test__sweeper",
		Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: tenantEntries}}}); err != nil {
		t.Fatal(err)
	}
	schema := launch.ModuleInfo{ID: "aiops-test/sweeper", Scope: "aiops-test/sweeper", Durable: launch.Durable{Entries: []any{
		map[string]any{"kind": "schema", "version": int64(1), "platformTables": []any{}}}}}
	sweeper, reader := s.held(kernel.Need(driver.DriverKey), schema), s.held(kernel.Need(sql.Key), schema)
	s.wantState(sweeper, kernel.Pending, "sqlDriver before the maintenance role exists:")
	s.wantState(reader, kernel.Active, "sql, which has no maintenance:")
	s.exec("CREATE ROLE "+role("m", "aiops_test__sweeper"), "GRANT "+role("m", "aiops_test__sweeper")+to, "SELECT pg_notify('"+driver.VersionChannel+"', 'aiops_test__sweeper')")
	s.waitActive(sweeper, "aiops-test/sweeper")
}

// TestParticipantWithoutSchemaReachesNoTableByNameOnDSN: a participant with no schema of its
// own runs with pg_catalog alone on its path, in its own transaction, in that of a caller
// and in its pool, so that a name without a schema reaches no table of another plugin.
func TestParticipantWithoutSchemaReachesNoTableByNameOnDSN(t *testing.T) {
	needDSN(t)
	s := newPGSite(t)
	if _, _, err := s.db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: "aiops_test__plain",
		Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: tenantEntries}}}); err != nil {
		t.Fatal(err)
	}
	caller := s.module("aiops-test/caller", tenantEntries, entryCatalog)
	var drv driver.Driver
	s.mount(kernel.Define(kernel.Plugin{ID: "aiops-test/plain", Inject: []kernel.Dep{kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error { drv = driver.DriverKey.Of(c); return nil }}), nil,
		launch.ModuleInfo{ID: "aiops-test/plain", Scope: "aiops-test/plain"})
	ctx := tenantsfake.As(t.Context(), "acme")
	own, err := s.db.Role(driver.RoleKindPlugin, "aiops_test__plain")
	if err != nil {
		t.Fatal(err)
	}
	check := func(where string, tx pgx.Tx) error {
		got, err := identity(ctx, tx)
		if want := own + " pg_catalog"; err == nil && got != want {
			t.Errorf("%s runs as %q, want %q", where, got, want)
		}
		return err
	}
	if err := drv.InTx(ctx, func(tx sql.Tx) error { return check("InTx", drv.Pgx(tx)) }); err != nil {
		t.Error(err)
	}
	if err := caller.db.InTx(ctx, func(tx sql.Tx) error {
		return drv.As(tx, func(context.Context) error { return check("As", drv.Pgx(tx)) })
	}); err != nil {
		t.Error(err)
	}
	p, err := drv.Pool(ctx)
	if err == nil {
		err = pgx.BeginFunc(ctx, p, func(tx pgx.Tx) error { return check("Pool", tx) })
	}
	if err != nil {
		t.Error(err)
	}
}

// TestCatalogOfTheBinaryIsCheckedOnDSN: the schema may be older or newer than the binary,
// so sql-postgres holds the catalog of this one to what the database has before it serves a
// view (ADR-064 decisions 20, 21 and 43).
func TestCatalogOfTheBinaryIsCheckedOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newPGSite(t)
	type sized struct {
		ID   string `sql:"id"`
		Size int64  `sql:"size"`
	}
	getSize := sql.Get[pgKey, sized]("get_size", "entries", []string{"id"})
	catalog := sql.Catalog{Operations: []sql.OperationDecl{putEntry, getSize}}
	digest, err := catalog.Digest()
	if err != nil {
		t.Fatal(err)
	}
	apply := func(files ...string) {
		t.Helper()
		q := sqlfake.SchemaRequest{Name: "aiops_test__sized", Maintenance: true}
		for i, f := range files {
			q.Migrations = append(q.Migrations, driver.Migration{Version: i + 1, Mark: driver.Expand, Name: "expand.sql", SQL: f})
		}
		if _, _, err := s.db.ProvisionSchema(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	apply(tenantEntries)
	info := launch.ModuleInfo{ID: "aiops-test/sized", Scope: "aiops-test/sized", Durable: launch.Durable{Catalog: catalog, Entries: []any{
		map[string]any{"kind": "schema", "version": int64(1), "catalog": digest, "platformTables": []any{}}}}}
	s.mu.Lock()
	s.mounting = info
	s.mu.Unlock()
	var db sql.DB
	f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: info.ID, Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error { db = sql.Key.Of(c); return nil }}), nil)
	s.settle()
	s.wantState(f, kernel.Pending, "with an operation on a column that the schema lacks,")
	apply(tenantEntries, "ALTER TABLE entries ADD COLUMN size bigint NOT NULL DEFAULT 7")
	s.waitActive(f, info.ID)
	ctx := tenantsfake.As(t.Context(), "acme")
	if err := db.InTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, putEntry, pgEntry{ID: "a", Name: "n"}); err != nil {
			return err
		}
		got, err := sql.Exec(ctx, tx, getSize, pgKey{ID: "a"})
		if err == nil && got.Size != 7 {
			t.Errorf("get_size = %+v", got)
		}
		return err
	}); err != nil {
		t.Error(err)
	}
}

// TestFullPoolHoldsUpNoCheckOnDSN: the availability checks have connections of their own, so
// a new consumer is served while the callers hold every one of the pool.
func TestFullPoolHoldsUpNoCheckOnDSN(t *testing.T) {
	needDSN(t)
	s := openSite(t)
	s.mountPostgres("1")
	m := s.module("aiops-test/caller", tenantEntries, entryCatalog)
	if err := m.db.InTx(t.Context(), func(sql.Tx) error {
		s.module("aiops-test/later", tenantEntries, entryCatalog)
		return nil
	}); err != nil {
		t.Error(err)
	}
}

// TestNoTenantReachesNoRowOnDSN: an empty tenant id is no tenant, so a transaction with no
// handle writes no row and sees none, a row with an empty tenant_id included.
func TestNoTenantReachesNoRowOnDSN(t *testing.T) {
	needDSN(t)
	s := newPGSite(t)
	m := s.module("aiops-test/caller", tenantEntries, entryCatalog)
	s.exec("INSERT INTO aiops_test__caller.entries VALUES ('', 'stray', 'n')")
	ctx := t.Context()
	if err := m.drv.InTx(ctx, func(tx sql.Tx) error {
		var n int
		if err := m.drv.Pgx(tx).QueryRow(ctx, "SELECT count(*) FROM entries").Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Errorf("a transaction with no handle sees %d rows", n)
		}
		_, err := m.drv.Pgx(tx).Exec(ctx, "INSERT INTO entries VALUES ('', 'a', 'n')")
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "42501" {
			t.Errorf("a row of no tenant = %v, want SQLSTATE 42501", err)
		}
		return nil
	}); err != nil && !errors.Is(err, pgx.ErrTxCommitRollback) {
		t.Error(err)
	}
}
