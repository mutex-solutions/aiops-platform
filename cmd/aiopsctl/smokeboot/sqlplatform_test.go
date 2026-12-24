// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/internal/sqlsite"
	durable "github.com/mutex-solutions/aiops-platform/plugins/durable"
	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// TestSQLPlatformOnDSN runs the sql-platform row on a bootstrapped throwaway
// database with the four role-specific logins: migration runs as the migration
// login after SET LOCAL ROLE to the owner, role administration runs as the
// role-admin login, and the platform login takes the advisory lock.
func TestSQLPlatformOnDSN(t *testing.T) {
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if strings.TrimSpace(dsn) == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run the PostgreSQL sql-platform integration case")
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
	lf.TableFn = durableTableFn(t)
	kerneltest.Mount(root, launchPlugin)
	pf := root.Plugin(sqlplatform.Plugin, map[string]any{
		"platformDsn":  dsnFor(driver.PrincipalPlatformLogin),
		"migrationDsn": dsnFor(driver.PrincipalMigrationLogin),
		"roleAdminDsn": dsnFor(driver.PrincipalRoleAdmin),
		"rolePrefix":   db.RolePrefix,
	})
	if err := pf.Await(ctx); err != nil {
		t.Fatalf("sql-platform row: %v", err)
	}
	var platform sql.Platform
	var migration driver.MigrationSQL
	cf := root.Plugin(kernel.Define(kernel.Plugin{
		ID:     "test/sql-platform-consumer",
		Inject: []kernel.Dep{kernel.Need(sql.PlatformKey), kernel.Need(driver.MigrationKey)},
		Apply: func(c *kernel.Context, _ any) error {
			platform, migration = sql.PlatformKey.Of(c), driver.MigrationKey.Of(c)
			return nil
		},
	}), nil)
	if err := cf.Await(ctx); err != nil {
		t.Fatalf("consumer row: %v", err)
	}
	if err := migration.MigrationTx(ctx, "kv_postgres", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `CREATE TABLE entries (tenant_id text NOT NULL, id text PRIMARY KEY)`)
		return err
	}); err != nil {
		t.Fatalf("MigrationTx: %v", err)
	}
	owner, _ := driver.BootstrapRole(db.RolePrefix, driver.PrincipalMigrationOwner)
	conn, err := pgx.Connect(ctx, db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var tableOwner string
	if err := conn.QueryRow(ctx, `SELECT tableowner FROM pg_tables WHERE schemaname = 'kv_postgres' AND tablename = 'entries'`).Scan(&tableOwner); err != nil || tableOwner != owner {
		t.Fatalf("entries owner = %q, %v; want %q", tableOwner, err, owner)
	}
	extra, _ := driver.RoleName(db.RolePrefix, driver.RoleKindPlugin, "extra")
	if err := migration.RoleTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "CREATE ROLE "+pgx.Identifier{extra}.Sanitize()+" NOLOGIN")
		return err
	}); err != nil {
		t.Fatalf("RoleTx create: %v", err)
	}
	var exists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, extra).Scan(&exists); err != nil || !exists {
		t.Fatalf("extra role exists = %v, %v", exists, err)
	}
	if err := migration.RoleTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "DROP ROLE "+pgx.Identifier{extra}.Sanitize())
		return err
	}); err != nil {
		t.Fatalf("RoleTx drop: %v", err)
	}
	platformRole, err := driver.RoleName(db.RolePrefix, driver.RoleKindPlugin, "durable")
	if err != nil {
		t.Fatal(err)
	}
	platformLogin, err := driver.BootstrapRole(db.RolePrefix, driver.PrincipalPlatformLogin)
	if err != nil {
		t.Fatal(err)
	}
	if err := migration.RoleTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "CREATE ROLE "+pgx.Identifier{platformRole}.Sanitize()+" NOLOGIN")
		return err
	}); err != nil {
		t.Fatalf("create caller plugin role: %v", err)
	}
	if err := migration.RoleTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "GRANT "+pgx.Identifier{platformRole}.Sanitize()+" TO "+pgx.Identifier{platformLogin}.Sanitize()+" WITH INHERIT FALSE, SET TRUE, ADMIN FALSE")
		return err
	}); err != nil {
		t.Fatalf("grant caller plugin role: %v", err)
	}
	if err := migration.MigrationTx(ctx, "durable", func(tx pgx.Tx) error {
		for _, file := range []string{"0001_expand.sql", "0002_expand.sql"} {
			ddl, err := fs.ReadFile(moduleOf(t, durable.Plugin).Durable.Migrations, file)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(ddl)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "GRANT USAGE ON SCHEMA durable TO "+pgx.Identifier{platformRole}.Sanitize()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "GRANT SELECT, INSERT, UPDATE, DELETE ON durable.durable_namespace TO "+pgx.Identifier{platformRole}.Sanitize())
		return err
	}); err != nil {
		t.Fatalf("create durable platform table: %v", err)
	}
	if err := platform.InTx(ctx, func(tx sql.Tx) error {
		_, err := sql.Exec(ctx, tx, sql.Upsert[durable.NamespaceRow, durable.NamespaceRow]("upsert_namespace", "durable_namespace", []string{"scope", "tenant", "kind", "name"}),
			durable.NamespaceRow{Scope: "s", Tenant: "t", Kind: "kv", Name: "n", PluginID: "aiops/test", State: "active"})
		return err
	}); err != nil {
		t.Fatalf("Platform.InTx role/search_path: %v", err)
	}
	var state string
	if err := conn.QueryRow(ctx, `SELECT state FROM durable.durable_namespace WHERE scope = 's' AND tenant = 't' AND kind = 'kv' AND name = 'n'`).Scan(&state); err != nil || state != "active" {
		t.Fatalf("durable_namespace row = %q, %v; want active", state, err)
	}
	var platformWriteErr error
	err = platform.PlatformTx(ctx, func(tx sql.Tx) error {
		_, platformWriteErr = sql.Exec(ctx, tx, sql.Upsert[durable.NamespaceRow, durable.NamespaceRow]("upsert_namespace", "durable_namespace", []string{"scope", "tenant", "kind", "name"}),
			durable.NamespaceRow{Scope: "s2", Tenant: "t2", Kind: "kv", Name: "n2", PluginID: "aiops/test", State: "active"})
		return platformWriteErr
	})
	if err == nil || platformWriteErr == nil {
		t.Fatalf("platform role write = %v (callback %v); want a permission error", err, platformWriteErr)
	}
	var platformCommitted, platformRolledBack bool
	if err := platform.InTx(ctx, func(tx sql.Tx) error {
		tx.AfterCommit(func() { platformCommitted = true })
		tx.OnRollback(func() { platformRolledBack = true })
		return nil
	}); err != nil || !platformCommitted || platformRolledBack {
		t.Fatalf("platform.InTx commit callbacks = %v/%v/%v; want true/false/nil", platformCommitted, platformRolledBack, err)
	}
	var platformAfterFailed, platformOnRollback bool
	platformFailure := errors.New("platform rollback")
	if err := platform.InTx(ctx, func(tx sql.Tx) error {
		tx.AfterCommit(func() { platformAfterFailed = true })
		tx.OnRollback(func() { platformOnRollback = true })
		if _, err := sql.Exec(ctx, tx, sql.Upsert[durable.NamespaceRow, durable.NamespaceRow]("upsert_namespace", "durable_namespace", []string{"scope", "tenant", "kind", "name"}),
			durable.NamespaceRow{Scope: "s3", Tenant: "t3", Kind: "kv", Name: "n3", PluginID: "aiops/test", State: "active"}); err != nil {
			return err
		}
		return platformFailure
	}); !errors.Is(err, platformFailure) || platformAfterFailed || !platformOnRollback {
		t.Fatalf("platform.InTx rollback callbacks = %v/%v/%v; want false/true/failure", platformAfterFailed, platformOnRollback, err)
	}
	var rolledCount int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM durable.durable_namespace WHERE scope = 's3' AND tenant = 't3'`).Scan(&rolledCount); err != nil || rolledCount != 0 {
		t.Fatalf("platform rolled-back namespace rows = %d, %v; want 0", rolledCount, err)
	}
	rateRole, err := driver.RoleName(db.RolePrefix, driver.RoleKindPlugin, "kv_rate")
	if err != nil {
		t.Fatal(err)
	}
	if err := migration.RoleTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "CREATE ROLE "+pgx.Identifier{rateRole}.Sanitize()+" NOLOGIN")
		return err
	}); err != nil {
		t.Fatalf("RoleTx create kv_rate: %v", err)
	}
	digest := strings.Repeat("a", 64)
	if err := migration.MigrationTx(ctx, "kv_rate", func(tx pgx.Tx) error {
		_, err := driver.ApplyMigrations(ctx, driver.PGXSession(tx),
			driver.SchemaSpec{Name: "kv_rate", Role: rateRole},
			[]driver.Migration{{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: "CREATE TABLE entries (tenant_id text NOT NULL, id text PRIMARY KEY);"}},
			driver.ApplyOptions{CatalogDigest: digest})
		return err
	}); err != nil {
		t.Fatalf("ApplyMigrations through migration login: %v", err)
	}
	var version int
	var gotDigest string
	if err := conn.QueryRow(ctx, `SELECT version, catalog_digest FROM kv_rate._aiops_schema_version WHERE id = 1`).Scan(&version, &gotDigest); err != nil || version != 1 || gotDigest != digest {
		t.Fatalf("kv_rate version = %d/%q, %v; want 1/%q", version, gotDigest, err, digest)
	}
	var forced int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'kv_rate' AND c.relname = 'entries' AND c.relrowsecurity AND c.relforcerowsecurity`).Scan(&forced); err != nil || forced != 1 {
		t.Fatalf("kv_rate forced RLS = %d, %v", forced, err)
	}
	digest2 := strings.Repeat("b", 64)
	if err := migration.MigrationTx(ctx, "kv_rate", func(tx pgx.Tx) error {
		_, err := driver.ApplyMigrations(ctx, driver.PGXSession(tx),
			driver.SchemaSpec{Name: "kv_rate", Role: rateRole},
			[]driver.Migration{
				{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: "CREATE TABLE entries (tenant_id text NOT NULL, id text PRIMARY KEY);"},
				{Version: 2, Mark: driver.Expand, Name: "0002_expand_label.sql", SQL: "ALTER TABLE entries ADD COLUMN label text;"},
			},
			driver.ApplyOptions{CatalogDigest: digest2})
		return err
	}); err != nil {
		t.Fatalf("ApplyMigrations upgrade to version 2: %v", err)
	}
	if err := conn.QueryRow(ctx, `SELECT version, catalog_digest FROM kv_rate._aiops_schema_version WHERE id = 1`).Scan(&version, &gotDigest); err != nil || version != 2 || gotDigest != digest2 {
		t.Fatalf("kv_rate upgraded version = %d/%q, %v; want 2/%q", version, gotDigest, err, digest2)
	}
	var labelColumn bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'kv_rate' AND c.relname = 'entries' AND a.attname = 'label' AND NOT a.attisdropped)`).Scan(&labelColumn); err != nil || !labelColumn {
		t.Fatalf("kv_rate entries label column = %v, %v; want true", labelColumn, err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'kv_rate' AND c.relname = 'entries' AND c.relrowsecurity AND c.relforcerowsecurity`).Scan(&forced); err != nil || forced != 1 {
		t.Fatalf("kv_rate forced RLS after upgrade = %d, %v", forced, err)
	}
	var badErr error
	if err := migration.MigrationTx(ctx, "kv_bad", func(tx pgx.Tx) error {
		_, badErr = driver.ApplyMigrations(ctx, driver.PGXSession(tx),
			driver.SchemaSpec{Name: "kv_bad", Role: rateRole},
			[]driver.Migration{{Version: 1, Mark: driver.Expand, Name: "0001_expand_bad.sql", SQL: "RESET ROLE; CREATE ROLE evil_should_not_exist LOGIN"}},
			driver.ApplyOptions{})
		return badErr
	}); err == nil || badErr == nil {
		t.Fatalf("migration with RESET ROLE accepted: tx err=%v, apply err=%v", err, badErr)
	}
	var evilExists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'evil_should_not_exist')`).Scan(&evilExists); err != nil || evilExists {
		t.Fatalf("refused migration created a role: exists=%v, %v", evilExists, err)
	}
	var roleDDLErr error
	if err := migration.MigrationTx(ctx, "kv_bad2", func(tx pgx.Tx) error {
		_, roleDDLErr = driver.ApplyMigrations(ctx, driver.PGXSession(tx),
			driver.SchemaSpec{Name: "kv_bad2", Role: rateRole},
			[]driver.Migration{{Version: 1, Mark: driver.Expand, Name: "0001_expand_bad.sql", SQL: "CREATE ROLE evil_role_ddl LOGIN"}},
			driver.ApplyOptions{})
		return roleDDLErr
	}); err == nil || roleDDLErr == nil {
		t.Fatalf("role DDL migration accepted: tx err=%v, apply err=%v", err, roleDDLErr)
	}
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'evil_role_ddl')`).Scan(&evilExists); err != nil || evilExists {
		t.Fatalf("refused role DDL created a role: exists=%v, %v", evilExists, err)
	}
	lease, err := platform.Lock(ctx, 4242)
	if err != nil {
		t.Fatalf("Platform.Lock: %v", err)
	}
	if _, err := platform.Lock(ctx, 4242); !errors.Is(err, sql.ErrLocked) {
		t.Fatalf("second Platform.Lock on held key = %v, want sql.ErrLocked", err)
	}
	if err := lease.Release(ctx); err != nil {
		t.Fatalf("Lease.Release: %v", err)
	}
	lease, err = platform.Lock(ctx, 4242)
	if err != nil {
		t.Fatalf("Platform.Lock after release: %v", err)
	}
	if err := lease.Release(ctx); err != nil {
		t.Fatalf("second Lease.Release: %v", err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	canceledLease, err := platform.Lock(cancelCtx, 4243)
	if err != nil {
		t.Fatalf("Platform.Lock canceled lease: %v", err)
	}
	cancel()
	if err := canceledLease.Release(cancelCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Release with canceled context = %v, want context.Canceled", err)
	}
	free, err := platform.Lock(ctx, 4243)
	if err != nil {
		t.Fatalf("Platform.Lock after canceled release: %v", err)
	}
	watchCtx, stopWatch := context.WithCancel(ctx)
	watched, err := platform.Lock(watchCtx, 4244)
	if err != nil {
		t.Fatalf("Platform.Lock watched lease: %v", err)
	}
	stopWatch()
	until := time.Now().Add(5 * time.Second)
	var afterWatch sql.Lease
	for {
		afterWatch, err = platform.Lock(ctx, 4244)
		if err == nil {
			break
		}
		if !errors.Is(err, sql.ErrLocked) || time.Now().After(until) {
			t.Fatalf("Platform.Lock after watcher cancellation = %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := watched.Release(ctx); err != nil && !errors.Is(err, kernel.ErrInactive) {
		t.Fatalf("watched Lease.Release: %v", err)
	}
	if err := free.Release(ctx); err != nil {
		t.Fatalf("free Lease.Release: %v", err)
	}
	if err := afterWatch.Release(ctx); err != nil {
		t.Fatalf("afterWatch Lease.Release: %v", err)
	}
}

// TestLeaseDoneClosesOnSessionLossOnDSN ends the session of a lease of the real row in
// PostgreSQL, as a restart or a failover does. The holder learns it from Done, without a
// call of its own, and a call under the lease learns it at once.
func TestLeaseDoneClosesOnSessionLossOnDSN(t *testing.T) {
	BesideOthers(t)
	needDSN(t)
	const key = 640006
	site := sqlsite.Mount(t)
	m := conformance.Module{Name: "holder", Version: 1, Files: []string{"SELECT 1"}}
	if err := site.Provision(t, m); err != nil {
		t.Fatal(err)
	}
	var platform sql.Platform
	on := site.Mount(t, m, kernel.Define(kernel.Plugin{ID: "aiops/holder", Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(sql.PlatformKey)},
		Apply: func(c *kernel.Context, _ any) error { platform = sql.PlatformKey.Of(c); return nil }}))
	if err := on.Consumer.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	admin, err := pgx.Connect(t.Context(), site.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	for name, call := range map[string]func(context.Context) error{
		"no call": func(context.Context) error { return kernel.ErrInactive },
		"a call under the lease": func(ctx context.Context) error {
			return platform.PlatformTx(ctx, func(sql.Tx) error { t.Error("a transaction ran under a lost lease"); return nil })
		},
	} {
		lease, err := platform.Lock(t.Context(), key)
		if err != nil {
			t.Fatalf("%s: Lock: %v", name, err)
		}
		var gone bool
		if err := admin.QueryRow(t.Context(), `SELECT pg_terminate_backend(pid, 5000) FROM pg_locks
			WHERE locktype = 'advisory' AND granted AND objid = $1 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`, key).Scan(&gone); err != nil || !gone {
			t.Fatalf("%s: end the session: %t, %v", name, gone, err)
		}
		if err := call(driver.WithLease(t.Context(), lease)); !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("%s: a transaction under the lost lease = %v, want ErrInactive", name, err)
		}
		select {
		case <-lease.Done():
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: Done is open after the session was lost", name)
		}
		if err := lease.Release(t.Context()); !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("%s: Release = %v, want ErrInactive", name, err)
		}
		next, err := platform.Lock(t.Context(), key)
		if err != nil {
			t.Fatalf("%s: the next lease: %v", name, err)
		}
		select {
		case <-next.Done():
			t.Errorf("%s: the next lease ended with the lost one", name)
		default:
		}
		if err := next.Release(t.Context()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if st, err := on.Consumer.State(t.Context()); err != nil || st != kernel.Active {
		t.Errorf("the holder is %s, %v; want ACTIVE", st, err)
	}
}

// A released lease frees its lock before Release returns. PostgreSQL frees the lock of a
// closed connection when its backend exits, which the close does not wait for, and a leader
// that starts then would be told that another one leads (ADR-064 decision 9).
func TestReleasedLeaseFreesTheLockOnDSN(t *testing.T) {
	needDSN(t)
	const key = 640007
	site := sqlsite.Mount(t)
	m := conformance.Module{Name: "holder", Version: 1, Files: []string{"SELECT 1"}}
	if err := site.Provision(t, m); err != nil {
		t.Fatal(err)
	}
	var platform sql.Platform
	on := site.Mount(t, m, kernel.Define(kernel.Plugin{ID: "aiops/holder", Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(sql.PlatformKey)},
		Apply: func(c *kernel.Context, _ any) error { platform = sql.PlatformKey.Of(c); return nil }}))
	if err := on.Consumer.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	admin, err := pgx.Connect(t.Context(), site.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	for i := range 50 {
		lease, err := platform.Lock(t.Context(), key)
		if err != nil {
			t.Fatalf("Lock %d: %v", i, err)
		}
		if err := lease.Release(t.Context()); err != nil {
			t.Fatalf("Release %d: %v", i, err)
		}
		var free bool
		if err := admin.QueryRow(t.Context(), "SELECT pg_try_advisory_lock($1) AND pg_advisory_unlock($1)", int64(key)).Scan(&free); err != nil || !free {
			t.Fatalf("after Release %d the lock is free: %t, %v", i, free, err)
		}
	}
}

// TestMigrationEndsWithItsConsumerOnDSN unloads the consumer of migrationSql inside each of
// its two transactions: the unload waits for the transaction, which rolls back, since no
// commit is admitted once the revocation has won (ADR-064 decision 25).
func TestMigrationEndsWithItsConsumerOnDSN(t *testing.T) {
	needDSN(t)
	for name, open := range map[string]func(context.Context, driver.MigrationSQL, func(pgx.Tx) error) error{
		"RoleTx": func(ctx context.Context, m driver.MigrationSQL, fn func(pgx.Tx) error) error {
			return m.RoleTx(ctx, fn)
		},
		"MigrationTx": func(ctx context.Context, m driver.MigrationSQL, fn func(pgx.Tx) error) error {
			return m.MigrationTx(ctx, "made", fn)
		},
	} {
		site := sqlsite.Mount(t)
		m := conformance.Module{Name: "leader", Version: 1, Files: []string{"SELECT 1"}}
		if err := site.Provision(t, m); err != nil {
			t.Fatal(err)
		}
		var migration driver.MigrationSQL
		var std context.Context
		on := site.Mount(t, m, kernel.Define(kernel.Plugin{ID: "aiops/leader", Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(driver.MigrationKey)},
			Apply: func(c *kernel.Context, _ any) error {
				migration, std = driver.MigrationKey.Of(c), c.Std()
				return nil
			}}))
		if err := on.Consumer.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		inside, release, ended := make(chan uint32, 1), make(chan struct{}), make(chan error, 1)
		go func() {
			ended <- open(std, migration, func(tx pgx.Tx) error { // the unload cancels std, and the rollback still runs
				stmt := "CREATE ROLE " + site.Prefix + "p_made"
				if name == "MigrationTx" {
					stmt = "CREATE TABLE made.t (id text)"
				}
				_, err := tx.Exec(std, stmt)
				inside <- tx.Conn().PgConn().PID()
				<-release
				return err
			})
		}()
		backend := <-inside
		unloaded := make(chan struct{})
		go func() {
			_ = on.Consumer.Dispose(context.Background())
			_ = on.Consumer.Await(context.Background())
			close(unloaded)
		}()
		<-std.Done()
		select {
		case <-unloaded:
			t.Errorf("%s: the unload returned while the transaction was open", name)
		case <-time.After(200 * time.Millisecond):
		}
		close(release)
		if err := <-ended; !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("%s = %v, want ErrInactive", name, err)
		}
		<-unloaded
		admin, err := pgx.Connect(t.Context(), site.DSN)
		if err != nil {
			t.Fatal(err)
		}
		var made bool
		if err := admin.QueryRow(t.Context(), "SELECT to_regrole($1) IS NOT NULL OR to_regnamespace('made') IS NOT NULL", site.Prefix+"p_made").Scan(&made); err != nil || made {
			t.Errorf("%s: the refused transaction left what it made: %t, %v", name, made, err)
		}
		var state string
		if err := admin.QueryRow(t.Context(), "SELECT state FROM pg_stat_activity WHERE pid = $1", backend).Scan(&state); err != nil || state != "idle" {
			t.Errorf("%s: the connection of the refused transaction is %q, %v; want it idle in the pool", name, state, err)
		}
		if err := open(t.Context(), migration, func(pgx.Tx) error { t.Errorf("%s ran after the unload", name); return nil }); !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("%s after the unload = %v, want ErrInactive", name, err)
		}
		_ = admin.Close(context.Background())
	}
}
