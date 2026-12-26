// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mutex-solutions/aiops-platform/plugins/durable/internal/ledger"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	driver "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// defaultTenant is the one tenant of a site before S4b (ADR-064 decision 32).
const defaultTenant = "default"

// fault is why a mounted row waits for what it declares. A refusal stands until the
// composition or the code changes; Retry marks any other error, which may pass.
type fault struct {
	Row, Plugin string
	Err         error
	Retry       bool
	Took        time.Duration // the longest try that reached its limit, 0 for a row that none did
	Cut         bool          // the pass ended before a try of the row reached one or ended, which says nothing of the row
}

// expandMounted makes what the rows mounted now add, a candidate's included, before their
// generation is judged (ADR-064 decision 28). by is when the wait for it ends, zero for an
// operation, which waits for the rows that it brings. a.reconcile is held.
func (a *activation) expandMounted(ctx context.Context, by time.Time) error {
	return a.expand(ctx, by, false)
}

// expand is one pass over the mounted rows, for the loop without those that were refused. It
// never detaches. Each row is on its own: one that cannot be expanded is a fault of that
// row, which stays PENDING, and the others go on. Only what ends the leader's work ends the
// pass, as the loss of its session does. No row spends the time of the others: a slow one
// comes last and has a limit, after which it is a fault for the loop. With by as well as loop
// it is one for the rows that no pass has come to the end of.
func (a *activation) expand(ctx context.Context, by time.Time, loop bool) error {
	rows := a.comp.Mounted(composition.ScopeProcess)
	refs := a.schemas.Mounted()
	if len(rows) != 0 && refs == nil {
		return errors.New("mounted module identities unavailable")
	}
	a.op.mu.Lock()
	slow, declared := maps.Clone(a.op.slow), a.op.declared // since before the operation in flight
	a.op.mu.Unlock()
	// The rows that an operation did not bring get no more time than all of those together, also
	// from a leader that is new in it and does not know them as slow. Its own have no limit, and
	// one that declares something else than before is its own: the operation changed it.
	kept := map[string]bool{}
	g, _ := a.comp.Committed(composition.ScopeProcess)
	for _, row := range rows {
		if was, ok := declared[row.ID]; ok && !reflect.DeepEqual(was, a.declares(refs[row.ID])) {
			delete(slow, row.ID)
			continue
		}
		kept[row.ID] = slow[row.ID] || by.IsZero() && holds(g.Rows, row)
	}
	brought := func(row composition.Row) bool { return slow != nil && !kept[row.ID] }
	faults := map[string]fault{}
	rows = slices.DeleteFunc(rows, func(row composition.Row) bool {
		old, had := a.faults[row.ID]
		skip := loop && (had && !old.Retry || slow[row.ID] || !by.IsZero() && (had && !old.Cut || !had && a.made[refs[row.ID]]))
		if skip && had {
			faults[row.ID] = old
		}
		_, ok := refs[row.ID] // not of groups and rows outside the local module table
		return !ok || skip
	})
	if loop && !by.IsZero() && len(rows) != 0 {
		a.slowBy = by // of the operation that begins
	}
	first := func(row composition.Row) int { // boot fails without the required ones, and an operation without its own
		if !by.IsZero() && refs[row.ID].Required || brought(row) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(rows, func(x, y composition.Row) int {
		return cmp.Or(cmp.Compare(first(x), first(y)), cmp.Compare(a.faults[x.ID].Took, a.faults[y.ID].Took))
	})
	for len(rows) != 0 {
		var again []composition.Row
		for i, row := range rows {
			took, until := a.faults[row.ID].Took, by
			limit := time.Duration(math.MaxInt64)
			switch {
			case !by.IsZero() && first(row) == 0:
				limit = time.Until(by)
			case !by.IsZero(): // what the rows before it left is shared, and again what is left after them
				limit = time.Until(by) / time.Duration(len(rows)-i)
			case loop: // longer each time, so that it ends some day
				limit = max(a.wait, 2*took)
			case brought(row):
			case kept[row.ID]:
				if a.slowBy.IsZero() {
					a.slowBy = time.Now().Add(a.wait)
				}
				until = a.slowBy
				limit = time.Until(until) / time.Duration(len(rows)-i)
			case took != 0:
				limit = a.wait
			}
			a.mu.Lock()
			a.at = row // before the tree is read: adopted reads them the other way round
			a.met[refs[row.ID]] = true
			a.mu.Unlock()
			if !holds(a.comp.Mounted(composition.ScopeProcess), row) {
				delete(faults, row.ID)
				continue
			}
			own, cancel := context.WithTimeoutCause(ctx, limit, errLater)
			err := a.expandRow(own, row, refs[row.ID])
			late := errors.Is(context.Cause(own), errLater)
			cancel()
			if err == nil {
				a.made[refs[row.ID]] = true
				delete(faults, row.ID)
				continue
			}
			if late { // with no time left for a first try, took stays 0
				err, took = errLater, max(took, faults[row.ID].Took, limit)
				if kept[row.ID] {
					a.op.slows(row.ID)
				}
				if time.Now().Before(until) {
					again = append(again, row)
				}
			} else if errors.Is(context.Cause(ctx), errYield) && !refused(err) {
				// The rows left are asked too, since only those that miss something wait.
				old := cmp.Or(faults[row.ID], a.faults[row.ID])
				faults[row.ID] = fault{Row: row.ID, Plugin: row.Plugin, Err: cmp.Or(old.Err, errYield), Retry: true, Took: old.Took, Cut: old.Took == 0}
				continue
			} else if ctx.Err() != nil || errors.Is(err, kernel.ErrInactive) {
				return fmt.Errorf("row %q: %s: %w", row.ID, row.Plugin, err)
			}
			faults[row.ID] = fault{Row: row.ID, Plugin: row.Plugin, Err: err, Retry: !refused(err), Took: took, Cut: late && took == 0}
		}
		rows = again
	}
	for id, f := range faults {
		if old, ok := a.faults[id]; !ok || old.Plugin != f.Plugin || old.Err.Error() != f.Err.Error() {
			a.log.Warn("durable: a row waits, since what it declares is not made", "row", f.Row, "plugin", f.Plugin, "retry", f.Retry, "error", f.Err)
		}
	}
	a.faults = faults
	return nil
}

// declares is what the leader reads of a row. The digest of its catalog is among the entries.
func (a *activation) declares(ref launch.MountedModule) launch.ModuleInfo {
	info, _ := a.modules.Lookup(ref.Entry, ref.Origin)
	info.Durable.Catalog = nil
	return info
}

// holds says whether row is one of rows, whatever its state.
func holds(rows []composition.Row, row composition.Row) bool {
	return slices.ContainsFunc(rows, func(r composition.Row) bool {
		return r.ID == row.ID && r.Plugin == row.Plugin && r.Origin == row.Origin
	})
}

// refused tells a declaration, a migration or a name that the leader or PostgreSQL turned
// down from an error that says nothing of them, such as a lost connection.
func refused(err error) bool {
	for _, target := range []error{driver.ErrMigration, driver.ErrRLS, driver.ErrPluginID, sql.ErrCatalog,
		ledger.ErrDeclaration, ErrContractMigration, ErrUnsupported, ledger.ErrNameCollision} {
		if errors.Is(err, target) {
			return true
		}
	}
	// The classes of a statement that is wrong: unsupported, data, constraint, transaction
	// control, syntax or access, and an exception that the file raises.
	var pg *pgconn.PgError
	return errors.As(err, &pg) && len(pg.Code) == 5 && slices.Contains([]string{"0A", "22", "23", "2D", "42", "P0"}, pg.Code[:2])
}

func (a *activation) expandRow(ctx context.Context, row composition.Row, ref launch.MountedModule) error {
	info, ok := a.modules.Lookup(ref.Entry, ref.Origin)
	if !ok || info.ID != row.Plugin || ref.Origin != row.Origin {
		return fmt.Errorf("%w: the row changed identity", ledger.ErrDeclaration)
	}
	if info.ID == ID {
		return nil
	}
	d, err := ParseDeclarations(info.ID, ref.Origin, info.Scope, a.prefix, info.Durable.Entries)
	if err != nil {
		return err
	}
	u := unit{info.ID, d.Scope, [3]bool{d.KV, d.Blob, d.Secrets}}
	if a.expanded[u] {
		return nil
	}
	for _, key := range d.DefinitionOwned {
		if !slices.Contains(info.Provides, key) {
			return fmt.Errorf("%w: definitionOwned namespace %q needs the plugin to provide %q", ledger.ErrDeclaration, key, key)
		}
	}
	// A participant with no schema of its own still has roles (ADR-064 decision 23).
	provision, spaces := d.Schema != nil || len(d.DefinitionOwned) != 0 || slices.Contains(info.Inject, driver.DriverKey.Name()), namespaces(d, info)
	if !provision && len(spaces) == 0 {
		return nil
	}
	if _, err := a.memory.ClaimName(info.ID); err != nil {
		return err
	}
	// The record says active before the logins hold a role, so that the next leader detaches
	// what a candidate left behind when this process ends before the verdict, unless a row of
	// it is composed and off or its own artifact did not compose: undone is of this process.
	for _, scope := range []string{info.ID, d.Scope} {
		if !a.memory.Holds(scope, StateActive) {
			a.op.mu.Lock()
			a.op.candidate[scope] = true
			a.op.mu.Unlock()
		}
		if err := a.memory.Attach(scope); err != nil {
			return err
		}
	}
	if provision && !a.schemata[info.ID] {
		if err := a.expandSchema(ctx, d, info, ref); err != nil {
			return err
		}
		a.schemata[info.ID] = true
	}
	if err := a.expandOwned(ctx, info.ID, d.DefinitionOwned); err != nil {
		return err
	}
	for _, ns := range spaces {
		if err := a.memory.RecordNamespace(ns.PluginID, ns.Scope, ns.Tenant, ns.Kind, ns.Name); err != nil {
			return err
		}
		a.mu.Lock()
		if a.needed[ns.Kind] == nil {
			a.needed[ns.Kind] = map[string]bool{}
		}
		a.needed[ns.Kind][ns.Scope] = true
		a.mu.Unlock()
		if err := a.ensureKind(ctx, ns.Kind, ns.Scope); err != nil {
			// %v: a reconciler that is unloading is no end of the leader's work.
			return fmt.Errorf("create %s: %v", ns.Kind, err)
		}
	}
	a.expanded[u] = true
	return nil
}

// namespaces lists what the registry holds of a row beside its schema (ADR-064 decision
// 26): its kv and blob prefixes and its secret scope, each keyed by the scope of the row;
// the prefix of its job kinds and its external namespaces, which stay the plugin's; and the subscriptions and
// acknowledgements of a consumer of events, which declares nothing for them (decision 12).
func namespaces(d *Declaration, info launch.ModuleInfo) []Namespace {
	var out []Namespace
	add := func(has bool, kind sd.Kind, scope, name string) {
		if has {
			out = append(out, Namespace{Scope: scope, Tenant: defaultTenant, Kind: kind, Name: name, PluginID: d.PluginID})
		}
	}
	add(d.KV, sd.KindKV, d.Scope, d.Scope)
	add(d.Blob, sd.KindBlob, d.Scope, d.Scope)
	add(d.Secrets, sd.KindSecrets, d.Scope, d.Scope)
	add(len(d.JobKinds) != 0, sd.KindJobs, d.PluginID, d.SchemaName)
	add(slices.Contains(info.Inject, string(sd.KindEvents)), sd.KindEvents, d.Scope, d.Scope)
	for _, name := range d.External {
		add(true, sd.KindExternal, d.PluginID, name)
	}
	return out
}

// grant is a role with the logins that may set it.
type grant struct {
	role   string
	logins []string // names of bootstrap principals
}

// ensureRoles makes roles in one role transaction, each with SET-only membership for its
// logins (ADR-064 decision 23), and notifies the version channel with the derived name, as
// every role transaction of the leader does (decision 8).
func (a *activation) ensureRoles(ctx context.Context, name string, grants ...grant) error {
	return a.migration.RoleTx(ctx, func(tx pgx.Tx) error {
		for _, g := range grants {
			var exists bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", g.role).Scan(&exists); err != nil {
				return err
			}
			role := pgx.Identifier{g.role}.Sanitize()
			if !exists {
				if _, err := tx.Exec(ctx, "CREATE ROLE "+role+" NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS"); err != nil {
					return err
				}
			}
			for _, principal := range g.logins {
				login, err := driver.BootstrapRole(a.prefix, principal)
				if err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, "GRANT "+role+" TO "+pgx.Identifier{login}.Sanitize()+" WITH INHERIT FALSE, SET TRUE, ADMIN FALSE"); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(ctx, driver.NotifyVersionSQL, driver.VersionChannel, name)
		return err
	})
}

// takesPlatformTx says whether the plugin joins a transaction of platformSql under its own
// role: a participant that provides jobs, events or audit, and no other (ADR-065 decision 10).
func takesPlatformTx(info launch.ModuleInfo) bool {
	return slices.Contains(info.Inject, driver.DriverKey.Name()) && slices.ContainsFunc([]string{"jobs", "events", "audit"}, func(key string) bool { return slices.Contains(info.Provides, key) })
}

// begin opens the migration transactions of one schema.
func (a *activation) begin(ctx context.Context, schema string) func(func(pgx.Tx) error) error {
	return func(fn func(pgx.Tx) error) error { return a.migration.MigrationTx(ctx, schema, fn) }
}

// expandSchema makes the roles of a plugin and applies its schema, if it has one. The
// registry holds the derived name first, so whatever is made is on record.
func (a *activation) expandSchema(ctx context.Context, d *Declaration, info launch.ModuleInfo, ref launch.MountedModule) error {
	var src driver.Source
	spec := driver.SchemaSpec{Name: d.SchemaName, Role: d.RoleName}
	if d.Schema != nil {
		files, ok := a.schemas.Lookup(ref.Entry, ref.Origin)
		if !ok {
			return fmt.Errorf("%w: no source of the schema", ledger.ErrDeclaration)
		}
		var err error
		if src, err = source(d.Schema, info.Durable.Catalog, files); err != nil {
			return err
		}
		spec.PlatformTables = d.Schema.PlatformTables
	}
	plugin := grant{d.RoleName, []string{driver.PrincipalRuntimeLogin}}
	if d.Schema != nil && slices.Contains(info.Inject, sql.PlatformKey.Name()) || takesPlatformTx(info) {
		plugin.logins = append(plugin.logins, driver.PrincipalPlatformLogin)
	}
	grants := []grant{plugin}
	// A participant with a namespace of its own has a maintenance role as well, and so has
	// a provider of the definition that owns one. The jobs provider, whose tables its
	// migrator makes, keeps one role (ADR-064 decision 8).
	if len(d.DefinitionOwned) != 0 || slices.Contains(info.Inject, driver.DriverKey.Name()) && d.Schema != nil && src.Migrator == nil {
		role, err := driver.MaintenanceRole(a.prefix, d.PluginID)
		if err != nil {
			return err
		}
		spec.MaintenanceRoles = []string{role}
		grants = append(grants, grant{role, []string{driver.PrincipalRuntimeLogin}})
	}
	if err := a.memory.ClaimSchema(d.PluginID, src.Digest); err != nil {
		return err
	}
	if err := a.ensureRoles(ctx, d.SchemaName, grants...); err != nil || d.Schema == nil {
		return err
	}
	begin := driver.Checked(ctx, a.begin(ctx, spec.Name), spec, src, info.Durable.Catalog.(sql.Catalog)) // source checked its type
	version, digest, err := driver.ApplySchema(ctx, begin, spec, src)
	a.migrated(ctx, err)
	if version == 0 {
		return err
	}
	return errors.Join(err, a.recordSchema(d.PluginID, version, digest))
}

// migrated counts one run of the migrations of a schema, or of a namespace that a definition
// owns, by how it ended: ok, also where nothing was left to apply, refused for good, or
// failed for a reason that another try may not meet.
func (a *activation) migrated(ctx context.Context, err error) {
	outcome := "ok"
	if err != nil {
		if outcome = "failed"; refused(err) {
			outcome = "refused"
		}
	}
	a.runs.Record(ctx, 1, outcome)
}

// source reads what makes a schema and holds it to the manifest entry.
func source(sc *SchemaDecl, catalog any, files launch.Schema) (driver.Source, error) {
	src := driver.Source{Version: sc.Version, Digest: sc.CatalogDigest}
	cat, ok := catalog.(sql.Catalog)
	if !ok {
		return src, fmt.Errorf("%w: the module has no catalog", sql.ErrCatalog)
	}
	if digest, err := cat.Digest(); err != nil || digest != sc.CatalogDigest {
		return src, fmt.Errorf("%w: schema digest mismatch", sql.ErrCatalog)
	}
	if files.Migrator != nil {
		if src.Migrator, ok = files.Migrator.(sd.Migrator); !ok {
			return src, fmt.Errorf("%w: static migrator has type %T", ledger.ErrDeclaration, files.Migrator)
		}
	}
	if sc.Migrator != (src.Migrator != nil) {
		return src, fmt.Errorf("%w: manifest migrator flag disagrees with the static migrator", ledger.ErrDeclaration)
	}
	if sc.Migrator {
		return src, nil
	}
	if files.Migrations == nil {
		return src, fmt.Errorf("%w: expected embedded SQL migrations", ledger.ErrDeclaration)
	}
	var err error
	if src.Files, err = driver.ParseMigrations(files.Migrations); err != nil {
		return src, err
	}
	if len(src.Files) != sc.Version {
		return src, fmt.Errorf("%w: declared version %d, found %d migrations", ledger.ErrDeclaration, sc.Version, len(src.Files))
	}
	for _, m := range src.Files {
		if m.Mark != driver.Expand {
			return src, fmt.Errorf("%w: version %d", ErrContractMigration, m.Version)
		}
	}
	return src, nil
}
