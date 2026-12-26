// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	auditchain "github.com/mutex-solutions/aiops-platform/plugins/audit-chain"
	"github.com/mutex-solutions/aiops-platform/plugins/clock"
	"github.com/mutex-solutions/aiops-platform/plugins/durable"
	eventsoutbox "github.com/mutex-solutions/aiops-platform/plugins/events-outbox"
	jobsqueue "github.com/mutex-solutions/aiops-platform/plugins/jobs-queue"
	kvpostgres "github.com/mutex-solutions/aiops-platform/plugins/kv-postgres"
	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	tenanthandle "github.com/mutex-solutions/aiops-platform/plugins/tenant-handle"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// participants are the providers that join a caller's transaction, in the order in
// which they mount, each with the table that holds the row it writes there.
var participants = []participant{
	{kvpostgres.Plugin, "entries"},
	{jobsqueue.Plugin, "river_job"},
	{eventsoutbox.Plugin, "outbox"},
}

type participant struct {
	plugin kernel.Plugin
	table  string
}

// oneTx is a consumer that writes a state change, a job, an event and a kv entry in one
// transaction, on the real providers.
type oneTx struct {
	*pgSite
	fiber *kernel.Fiber
	ctx   *kernel.Context
	view  sql.DB
	kv    kv.KV
	jobs  jobs.Jobs
	ev    events.Events
	chain audit.Audit // with audit-chain among the providers, and the next as well
	wide  sql.Platform
	rows  map[string]int // the rows of one committed transaction, by table

	providers []*kernel.Fiber
	drained   map[string]launch.DrainedFunc // what each provider registered, by key
	comp      *compositionfake.Reader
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

// never is an interval in which no test seals a chain.
const never = "20000h"

// newOneTx mounts the participants, and audit-chain behind them when sealEvery is given. A
// record then adds the job that seals its chain to those of the transaction.
func newOneTx(t testing.TB, sealEvery ...string) *oneTx {
	t.Helper()
	return newOneTxWith(t, sealEvery, nil)
}

// newOneTxWith is newOneTx with pools of conns connections, if it says so, and with more rows
// behind the participants, each with no config, whose schemas durable makes as theirs. One that
// provides clock is the clock of the site.
func newOneTxWith(t testing.TB, sealEvery, conns []string, more ...kernel.Plugin) *oneTx {
	t.Helper()
	participants, config := slices.Clone(participants), map[string]any{}
	keys := []kernel.Dep{kernel.Need(sql.Key), kernel.Need(kv.Key), kernel.Need(jobs.Key), kernel.Need(events.Key)}
	if len(sealEvery) > 0 {
		participants = append(participants, participant{auditchain.Plugin, "audit_event"})
		config[auditchain.ID] = map[string]any{"sealEvery": sealEvery[0]}
		keys = append(keys, kernel.Need(audit.Key), kernel.Need(sql.PlatformKey))
	}
	o := &oneTx{pgSite: openSite(t), rows: map[string]int{}, drained: map[string]launch.DrainedFunc{}}
	o.launcher.DrainFn = func(k kernel.AnyKey, fn launch.DrainedFunc) error {
		o.drained[k.Name()] = fn
		return nil
	}
	comp, compPlugin := compositionfake.New()
	o.comp = comp
	clocks, isClock := clock.Plugin, func(p kernel.Plugin) bool {
		return slices.ContainsFunc(p.Provides, func(k kernel.AnyKey) bool { return k.Name() == "clock" })
	}
	if i := slices.IndexFunc(more, isClock); i >= 0 {
		clocks, more = more[i], slices.DeleteFunc(slices.Clone(more), isClock)
	}
	kerneltest.Mount(o.root, compPlugin, tenanthandle.Plugin, clocks)

	const id = "aiops-test/caller"
	digest, err := entryCatalog.Digest()
	if err != nil {
		t.Fatal(err)
	}
	caller := launch.ModuleInfo{ID: id, Scope: id,
		Durable: launch.Durable{Catalog: entryCatalog, Migrations: fstest.MapFS{"0001_expand_init.sql": {Data: []byte(tenantEntries + ";")}},
			Entries: []any{map[string]any{"kind": "schema", "version": int64(1), "catalog": digest, "platformTables": []any{},
				"migrations": []any{map[string]any{"version": int64(1), "kind": "expand"}}},
				map[string]any{"kind": "jobKind", "name": "nobody-handles-it", "class": "reconcile"}}}}
	for _, k := range keys {
		caller.Inject = append(caller.Inject, k.Key().Name())
	}
	table := derived(t, id) + ".entries"
	o.rows[table] = 2

	// The durable leader expands the schemas of the composed rows before their providers
	// mount, so each row has an entry of its own that names its module.
	infos := []launch.ModuleInfo{caller}
	for _, p := range participants {
		infos = append(infos, moduleOf(t, p.plugin))
		o.rows[derived(t, p.plugin.ID)+"."+p.table] = 1
	}
	if len(sealEvery) > 0 {
		o.rows[derived(t, jobsqueue.ID)+".river_job"]++
	}
	for _, p := range more {
		infos = append(infos, moduleOf(t, p))
	}
	mounted, rows := map[string]launch.MountedModule{}, []composition.Row{}
	for _, info := range infos {
		kerneltest.Mount(o.root, kernel.Define(kernel.Plugin{ID: "aiops-test/row", Apply: func(c *kernel.Context, _ any) error {
			e, _ := kernel.EntryOf(c)
			o.mu.Lock()
			defer o.mu.Unlock()
			o.modules[e], mounted[info.ID] = info, launch.MountedModule{Entry: e}
			return nil
		}}))
		rows = append(rows, composition.Row{ID: info.ID, Plugin: info.ID, State: kernel.Pending})
	}
	o.launcher.MountedFn = func() map[string]launch.MountedModule { return maps.Clone(mounted) }
	o.launcher.SchemasFn = func(e kernel.Entry, origin string) (launch.Schema, bool) {
		info, ok := o.launcher.TableFn(e, origin)
		return launch.Schema{Migrations: info.Durable.Migrations, Migrator: info.Durable.Migrator}, ok
	}
	o.launcher.ModulesFn = func() []launch.ModuleInfo { return infos }
	comp.Mount(composition.ScopeProcess, rows)

	dsn := func(principal string) string {
		s, err := BootstrapDSN(o.db.DSN, o.db.RolePrefix, principal)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if err := ApplyBootstrap(t.Context(), o.db.DSN, o.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	if err := o.root.Plugin(sqlplatform.Plugin, map[string]any{"platformDsn": dsn(driver.PrincipalPlatformLogin), "migrationDsn": dsn(driver.PrincipalMigrationLogin),
		"roleAdminDsn": dsn(driver.PrincipalRoleAdmin), "rolePrefix": o.db.RolePrefix}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	o.mountPostgres(conns...)
	o.mount(durable.NewWithMemory(durable.NewMemory()), map[string]any{"rolePrefix": o.db.RolePrefix}, moduleOf(t, durable.Plugin))
	for i, p := range participants {
		o.providers = append(o.providers, o.mount(p.plugin, config[p.plugin.ID], infos[i+1]))
	}
	for i, p := range more {
		o.providers = append(o.providers, o.mount(p, nil, infos[1+len(participants)+i]))
	}
	o.fiber = o.mount(kernel.Define(kernel.Plugin{ID: id,
		Inject: keys,
		Apply: func(c *kernel.Context, _ any) error {
			o.ctx, o.view, o.kv, o.jobs, o.ev = c, sql.Key.Of(c), kv.Key.Of(c), jobs.Key.Of(c), events.Key.Of(c)
			if len(sealEvery) > 0 {
				o.chain, o.wide = audit.Key.Of(c), sql.PlatformKey.Of(c)
			}
			return nil
		}}), nil, caller)
	return o
}

// write is the transaction: the state change around the participants, so the last
// typed write also needs the caller's own role and schema back.
func (o *oneTx) write(ctx context.Context, tx sql.Tx) error {
	if _, err := sql.Exec(ctx, tx, putEntry, pgEntry{ID: "before", Name: "n"}); err != nil {
		return err
	}
	if err := o.kv.SetTx(tx, "k", []byte("v"), 0); err != nil {
		return err
	}
	if _, err := o.jobs.EnqueueTx(tx, jobs.Job{Kind: "nobody-handles-it"}); err != nil {
		return err
	}
	if err := o.ev.EmitTx(tx, events.Event{Topic: "changed"}); err != nil {
		return err
	}
	if o.chain != nil {
		if err := o.chain.AppendTx(tx, audit.Record{Action: "entry.changed", Object: "before"}); err != nil {
			return err
		}
	}
	_, err := sql.Exec(ctx, tx, putEntry, pgEntry{ID: "after", Name: "n"})
	return err
}

func (o *oneTx) counts() map[string]int {
	got := map[string]int{}
	for table := range o.rows {
		got[table] = o.count(table)
	}
	return got
}

// TestArbitrationOnDSN is the arbitration of revocation against commit of ADR-064
// decision 25 on the real providers: the unload of the caller's fiber and the dispose of
// the pool fiber of sql-postgres, each in both schedules. Every participant commits or
// none does, no commit is admitted once the revocation has won, and the revocation
// returns only after a commit admitted before it has ended. No sleep makes a schedule:
// the transaction blocks in its function for the first, and in COMMIT itself, on a lock
// that the test holds in PostgreSQL, for the second.
func TestArbitrationOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	for name, revoked := range map[string]func(*oneTx) *kernel.Fiber{
		"caller unload":      func(o *oneTx) *kernel.Fiber { return o.fiber },
		"pool fiber dispose": func(o *oneTx) *kernel.Fiber { return o.postgres },
	} {
		for _, commitFirst := range []bool{false, true} {
			schedule := "revocation first"
			if commitFirst {
				schedule = "commit first"
			}
			t.Run(name+"/"+schedule, func(t *testing.T) {
				o := newOneTx(t, never)
				none := map[string]int{}
				for table := range o.rows {
					none[table] = 0
				}
				wrote, hold, ended := make(chan struct{}), make(chan struct{}), make(chan error, 1)
				release := func() { close(hold) }
				if commitFirst {
					close(hold)
					release = o.holdCommit(derived(t, "aiops-test/caller") + ".entries")
				}
				ctx := tenantsfake.As(o.ctx.Std(), "acme") // the unload cancels it
				var after, rolledBack bool
				go func() {
					ended <- o.view.InTx(ctx, func(tx sql.Tx) error {
						tx.AfterCommit(func() { after = true })
						tx.OnRollback(func() { rolledBack = true })
						err := o.write(ctx, tx)
						close(wrote)
						<-hold
						return err
					})
				}()
				<-wrote
				if commitFirst {
					o.waitHeld(ended)
				}
				if got := o.counts(); !maps.Equal(got, none) {
					t.Errorf("before the commit another session sees %v", got)
				}
				unloaded := make(chan map[string]int, 1)
				go func() { o.unload(revoked(o)); unloaded <- o.counts() }()
				<-o.ctx.Std().Done()
				select {
				case got := <-unloaded:
					t.Error("the revocation returned while the transaction was open")
					unloaded <- got
				case <-time.After(200 * time.Millisecond):
				}
				release()
				err, want := <-ended, none
				if commitFirst {
					want = o.rows
					if err != nil || !after || rolledBack {
						t.Errorf("InTx = %v, AfterCommit %t, OnRollback %t; want the admitted commit", err, after, rolledBack)
					}
				} else if !errors.Is(err, kernel.ErrInactive) || after || !rolledBack {
					t.Errorf("InTx = %v, AfterCommit %t, OnRollback %t; want ErrInactive after a rollback", err, after, rolledBack)
				}
				if got := <-unloaded; !maps.Equal(got, want) {
					t.Errorf("rows when the revocation returned: %v, want %v", got, want)
				}
				if err := o.view.InTx(tenantsfake.As(t.Context(), "acme"), func(sql.Tx) error { return nil }); !errors.Is(err, kernel.ErrInactive) {
					t.Errorf("a transaction on the revoked view = %v, want ErrInactive", err)
				}
				if got := o.counts(); !maps.Equal(got, want) {
					t.Errorf("rows at the end: %v, want %v", got, want)
				}
			})
		}
	}
}

// TestDrainedAnswersAfterUnloadOnDSN: the launcher asks a swapped provider a last time from
// the disposer of its registration, when no lease on the provider can be taken (ADR-064
// decision 30). A provider that needs one there answers an error, and its swap never passes.
func TestDrainedAnswersAfterUnloadOnDSN(t *testing.T) {
	needDSN(t)
	for _, written := range []bool{false, true} {
		o := newOneTx(t)
		if written {
			// An event that nobody subscribes to does not count.
			if err := o.ev.Subscribe(o.ctx, "changed", func(context.Context, events.Event) error { return errParticular }); err != nil {
				t.Fatal(err)
			}
			if err := o.view.InTx(tenantsfake.As(t.Context(), "acme"), func(tx sql.Tx) error { return o.write(t.Context(), tx) }); err != nil {
				t.Fatal(err)
			}
		}
		for _, f := range o.providers {
			o.unload(f)
		}
		for _, p := range participants {
			key := p.plugin.Provides[0].Name()
			if ok, err := o.drained[key](t.Context()); err != nil || ok == written {
				t.Errorf("Drained() of %s after its unload, rows written %t: %v, %v", key, written, ok, err)
			}
		}
	}
}
