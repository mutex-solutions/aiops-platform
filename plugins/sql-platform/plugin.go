// SPDX-License-Identifier: Apache-2.0

// Package sqlplatform is the sql-platform row of aiops-base, composed on the worker
// role only (03-c3-kernel.md:103; ADR-064 decisions 8 and 23). It provides
// platformSql on the platform login and migrationSql on the migration and
// role-admin logins. Each credential comes from its own config field, normally a
// ${file:...} reference resolved by config-refs. Pools open lazily so a row with no
// database call in its solo test still activates.
package sqlplatform

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loaderdef "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/sql-platform"

// Config is the row config of sql-platform: the connection strings of the three
// logins that only this row uses, and the site database's role prefix
// (ADR-064 decision 23).
type Config struct {
	PlatformDSN  string `json:"platformDsn" title:"Platform database connection" description:"Required connection string for the platform login." aiops:"secret"`
	MigrationDSN string `json:"migrationDsn" title:"Migration database connection" description:"Required connection string for the migration login." aiops:"secret"`
	RoleAdminDSN string `json:"roleAdminDsn" title:"Role administration database connection" description:"Required connection string for the login that manages database roles." aiops:"secret"`
	RolePrefix   string `json:"rolePrefix" title:"Database role prefix" description:"Prefix shared by the database roles for this site."`
}

// Plugin is the row. It injects moduleTable to resolve its caller's catalog and
// provides platformSql and migrationSql.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(launch.ModuleTableKey), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{sql.PlatformKey, driver.MigrationKey},
	Validate: validate,
	Apply:    apply,
})

func validate(cfg *Config) error {
	if err := driver.ValidateRolePrefix(cfg.RolePrefix); err != nil {
		return fmt.Errorf("rolePrefix: %w", err)
	}
	for name, dsn := range map[string]string{
		"platformDsn": cfg.PlatformDSN, "migrationDsn": cfg.MigrationDSN, "roleAdminDsn": cfg.RoleAdminDSN,
	} {
		if strings.TrimSpace(dsn) == "" {
			return fmt.Errorf("%s is required", name)
		}
		if _, err := pgxpool.ParseConfig(dsn); err != nil {
			return fmt.Errorf("%s is not a valid PostgreSQL connection string", name)
		}
	}
	return nil
}

type row struct {
	act     *kernel.Context
	cfg     Config
	modules launch.ModuleTable
	plans   driver.Plans
	took    metrics.Instrument

	mu     sync.Mutex
	pools  map[string]*pgxpool.Pool
	closed bool
}

func apply(c *kernel.Context, cfg *Config) error {
	r := &row{act: c, cfg: *cfg, modules: launch.ModuleTableKey.Of(c), pools: map[string]*pgxpool.Pool{},
		took: metrics.For(c).Histogram("aiops_sql_platform_seconds", "The time of a transaction of platformSql or migrationSql, with the work of its caller.", nil, "outcome")}
	if err := c.Effect("sql-platform pools", func() (kernel.Disposer, error) {
		return func(context.Context) error { r.close(); return nil }, nil
	}); err != nil {
		return err
	}
	if err := sql.PlatformKey.ProvideFor(c, func(caller *kernel.Context) sql.Platform {
		return &platformView{r: r, caller: caller}
	}); err != nil {
		return err
	}
	return driver.MigrationKey.ProvideFor(c, func(caller *kernel.Context) driver.MigrationSQL {
		return &migrationView{r: r, caller: caller}
	})
}

func (r *row) close() {
	r.mu.Lock()
	r.closed = true
	pools := r.pools
	r.pools = nil
	r.mu.Unlock()
	for _, p := range pools {
		p.Close()
	}
}

func (r *row) pool(ctx context.Context, which string) (*pgxpool.Pool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, kernel.ErrInactive
	}
	if p := r.pools[which]; p != nil {
		return p, nil
	}
	cfg, err := r.poolConfig(which)
	if err != nil {
		return nil, err
	}
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("sql-platform: %s pool: %w", which, err)
	}
	r.pools[which] = p
	return p, nil
}

// poolConfig returns the connection config of one of the three logins.
func (r *row) poolConfig(which string) (*pgxpool.Config, error) {
	var dsn string
	switch which {
	case "platform":
		dsn = r.cfg.PlatformDSN
	case "migration":
		dsn = r.cfg.MigrationDSN
	case "roleAdmin":
		dsn = r.cfg.RoleAdminDSN
	default:
		return nil, fmt.Errorf("sql-platform: unknown pool %q", which)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("sql-platform: parse %s dsn: %w", which, err)
	}
	return cfg, nil
}

// tx is the sql.Tx wrapper of platformSql. It has no tenant.
type tx struct {
	*driver.Identity
	pgx    pgx.Tx
	plan   func(context.Context) (*driver.Plan, error)
	after  []func()
	before []func()
}

var _ driver.Participant = (*tx)(nil)

func (t *tx) ExecOperation(ctx context.Context, desc sql.Descriptor, in any) (any, error) {
	schema, err := driver.Current(t)
	if err != nil {
		return nil, err
	}
	plan, err := t.plan(ctx)
	if err != nil {
		return nil, err
	}
	return plan.Execute(ctx, t.pgx, schema, tenants.Handle{}, desc, in)
}

func (t *tx) Tenant() tenants.Handle { return tenants.Handle{} }
func (t *tx) AfterCommit(fn func()) {
	if fn != nil {
		t.after = append(t.after, fn)
	}
}
func (t *tx) OnRollback(fn func()) {
	if fn != nil {
		t.before = append(t.before, fn)
	}
}

// hold takes a lease on this row and on caller until leave, for the whole of a call.
func (r *row) hold(ctx context.Context, caller *kernel.Context) (leave func(), err error) {
	row, ok := r.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	consumer, ok := caller.Enter()
	if !ok {
		row()
		return nil, kernel.ErrInactive
	}
	leave = func() { consumer(); row() }
	if err := ctx.Err(); err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

// run runs fn in a transaction of the login of that name, and commits when fn returns nil,
// under the leases of hold. The row and the caller arbitrate the commit as those of sql do:
// once one of them has begun to unload the transaction rolls back, and an unload that begins
// later returns only after the commit has ended (ADR-064 decision 25). The lease that ctx
// carries, if any, guards the whole of it (decision 9).
func (r *row) run(ctx context.Context, caller *kernel.Context, login string, fn func(pgx.Tx) error) (err error) {
	began, outcome := time.Now(), "error" // also when fn panics or ends its goroutine
	defer func() { r.took.Record(ctx, time.Since(began).Seconds(), outcome) }()
	p, err := r.pool(ctx, login)
	if err != nil {
		return err
	}
	start, err := p.Begin(ctx)
	if err != nil {
		return driver.KernelDB(err, nil)
	}
	committed := false
	defer func() { // also when fn panics or ends its goroutine
		if !committed {
			err = driver.KernelDB(err, start.Conn())
			_ = driver.Finish(ctx, start.Rollback) // after a COMMIT that failed it does nothing
		}
	}()
	if err := driver.Guard(ctx, start, r.act); err != nil {
		return err
	}
	if err := fn(start); err != nil {
		return err
	}
	if err := driver.Guard(ctx, nil, r.act); err != nil {
		return err
	}
	if r.act.Std().Err() != nil || caller.Std().Err() != nil {
		return kernel.ErrInactive
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := driver.Finish(ctx, start.Commit); err != nil {
		return err
	}
	committed, outcome = true, "ok"
	return nil
}

func rollback(t *tx) {
	for i := len(t.before) - 1; i >= 0; i-- {
		t.before[i]()
	}
}

type platformView struct {
	r      *row
	caller *kernel.Context
}

func (v *platformView) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	return v.platformInTx(ctx, false, fn)
}

func (v *platformView) PlatformTx(ctx context.Context, fn func(sql.Tx) error) error {
	return v.platformInTx(ctx, true, fn)
}

// platformInTx opens one tenant-less platformSql transaction: as the caller's
// own plugin role in its own schema for InTx, and as the platform role for
// PlatformTx (ADR-064 decisions 8 and 23). Both set the caller's schema on the
// transaction's search_path. The platform login is granted SET-only membership
// in the platform role by the bootstrap, and by the durable leader in each bound
// consumer's role, with that consumer's schema, and in the roles of the participants
// of jobs, events and audit, which join the transaction through sqlDriver.As (decision
// 23; ADR-065 decision 10); until the leader grants one, PostgreSQL refuses the SET and
// the call fails shut.
func (v *platformView) platformInTx(ctx context.Context, platformRole bool, fn func(sql.Tx) error) error {
	leave, err := v.r.hold(ctx, v.caller)
	if err != nil {
		return err
	}
	defer leave()
	info, ok := v.r.scopeOf(v.caller)
	if !ok {
		return fmt.Errorf("%w: caller has no module-table entry", sql.ErrCatalog)
	}
	schema, err := driver.DerivedName(info.ID)
	if err != nil {
		return err
	}
	role, err := driver.PluginRole(v.r.cfg.RolePrefix, info.ID)
	if platformRole {
		role, err = driver.BootstrapRole(v.r.cfg.RolePrefix, driver.PrincipalPlatformRole)
	}
	if err != nil {
		return err
	}
	t := &tx{}
	t.plan = func(ctx context.Context) (*driver.Plan, error) { return v.r.planOf(ctx, t.pgx, schema, info) }
	committed := false
	defer func() { // also when fn panics or ends its goroutine
		if !committed {
			rollback(t)
		}
	}()
	if err := v.r.run(ctx, v.caller, "platform", func(raw pgx.Tx) error {
		t.pgx, t.Identity = raw, driver.Identify(ctx, raw, true)
		if err := driver.Enter(t, role, schema, ""); err != nil {
			return err
		}
		if err := driver.Run(t, fn); err != nil {
			return err
		}
		_, err := driver.Current(t) // a participant may have left it under an unknown role
		return err
	}); err != nil {
		return err
	}
	committed = true
	for _, f := range t.after {
		f()
	}
	return nil
}

// Lock takes the lock on a connection of its own, which no pool holds. The lease leaves
// with this row and with the row that took it.
func (v *platformView) Lock(ctx context.Context, key int64) (sql.Lease, error) {
	cfg, err := v.r.poolConfig("platform")
	if err != nil {
		return nil, err
	}
	l, err := driver.TakeLease(ctx, cfg.ConnConfig, key, v.r.act, v.caller)
	if err != nil {
		return nil, driver.KernelDB(err, nil) // no typed nil in the interface
	}
	return l, nil
}

type migrationView struct {
	r      *row
	caller *kernel.Context
}

func (v *migrationView) RoleTx(ctx context.Context, fn func(pgx.Tx) error) error {
	leave, err := v.r.hold(ctx, v.caller)
	if err != nil {
		return err
	}
	defer leave()
	return v.r.run(ctx, v.caller, "roleAdmin", fn)
}

func (v *migrationView) MigrationTx(ctx context.Context, schema string, fn func(pgx.Tx) error) error {
	leave, err := v.r.hold(ctx, v.caller)
	if err != nil {
		return err
	}
	defer leave()
	if !regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`).MatchString(schema) {
		return fmt.Errorf("sql-platform: identifier %q is not a lowercase SQL identifier", schema)
	}
	owner, err := driver.BootstrapRole(v.r.cfg.RolePrefix, driver.PrincipalMigrationOwner)
	if err != nil {
		return err
	}
	return v.r.run(ctx, v.caller, "migration", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('role', $1, true), set_config('search_path', $2, true)", owner, quoteIdent(schema)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+quoteIdent(schema)); err != nil {
			return err
		}
		return fn(tx)
	})
}

func quoteIdent(s string) string { return pgx.Identifier{s}.Sanitize() }

func (r *row) scopeOf(caller *kernel.Context) (launch.ModuleInfo, bool) {
	if r.modules == nil || caller == nil {
		return launch.ModuleInfo{}, false
	}
	entry, ok := kernel.EntryOf(caller)
	if !ok {
		return launch.ModuleInfo{}, false
	}
	origin, _ := loaderdef.OriginScope.From(caller)
	return r.modules.Lookup(entry, origin)
}

type schemaEntry struct {
	Version        int
	CatalogDigest  string
	PlatformTables []string
}

func schemaOf(info launch.ModuleInfo) (schemaEntry, bool, error) {
	for _, raw := range info.Durable.Entries {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		kind, _ := m["kind"].(string)
		if kind != "schema" {
			continue
		}
		version, err := intValue(m["version"])
		if err != nil || version < 1 {
			return schemaEntry{}, false, fmt.Errorf("sql-platform: schema entry of %q has no positive version", info.ID)
		}
		e := schemaEntry{Version: version}
		if s, ok := m["catalog"].(string); ok {
			e.CatalogDigest = s
		}
		if rawTables, ok := m["platformTables"].([]any); ok {
			for _, t := range rawTables {
				if name, ok := t.(string); ok {
					e.PlatformTables = append(e.PlatformTables, name)
				}
			}
		}
		return e, true, nil
	}
	return schemaEntry{}, false, nil
}

func intValue(v any) (int, error) {
	switch n := v.(type) {
	case int:
		return n, nil
	case int64:
		return int(n), nil
	case float64:
		if n != float64(int(n)) {
			return 0, errors.New("not an integer")
		}
		return int(n), nil
	default:
		return 0, errors.New("not an integer")
	}
}

// planOf returns the plan of the caller's catalog. Its first use compiles it, checks its
// digest against the schema declaration and holds it to the applied schema (ADR-064
// decisions 20 and 21).
func (r *row) planOf(ctx context.Context, tx pgx.Tx, schema string, info launch.ModuleInfo) (*driver.Plan, error) {
	sc, has, err := schemaOf(info)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, fmt.Errorf("%w: module %q declares no schema", sql.ErrCatalog, info.ID)
	}
	catalog, ok := info.Durable.Catalog.(sql.Catalog)
	if !ok {
		return nil, fmt.Errorf("%w: module %q declares no operation catalog", sql.ErrCatalog, info.ID)
	}
	// This row reads no version, so its key is the declared one: durable has checked the
	// catalog in the transaction that applied it.
	return r.plans.Get(ctx, tx, schema, sc.Version, catalog, sc.CatalogDigest, sc.PlatformTables)
}
