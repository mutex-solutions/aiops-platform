// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/plugins/approval"
	auditchain "github.com/mutex-solutions/aiops-platform/plugins/audit-chain"
	clockplugin "github.com/mutex-solutions/aiops-platform/plugins/clock"
	"github.com/mutex-solutions/aiops-platform/plugins/durable"
	eventsoutbox "github.com/mutex-solutions/aiops-platform/plugins/events-outbox"
	jobsqueue "github.com/mutex-solutions/aiops-platform/plugins/jobs-queue"
	kvpostgres "github.com/mutex-solutions/aiops-platform/plugins/kv-postgres"
	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	tenantdirectory "github.com/mutex-solutions/aiops-platform/plugins/tenant-directory"
	tenanthandle "github.com/mutex-solutions/aiops-platform/plugins/tenant-handle"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/conformance"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	lifecyclefake "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// approvalSite is the row approval beside the real rows of sql, kv, jobs, events, audit, clock and
// durable, which makes its schema.
type approvalSite struct {
	*testing.T
	*pgSite
	comp  *compositionfake.Reader
	row   *kernel.Fiber
	chain audit.Audit
	floor def.Approval
}

// newApprovalSite mounts the row with config once the rows of more, which have a schema and no
// config, are there, and around has mounted what else it needs. The pools have four connections. The
// cases run one after the other: a hook is a value of the process, so a listener of one site would
// have a say in the tickets of another.
func newApprovalSite(t *testing.T, config map[string]any, around func(*kernel.Root), more ...kernel.Plugin) *approvalSite {
	t.Helper()
	s := &approvalSite{T: t, pgSite: openSite(t)}
	comp, compPlugin := compositionfake.New()
	s.comp = comp
	kerneltest.Mount(s.root, compPlugin, tenanthandle.Plugin, clockplugin.Plugin)
	s.launcher.SchemasFn = func(e kernel.Entry, origin string) (launch.Schema, bool) {
		info, ok := s.launcher.TableFn(e, origin)
		return launch.Schema{Migrations: info.Durable.Migrations, Migrator: info.Durable.Migrator}, ok
	}
	// durable expands a schema before its row mounts, so a row of its own entry stands for it.
	stateful := append([]kernel.Plugin{kvpostgres.Plugin, jobsqueue.Plugin, eventsoutbox.Plugin, auditchain.Plugin}, more...)
	mounted, rows, infos := map[string]launch.MountedModule{}, []composition.Row{}, []launch.ModuleInfo{}
	for _, p := range append(slices.Clip(stateful), approval.Plugin) {
		kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/row", Apply: func(c *kernel.Context, _ any) error {
			e, _ := kernel.EntryOf(c)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.modules[e], mounted[p.ID] = moduleOf(t, p), launch.MountedModule{Entry: e}
			return nil
		}}))
		rows, infos = append(rows, composition.Row{ID: p.ID, Plugin: p.ID, State: kernel.Pending}), append(infos, moduleOf(t, p))
	}
	s.launcher.ModulesFn = func() []launch.ModuleInfo { return infos }
	s.launcher.MountedFn = func() map[string]launch.MountedModule { return mounted }
	s.comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	s.comp.Mount(composition.ScopeProcess, rows)
	if err := ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	dsn := func(principal string) string { return loginDSN(t, s.db.DSN, s.db.RolePrefix, principal) }
	s.mount(sqlplatform.Plugin, map[string]any{"platformDsn": dsn(driver.PrincipalPlatformLogin), "migrationDsn": dsn(driver.PrincipalMigrationLogin),
		"roleAdminDsn": dsn(driver.PrincipalRoleAdmin), "rolePrefix": s.db.RolePrefix}, moduleOf(t, sqlplatform.Plugin))
	s.mountPostgres("4")
	s.mount(durable.NewWithMemory(durable.NewMemory()), map[string]any{"rolePrefix": s.db.RolePrefix}, moduleOf(t, durable.Plugin))
	_, ip := identitiesfake.New()
	kerneltest.Mount(s.root, ip)
	around(s.root)
	for _, p := range stateful {
		s.mount(p, nil, moduleOf(t, p))
	}
	s.row = s.mount(approval.Plugin, config, moduleOf(t, approval.Plugin))
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(def.Key), kernel.Need(audit.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.floor, s.chain = def.Key.Of(c), audit.Key.Of(c); return nil }}))
	return s
}

func (s *approvalSite) sql(statement string, args ...any) {
	s.T.Helper()
	if _, err := s.admin.Exec(context.Background(), statement, args...); err != nil {
		s.T.Fatal(err)
	}
}

// records are the records of the row in the chain of the tenant.
func (s *approvalSite) records(tenant string) (out []audit.Record) {
	s.T.Helper()
	page, err := s.chain.Export(tenantsfake.As(s.T.Context(), tenant), 0, audit.MaxPage)
	if err != nil {
		s.T.Fatal(err)
	}
	for _, e := range page.Events {
		if e.Plugin == approval.ID {
			out = append(out, e.Record)
		}
	}
	return out
}

func (s *approvalSite) said(tenant string) []events.Event {
	s.T.Helper()
	rows, err := s.admin.Query(s.T.Context(), "SELECT topic, payload FROM events_outbox.outbox WHERE tenant_id = $1 AND scope = $2 ORDER BY seq", tenant, approval.ID)
	if err != nil {
		s.T.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (e events.Event, err error) {
		err = r.Scan(&e.Topic, &e.Payload)
		return e, err
	})
	if err != nil {
		s.T.Fatal(err)
	}
	return out
}

// TestApprovalSuiteOnDSN is the suite of approval on the row, whose votes, records, events and
// sweeps are those of the real rows. The fake of tenants is what stores the table of a tenant,
// which the directory does from S4b.
func TestApprovalSuiteOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	conformance.Run(t, func(t *testing.T) conformance.Site {
		dir, tp := tenantsfake.NewDirectory("default")
		config := conformance.Config(conformance.Table())
		s := newApprovalSite(t, config, func(root *kernel.Root) { kerneltest.Mount(root, tp) })
		return conformance.Site{Root: s.root, Provider: s.row, Config: config, Tenants: dir, Composition: s.comp,
			Store: func(t *testing.T, tenant string, table def.Table) { dir.Config("", tenant, conformance.Overlay(table)) },
			Lapse: func(t *testing.T, tenant, id string) {
				s.sql("UPDATE approval.approval_request SET expires_at = now() - interval '1 second' WHERE tenant_id = $1 AND id = $2", tenant, id)
			},
			Sweep: func(t *testing.T, tenant string) {
				s.sql("UPDATE jobs_queue.river_job SET state = 'available', scheduled_at = now() WHERE state = 'scheduled' AND scope = $1", approval.ID)
				for end := time.Now().Add(30 * time.Second); s.count("jobs_queue.river_job WHERE state IN ('available', 'running', 'retryable') AND scope = '"+approval.ID+"'") > 0; time.Sleep(20 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatal("the sweeps did not run in 30 s")
					}
				}
			},
			Break: func(t *testing.T, key string) {
				for of, table := range map[string][2]string{audit.Key.Name(): {"audit_chain.audit_event", "action"}, events.Key.Name(): {"events_outbox.outbox", "topic"}} {
					if key == of {
						s.sql("ALTER TABLE " + table[0] + " ADD CONSTRAINT refused CHECK (" + table[1] + " NOT LIKE 'approval.%') NOT VALID")
					} else {
						s.sql("ALTER TABLE " + table[0] + " DROP CONSTRAINT IF EXISTS refused")
					}
				}
			},
			Records: func(t *testing.T, tenant string) []audit.Record { return s.records(tenant) },
			Events:  func(t *testing.T, tenant string) []events.Event { return s.said(tenant) },
		}
	})
}

// newApprovalWithDirectory is a site with the real directory, in which acme and globex have the
// approvers ann and bob.
func newApprovalWithDirectory(t *testing.T, ttl string) (*approvalSite, tenants.Tenants) {
	t.Helper()
	config := conformance.Config(def.Table{Tiers: def.Tiers{"0": {Approvers: 1}, "1": {Approvers: 1}, "2": {Approvers: 1}, "3": {Approvers: 2}}})
	config["ttl"] = ttl
	var dir tenants.Tenants
	life, lp := lifecyclefake.New()
	s := newApprovalSite(t, config, func(root *kernel.Root) { kerneltest.Mount(root, lp) }, tenantdirectory.Plugin)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/directory", Inject: []kernel.Dep{kernel.Need(tenants.Key)},
		Apply: func(c *kernel.Context, _ any) error { dir = tenants.Key.Of(c); return nil }}))
	for _, tenant := range []string{"acme", "globex"} {
		ctx := tenantsfake.As(t.Context(), tenant)
		if err := life.Make(ctx); err != nil {
			t.Fatal(err)
		}
		for _, who := range []string{"fake#ann", "fake#bob"} {
			if err := dir.PutBinding(ctx, tenants.Binding{Subject: who, Role: tenants.Approver}); err != nil {
				t.Fatal(err)
			}
		}
	}
	return s, dir
}

// TestApprovalOnDSN: on the real directory two people approve a write of the tier 3, and a binding
// that the directory takes back opens the ticket again. Each step is in the chain of the tenant with
// who did it. The tables show a transaction with no tenant nothing, and one of a tenant its own.
func TestApprovalOnDSN(t *testing.T) {
	needDSN(t)
	s, dir := newApprovalWithDirectory(t, "1h")
	ctx := tenantsfake.As(t.Context(), "acme")
	k, err := s.floor.Request(ctx, conformance.Request(1, 3))
	if err != nil {
		t.Fatal(err)
	}
	for i, who := range []string{"ann", "bob"} {
		got, err := s.floor.Decide(ctx, k.ID, identitiesfake.Caller("acme", who, true), def.VoteApprove, k.Digest, "approval-surface-api", "")
		if want := []def.State{def.Open, def.Approved}[i]; err != nil || got.State != want {
			t.Fatalf("the vote of %s: %+v, %v; want it %s", who, got, err, want)
		}
	}
	if got, err := s.floor.Recheck(ctx, k.ID); err != nil || got.State != def.Approved {
		t.Fatalf("Recheck = %+v, %v", got, err)
	}
	if err := dir.DeleteBinding(ctx, tenants.Binding{Subject: "fake#ann", Role: tenants.Approver}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.floor.Recheck(ctx, k.ID); err != nil || got.State != def.Open || !got.Decisions[0].Void || got.Decisions[1].Void {
		t.Fatalf("Recheck without the binding of ann = %+v, %v", got, err)
	}
	var said []string
	for _, r := range s.records("acme") {
		said = append(said, r.Action+" "+r.Actor+" "+r.Detail["state"]+r.Detail["vote"]+r.Detail["subject"])
	}
	if want := []string{"approval.requested fake#alice open", "approval.decided fake#ann openapprove", "approval.decided fake#bob approvedapprove", "approval.voided  openfake#ann", "approval.requested  open"}; !slices.Equal(said, want) {
		t.Errorf("the chain holds %q, want %q", said, want)
	}
	if n := s.count("jobs_queue.river_job WHERE scope = '" + approval.ID + "' AND tenant_id = 'acme'"); n != 2 {
		t.Errorf("the ticket has %d sweeps, want one for each time that it was open", n)
	}

	if _, err := s.floor.Request(tenantsfake.As(t.Context(), "globex"), conformance.Request(1, 1)); err != nil {
		t.Fatal(err)
	}
	role, err := driver.PluginRole(s.db.RolePrefix, approval.ID)
	if err != nil {
		t.Fatal(err)
	}
	for tenant, want := range map[string][2]int{"": {0, 0}, "acme": {1, 2}, "globex": {1, 0}} {
		if err := pgx.BeginFunc(t.Context(), s.admin, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), "SELECT set_config($1, $2, true)", driver.TenantSetting, tenant); err != nil {
				return err
			}
			if _, err := tx.Exec(t.Context(), "SET LOCAL ROLE "+pgx.Identifier{role}.Sanitize()); err != nil {
				return err
			}
			var got [2]int
			err := tx.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM approval.approval_request), (SELECT count(*) FROM approval.approval_decision)").Scan(&got[0], &got[1])
			if got != want {
				t.Errorf("a transaction of %q sees %v tickets and votes, want %v", tenant, got, want)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestApprovalExpiresOnDSN: nobody touches the queue, the clock or the tables, and a ticket is
// expired once after its time, with one event.
func TestApprovalExpiresOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s, _ := newApprovalWithDirectory(t, "2s")
	ctx := tenantsfake.As(t.Context(), "acme")
	k, err := s.floor.Request(ctx, conformance.Request(1, 1))
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		got, err := s.floor.Get(ctx, k.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State == def.Expired {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("a minute after its request the ticket is %+v", got)
		}
	}
	if time.Now().Before(k.Expires) {
		t.Error("the ticket expired before its time")
	}
	if said := s.said("acme"); len(said) != 2 || said[1].Topic != def.TopicDecided {
		t.Errorf("the outbox holds %+v", said)
	}
}

// TestApprovalEmitsBeforeItAppendsOnDSN: the directory writes the event of a binding and then its
// record, and so does approval, so the two never wait for each other in a ring (ADR-045).
func TestApprovalEmitsBeforeItAppendsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s, dir := newApprovalWithDirectory(t, "1h")
	ctx, stop := context.WithTimeout(tenantsfake.As(t.Context(), "acme"), time.Minute)
	defer stop()
	eve := tenants.Binding{Subject: "fake#eve", Role: tenants.Viewer}
	var all sync.WaitGroup
	for name, write := range map[string]func(byte) error{
		"a binding": func(byte) error { return errors.Join(dir.PutBinding(ctx, eve), dir.DeleteBinding(ctx, eve)) },
		"a ticket": func(n byte) error {
			k, err := s.floor.Request(ctx, conformance.Request(n+1, 1))
			if err == nil {
				_, err = s.floor.Decide(ctx, k.ID, identitiesfake.Caller("acme", "ann", true), def.VoteApprove, k.Digest, "test", "")
			}
			return err
		},
	} {
		all.Go(func() {
			for n := range byte(100) {
				if err := write(n); err != nil {
					t.Errorf("%s, round %d: %v", name, n, err)
					return
				}
			}
		})
	}
	all.Wait()
}

// TestVotesAtOnceOnDSN: more voters than the pool has connections vote at once on tickets of the
// tier 3, with a request for the same plan among them, and each ticket has two votes and one end.
func TestVotesAtOnceOnDSN(t *testing.T) {
	needDSN(t)
	s, _ := newApprovalWithDirectory(t, "1h")
	ctx, stop := context.WithTimeout(tenantsfake.As(t.Context(), "acme"), time.Minute)
	defer stop()
	const plans = 8
	var all sync.WaitGroup
	for n := range plans {
		k, err := s.floor.Request(ctx, conformance.Request(byte(n+1), 3))
		if err != nil {
			t.Fatal(err)
		}
		for i := range 6 {
			all.Go(func() {
				who := []string{"ann", "bob", "bob"}[i%3]
				if _, err := s.floor.Decide(ctx, k.ID, identitiesfake.Caller("acme", who, true), def.VoteApprove, k.Digest, "test", ""); err != nil && !errors.Is(err, def.ErrVoted) && !errors.Is(err, def.ErrClosed) {
					t.Errorf("the vote of %s: %v", who, err)
				}
			})
		}
	}
	all.Wait()
	if n := s.count("approval.approval_request WHERE state = 'approved'"); n != plans {
		t.Errorf("%d of %d tickets are approved", n, plans)
	}
	if v, e := s.count("approval.approval_decision"), s.count("events_outbox.outbox WHERE topic = 'approval.decided'"); v != 2*plans || e != 2*plans {
		t.Errorf("%d tickets have %d votes and %d events of a vote, want %d of each", plans, v, e, 2*plans)
	}
}
