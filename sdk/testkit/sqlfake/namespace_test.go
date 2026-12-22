// SPDX-License-Identifier: Apache-2.0

package sqlfake_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// ledger is a definition-owned namespace of two versions: the second adds a table and a
// function that reads it, and changes the function of the first.
func ledger(name string, version int) durable.Namespace {
	put := func(body string) string {
		return `CREATE OR REPLACE FUNCTION ` + name + `.put(p text) RETURNS text LANGUAGE sql SECURITY DEFINER SET search_path = ` + name + `, pg_temp
			AS $$ INSERT INTO entries VALUES (current_setting('aiops.tenant'), p) RETURNING ` + body + ` $$`
	}
	ns := durable.Namespace{Key: events.Key, Name: name, Version: version,
		Steps: []durable.NamespaceStep{
			{Tables: "CREATE TABLE entries (tenant_id text, id text); CREATE TABLE site (id text)", Functions: put("'one ' || id")},
			{Tables: "ALTER TABLE entries ADD COLUMN note text; UPDATE entries SET note = 'old'; CREATE TABLE notes (tenant_id text, id text)",
				Functions: put("'two ' || id") + "; CREATE OR REPLACE FUNCTION " + name + ".notes() RETURNS bigint LANGUAGE sql SET search_path = " + name + " AS 'SELECT count(*) FROM notes'"},
		}[:version],
		WriterRights:   map[string]string{"entries": "SELECT, INSERT", "notes": "INSERT"},
		PlatformTables: []string{"site"},
		Caller:         durable.ProviderRights{Execute: []string{"put(text)"}},
		Maintain:       durable.ProviderRights{Tables: map[string]string{"entries": "SELECT"}},
	}
	if version == 1 {
		delete(ns.WriterRights, "notes")
		return ns
	}
	ns.Maintain.Execute, ns.Maintain.Tables["notes"] = []string{"notes()"}, "SELECT"
	return ns
}

// ending is a migrationSql whose process ends after left transactions.
type ending struct {
	fake.Logins
	left int
}

var errEnded = errors.New("the process ended")

func (e *ending) RoleTx(ctx context.Context, fn func(pgx.Tx) error) error {
	if e.left--; e.left < 0 {
		return errEnded
	}
	return e.Logins.RoleTx(ctx, fn)
}

func (e *ending) MigrationTx(ctx context.Context, schema string, fn func(pgx.Tx) error) error {
	if e.left--; e.left < 0 {
		return errEnded
	}
	return e.Logins.MigrationTx(ctx, schema, fn)
}

// namespaces is a throwaway database with the roles of two providers and an admin session.
type namespaces struct {
	*testing.T
	b      *sqlfake.Bundle
	m      fake.Logins
	admin  *pgx.Conn
	first  driver.Provider
	second driver.Provider
}

func newNamespaces(t *testing.T) *namespaces {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("set AIOPS_TEST_DSN to exercise a definition-owned namespace on PostgreSQL")
	}
	n := &namespaces{T: t, b: sqlfake.New(t)}
	n.m = fake.Logins{DSN: n.b.DSN, Prefix: n.b.RolePrefix}
	for name, p := range map[string]*driver.Provider{"first": &n.first, "second": &n.second} {
		spec, _, err := n.b.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: name, Maintenance: true})
		if err != nil {
			t.Fatal(err)
		}
		*p = driver.Provider{Role: spec.Role, MaintenanceRole: spec.MaintenanceRoles[0]}
	}
	var err error
	if n.admin, err = pgx.Connect(t.Context(), n.b.DSN); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.admin.Close(context.Background()) })
	return n
}

func (n *namespaces) must(err error) {
	n.Helper()
	if err != nil {
		n.Fatal(err)
	}
}

// want compares one text that the database answers, without the role prefix.
func (n *namespaces) want(what, want, query string, args ...any) {
	n.Helper()
	var got string
	if err := n.admin.QueryRow(n.Context(), query, args...).Scan(&got); err != nil || strings.ReplaceAll(got, n.b.RolePrefix, "") != want {
		n.Errorf("%s = %q, %v; want %q", what, got, err, want)
	}
}

// as runs a query of one text under a role, as tenant-a.
func (n *namespaces) as(role, query string) (got string, err error) {
	ctx := n.Context()
	err = pgx.BeginFunc(ctx, n.admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('aiops.tenant', 'tenant-a', true), set_config('role', $1, true)", role); err != nil {
			return err
		}
		return tx.QueryRow(ctx, query).Scan(&got)
	})
	return got, err
}

const (
	members  = "SELECT count(*)::text FROM pg_auth_members WHERE member = to_regrole($1)"
	policies = `SELECT string_agg(tablename || ' ' || policyname, ', ' ORDER BY tablename, policyname) FROM pg_policies WHERE schemaname = $1 AND policyname <> 'aiops_tenant_isolation'`
)

// ADR-064 decision 12: wherever the process ends, the next run completes the namespace and
// leaves the migration owner out of the writer role.
func TestApplyNamespaceAfterAnEndBetweenStepsOnDSN(t *testing.T) {
	n := newNamespaces(t)
	owner, err := n.b.BootstrapRole(driver.PrincipalMigrationOwner)
	n.must(err)
	for left, stops := 0, true; stops; left++ {
		ns := ledger(fmt.Sprintf("ledger_%d", left), 2)
		_, err := driver.ApplyNamespace(t.Context(), &ending{n.m, left}, n.b.RolePrefix, ns)
		if stops = errors.Is(err, errEnded); !stops {
			n.must(err)
			if left != 5 { // the read, a role, two versions, and the role again
				t.Errorf("an ApplyNamespace took %d transactions, want 5", left)
			}
		}
		if left == 2 || left == 3 || left == 4 {
			n.want("memberships of the owner after an end", "1", members, owner)
		}
		for range 2 { // the second run finds nothing to do
			v, err := driver.ApplyNamespace(t.Context(), n.m, n.b.RolePrefix, ns)
			if err != nil || v != 2 {
				t.Fatalf("after %d transactions, the next run = %d, %v; want version 2", left, v, err)
			}
			n.want("memberships of the owner", "0", members, owner)
		}
		n.want("owners of the functions", "w_"+ns.Name+" 2", `SELECT string_agg(DISTINCT proowner::regrole::text, ',') || ' ' || count(*) FROM pg_proc WHERE pronamespace = $1::regnamespace`, ns.Name)
		n.want("CREATE of the writer role", "false", "SELECT has_schema_privilege($1, $2, 'CREATE')::text", n.b.RolePrefix+"w_"+ns.Name, ns.Name)
	}
}

// A later version reaches the rows of every tenant and the providers that hold rights: the
// policy of each is on the new table, and a new function is anybody's only by a grant.
func TestNamespaceVersionsAndRightsOnDSN(t *testing.T) {
	n := newNamespaces(t)
	ctx, prefix := t.Context(), n.b.RolePrefix
	v1, v2 := ledger("ledger", 1), ledger("ledger", 2)
	apply := func(ns durable.Namespace, want int) {
		t.Helper()
		if v, err := driver.ApplyNamespace(ctx, n.m, prefix, ns); err != nil || v != want {
			t.Fatalf("ApplyNamespace = %d, %v; want %d", v, err, want)
		}
	}
	apply(v1, 1)
	for _, p := range []driver.Provider{n.first, n.second, n.first} { // twice is once
		n.must(driver.GrantNamespace(ctx, n.m, prefix, v1, p))
	}
	n.want("policies of version 1", "entries m_first, entries m_second", policies, "ledger")
	if got, err := n.as(n.first.Role, "SELECT ledger.put('x')"); got != "one x" || err != nil {
		t.Errorf("put at version 1 = %q, %v", got, err)
	}
	apply(v2, 2)
	n.want("policies of version 2", "entries m_first, entries m_second, notes m_first, notes m_second", policies, "ledger")
	n.want("notes written for every tenant", "old", "SELECT note FROM ledger.entries")
	if got, err := n.as(n.second.Role, "SELECT ledger.put('y')"); got != "two y" || err != nil {
		t.Errorf("put at version 2 = %q, %v", got, err)
	}
	if _, err := n.as(n.first.MaintenanceRole, "SELECT ledger.notes()::text"); err == nil {
		t.Error("a new function was called without a grant")
	}
	n.must(driver.GrantNamespace(ctx, n.m, prefix, v2, n.first))
	if got, err := n.as(n.first.MaintenanceRole, "SELECT ledger.notes()::text"); got != "0" || err != nil {
		t.Errorf("notes = %q, %v", got, err)
	}
	// An older binary leaves the namespace and what a newer one granted; one that ships
	// other SQL under a version is refused.
	apply(v1, 2)
	n.must(driver.GrantNamespace(ctx, n.m, prefix, v1, n.first))
	if got, err := n.as(n.first.MaintenanceRole, "SELECT ledger.notes()::text"); got != "0" || err != nil {
		t.Errorf("notes after a grant of the older version = %q, %v", got, err)
	}
	other := ledger("ledger", 2)
	other.Steps[1].Functions += " "
	if _, err := driver.ApplyNamespace(ctx, n.m, prefix, other); !errors.Is(err, driver.ErrMigration) {
		t.Errorf("another version 2 = %v, want ErrMigration", err)
	}
	// Each right goes with its provider, whichever version gave it, and a role that is gone
	// is no error.
	n.must(driver.RevokeNamespace(ctx, n.m, prefix, v1, n.first))
	n.must(driver.RevokeNamespace(ctx, n.m, prefix, v1, driver.Provider{Role: prefix + "p_gone", MaintenanceRole: prefix + "m_gone"}))
	n.want("policies after a revoke", "entries m_second, notes m_second", policies, "ledger")
	n.want("rights after a revoke", "m_second, migration_owner, p_second, w_ledger", `SELECT string_agg(DISTINCT replace(g.grantee::regrole::text, 's_', ''), ', ') FROM (
		SELECT relacl AS acl FROM pg_class WHERE relnamespace = 'ledger'::regnamespace UNION ALL SELECT proacl FROM pg_proc WHERE pronamespace = 'ledger'::regnamespace
		UNION ALL SELECT nspacl FROM pg_namespace WHERE nspname = 'ledger') o, aclexplode(o.acl) g`)
	if got, err := n.as(n.second.Role, "SELECT ledger.put('z')"); got != "two z" || err != nil {
		t.Errorf("put of the other provider = %q, %v", got, err)
	}
	// A policy that the applier did not write stops the next version, and nobody can enter
	// the writer role after a refusal.
	_, err := n.admin.Exec(ctx, "CREATE POLICY open ON ledger.entries USING (true)")
	n.must(err)
	v3 := ledger("ledger", 2)
	v3.Version, v3.Steps = 3, append(v3.Steps, v3.Steps[0])
	v3.Steps[2].Tables = "CREATE TABLE more (tenant_id text)"
	if v, err := driver.ApplyNamespace(ctx, n.m, prefix, v3); !errors.Is(err, driver.ErrRLS) || v != 2 {
		t.Errorf("a version over a foreign policy = %d, %v; want 2 and ErrRLS", v, err)
	}
	owner, err := n.b.BootstrapRole(driver.PrincipalMigrationOwner)
	n.must(err)
	n.want("memberships of the owner after a refusal", "0", members, owner)
}

// The relay of one provider works while another gets its rights. The two take the locks of
// the tables in their own order, and the grant that PostgreSQL ends for it runs again.
func TestGrantNamespaceRunsAgainAfterADeadlockOnDSN(t *testing.T) {
	n := newNamespaces(t)
	ctx, ns := t.Context(), ledger("ledger", 2)
	_, err := driver.ApplyNamespace(ctx, n.m, n.b.RolePrefix, ns)
	n.must(err)
	relay, err := n.admin.Begin(ctx)
	n.must(err)
	defer func() { _ = relay.Rollback(context.WithoutCancel(ctx)) }()
	_, err = relay.Exec(ctx, "SET LOCAL deadlock_timeout = '1min'; LOCK TABLE ledger.notes IN ROW EXCLUSIVE MODE")
	n.must(err)
	granted := make(chan error, 1)
	go func() { granted <- driver.GrantNamespace(ctx, n.m, n.b.RolePrefix, ns, n.first) }()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var waits bool
		n.must(relay.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND relation = 'ledger.notes'::regclass)").Scan(&waits))
		if waits {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the grant waits for no table of the relay")
		}
	}
	_, err = relay.Exec(ctx, "LOCK TABLE ledger.entries IN ROW EXCLUSIVE MODE")
	n.must(err)
	n.must(relay.Commit(ctx))
	n.must(<-granted)
	n.want("policies", "entries m_first, notes m_first", policies, "ledger")
}

// ADR-064 decisions 8 and 43: two instances of one provider of events work at once on one
// server, each on the outbox, the writer role and the rights that durable makes on a site.
func TestTwoInstancesOfAnEventsProviderOnDSN(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("set AIOPS_TEST_DSN to run two instances on PostgreSQL")
	}
	ctx := t.Context()
	run := func(b *sqlfake.Bundle, emits int) error {
		if _, _, err := b.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: events.OutboxName, Owned: []durable.Namespace{events.Outbox}}); err != nil {
			return err
		}
		var drv driver.Driver
		root := kerneltest.New(t)
		for _, p := range []kernel.Plugin{b.Plugin, kernel.Define(kernel.Plugin{ID: "aiops/events-outbox", Inject: []kernel.Dep{kernel.Need(driver.DriverKey)},
			Apply: func(c *kernel.Context, _ any) error { drv = driver.DriverKey.Of(c); return nil }})} {
			if err := root.Plugin(p, nil).Await(ctx); err != nil {
				return err
			}
		}
		for i := range emits {
			if err := drv.InTx(tenantsfake.As(ctx, []string{"tenant-a", "tenant-b"}[i%2]), func(tx sql.Tx) error {
				_, err := drv.Pgx(tx).Exec(ctx, "SELECT events_outbox.emit('s', 'work', 'x')")
				return err
			}); err != nil {
				return err
			}
		}
		// The relay sees every tenant, the caller path that of its handle.
		for _, c := range []struct {
			in   func(context.Context, func(sql.Tx) error) error
			want int
		}{{drv.Maintain, emits}, {drv.InTx, emits / 2}} {
			var n int
			if err := c.in(tenantsfake.As(ctx, "tenant-a"), func(tx sql.Tx) error {
				return drv.Pgx(tx).QueryRow(ctx, "SELECT count(*) FROM events_outbox.outbox").Scan(&n)
			}); err != nil || n != c.want {
				return fmt.Errorf("%d events, %w; want %d", n, err, c.want)
			}
		}
		return nil
	}
	var instances sync.WaitGroup
	for i := range 2 {
		b := sqlfake.New(t)
		instances.Go(func() {
			if err := run(b, 4+2*i); err != nil {
				t.Errorf("instance %d: %v", i, err)
			}
		})
	}
	instances.Wait()
}
