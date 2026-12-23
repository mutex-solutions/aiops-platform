// SPDX-License-Identifier: Apache-2.0
package sqlfake

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	fake "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake/embedded"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type Engine string

const EngineDSN, EngineContainer, EngineEmbedded Engine = "dsn", "container", "embedded"

// ErrNoEngine is every failure to find or to start a server.
var ErrNoEngine = errors.New("sqlfake: no PostgreSQL engine; set AIOPS_TEST_DSN")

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

// Bundle is a throwaway database, and the fake of sql on it: before the first schema with the
// logins of the bootstrap alone, and then bound to the plugin that was provisioned last.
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
	d, err := fake.NewDatabase(ctx, src.dsn, c.random)
	if err != nil {
		return nil, errors.Join(err, stopSource(ctx, src))
	}
	b := &Bundle{Engine: src.engine, DSN: d.DSN, ServerDSN: d.ServerDSN, Database: d.Name, RolePrefix: d.RolePrefix}
	b.Fake, b.Plugin = fake.NewPostgres(b.DSN, b.RolePrefix, driver.SchemaSpec{}, nil)
	b.cleanup = func(cctx context.Context) error { return errors.Join(d.Drop(cctx), stopSource(cctx, src)) }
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

// For returns a bundle that holds what durable makes on a site for the plugin p, read from
// its Spec.Durable, with Fake and Plugin bound to p. The generated cycle test calls it.
func For(tb testing.TB, p kernel.Plugin, opts ...Option) *Bundle {
	tb.Helper()
	b := New(tb, opts...)
	q, err := requestOf(p)
	var version int
	if err == nil {
		_, version, err = b.ProvisionSchema(tb.Context(), q)
	}
	if err != nil {
		tb.Fatalf("sqlfake.For %s: %v", p.ID, err)
	}
	b.Fake.Version = version // that p declares
	return b
}

// requestOf derives the names, the roles and the sources of p as durable does (ADR-064
// decisions 8, 23 and 26).
func requestOf(p kernel.Plugin) (q SchemaRequest, err error) {
	if q.Name, err = driver.DerivedName(p.ID); err != nil {
		return q, err
	}
	d := plugin.DurableOf(p)
	for _, o := range d.DefinitionOwned {
		q.Owned = append(q.Owned, o.Namespace)
	}
	s := d.Schema
	if s == nil {
		return q, nil
	}
	q.Version, q.PlatformTables, q.Migrator, q.Catalog = s.Version, s.PlatformTables, s.Migrator, s.Catalog
	if s.Migrator == nil {
		q.Maintenance = slices.ContainsFunc(p.Inject, func(i kernel.Dep) bool { return i.Key().Name() == driver.DriverKey.Name() })
		for _, m := range s.Migrations {
			q.Migrations = append(q.Migrations, driver.Migration{Version: m.Version, Mark: driver.Mark(m.Kind), SQL: m.SQL})
		}
	}
	q.CatalogDigest, err = s.Catalog.Digest()
	return q, err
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
	if src.Version == 0 {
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
