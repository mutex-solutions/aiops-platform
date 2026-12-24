// SPDX-License-Identifier: Apache-2.0

// Package kvpostgres is the PostgreSQL provider of the kv definition: rows live in
// schema kv_postgres with forced tenant RLS (ADR-064 decision 10). Reads and writes
// outside a caller's sql.Tx run under the provider role and the caller's handle; writes
// inside a Tx join it through sqlDriver, and purge, sweep and Drained() use the
// maintenance role.
package kvpostgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loaderdef "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	driver "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/kv-postgres"

// Config is the row config.
type Config struct {
	// SweepEvery is how often the row removes the expired entries of every tenant.
	SweepEvery time.Duration `json:"sweepEvery" default:"1m"`
}

// migration is the single version of the kv_postgres schema. The index serves the sweep.
const migration = `CREATE TABLE entries (
	tenant_id text NOT NULL,
	scope text NOT NULL,
	key text NOT NULL,
	value bytea NOT NULL,
	expires_at timestamptz,
	PRIMARY KEY (tenant_id, scope, key)
);
CREATE INDEX entries_expiry ON entries (expires_at) WHERE expires_at IS NOT NULL;`

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(driver.DriverKey), kernel.Need(launch.ModuleTableKey), kernel.Need(launch.DrainedKey),
		kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{kv.Key},
	Durable: sd.Spec{
		Schema: &sd.Schema{
			Version:    1,
			Migrations: []sd.Migration{{Version: 1, Kind: sd.MigrationExpand, SQL: migration}},
			Catalog:    sql.Catalog{},
		},
		KV: true,
	},
	Validate: func(cfg *Config) error {
		if cfg.SweepEvery <= 0 {
			return errors.New("kv-postgres: sweepEvery must be positive")
		}
		return nil
	},
	Apply: apply,
})

type row struct {
	act     *kernel.Context
	drv     driver.Driver
	modules launch.ModuleTable
	log     *slog.Logger
	took    metrics.Instrument
}

// observe records an operation that began at that time and ended with *err.
func (r *row) observe(ctx context.Context, operation string, began time.Time, err *error) {
	outcome := "ok"
	if *err != nil {
		outcome = "error"
	}
	r.took.Record(ctx, time.Since(began).Seconds(), operation, outcome)
}

type view struct {
	r      *row
	caller *kernel.Context
}

var _ kv.KV = (*view)(nil)

func apply(c *kernel.Context, cfg *Config) error {
	r := &row{act: c, drv: driver.DriverKey.Of(c), modules: launch.ModuleTableKey.Of(c), log: kernel.LoggerKey.Of(c).For(c),
		took: metrics.For(c).Histogram("aiops_kv_operation_seconds", "The time of an operation of kv.", nil, "operation", "outcome")}
	if err := kv.Key.ProvideFor(c, func(caller *kernel.Context) kv.KV {
		return &view{r: r, caller: caller}
	}); err != nil {
		return err
	}
	if err := launch.DrainedKey.Of(c).Register(c, kv.Key, r.drained); err != nil {
		return err
	}
	c.Go("kv-postgres sweep", func(ctx context.Context) error {
		r.sweepLoop(ctx, cfg.SweepEvery)
		return nil
	})
	c.When([]kernel.Dep{kernel.Need(sd.Key)}, func(w *kernel.Context) error {
		return sd.Key.Of(w).Declare(w, sd.KindKV, func(ctx context.Context, op sd.Operation, scope string) error {
			if op != sd.OpPurge {
				return nil
			}
			h, ok := tenants.FromContext(ctx)
			if !ok || h.Tenant() == "" {
				return kv.ErrTenantRequired
			}
			return r.drv.Maintain(ctx, func(tx sql.Tx) error {
				_, err := r.drv.Pgx(tx).Exec(ctx, `DELETE FROM entries WHERE scope = $1 AND tenant_id = $2`, scope, h.Tenant())
				return err
			})
		})
	})
	return nil
}

// drained reads the store for every tenant and scope, expired entries included. It takes no
// lease on the row, so it answers from the disposer of its registration, after the row has
// quiesced (ADR-064 decisions 29 and 30).
func (r *row) drained(ctx context.Context) (empty bool, err error) {
	err = r.drv.Maintain(ctx, func(tx sql.Tx) error {
		return r.drv.Pgx(tx).QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM entries)`).Scan(&empty)
	})
	return empty && err == nil, err
}

// sweepBatch bounds the rows that one transaction of the sweep removes and locks.
const sweepBatch = 10000

// sweep removes the expired entries of every tenant, a batch in each transaction. It passes
// over a row that a writer or the sweep of another replica holds, which a later sweep finds
// again if it is still expired.
func (r *row) sweep(ctx context.Context) (n int, err error) {
	defer r.observe(ctx, "sweep", time.Now(), &err)
	for {
		batch := 0
		err := r.drv.Maintain(ctx, func(tx sql.Tx) error {
			tag, err := r.drv.Pgx(tx).Exec(ctx, `DELETE FROM entries WHERE expires_at <= now() AND (tenant_id, scope, key) IN (
				SELECT tenant_id, scope, key FROM entries WHERE expires_at <= now() ORDER BY expires_at LIMIT $1 FOR UPDATE SKIP LOCKED)`, sweepBatch)
			batch = int(tag.RowsAffected())
			return err
		})
		if err != nil {
			return n, err
		}
		if n += batch; batch < sweepBatch {
			return n, nil
		}
	}
}

// sweepLoop sweeps at every tick until the row unloads. A sweep that fails, as one does
// while the database is away, is tried again at the next tick.
func (r *row) sweepLoop(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if _, err := r.sweep(ctx); err != nil && ctx.Err() == nil {
				r.log.Warn("the sweep of expired entries failed and runs again", "in", every, "error", err)
			}
		}
	}
}

func (r *row) live() (func(), error) {
	leave, ok := r.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	return leave, nil
}

func (v *view) scope() (string, error) {
	entry, ok := kernel.EntryOf(v.caller)
	if !ok {
		return "", errors.New("kv-postgres: caller has no module-table entry")
	}
	origin, _ := loaderdef.OriginScope.From(v.caller)
	info, ok := v.r.modules.Lookup(entry, origin)
	if !ok || info.Scope == "" {
		return "", errors.New("kv-postgres: caller has no module-table scope")
	}
	return info.Scope, nil
}

func tenantOf(ctx context.Context) (string, error) {
	h, ok := tenants.FromContext(ctx)
	if !ok || h.Tenant() == "" {
		return "", kv.ErrTenantRequired
	}
	return h.Tenant(), nil
}

func checkKey(key string, ttl time.Duration) error {
	if err := kv.CheckKey(key); err != nil || ttl >= 0 {
		return err
	}
	return kv.ErrInvalidTTL
}

// stored is what the column takes for value: a nil one is an empty value, not NULL.
func stored(value []byte) []byte {
	if value == nil {
		return []byte{}
	}
	return value
}

func (v *view) Get(ctx context.Context, key string) (value []byte, found bool, err error) {
	defer v.r.observe(ctx, "get", time.Now(), &err)
	leave, err := v.r.live()
	if err != nil {
		return nil, false, err
	}
	defer leave()
	if err := kv.CheckKey(key); err != nil {
		return nil, false, err
	}
	scope, err := v.scope()
	if err != nil {
		return nil, false, err
	}
	if _, err := tenantOf(ctx); err != nil {
		return nil, false, err
	}
	err = v.r.drv.InTx(ctx, func(tx sql.Tx) error {
		err := v.r.drv.Pgx(tx).QueryRow(ctx, `SELECT value FROM entries WHERE scope = $1 AND key = $2 AND (expires_at IS NULL OR expires_at > now())`, scope, key).Scan(&value)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		found = err == nil
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return value, found, nil
}

func (v *view) Set(ctx context.Context, key string, value []byte, ttl time.Duration) (err error) {
	defer v.r.observe(ctx, "set", time.Now(), &err)
	leave, err := v.r.live()
	if err != nil {
		return err
	}
	defer leave()
	if err := checkKey(key, ttl); err != nil {
		return err
	}
	scope, err := v.scope()
	if err != nil {
		return err
	}
	tenant, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	return v.r.drv.InTx(ctx, func(tx sql.Tx) error {
		_, err := v.r.drv.Pgx(tx).Exec(ctx, setSQL, tenant, scope, key, stored(value), ttl.Nanoseconds())
		return err
	})
}

func (v *view) Delete(ctx context.Context, key string) (err error) {
	defer v.r.observe(ctx, "delete", time.Now(), &err)
	leave, err := v.r.live()
	if err != nil {
		return err
	}
	defer leave()
	if err := kv.CheckKey(key); err != nil {
		return err
	}
	scope, err := v.scope()
	if err != nil {
		return err
	}
	if _, err := tenantOf(ctx); err != nil {
		return err
	}
	return v.r.drv.InTx(ctx, func(tx sql.Tx) error {
		_, err := v.r.drv.Pgx(tx).Exec(ctx, `DELETE FROM entries WHERE scope = $1 AND key = $2`, scope, key)
		return err
	})
}

// setSQL counts a TTL from the statement: now() is the start of the transaction, which in
// SetTx is the caller's and may be older than the TTL.
const setSQL = `INSERT INTO entries (tenant_id, scope, key, value, expires_at)
	VALUES ($1, $2, $3, $4, CASE WHEN $5::bigint = 0 THEN NULL ELSE clock_timestamp() + make_interval(secs => $5::double precision / 1e9) END)
	ON CONFLICT (tenant_id, scope, key) DO UPDATE SET value = EXCLUDED.value, expires_at = EXCLUDED.expires_at`

// of is a context with the tenant of tx, whose own context the caller keeps.
func of(tx sql.Tx) context.Context {
	if tx == nil {
		return context.Background()
	}
	return tenants.With(context.Background(), tx.Tenant())
}

func (v *view) SetTx(tx sql.Tx, key string, value []byte, ttl time.Duration) (err error) {
	defer v.r.observe(of(tx), "set_tx", time.Now(), &err)
	leave, err := v.r.live()
	if err != nil {
		return err
	}
	defer leave()
	if err := checkKey(key, ttl); err != nil {
		return err
	}
	if tx == nil {
		return fmt.Errorf("kv-postgres: a transaction is required")
	}
	tenant := tx.Tenant().Tenant()
	if tenant == "" {
		return kv.ErrTenantRequired
	}
	scope, err := v.scope()
	if err != nil {
		return err
	}
	return v.r.drv.As(tx, func(ctx context.Context) error {
		_, err := v.r.drv.Pgx(tx).Exec(ctx, setSQL, tenant, scope, key, stored(value), ttl.Nanoseconds())
		return err
	})
}

func (v *view) DeleteTx(tx sql.Tx, key string) (err error) {
	defer v.r.observe(of(tx), "delete_tx", time.Now(), &err)
	leave, err := v.r.live()
	if err != nil {
		return err
	}
	defer leave()
	if err := kv.CheckKey(key); err != nil {
		return err
	}
	if tx == nil {
		return fmt.Errorf("kv-postgres: a transaction is required")
	}
	if tx.Tenant().Tenant() == "" {
		return kv.ErrTenantRequired
	}
	scope, err := v.scope()
	if err != nil {
		return err
	}
	return v.r.drv.As(tx, func(ctx context.Context) error {
		_, err := v.r.drv.Pgx(tx).Exec(ctx, `DELETE FROM entries WHERE scope = $1 AND key = $2`, scope, key)
		return err
	})
}

func (v *view) Sweep(ctx context.Context) (int, error) {
	leave, err := v.r.live()
	if err != nil {
		return 0, err
	}
	defer leave()
	return v.r.sweep(ctx)
}

func (v *view) Drained(ctx context.Context) (bool, error) { return v.r.drained(ctx) }
