// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mutex-solutions/aiops-platform/plugins/clock"
	"github.com/mutex-solutions/aiops-platform/plugins/durable"
	jobsqueue "github.com/mutex-solutions/aiops-platform/plugins/jobs-queue"
	kvpostgres "github.com/mutex-solutions/aiops-platform/plugins/kv-postgres"
	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	sqlpostgres "github.com/mutex-solutions/aiops-platform/plugins/sql-postgres"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/conformance"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	jobsprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/jobs-probe"
)

const (
	jobsCaller = "conformance/one" // a plugin of the suite, with a schema and kinds of its own
	jobsTable  = "jobs_queue.river_job"
)

// jobsSite is one database with the processes of a site on it, each a root of its own:
// jobs-queue beside the real rows of sql and kv, on pools of four connections, and in the
// first process durable, which makes every schema.
type jobsSite struct {
	*pgSite // of the first process
	solo    *conformance.Solo
	env     *conformance.Env
	durable *kernel.Fiber
	linked  []launch.ModuleInfo // beside the plugins of the suite
	mounted map[string]launch.MountedModule
}

// jobsSites bounds the sites that run at once. With slots, and with those of test/dist beside them, the
// most that was open at once was 276 of the 400 connections of the one server.
var jobsSites = make(chan struct{}, 8)

func newJobsSite(t *testing.T, cfg map[string]any, linked ...launch.ModuleInfo) *jobsSite {
	t.Helper()
	needDSN(t)
	jobsSites <- struct{}{}
	t.Cleanup(func() { <-jobsSites })
	s := &jobsSite{pgSite: openSite(t), solo: &conformance.Solo{SQL: true}, linked: linked, mounted: map[string]launch.MountedModule{}}
	if err := ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	s.env = s.process(t, s.pgSite, cfg, true)
	return s
}

// replica starts a second process of the site.
func (s *jobsSite) replica(t *testing.T, cfg map[string]any) (*pgSite, *conformance.Env) {
	t.Helper()
	p := &pgSite{TB: t, db: s.db, admin: s.admin, root: kerneltest.New(t), modules: map[kernel.Entry]launch.ModuleInfo{}}
	return p, s.process(t, p, cfg, false)
}

func (s *jobsSite) dsn(t *testing.T, principal string) string {
	t.Helper()
	return loginDSN(t, s.db.DSN, s.db.RolePrefix, principal)
}

func (s *jobsSite) process(t *testing.T, p *pgSite, cfg map[string]any, leads bool) *conformance.Env {
	t.Helper()
	var launchPlugin kernel.Plugin
	if p.launcher == nil {
		p.launcher, launchPlugin = launchfake.New()
		p.launcher.AvailabilityRecheckFn = func(k kernel.AnyKey) error { return p.root.Notify(t.Context(), k) }
	}
	p.launcher.Flags = map[string]string{}
	if role, ok := cfg["role"].(string); ok {
		p.launcher.Flags["role"] = role
		cfg = maps.Clone(cfg)
		delete(cfg, "role")
	}
	p.launcher.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
		if info, ok := s.solo.Lookup(e, origin); ok {
			return info, true
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if _, ok := p.modules[e]; !ok && p.mounting.ID != "" {
			p.modules[e] = p.mounting // asked by a provider before the Apply of the row runs
		}
		info, ok := p.modules[e]
		return info, ok
	}
	p.launcher.ModulesFn = func() []launch.ModuleInfo { return slices.Concat(s.solo.Modules(), s.linked) }
	if launchPlugin.ID != "" {
		kerneltest.Mount(p.root, launchPlugin)
	}
	_, tenantsPlugin := tenantsfake.New()
	kerneltest.Mount(p.root, tenantsPlugin, clock.Plugin)

	env := &conformance.Env{Root: p.root, Now: time.Now, Advance: time.Sleep, Consumer: s.solo.Consumer(p.root),
		Replica: func(t *testing.T) *conformance.Env { _, env := s.replica(t, cfg); return env }}
	if err := p.root.Plugin(sqlplatform.Plugin, map[string]any{"platformDsn": s.dsn(t, driver.PrincipalPlatformLogin), "migrationDsn": s.dsn(t, driver.PrincipalMigrationLogin),
		"roleAdminDsn": s.dsn(t, driver.PrincipalRoleAdmin), "rolePrefix": s.db.RolePrefix}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.postgres = p.root.Plugin(sqlpostgres.Plugin, map[string]any{"dsn": s.dsn(t, driver.PrincipalRuntimeLogin), "rolePrefix": s.db.RolePrefix})
	if err := p.postgres.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if leads {
		comp, rows := s.lead(t, p)
		var purge sd.Purge
		kerneltest.Mount(p.root, kernel.Define(kernel.Plugin{ID: "aiops-test/purge", Inject: []kernel.Dep{kernel.Need(sd.PurgeKey)},
			Apply: func(c *kernel.Context, _ any) error { purge = sd.PurgeKey.Of(c); return nil }}))
		env.Purge = func(ctx context.Context, scope string) error {
			h, _ := tenants.FromContext(ctx)
			if err := p.root.Settle(t.Context()); err != nil { // the provider has declared its reconciler
				return err
			}
			// The callers stay mounted, and a purge refuses the scope of a row: the rows leave
			// the composition for the call.
			comp.Mount(composition.ScopeProcess, nil)
			defer comp.Mount(composition.ScopeProcess, rows)
			_, err := purge.Purge(ctx, scope, h.Tenant())
			return err
		}
	}
	p.mount(kvpostgres.Plugin, nil, moduleOf(t, kvpostgres.Plugin))
	if !leads {
		// The leader of the site is the first process, and one reconciler here is enough to
		// purge from the second.
		declared, plugin := conformance.NewDeclared()
		kerneltest.Mount(p.root, plugin)
		env.Purge = declared.Purge
	}
	p.mu.Lock()
	p.mounting = moduleOf(t, jobsqueue.Plugin)
	p.mu.Unlock()
	env.Mounts(t, p.launcher, jobsqueue.Plugin, cfg)
	return env
}

// lead mounts durable, which makes the schemas of the rows of the site, and returns the
// composition that it reads and its rows.
func (s *jobsSite) lead(t *testing.T, p *pgSite) (*compositionfake.Reader, []composition.Row) {
	t.Helper()
	infos := slices.Concat(s.linked, s.solo.Modules(), []launch.ModuleInfo{moduleOf(t, kvpostgres.Plugin), moduleOf(t, jobsqueue.Plugin)})
	var rows []composition.Row
	for _, info := range infos {
		info.Scope = info.ID
		// durable expands a row before it mounts, so a row of its own entry stands for it.
		kerneltest.Mount(p.root, kernel.Define(kernel.Plugin{ID: "aiops-test/row", Apply: func(c *kernel.Context, _ any) error {
			e, _ := kernel.EntryOf(c)
			p.mu.Lock()
			defer p.mu.Unlock()
			p.modules[e], s.mounted[info.ID] = info, launch.MountedModule{Entry: e}
			return nil
		}}))
		rows = append(rows, composition.Row{ID: info.ID, Plugin: info.ID, State: kernel.Pending})
	}
	p.launcher.MountedFn = func() map[string]launch.MountedModule { return maps.Clone(s.mounted) }
	p.launcher.SchemasFn = func(e kernel.Entry, origin string) (launch.Schema, bool) {
		info, ok := p.launcher.TableFn(e, origin)
		return launch.Schema{Migrations: info.Durable.Migrations, Migrator: info.Durable.Migrator}, ok
	}
	comp, compPlugin := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess}) // which a purge reads
	comp.Mount(composition.ScopeProcess, rows)
	kerneltest.Mount(p.root, compPlugin)
	s.durable = p.mount(durable.NewWithMemory(durable.NewMemory()), map[string]any{"rolePrefix": s.db.RolePrefix}, moduleOf(t, durable.Plugin))
	return comp, rows
}

// TestJobsQueueSuiteOnDSN is the suite of jobs on the real chain: the callers have roles
// and schemas of their own, a purge goes through durablePurge, and a second process works
// on the same store.
func TestJobsQueueSuiteOnDSN(t *testing.T) {
	t.Parallel()
	needDSN(t)
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		return newJobsSite(t, map[string]any{"workers": int64(1)}).env
	})
}

func jobKinds(names ...string) (out []sd.JobKind) {
	for _, n := range names {
		out = append(out, sd.JobKind{Name: n, Class: sd.QueueReconcile})
	}
	return out
}

func (s *jobsSite) exec(query string, args ...any) {
	s.Helper()
	if _, err := s.admin.Exec(context.Background(), query, args...); err != nil {
		s.Fatal(err)
	}
}

// column reads one column of strings as the superuser.
func (s *jobsSite) column(query string, args ...any) []string {
	s.Helper()
	rows, err := s.admin.Query(context.Background(), query, args...)
	if err != nil {
		s.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		s.Fatal(err)
	}
	for i := range out {
		out[i] = strings.ReplaceAll(out[i], s.db.RolePrefix, "")
	}
	return out
}

func (s *jobsSite) same(what string, got []string, want ...string) {
	s.Helper()
	if !slices.Equal(got, want) {
		s.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

func enqueueJobs(t *testing.T, view jobs.Jobs, tenant string, n int, j jobs.Job) (ids []string) {
	t.Helper()
	for range n {
		id, err := view.Enqueue(tenantsfake.As(t.Context(), tenant), j)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

// eventually is until for what takes longer than its ten seconds.
func eventually(t *testing.T, limit time.Duration, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(limit); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not reached in %s: %s", limit, what)
		}
	}
}

// TestJobsQueueSchemaOnDSN: the tables of the library are as its migrator made them, with
// the fixed grants of ADR-045 and no others, and a leader that dies on the way leaves the
// rest to the next one (ADR-064 decisions 23, 24 and 27).
func TestJobsQueueSchemaOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, nil)
	s.same("tables with their owner, row-level security and policies", s.column(`SELECT relname || ' ' || relowner::regrole || ' ' || relrowsecurity || ' ' || relforcerowsecurity
		|| ' ' || (SELECT count(*) FROM pg_policy WHERE polrelid = c.oid) FROM pg_class c WHERE relnamespace = 'jobs_queue'::regnamespace AND relkind = 'r' ORDER BY 1`),
		"_aiops_schema_version s_migration_owner false false 0", "client_beat s_migration_owner false false 0", "river_job s_migration_owner false false 0", "river_leader s_migration_owner false false 0",
		"river_migration s_migration_owner false false 0", "river_notification s_migration_owner false false 0", "river_queue s_migration_owner false false 0")
	const all = " p_jobs_queue DELETE,INSERT,SELECT,UPDATE"
	s.same("grants", s.column(`SELECT o.name || ' ' || CASE g.grantee WHEN 0 THEN 'public' ELSE g.grantee::regrole::text END || ' ' || string_agg(g.privilege_type, ',' ORDER BY g.privilege_type)
		FROM (SELECT relname::text AS name, relowner AS owner, relacl AS acl FROM pg_class WHERE relnamespace = 'jobs_queue'::regnamespace
			UNION ALL SELECT 'schema', nspowner, nspacl FROM pg_namespace WHERE nspname = 'jobs_queue') o, aclexplode(o.acl) g
		WHERE g.grantee <> o.owner GROUP BY o.name, g.grantee ORDER BY 1`),
		"_aiops_schema_version p_jobs_queue SELECT", "client_beat"+all, "river_job"+all, "river_job_id_seq p_jobs_queue SELECT,USAGE", "river_leader"+all,
		"river_migration p_jobs_queue SELECT", "river_notification"+all, "river_notification_id_seq p_jobs_queue SELECT,USAGE", "river_queue"+all, "schema p_jobs_queue USAGE")
	s.same("roles of the provider", s.column(`SELECT rolname::text FROM pg_roles WHERE starts_with(rolname, $1) AND rolname LIKE '%jobs_queue' ORDER BY 1`, s.db.RolePrefix), "p_jobs_queue")
	const version = `SELECT version || ' ' || (SELECT max(version) FROM jobs_queue.river_migration WHERE line = 'main') || ' ' || xmin FROM jobs_queue._aiops_schema_version`
	applied := s.column(version)
	if len(applied) != 1 || !strings.HasPrefix(applied[0], "8 8 ") {
		t.Errorf("applied versions of the schema and of the line = %q, want 8 and 8", applied)
	}

	// As the database sees it: a caller's role reaches nothing, and no insert lacks its stamp.
	for what, c := range map[string]struct{ role, statement, code string }{
		"a caller that reads":    {"p_conformance__one", "SELECT FROM " + jobsTable, "42501"},
		"a caller that writes":   {"p_conformance__one", "DELETE FROM " + jobsTable, "42501"},
		"a job with no tenant":   {"p_jobs_queue", "INSERT INTO " + jobsTable + ` (kind, max_attempts, metadata) VALUES ('k', 1, '{"aiops_scope": "s"}')`, "23502"},
		"a job with no plugin":   {"p_jobs_queue", "INSERT INTO " + jobsTable + ` (kind, max_attempts, metadata) VALUES ('k', 1, '{"aiops_tenant": "t"}')`, "23502"},
		"a stamp that is forged": {"p_jobs_queue", "INSERT INTO " + jobsTable + ` (kind, max_attempts, tenant_id) VALUES ('k', 1, 't')`, "428C9"},
	} {
		err := pgx.BeginFunc(t.Context(), s.admin, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), "SET LOCAL ROLE "+pgx.Identifier{s.db.RolePrefix + c.role}.Sanitize()); err != nil {
				t.Fatal(err)
			}
			_, err := tx.Exec(t.Context(), c.statement)
			return err
		})
		if pg := (*pgconn.PgError)(nil); !errors.As(err, &pg) || pg.Code != c.code {
			t.Errorf("%s: %v, want SQLSTATE %s", what, err, c.code)
		}
	}

	s.unload(s.durable)
	s.unload(s.mount(durable.NewWithMemory(durable.NewMemory()), map[string]any{"rolePrefix": s.db.RolePrefix}, moduleOf(t, durable.Plugin)))
	s.same("the version once a second leader has led", s.column(version), applied...)

	// The library adds an enum value in version 4 and uses it in 6.
	db := newSite(t)
	line := moduleOf(t, jobsqueue.Plugin)
	login, _ := db.db.BootstrapRole(driver.PrincipalPlatformLogin)
	var ran []int
	row := module{id: jobsqueue.ID, inject: line.Inject, provides: line.Provides, version: 8, migrator: func(ctx context.Context, tx sql.Tx, step sd.MigrationStep) error {
		if ran = append(ran, step.Version); step.Version == 6 && len(ran) == 6 {
			if _, err := db.admin.Exec(t.Context(), `SELECT pg_terminate_backend(pid, 3000) FROM pg_stat_activity WHERE datname = current_database() AND usename = $1`, login); err != nil {
				return err
			}
		}
		return line.Durable.Migrator.(sd.Migrator)(ctx, tx, step)
	}}
	first, _ := db.lead(row)
	if err := first.Await(t.Context()); !errors.Is(err, kernel.ErrInactive) {
		t.Fatalf("the leader that lost its session = %v, want ErrInactive", err)
	}
	db.want("the version that a dead leader left", `SELECT version::text FROM jobs_queue._aiops_schema_version`, "5")
	next, _ := db.lead(row)
	db.active(next)
	if want := []int{1, 2, 3, 4, 5, 6, 6, 7, 8}; !slices.Equal(ran, want) {
		t.Errorf("the migrator ran for %v, want %v", ran, want)
	}
	db.want("the version of the next leader", `SELECT version::text FROM jobs_queue._aiops_schema_version`, "8")
}

// jobInbox counts the runs of each job.
type jobInbox struct {
	mu   sync.Mutex
	runs map[string]int
}

func (b *jobInbox) add(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.runs == nil {
		b.runs = map[string]int{}
	}
	b.runs[id]++
}

func (b *jobInbox) len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.runs)
}

// TestJobsQueueReplicaOnDSN is ADR-045's replica case (ADR-064 decision 11): two clients in
// one process with the handler on one of them alone, where every job runs. It then ends
// every session of the two, and starts a process of the api role, which only inserts.
func TestJobsQueueReplicaOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, nil)
	_, other := s.replica(t, nil)
	without := s.env.Consumer(t, jobsCaller, jobKinds("work", "hold", "idle")...)
	with := other.Consumer(t, jobsCaller, jobKinds("work", "hold", "idle")...)
	var got jobInbox
	handler := func(_ context.Context, j jobs.Job) error { got.add(j.ID); return nil }
	if err := with.Jobs.Handle(with.Context, "work", handler); err != nil {
		t.Fatal(err)
	}
	enqueueJobs(t, without.Jobs, "acme", 60, jobs.Job{Kind: "work", MaxAttempts: 1})
	eventually(t, time.Minute, "every job run by the client that has the handler", func() bool { return got.len() == 60 })

	// Jobs that no process handles, first in the queue and more than it fetches in a round.
	enqueueJobs(t, without.Jobs, "acme", 600, jobs.Job{Kind: "idle", Priority: jobs.MaxPriority})
	begun := time.Now()
	enqueueJobs(t, without.Jobs, "umbrella", 1, jobs.Job{Kind: "work"})
	eventually(t, time.Minute, "a job behind those", func() bool { return got.len() == 61 })
	t.Logf("a job behind 600 of a kind with no handler ran after %s", time.Since(begun))

	leaders := func() (n int) {
		for _, c := range []*conformance.Consumer{without, with} {
			if ok, err := c.Jobs.Leader(t.Context()); err == nil && ok {
				n++
			}
		}
		return n
	}
	eventually(t, 30*time.Second, "one leader", func() bool { return leaders() == 1 })
	login, _ := s.db.BootstrapRole(driver.PrincipalRuntimeLogin)
	if ended := s.column(`SELECT pg_terminate_backend(pid)::text FROM pg_stat_activity WHERE datname = current_database() AND usename = $1`, login); len(ended) < 4 {
		t.Fatalf("ended %d sessions, want those of two processes", len(ended))
	}
	eventually(t, 10*time.Second, "a job written after the outage", func() bool {
		_, err := without.Jobs.Enqueue(tenantsfake.As(t.Context(), "acme"), jobs.Job{Kind: "work"})
		return err == nil
	})
	eventually(t, time.Minute, "that job run", func() bool { return got.len() >= 62 })
	eventually(t, 30*time.Second, "one leader after the outage", func() bool { return leaders() == 1 })

	_, api := s.replica(t, map[string]any{"role": "api"})
	inserts := api.Consumer(t, jobsCaller, jobKinds("work", "hold", "idle")...)
	if err := inserts.Jobs.Handle(inserts.Context, "hold", func(context.Context, jobs.Job) error { t.Error("the api role ran a job"); return nil }); err != nil {
		t.Fatal(err)
	}
	enqueueJobs(t, inserts.Jobs, "acme", 1, jobs.Job{Kind: "hold"})
	before := got.len()
	enqueueJobs(t, inserts.Jobs, "acme", 1, jobs.Job{Kind: "work"})
	eventually(t, time.Minute, "the job of the api role run by a worker", func() bool { return got.len() > before })
	if ok, err := inserts.Jobs.Leader(t.Context()); err != nil || ok {
		t.Errorf("Leader() on the api role = %t, %v; want false", ok, err)
	}
	time.Sleep(5 * time.Second) // long enough for a client there to have fetched the other job
}

// TestJobsQueueStopKeepsWorkOnDSN restarts the provider in place under load, twice: every
// job completes, and no attempt is spent on the restart.
func TestJobsQueueStopKeepsWorkOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, map[string]any{"workers": int64(5)})
	var got jobInbox
	register := func() *conformance.Consumer {
		c := s.env.Consumer(t, jobsCaller, jobKinds("work")...)
		if err := c.Jobs.Handle(c.Context, "work", func(ctx context.Context, j jobs.Job) error {
			got.add(j.ID)
			select {
			case <-time.After(200 * time.Millisecond):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}); err != nil {
			t.Fatal(err)
		}
		return c
	}
	ids := enqueueJobs(t, register().Jobs, "acme", 100, jobs.Job{Kind: "work", MaxAttempts: 1})
	for _, after := range []int{10, 40} {
		eventually(t, 30*time.Second, "jobs in flight", func() bool { return got.len() >= after })
		begun := time.Now()
		s.unload(s.env.Provider)
		if took := time.Since(begun); took > 5*time.Second {
			t.Errorf("the unload took %s", took)
		}
		if n := s.count(jobsTable + " WHERE state = 'running'"); n != 0 {
			t.Errorf("the provider left %d jobs running", n)
		}
		s.env.Mounts(t, s.launcher, jobsqueue.Plugin, map[string]any{"workers": int64(5)})
		register()
	}
	eventually(t, time.Minute, "every job final", func() bool { return s.count(jobsTable+" WHERE finalized_at IS NOT NULL") == len(ids) })
	s.same("how they ended, and at which attempt", s.column("SELECT DISTINCT state || ' ' || attempt FROM "+jobsTable), "completed 1")
	if snoozed := s.count(jobsTable + " WHERE metadata ? 'snoozes'"); snoozed == 0 {
		t.Error("no job was in flight at a restart")
	}
}

// TestJobsQueueCancelsWithTheCommitOnDSN: a process that works no jobs cancels one that a
// worker runs, in a transaction, and the job starts no other attempt after the commit: neither
// where the worker stops inside the transaction and comes back, nor where the attempt ends just
// after the commit. No worker has to run for the first, whose key is free at once.
func TestJobsQueueCancelsWithTheCommitOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, nil)
	_, edge := s.replica(t, map[string]any{"role": "edge"})
	from := edge.Consumer(t, jobsCaller, jobKinds("work")...)
	var got jobInbox
	started := make(chan string, 8)
	register := func() {
		c := s.env.Consumer(t, jobsCaller, jobKinds("work")...)
		if err := c.Jobs.Handle(c.Context, "work", func(ctx context.Context, j jobs.Job) error {
			got.add(j.ID)
			if started <- j.ID; string(j.Payload) != "old" {
				return nil
			}
			<-ctx.Done()
			return ctx.Err()
		}); err != nil {
			t.Fatal(err)
		}
	}
	register()
	ctx, state := tenantsfake.As(t.Context(), "acme"), "SELECT state || ' ' || (metadata ? 'cancel_attempted_at') FROM "+jobsTable+" WHERE id = $1::text::bigint"
	cancel := func(id string, inside func()) {
		t.Helper()
		if err := from.InTx(ctx, func(tx sql.Tx) error {
			err := from.Jobs.CancelTx(tx, id)
			inside()
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	old := enqueueJobs(t, from.Jobs, "acme", 1, jobs.Job{Kind: "work", Unique: "k", Payload: []byte("old")})[0]
	<-started
	cancel(old, func() { s.unload(s.env.Provider) })
	s.same("the job that waited again at the commit", s.column(state, old), "cancelled true")
	next := enqueueJobs(t, from.Jobs, "acme", 1, jobs.Job{Kind: "work", Unique: "k", Payload: []byte("new")})[0]
	s.env.Mounts(t, s.launcher, jobsqueue.Plugin, nil)
	register()
	eventually(t, 15*time.Second, "the job enqueued under the key after the commit", func() bool { return s.count(jobsTable+" WHERE state = 'completed' AND id = "+next) == 1 })

	old = enqueueJobs(t, from.Jobs, "acme", 1, jobs.Job{Kind: "work", Payload: []byte("old")})[0]
	for id := ""; id != old; {
		id = <-started
	}
	cancel(old, func() {})
	if now := s.column(state, old); !slices.Equal(now, []string{"running true"}) && !slices.Equal(now, []string{"cancelled true"}) {
		t.Errorf("the job that ran at the commit is %q, want one that starts no other attempt", now)
	}
	eventually(t, 15*time.Second, "its end", func() bool { return slices.Equal(s.column(state, old), []string{"cancelled true"}) })
	time.Sleep(2 * time.Second)
	got.mu.Lock()
	defer got.mu.Unlock()
	if len(got.runs) != 3 || slices.ContainsFunc(slices.Collect(maps.Values(got.runs)), func(n int) bool { return n != 1 }) {
		t.Errorf("the attempts by job are %v, want one of each of three", got.runs)
	}
}

// TestJobsQueueTakesNoCommandOfAReaderOnDSN: any login of the database may write to any channel, so what comes
// on one makes the queue look for jobs and nothing else. While the reader login of the dashboards sends each
// command that River has for one, a job that runs goes on to its end, another one starts, and the leader stays
// (ADR-064, the reader login).
func TestJobsQueueTakesNoCommandOfAReaderOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, nil)
	c := s.env.Consumer(t, jobsCaller, jobKinds("work")...)
	started, release := make(chan string, 2), make(chan struct{})
	if err := c.Jobs.Handle(c.Context, "work", func(ctx context.Context, j jobs.Job) error {
		started <- j.ID
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(s.dsn(t, driver.PrincipalReaderLogin))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := pgx.ConnectConfig(t.Context(), cfg.ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(context.Background())
	command := func() {
		for _, q := range []string{
			`SELECT pg_notify('jobs_queue.river_control', json_build_object('action', 'cancel', 'job_id', i, 'queue', 'stable_reconcile')::text) FROM generate_series(1, 50) i`,
			`SELECT pg_notify('jobs_queue.river_control', '{"action": "pause", "queue": "*"}')`,
			`SELECT pg_notify('jobs_queue.river_leadership', '{"action": "request_resign"}')`,
			`SELECT pg_notify('jobs_queue.river_insert', json_build_object('action', 'pause', 'job_id', i, 'queue', 'stable_reconcile')::text) FROM generate_series(1, 50) i`,
		} {
			if _, err := reader.Exec(t.Context(), q); err != nil {
				t.Fatal(err)
			}
		}
	}
	eventually(t, 30*time.Second, "a leader", func() bool { ok, err := c.Jobs.Leader(t.Context()); return err == nil && ok })
	const leader = "SELECT leader_id || ' ' || elected_at FROM jobs_queue.river_leader"
	leads := s.column(leader)
	first := enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: "work", MaxAttempts: 5})[0]
	<-started
	command()
	time.Sleep(time.Second) // a command is obeyed at once
	next := enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: "work"})[0]
	for deadline, now := time.After(10*time.Second), ""; now != next; {
		command()
		select {
		case now = <-started:
		case <-time.After(time.Second):
		case <-deadline:
			t.Fatal("no job starts while the reader pauses the queues")
		}
	}
	close(release)
	eventually(t, 10*time.Second, "both jobs final", func() bool { return s.count(jobsTable+" WHERE finalized_at IS NOT NULL") == 2 })
	s.same("the job that ran as the reader cancelled it", s.column("SELECT state || ' ' || attempt FROM "+jobsTable+" WHERE id = $1::text::bigint", first), "completed 1")
	s.same("the leader", s.column(leader), leads...)
}

// TestJobsQueueCancelsInOneOrderOnDSN: two transactions that cancel the same running jobs, each
// in the reverse order of the other, both commit. Another session holds the job in the middle
// until both commits wait, so each would have a job that the other needs next.
func TestJobsQueueCancelsInOneOrderOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, nil)
	c := s.env.Consumer(t, jobsCaller, jobKinds("work")...)
	started, release := make(chan struct{}, 3), make(chan struct{})
	defer close(release)
	if err := c.Jobs.Handle(c.Context, "work", func(context.Context, jobs.Job) error { started <- struct{}{}; <-release; return nil }); err != nil {
		t.Fatal(err)
	}
	ids := enqueueJobs(t, c.Jobs, "acme", 3, jobs.Job{Kind: "work"})
	for range ids {
		<-started
	}
	called, locked, ends := make(chan struct{}, 2), make(chan struct{}), make(chan error, 2)
	back := slices.Clone(ids)
	slices.Reverse(back)
	for _, order := range [][]string{ids, back} {
		go func() {
			ends <- c.InTx(tenantsfake.As(t.Context(), "acme"), func(tx sql.Tx) (err error) {
				for _, id := range order {
					err = errors.Join(err, c.Jobs.CancelTx(tx, id))
				}
				called <- struct{}{}
				<-locked
				return err
			})
		}()
	}
	<-called
	<-called
	if err := pgx.BeginFunc(t.Context(), s.admin, func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), "SELECT FROM "+jobsTable+" WHERE id = $1::text::bigint FOR UPDATE", ids[1])
		close(locked)
		if err == nil {
			s.until("two commits that wait", func() bool {
				return s.count(`pg_locks w WHERE NOT granted AND EXISTS (SELECT FROM pg_locks r JOIN pg_database d ON d.oid = r.database
					WHERE r.pid = w.pid AND d.datname = current_database() AND r.relation = 'jobs_queue.river_job'::regclass)`) == 2
			})
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for range ids[1:] {
		if err := <-ends; err != nil {
			t.Errorf("a transaction that cancels three jobs = %v", err)
		}
	}
	if n := s.count(jobsTable + " WHERE kind LIKE '%work' AND metadata ? 'cancel_attempted_at'"); n != 3 {
		t.Errorf("%d of 3 jobs are cancelled", n)
	}
}

// TestJobsQueueUniqueUnderLoadOnDSN: transactions that enqueue one key and overlap all the
// time neither hold the job back nor wait for each other.
func TestJobsQueueUniqueUnderLoadOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, nil)
	c := s.env.Consumer(t, jobsCaller, jobKinds("work")...)
	runs := make(chan struct{}, 1<<16)
	if err := c.Jobs.Handle(c.Context, "work", func(context.Context, jobs.Job) error { runs <- struct{}{}; return nil }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var writers sync.WaitGroup
	defer writers.Wait()
	for i := range 4 {
		writers.Go(func() {
			time.Sleep(time.Duration(i) * 5 * time.Millisecond)
			for ctx.Err() == nil {
				if err := c.InTx(tenantsfake.As(t.Context(), "acme"), func(tx sql.Tx) error {
					_, err := c.Jobs.EnqueueTx(tx, jobs.Job{Kind: "work", Unique: "one"})
					time.Sleep(20 * time.Millisecond) // the rest of the transaction
					return err
				}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	for n := range 5 { // a look for jobs that meets the lock of an insert waits a second for the next
		select {
		case <-runs:
		case <-ctx.Done():
			t.Fatalf("the job ran %d times in 8 s, want 5 at least", n)
		}
	}
	if n := s.count(jobsTable + " WHERE finalized_at IS NULL"); n > 1 {
		t.Errorf("%d jobs hold one key", n)
	}
}

// TestJobsQueueUnloadsInAnOutageOnDSN: the result of a job that cannot be written holds the
// unload up for less than the drain deadline, and the job runs again.
func TestJobsQueueUnloadsInAnOutageOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, nil)
	s.unloadInAnOutage(t, nil)
}

// TestJobsQueueUnloadsAsItsClientStartsOnDSN: the same of a client that has not started every
// queue. They start one after the other, each with a write, and the first run jobs by then. On a slow
// disk an outage comes between two of them. Here the write after that of the queue of the job waits
// for a lock of the test, and fails. The trigger is of the owner, since no role of a plugin takes such a lock.
func TestJobsQueueUnloadsAsItsClientStartsOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, nil)
	s.unload(s.env.Provider)
	// River takes the queues that it starts in any order. A start that comes to that of the job last
	// fails, and the next one has another order.
	s.exec("DELETE FROM jobs_queue.river_queue")
	s.exec(`CREATE FUNCTION jobs_queue.hold_the_start() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $$ BEGIN
		IF NEW.name <> 'stable_reconcile' AND EXISTS (SELECT FROM jobs_queue.river_queue WHERE name = 'stable_reconcile') THEN
			PERFORM pg_advisory_xact_lock(1);
			RAISE 'an outage';
		ELSIF NEW.name = 'stable_reconcile' AND (SELECT count(*) FROM jobs_queue.river_queue) = 16 THEN
			DELETE FROM jobs_queue.river_queue;
			RETURN NULL;
		END IF;
		RETURN NEW; END $$`)
	s.exec("CREATE TRIGGER hold_the_start BEFORE INSERT ON jobs_queue.river_queue FOR EACH ROW EXECUTE FUNCTION jobs_queue.hold_the_start()")
	lock, err := s.admin.Begin(t.Context())
	if err == nil {
		_, err = lock.Exec(t.Context(), "SELECT pg_advisory_xact_lock(1)")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback(context.Background()) }() // where the case ends early
	s.env.Mounts(t, s.launcher, jobsqueue.Plugin, nil)
	s.unloadInAnOutage(t, lock)
}

// unloadInAnOutage takes the database from the provider while it runs a job, whose result it cannot
// write then, and unloads it. The client is still starting where lock holds it up.
func (s *jobsSite) unloadInAnOutage(t *testing.T, lock pgx.Tx) {
	t.Helper()
	c := s.env.Consumer(t, jobsCaller, jobKinds("work")...)
	started, finish := make(chan struct{}, 1), make(chan struct{})
	if err := c.Jobs.Handle(c.Context, "work", func(context.Context, jobs.Job) error { started <- struct{}{}; <-finish; return nil }); err != nil {
		t.Fatal(err)
	}
	enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: "work"})
	<-started
	login, _ := s.db.BootstrapRole(driver.PrincipalRuntimeLogin)
	role, sessions := pgx.Identifier{login}.Sanitize(), "pg_stat_activity WHERE usename = '"+login+"'"
	if lock != nil {
		s.until("a start that waits", func() bool { return s.count(sessions+" AND wait_event = 'advisory'") == 1 })
	}
	s.exec("ALTER ROLE " + role + " NOLOGIN")
	defer s.exec("ALTER ROLE " + role + " LOGIN")
	s.exec("SELECT pg_terminate_backend(pid) FROM " + sessions + " AND wait_event IS DISTINCT FROM 'advisory'")
	close(finish)
	time.Sleep(1500 * time.Millisecond) // two tries to write the result have failed
	if lock != nil {
		if err := lock.Rollback(t.Context()); err != nil {
			t.Fatal(err)
		}
		s.exec("SELECT pg_terminate_backend(pid) FROM " + sessions) // the next try is a second away
	}
	if err := errors.Join(s.env.Provider.Dispose(t.Context()), s.env.Provider.Await(t.Context())); err != nil {
		t.Errorf("the unload: %v", err)
	}
	if st, err := s.env.Provider.State(t.Context()); err != nil || st != kernel.Disposed {
		t.Errorf("the provider is %s, %v; want DISPOSED", st, err)
	}
}

// TestJobsQueueIdleKindOnDSN: a plugin runs in the tree of one tenant and is disabled in that of
// another, whose jobs the process takes too, since they are of one kind. It offers such a job
// to the other processes, withholds it when none takes it, and runs it soon once it can.
func TestJobsQueueIdleKindOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, nil)
	c := s.env.Consumer(t, jobsCaller, jobKinds("hold")...)
	ends := func(context.Context, jobs.Job) error { return nil }
	globex, acme := c.Copy(t, "globex"), c.Copy(t, "acme")
	if err := globex.Jobs.Handle(globex.Context, "hold", ends); err != nil {
		t.Fatal(err)
	}
	enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: "hold"})
	for range 2 { // rounds
		eventually(t, 10*time.Second, "the job withheld", func() bool {
			return s.count(jobsTable+" WHERE attempt = 0 AND scheduled_at > now() + interval '1 s'") == 1
		})
		eventually(t, 10*time.Second, "the job on offer", func() bool {
			return s.count(jobsTable+" WHERE attempt = 0 AND state = 'available' AND scheduled_at <= now()") == 1
		})
	}
	if err := acme.Jobs.Handle(acme.Context, "hold", ends); err != nil {
		t.Fatal(err)
	}
	eventually(t, 15*time.Second, "that job run", func() bool { return s.count(jobsTable+" WHERE state = 'completed'") == 1 })
}

// TestJobsQueueIdleJobsHoldNobodyUpOnDSN: many jobs that a process takes and cannot run, at a raised
// priority, are passed over and withheld, and the jobs behind them in the class run on.
func TestJobsQueueIdleJobsHoldNobodyUpOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, nil)
	c := s.env.Consumer(t, jobsCaller, jobKinds("hold", "work")...)
	globex := c.Copy(t, "globex")
	var got jobInbox
	if err := errors.Join(globex.Jobs.Handle(globex.Context, "hold", func(context.Context, jobs.Job) error { return nil }),
		c.Jobs.Handle(c.Context, "work", func(_ context.Context, j jobs.Job) error { got.add(j.ID); return nil })); err != nil {
		t.Fatal(err)
	}
	enqueueJobs(t, c.Jobs, "acme", 1000, jobs.Job{Kind: "hold", Priority: 3, RunAt: time.Now().Add(time.Hour)})
	s.exec("UPDATE " + jobsTable + " SET scheduled_at = now(), state = 'available'")
	eventually(t, time.Minute, "each of them taken once", func() bool { return s.count(jobsTable+" WHERE attempted_at IS NULL") == 0 })
	const n = 50
	var longest time.Duration
	for i := range n {
		began := time.Now()
		enqueueJobs(t, c.Jobs, "globex", 1, jobs.Job{Kind: "work"})
		for got.len() <= i && time.Since(began) < 10*time.Second {
			time.Sleep(5 * time.Millisecond)
		}
		if longest = max(longest, time.Since(began)); got.len() <= i {
			t.Fatalf("the job %d behind them does not run within 10 s", i)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("%d jobs behind them waited for %s at the most", n, longest)
}

// TestJobsQueueOldJobIsNotHeldBackOnDSN: jobs that were written long before they are due
// run as soon as new ones do where one of two processes lacks their handler.
func TestJobsQueueOldJobIsNotHeldBackOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, nil)
	_, other := s.replica(t, nil)
	without, with := s.env.Consumer(t, jobsCaller, jobKinds("work")...), other.Consumer(t, jobsCaller, jobKinds("work")...)
	var got jobInbox
	if err := with.Jobs.Handle(with.Context, "work", func(_ context.Context, j jobs.Job) error { got.add(j.ID); return nil }); err != nil {
		t.Fatal(err)
	}
	enqueueJobs(t, without.Jobs, "acme", 20, jobs.Job{Kind: "work", RunAt: time.Now().Add(time.Hour)})
	time.Sleep(2 * time.Second) // the process with no handler offers nothing now
	s.exec("UPDATE " + jobsTable + " SET created_at = now() - interval '1 hour', scheduled_at = now(), state = 'available'")
	eventually(t, 15*time.Second, "every job run", func() bool { return got.len() == 20 })
}

// TestJobsQueueWorksOffABacklogOnDSN: a class works more than the 100 jobs a second of the
// load of ADR-064 decision 40, or what waits after a pause never becomes less. With ten
// workers and a look for jobs every 100 ms, 600 jobs take 5.9 s on any host. No other case
// runs beside it, since it measures a time.
func TestJobsQueueWorksOffABacklogOnDSN(t *testing.T) {
	const backlog = 600
	s := newJobsSite(t, nil)
	c := s.env.Consumer(t, jobsCaller, jobKinds("work")...)
	var got jobInbox
	var first sync.Once
	var began time.Time
	if err := c.Jobs.Handle(c.Context, "work", func(_ context.Context, j jobs.Job) error {
		first.Do(func() { began = time.Now() })
		got.add(j.ID)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	enqueueJobs(t, c.Jobs, "acme", backlog, jobs.Job{Kind: "work", RunAt: time.Now().Add(time.Hour)})
	s.exec("UPDATE " + jobsTable + " SET scheduled_at = now(), state = 'available'")
	eventually(t, 30*time.Second, "every job run", func() bool { return got.len() == backlog })
	took := time.Since(began)
	t.Logf("%d jobs in %s", backlog, took)
	if took > 5*time.Second {
		t.Errorf("%d jobs took %s", backlog, took)
	}
}

// TestJobsQueueRescueOnDSN: the leader gives the jobs of a process that was killed to
// another one, and its attempt counts, so a job with one attempt ends there.
func TestJobsQueueRescueOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, map[string]any{"jobTimeout": "1s", "rescueAfter": "2s"})
	c := s.env.Consumer(t, jobsCaller, jobKinds("idle")...)
	for _, attempts := range []int{1, 3} {
		enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: "idle", MaxAttempts: attempts, RunAt: time.Now().Add(time.Hour)})
	}
	s.exec("UPDATE " + jobsTable + " SET state = 'running', attempt = 1, attempted_at = now() - interval '10 s', attempted_by = '{killed}'")
	eventually(t, 90*time.Second, "the jobs of the killed process taken from it", func() bool {
		return s.count(jobsTable+" WHERE cardinality(errors) = 1") == 2
	})
	s.same("how the jobs went on", s.column("SELECT max_attempts || ' ' || (state = 'discarded') FROM "+jobsTable+" ORDER BY 1"), "1 true", "3 false")
}

// TestJobsQueueGivesBackTheJobsOfAGoneClientOnDSN: with the default rescueAfter of over an
// hour, a job of a process that is gone goes on within two minutes, and the job of one that
// lives stays with it, however long it runs.
func TestJobsQueueGivesBackTheJobsOfAGoneClientOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, nil)
	c := s.env.Consumer(t, jobsCaller, jobKinds("idle", "hold")...)
	var long jobInbox
	begun, end := make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(end) })
	defer finish() // before the unload, which waits for the handler
	if err := c.Jobs.Handle(c.Context, "hold", func(_ context.Context, j jobs.Job) error {
		if long.add(j.ID); long.len() == 1 {
			close(begun)
			<-end
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: "hold"})
	select {
	case <-begun:
	case <-time.After(10 * time.Second):
		t.Fatal("the long job does not begin")
	}
	enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: "idle", RunAt: time.Now().Add(time.Hour)})
	s.exec("UPDATE " + jobsTable + " SET state = 'running', attempt = 1, attempted_at = now(), attempted_by = '{lives,killed}' WHERE state = 'scheduled'")
	eventually(t, 2*time.Minute, "the job of the process that is gone taken from it", func() bool {
		return s.count(jobsTable+" WHERE cardinality(errors) = 1 AND kind LIKE '%idle'") == 1
	})
	s.same("the job of the process that lives", s.column("SELECT state || ' ' || attempt FROM "+jobsTable+" WHERE kind LIKE '%hold'"), "running 1")
	finish()
	eventually(t, 10*time.Second, "its end", func() bool { return s.count(jobsTable+" WHERE state = 'completed'") == 1 })
}

// TestJobsQueueRetentionOnDSN: the cleaner of the library removes a finished job once its
// retention is over, however it ended, and Drained() is true then (ADR-064 decisions 24
// and 29).
func TestJobsQueueRetentionOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, map[string]any{"keepCompleted": "1s", "keepCancelled": "1s", "keepDiscarded": "1s"})
	c := s.env.Consumer(t, jobsCaller, jobKinds("work")...)
	if err := c.Jobs.Handle(c.Context, "work", func(_ context.Context, j jobs.Job) error {
		if string(j.Payload) == "fails" {
			return errParticular
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: "work"})
	enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: "work", Payload: []byte("fails"), MaxAttempts: 1})
	id := enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: "work", RunAt: time.Now().Add(time.Hour)})[0]
	if err := c.Jobs.Cancel(tenantsfake.As(t.Context(), "acme"), id); err != nil {
		t.Fatal(err)
	}
	const states = "SELECT DISTINCT state::text FROM " + jobsTable + " ORDER BY 1"
	eventually(t, 10*time.Second, "three final jobs", func() bool { return slices.Equal(s.column(states), []string{"cancelled", "completed", "discarded"}) })
	if errs := s.column("SELECT errors[1]->>'error' FROM " + jobsTable + " WHERE state = 'discarded'"); !slices.Equal(errs, []string{errParticular.Error()}) {
		t.Errorf("a discarded job keeps the errors %q, want that of its handler", errs)
	}
	if ok, err := s.env.Drained(t.Context()); err != nil || ok {
		t.Errorf("Drained() with final jobs = %t, %v", ok, err)
	}
	eventually(t, 90*time.Second, "drained by the cleaner alone", func() bool { ok, err := s.env.Drained(t.Context()); return ok && err == nil })
}

// TestJobsQueueRetentionKeepsTheRestOnDSN: of the finished jobs the cleaner removes those that
// are past their retention, and never a job that is not finished, however old it is.
func TestJobsQueueRetentionKeepsTheRestOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, map[string]any{"keepCompleted": "1h", "keepCancelled": "1h", "keepDiscarded": "1h"})
	c := s.env.Consumer(t, jobsCaller, jobKinds("work")...)
	ids := enqueueJobs(t, c.Jobs, "acme", 5, jobs.Job{Kind: "work", RunAt: time.Now().Add(time.Hour)})
	s.exec("UPDATE " + jobsTable + " SET created_at = now() - interval '1 day'")
	for i, j := range [][2]string{{"completed", "10 minutes"}, {"completed", "2 hours"}, {"cancelled", "2 hours"}, {"discarded", "2 hours"}} {
		s.exec("UPDATE "+jobsTable+" SET state = $2::text::jobs_queue.river_job_state, finalized_at = now() - $3::text::interval WHERE id = $1::text::bigint", ids[i], j[0], j[1])
	}
	eventually(t, 90*time.Second, "the old finished jobs removed", func() bool { return s.count(jobsTable+" WHERE finalized_at < now() - interval '1 h'") == 0 })
	s.same("what the cleaner left", s.column("SELECT id || ' ' || state FROM "+jobsTable+" ORDER BY id"), ids[0]+" completed", ids[4]+" scheduled")
}

// TestJobsQueueBucketOnDSN: two processes share the token bucket of a tenant and kind, a
// steady rate under the budget is never refused, and a budget of zero starts nothing.
func TestJobsQueueBucketOnDSN(t *testing.T) {
	t.Parallel()
	handle := func(t *testing.T, env *conformance.Env, got *jobInbox) *conformance.Consumer {
		c := env.Consumer(t, jobsCaller, jobKinds("work")...)
		if err := c.Jobs.Handle(c.Context, "work", func(_ context.Context, j jobs.Job) error { got.add(j.ID); return nil }); err != nil {
			t.Fatal(err)
		}
		return c
	}
	t.Run("shared", func(t *testing.T) {
		t.Parallel()
		cfg := map[string]any{"ratePerMinute": int64(12)}
		s := newJobsSite(t, cfg)
		_, other := s.replica(t, cfg)
		var got jobInbox
		c := handle(t, s.env, &got)
		handle(t, other, &got)
		first := time.Now()
		ids := enqueueJobs(t, c.Jobs, "acme", 20, jobs.Job{Kind: "work", MaxAttempts: 1})
		eventually(t, 30*time.Second, "a full bucket spent", func() bool { return got.len() >= 12 })
		time.Sleep(2 * time.Second)
		n, most := got.len(), 12+int(time.Since(first)/(5*time.Second))+1
		if n > most {
			t.Errorf("%d jobs of one tenant started in %s, want at most %d", n, time.Since(first), most)
		}
		enqueueJobs(t, c.Jobs, "umbrella", 1, jobs.Job{Kind: "work"})
		eventually(t, 30*time.Second, "a job of a tenant with a bucket of its own", func() bool { return s.count(jobsTable+" WHERE tenant_id = 'umbrella' AND state = 'completed'") == 1 })
		eventually(t, 90*time.Second, "the jobs over the budget run as the bucket fills", func() bool {
			return s.count(jobsTable+" WHERE tenant_id = 'acme' AND state = 'completed' AND attempt = 1") == len(ids)
		})
		if took := time.Since(first); took < 35*time.Second {
			t.Errorf("20 jobs at 12 a minute took %s, want 40 s less one token", took)
		}
		// A purge of the plugin in one tenant takes the bucket with the jobs.
		buckets := func() []string {
			return s.column("SELECT tenant_id || ' ' || key FROM kv_postgres.entries WHERE scope = $1 ORDER BY 1", jobsqueue.ID)
		}
		s.same("the buckets", buckets(), "acme bucket/conformance__one.work", "umbrella bucket/conformance__one.work")
		if err := s.env.Purge(tenantsfake.As(t.Context(), "acme"), jobsCaller); err != nil {
			t.Fatal(err)
		}
		s.same("the buckets after the purge", buckets(), "umbrella bucket/conformance__one.work")
	})
	t.Run("two at once", func(t *testing.T) {
		t.Parallel()
		cfg := map[string]any{"ratePerMinute": int64(300), "workers": int64(50)}
		s := newJobsSite(t, cfg)
		_, other := s.replica(t, cfg)
		var got jobInbox
		c := handle(t, s.env, &got)
		handle(t, other, &got)
		first := time.Now()
		enqueueJobs(t, c.Jobs, "acme", 500, jobs.Job{Kind: "work"})
		eventually(t, time.Minute, "a full bucket spent", func() bool { return got.len() >= 300 })
		time.Sleep(time.Second)
		n, took := got.len(), time.Since(first)
		if most := 300 + int(took/(200*time.Millisecond)) + 1; n > most {
			t.Errorf("two processes started %d jobs in %s, want at most %d", n, took, most)
		}
		t.Logf("%d jobs in %s", n, took)
	})
	t.Run("steady", func(t *testing.T) {
		t.Parallel()
		s := newJobsSite(t, map[string]any{"ratePerMinute": int64(600)})
		var got jobInbox
		c := handle(t, s.env, &got)
		for range 30 {
			enqueueJobs(t, c.Jobs, "acme", 1, jobs.Job{Kind: "work"})
			time.Sleep(120 * time.Millisecond)
		}
		eventually(t, 10*time.Second, "all run", func() bool { return got.len() == 30 })
		if n := s.count(jobsTable + " WHERE metadata ? 'snoozes'"); n != 0 {
			t.Errorf("the bucket refused %d of 30 jobs at a rate below the budget", n)
		}
	})
	t.Run("paused", func(t *testing.T) {
		t.Parallel()
		s := newJobsSite(t, map[string]any{"ratePerMinute": int64(0)})
		var got jobInbox
		enqueueJobs(t, handle(t, s.env, &got).Jobs, "acme", 1, jobs.Job{Kind: "work"})
		s.until("the job put off", func() bool {
			return s.count(jobsTable+" WHERE state = 'scheduled' AND scheduled_at > now() + interval '30 s' AND attempt = 0") == 1
		})
		if got.len() != 0 {
			t.Error("a bucket of zero started a job")
		}
	})
}

// TestJobsQueueTenantColumnOnDSN: the column, the metadata and the handle of the delivery
// name one tenant, for each of the three ways in which a job is written.
func TestJobsQueueTenantColumnOnDSN(t *testing.T) {
	t.Parallel()
	s := newJobsSite(t, nil)
	c := s.env.Consumer(t, jobsCaller, jobKinds("work")...)
	var mu sync.Mutex
	delivered := map[string]string{}
	if err := c.Jobs.Handle(c.Context, "work", func(ctx context.Context, j jobs.Job) error {
		h, _ := tenants.FromContext(ctx)
		mu.Lock()
		defer mu.Unlock()
		delivered[j.ID] = h.Tenant()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	enqueueJobs(t, c.Jobs, "of-enqueue", 1, jobs.Job{Kind: "work"})
	if err := c.InTx(tenantsfake.As(t.Context(), "of-the-tx"), func(tx sql.Tx) error {
		_, err := c.Jobs.EnqueueTx(tx, jobs.Job{Kind: "work"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.Jobs.Schedule(c.Context, tenantsfake.As(t.Context(), "of-the-schedule"), jobs.Schedule{ID: "s", Kind: "work", Cron: "* * * * *"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, 150*time.Second, "a delivery of each", func() bool { mu.Lock(); defer mu.Unlock(); return len(delivered) >= 3 })
	seen := map[string]bool{}
	for _, row := range s.column("SELECT id || ' ' || tenant_id || ' ' || (metadata->>'aiops_tenant') || ' ' || scope || ' ' || kind || ' ' || queue FROM " + jobsTable) {
		f := strings.Fields(row)
		mu.Lock()
		handle := delivered[f[0]]
		mu.Unlock()
		if f[1] != handle || f[2] != handle || f[3] != jobsCaller || f[4] != "conformance__one.work" || f[5] != "stable_reconcile" {
			t.Errorf("the row %q was delivered under the handle %q", row, handle)
		}
		seen[handle] = true
	}
	if want := []string{"of-enqueue", "of-the-schedule", "of-the-tx"}; !slices.Equal(slices.Sorted(maps.Keys(seen)), want) {
		t.Errorf("jobs of the tenants %v, want %v", slices.Sorted(maps.Keys(seen)), want)
	}
}

// TestStatefulTxOnDSN writes a row, a job and an entry of kv in one transaction, in every
// order: all three are there after a commit and none after a rollback (ADR-064 decision
// 25).
func TestStatefulTxOnDSN(t *testing.T) {
	t.Parallel()
	const id = "aiops-test/stateful"
	entries, err := (sd.Spec{Schema: &sd.Schema{Version: 1, Catalog: entryCatalog, Migrations: []sd.Migration{{Version: 1, Kind: sd.MigrationExpand, SQL: tenantEntries}}},
		KV: true, JobKinds: jobKinds("work")}).Entries()
	if err != nil {
		t.Fatal(err)
	}
	info := launch.ModuleInfo{ID: id, Scope: id, Inject: []string{"jobs", "kv", "sql"},
		Durable: launch.Durable{Entries: entries, Catalog: entryCatalog, Migrations: migrationFile(tenantEntries)}}
	s := newJobsSite(t, nil, info)
	var db sql.DB
	var store kv.KV
	var view jobs.Jobs
	s.mount(kernel.Define(kernel.Plugin{ID: id, Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(kv.Key), kernel.Need(jobs.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			db, store, view = sql.Key.Of(c), kv.Key.Of(c), jobs.Key.Of(c)
			return nil
		}}), nil, info)
	tables := []string{derived(t, id) + ".entries", jobsTable, "kv_postgres.entries"}
	counts := func() (out [3]int) {
		for i, table := range tables {
			out[i] = s.count(table)
		}
		return out
	}
	want := counts()
	for n, order := range [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		for _, commit := range []bool{false, true} {
			ctx := tenantsfake.As(t.Context(), "acme")
			err := db.InTx(ctx, func(tx sql.Tx) error {
				writes := []func() error{
					func() error {
						_, err := sql.Exec(ctx, tx, putEntry, pgEntry{ID: fmt.Sprint(n), Name: "n"})
						return err
					},
					func() error { _, err := view.EnqueueTx(tx, jobs.Job{Kind: "work"}); return err },
					func() error { return store.SetTx(tx, fmt.Sprint(n), []byte("v"), 0) },
				}
				for _, i := range order {
					if err := writes[i](); err != nil {
						return err
					}
				}
				if !commit {
					return errParticular
				}
				return nil
			})
			if commit {
				for i := range want {
					want[i]++
				}
			}
			if commit != (err == nil) || !commit && !errors.Is(err, errParticular) {
				t.Errorf("order %v, commit %t: %v", order, commit, err)
			}
			if got := counts(); got != want {
				t.Fatalf("order %v, commit %t: rows, jobs and entries are %v, want %v", order, commit, got, want)
			}
		}
	}
}

// TestJobsQueueRunsAConsumerOnDSN is the consumer that proves the definition (ADR-064
// decision 6): the row of the test distribution enqueues a job of its kind and handles it,
// and its handler writes to kv under the tenant of the job.
func TestJobsQueueRunsAConsumerOnDSN(t *testing.T) {
	t.Parallel()
	needDSN(t)
	info := moduleOf(t, jobsprobe.Plugin)
	s := newJobsSite(t, nil, info)
	s.mount(jobsprobe.Plugin, nil, info)
	s.until("the entry that the handler writes", func() bool {
		return slices.Equal(s.column("SELECT tenant_id || ' ' || scope || ' ' || key FROM kv_postgres.entries WHERE convert_from(value, 'UTF8') IN (SELECT id::text FROM "+jobsTable+")"),
			[]string{"default " + jobsprobe.ID + " " + jobsprobe.Ran})
	})
}

func migrationFile(ddl string) fstest.MapFS {
	return fstest.MapFS{"0001_expand_init.sql": {Data: []byte(ddl)}}
}
