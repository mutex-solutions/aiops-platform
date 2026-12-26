// SPDX-License-Identifier: Apache-2.0

package sqlfake_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The cases run on the server of AIOPS_TEST_DSN, and on the embedded engine where it names
// none: they do not skip (ADR-064 decision 55). The ones that end in OnEmbedded run on that
// engine alone, beside a DSN only with AIOPS_TEST_EMBEDDED=1, so that the others fetch
// nothing.
func TestConformanceOnDSN(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("AIOPS_TEST_DSN is unset: TestConformanceOnEmbedded runs the suite")
	}
	conformance.Run(t, func(t *testing.T) conformance.Site { return mountSuite(t) })
}

// The same suite on the embedded engine, a server of its own for each case.
func TestConformanceOnEmbedded(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") != "" && os.Getenv("AIOPS_TEST_EMBEDDED") != "1" {
		t.Skip("set AIOPS_TEST_EMBEDDED=1 to run the SQL conformance on the embedded engine")
	}
	conformance.Run(t, func(t *testing.T) conformance.Site {
		return mountSuite(t, sqlfake.WithEnv(func(string) string { return "" }))
	})
}

// A case may end while a pool of it still connects: Close waits for none of its sessions.
func TestCloseEndsWhoStillConnectsOnDSN(t *testing.T) {
	b, err := sqlfake.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var begun, wg sync.WaitGroup
	for range 4 {
		begun.Add(1)
		wg.Go(func() {
			for n := range 25 { // each stays open
				conn, err := pgx.Connect(t.Context(), b.DSN)
				if n == 0 {
					begun.Done()
				}
				if err != nil {
					return // the database is gone
				}
				defer conn.Close(context.Background())
			}
		})
	}
	begun.Wait()
	if err := b.Close(t.Context()); err != nil {
		t.Error(err)
	}
	wg.Wait()
}

// mountSuite mounts each module of a case on a kernel of its own, with the fake bound to
// the schema of that module: the fakes share the database and the roles of one bundle.
func mountSuite(t *testing.T, opts ...sqlfake.Option) conformance.Site {
	t.Helper()
	b := sqlfake.New(t, opts...)
	var roots []*kernel.Root
	return conformance.Site{DSN: b.DSN, Server: b.ServerDSN, Prefix: b.RolePrefix,
		Provision: func(t *testing.T, m conformance.Module) error {
			_, _, err := b.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: m.Name, Maintenance: true,
				PlatformTables: m.PlatformTables, Migrations: m.Migrations(), Catalog: m.Catalog})
			for _, root := range roots { // the fake has no listener on the version channel
				err = errors.Join(err, root.Notify(t.Context(), sql.Key), root.Notify(t.Context(), driver.DriverKey))
			}
			return err
		},
		Mount: func(t *testing.T, m conformance.Module, consumer kernel.Plugin) conformance.Mounted {
			t.Helper()
			b.Fake.Version = m.Version
			root := kerneltest.New(t)
			f := root.Plugin(b.Plugin, nil)
			if err := f.Await(t.Context()); err != nil {
				t.Fatal(err)
			}
			roots = append(roots, root)
			return conformance.Mounted{Root: root, Providers: []*kernel.Fiber{f}, Consumer: root.Plugin(consumer, nil)}
		}}
}

func TestTypedOperationsOnDSN(t *testing.T) {
	type row struct {
		ID string `sql:"id"`
	}
	insert := sql.Insert[row, row]("put_entry", "entries")
	get := sql.Get[row, row]("get_entry", "entries", []string{"id"})
	catalog := sql.Catalog{Operations: []sql.OperationDecl{insert, get}}
	digest, err := catalog.Digest()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	b := sqlfake.New(t)
	_, _, err = b.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: "ledger", Catalog: catalog, CatalogDigest: digest, Migrations: []driver.Migration{
		{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: "CREATE TABLE entries (tenant_id text NOT NULL, id text NOT NULL, PRIMARY KEY (tenant_id, id))"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var db sql.DB
	kerneltest.Mount(kerneltest.New(t), b.Plugin, kernel.Define(kernel.Plugin{
		ID: "aiops/ledger", Inject: []kernel.Dep{kernel.Need(sql.Key)},
		Apply: func(c *kernel.Context, _ any) error { db = sql.Key.Of(c); return nil },
	}))
	key := row{ID: "entry"}
	a := tenantsfake.As(ctx, "a")
	if err := db.InTx(a, func(tx sql.Tx) error {
		got, err := sql.Exec(ctx, tx, insert, key)
		if err != nil {
			return err
		}
		if got != key {
			return fmt.Errorf("insert returned %+v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []context.Context{ctx, tenantsfake.As(ctx, "b")} {
		if err := db.InTx(c, func(tx sql.Tx) error {
			_, err := sql.Exec(a, tx, get, key)
			return err
		}); !errors.Is(err, sql.ErrNotFound) {
			t.Fatalf("foreign Get: %v", err)
		}
	}
	if err := db.InTx(ctx, func(tx sql.Tx) error {
		_, err := sql.Exec(a, tx, insert, row{ID: "other"})
		return err
	}); !errors.Is(err, sql.ErrTenantRequired) {
		t.Fatalf("unscoped Insert: %v", err)
	}
	if err := db.InTx(a, func(tx sql.Tx) error {
		got, err := sql.Exec(ctx, tx, get, key)
		if err != nil || got != key {
			return fmt.Errorf("own Get: %+v, %v", got, err)
		}
		_, err = sql.Exec(ctx, tx, sql.Get[row, row]("get_entry", "elsewhere", []string{"id"}), key)
		return err
	}); !errors.Is(err, sql.ErrCatalog) {
		t.Fatalf("unadmitted descriptor: %v", err)
	}
}

// The four public views must agree on the database and exercise the grants
// and forced policies installed by ProvisionSchema (ADR-064 decision 8).
func TestFourKeysOnDSN(t *testing.T) {
	ctx := t.Context()
	b := sqlfake.New(t)
	spec, _, err := b.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: "ledger", Maintenance: true, Migrations: []driver.Migration{
		{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: "CREATE TABLE entries (tenant_id text NOT NULL, id text NOT NULL, PRIMARY KEY (tenant_id, id))"},
		{Version: 2, Mark: driver.Expand, Name: "0002_expand_label.sql", SQL: "ALTER TABLE entries ADD COLUMN label text"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var db sql.DB
	var platform sql.Platform
	var drv driver.Driver
	var migration driver.MigrationSQL
	root := kerneltest.New(t)
	kerneltest.Mount(root, b.Plugin, kernel.Define(kernel.Plugin{
		ID: "aiops/ledger", Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(sql.PlatformKey), kernel.Need(driver.DriverKey), kernel.Need(driver.MigrationKey)},
		Apply: func(c *kernel.Context, _ any) error {
			db, platform = sql.Key.Of(c), sql.PlatformKey.Of(c)
			drv, migration = driver.DriverKey.Of(c), driver.MigrationKey.Of(c)
			return nil
		},
	}))
	if v, err := db.SchemaVersion(ctx); err != nil || v != 2 {
		t.Fatalf("SchemaVersion = %d, %v; want applied version 2", v, err)
	}
	checkSession := func(tx pgx.Tx, role string) error {
		if tx == nil {
			return errors.New("transaction is not backed by PostgreSQL")
		}
		var user, database string
		if err := tx.QueryRow(ctx, "SELECT current_user, current_database()").Scan(&user, &database); err != nil {
			return err
		}
		if user != role || database != b.Database {
			return fmt.Errorf("got %s on %s, want %s on %s", user, database, role, b.Database)
		}
		return nil
	}
	admin, _ := b.BootstrapRole(driver.PrincipalRoleAdmin)
	owner, _ := b.BootstrapRole(driver.PrincipalMigrationOwner)
	if err := migration.RoleTx(ctx, func(tx pgx.Tx) error { return checkSession(tx, admin) }); err != nil {
		t.Fatal(err)
	}
	if err := migration.MigrationTx(ctx, spec.Name, func(tx pgx.Tx) error { return checkSession(tx, owner) }); err != nil {
		t.Fatal(err)
	}
	for _, tenant := range []string{"a", "b"} {
		if err := db.InTx(tenantsfake.As(ctx, tenant), func(tx sql.Tx) error {
			return drv.As(tx, func(context.Context) error {
				if err := checkSession(drv.Pgx(tx), spec.Role); err != nil {
					return err
				}
				_, err := drv.Pgx(tx).Exec(ctx, "INSERT INTO entries (tenant_id, id) VALUES (current_setting('aiops.tenant'), $1)", tenant)
				return err
			})
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		call         func(context.Context, func(sql.Tx) error) error
		role, tenant string
		input        context.Context
		rows         int
	}{
		{drv.InTx, spec.Role, "a", tenantsfake.As(ctx, "a"), 1},
		{db.InTx, spec.Role, "", ctx, 0},
		{platform.InTx, spec.Role, "", tenantsfake.As(ctx, "a"), 0},
		{drv.Maintain, spec.MaintenanceRoles[0], "", tenantsfake.As(ctx, "a"), 2},
	} {
		if err := tc.call(tc.input, func(tx sql.Tx) error {
			if err := checkSession(drv.Pgx(tx), tc.role); err != nil {
				return err
			}
			var n int
			if err := drv.Pgx(tx).QueryRow(ctx, "SELECT count(*) FROM entries").Scan(&n); err != nil {
				return err
			}
			if n != tc.rows || tx.Tenant().Tenant() != tc.tenant {
				return fmt.Errorf("%s sees %d rows, tenant %q; want %d, %q", tc.role, n, tx.Tenant().Tenant(), tc.rows, tc.tenant)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	pool, err := drv.Pool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := platform.Lock(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	var held bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND database = (SELECT oid FROM pg_database WHERE datname = current_database()) AND objid = 42)").Scan(&held); err != nil || !held {
		t.Fatalf("lock not held by platformSql on the same database: held=%v err=%v", held, err)
	}
	guarded := driver.WithLease(ctx, lease)
	err = migration.MigrationTx(guarded, spec.Name, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "CREATE TABLE stale_write (id integer)"); err != nil {
			return err
		}
		return lease.Release(ctx)
	})
	if !errors.Is(err, kernel.ErrInactive) {
		t.Fatalf("migration committed after release: %v", err)
	}
	if err := migration.RoleTx(guarded, func(pgx.Tx) error { t.Fatal("ran stale role callback"); return nil }); !errors.Is(err, kernel.ErrInactive) {
		t.Fatal(err)
	}
	if err := platform.InTx(guarded, func(sql.Tx) error { t.Fatal("ran stale registry callback"); return nil }); !errors.Is(err, kernel.ErrInactive) {
		t.Fatal(err)
	}
	var absent bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('ledger.stale_write') IS NULL`).Scan(&absent); err != nil || !absent {
		t.Fatalf("stale write survived: absent=%v %v", absent, err)
	}
	listen, err := drv.Listen(ctx, "ledger_changed")
	if err != nil {
		t.Fatal(err)
	}
	defer listen.Close(ctx)
	if _, err := pool.Exec(ctx, "NOTIFY ledger_changed, 'ready'"); err != nil {
		t.Fatal(err)
	}
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if n, err := listen.WaitForNotification(wait); err != nil || n.Payload != "ready" {
		t.Fatalf("notification = %v, %v", n, err)
	}
}

func TestBadMigrationRollsBackOnDSN(t *testing.T) {
	ctx := t.Context()
	b := sqlfake.New(t)
	admin, err := pgx.Connect(ctx, b.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	for name, tc := range map[string]struct{ ddl, table string }{
		"missing tenant_id": {"CREATE TABLE entries (id text PRIMARY KEY); CREATE TABLE kept (tenant_id text NOT NULL)", "entries"},
		"foreign policy":    {"CREATE TABLE entries (tenant_id text NOT NULL); CREATE POLICY own ON entries USING (true)", "entries"},
	} {
		_, _, err := b.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: "badmig", Migrations: []driver.Migration{
			{Version: 1, Mark: driver.Expand, Name: "0001_expand_bad.sql", SQL: tc.ddl},
		}})
		if !errors.Is(err, driver.ErrRLS) || !strings.Contains(err.Error(), tc.table) {
			t.Fatalf("%s: ProvisionSchema = %v, want ErrRLS naming %s", name, err, tc.table)
		}
		var present bool
		if err := admin.QueryRow(ctx, `SELECT to_regclass('badmig.entries') IS NOT NULL OR to_regclass('badmig.kept') IS NOT NULL`).Scan(&present); err != nil || present {
			t.Fatalf("%s: refused migration left table: present=%t err=%v", name, present, err)
		}
	}
}

// A provider that applies its schema through its library's migrator gets on the fake what
// durable makes on a site: one version in one transaction, the rights that the migrator
// gives and no policy (ADR-064 decisions 8 and 27). A file cannot end its transaction, and
// an older declaration finds the newer schema as it is.
func TestProvisionThroughAMigratorOnDSN(t *testing.T) {
	ctx := t.Context()
	b := sqlfake.New(t)
	admin, err := pgx.Connect(ctx, b.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	var ended []string
	line := func(ctx context.Context, tx sql.Tx, step durable.MigrationStep) error {
		tx.AfterCommit(func() { ended = append(ended, fmt.Sprint("committed ", step.Version)) })
		tx.OnRollback(func() { ended = append(ended, fmt.Sprint("rolled back ", step.Version)) })
		ddl := map[int]string{
			1: "CREATE TYPE state AS ENUM ('ready'); CREATE TABLE line (state state); ALTER TYPE state ADD VALUE 'done'",
			2: "INSERT INTO line VALUES ('done'); GRANT USAGE ON SCHEMA ledger TO " + step.Role + "; GRANT SELECT ON line TO " + step.Role,
			3: "SELECT * FROM absent",
		}[step.Version]
		_, err := tx.(interface{ Pgx() pgx.Tx }).Pgx().Exec(ctx, ddl)
		return err
	}
	spec, version, err := b.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: "ledger", Migrator: line, Version: 2})
	if err != nil || version != 2 {
		t.Fatalf("ProvisionSchema = %d, %v; want 2", version, err)
	}
	if _, _, err := b.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: "ledger", Migrator: line, Version: 3}); err == nil {
		t.Fatal("a failed version was accepted")
	}
	if want := []string{"committed 1", "committed 2", "rolled back 3"}; !slices.Equal(ended, want) {
		t.Errorf("the transactions ended as %q, want %q", ended, want)
	}
	if _, version, err := b.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: "ledger", Migrator: line, Version: 1}); err != nil || version != 2 {
		t.Errorf("an older declaration = %d, %v; want the version 2 left as it is", version, err)
	}
	var rls, read, write, tableOfVersion bool
	var policies int
	if err := admin.QueryRow(ctx, `SELECT c.relrowsecurity, has_table_privilege($1, c.oid, 'SELECT'), has_table_privilege($1, c.oid, 'INSERT'),
		has_table_privilege($1, 'ledger._aiops_schema_version', 'SELECT'), (SELECT count(*) FROM pg_policy)
		FROM pg_class c WHERE c.oid = 'ledger.line'::regclass`, spec.Role).Scan(&rls, &read, &write, &tableOfVersion, &policies); err != nil || rls || !read || write || !tableOfVersion || policies != 0 {
		t.Errorf("row-level security %t, SELECT %t, INSERT %t, version table %t, %d policies: %v", rls, read, write, tableOfVersion, policies, err)
	}
	if _, _, err := b.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: "ending", Migrations: []driver.Migration{
		{Version: 1, Mark: driver.Expand, Name: "0001_expand_end.sql", SQL: "CREATE TABLE leaked (tenant_id text NOT NULL); COMMIT"}}}); err == nil {
		t.Error("a file that ends its transaction was accepted")
	}
	var leaked bool
	if err := admin.QueryRow(ctx, `SELECT to_regclass('ending.leaked') IS NOT NULL`).Scan(&leaked); err != nil || leaked {
		t.Errorf("the refused file left its table: %t %v", leaked, err)
	}
}

// A file reads and writes the rows of every tenant whatever its words are, and row-level
// security is forced on the same tables after it (ADR-064 decision 27).
func TestAFileReachesTheRowsOfEveryTenantOnDSN(t *testing.T) {
	const tables = `CREATE TABLE owners (tenant_id text, id text, PRIMARY KEY (tenant_id, id)); CREATE TABLE part (tenant_id text NOT NULL, id text NOT NULL);
		INSERT INTO owners VALUES ('a', '1'), ('b', '1'); INSERT INTO part SELECT * FROM owners`
	for _, c := range []struct {
		name  string
		files []string
		query string // one text
		want  string
	}{
		{"a table that was attached as a partition", []string{tables,
			"CREATE TABLE whole (tenant_id text NOT NULL, id text NOT NULL) PARTITION BY LIST (tenant_id); ALTER TABLE whole ATTACH PARTITION part DEFAULT",
			"ALTER TABLE whole ADD FOREIGN KEY (tenant_id, id) REFERENCES owners",
			"UPDATE part SET id = id",
			"ALTER TABLE part RENAME TO renamed; UPDATE renamed SET id = id",
		}, "SELECT string_agg(relname || ' ' || relforcerowsecurity, ', ' ORDER BY relname) FROM pg_class WHERE relnamespace = 'ledger'::regnamespace AND relkind IN ('r', 'p')",
			"_aiops_schema_version false, owners true, renamed true, whole true"},
		{"a default whose function catches the refusal", []string{tables,
			"CREATE FUNCTION n() RETURNS bigint LANGUAGE plpgsql AS $$ BEGIN RETURN (SELECT count(*) FROM owners); EXCEPTION WHEN OTHERS THEN RETURN -1; END $$",
			"ALTER TABLE part ADD COLUMN c bigint DEFAULT n()",
		}, "SELECT string_agg(c::text, ' ') FROM ledger.part", "2 2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := t.Context()
			b := sqlfake.New(t)
			var ms []driver.Migration
			for i, file := range c.files {
				ms = append(ms, driver.Migration{Version: i + 1, Mark: driver.Expand, SQL: file})
			}
			if _, _, err := b.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: "ledger", Migrations: ms}); err != nil {
				t.Fatal(err)
			}
			admin, err := pgx.Connect(ctx, b.DSN)
			if err != nil {
				t.Fatal(err)
			}
			defer admin.Close(context.Background())
			var got string
			if err := admin.QueryRow(ctx, c.query).Scan(&got); err != nil || got != c.want {
				t.Errorf("%q, %v; want %q", got, err, c.want)
			}
		})
	}
}

// The reader login of the bootstrap, by which the dashboards read, sees the views of a plugin schema and
// the rows of the tenant default in them, and nothing else: no table, no other tenant and no write. The
// applier grants a view of a later version too (ADR-064, the addition on the reader login).
func TestAReaderSeesTheViewsAloneOnDSN(t *testing.T) {
	ctx := t.Context()
	b := sqlfake.New(t)
	const view = "CREATE VIEW %s WITH (security_barrier) AS SELECT id FROM entries WHERE tenant_id = 'default'"
	files := []driver.Migration{
		{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: "CREATE TABLE entries (tenant_id text NOT NULL, id text NOT NULL, PRIMARY KEY (tenant_id, id)); " + fmt.Sprintf(view, "entry_view")},
		{Version: 2, Mark: driver.Expand, Name: "0002_expand_more.sql", SQL: fmt.Sprintf(view, "more_view")},
	}
	for n := range files {
		if _, _, err := b.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: "ledger", Migrations: files[:n+1]}); err != nil {
			t.Fatal(err)
		}
	}
	admin, err := pgx.Connect(ctx, b.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, "INSERT INTO ledger.entries VALUES ('default', 'ours'), ('acme', 'theirs')"); err != nil {
		t.Fatal(err)
	}
	login, err := b.BootstrapRole(driver.PrincipalReaderLogin)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(b.DSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.User, cfg.Password = login, ""
	reader, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(ctx)
	reads := func(what, query, want string) {
		t.Helper()
		var got string
		if err := reader.QueryRow(ctx, "SELECT coalesce(string_agg(id, ' '), '') FROM ("+query+") q").Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q, %v, want %q", what, got, err, want)
		}
	}
	reads("the view", "SELECT id FROM ledger.entry_view", "ours")
	reads("a view of a later version", "SELECT id FROM ledger.more_view", "ours")
	for _, q := range []string{"SELECT * FROM ledger.entries", "SELECT * FROM ledger._aiops_schema_version", "DELETE FROM ledger.entry_view", "CREATE TABLE ledger.mine ()", "CREATE TEMPORARY TABLE mine ()"} {
		if _, err := reader.Exec(ctx, q); err == nil {
			t.Errorf("the reader may %s", q)
		}
	}
	// The locks of the kernel are advisory ones of this database: whoever may take them holds up the leader and
	// its migrations. No setting of the session, which the reader may change, lets it take one or write.
	denied := func() {
		t.Helper()
		for _, call := range []string{"pg_advisory_lock(42)", "pg_advisory_lock(0, 42)", "pg_advisory_lock_shared(42)", "pg_advisory_xact_lock(42)", "pg_advisory_xact_lock_shared(0, 42)",
			"pg_try_advisory_lock(42)", "pg_try_advisory_lock_shared(0, 42)", "pg_try_advisory_xact_lock(42)", "pg_try_advisory_xact_lock_shared(42)",
			"lo_creat(-1)", "lo_create(0)", "lo_from_bytea(0, 'a')", "lo_put(1, 0, 'a')", "lowrite(0, 'a')", "lo_truncate(0, 0)", "lo_truncate64(0, 0)", "lo_unlink(1)"} {
			_, err := reader.Exec(ctx, "SELECT "+call)
			if pg := (*pgconn.PgError)(nil); !errors.As(err, &pg) || pg.Code != "42501" {
				t.Errorf("the reader calls %s: %v, want no right to it", call, err)
			}
		}
	}
	denied()
	if _, err := reader.Exec(ctx, "SET default_transaction_read_only = off; SET aiops.tenant = 'acme'"); err != nil {
		t.Fatal(err)
	}
	denied()
	if _, err := reader.Exec(ctx, "DELETE FROM ledger.entry_view"); err == nil {
		t.Error("the reader may write once its session is not read-only")
	}
	reads("the view of another tenant", "SELECT id FROM ledger.entry_view", "")
}

// What a view of a plugin says of the tenant is not what keeps the reader to the tenant default: a view with
// no filter shows it nothing of another one either, whatever it sets. The applier refuses a view of a table
// that no tenant policy protects, and one that calls a function of the plugin, which may read such a table.
func TestAPlainViewShowsAReaderNoOtherTenantOnDSN(t *testing.T) {
	ctx := t.Context()
	b := sqlfake.New(t)
	const tables = "CREATE TABLE entries (tenant_id text NOT NULL, id text NOT NULL); CREATE TABLE sites (id text NOT NULL); " +
		"CREATE FUNCTION all_sites() RETURNS SETOF text LANGUAGE sql SECURITY DEFINER AS 'SELECT id FROM sites'; "
	schema := func(name, view string) error {
		_, _, err := b.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: name, PlatformTables: []string{"sites"}, Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, SQL: tables + view}}})
		return err
	}
	if err := schema("plain", "CREATE VIEW mine AS SELECT id FROM entries"); err != nil {
		t.Fatal(err)
	}
	n := 0
	for what, view := range map[string]string{"a platform table": "SELECT id FROM sites", "one beside others": "SELECT e.id FROM entries e JOIN sites USING (id)", "a view of the catalog": "SELECT rolname AS id FROM pg_roles",
		"a function, which reads what its owner may": "SELECT id FROM all_sites() id"} {
		n++
		if err := schema(fmt.Sprint("whole_", n), "CREATE VIEW mine AS "+view); !errors.Is(err, driver.ErrRLS) || !strings.Contains(err.Error(), "mine") {
			t.Errorf("a view of %s: %v, want ErrRLS with its name", what, err)
		}
	}
	admin, err := pgx.Connect(ctx, b.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, "INSERT INTO plain.entries VALUES ('default', 'ours'), ('acme', 'theirs')"); err != nil {
		t.Fatal(err)
	}
	login, err := b.BootstrapRole(driver.PrincipalReaderLogin)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(b.DSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.User, cfg.Password = login, ""
	reader, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(ctx)
	for tenant, want := range map[string]string{"default": "ours", "acme": "", "": ""} {
		var got string
		if _, err := reader.Exec(ctx, "SELECT set_config('aiops.tenant', $1, false)", tenant); err != nil {
			t.Fatal(err)
		}
		if err := reader.QueryRow(ctx, "SELECT coalesce(string_agg(id, ' '), '') FROM plain.mine").Scan(&got); err != nil || got != want {
			t.Errorf("as %q the reader sees %q, %v, want %q", tenant, got, err, want)
		}
	}
}
