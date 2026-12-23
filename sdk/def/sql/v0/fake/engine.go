// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func quote(s string) string { return pgx.Identifier{s}.Sanitize() }

// PrepareSchema runs the bootstrap on a new database, and makes roles as durable makes them
// on a site: as the role-admin login, which then may grant and drop them. Never run
// migration files in the setup session, even after switching its current role.
func PrepareSchema(ctx context.Context, dsn, prefix string, spec driver.SchemaSpec, roles []string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		return prepareRoles(ctx, tx, prefix, spec, roles)
	})
}

func prepareRoles(ctx context.Context, tx pgx.Tx, prefix string, spec driver.SchemaSpec, roles []string) error {
	owner, err := driver.BootstrapRole(prefix, driver.PrincipalMigrationOwner)
	if err != nil {
		return err
	}
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname=$1)", owner).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if err := driver.Bootstrap(ctx, tx, prefix); err != nil {
			return err
		}
	}
	admin, _ := driver.BootstrapRole(prefix, driver.PrincipalRoleAdmin)
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+quote(admin)); err != nil {
		return err
	}
	runtime, _ := driver.BootstrapRole(prefix, driver.PrincipalRuntimeLogin)
	platform, _ := driver.BootstrapRole(prefix, driver.PrincipalPlatformLogin)
	for _, role := range roles {
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname=$1)", role).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec(ctx, "CREATE ROLE "+quote(role)+" NOLOGIN NOINHERIT NOBYPASSRLS"); err != nil {
				return err
			}
		}
		to := quote(runtime)
		if role == spec.Role {
			to += ", " + quote(platform)
		}
		if _, err := tx.Exec(ctx, "GRANT "+quote(role)+" TO "+to+" WITH INHERIT FALSE, SET TRUE, ADMIN FALSE"); err != nil {
			return err
		}
	}
	return nil
}

var identifier = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

func enterSchema(ctx context.Context, tx pgx.Tx, owner, schema string) error {
	if !identifier.MatchString(schema) {
		return driver.ErrMigration
	}
	_, err := tx.Exec(ctx, "SET LOCAL ROLE "+quote(owner)+"; CREATE SCHEMA IF NOT EXISTS "+quote(schema)+"; SET LOCAL search_path = "+quote(schema))
	return err
}

// Logins is the migrationSql of a provisioned instance outside a kernel, on a connection
// of its own for each transaction: a role transaction runs as the role-admin login, and a
// migration transaction as the migration login under the non-login owner.
type Logins struct{ DSN, Prefix string }

var _ driver.MigrationSQL = Logins{}

func (l Logins) RoleTx(ctx context.Context, fn func(pgx.Tx) error) error {
	return l.as(ctx, driver.PrincipalRoleAdmin, fn)
}

func (l Logins) MigrationTx(ctx context.Context, schema string, fn func(pgx.Tx) error) error {
	owner, err := driver.BootstrapRole(l.Prefix, driver.PrincipalMigrationOwner)
	if err != nil {
		return err
	}
	return l.as(ctx, driver.PrincipalMigrationLogin, func(tx pgx.Tx) error {
		if err := enterSchema(ctx, tx, owner, schema); err != nil {
			return err
		}
		return fn(tx)
	})
}

func (l Logins) as(ctx context.Context, principal string, fn func(pgx.Tx) error) error {
	cfg, err := pgx.ParseConfig(l.DSN)
	if err != nil {
		return err
	}
	if cfg.User, err = driver.BootstrapRole(l.Prefix, principal); err != nil {
		return err
	}
	cfg.Password = ""
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	return pgx.BeginFunc(ctx, conn, fn)
}

type engine struct {
	plan                                               *driver.Plan
	dsn, prefix                                        string
	spec                                               driver.SchemaSpec
	pool, maintenance, own, platform, admin, migration *pgxpool.Pool

	last *atomic.Int64 // the version that the database gave last
}

// NewPostgres binds a fake to one provisioned schema. The setup DSN is never
// exposed through the driver pool. Each activation owns its own login pools. With the zero
// spec the database has the logins of the bootstrap alone.
func NewPostgres(dsn, prefix string, spec driver.SchemaSpec, plan *driver.Plan) (*Fake, kernel.Plugin) {
	spec.PlatformTables = slices.Clone(spec.PlatformTables)
	return provider(&Fake{engine: &engine{dsn: dsn, prefix: prefix, spec: spec, plan: plan}})
}

func (e engine) open(c *kernel.Context) (*engine, error) {
	maintenance := "" // for a participant alone
	if len(e.spec.MaintenanceRoles) != 0 {
		maintenance = e.spec.MaintenanceRoles[0]
	}
	platform, err := driver.BootstrapRole(e.prefix, driver.PrincipalPlatformRole)
	if err != nil {
		return nil, err
	}
	if e.spec.Name == "" { // nobody provisioned the database, so it may be new
		if err := PrepareSchema(c.Std(), e.dsn, e.prefix, e.spec, nil); err != nil {
			return nil, err
		}
	}
	e.last = &atomic.Int64{}
	for _, target := range []struct {
		pool        **pgxpool.Pool
		login, role string
	}{
		{&e.pool, driver.PrincipalRuntimeLogin, e.spec.Role},
		{&e.maintenance, driver.PrincipalRuntimeLogin, maintenance},
		{&e.own, driver.PrincipalPlatformLogin, e.spec.Role},
		{&e.platform, driver.PrincipalPlatformLogin, platform},
		{&e.admin, driver.PrincipalRoleAdmin, ""},
		{&e.migration, driver.PrincipalMigrationLogin, ""},
	} {
		if target.pool == &e.maintenance && target.role == "" {
			continue
		}
		cfg, err := pgxpool.ParseConfig(e.dsn)
		if err != nil {
			return nil, err
		}
		// pgx sizes a pool by the CPUs of the machine, and the suites of many packages share
		// one test server of 100 connections.
		cfg.MaxConns = min(cfg.MaxConns, 4)
		cfg.ConnConfig.User, err = driver.BootstrapRole(e.prefix, target.login)
		if err != nil {
			return nil, err
		}
		cfg.ConnConfig.Password = ""
		if target.role != "" {
			cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
				_, err := conn.Exec(ctx, "SET ROLE "+quote(target.role)+"; SET search_path = "+quote(e.spec.Name))
				return err
			}
		}
		p, err := pgxpool.NewWithConfig(c.Std(), cfg)
		if err != nil {
			return nil, err
		}
		*target.pool = p
		c.Defer("sql fake pool "+target.login+":"+target.role, func(context.Context) error { p.Close(); return nil })
	}
	return &e, nil
}

func (e *engine) migrate(ctx context.Context, schema string, fn func(pgx.Tx) error) error {
	owner, err := driver.BootstrapRole(e.prefix, driver.PrincipalMigrationOwner)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, e.migration, func(raw pgx.Tx) error {
		if err := enterSchema(ctx, raw, owner, schema); err != nil {
			return err
		}
		return fn(raw)
	})
}

func (e *engine) version(ctx context.Context) (version int, err error) {
	if e.spec.Name == "" {
		return 0, nil
	}
	q, err := driver.ReadVersionSQL(e.spec.Name)
	if err != nil {
		return 0, err
	}
	var digest string
	err = e.pool.QueryRow(ctx, q).Scan(&version, &digest)
	return version, err
}

// reached reports whether the schema has the declared version. As in sql-postgres, a read
// that the database does not answer keeps the last answer.
func (e *engine) reached(ctx context.Context, declared int) bool {
	if declared == 0 {
		return true
	}
	v, err := e.version(ctx)
	var pg *pgconn.PgError
	if err == nil || errors.Is(err, pgx.ErrNoRows) || errors.As(err, &pg) && slices.Contains([]string{"3F000", "42P01", "42501"}, pg.Code) {
		e.last.Store(int64(v))
	}
	return e.last.Load() >= int64(declared)
}

func (e *engine) run(ctx context.Context, pool *pgxpool.Pool, h tenants.Handle, fn func(sql.Tx) error, owners ...*kernel.Context) error {
	leave, err := enter(owners)
	if err != nil {
		return err
	}
	defer leave()
	if pool == nil {
		return errors.New("sql fake: no maintenance role for this schema")
	}
	raw, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	t := &tx{e: e, raw: raw, ctx: ctx, schema: e.spec.Name, tenant: h}
	committed := false
	defer func() {
		if !committed {
			_ = driver.Finish(ctx, raw.Rollback)
		}
		t.finish(committed)
	}()
	if _, err := raw.Exec(ctx, "SELECT set_config($1, $2, true)", driver.TenantSetting, h.Tenant()); err != nil {
		return err
	}
	if err := fn(t); err != nil {
		return err
	}
	if err := errors.Join(t.admit(owners), ctx.Err()); err != nil {
		return err
	}
	if err := driver.Finish(ctx, raw.Commit); err != nil {
		return err
	}
	committed = true
	return nil
}

const setIdentity = "SELECT set_config('role', $1, true), set_config('search_path', $2, true)"

// as gives the transaction to the participant e and back, whichever way fn ends. Without
// the way back nobody knows the role, so the transaction is broken for good.
func (e *engine) as(t *tx, fn func(context.Context) error) (err error) {
	if t.broken != nil {
		return t.broken
	}
	var role, path string
	if err := t.raw.QueryRow(t.ctx, "SELECT current_user, current_setting('search_path')").Scan(&role, &path); err != nil {
		return err
	}
	defer func(schema string) {
		t.schema = schema
		if _, back := t.raw.Exec(t.ctx, setIdentity, role, path); back != nil {
			t.broken = fmt.Errorf("sql fake: the role of the transaction is unknown: %w", back)
			err = errors.Join(err, back)
		}
	}(t.schema)
	if _, err := t.raw.Exec(t.ctx, setIdentity, e.spec.Role, quote(e.spec.Name)); err != nil {
		return err
	}
	t.schema = e.spec.Name
	return fn(t.ctx)
}

// listen opens a connection of its own under the plugin's role, which no pool ever holds.
func (e *engine) listen(ctx context.Context, channel string, owners ...*kernel.Context) (driver.Listener, error) {
	if !identifier.MatchString(channel) {
		return nil, errors.New("sql fake: invalid channel")
	}
	s, err := driver.OpenDedicated(ctx, e.pool.Config().ConnConfig, func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET ROLE "+quote(e.spec.Role)+"; LISTEN "+quote(channel))
		return err
	}, owners...)
	if err != nil {
		return nil, err // no typed nil in the interface
	}
	return s, nil
}
