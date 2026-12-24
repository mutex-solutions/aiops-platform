// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount makes a site for one case. It must fail, and not skip, with no database.
type Mount func(t *testing.T) Site

// Site is a throwaway database, and the provider of the four keys under test on it.
type Site struct {
	// DSN names a superuser on the database, and Server the same one on another database
	// of the server. The suite asserts and stops the database with them; no provider and no
	// module gets either.
	DSN, Server string
	// Prefix is the role prefix of the database (ADR-064 decision 23).
	Prefix string
	// Provision makes what the durable leader makes for m: its plugin role, its maintenance
	// role and its schema at the version of its last file. The suite calls it again with
	// more files to apply a later version.
	Provision func(t *testing.T, m Module) error
	// Mount mounts consumer as the plugin m beside the provider, and does not wait for it.
	Mount func(t *testing.T, m Module, consumer kernel.Plugin) Mounted
	// View, when set, is laid over the sql view of each consumer. A test of a bound view runs
	// the suite through it.
	View func(sql.DB) sql.DB
}

// Mounted is a mounted consumer and the fibers that provide the four keys to it.
type Mounted struct {
	Root      *kernel.Root
	Providers []*kernel.Fiber
	Consumer  *kernel.Fiber
}

// Module is the first-party plugin aiops/<Name>, whose schema and roles are named Name.
type Module struct {
	Name           string
	Files          []string // the SQL of each version, from 1
	Version        int      // the declared version
	PlatformTables []string
	Catalog        sql.Catalog
}

// Migrations returns the files of m in the form of the migration applier.
func (m Module) Migrations() []driver.Migration {
	var out []driver.Migration
	for i, src := range m.Files {
		out = append(out, driver.Migration{Version: i + 1, Mark: driver.Expand, Name: fmt.Sprintf("%04d_expand_suite.sql", i+1), SQL: src})
	}
	return out
}

type (
	entry struct {
		ID   string `sql:"id"`
		Note string `sql:"note"`
	}
	entryKey struct {
		ID string `sql:"id"`
	}
	entryNote struct {
		Note string `sql:"note"`
	}
	budget struct {
		ID   string `sql:"id"`
		Used int64  `sql:"used"`
		Cap  int64  `sql:"cap"`
	}
	spend struct {
		ID   string `sql:"id"`
		Used int64  `sql:"used"`
	}
	nothing struct{}
	// tally is an entry whose note is a number, for a second plugin with tables of the
	// same names.
	tally struct {
		ID   string `sql:"id"`
		Note int64  `sql:"note"`
	}
)

// The catalog has every kind of operation, and one table of each sort.
var (
	putEntry     = sql.Insert[entry, entry]("put_entry", "entries")
	upsertEntry  = sql.Upsert[entry, entry]("upsert_entry", "entries", []string{"id"})
	getEntry     = sql.Get[entryKey, entry]("get_entry", "entries", []string{"id"})
	updateEntry  = sql.Update[entry, entry]("update_entry", "entries", []string{"id"}, []string{"note"})
	deleteEntry  = sql.Delete[entryKey, nothing]("delete_entry", "entries", []string{"id"})
	listEntries  = sql.List[entryNote, entry]("list_entries", "entries", []sql.Filter{{Column: "note", Op: sql.FilterEqual}}, []sql.Order{{Column: "id"}}, 100)
	countEntries = sql.Count[entryNote]("count_entries", "entries", []sql.Filter{{Column: "note", Op: sql.FilterEqual}})
	putBudget    = sql.Insert[budget, budget]("put_budget", "budgets")
	getBudget    = sql.Get[entryKey, budget]("get_budget", "budgets", []string{"id"})
	spendBudget  = sql.GuardedUpdate[spend, budget]("spend_budget", "budgets", []string{"id"}, sql.Guard{Column: "used", Bound: "cap"})
	putPlan      = sql.Insert[entry, entry]("put_plan", "plans")

	ledger = Module{Name: "ledger", Version: Version, PlatformTables: []string{"plans"},
		Files: []string{
			"CREATE TABLE entries (tenant_id text NOT NULL, id text NOT NULL, note text NOT NULL, PRIMARY KEY (tenant_id, id))",
			"CREATE TABLE budgets (tenant_id text NOT NULL, id text NOT NULL, used bigint NOT NULL, cap bigint NOT NULL, PRIMARY KEY (tenant_id, id))",
			"CREATE TABLE plans (id text PRIMARY KEY, note text NOT NULL)",
		},
		Catalog: sql.Catalog{Operations: []sql.OperationDecl{putEntry, upsertEntry, getEntry, updateEntry, deleteEntry,
			listEntries, countEntries, putBudget, getBudget, spendBudget, putPlan}}}

	tallyEntry = sql.Insert[tally, tally]("put_entry", "entries")
	tallyPlan  = sql.Insert[tally, tally]("put_plan", "plans")
	tallies    = Module{Name: "tallies", Version: 1, PlatformTables: []string{"plans"},
		Files: []string{"CREATE TABLE entries (tenant_id text NOT NULL, id text NOT NULL, note bigint NOT NULL, PRIMARY KEY (tenant_id, id));" +
			"CREATE TABLE plans (id text PRIMARY KEY, note bigint NOT NULL)"},
		Catalog: sql.Catalog{Operations: []sql.OperationDecl{tallyEntry, tallyPlan}}}
)

// at returns m as its version v was: the files up to it, and the operations on the tables
// that they create. A catalog is checked against the schema that a version leaves.
func (m Module) at(v int) Module {
	files := strings.Join(m.Files[:v], ";")
	ops := m.Catalog.Operations
	m.Files, m.Version, m.Catalog.Operations = m.Files[:v], v, nil
	for _, op := range ops {
		d, err := op.(interface {
			Descriptor() (sql.Descriptor, error)
		}).Descriptor()
		if err == nil && strings.Contains(files, "CREATE TABLE "+d.Table+" ") {
			m.Catalog.Operations = append(m.Catalog.Operations, op)
		}
	}
	return m
}

// named returns the ledger as another plugin, with its own schema and roles.
func (m Module) named(name string) Module { m.Name = name; return m }

const (
	patience = 20 * time.Second // for what must happen
	denied   = "42501"          // insufficient_privilege
)

// user is one consumer of the four keys, and what the suite knows of it.
type user struct {
	t         *testing.T
	site      Site
	schema    string
	plugin    kernel.Plugin
	root      *kernel.Root
	providers []*kernel.Fiber
	fiber     *kernel.Fiber
	applied   int
	mint      tenants.Mint
	last      func(context.Context) // runs in the disposer of the consumer

	c         *kernel.Context
	db        sql.DB
	platform  sql.Platform
	drv       driver.Driver
	migration driver.MigrationSQL
}

// newUser returns a consumer that is not mounted, and mints handles on a kernel of its own.
func newUser(t *testing.T, id string) *user {
	t.Helper()
	u := &user{t: t}
	u.plugin = kernel.Define(kernel.Plugin{ID: id,
		Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(sql.PlatformKey), kernel.Need(driver.DriverKey), kernel.Need(driver.MigrationKey)},
		Apply: func(c *kernel.Context, _ any) error {
			u.applied++
			u.c, u.db, u.platform = c, sql.Key.Of(c), sql.PlatformKey.Of(c)
			u.drv, u.migration = driver.DriverKey.Of(c), driver.MigrationKey.Of(c)
			if u.site.View != nil {
				u.db = u.site.View(u.db)
			}
			c.Defer("conformance: the last call", func(ctx context.Context) error {
				if u.last != nil {
					u.last(ctx)
				}
				return nil
			})
			return nil
		}})
	minter := kernel.Define(kernel.Plugin{ID: "conformance/tenant-mint", Provides: []kernel.AnyKey{tenants.MintKey}, Apply: func(c *kernel.Context, _ any) error { return tenants.ProvideMint(c) }})
	user := kernel.Define(kernel.Plugin{ID: "conformance/tenant-user", Inject: []kernel.Dep{kernel.Need(tenants.MintKey)}, Apply: func(c *kernel.Context, _ any) error { u.mint = tenants.MintKey.Of(c); return nil }})
	only := func(p kernel.Plugin) kernel.Bindings { return kernel.Bindings{tenants.MintKey: {p}} }
	root := deftest.Bound(t, deftest.Config(only(minter), only(user)))
	deftest.Active(t, root.Plugin(minter, nil))
	deftest.Active(t, root.Plugin(user, nil))
	return u
}

// open provisions m and mounts a consumer as m, ACTIVE.
func (s Site) open(t *testing.T, m Module) *user {
	t.Helper()
	if err := s.Provision(t, m); err != nil {
		t.Fatalf("provision %s: %v", m.Name, err)
	}
	u := s.mount(t, m)
	u.waitState(kernel.Active)
	return u
}

func (s Site) mount(t *testing.T, m Module) *user {
	t.Helper()
	u := newUser(t, "aiops/"+m.Name)
	u.site, u.schema = s, m.Name
	on := s.Mount(t, m, u.plugin)
	u.root, u.providers, u.fiber = on.Root, on.Providers, on.Consumer
	return u
}

func (u *user) state() kernel.State {
	u.t.Helper()
	st, err := u.fiber.State(context.Background())
	if err != nil {
		u.t.Fatalf("%s: %v", u.schema, err)
	}
	return st
}

func (u *user) waitState(want kernel.State) {
	u.t.Helper()
	until(u.t, u.schema+" "+string(want), func() bool { return u.state() == want })
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(patience); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not reached: %s", what)
		}
	}
}

// release disposes every fiber that provides one of the four keys.
func (u *user) release() {
	u.t.Helper()
	for _, f := range u.providers {
		deftest.Dispose(u.t, u.root, f)
	}
}

// as returns the context of a call under the handle of tenant.
func (u *user) as(tenant string) context.Context {
	u.t.Helper()
	h, err := u.mint.Mint(tenant)
	if err != nil {
		u.t.Fatalf("Mint(%q): %v", tenant, err)
	}
	return tenants.With(u.t.Context(), h)
}

func (u *user) lock(ctx context.Context, key int64) sql.Lease {
	u.t.Helper()
	l, err := u.platform.Lock(ctx, key)
	if err != nil {
		u.t.Fatalf("Lock: %v", err)
	}
	return l
}

func ended(l sql.Lease) bool {
	select {
	case <-l.Done():
		return true
	default:
		return false
	}
}

// opener is a method that runs a transaction.
type opener = func(context.Context, func(sql.Tx) error) error

// calls has one call of each method of the four views.
func (u *user) calls() map[string]func(context.Context) error {
	tx := func(open opener) func(context.Context) error {
		return func(ctx context.Context) error { return open(ctx, func(sql.Tx) error { return nil }) }
	}
	return map[string]func(context.Context) error{
		"sql InTx": tx(u.db.InTx), "platformSql InTx": tx(u.platform.InTx), "platformSql PlatformTx": tx(u.platform.PlatformTx),
		"sqlDriver InTx": tx(u.drv.InTx), "sqlDriver Maintain": tx(u.drv.Maintain),
		"sql SchemaVersion": func(ctx context.Context) error { _, err := u.db.SchemaVersion(ctx); return err },
		"platformSql Lock": func(ctx context.Context) error {
			l, err := u.platform.Lock(ctx, 1)
			if err == nil {
				err = l.Release(ctx)
			}
			return err
		},
		"sqlDriver Pool": func(ctx context.Context) error {
			p, err := u.drv.Pool(ctx)
			if err == nil {
				err = p.Ping(ctx)
			}
			return err
		},
		"sqlDriver Listen": func(ctx context.Context) error {
			l, err := u.drv.Listen(ctx, "suite_bell")
			if err == nil {
				err = l.Close(ctx)
			}
			return err
		},
		"migrationSql RoleTx": func(ctx context.Context) error {
			return u.migration.RoleTx(ctx, func(pgx.Tx) error { return nil })
		},
		"migrationSql MigrationTx": func(ctx context.Context) error {
			return u.migration.MigrationTx(ctx, "ledger", func(pgx.Tx) error { return nil })
		},
	}
}

// do runs one typed operation in a transaction of its own.
func do[In, Out any](ctx context.Context, open opener, op sql.Operation[In, Out], in In) (out Out, err error) {
	err = open(ctx, func(tx sql.Tx) (err error) {
		out, err = sql.Exec(ctx, tx, op, in)
		return err
	})
	return out, err
}

func (u *user) put(ctx context.Context, id string) {
	u.t.Helper()
	if _, err := do(ctx, u.db.InTx, putEntry, entry{ID: id, Note: "n"}); err != nil {
		u.t.Fatalf("put %s: %v", id, err)
	}
}

// query reads one row as the superuser, on a connection of its own.
func (s Site) query(t *testing.T, q string, args []any, dest ...any) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, s.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if err := conn.QueryRow(ctx, q, args...).Scan(dest...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func (s Site) count(t *testing.T, table string) (n int) {
	t.Helper()
	s.query(t, "SELECT count(*) FROM "+table, nil, &n)
	return n
}

// role returns the quoted name of a role of the site.
func (s Site) role(t *testing.T, kind driver.RoleKind, name string) string {
	t.Helper()
	r, err := driver.RoleName(s.Prefix, kind, name)
	if err != nil {
		t.Fatal(err)
	}
	return pgx.Identifier{r}.Sanitize()
}

// tryRaw runs the statements on tx and returns the SQLSTATE of the first that fails, or
// "". A savepoint undoes them all, a change of role included.
func tryRaw(ctx context.Context, tx pgx.Tx, stmts ...string) (code string, err error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, sp.Rollback(ctx)) }()
	for _, st := range stmts {
		if _, xerr := sp.Exec(ctx, st); xerr != nil {
			var pg *pgconn.PgError
			if !errors.As(xerr, &pg) {
				return "", xerr
			}
			return pg.Code, nil
		}
	}
	return "", nil
}

// refused reports each group of statements that PostgreSQL does not refuse for want of a
// right, so what the providers check before it does not count.
func refused(ctx context.Context, t *testing.T, who string, tx pgx.Tx, groups ...[]string) error {
	t.Helper()
	for _, stmts := range groups {
		code, err := tryRaw(ctx, tx, stmts...)
		if err != nil {
			return err
		}
		if code != denied {
			t.Errorf("%s: %q ended with SQLSTATE %q, want %s", who, stmts, code, denied)
		}
	}
	return nil
}
