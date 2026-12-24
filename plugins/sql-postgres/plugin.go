// SPDX-License-Identifier: Apache-2.0

// Package sqlpostgres is the sql-postgres row of aiops-base: the PostgreSQL 16
// provider of the sql and sqlDriver keys (03-c3-kernel.md:102; ADR-064 decision 8).
// It connects as the runtime login named by its config, opens pools lazily, runs
// every caller transaction under forced row-level security, the caller's own role
// and the tenant of the call's handle, and serves the participants' own
// transactions, pools, listeners and maintenance role through sqlDriver.
//
// The declaration of a caller is read from moduleTable; a view waits until the database
// says that what it declares is there: sql for the schema at its version, sqlDriver for the
// roles and the definition-owned namespaces as well. When the schema version channel
// reports a change, the row asks for the availability check of both keys again through
// availabilityRecheck. A database that gives no answer changes none (decision 8).
package sqlpostgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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
const ID = "aiops/sql-postgres"

// Config is the row config of sql-postgres. DSN is the PostgreSQL connection
// string of the runtime login, normally a ${file:...} reference resolved by
// config-refs; RolePrefix is the site database's role prefix of
// [a-z][a-z0-9]*_ of at most 15 bytes (ADR-064 decision 23).
type Config struct {
	DSN        string `json:"dsn"`
	RolePrefix string `json:"rolePrefix"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(launch.ModuleTableKey), kernel.Need(launch.AvailabilityRecheckKey), kernel.Need(kernel.LoggerKey),
		kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{sql.Key, driver.DriverKey},
	Validate: validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		r := newRow(c, *cfg)
		r.read = r.readFacts
		return r.apply()
	},
})

func validate(cfg *Config) error {
	if strings.TrimSpace(cfg.DSN) == "" {
		return errors.New("dsn is required")
	}
	if _, err := pgxpool.ParseConfig(cfg.DSN); err != nil {
		return errors.New("dsn is not a valid PostgreSQL connection string")
	}
	if err := driver.ValidateRolePrefix(cfg.RolePrefix); err != nil {
		return fmt.Errorf("rolePrefix: %w", err)
	}
	return nil
}

// SchemaEntry is the schema declaration of one module read from moduleTable.
type SchemaEntry struct {
	Version        int
	CatalogDigest  string
	PlatformTables []string
	Migrator       bool // a library's migrator makes it, and no maintenance role reaches it
}

// SchemaOf reads the schema declaration from a module-table answer. ok is false
// when the module declares no schema.
func SchemaOf(info launch.ModuleInfo) (SchemaEntry, bool, error) {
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
			return SchemaEntry{}, false, fmt.Errorf("sql-postgres: schema entry of %q has no positive version", info.ID)
		}
		e := SchemaEntry{Version: version}
		e.Migrator, _ = m["migrator"].(bool)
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
	return SchemaEntry{}, false, nil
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

// owned is a definition-owned namespace that a provider declares, with the name and the
// version that its definition fixes (ADR-064 decision 26).
type owned struct {
	Name    string
	Version int
}

// ownedOf reads the definition-owned namespaces of a module-table answer.
func ownedOf(info launch.ModuleInfo) ([]owned, error) {
	var out []owned
	for _, raw := range info.Durable.Entries {
		m, _ := raw.(map[string]any)
		if kind, _ := m["kind"].(string); kind != "definitionOwned" {
			continue
		}
		name, _ := m["name"].(string)
		version, err := intValue(m["version"])
		if err != nil || version < 1 || name == "" {
			return nil, fmt.Errorf("sql-postgres: definitionOwned entry of %q has no name or no positive version", info.ID)
		}
		out = append(out, owned{name, version})
	}
	return out, nil
}

// need is what the declaration of a caller asks of the database.
type need struct {
	id, name          string // the plugin id, and the name derived from it
	role, maintenance string // no maintenance role without a namespace of its own
	schema            *SchemaEntry
	catalog           *sql.Catalog
	owned             []owned
	pool              string // of its transactions
}

// A transaction takes its connection from runtimePool, but for those of a plugin that
// provides jobs, kv, limiter or secrets, which have callsPool. A consumer calls these in a
// transaction of its own, whose connection it holds: with one pool, as many such callers as
// it has connections would each wait for a second one, and nobody would give one back. None
// of these providers opens one transaction in another, so callsPool never waits for itself.
const runtimePool, callsPool = "runtime", "calls"

func calledInTx(key string) bool {
	return key == "jobs" || key == "kv" || key == "limiter" || key == "secrets"
}

func needOf(prefix string, info launch.ModuleInfo) (n need, err error) {
	n.id, n.pool = info.ID, runtimePool
	if slices.ContainsFunc(info.Provides, calledInTx) {
		n.pool = callsPool
	}
	if n.name, err = driver.DerivedName(info.ID); err != nil {
		return n, err
	}
	if n.role, err = driver.PluginRole(prefix, info.ID); err != nil {
		return n, err
	}
	sc, has, err := SchemaOf(info)
	if err != nil {
		return n, err
	}
	if has {
		n.schema = &sc
	}
	if c, ok := info.Durable.Catalog.(sql.Catalog); ok {
		n.catalog = &c
	}
	if n.owned, err = ownedOf(info); err != nil {
		return n, err
	}
	// The rule by which the durable leader makes the role (ADR-064 decisions 8 and 23).
	if has && !sc.Migrator || len(n.owned) != 0 {
		n.maintenance, err = driver.MaintenanceRole(prefix, info.ID)
	}
	return n, err
}

// schemaName is the schema that the caller's statements run in, "" for a caller without one.
func (n need) schemaName() string {
	if n.schema == nil {
		return ""
	}
	return n.name
}

// facts is what the database said of one plugin.
type facts struct {
	plugin, maintenance bool   // the role exists, and the runtime login may set it
	version             int    // of the plugin's schema, 0 for none
	owned               bool   // each definition-owned namespace has its version and the grants
	refused             string // why the catalog cannot run on that version, or ""
}

func servesSQL(n need, f facts) bool {
	return n.schema != nil && f.version >= n.schema.Version && f.refused == ""
}

func servesDriver(n need, f facts) bool {
	return f.plugin && (n.maintenance == "" || f.maintenance) && f.owned && (n.schema == nil || servesSQL(n, f))
}

// lacks says what of n the database does not have, for the operator: the names are those that
// the leader makes under the rolePrefix of its own row.
func lacks(n need, f facts) string {
	const makes = "; the durable leader, a process of the role worker, makes it under the rolePrefix of the row durable"
	switch {
	case f.refused != "":
		return f.refused
	case !f.plugin:
		return fmt.Sprintf("the database has no role %q that the runtime login may set", n.role) + makes
	case n.maintenance != "" && !f.maintenance:
		return fmt.Sprintf("the database has no role %q that the runtime login may set", n.maintenance) + makes
	case !f.owned:
		return fmt.Sprintf("the role %q lacks a namespace of %v, or the grants on it", n.role, n.owned) + makes
	case n.schema == nil:
		return "the plugin declares no schema, which sql needs"
	}
	return fmt.Sprintf("the schema %q is at version %d, and the plugin needs %d", n.name, f.version, n.schema.Version) + makes
}

// row is one activation of the row, shared by its sql and sqlDriver views.
type row struct {
	act     *kernel.Context
	cfg     Config
	modules launch.ModuleTable
	recheck launch.AvailabilityRecheck
	log     *slog.Logger
	read    func(context.Context, need) (facts, error)
	plans   driver.Plans
	retry   chan struct{} // unanswered holds a question
	took    metrics.Instrument

	mu         sync.Mutex
	pools      map[string]*pgxpool.Pool
	closed     bool
	known      map[string]facts // the last answer of the database, by plugin id
	unanswered map[string]question
	withheld   map[[2]string]string // why a key is withheld from a plugin, by the id and the key
	down       bool                 // the log says that the database gives no answer
	open       map[*running]struct{}
}

// running is a transaction that holds a lease on its owners.
type running struct {
	owners  []*kernel.Context
	unloads time.Time // when an owner was seen to unload, zero before that
	end     func()    // ends each wait of the transaction, whatever context it is under
}

// unloadGrace is how long a transaction may go on once one of its owners unloads: a
// database that does not answer would hold the unload past its drain deadline.
const unloadGrace = 3 * time.Second

// endLeft ends the transactions whose owners have unloaded for longer than the grace, until
// the row has unloaded itself.
func (r *row) endLeft(std context.Context) error {
	tick := time.NewTicker(unloadGrace / 20)
	defer tick.Stop()
	for ends := std.Done(); ; {
		select {
		case <-tick.C:
		case <-ends:
			ends = nil
		}
		r.mu.Lock()
		for t := range r.open {
			switch {
			case !slices.ContainsFunc(t.owners, func(o *kernel.Context) bool { return o.Std().Err() != nil }):
			case t.unloads.IsZero():
				t.unloads = time.Now()
			case time.Since(t.unloads) > unloadGrace:
				t.end()
				delete(r.open, t)
			}
		}
		left := len(r.open)
		r.mu.Unlock()
		if std.Err() != nil && left == 0 {
			return nil
		}
	}
}

// question is a read that the database has yet to answer, and the facts that the check
// which wanted it answered from.
type question struct {
	need
	told facts
}

func newRow(c *kernel.Context, cfg Config) *row {
	return &row{act: c, cfg: cfg, modules: launch.ModuleTableKey.Of(c), recheck: launch.AvailabilityRecheckKey.Of(c),
		log: kernel.LoggerKey.Of(c).For(c), retry: make(chan struct{}, 1), pools: map[string]*pgxpool.Pool{}, open: map[*running]struct{}{},
		known: map[string]facts{}, unanswered: map[string]question{}, withheld: map[[2]string]string{},
		took: metrics.For(c).Histogram("aiops_sql_transaction_seconds", "The time of a transaction of sql or sqlDriver, with the work of its caller.", nil, "outcome")}
}

func (r *row) apply() error {
	c := r.act
	c.Defer("sql-postgres pools", func(context.Context) error { r.close(); return nil })
	c.Defer("sql-postgres reasons", func(context.Context) error { _ = r.recheck.Withheld(nil); return nil }) // refused by a launcher that is gone
	if err := sql.Key.ProvideFor(c, func(caller *kernel.Context) sql.DB {
		return &dbView{r: r, caller: caller}
	}, kernel.Available(r.available("sql", servesSQL))); err != nil {
		return err
	}
	if err := driver.DriverKey.ProvideFor(c, func(caller *kernel.Context) driver.Driver {
		return &driverView{r: r, caller: caller}
	}, kernel.Available(r.available("sqlDriver", servesDriver))); err != nil {
		return err
	}
	c.Go("sql-postgres version listener", r.watchVersions)
	c.Go("sql-postgres availability retry", r.askAgain)
	c.Go("sql-postgres transactions", r.endLeft)
	return nil
}

const (
	// firstRead bounds the first read of a plugin, whose consumers wait either way. A later
	// one has rereadBound: the kernel takes a check that passes the load deadline for a
	// refusal and unloads the consumer, and an answer is on record.
	firstRead   = 5 * time.Second
	rereadBound = 500 * time.Millisecond
	// The pause before a read is tried again.
	minPause = time.Second
	maxPause = 30 * time.Second
)

// available is the availability check of a key, which serves says how to answer. A read
// without an answer leaves the last one in place, so an outage unloads no consumer, and is
// left to askAgain (ADR-064 decision 8). The operator reads why a consumer waits.
func (r *row) available(key string, answers func(need, facts) bool) func(*kernel.Context) bool {
	return func(caller *kernel.Context) bool {
		info, ok := r.scopeOf(caller)
		if !ok {
			return false
		}
		n, err := needOf(r.cfg.RolePrefix, info)
		serves := func(n need, f facts) bool {
			why := ""
			if !answers(n, f) {
				why = lacks(n, f)
			}
			r.withhold(n.id, key, why)
			return why == ""
		}
		if err != nil {
			return false // check 1 of the gate refuses such a module
		}
		r.mu.Lock()
		last, asked := r.known[n.id]
		down := r.down
		r.mu.Unlock()
		if asked && down { // the checks of one consumer must not each wait for the bound
			r.ask(n, last)
			return serves(n, last)
		}
		bound := firstRead
		if asked {
			bound = rereadBound
		}
		ctx, cancel := context.WithTimeout(caller.Std(), bound)
		defer cancel()
		f, err := r.read(ctx, n)
		if err == nil {
			r.record(n, f)
			return serves(n, f)
		}
		r.ask(n, last)
		if caller.Std().Err() == nil { // else the kernel gave this check up, which says nothing
			r.setDown(err)
		}
		if !asked {
			r.withhold(n.id, key, err.Error())
			return false
		}
		return serves(n, last)
	}
}

// withhold keeps why key is withheld from the plugin id, "" once it is not, for the log and for
// the status of the launcher.
func (r *row) withhold(id, key, why string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	at := [2]string{id, key}
	if r.withheld[at] == why {
		return
	}
	if r.withheld[at] = why; why == "" {
		delete(r.withheld, at)
	} else {
		r.log.Info("sql-postgres: a plugin waits", "plugin", id, "key", key, "reason", why)
	}
	all := map[string]string{}
	for at, why := range r.withheld {
		all[at[0]] = "sql-postgres: " + why
	}
	if err := r.recheck.Withheld(all); err != nil && !errors.Is(err, kernel.ErrInactive) {
		r.log.Error("sql-postgres: the launcher does not know why plugins wait", "error", err)
	}
}

// record keeps an answer of the database and reports whether it is a new one.
func (r *row) record(n need, f facts) bool {
	r.mu.Lock()
	last, asked := r.known[n.id]
	changed := !asked || last != f // the first answer too, which ends the wait for one
	r.known[n.id] = f
	r.mu.Unlock()
	r.setDown(nil)
	if changed && f.refused != "" {
		r.log.Warn("sql-postgres: a plugin waits, since its catalog cannot run on its schema", "plugin", n.id, "error", f.refused)
	}
	return changed
}

// ask leaves a read to askAgain. A question that waits there already keeps its older facts.
func (r *row) ask(n need, told facts) {
	r.mu.Lock()
	if _, ok := r.unanswered[n.id]; !ok {
		r.unanswered[n.id] = question{n, told}
	}
	r.mu.Unlock()
	select {
	case r.retry <- struct{}{}:
	default:
	}
}

// setDown logs the start and the end of an outage, once each. err is why the database gave
// no answer, or nil for an answer.
func (r *row) setDown(err error) {
	r.mu.Lock()
	changed := r.down != (err != nil)
	r.down = err != nil
	r.mu.Unlock()
	switch {
	case changed && err != nil:
		r.log.Warn("kernel-db gives no answer: each call fails, a consumer keeps its views and a new one waits", "error", err)
	case changed:
		r.log.Info("kernel-db answers again")
	}
}

// askAgain reads what the database did not answer until it does, and asks for the
// availability check when a consumer was told something else.
func (r *row) askAgain(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.retry:
		}
		for pause := minPause; ; pause = min(2*pause, maxPause) {
			if wait(ctx, pause) != nil {
				return nil
			}
			r.mu.Lock()
			open := maps.Clone(r.unanswered)
			r.mu.Unlock()
			stale := false
			for id, q := range open {
				rctx, cancel := context.WithTimeout(ctx, firstRead)
				f, err := r.read(rctx, q.need)
				cancel()
				if err != nil {
					break // the others would wait for the same
				}
				stale = r.record(q.need, f) || f != q.told || stale
				r.mu.Lock()
				delete(r.unanswered, id)
				r.mu.Unlock()
				delete(open, id)
			}
			if stale {
				r.notifyVersionChange()
			}
			if len(open) == 0 {
				break
			}
		}
	}
}

const rolesQuery = `SELECT coalesce(pg_has_role(session_user, to_regrole($1)::oid, 'SET'), false), coalesce(pg_has_role(session_user, to_regrole(nullif($2, ''))::oid, 'SET'), false)`

// grantedQuery says whether a provider holds its grants on a definition-owned namespace:
// both of its roles reach the schema, and its plugin role may call a function of it. The
// leader gives and takes the whole of them in one transaction (ADR-064 decision 12).
const grantedQuery = `SELECT has_schema_privilege($2, n.oid, 'USAGE') AND has_schema_privilege($3, n.oid, 'USAGE')
 AND EXISTS (SELECT FROM pg_proc f WHERE f.pronamespace = n.oid AND has_function_privilege($2, f.oid, 'EXECUTE'))
 FROM pg_namespace n WHERE n.nspname = $1`

// checksPool holds the connections of the availability checks, apart from those of the
// callers, which may all be in use. They run as the runtime login.
const checksPool, checksConns = "checks", 4

// readFacts asks the database for the facts of n. An error says that it gave no answer.
func (r *row) readFacts(ctx context.Context, n need) (f facts, err error) {
	p, err := r.pool(ctx, checksPool, func(cfg *pgxpool.Config) { cfg.MaxConns, cfg.MaxConnIdleTime = checksConns, time.Minute })
	if err != nil {
		return facts{}, err
	}
	err = pgx.BeginFunc(ctx, p, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, rolesQuery, n.role, n.maintenance).Scan(&f.plugin, &f.maintenance); err != nil || !f.plugin {
			return err
		}
		if _, err := tx.Exec(ctx, "SELECT set_config('role', $1, true)", n.role); err != nil {
			return err
		}
		f.owned = len(n.owned) == 0 || f.maintenance
		for _, o := range n.owned {
			if !f.owned {
				break
			}
			v, err := appliedVersion(ctx, tx, o.Name)
			if err != nil {
				return err
			}
			if f.owned = v >= o.Version; f.owned {
				if err := tx.QueryRow(ctx, grantedQuery, o.Name, n.role, n.maintenance).Scan(&f.owned); err != nil {
					return err
				}
			}
		}
		if n.schema == nil {
			return nil
		}
		if f.version, err = appliedVersion(ctx, tx, n.name); err != nil || f.version < n.schema.Version || n.catalog == nil {
			return err
		}
		if _, err := r.planOf(ctx, tx, n, f.version); errors.Is(err, sql.ErrCatalog) {
			f.refused = err.Error()
		} else if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return facts{}, driver.KernelDB(err, nil)
	}
	return f, nil
}

// appliedVersion reads the version table of a schema under the role of tx, and is 0 when
// the database says that the schema or the table is not there or not the role's to read.
func appliedVersion(ctx context.Context, tx pgx.Tx, schema string) (version int, err error) {
	err = pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) (err error) { // a refusal leaves tx usable
		version, _, _, err = driver.PGXSession(tx).AppliedVersion(ctx, schema)
		return err
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && slices.Contains([]string{"3F000", "42P01", "42501"}, pg.Code) {
		return 0, nil
	}
	return version, err
}

// planOf returns the plan of the caller's catalog, checked against version of its schema
// (ADR-064 decisions 20 and 21).
func (r *row) planOf(ctx context.Context, tx pgx.Tx, n need, version int) (*driver.Plan, error) {
	if n.schema == nil {
		return nil, fmt.Errorf("%w: module %q declares no schema", sql.ErrCatalog, n.id)
	}
	if n.catalog == nil {
		return nil, fmt.Errorf("%w: module %q declares no operation catalog", sql.ErrCatalog, n.id)
	}
	return r.plans.Get(ctx, tx, n.name, version, *n.catalog, n.schema.CatalogDigest, n.schema.PlatformTables)
}

// watchVersions listens on the schema version channel. For each notification it renews the
// sessions of the role that it names and asks the kernel to recheck sql and sqlDriver. A
// database that is not there is tried again without failing the row's fiber (ADR-064
// decision 8).
func (r *row) watchVersions(ctx context.Context) error {
	for ctx.Err() == nil {
		s, err := r.listen(ctx, driver.VersionChannel, "")
		if err != nil {
			if ctx.Err() == nil {
				r.setDown(err)
			}
		} else {
			// LISTEN has committed. PostgreSQL does not replay what was notified before,
			// so any role and any schema may have changed.
			r.setDown(nil)
			r.resetRole("")
			r.notifyVersionChange()
			for {
				note, err := s.WaitForNotification(ctx)
				if err != nil {
					break
				}
				r.setDown(nil)
				r.resetRole(note.Payload)
				r.notifyVersionChange()
			}
			_ = s.Close(ctx)
		}
		_ = wait(ctx, minPause)
	}
	return nil
}

// rolePool starts the name of the pool of a role.
const rolePool = "role:"

// resetRole closes the idle connections of the role pool of the plugin with that derived
// name, or of every one, and those in use when they come back. A session that has a role
// set keeps one that was dropped, and does nothing for a new role of that name.
func (r *row) resetRole(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, p := range r.pools {
		if strings.HasPrefix(key, rolePool) && (name == "" || key == rolePool+r.cfg.RolePrefix+string(driver.RoleKindPlugin)+"_"+name) {
			p.Reset()
		}
	}
}

// listen opens a connection of its own that listens on channel, under role when one is
// given. A role and a LISTEN are state of the session, so no pool ever holds it.
func (r *row) listen(ctx context.Context, channel, role string, owners ...*kernel.Context) (*driver.Dedicated, error) {
	cfg, err := r.poolConfig()
	if err != nil {
		return nil, err
	}
	s, err := driver.OpenDedicated(ctx, cfg.ConnConfig, func(ctx context.Context, conn *pgx.Conn) error {
		if role != "" {
			if _, err := conn.Exec(ctx, "SET ROLE "+quoteIdent(role)); err != nil {
				return err
			}
		}
		_, err := conn.Exec(ctx, "LISTEN "+quoteIdent(channel))
		return err
	}, owners...)
	return s, driver.KernelDB(err, nil)
}

func (r *row) poolConfig() (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(r.cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("sql-postgres: parse dsn: %w", err)
	}
	return cfg, nil
}

func wait(ctx context.Context, pause time.Duration) error {
	t := time.NewTimer(pause)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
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

// pool returns the pool of that name on the runtime login, and makes it on first use with
// edit. It opens no connection.
func (r *row) pool(ctx context.Context, name string, edit func(*pgxpool.Config)) (*pgxpool.Pool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, kernel.ErrInactive
	}
	if p := r.pools[name]; p != nil {
		return p, nil
	}
	cfg, err := r.poolConfig()
	if err != nil {
		return nil, err
	}
	if edit != nil {
		edit(cfg)
	}
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("sql-postgres: pool: %w", err)
	}
	r.pools[name] = p
	return p, nil
}

// scopeOf resolves the module-table answer of a caller and its origin.
func (r *row) scopeOf(caller *kernel.Context) (launch.ModuleInfo, bool) {
	entry, ok := kernel.EntryOf(caller)
	if !ok {
		return launch.ModuleInfo{}, false
	}
	origin, _ := loaderdef.OriginScope.From(caller)
	return r.modules.Lookup(entry, origin)
}

// needOf resolves a caller to its declaration.
func (r *row) needOf(caller *kernel.Context) (need, error) {
	info, ok := r.scopeOf(caller)
	if !ok {
		return need{}, errNoModule
	}
	return needOf(r.cfg.RolePrefix, info)
}

// notifyVersionChange asks the kernel to run the availability check of sql and
// sqlDriver again after a read of the schema version channel changed what the row
// would answer (ADR-064 decision 8).
func (r *row) notifyVersionChange() {
	_ = r.recheck.Recheck(sql.Key)
	_ = r.recheck.Recheck(driver.DriverKey)
}

// tx is the sql.Tx behind sql and sqlDriver: the pgx transaction, its tenant handle
// and its commit/rollback callbacks. role and schema are those that its statements run
// under now, and broken is set once that is not known.
type tx struct {
	pgxCallbacks
	pgx          pgx.Tx
	ctx          context.Context
	role, schema string
	broken       error
	tenant       tenants.Handle
	plan         func(context.Context) (*driver.Plan, error) // of the catalog of who opened it
}

// pathOf is the search_path of a schema. A participant with no schema of its own names the
// one of each table, and no table of another plugin answers to a bare name.
func pathOf(schema string) string {
	if schema == "" {
		return "pg_catalog"
	}
	return quoteIdent(schema)
}

// enter gives the transaction a role and a schema until the next call or its end. A
// failure leaves them unknown, and a transaction of an unknown role runs no typed
// operation and never commits.
func (t *tx) enter(role, schema string) error {
	if _, err := t.pgx.Exec(t.ctx, "SELECT set_config('role', $1, true), set_config('search_path', $2, true)", role, pathOf(schema)); err != nil {
		t.broken = errors.Join(t.broken, fmt.Errorf("sql-postgres: the role of the transaction is unknown: %w", err))
		return err
	}
	t.role, t.schema = role, schema
	return nil
}

func (t *tx) ExecOperation(ctx context.Context, desc sql.Descriptor, in any) (any, error) {
	if t.broken != nil {
		return nil, t.broken
	}
	plan, err := t.plan(ctx)
	if err != nil {
		return nil, err
	}
	return plan.Execute(ctx, t.pgx, t.schema, t.tenant, desc, in)
}

func (t *tx) Tenant() tenants.Handle { return t.tenant }
func (t *tx) AfterCommit(fn func()) {
	if fn == nil {
		return
	}
	t.pgxCallbacks.after = append(t.pgxCallbacks.after, fn)
}
func (t *tx) OnRollback(fn func()) {
	if fn == nil {
		return
	}
	t.pgxCallbacks.rollback = append(t.pgxCallbacks.rollback, fn)
}

// pgxCallbacks are the AfterCommit and OnRollback lists of one transaction.
type pgxCallbacks struct {
	after    []func()
	rollback []func()
}

// inTx runs fn in a transaction of n, under role and the tenant of h, and commits when fn
// returns nil. It holds a lease on each owner, and the owners arbitrate the commit (ADR-064
// decision 25): once one of them has begun to unload the transaction rolls back, and an unload
// that begins later returns only after the commit has ended. What fn still waits for a grace
// after an owner began to unload is ended.
func (r *row) inTx(ctx context.Context, n need, role string, h tenants.Handle, fn func(sql.Tx) error, owners ...*kernel.Context) (err error) {
	began, outcome := time.Now(), "error" // also when fn panics or ends its goroutine
	defer func() { r.took.Record(ctx, time.Since(began).Seconds(), outcome) }()
	for _, o := range owners {
		leave, ok := o.Enter()
		if !ok {
			return kernel.ErrInactive
		}
		defer leave()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := r.pool(ctx, n.pool, nil)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	own := &running{owners: owners, end: func() { cancel(kernel.ErrInactive) }}
	if len(owners) != 0 {
		r.mu.Lock()
		r.open[own] = struct{}{}
		r.mu.Unlock()
	}
	settled := func() { // no end reaches the connection from here on
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.open, own)
	}
	defer settled()
	raw, err := p.Begin(ctx)
	if err != nil {
		if errors.Is(context.Cause(ctx), kernel.ErrInactive) {
			return kernel.ErrInactive
		}
		return driver.KernelDB(err, nil)
	}
	r.mu.Lock()
	own.end = func() {
		cancel(kernel.ErrInactive)
		_ = raw.Conn().PgConn().Conn().SetDeadline(time.Unix(1, 0)) // a statement of fn has a context of its own
	}
	r.mu.Unlock()
	t := &tx{pgx: raw, ctx: ctx, tenant: h, plan: func(ctx context.Context) (*driver.Plan, error) {
		r.mu.Lock()
		version := r.known[n.id].version
		r.mu.Unlock()
		return r.planOf(ctx, raw, n, version)
	}}
	committed := false
	defer func() { // also when fn panics or ends its goroutine
		settled()
		if !committed {
			err = driver.KernelDB(err, raw.Conn())
			if errors.Is(context.Cause(ctx), kernel.ErrInactive) {
				err = fmt.Errorf("sql-postgres: an owner of the transaction unloads: %w", kernel.ErrInactive)
			}
			_ = driver.Finish(ctx, raw.Rollback) // after a COMMIT that failed it does nothing
			runRollback(t)
		}
	}()
	if err := t.enter(role, n.schemaName()); err != nil {
		return err
	}
	if err := setTenant(ctx, raw, h.Tenant()); err != nil {
		return err
	}
	if err := fn(t); err != nil {
		return err
	}
	for _, o := range owners {
		if o.Std().Err() != nil {
			return kernel.ErrInactive
		}
	}
	if t.broken != nil {
		return t.broken
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	settled()
	if err := driver.Finish(ctx, raw.Commit); err != nil {
		return err
	}
	committed, outcome = true, "ok"
	runCommit(t)
	return nil
}

func runCommit(t *tx) {
	for _, fn := range t.pgxCallbacks.after {
		fn()
	}
}
func runRollback(t *tx) {
	for i := len(t.pgxCallbacks.rollback) - 1; i >= 0; i-- {
		t.pgxCallbacks.rollback[i]()
	}
}

func setTenant(ctx context.Context, tx pgx.Tx, tenant string) error {
	_, err := tx.Exec(ctx, "SELECT set_config($1, $2, true)", driver.TenantSetting, tenant)
	return err
}

var errNoModule = errors.New("sql-postgres: caller has no module-table entry")

// dbView is the sql view served to one consumer. It holds no method outside sql.DB.
type dbView struct {
	r      *row
	caller *kernel.Context
}

func (v *dbView) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	return v.r.callerTx(ctx, v.caller, fn)
}

// callerTx is the transaction of sql and of sqlDriver.InTx, under the caller's plugin role
// and the tenant of the handle of ctx.
func (r *row) callerTx(ctx context.Context, caller *kernel.Context, fn func(sql.Tx) error) error {
	n, err := r.needOf(caller)
	if err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	return r.inTx(ctx, n, n.role, h, fn, r.act, caller)
}

func (v *dbView) SchemaVersion(ctx context.Context) (version int, err error) {
	n, err := v.r.needOf(v.caller)
	if err != nil {
		return 0, err
	}
	err = v.r.inTx(ctx, n, n.role, tenants.Handle{}, func(t sql.Tx) (err error) {
		version, _, _, err = driver.PGXSession(t.(*tx).pgx).AppliedVersion(ctx, n.name)
		return err
	}, v.r.act, v.caller)
	return version, err
}

// driverView is the sqlDriver view served to one participant. It holds no method
// outside driver.Driver.
type driverView struct {
	r      *row
	caller *kernel.Context
}

func (v *driverView) Pgx(t sql.Tx) pgx.Tx {
	if t == nil {
		return nil
	}
	if x, ok := t.(*tx); ok {
		return x.pgx
	}
	return nil
}

// As runs fn under the participant's role and schema and gives the caller's back,
// whichever way fn ends. A failed restore poisons the transaction: an aborted one cannot
// be told from one that would go on under the wrong role.
func (v *driverView) As(t sql.Tx, fn func(context.Context) error) (err error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	x, ok := t.(*tx)
	if !ok || x == nil || fn == nil {
		return errors.New("sql-postgres: As needs a transaction of sql-postgres")
	}
	if x.broken != nil {
		return x.broken
	}
	n, err := v.r.needOf(v.caller)
	if err != nil {
		return err
	}
	callerRole, callerSchema := x.role, x.schema
	if err := x.enter(n.role, n.schemaName()); err != nil {
		return err
	}
	defer func() {
		if rerr := x.enter(callerRole, callerSchema); rerr != nil {
			err = errors.Join(err, rerr)
		}
	}()
	return fn(x.ctx)
}

func (v *driverView) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	return v.r.callerTx(ctx, v.caller, fn)
}

// Pool takes no lease, as Maintain takes none: a provider that has quiesced answers
// Drained() from its disposer through either, and one generation may have quiesced this row
// with it. The pools close in the disposer of this row, once every dependent is gone
// (ADR-064 decision 30).
func (v *driverView) Pool(ctx context.Context) (*pgxpool.Pool, error) {
	n, err := v.r.needOf(v.caller)
	if err != nil {
		return nil, err
	}
	return v.r.pool(ctx, rolePool+n.role, func(cfg *pgxpool.Config) {
		cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
			_, err := conn.Exec(ctx, "SELECT set_config('role', $1, false), set_config('search_path', $2, false)", n.role, pathOf(n.schemaName()))
			return err
		}
	})
}

// Listen returns a listener on a connection of its own, which closes with Close, with ctx
// and with the unload of the participant or of the pool fiber.
func (v *driverView) Listen(ctx context.Context, channel string) (driver.Listener, error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	if err := validChannel(channel); err != nil {
		return nil, err
	}
	n, err := v.r.needOf(v.caller)
	if err != nil {
		return nil, err
	}
	s, err := v.r.listen(ctx, channel, n.role, v.r.act, v.caller)
	if err != nil {
		return nil, err // no typed nil in the interface
	}
	return s, nil
}

// Maintain takes no lease, as Pool takes none. The close of the pool waits for its
// transaction. A participant with one role has no maintenance work here.
func (v *driverView) Maintain(ctx context.Context, fn func(sql.Tx) error) error {
	n, err := v.r.needOf(v.caller)
	if err != nil {
		return err
	}
	if n.maintenance == "" {
		return fmt.Errorf("sql-postgres: %q has no namespace of its own, and so no maintenance role", n.id)
	}
	return v.r.inTx(ctx, n, n.maintenance, tenants.Handle{}, fn)
}

func validChannel(channel string) error {
	if len(channel) == 0 || len(channel) > 63 {
		return fmt.Errorf("sql-postgres: invalid channel name")
	}
	for _, r := range channel {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return fmt.Errorf("sql-postgres: invalid channel name")
		}
	}
	return nil
}

func quoteIdent(s string) string { return pgx.Identifier{s}.Sanitize() }
