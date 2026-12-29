// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	eventsoutbox "github.com/mutex-solutions/aiops-platform/plugins/events-outbox"
	jobsqueue "github.com/mutex-solutions/aiops-platform/plugins/jobs-queue"
	kvpostgres "github.com/mutex-solutions/aiops-platform/plugins/kv-postgres"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/conformance"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
)

// The platform form of rule 4 of the transaction contract on the real providers (ADR-065
// decisions 10 and 15).

const noHandle = "no handle"

// handles keeps what the handlers of the caller run under, by the payload of the job.
type handles struct {
	mu sync.Mutex
	m  map[string][]string
}

func (h *handles) of(payload string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.m[payload])
}

func (h *handles) handle(t *testing.T, c *conformance.Consumer, kind string) {
	t.Helper()
	if err := c.Jobs.Handle(c.Context, kind, func(ctx context.Context, j jobs.Job) error {
		under, ok := tenants.FromContext(ctx)
		name := under.Tenant()
		if !ok {
			name = noHandle
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.m == nil {
			h.m = map[string][]string{}
		}
		h.m[string(j.Payload)] = append(h.m[string(j.Payload)], name)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestPlatformEnqueueRunsWithNoHandle: a job of a platformSql transaction is there once that
// commits, on the queue of the platform and with no tenant, and its handler gets no handle.
func TestPlatformEnqueueRunsWithNoHandle(t *testing.T) {
	t.Parallel()
	needDSN(t)
	s := newJobsSite(t, nil)
	c := s.env.Consumer(t, jobsCaller, jobKinds("work")...)
	var got handles
	got.handle(t, c, "work")
	enqueue := func(ctx context.Context, payload string, end error) error {
		return c.PlatformTx(ctx, func(tx sql.Tx) error {
			if _, err := c.Jobs.EnqueueTx(tx, jobs.Job{Kind: "work", Payload: []byte(payload), Unique: "one key"}); err != nil {
				return err
			}
			return end
		})
	}
	if err := enqueue(t.Context(), "dropped", errParticular); !errors.Is(err, errParticular) {
		t.Fatalf("the transaction that fails = %v", err)
	}
	if n := s.count(jobsTable); n != 0 {
		t.Fatalf("a rolled back transaction of the platform left %d jobs", n)
	}
	// The handle of the context is not the transaction's, which has none.
	if err := enqueue(tenantsfake.As(t.Context(), "acme"), "platform", nil); err != nil {
		t.Fatal(err)
	}
	enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: "work", Payload: []byte("tenant"), Unique: "one key"})
	eventually(t, 30*time.Second, "both jobs run", func() bool { return len(got.of("platform")) > 0 && len(got.of("tenant")) > 0 })
	s.same("what the job of the platform ran under", got.of("platform"), noHandle)
	s.same("what the job of the tenant ran under", got.of("tenant"), "acme")
	s.same("the jobs", s.column("SELECT '<' || tenant_id || '> ' || queue || ' ' || scope FROM "+jobsTable+" ORDER BY tenant_id"),
		"<> platform_reconcile "+jobsCaller, "<acme> stable_reconcile "+jobsCaller)
}

// TestPlatformEmitDeliversWithNoHandle: an event of a platformSql transaction is kept under
// the reserved id, and its subscriber gets no handle.
func TestPlatformEmitDeliversWithNoHandle(t *testing.T) {
	t.Parallel()
	needDSN(t)
	s := newOutboxSite(t, 10)
	hears := subscriber(t, s.env, "hears", nil, "work")
	emit := func(open func(context.Context, func(sql.Tx) error) error, payload string, end error) error {
		return open(tenantsfake.As(t.Context(), "acme"), func(tx sql.Tx) error {
			if err := hears.view.EmitTx(tx, events.Event{Topic: "work", Payload: []byte(payload)}); err != nil {
				return err
			}
			return end
		})
	}
	if err := emit(s.env.Platform.InTx, "dropped", errParticular); !errors.Is(err, errParticular) {
		t.Fatalf("the transaction that fails = %v", err)
	}
	for payload, open := range map[string]func(context.Context, func(sql.Tx) error) error{
		"own role": s.env.Platform.InTx, "platform role": s.env.Platform.PlatformTx, "tenant": hears.db.InTx,
	} {
		if err := emit(open, payload, nil); err != nil {
			t.Fatalf("%s: %v", payload, err)
		}
	}
	eventually(t, 30*time.Second, "every event delivered", func() bool { return len(hears.took("")) >= 2 && len(hears.took("acme")) >= 1 })
	s.same("the events delivered with no handle", slices.Sorted(slices.Values(once(hears.took("")))), "own role", "platform role")
	s.same("the events of the tenant", once(hears.took("acme")), "tenant")
	s.same("the outbox", s.column("SELECT tenant_id || ' ' || convert_from(payload, 'UTF8') FROM events_outbox.outbox ORDER BY 1"),
		"acme tenant", "platform own role", "platform platform role")
}

// TestSqlTxWithNoHandleIsStillRefused: no handle in a transaction of sql is a mistake and no
// work of the platform.
func TestSqlTxWithNoHandleIsStillRefused(t *testing.T) {
	t.Parallel()
	needDSN(t)
	s := newOutboxSite(t, 10)
	c := s.jobsSite.env.Consumer(t, jobsCaller, jobKinds("work")...)
	hears := subscriber(t, s.env, "hears", nil, "work")
	if err := c.InTx(t.Context(), func(tx sql.Tx) error {
		if _, err := c.Jobs.EnqueueTx(tx, jobs.Job{Kind: "work"}); !errors.Is(err, jobs.ErrRule4) {
			t.Errorf("EnqueueTx = %v, want ErrRule4", err)
		}
		return nil
	}); err != nil {
		t.Error(err)
	}
	if err := hears.try(t.Context(), "work", "x"); !errors.Is(err, events.ErrRule4) {
		t.Errorf("EmitTx = %v, want ErrRule4", err)
	}
	if _, err := c.Jobs.Enqueue(t.Context(), jobs.Job{Kind: "work"}); !errors.Is(err, jobs.ErrTenantRequired) {
		t.Errorf("Enqueue = %v, want ErrTenantRequired", err)
	}
	if n := s.count(jobsTable) + s.count("events_outbox.outbox"); n != 0 {
		t.Errorf("the refused calls left %d rows", n)
	}
}

// TestPlatformLoginCannotEnterAnotherRole: the platform login may set the role of each
// consumer of platformSql and of the participants that take its transactions, and no other.
func TestPlatformLoginCannotEnterAnotherRole(t *testing.T) {
	t.Parallel()
	needDSN(t)
	s := newOutboxSite(t, 10)
	login, err := s.db.BootstrapRole(driver.PrincipalPlatformLogin)
	if err != nil {
		t.Fatal(err)
	}
	may := s.column(`SELECT rolname::text FROM pg_roles WHERE starts_with(rolname, $1) AND rolname <> $2 AND pg_has_role($2, oid, 'SET') ORDER BY 1`, s.db.RolePrefix, login)
	s.same("the roles that the platform login may set", may,
		"p_conformance__callers", "p_conformance__one", "p_durable", "p_events_outbox", "p_jobs_queue", "s_platform_role")
	s.same("those that it has without setting them", s.column(`SELECT rolname::text FROM pg_roles WHERE starts_with(rolname, $1) AND rolname <> $2 AND pg_has_role($2, oid, 'USAGE') ORDER BY 1`, s.db.RolePrefix, login))

	cfg, err := pgxpool.ParseConfig(s.dsn(t, driver.PrincipalPlatformLogin))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.ConnectConfig(t.Context(), cfg.ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	for id, want := range map[string]string{jobsqueue.ID: "", eventsoutbox.ID: "", kvpostgres.ID: "42501"} {
		role, err := driver.PluginRole(s.db.RolePrefix, id)
		if err != nil {
			t.Fatal(err)
		}
		_, err = conn.Exec(t.Context(), "SET ROLE "+pgx.Identifier{role}.Sanitize())
		code := ""
		if pg := (*pgconn.PgError)(nil); errors.As(err, &pg) {
			code = pg.Code
		} else if err != nil {
			t.Fatal(err)
		}
		if code != want {
			t.Errorf("SET ROLE to that of %s ends with SQLSTATE %q, want %q", id, code, want)
		}
	}
}

// TestLimitZeroPausesATenant: a rate of zero for a tenant and queue class starts none of its
// jobs and holds up no other tenant, and the end of the limit lets them run.
func TestLimitZeroPausesATenant(t *testing.T) {
	t.Parallel()
	needDSN(t)
	s := newJobsSite(t, nil)
	c := s.env.Consumer(t, jobsCaller, jobKinds("work")...)
	var got handles
	got.handle(t, c, "work")
	acme := tenantsfake.As(t.Context(), "acme")
	if err := c.Jobs.Limit(acme, sd.QueueReconcile, 0); err != nil {
		t.Fatal(err)
	}
	id := enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: "work", Payload: []byte("paused")})[0]
	enqueueJobs(t, c.Jobs, "umbrella", 1, jobs.Job{Kind: "work", Payload: []byte("free")})
	eventually(t, 30*time.Second, "the job of the other tenant run", func() bool { return len(got.of("free")) == 1 })
	eventually(t, 30*time.Second, "the job of the paused tenant put off", func() bool {
		return s.count(jobsTable+" WHERE tenant_id = 'acme' AND state = 'scheduled' AND scheduled_at > now() + interval '30 s' AND attempt = 0") == 1
	})
	if err := c.Jobs.Limit(acme, sd.QueueReconcile, jobs.DefaultRate); err != nil {
		t.Fatal(err)
	}
	if err := c.Jobs.Snooze(acme, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	eventually(t, 30*time.Second, "the job run once the limit is gone", func() bool { return len(got.of("paused")) == 1 })
}

// TestAPausedBacklogHoldsUpNoOtherTenant: a tenant that is paused with more jobs, of several
// kinds and a high priority, than its queue fetches in the minute that each of them waits takes
// no more than a part of the fetches, so that a job of another tenant still starts. That holds once
// each of its jobs was fetched for the first time, which the test waits for (ADR-065, note on T06).
func TestAPausedBacklogHoldsUpNoOtherTenant(t *testing.T) {
	t.Parallel()
	needDSN(t)
	s := newJobsSite(t, map[string]any{"workers": int64(2)})
	names := []string{"work", "hold", "idle", "other"}
	c := s.env.Consumer(t, jobsCaller, jobKinds(names...)...)
	var got handles
	for _, name := range names {
		got.handle(t, c, name)
	}
	if err := c.Jobs.Limit(tenantsfake.As(t.Context(), "acme"), sd.QueueReconcile, 0); err != nil {
		t.Fatal(err)
	}
	for _, name := range names { // one of each, and its copies
		enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: name, Payload: []byte("paused"), Priority: jobs.MaxPriority, RunAt: time.Now().Add(time.Hour)})
	}
	s.copies("acme", 400)
	begun := time.Now()
	eventually(t, 4*time.Minute, "each paused job put off once, and the first of them back", func() bool {
		return time.Since(begun) > 65*time.Second && s.count(jobsTable+" WHERE tenant_id = 'acme' AND state = 'available' AND created_at = scheduled_at") == 0
	})
	// Those that came back during the first round are still before the first free job.
	bound := 40 * time.Second
	for i := range 5 {
		payload := fmt.Sprint("free ", i)
		enqueueJobs(t, c.Jobs, "umbrella", 1, jobs.Job{Kind: "work", Payload: []byte(payload)})
		eventually(t, bound, "a job of another tenant run beside the backlog", func() bool { return len(got.of(payload)) == 1 })
		bound = 10 * time.Second
	}
	if n := len(got.of("paused")); n != 0 {
		t.Errorf("%d jobs of the paused tenant ran", n)
	}
}

// copies makes n more of each job of tenant, which are due now.
func (s *jobsSite) copies(tenant string, n int) {
	s.exec(`INSERT INTO `+jobsTable+` (args, kind, max_attempts, metadata, priority, queue, state, scheduled_at)
		SELECT args, kind, max_attempts, metadata, priority, queue, 'available', now() FROM `+jobsTable+`, generate_series(1, $2::int) WHERE tenant_id = $1`, tenant, n)
}

// TestPausedTenantsLeaveABusyOneItsRate: a tenant inside its budget with a backlog starts its rate
// a minute, however many other things its queue class holds back.
func TestPausedTenantsLeaveABusyOneItsRate(t *testing.T) {
	t.Parallel()
	needDSN(t)
	s := newJobsSite(t, nil)
	names := []string{"work", "hold", "idle", "other"}
	c := s.env.Consumer(t, jobsCaller, jobKinds(names...)...)
	var got handles
	for _, name := range names {
		got.handle(t, c, name)
	}
	later := time.Now().Add(time.Hour) // of the one job of each kind that is copied
	paused := []string{"acme", "globex", "initech", "hooli"}
	for _, tenant := range paused {
		if err := c.Jobs.Limit(tenantsfake.As(t.Context(), tenant), sd.QueueReconcile, 0); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			enqueueJobs(t, c.Jobs, tenant, 1, jobs.Job{Kind: name, Payload: []byte("paused"), RunAt: later})
		}
		s.copies(tenant, 5)
	}
	if err := c.Jobs.Limit(tenantsfake.As(t.Context(), "umbrella"), sd.QueueReconcile, 600); err != nil {
		t.Fatal(err)
	}
	enqueueJobs(t, c.Jobs, "umbrella", 1, jobs.Job{Kind: "work", Payload: []byte("busy"), RunAt: later})
	eventually(t, time.Minute, "each paused job put off", func() bool {
		return s.count(jobsTable+" WHERE state = 'available' OR state = 'running'") == 0
	})
	s.copies("umbrella", 1700)
	// 600 start at once, as after any pause, and then the rate counts.
	eventually(t, 2*time.Minute, "the full bucket of the busy tenant used up", func() bool { return len(got.of("busy")) >= 900 })
	before := len(got.of("busy"))
	time.Sleep(40 * time.Second)
	if n := len(got.of("busy")) - before; n < 320 {
		t.Errorf("%d jobs of a tenant with a rate of 600 a minute started in 40 s, want about 400", n)
	}
	if n := len(got.of("paused")); n != 0 {
		t.Errorf("%d jobs of the paused tenants ran", n)
	}
}

// TestBusyTenantsHoldUpNoOther: tenants that have a rate and a backlog of a high priority do not
// take each fetch of the processes with what waits for their budget (ADR-065, note on T06).
func TestBusyTenantsHoldUpNoOther(t *testing.T) {
	t.Parallel()
	needDSN(t)
	cfg := map[string]any{"workers": int64(1)} // 50 fetches a second
	s := newJobsSite(t, cfg)
	_, second := s.replica(t, cfg)
	names := []string{"work", "hold", "idle", "other"}
	c := s.env.Consumer(t, jobsCaller, jobKinds(names...)...)
	var got handles
	for _, of := range []*conformance.Consumer{c, second.Consumer(t, jobsCaller, jobKinds(names...)...)} {
		for _, name := range names {
			got.handle(t, of, name)
		}
	}
	busy := []string{"acme", "globex"}
	for _, tenant := range busy {
		if err := c.Jobs.Limit(tenantsfake.As(t.Context(), tenant), sd.QueueReconcile, 300); err != nil {
			t.Fatal(err)
		}
		for _, name := range names { // one of each, and its copies
			enqueueJobs(t, c.Jobs, tenant, 1, jobs.Job{Kind: name, Payload: []byte("busy"), Priority: jobs.MaxPriority, RunAt: time.Now().Add(time.Hour)})
		}
		s.copies(tenant, 900)
	}
	eventually(t, 4*time.Minute, "each job of the busy tenants fetched once", func() bool {
		return s.count(jobsTable+" WHERE tenant_id <> 'umbrella' AND state = 'available' AND created_at = scheduled_at") == 0
	})
	// Those that came back meanwhile stand before a free job, once. How long they take is a matter of the machine. Were they to
	// come back faster than they are fetched, they would never run out.
	eventually(t, 4*time.Minute, "what came back during the first round fetched", func() bool {
		return s.count(jobsTable+" WHERE tenant_id <> 'umbrella' AND state = 'available'") < 30
	})
	for i := range 10 {
		payload := fmt.Sprint("free ", i)
		enqueueJobs(t, c.Jobs, "umbrella", 1, jobs.Job{Kind: "work", Payload: []byte(payload)})
		eventually(t, 10*time.Second, "a job of another tenant run beside the backlogs", func() bool { return len(got.of(payload)) == 1 })
	}
	if n := s.count(jobsTable + " WHERE tenant_id <> 'umbrella' AND state <> 'completed'"); n < 100 {
		t.Errorf("%d jobs of the busy tenants are left, so nothing was held up", n)
	}
}

// TestPurgeDropsWhatThePlatformHoldsOnDSN: what a plugin has for the platform goes with its
// last tenant, and stays while another tenant is purged.
func TestPurgeDropsWhatThePlatformHoldsOnDSN(t *testing.T) {
	t.Parallel()
	needDSN(t)
	s := newOutboxSite(t, 10)
	c := s.jobsSite.env.Consumer(t, jobsCaller, jobKinds("work")...)
	hears := subscriber(t, s.env, "hears", nil, "work")
	if err := c.PlatformTx(t.Context(), func(tx sql.Tx) error {
		_, err := c.Jobs.EnqueueTx(tx, jobs.Job{Kind: "work", RunAt: time.Now().Add(time.Hour)})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.env.Platform.InTx(t.Context(), func(tx sql.Tx) error {
		return hears.view.EmitTx(tx, events.Event{Topic: "work"})
	}); err != nil {
		t.Fatal(err)
	}
	eventually(t, 30*time.Second, "the event delivered", func() bool { return len(hears.took("")) > 0 })
	s.unload(c.Fiber)
	s.unload(hears.fiber)
	held := func() []string {
		return s.column(`SELECT 'job of <' || tenant_id || '>' FROM ` + jobsTable + ` WHERE scope = '` + jobsCaller + `'
			UNION ALL SELECT 'subscription of <' || tenant_id || '>' FROM events_outbox.subscription WHERE scope = 'conformance/hears' ORDER BY 1`)
	}
	for _, step := range []struct {
		tenant string
		want   []string
	}{{"acme", []string{"job of <>", "subscription of <platform>"}}, {"default", nil}} {
		for _, scope := range []string{jobsCaller, "conformance/hears"} {
			if err := s.env.Purge(tenantsfake.As(t.Context(), step.tenant), scope); err != nil {
				t.Fatalf("purge of %s in %s: %v", scope, step.tenant, err)
			}
		}
		s.same("what is left after a purge in "+step.tenant, held(), step.want...)
	}
}
