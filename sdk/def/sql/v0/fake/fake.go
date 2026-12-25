// SPDX-License-Identifier: Apache-2.0

// Package fake provides the four SQL keys on one throwaway database of a PostgreSQL
// server, with the roles, the schema and the row-level security that a site has (ADR-064
// decision 8). It has no mode without a database.
package fake

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	driver "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake configures the provider. Version is the schema version that the consumer declares:
// sql and sqlDriver wait until the schema has it. Zero waits for none. A test asks for the
// check again with root.Notify, as the fake has no listener. The Log holds the transactions of
// the caller path, of every activation.
type Fake struct {
	*calllog.Log
	Version int
	engine  *engine
}

// New returns a fake of which each activation has a database of its own on the server that
// AIOPS_TEST_DSN names, with the logins of the bootstrap and no schema, and drops it at its
// end. Without the variable the activation fails: this module holds no engine, and
// sqlfake.New of sdk/testkit/sqlfake finds one.
func New() (*Fake, kernel.Plugin) { return provider(&Fake{}) }

func provider(f *Fake) (*Fake, kernel.Plugin) {
	f.Log = &calllog.Log{}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/sql-fake",
		Provides: []kernel.AnyKey{sql.Key, sql.PlatformKey, driver.DriverKey, driver.MigrationKey},
		Apply: func(c *kernel.Context, _ any) error {
			on := f.engine
			if on == nil {
				server := strings.TrimSpace(os.Getenv("AIOPS_TEST_DSN"))
				if server == "" {
					return errors.New("sql fake: AIOPS_TEST_DSN names no PostgreSQL server; sdk/testkit/sqlfake finds an engine without it")
				}
				d, err := NewDatabase(c.Std(), server, rand.Reader)
				if err != nil {
					return err
				}
				c.Defer("sql fake database", d.Drop)
				on = &engine{dsn: d.DSN, prefix: d.RolePrefix}
			}
			active, err := on.open(c)
			if err != nil {
				return err
			}
			return (&Fake{Log: f.Log, Version: f.Version, engine: active}).provide(c)
		},
	})
}

func (f *Fake) provide(c *kernel.Context) error {
	ready := kernel.Available(func(*kernel.Context) bool { return f.engine.reached(c.Std(), f.Version) })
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
	return x, ok && x != nil && (x.e.dsn == v.f.engine.dsn)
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
	return driver.As(x, v.f.engine.spec.Role, v.f.engine.spec.Name, fn)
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
	return v.f.engine.listen(ctx, channel, v.act, v.caller)
}

func (v driverView) Maintain(ctx context.Context, fn func(sql.Tx) error) error {
	if v.released.Load() {
		return kernel.ErrInactive
	}
	return v.f.engine.run(ctx, v.f.engine.maintenance, v.f.engine.maintenanceRole(), false, tenants.Handle{}, fn)
}

// Inventory returns nothing: the fake holds no registration of the caller.
func (*Fake) Inventory() []string { return nil }

// Stored fails for a row of one tenant that holds what the generated two-tenant case sent as
// another: it reads every table with a tenant_id, whatever its row-level security says. The
// database of New goes with its activation, so there is nothing to read of it.
func (f *Fake) Stored(ctx context.Context) error {
	if f.engine == nil {
		return nil
	}
	conn, err := pgx.Connect(ctx, f.engine.dsn)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	var read, own, table, row string
	err = conn.QueryRow(ctx, `SELECT coalesce(string_agg(format('SELECT tenant_id::text, %L, t::text FROM %I.%I t', table_schema || '.' || table_name, table_schema, table_name), ' UNION ALL '),
		'SELECT NULL, NULL, NULL WHERE false') FROM information_schema.columns WHERE column_name = 'tenant_id' AND set_config('row_security', 'off', false) = 'off'`).Scan(&read)
	rows, _ := conn.Query(ctx, read)
	_, bad := pgx.ForEachRow(rows, []any{&own, &table, &row}, func() error { return calllog.Row(own, table, row) })
	return errors.Join(err, bad)
}

type migrationView view

func (v migrationView) RoleTx(ctx context.Context, fn func(pgx.Tx) error) error {
	leave, err := enter([]*kernel.Context{v.act, v.caller})
	if err != nil {
		return err
	}
	defer leave()
	return pgx.BeginFunc(ctx, v.f.engine.admin, v.guarded(ctx, fn))
}

func (v migrationView) MigrationTx(ctx context.Context, schema string, fn func(pgx.Tx) error) error {
	leave, err := enter([]*kernel.Context{v.act, v.caller})
	if err != nil {
		return err
	}
	defer leave()
	return v.f.engine.migrate(ctx, schema, v.guarded(ctx, fn))
}

// guarded is fn under the lease that ctx carries, and refuses the commit once an owner of
// the call has begun to unload.
func (v migrationView) guarded(ctx context.Context, fn func(pgx.Tx) error) func(pgx.Tx) error {
	return func(tx pgx.Tx) error {
		if err := driver.Guard(ctx, tx, v.act); err != nil {
			return err
		}
		if err := fn(tx); err != nil {
			return err
		}
		if err := driver.Guard(ctx, nil, v.act); err != nil {
			return err
		}
		return admitted([]*kernel.Context{v.act, v.caller})
	}
}

type dbView view

func (v dbView) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	v.f.Add(ctx, "InTx")
	h, _ := tenants.FromContext(ctx)
	return v.f.engine.run(ctx, v.f.engine.pool, v.f.engine.spec.Role, false, h, fn, v.act, v.caller)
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
	return v.f.engine.version(ctx)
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
		if err := driver.Guard(ctx, t.(*tx).raw, v.act); err != nil {
			return err
		}
		if err := call(t); err != nil {
			return err
		}
		return driver.Guard(ctx, nil, v.act)
	}
	e := v.f.engine
	pool, role := e.own, e.spec.Role
	if cross {
		pool, role = e.platform, e.platformRole
	}
	return e.run(ctx, pool, role, true, tenants.Handle{}, fn, v.act, v.caller)
}

func (v platformView) Lock(ctx context.Context, key int64) (sql.Lease, error) {
	l, err := driver.TakeLease(ctx, v.f.engine.platform.Config().ConnConfig, key, v.act, v.caller)
	if err != nil {
		return nil, err // no typed nil in the interface
	}
	return l, nil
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
	_, err := driver.Current(t)
	return err
}

func admitted(owners []*kernel.Context) error {
	for _, o := range owners {
		if o.Std().Err() != nil {
			return kernel.ErrInactive
		}
	}
	return nil
}

type tx struct {
	*driver.Identity
	e        *engine // that began it
	raw      pgx.Tx
	mu       sync.Mutex
	done     bool
	tenant   tenants.Handle
	after    []func()
	rollback []func()
}

func (t *tx) Tenant() tenants.Handle { return t.tenant }

func (t *tx) ExecOperation(ctx context.Context, desc sql.Descriptor, in any) (any, error) {
	schema, err := driver.Current(t)
	if err != nil {
		return nil, err
	}
	return t.e.plan.Execute(ctx, t.raw, schema, t.tenant, desc, in)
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
