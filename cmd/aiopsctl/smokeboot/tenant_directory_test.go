// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	tenantdirectory "github.com/mutex-solutions/aiops-platform/plugins/tenant-directory"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	lifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	lifecyclefake "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/conformance"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// directorySite is tenant-directory beside the real rows of sql, jobs, kv, events, audit,
// tenantMint and durable, which makes its schema. The fake of tenantLifecycle asks for its step.
type directorySite struct {
	*testing.T
	*oneTx
	life  *lifecyclefake.Fake
	dir   tenants.Tenants
	authz tenants.Authz
}

func newDirectorySite(t *testing.T, ids ...string) *directorySite {
	t.Helper()
	needDSN(t)
	s := &directorySite{T: t, oneTx: newOneTxWith(t, []string{never}, []string{"4"}, tenantdirectory.Plugin)}
	life, p := lifecyclefake.New()
	s.life = life
	kerneltest.Mount(s.root, p, kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey)},
		Apply: func(c *kernel.Context, _ any) error {
			s.dir, s.authz = tenants.Key.Of(c), tenants.AuthzKey.Of(c)
			return nil
		}}))
	for _, id := range ids {
		if err := life.Make(s.as(id)); err != nil {
			t.Fatalf("make %s: %v", id, err)
		}
	}
	return s
}

func (s *directorySite) as(tenant string) context.Context {
	return tenantsfake.As(s.T.Context(), tenant)
}

func (s *directorySite) exec(statement string, args ...any) {
	s.T.Helper()
	if _, err := s.admin.Exec(context.Background(), statement, args...); err != nil {
		s.T.Fatal(err)
	}
}

func (s *directorySite) denied(what string, err error) {
	s.T.Helper()
	if !errors.Is(err, tenants.ErrDenied) {
		s.T.Errorf("%s = %v, want ErrDenied", what, err)
	}
}

// TestTenantDirectorySuiteOnDSN is the suite of tenants and authz on the row. The tables of the
// platform and those of a tenant are read under the roles that durable made.
func TestTenantDirectorySuiteOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	conformance.Run(t, func(t *testing.T) conformance.Site {
		s := newDirectorySite(t, "acme", "globex", "initech")
		s.exec("UPDATE tenant_directory.tenant SET status = 'suspended' WHERE tenant_id = 'initech'")
		s.exec("UPDATE tenant_directory.tenant_index SET status = 'suspended' WHERE id = 'initech'")
		return conformance.Site{Root: s.root, Provider: s.providers[len(s.providers)-1], Composition: s.comp,
			Break: func() { s.exec("ALTER SCHEMA tenant_directory RENAME TO away") },
			Disable: func(row, tenant string) { // as the overlay of a tenant is written from S4b
				s.exec("INSERT INTO tenant_directory.profile_overlay (tenant_id, row_id, enabled) VALUES ($1, $2, false)", tenant, row)
			}}
	})
}

// TestBindingAuditAndEventCommitTogether: each write of a binding, of a platform user, of a
// tenant and of its limits is one transaction with its audit record and its event, and where
// one of the three is refused none is there. The records of a tenant are in its own chain and
// those of the platform in that of the platform.
func TestBindingAuditAndEventCommitTogether(t *testing.T) {
	s := newDirectorySite(t, "acme")
	ann, root := tenants.Binding{Subject: "i#ann", Role: tenants.TenantAdmin}, tenants.PlatformUser{Subject: "i#root", Role: tenants.PlatformAdmin}
	if err := s.dir.PutPlatformUser(s.as("acme"), tenants.PlatformUser{Subject: "i#eve", Role: tenants.PlatformAdmin}); err != nil { // who stays
		t.Fatal(err)
	}
	for _, w := range []struct {
		name, state, chain, action string
		left                       int // rows of state once it is done
		write                      func() error
	}{
		{"PutBinding", "tenant_binding WHERE tenant_id = 'acme'", "acme", "tenant_binding.added", 1, func() error { return s.dir.PutBinding(s.as("acme"), ann) }},
		{"DeleteBinding", "tenant_binding WHERE tenant_id = 'acme'", "acme", "tenant_binding.removed", 0, func() error { return s.dir.DeleteBinding(s.as("acme"), ann) }},
		{"PutPlatformUser", "platform_user WHERE tenant_id = 'platform'", tenants.Platform, "platform_user.added", 2, func() error { return s.dir.PutPlatformUser(s.as("acme"), root) }},
		{"DeletePlatformUser", "platform_user WHERE tenant_id = 'platform'", tenants.Platform, "platform_user.removed", 1, func() error { return s.dir.DeletePlatformUser(s.as("acme"), root) }},
		{"the record of a tenant", "tenant WHERE tenant_id = 'globex'", "globex", "tenant.created", 1, func() error { return s.life.Make(s.as("globex")) }},
		{"the limits of a tenant", "tenant_limits WHERE tenant_id = 'initech'", "initech", "tenant_limits.changed", 1, func() error { return s.life.Make(s.as("initech")) }},
		{"the index of the tenants", "tenant_index WHERE id = 'umbrella'", tenants.Platform, "tenant.listed", 1, func() error { return s.life.Make(s.as("umbrella")) }},
	} {
		// A tenant.listed of the tenants that were made before is not counted, by its object.
		of := map[string]string{"tenant.listed": " AND object = 'umbrella'"}[w.action]
		counts := func() [3]int {
			return [3]int{s.count("tenant_directory." + w.state), s.count("audit_chain.audit_event WHERE tenant_id = '" + w.chain + "' AND action = '" + w.action + "'" + of),
				s.count("events_outbox.outbox WHERE tenant_id = '" + w.chain + "' AND topic = '" + w.action + "'" + strings.ReplaceAll(of, "object = 'umbrella'", "convert_from(payload, 'UTF8')::json->>'object' = 'umbrella'"))}
		}
		before := counts()
		for table, column := range map[string]string{"audit_chain.audit_event": "action", "events_outbox.outbox": "topic"} {
			s.exec(fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT refused CHECK (%s <> '%s') NOT VALID", table, column, w.action))
			err := w.write()
			if pg := (*pgconn.PgError)(nil); err == nil || errors.As(err, &pg) && pg.Code != "23514" { // check_violation; the saga keeps its text alone
				t.Errorf("%s with %s refused = %v", w.name, table, err)
			}
			s.exec("ALTER TABLE " + table + " DROP CONSTRAINT refused")
			if got := counts(); got != before {
				t.Errorf("%s with %s refused leaves %v rows of the state, the chain and the outbox, want %v", w.name, table, got, before)
			}
		}
		for range 2 { // the second changes nothing and so says nothing
			if err := w.write(); err != nil {
				t.Fatalf("%s: %v", w.name, err)
			}
			if got, want := counts(), [3]int{w.left, before[1] + 1, before[2] + 1}; got != want {
				t.Errorf("%s leaves %v rows of the state, the chain and the outbox, want %v", w.name, got, want)
			}
		}
	}
	page, err := s.chain.Export(s.as("acme"), 0, audit.MaxPage)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(page.Events, func(e audit.Event) bool { return e.Action == "tenant_binding.added" }); i < 0 || page.Events[i].Plugin != tenantdirectory.ID ||
		page.Events[i].Object != "i#ann" || page.Events[i].Detail["role"] != "tenant-admin" {
		t.Errorf("the chain of acme holds %+v", page.Events)
	}
}

// TestTheDirectoryEmitsBeforeItAppends: a plugin that does both in a transaction emits first
// and appends last (ADR-045), as the row does, so the two never wait for each other in a ring.
func TestTheDirectoryEmitsBeforeItAppends(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newDirectorySite(t, "acme")
	ctx, stop := context.WithTimeout(s.as("acme"), 30*time.Second)
	defer stop()
	ann := tenants.Binding{Subject: "i#ann", Role: tenants.Viewer}
	var both sync.WaitGroup
	for name, write := range map[string]func() error{
		"a binding": func() error { return errors.Join(s.dir.PutBinding(ctx, ann), s.dir.DeleteBinding(ctx, ann)) },
		"a plugin that emits first": func() error {
			return s.view.InTx(ctx, func(tx sql.Tx) error {
				if err := s.ev.EmitTx(tx, events.Event{Topic: "beside", Payload: []byte("{}")}); err != nil {
					return err
				}
				return s.chain.AppendTx(tx, audit.Record{Action: "beside", Object: "x"})
			})
		},
	} {
		both.Go(func() {
			for n := range 100 {
				if err := write(); err != nil {
					t.Errorf("%s, round %d: %v", name, n, err)
					return
				}
			}
		})
	}
	both.Wait()
}

// TestListNeedsNoHandle: List reads the index of the platform whatever handle its caller has,
// and a transaction of the row with none sees no row of any table all the same.
func TestListNeedsNoHandle(t *testing.T) {
	s := newDirectorySite(t, "default", "acme")
	for name, ctx := range map[string]context.Context{"no handle": t.Context(), "one of acme": s.as("acme"), "one of nobody": s.as("nobody")} {
		if ids, err := s.dir.List(ctx); err != nil || !slices.Equal(ids, []string{"acme", "default"}) {
			t.Errorf("List with %s = %q, %v; want both tenants", name, ids, err)
		}
	}
	role, err := driver.PluginRole(s.db.RolePrefix, tenantdirectory.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(t.Context(), s.admin, func(tx pgx.Tx) error {
		names, err := tx.Query(t.Context(), "SELECT tablename::text FROM pg_tables WHERE schemaname = 'tenant_directory' AND tablename NOT LIKE '\\_%'")
		if err != nil {
			return err
		}
		tables, err := pgx.CollectRows(names, pgx.RowTo[string])
		if err != nil || len(tables) != 10 {
			return fmt.Errorf("the tables %q, %w", tables, err)
		}
		if _, err := tx.Exec(t.Context(), "SET LOCAL ROLE "+pgx.Identifier{role}.Sanitize()); err != nil {
			return err
		}
		for _, table := range tables {
			var n int
			if err := tx.QueryRow(t.Context(), "SELECT count(*) FROM tenant_directory."+table).Scan(&n); err != nil || n != 0 {
				t.Errorf("a transaction with no handle sees %d rows of %s, %v", n, table, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n := s.count("tenant_directory.tenant"); n != 2 {
		t.Errorf("the directory holds %d tenants", n)
	}
}

// TestARoleOfAnotherTenantDoesNotCount: a binding, an unknown role and a role of the wrong kind
// that somebody wrote past the row, and a role over the platform give nothing in a tenant that
// they do not name.
func TestARoleOfAnotherTenantDoesNotCount(t *testing.T) {
	s := newDirectorySite(t, "acme", "globex")
	if err := s.dir.PutBinding(s.as("acme"), tenants.Binding{Subject: "i#ann", Role: tenants.TenantAdmin}); err != nil {
		t.Fatal(err)
	}
	if err := s.dir.PutPlatformUser(t.Context(), tenants.PlatformUser{Subject: "i#root", Role: tenants.PlatformAdmin}); err != nil {
		t.Fatal(err)
	}
	s.exec(`INSERT INTO tenant_directory.tenant_binding (tenant_id, subject, role, created_at) VALUES ('globex', 'i#bob', 'owner', now()),
		('globex', 'i#bob', 'platform-admin', now()), ('platform', 'i#bob', 'tenant-admin', now())`)
	s.exec("INSERT INTO tenant_directory.platform_user (tenant_id, subject, role, created_at) VALUES ('platform', 'i#bob', 'tenant-admin', now()), ('globex', 'i#bob', 'platform-admin', now())")
	if err := s.authz.Check(s.as("acme"), "i#ann", tenants.SecretsWrite); err != nil {
		t.Errorf("the administrator of acme: %v", err)
	}
	s.denied("the administrator of acme in globex", s.authz.Check(s.as("globex"), "i#ann", tenants.SecretsWrite))
	s.denied("the administrator of acme with no handle", s.authz.Check(t.Context(), "i#ann", tenants.SecretsWrite))
	s.denied("a platform user in a tenant", s.authz.Check(s.as("acme"), "i#root", tenants.SecretsWrite))
	s.denied("an unknown role", s.authz.Check(s.as("globex"), "i#bob", tenants.IncidentsView))
	s.denied("a role of the platform in a tenant", s.authz.Check(s.as("globex"), "i#bob", tenants.ManagePlatform))
	s.denied("a role of a tenant over the platform", s.authz.Check(s.as(tenants.Platform), "i#bob", tenants.SecretsWrite))
	if err := s.authz.Check(s.as("globex"), "i#root", tenants.ManagePlatform); err != nil {
		t.Errorf("the platform user: %v", err)
	}
}

// TestAuthzReadsNoCache: a binding that another process deletes is gone at the next check.
func TestAuthzReadsNoCache(t *testing.T) {
	s := newDirectorySite(t, "acme")
	b := tenants.Binding{Subject: "i#ann", Role: tenants.Approver}
	for n := range 3 {
		if err := s.dir.PutBinding(s.as("acme"), b); err != nil {
			t.Fatal(err)
		}
		if err := s.authz.Check(s.as("acme"), b.Subject, tenants.ApprovalsDecide); err != nil {
			t.Errorf("round %d: %v", n, err)
		}
		s.exec("DELETE FROM tenant_directory.tenant_binding")
		s.denied("the check after a delete of another process", s.authz.Check(s.as("acme"), b.Subject, tenants.ApprovalsDecide))
	}
}

// TestTenantsInATransactionOnDSN: consumers that hold every connection of their pool in
// transactions of sql still read their tenant and check a permission, since the provider of
// tenants has a pool apart, as that of secrets.
func TestTenantsInATransactionOnDSN(t *testing.T) {
	s := newDirectorySite(t, "acme")
	ctx, stop := context.WithTimeout(s.as("acme"), 10*time.Second)
	defer stop()
	const callers = 4 // the connections of a pool of the site
	var in sync.WaitGroup
	in.Add(callers)
	done := make(chan error, callers)
	for range callers {
		go func() {
			done <- s.view.InTx(ctx, func(sql.Tx) error {
				in.Done()
				in.Wait() // each holds a connection
				if err := s.authz.Check(ctx, "i#ann", tenants.ChatAsk); !errors.Is(err, tenants.ErrDenied) {
					return fmt.Errorf("Check = %w", err)
				}
				_, err := s.dir.Record(ctx)
				return err
			})
		}()
	}
	for range callers {
		if err := <-done; err != nil {
			t.Errorf("a call of tenants in a transaction: %v", err)
		}
	}
}

// TestTombstonedAndReservedIdsAreRefused: the step fails for the id of a tenant that was deleted
// and for a reserved one, of which default is made alone, and leaves nothing.
func TestTombstonedAndReservedIdsAreRefused(t *testing.T) {
	s := newDirectorySite(t, "default")
	s.exec("INSERT INTO tenant_directory.tenant_tombstone (tenant_id, id, purged_at) VALUES ('platform', 'purged', now())")
	for id, want := range map[string]string{"purged": "never used again", "admin": lifecycle.ErrID.Error(), "fake": lifecycle.ErrID.Error(), "anonymous": lifecycle.ErrID.Error(),
		tenants.Platform: lifecycle.ErrID.Error(), "aiops-x": lifecycle.ErrID.Error(), "kube-system": lifecycle.ErrID.Error(), "Acme": lifecycle.ErrID.Error()} {
		if err := s.life.Make(s.as(id)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("the tenant %q: %v; want %q", id, err, want)
		}
		if _, err := s.dir.Record(s.as(id)); !errors.Is(err, tenants.ErrNotFound) {
			t.Errorf("Record of %q = %v, want ErrNotFound", id, err)
		}
	}
	if ids, err := s.dir.List(t.Context()); err != nil || !slices.Equal(ids, []string{"default"}) {
		t.Errorf("List = %q, %v; want default alone", ids, err)
	}
	if n := s.count("tenant_directory.tenant_tombstone"); n != 1 {
		t.Errorf("the undo left %d tombstones", n)
	}
	if n := s.count("audit_chain.audit_event WHERE tenant_id <> 'default' AND object <> 'default'"); n != 0 {
		t.Errorf("a tenant that was refused left %d records", n)
	}
}
