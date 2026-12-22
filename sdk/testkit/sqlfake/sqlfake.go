// SPDX-License-Identifier: Apache-2.0
package sqlfake

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	fake "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake/embedded"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type Engine string

const EngineDSN, EngineContainer, EngineEmbedded Engine = "dsn", "container", "embedded"

var (
	ErrNoEngine = errors.New("sqlfake: no PostgreSQL engine; set AIOPS_TEST_DSN")
	dbnameRE    = regexp.MustCompile(`(^|\s)dbname=[^\s]*`)
)

type Container struct {
	DSN  string
	Stop func(context.Context) error
}
type Option func(*config)
type config struct {
	env       func(string) string
	runtime   func(context.Context) bool
	container func(context.Context) (Container, error)
	embedded  func(context.Context) (Container, error)
	random    io.Reader
}

func WithEnv(fn func(string) string) Option            { return func(c *config) { c.env = fn } }
func WithRuntime(fn func(context.Context) bool) Option { return func(c *config) { c.runtime = fn } }
func WithContainer(fn func(context.Context) (Container, error)) Option {
	return func(c *config) { c.container = fn }
}
func WithEmbedded(fn func(context.Context) (Container, error)) Option {
	return func(c *config) { c.embedded = fn }
}

type Bundle struct {
	Fake       *fake.Fake
	Plugin     kernel.Plugin
	Engine     Engine
	DSN        string
	ServerDSN  string
	Database   string
	RolePrefix string
	provision  sync.Mutex
	once       sync.Once
	cleanup    func(context.Context) error
	err        error
}

func (b *Bundle) Close(ctx context.Context) error {
	if b == nil {
		return nil
	}
	b.once.Do(func() { b.err = b.cleanup(ctx) })
	return b.err
}
func Open(ctx context.Context, opts ...Option) (*Bundle, error) {
	c := &config{env: os.Getenv, runtime: func(context.Context) bool { return false }, random: rand.Reader}
	c.container = func(context.Context) (Container, error) { return Container{}, errors.New("no container starter") }
	c.embedded = func(ctx context.Context) (Container, error) {
		dsn, stop, err := embedded.Start(ctx)
		return Container{DSN: dsn, Stop: stop}, err
	}
	for _, o := range opts {
		o(c)
	}
	src, err := selectSource(ctx, c)
	if err != nil {
		return nil, err
	}
	fail := func(ferr error) (*Bundle, error) { return nil, errors.Join(ferr, stopSource(ctx, src)) }
	database, prefix, err := drawNames(c.random)
	if err != nil {
		return fail(err)
	}
	dsn, err := createDatabase(ctx, src.dsn, database)
	if err != nil {
		return fail(err)
	}
	f, p := fake.New()
	b := &Bundle{Fake: f, Plugin: p, Engine: src.engine, DSN: dsn, ServerDSN: src.dsn, Database: database, RolePrefix: prefix}
	b.cleanup = func(cctx context.Context) error {
		return errors.Join(dropDatabase(cctx, src.dsn, database), dropRoles(cctx, src.dsn, prefix), stopSource(cctx, src))
	}
	return b, nil
}
func New(tb testing.TB, opts ...Option) *Bundle {
	tb.Helper()
	b, err := Open(tb.Context(), opts...)
	if err != nil {
		tb.Fatalf("sqlfake.New: %v", err)
	}
	tb.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := b.Close(ctx); err != nil {
			tb.Errorf("sqlfake.Close: %v", err)
		}
	})
	return b
}
func (b *Bundle) Role(kind driver.RoleKind, name string) (string, error) {
	return driver.RoleName(b.RolePrefix, kind, name)
}
func (b *Bundle) BootstrapRole(name string) (string, error) {
	return driver.BootstrapRole(b.RolePrefix, name)
}
func (b *Bundle) ParticipantRoles(name string) (plugin, maint string, err error) {
	if plugin, err = b.Role(driver.RoleKindPlugin, name); err != nil {
		return "", "", err
	}
	maint, err = b.Role(driver.RoleKindMaintenance, name)
	return plugin, maint, err
}

type SchemaRequest struct {
	Name           string
	Maintenance    bool
	PlatformTables []string
	Migrations     []driver.Migration
	Migrator       durable.Migrator // in place of Migrations, for the versions 1 to Version
	Version        int              // of Migrator
	Catalog        sql.Catalog
	CatalogDigest  string
	Owned          []durable.Namespace // of the definitions that the plugin provides, beside or in place of a schema
}

// ProvisionSchema makes what durable makes on a site for one plugin: its roles, its schema,
// and the namespaces of the definitions that it provides with its rights there, through the
// appliers that durable uses. It binds Fake and Plugin to them for subsequent mounts. A
// failed upgrade leaves the previous binding in place.
func (b *Bundle) ProvisionSchema(ctx context.Context, q SchemaRequest) (spec driver.SchemaSpec, ver int, err error) {
	b.provision.Lock()
	defer b.provision.Unlock()
	plugin, maintenance, err := b.ParticipantRoles(q.Name) // refuses a name that is no identifier
	if err != nil {
		return spec, 0, err
	}
	spec.Name, spec.Role, spec.PlatformTables = q.Name, plugin, q.PlatformTables
	var plan *driver.Plan
	if len(q.Catalog.Operations) != 0 {
		if plan, err = driver.Compile(q.Catalog, q.CatalogDigest, q.PlatformTables); err != nil {
			return spec, 0, err
		}
		if q.CatalogDigest, err = q.Catalog.Digest(); err != nil {
			return spec, 0, err
		}
	}
	roles := []string{plugin}
	if q.Maintenance || len(q.Owned) != 0 {
		roles, spec.MaintenanceRoles = append(roles, maintenance), []string{maintenance}
	}
	if err := fake.PrepareSchema(ctx, b.DSN, b.RolePrefix, spec, roles); err != nil {
		return spec, 0, fmt.Errorf("sqlfake: prepare schema %s: %w", q.Name, err)
	}
	src := driver.Source{Version: max(len(q.Migrations), q.Version), Digest: q.CatalogDigest, Files: q.Migrations, Migrator: q.Migrator}
	logins := fake.Logins{DSN: b.DSN, Prefix: b.RolePrefix}
	if src.Version == 0 && len(q.Owned) != 0 {
		spec.Name = "pg_catalog" // the search path of a plugin that has no schema of its own
	} else {
		begin := func(fn func(pgx.Tx) error) error { return logins.MigrationTx(ctx, spec.Name, fn) }
		if ver, _, err = driver.ApplySchema(ctx, driver.Checked(ctx, begin, spec, src, q.Catalog), spec, src); err != nil {
			return spec, 0, fmt.Errorf("sqlfake: apply schema %s: %w", q.Name, err)
		}
	}
	for _, ns := range q.Owned {
		_, err := driver.ApplyNamespace(ctx, logins, b.RolePrefix, ns)
		if err == nil {
			err = driver.GrantNamespace(ctx, logins, b.RolePrefix, ns, driver.Provider{Role: plugin, MaintenanceRole: maintenance})
		}
		if err != nil {
			return spec, 0, fmt.Errorf("sqlfake: namespace %s of %s: %w", ns.Name, q.Name, err)
		}
	}
	b.Fake, b.Plugin = fake.NewPostgres(b.DSN, b.RolePrefix, spec, plan)
	return spec, ver, nil
}

type source struct {
	engine Engine
	dsn    string
	stop   func(context.Context) error
}

func stopSource(ctx context.Context, s source) error {
	if s.stop != nil {
		return s.stop(ctx)
	}
	return nil
}

// selectSource takes the server of AIOPS_TEST_DSN, else a container where a runtime is
// present, else the embedded engine (ADR-064 decision 37).
func selectSource(ctx context.Context, c *config) (source, error) {
	if dsn := strings.TrimSpace(c.env("AIOPS_TEST_DSN")); dsn != "" {
		return source{engine: EngineDSN, dsn: dsn}, nil
	}
	engine, start := EngineEmbedded, c.embedded
	if c.runtime(ctx) {
		engine, start = EngineContainer, c.container
	}
	st, err := start(ctx)
	if err == nil && strings.TrimSpace(st.DSN) == "" {
		err = errors.Join(errors.New("it reported no DSN"), stopSource(ctx, source{stop: st.Stop}))
	}
	if err != nil {
		return source{}, fmt.Errorf("%w: the %s engine: %w", ErrNoEngine, engine, err)
	}
	return source{engine: engine, dsn: st.DSN, stop: st.Stop}, nil
}
func drawNames(r io.Reader) (string, string, error) {
	var b [14]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", "", fmt.Errorf("sqlfake: draw names: %w", err)
	}
	database, prefix := "aiops_sqlfake_"+hex.EncodeToString(b[:8]), "sf"+hex.EncodeToString(b[8:])+"_"
	return database, prefix, nil
}
func databaseDSN(dsn, database string) (string, error) {
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		u.Path = "/" + database
		return u.String(), nil
	}
	if !strings.Contains(dsn, "=") {
		return "", fmt.Errorf("sqlfake: %q is neither a postgres URL nor a keyword/value DSN", dsn)
	}
	if dbnameRE.MatchString(dsn) {
		return dbnameRE.ReplaceAllString(dsn, "${1}dbname="+database), nil
	}
	return dsn + " dbname=" + database, nil
}
func createDatabase(ctx context.Context, serverDSN, database string) (string, error) {
	conn, err := pgx.Connect(ctx, serverDSN)
	if err != nil {
		return "", fmt.Errorf("sqlfake: connect to the PostgreSQL server: %w", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{database}.Sanitize()); err != nil {
		return "", fmt.Errorf("sqlfake: create database %s: %w", database, err)
	}
	dsn, err := databaseDSN(serverDSN, database)
	if err != nil {
		return "", errors.Join(err, dropDatabase(ctx, serverDSN, database))
	}
	return dsn, nil
}
func dropDatabase(ctx context.Context, serverDSN, database string) error {
	conn, err := pgx.Connect(ctx, serverDSN)
	if err != nil {
		return fmt.Errorf("sqlfake: connect for cleanup: %w", err)
	}
	defer conn.Close(ctx)
	_, _ = conn.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, database)
	if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{database}.Sanitize()); err != nil {
		return fmt.Errorf("sqlfake: drop database %s: %w", database, err)
	}
	return nil
}
func dropRoles(ctx context.Context, serverDSN, prefix string) error {
	conn, err := pgx.Connect(ctx, serverDSN)
	if err != nil {
		return fmt.Errorf("sqlfake: connect for role cleanup: %w", err)
	}
	defer conn.Close(ctx)
	rows, _ := conn.Query(ctx, `SELECT rolname FROM pg_roles WHERE starts_with(rolname, $1) ORDER BY rolname`, prefix)
	roles, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("sqlfake: list roles of %s: %w", prefix, err)
	}
	var errs []error
	for _, role := range roles {
		if _, err := conn.Exec(ctx, "DROP ROLE IF EXISTS "+pgx.Identifier{role}.Sanitize()); err != nil {
			errs = append(errs, fmt.Errorf("sqlfake: drop role %s: %w", role, err))
		}
	}
	return errors.Join(errs...)
}
