// SPDX-License-Identifier: Apache-2.0

package onetx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/plugins/clock"
	"github.com/mutex-solutions/aiops-platform/plugins/durable"
	eventsoutbox "github.com/mutex-solutions/aiops-platform/plugins/events-outbox"
	jobsqueue "github.com/mutex-solutions/aiops-platform/plugins/jobs-queue"
	kvpostgres "github.com/mutex-solutions/aiops-platform/plugins/kv-postgres"
	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	sqlpostgres "github.com/mutex-solutions/aiops-platform/plugins/sql-postgres"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

const (
	callerID, callerSchema = "aiops-test/caller", "aiops_test__caller"
	auditID, auditSchema   = "aiops-test/audit", "aiops_test__audit"

	// poolConns is the pool of the caller's transactions (s0-spike-criteria.md section 4).
	poolConns = 8
	// jobWorkers lets one process work the jobs of the frozen rate: the client fetches at
	// most ten times a second, and as many jobs as it has free workers.
	jobWorkers = 200
)

// tenantNames are the two scopes of the workload.
var tenantNames = [2]string{"acme", "globex"}

func tenantOf(id string) string { t, _, _ := strings.Cut(id, "."); return t }

type (
	stateRow struct {
		ID   string `sql:"id"`
		Name string `sql:"name"`
	}
	stateKey struct {
		ID string `sql:"id"`
	}
)

var (
	putState = sql.Insert[stateRow, stateRow]("put_state", "state")
	getState = sql.Get[stateKey, stateRow]("get_state", "state", []string{"id"})
)

func schemaOf(ddl string, catalog sql.Catalog) *sd.Schema {
	return &sd.Schema{Version: 1, Catalog: catalog, Migrations: []sd.Migration{{Version: 1, Kind: sd.MigrationExpand, SQL: ddl}}}
}

// site is one fresh database with the real providers of sql, kv, jobs and events and the
// durable leader on it, a caller, and a participant of sqlDriver that stands for audit.
//
// In the protected arm every participant enters its role and gives the caller's back, as on
// a site. In the cost-control arm (s0-spike-criteria.md:258-262) the caller's role may make
// all five writes itself, and no participant switches the role; the providers, the
// statements and the data are the same.
type site struct {
	testing.TB
	control bool
	db      *sqlfake.Bundle
	root    *kernel.Root

	mu       sync.Mutex
	mounting launch.ModuleInfo
	modules  map[kernel.Entry]launch.ModuleInfo

	flights sync.Map // sql.Tx -> *flight, the open transactions of the caller

	view  sql.DB
	kv    kv.KV
	jobs  jobs.Jobs
	ev    events.Events
	audit driver.Driver
}

// flight is one open transaction of the caller.
type flight struct {
	ctx      context.Context
	switched time.Duration // the entry of the jobs role and its restoration
	timed    bool
}

// participant is the sqlDriver of one participant, with the clock of the measurement in it.
type participant struct {
	driver.Driver
	s    *site
	jobs bool
}

func (p participant) As(tx sql.Tx, fn func(context.Context) error) error {
	v, ok := p.s.flights.Load(tx)
	if !ok { // a transaction of the relay, which is not measured and is the same in both arms
		return p.Driver.As(tx, fn)
	}
	f := v.(*flight)
	if p.s.control {
		return fn(f.ctx)
	}
	var entered, left time.Time
	begun := time.Now()
	err := p.Driver.As(tx, func(ctx context.Context) error {
		entered = time.Now()
		defer func() { left = time.Now() }()
		return fn(ctx)
	})
	if p.jobs && err == nil {
		f.switched, f.timed = entered.Sub(begun)+time.Since(left), true
	}
	return err
}

func moduleOf(t testing.TB, p kernel.Plugin) launch.ModuleInfo {
	t.Helper()
	d, err := plugin.DurableModule(p)
	if err != nil {
		t.Fatal(err)
	}
	info := launch.ModuleInfo{ID: p.ID, Scope: p.ID, Durable: d}
	for _, k := range p.Provides {
		info.Provides = append(info.Provides, k.Name())
	}
	for _, d := range p.Inject {
		info.Inject = append(info.Inject, d.Key().Name())
	}
	return info
}

// newSite makes the site of one repetition of one arm. The database goes with the test.
func newSite(t testing.TB, control bool) *site {
	t.Helper()
	s := &site{TB: t, control: control, db: sqlfake.New(t), root: kerneltest.New(t), modules: map[kernel.Entry]launch.ModuleInfo{}}

	worked := func(context.Context, jobs.Job) error { return nil }
	caller := plugin.Define(plugin.Spec[struct{}]{ID: callerID,
		Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(kv.Key), kernel.Need(jobs.Key), kernel.Need(events.Key)},
		Durable: sd.Spec{KV: true, JobKinds: []sd.JobKind{{Name: "work", Class: sd.QueueReconcile}},
			Schema: schemaOf("CREATE TABLE state (tenant_id text NOT NULL, id text NOT NULL, name text NOT NULL, PRIMARY KEY (tenant_id, id));",
				sql.Catalog{Operations: []sql.OperationDecl{putState, getState}})},
		Apply: func(c *kernel.Context, _ *struct{}) error {
			s.view, s.kv, s.jobs, s.ev = sql.Key.Of(c), kv.Key.Of(c), jobs.Key.Of(c), events.Key.Of(c)
			return s.jobs.Handle(c, "work", worked)
		}})
	audit := plugin.Define(plugin.Spec[struct{}]{ID: auditID, Inject: []kernel.Dep{kernel.Need(driver.DriverKey)},
		Durable: sd.Spec{Schema: schemaOf("CREATE TABLE entries (tenant_id text NOT NULL, id text NOT NULL, PRIMARY KEY (tenant_id, id));", sql.Catalog{})},
		Apply:   func(c *kernel.Context, _ *struct{}) error { s.audit = driver.DriverKey.Of(c); return nil }})
	providers := []kernel.Plugin{kvpostgres.Plugin, jobsqueue.Plugin, eventsoutbox.Plugin, audit}
	// The sweeps have nothing to do in a run, and the outbox keeps its events for the count.
	configs := map[string]map[string]any{
		kvpostgres.Plugin.ID: {"sweepEvery": "24h"}, jobsqueue.Plugin.ID: {"workers": int64(jobWorkers)}, eventsoutbox.Plugin.ID: {"retain": "24h"}}

	launcher, launchPlugin := launchfake.New()
	launcher.TableFn = func(e kernel.Entry, _ string) (launch.ModuleInfo, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		// A provider asks before the Apply of the module runs. Modules are mounted one at a
		// time, so an unknown entry is the one being mounted.
		if _, ok := s.modules[e]; !ok && s.mounting.ID != "" {
			s.modules[e] = s.mounting
		}
		info, ok := s.modules[e]
		return info, ok
	}
	launcher.AvailabilityRecheckFn = func(k kernel.AnyKey) error { return s.root.Notify(t.Context(), k) }
	comp, compPlugin := compositionfake.New()
	_, tenantsPlugin := tenantsfake.New()
	kerneltest.Mount(s.root, launchPlugin, compPlugin, tenantsPlugin, clock.Plugin)

	// The durable leader expands a row before its provider mounts, so a row of its own entry
	// names each module.
	var infos []launch.ModuleInfo
	var rows []composition.Row
	mounted := map[string]launch.MountedModule{}
	for _, p := range append([]kernel.Plugin{caller}, providers...) {
		info := moduleOf(t, p)
		kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/row", Apply: func(c *kernel.Context, _ any) error {
			e, _ := kernel.EntryOf(c)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.modules[e], mounted[info.ID] = info, launch.MountedModule{Entry: e}
			return nil
		}}))
		infos, rows = append(infos, info), append(rows, composition.Row{ID: info.ID, Plugin: info.ID, State: kernel.Pending})
	}
	launcher.ModulesFn = func() []launch.ModuleInfo { return infos }
	launcher.MountedFn = func() map[string]launch.MountedModule { return maps.Clone(mounted) }
	launcher.SchemasFn = func(e kernel.Entry, origin string) (launch.Schema, bool) {
		info, ok := launcher.TableFn(e, origin)
		return launch.Schema{Migrations: info.Durable.Migrations, Migrator: info.Durable.Migrator}, ok
	}
	comp.Mount(composition.ScopeProcess, rows)

	if err := smokeboot.ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	host := s.root.Context()
	s.mount(host, sqlplatform.Plugin, map[string]any{"platformDsn": s.dsn(driver.PrincipalPlatformLogin), "migrationDsn": s.dsn(driver.PrincipalMigrationLogin),
		"roleAdminDsn": s.dsn(driver.PrincipalRoleAdmin), "rolePrefix": s.db.RolePrefix})
	s.mount(host, sqlpostgres.Plugin, map[string]any{"dsn": s.dsn(driver.PrincipalRuntimeLogin), "rolePrefix": s.db.RolePrefix})
	s.mount(host, durable.NewWithMemory(durable.NewMemory()), map[string]any{"rolePrefix": s.db.RolePrefix})
	for _, p := range providers {
		// Each participant sees sqlDriver in a realm of its own, where the one of sql-postgres
		// for the same module is served with the clock of the measurement in it.
		var real driver.Driver
		stands := p
		stands.Provides, stands.Inject = nil, []kernel.Dep{kernel.Need(driver.DriverKey)}
		s.mountAs(host, kernel.Define(kernel.Plugin{ID: "aiops-test/driver", Inject: stands.Inject,
			Apply: func(c *kernel.Context, _ any) error { real = driver.DriverKey.Of(c); return nil }}), nil, moduleOf(t, p))
		realm := host.Isolate(driver.DriverKey)
		s.mountAs(realm, kernel.Define(kernel.Plugin{ID: "aiops-test/clocked-driver", Provides: []kernel.AnyKey{driver.DriverKey},
			Apply: func(c *kernel.Context, _ any) error {
				return driver.DriverKey.Provide(c, driver.Driver(participant{Driver: real, s: s, jobs: p.ID == jobsqueue.Plugin.ID}))
			}}), nil, moduleOf(t, p))
		s.mount(realm, p, configs[p.ID])
	}
	s.mount(host, caller, nil)
	if control {
		s.grantAll()
	}
	return s
}

// dsn is the DSN of a principal of the site, on a pool of poolConns.
func (s *site) dsn(principal string) string {
	s.Helper()
	dsn, err := smokeboot.BootstrapDSN(s.db.DSN, s.db.RolePrefix, principal)
	if err != nil {
		s.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		s.Fatal("the DSN of the server is not a URL")
	}
	q := u.Query()
	q.Set("pool_max_conns", strconv.Itoa(poolConns))
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *site) mount(c *kernel.Context, p kernel.Plugin, cfg map[string]any) {
	s.Helper()
	s.mountAs(c, p, cfg, moduleOf(s, p))
}

func (s *site) mountAs(c *kernel.Context, p kernel.Plugin, cfg map[string]any, info launch.ModuleInfo) {
	s.Helper()
	s.mu.Lock()
	s.mounting = info
	s.mu.Unlock()
	f := c.Plugin(p, cfg)
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		st, err := f.State(s.Context())
		switch {
		case err != nil || st == kernel.Failed || time.Now().After(deadline):
			s.Fatalf("%s: %s, %v", p.ID, st, errors.Join(err, s.Context().Err()))
		case st == kernel.Active:
			return
		}
	}
}

// grantAll makes the caller's role the cost-control role: it may make the writes of every
// participant, under the same forced policies. kv-postgres names its table with no schema,
// so the table moves to where the caller's statements look.
func (s *site) grantAll() {
	s.Helper()
	role, err := s.db.Role(driver.RoleKindPlugin, callerSchema)
	if err != nil {
		s.Fatal(err)
	}
	const own = "tenant_id = current_setting('" + driver.TenantSetting + "')"
	stmts := "ALTER TABLE kv_postgres.entries SET SCHEMA " + callerSchema + ";"
	for _, table := range []string{callerSchema + ".entries", auditSchema + ".entries"} {
		stmts += fmt.Sprintf("GRANT SELECT, INSERT, UPDATE ON %s TO %s; CREATE POLICY cost_control ON %[1]s TO %[2]s USING (%s) WITH CHECK (%[3]s);", table, role, own)
	}
	for _, schema := range []string{auditSchema, "jobs_queue", events.OutboxName} {
		stmts += fmt.Sprintf("GRANT USAGE ON SCHEMA %s TO %s;", schema, role)
	}
	stmts += fmt.Sprintf(`GRANT SELECT, INSERT, UPDATE ON jobs_queue.river_job TO %[1]s; GRANT USAGE ON ALL SEQUENCES IN SCHEMA jobs_queue TO %[1]s;
		GRANT EXECUTE ON FUNCTION %[2]s.emit(text, text, bytea) TO %[1]s;`, role, events.OutboxName)
	if err := smokeboot.Exec(s.Context(), s.db, stmts); err != nil {
		s.Fatal(err)
	}
}

// write is the transaction of the measurement: a state change, its job, its event, its kv
// entry and the row of the stand-in for audit, each naming id.
func (s *site) write(ctx context.Context, id string) (f flight, err error) {
	f.ctx = tenantsfake.As(ctx, tenantOf(id))
	err = s.view.InTx(f.ctx, func(tx sql.Tx) error {
		s.flights.Store(tx, &f)
		defer s.flights.Delete(tx)
		if _, err := sql.Exec(f.ctx, tx, putState, stateRow{ID: id, Name: "changed"}); err != nil {
			return err
		}
		if _, err := s.jobs.EnqueueTx(tx, jobs.Job{Kind: "work", Payload: []byte(id)}); err != nil {
			return err
		}
		if err := s.ev.EmitTx(tx, events.Event{Topic: "changed", Payload: []byte(id)}); err != nil {
			return err
		}
		if err := s.kv.SetTx(tx, id, []byte(id), 0); err != nil {
			return err
		}
		return s.audit.As(tx, func(ctx context.Context) error {
			_, err := s.audit.Pgx(tx).Exec(ctx, "INSERT INTO "+auditSchema+".entries VALUES ($1, $2)", tenantOf(id), id)
			return err
		})
	})
	return f, err
}

// ledger is what the database holds of the transactions of a run, set beside the ids whose
// commit was acknowledged.
type ledger struct {
	Whole      int `json:"whole"`                 // ids with all five rows, once each
	Partial    int `json:"partial_commits"`       // ids with some of them
	Crossed    int `json:"cross_scope_writes"`    // ids with a row of another tenant
	Lost       int `json:"committed_ids_missing"` // acknowledged, and not there
	Unreported int `json:"whole_unacknowledged"`  // there, and the caller got an error
	Unworked   int `json:"jobs_not_completed"`
}

// reconcile reads the ledger once every job of the caller has completed, or limit has gone.
func (s *site) reconcile(ctx context.Context, committed []string, limit time.Duration) (l ledger, waited time.Duration, err error) {
	begun := time.Now()
	const jobsOf = "jobs_queue.river_job WHERE kind = '" + callerSchema + ".work'"
	for {
		open, err := smokeboot.Column(ctx, s.db, "SELECT count(*)::text FROM "+jobsOf+" AND state <> 'completed'")
		if err != nil {
			return l, 0, err
		}
		if waited = time.Since(begun); open[0] == "0" || waited > limit {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	kvTable := "kv_postgres.entries"
	if s.control {
		kvTable = callerSchema + ".entries"
	}
	out, err := smokeboot.Column(ctx, s.db, `WITH w AS (
			SELECT 1 AS n, id, tenant_id FROM `+callerSchema+`.state
			UNION ALL SELECT 10, convert_from(decode(args->>'payload', 'base64'), 'UTF8'), tenant_id FROM `+jobsOf+`
			UNION ALL SELECT 100, convert_from(payload, 'UTF8'), tenant_id FROM events_outbox.outbox
			UNION ALL SELECT 1000, key, tenant_id FROM `+kvTable+`
			UNION ALL SELECT 10000, id, tenant_id FROM `+auditSchema+`.entries),
		g AS (SELECT id, sum(n) AS n, bool_or(tenant_id <> split_part(id, '.', 1)) AS crossed FROM w GROUP BY id)
		SELECT json_build_object('whole', count(*) FILTER (WHERE n = 11111), 'partial_commits', count(*) FILTER (WHERE n <> 11111),
			'cross_scope_writes', count(*) FILTER (WHERE crossed), 'committed_ids_missing', count(*) FILTER (WHERE g.id IS NULL),
			'whole_unacknowledged', count(*) FILTER (WHERE n = 11111 AND c.id IS NULL),
			'jobs_not_completed', (SELECT count(*) FROM `+jobsOf+` AND state <> 'completed'))::text
		FROM g FULL JOIN unnest(string_to_array('`+strings.Join(committed, ",")+`', ',')) AS c(id) ON c.id = g.id`)
	if err != nil {
		return l, waited, err
	}
	return l, waited, json.Unmarshal([]byte(out[0]), &l)
}
