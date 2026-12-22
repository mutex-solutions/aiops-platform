// SPDX-License-Identifier: Apache-2.0

// Package fake provides the four SQL keys in memory for cycle tests and on
// a provisioned PostgreSQL schema for integration tests (ADR-064 decision 8).
package fake

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	driver "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake configures the provider. SetExec scripts the in-memory mode. Version is the schema
// version that the in-memory mode reports; on a provisioned schema it is the version that
// the consumer declares, and sql and sqlDriver wait until the schema has it. Zero waits for
// none. A test asks for the check again with root.Notify, as the fake has no listener.
type Fake struct {
	Version int
	mu      sync.Mutex
	locks   map[int64]*lease
	exec    ExecFunc
	engine  *engine
}

// ExecFunc scripts the operation executor of the fake's transactions.
type ExecFunc func(ctx context.Context, tx sql.Tx, desc sql.Descriptor, in any) (any, error)

// SetExec installs the scripted executor used by transactions of the fake.
func (f *Fake) SetExec(fn ExecFunc) {
	f.mu.Lock()
	f.exec = fn
	f.mu.Unlock()
}

// New returns an in-memory fake with schema version 1 for generated cycle tests.
func New() (*Fake, kernel.Plugin) { return NewWith(1) }

// NewWith returns an in-memory fake reporting the given schema version.
func NewWith(version int) (*Fake, kernel.Plugin) {
	return provider(&Fake{Version: version, locks: map[int64]*lease{}})
}

func provider(f *Fake) (*Fake, kernel.Plugin) {
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/sql-fake",
		Provides: []kernel.AnyKey{sql.Key, sql.PlatformKey, driver.DriverKey, driver.MigrationKey},
		Apply: func(c *kernel.Context, _ any) error {
			if f.engine != nil {
				active, err := f.engine.open(c)
				if err != nil {
					return err
				}
				return (&Fake{Version: f.Version, engine: active}).provide(c)
			}
			return f.provide(c)
		},
	})
}

func (f *Fake) provide(c *kernel.Context) error {
	ready := kernel.Available(func(*kernel.Context) bool { return f.engine == nil || f.engine.reached(c.Std(), f.Version) })
	released := &atomic.Bool{}
	c.Defer("sql fake", func(context.Context) error { released.Store(true); return nil })
	of := func(caller *kernel.Context) view { return view{f, c, caller, released} }
	if err := sql.Key.ProvideFor(c, func(caller *kernel.Context) sql.DB { return dbView(of(caller)) }, ready); err != nil {
		return err
	}
	if err := sql.PlatformKey.ProvideFor(c, func(caller *kernel.Context) sql.Platform { return platformView(of(caller)) }); err != nil {
		return err
	}
	if err := driver.DriverKey.ProvideFor(c, func(caller *kernel.Context) driver.Driver { return driverView(of(caller)) }, ready); err != nil {
		return err
	}
	return driver.MigrationKey.ProvideFor(c, func(caller *kernel.Context) driver.MigrationSQL { return migrationView(of(caller)) })
}

// view is what the views of one consumer hold: the fake, its activation, the consumer, and
// whether the disposers of the activation have begun, which is after every consumer left.
type view struct {
	f        *Fake
	act      *kernel.Context
	caller   *kernel.Context
	released *atomic.Bool
}

type driverView view

// own returns t when it is a transaction of a fake on the database of this one: a caller
// and a participant each have a fake, bound to its own schema.
func (v driverView) own(t sql.Tx) (*tx, bool) {
	x, ok := t.(*tx)
	return x, ok && x != nil && (x.f == v.f || x.f.engine != nil && v.f.engine != nil && x.f.engine.dsn == v.f.engine.dsn)
}

func (v driverView) Pgx(t sql.Tx) pgx.Tx {
	x, ok := v.own(t)
	if !ok || v.released.Load() {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.done {
		return nil
	}
	return x.raw
}

func (v driverView) As(t sql.Tx, fn func(context.Context) error) error {
	leave, ok := v.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	x, ok := v.own(t)
	if !ok || fn == nil {
		return errors.New("sql fake: As needs a transaction of the fake")
	}
	if v.f.engine != nil {
		return v.f.engine.as(x, fn)
	}
	return fn(x.ctx)
}

func (v driverView) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	return dbView(v).InTx(ctx, fn)
}

// Pool and Maintain take no lease, as in sql-postgres: Drained() runs from the disposer of
// a participant that has quiesced, and the provider may have quiesced with it (ADR-064
// decision 30).
func (v driverView) Pool(ctx context.Context) (*pgxpool.Pool, error) {
	if v.released.Load() {
		return nil, kernel.ErrInactive
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if v.f.engine == nil {
		return nil, errors.New("sql fake: Pool requires an engine-backed fake")
	}
	return v.f.engine.pool, nil
}

func (v driverView) Listen(ctx context.Context, channel string) (driver.Listener, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if v.f.engine == nil {
		return nil, errors.New("sql fake: Listen requires an engine-backed fake")
	}
	return v.f.engine.listen(ctx, channel, v.act, v.caller)
}

func (v driverView) Maintain(ctx context.Context, fn func(sql.Tx) error) error {
	if v.released.Load() {
		return kernel.ErrInactive
	}
	if e := v.f.engine; e != nil {
		return e.run(ctx, v.f, e.maintenance, tenants.Handle{}, fn)
	}
	return runTx(ctx, v.f, tenants.Handle{}, fn)
}

// Inventory returns nothing: the fake holds no registration of the caller.
func (*Fake) Inventory() []string { return nil }

// Only the in-memory mode passes nil to migration callbacks.
type migrationView view

func (v migrationView) RoleTx(ctx context.Context, fn func(pgx.Tx) error) error {
	leave, err := enter([]*kernel.Context{v.act, v.caller})
	if err != nil {
		return err
	}
	defer leave()
	fn = v.guarded(ctx, fn)
	if e := v.f.engine; e != nil {
		return pgx.BeginFunc(ctx, e.admin, fn)
	}
	return fn(nil)
}

func (v migrationView) MigrationTx(ctx context.Context, schema string, fn func(pgx.Tx) error) error {
	leave, err := enter([]*kernel.Context{v.act, v.caller})
	if err != nil {
		return err
	}
	defer leave()
	fn = v.guarded(ctx, fn)
	if e := v.f.engine; e != nil {
		return e.migrate(ctx, schema, fn)
	}
	return fn(nil)
}

// guarded is fn under the lease that ctx carries, and refuses the commit once an owner of
// the call has begun to unload.
func (v migrationView) guarded(ctx context.Context, fn func(pgx.Tx) error) func(pgx.Tx) error {
	return func(tx pgx.Tx) error {
		if err := guard(ctx, tx, v.act); err != nil {
			return err
		}
		if err := fn(tx); err != nil {
			return err
		}
		if err := guard(ctx, nil, v.act); err != nil {
			return err
		}
		return admitted([]*kernel.Context{v.act, v.caller})
	}
}

func guard(ctx context.Context, tx pgx.Tx, act *kernel.Context) error {
	if l, ok := driver.LeaseOf(ctx).(*lease); ok { // of the in-memory mode
		if l.act != act || l.life.Err() != nil {
			return kernel.ErrInactive
		}
		return nil
	}
	return driver.Guard(ctx, tx, act)
}

type dbView view

func (v dbView) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	h, _ := tenants.FromContext(ctx)
	if e := v.f.engine; e != nil {
		return e.run(ctx, v.f, e.pool, h, fn, v.act, v.caller)
	}
	return runTx(ctx, v.f, h, fn, v.act, v.caller)
}

func (v dbView) SchemaVersion(ctx context.Context) (int, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return 0, kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if e := v.f.engine; e != nil {
		return e.version(ctx)
	}
	return v.f.Version, nil
}

type platformView view

func (v platformView) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	return v.run(ctx, false, fn)
}

func (v platformView) PlatformTx(ctx context.Context, fn func(sql.Tx) error) error {
	return v.run(ctx, true, fn)
}

func (v platformView) run(ctx context.Context, cross bool, call func(sql.Tx) error) error {
	fn := func(t sql.Tx) error {
		if err := guard(ctx, t.(*tx).raw, v.act); err != nil {
			return err
		}
		if err := call(t); err != nil {
			return err
		}
		return guard(ctx, nil, v.act)
	}
	if e := v.f.engine; e != nil {
		p := e.own
		if cross {
			p = e.platform
		}
		return e.run(ctx, v.f, p, tenants.Handle{}, fn, v.act, v.caller)
	}
	return runTx(ctx, v.f, tenants.Handle{}, fn, v.act, v.caller)
}

func (v platformView) Lock(ctx context.Context, key int64) (sql.Lease, error) {
	if e := v.f.engine; e != nil {
		l, err := driver.TakeLease(ctx, e.platform.Config().ConnConfig, key, v.act, v.caller)
		if err != nil {
			return nil, err // no typed nil in the interface
		}
		return l, nil
	}
	if !alive(v.act) || !alive(v.caller) {
		return nil, kernel.ErrInactive
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	if cur, ok := v.f.locks[key]; ok && cur.life.Err() == nil {
		return nil, sql.ErrLocked
	}
	life, end := context.WithCancel(ctx)
	for _, owner := range []*kernel.Context{v.act, v.caller} {
		context.AfterFunc(owner.Std(), end)
	}
	l := &lease{act: v.act, life: life, end: end}
	v.f.locks[key] = l
	return l, nil
}

// lease is a lock of the in-memory mode, held while life lasts.
type lease struct {
	act  *kernel.Context
	life context.Context
	end  func()
}

func (l *lease) Done() <-chan struct{} { return l.life.Done() }

func (l *lease) Release(ctx context.Context) error {
	ended := l.life.Err() != nil
	l.end()
	if err := ctx.Err(); err != nil {
		return err
	}
	if ended {
		return kernel.ErrInactive
	}
	return nil
}

// alive reports whether act takes calls.
func alive(act *kernel.Context) bool {
	leave, ok := act.Enter()
	if ok {
		leave()
	}
	return ok
}

// enter takes a lease on each owner of a call until leave.
func enter(owners []*kernel.Context) (leave func(), err error) {
	var held []func()
	leave = func() {
		for _, fn := range held {
			fn()
		}
	}
	for _, o := range owners {
		fn, ok := o.Enter()
		if !ok {
			leave()
			return nil, kernel.ErrInactive
		}
		held = append(held, fn)
	}
	return leave, nil
}

// admit refuses the commit of t once an owner has begun to unload, or while the role of
// the transaction is unknown (ADR-064 decision 25).
func (t *tx) admit(owners []*kernel.Context) error {
	if err := admitted(owners); err != nil {
		return err
	}
	return t.broken
}

func admitted(owners []*kernel.Context) error {
	for _, o := range owners {
		if o.Std().Err() != nil {
			return kernel.ErrInactive
		}
	}
	return nil
}

func runTx(ctx context.Context, f *Fake, tenant tenants.Handle, fn func(sql.Tx) error, owners ...*kernel.Context) error {
	leave, err := enter(owners)
	if err != nil {
		return err
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return err
	}
	t := &tx{f: f, ctx: ctx, tenant: tenant}
	committed := false
	defer func() { t.finish(committed) }() // also when fn panics
	if err := fn(t); err != nil {
		return err
	}
	if err := t.admit(owners); err != nil {
		return err
	}
	committed = true
	return nil
}

type tx struct {
	f        *Fake
	raw      pgx.Tx
	ctx      context.Context
	schema   string // that its statements run in now
	broken   error  // the role is unknown
	mu       sync.Mutex
	done     bool
	tenant   tenants.Handle
	after    []func()
	rollback []func()
}

func (t *tx) Tenant() tenants.Handle { return t.tenant }

func (t *tx) ExecOperation(ctx context.Context, desc sql.Descriptor, in any) (any, error) {
	if t.broken != nil {
		return nil, t.broken
	}
	if e := t.f.engine; e != nil {
		return e.plan.Execute(ctx, t.raw, t.schema, t.tenant, desc, in)
	}
	t.f.mu.Lock()
	fn := t.f.exec
	t.f.mu.Unlock()
	if fn == nil {
		return nil, sql.ErrNoExecutor
	}
	return fn(ctx, t, desc, in)
}

func (t *tx) AfterCommit(fn func()) {
	if fn == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.done {
		t.after = append(t.after, fn)
	}
}

func (t *tx) OnRollback(fn func()) {
	if fn == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.done {
		t.rollback = append(t.rollback, fn)
	}
}

func (t *tx) finish(commit bool) {
	t.mu.Lock()
	if t.done {
		t.mu.Unlock()
		return
	}
	t.done = true
	after, rollback := t.after, t.rollback
	t.after, t.rollback = nil, nil
	t.mu.Unlock()
	if commit {
		for _, fn := range after {
			fn()
		}
		return
	}
	for i := len(rollback) - 1; i >= 0; i-- {
		rollback[i]()
	}
}
