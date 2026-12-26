// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts the provider under test on a root of its own, over an empty store and with
// one worker for each queue class, so that the order of the jobs of a queue can be seen.
type Mount func(t *testing.T) *Env

// Env is one mounted provider with what the cases need around it. A real provider gives
// the transactions of its own database, since it refuses any other (ADR-064 decision 22).
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber // ACTIVE
	// Consumer mounts the plugin id, which declares kinds and needs jobs. A second call
	// with one id mounts the same plugin again.
	Consumer func(t *testing.T, id string, kinds ...durable.JobKind) *Consumer
	// Purge asks the reconciler that the provider declares for the jobs of the plugin
	// scope and of the tenant of ctx to be dropped.
	Purge func(ctx context.Context, scope string) error
	// Drained is the function that the provider registers with the launcher.
	Drained launch.DrainedFunc
	// Disposed returns what Drained answered in the disposer of its registration, where the
	// launcher asks it: a store that the provider opened later is closed by then.
	Disposed func() (bool, error)
	// Now is the provider's clock. Advance moves it by d and lets due work run; a provider
	// on the wall clock waits instead. A provider may run its handlers inside Advance.
	Now     func() time.Time
	Advance func(d time.Duration)
	// Replica mounts a second provider over the same store on a root of its own, as a
	// second process of the site does.
	Replica func(t *testing.T) *Env
}

// Consumer is one mounted plugin that uses jobs.
type Consumer struct {
	Fiber   *kernel.Fiber
	Context *kernel.Context
	Jobs    jobs.Jobs
	// Copy mounts the plugin once more, in the tree of a tenant, as a plugin of tenant scope is.
	Copy func(t *testing.T, tenant string) *Consumer
	// InTx and PlatformTx are transactions of the plugin: one of its sql view under the
	// handle of ctx, or of no tenant without one, and one of platformSql. The plugin
	// conformance/one alone injects platformSql, and PlatformTx of any other is nil.
	InTx, PlatformTx func(ctx context.Context, fn func(sql.Tx) error) error
	// Write does one typed write of the plugin to a table of its own schema.
	Write func(tx sql.Tx) error
}

// TableSQL is the schema of a consumer that writes typed rows, and Catalog its catalog.
const TableSQL = `CREATE TABLE conformance_state (tenant_id text NOT NULL, name text NOT NULL, PRIMARY KEY (tenant_id, name));`

type stateRow struct {
	Name string `sql:"name"`
}

var (
	putState = sql.Insert[stateRow, stateRow]("put_state", "conformance_state")
	// Catalog holds the operation that Write uses.
	Catalog = sql.Catalog{Operations: []sql.OperationDecl{putState}}
)

// Solo is what surrounds a provider: the module table of the consumers it mounts, and their
// transactions. Those only run their callbacks, or, with SQL set, are of the sql views that
// the root gives the consumers, each of which then has the schema of TableSQL.
type Solo struct {
	SQL bool

	mu      sync.Mutex
	plugins map[string]*soloPlugin
}

type soloPlugin struct {
	value    kernel.Plugin
	info     launch.ModuleInfo
	entry    kernel.Entry
	ctx      *kernel.Context
	jobs     jobs.Jobs
	db       sql.DB
	platform sql.Platform
}

var _ launch.ModuleTable = (*Solo)(nil)

// Lookup answers for the consumers.
func (s *Solo) Lookup(entry kernel.Entry, _ string) (launch.ModuleInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.plugins {
		if p.entry == entry {
			return p.info, true
		}
	}
	return launch.ModuleInfo{}, false
}

// Modules lists the plugins of the suite with every kind that a case declares, mounted or
// not, as a process lists what is linked in it.
func (s *Solo) Modules() []launch.ModuleInfo {
	var out []launch.ModuleInfo
	for _, id := range []string{pluginOne, pluginTwo} {
		m := s.module(id, append(kinds("hold", "idle", "other", "second", "work"), report))
		m.Scope = ""
		out = append(out, m)
	}
	return out
}

// module is what the module table of a site says of the plugin id.
func (s *Solo) module(id string, declared []durable.JobKind) launch.ModuleInfo {
	info := launch.ModuleInfo{ID: id, Scope: id, Inject: []string{"jobs"}}
	if id == pluginOne {
		info.Inject = append(info.Inject, sql.PlatformKey.Name())
	}
	d := durable.Spec{JobKinds: declared}
	if s.SQL {
		info.Inject = append(info.Inject, "sql")
		d.Schema = &durable.Schema{Version: 1, Catalog: Catalog, Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: TableSQL}}}
		info.Durable.Catalog = Catalog
		info.Durable.Migrations = fstest.MapFS{"0001_expand_init.sql": {Data: []byte(TableSQL)}}
	}
	var err error
	if info.Durable.Entries, err = d.Entries(); err != nil {
		panic(err) // the declarations are those of the suite
	}
	return info
}

// Consumer is Env.Consumer on root.
func (s *Solo) Consumer(root *kernel.Root) func(*testing.T, string, ...durable.JobKind) *Consumer {
	var mount func(t *testing.T, at *kernel.Context, id string, kinds ...durable.JobKind) *Consumer
	mount = func(t *testing.T, at *kernel.Context, id string, kinds ...durable.JobKind) *Consumer {
		t.Helper()
		s.mu.Lock()
		p := s.plugins[id]
		if p == nil {
			p = &soloPlugin{info: s.module(id, kinds)}
			inject := []kernel.Dep{kernel.Need(jobs.Key)}
			if s.SQL {
				inject = append(inject, kernel.Need(sql.Key))
				if id == pluginOne {
					inject = append(inject, kernel.Need(sql.PlatformKey))
				}
			}
			p.value = kernel.Define(kernel.Plugin{ID: id, Inject: inject,
				Apply: func(c *kernel.Context, _ any) error {
					v := jobs.Key.Of(c)
					s.mu.Lock()
					defer s.mu.Unlock()
					if p.ctx, p.jobs = c, v; s.SQL {
						if p.db = sql.Key.Of(c); id == pluginOne {
							p.platform = sql.PlatformKey.Of(c)
						}
					}
					return nil
				}})
			if s.plugins == nil {
				s.plugins = map[string]*soloPlugin{}
			}
			s.plugins[id] = p
		}
		s.mu.Unlock()
		// The sql provider asks the table for the entry before Apply runs, so a probe that
		// runs nothing of the plugin gives it first.
		probe := p.value
		probe.Inject = nil
		probe.Apply = func(c *kernel.Context, _ any) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			p.entry, _ = kernel.EntryOf(c)
			return nil
		}
		pf := root.Plugin(probe, nil)
		deftest.Active(t, pf)
		deftest.Dispose(t, root, pf)
		f := at.Plugin(p.value, nil)
		deftest.Active(t, f)
		s.mu.Lock()
		defer s.mu.Unlock()
		out := &Consumer{Fiber: f, Context: p.ctx, Jobs: p.jobs, InTx: inTx,
			Write: func(sql.Tx) error { return nil },
			Copy: func(t *testing.T, tenant string) *Consumer {
				return mount(t, deftest.Tree(t, root, tenant), id, kinds...)
			}}
		if s.SQL {
			out.InTx = p.db.InTx
			out.Write = func(tx sql.Tx) error {
				_, err := sql.Exec(t.Context(), tx, putState, stateRow{Name: rand.Text()})
				return err
			}
		}
		switch {
		case id != pluginOne:
		case s.SQL:
			out.PlatformTx = p.platform.InTx
		default:
			out.PlatformTx = func(_ context.Context, fn func(sql.Tx) error) error { return run(&memTx{platform: true}, fn) }
		}
		return out
	}
	return func(t *testing.T, id string, kinds ...durable.JobKind) *Consumer {
		t.Helper()
		return mount(t, root.Context(), id, kinds...)
	}
}

// Mounts mounts p with cfg, if any, as the provider of env, on its root, and waits for it.
// launcher is the fake that p registers its Drained() with.
func (env *Env) Mounts(t *testing.T, launcher *launchfake.Launcher, p kernel.Plugin, cfg ...any) {
	t.Helper()
	var config any
	if len(cfg) > 0 {
		config = cfg[0]
	}
	r := launcher.Registration()
	env.Provider = env.Root.Plugin(p, config)
	deftest.Active(t, env.Provider)
	env.Drained, env.Disposed = r.Drained, r.Disposed
}

// Declared is a provider of durable that keeps the reconciler of the job kinds alone. The
// purge of a leader reads a composition, and is another process's in a replica.
type Declared struct {
	once sync.Once
	kind chan struct{} // closed once fn is set
	fn   durable.Reconciler
}

// NewDeclared returns a Declared and the plugin that provides it.
func NewDeclared() (*Declared, kernel.Plugin) {
	d := &Declared{kind: make(chan struct{})}
	return d, kernel.Define(kernel.Plugin{ID: "conformance/durable", Provides: []kernel.AnyKey{durable.Key},
		Apply: func(c *kernel.Context, _ any) error { return durable.Key.Provide(c, declares{d: d}) }})
}

// Purge is Env.Purge through the reconciler.
func (d *Declared) Purge(ctx context.Context, scope string) error {
	select {
	case <-d.kind:
		return d.fn(ctx, durable.OpPurge, scope)
	case <-time.After(soon):
		return errors.New("conformance: the provider declared no reconciler of the job kinds")
	}
}

type declares struct {
	durable.Durable // no other method is called
	d               *Declared
}

func (v declares) Declare(_ *kernel.Context, kind durable.Kind, fn durable.Reconciler) error {
	if kind == durable.KindJobs {
		v.d.once.Do(func() { v.d.fn = fn; close(v.d.kind) })
	}
	return nil
}

type memTx struct {
	platform        bool
	tenant          tenants.Handle
	after, rollback []func()
}

func (t *memTx) Tenant() tenants.Handle { return t.tenant }
func (t *memTx) Platform() bool         { return t.platform }
func (t *memTx) AfterCommit(fn func())  { t.after = append(t.after, fn) }
func (t *memTx) OnRollback(fn func())   { t.rollback = append(t.rollback, fn) }

func inTx(ctx context.Context, fn func(sql.Tx) error) error {
	h, _ := tenants.FromContext(ctx)
	return run(&memTx{tenant: h}, fn)
}

func run(tx *memTx, fn func(sql.Tx) error) error {
	if err := fn(tx); err != nil {
		for _, undo := range slices.Backward(tx.rollback) {
			undo()
		}
		return err
	}
	for _, done := range tx.after {
		done()
	}
	return nil
}
