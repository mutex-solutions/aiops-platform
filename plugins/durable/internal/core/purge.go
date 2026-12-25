// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mutex-solutions/aiops-platform/plugins/durable/internal/ledger"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	driver "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// declare registers the reconciler of a kind for the caller's fiber and creates the
// namespaces of that kind that the mounted rows need (ADR-064 decision 9). entry and origin
// are those of the consumer that resolved durable: decision 3 reads no caller from a
// context that a method receives.
func (a *activation) declare(c *kernel.Context, by kernel.Entry, origin string, kind sd.Kind, r sd.Reconciler) error {
	leave, ok := a.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if c == nil {
		return fmt.Errorf("%w: Declare needs the caller's context", sd.ErrSpec)
	}
	keyName, isKind := ledger.KeyOfKind(kind)
	if !isKind || kind == sd.KindExternal {
		return fmt.Errorf("%w: namespace kind %q has no reconciler", sd.ErrSpec, kind)
	}
	if r == nil {
		return fmt.Errorf("%w: nil reconciler for kind %s", sd.ErrSpec, kind)
	}
	info, ok := a.modules.Lookup(by, origin)
	if !ok {
		return fmt.Errorf("%w: kind %s: module of the caller is not in moduleTable", sd.ErrSpec, kind)
	}
	if !slices.Contains(info.Provides, keyName) {
		return fmt.Errorf("%w: kind %s needs key %q, caller %q provides %v", ErrKindNotProvided, kind, keyName, info.ID, info.Provides)
	}
	if info.ID != "" {
		if _, err := a.memory.ClaimName(info.ID); err != nil {
			return err
		}
	}
	return c.Effect("durable:"+string(kind), func() (kernel.Disposer, error) {
		a.mu.Lock()
		if _, exists := a.kinds[kind]; exists {
			a.mu.Unlock()
			return nil, fmt.Errorf("%w: %s", sd.ErrKindTaken, kind)
		}
		a.kinds[kind] = r
		delete(a.created, kind)
		a.mu.Unlock()
		if err := a.ensureKind(c.Std(), kind); err != nil {
			a.mu.Lock()
			delete(a.kinds, kind)
			a.mu.Unlock()
			return nil, err
		}
		return func(context.Context) error {
			a.mu.Lock()
			delete(a.kinds, kind)
			a.mu.Unlock()
			return nil
		}, nil
	})
}

// ensureKind creates the namespaces of a kind in scopes, or in every scope that a row
// needs, that its reconciler of now has not created, each with the handle of its tenant. It
// does nothing for a kind with no reconciler, whose namespaces wait in the registry.
func (a *activation) ensureKind(ctx context.Context, kind sd.Kind, scopes ...string) error {
	a.createMu.Lock()
	defer a.createMu.Unlock()
	a.mu.Lock()
	r, ok := a.kinds[kind]
	if len(scopes) == 0 {
		scopes = slices.Sorted(maps.Keys(a.needed[kind]))
	}
	scopes = slices.DeleteFunc(scopes, func(s string) bool { return a.created[kind][s] })
	a.mu.Unlock()
	if !ok || len(scopes) == 0 {
		return nil
	}
	h, err := a.mint.Mint(defaultTenant)
	if err != nil {
		return fmt.Errorf("durable: mint tenant %q: %w", defaultTenant, err)
	}
	ctx = tenants.With(ctx, h)
	for _, scope := range scopes {
		if err := r(ctx, sd.OpCreate, scope); err != nil {
			return err
		}
		a.mu.Lock()
		if a.created[kind] == nil {
			a.created[kind] = map[string]bool{}
		}
		a.created[kind][scope] = true
		a.mu.Unlock()
	}
	return nil
}

// turn waits for the token of reconcile within the term of now. No candidate expands beside
// what the caller does with it, and the loop yields. The wait ends with ctx, that of the row
// that asked (ADR-062 decision 29). done gives the token back.
func (a *activation) turn(ctx context.Context) (t *term, done func(), err error) {
	leave, ok := a.act.Enter()
	if !ok {
		return nil, nil, kernel.ErrInactive
	}
	resume := a.interrupt()
	if err := a.lock(ctx); err != nil {
		resume()
		leave()
		return nil, nil, err
	}
	done = func() { resume(); a.unlock(); leave() }
	if t = a.leads(); t == nil {
		err = fmt.Errorf("%w: %s", sd.ErrNotLeading, strings.TrimPrefix(a.idle, "durable: "))
		done()
		return nil, nil, err
	}
	return t, done, nil
}

// Purge drops every namespace of scope for tenant (ADR-042 decisions 2 to 7). It refuses
// before it deletes anything; each step after that is a transaction of its own that can be
// repeated, and the records change last, so the same call finishes a purge that was
// interrupted. ctx ends it, as the unload of this row and the end of the term do.
func (a *activation) Purge(ctx context.Context, scope, tenant string) ([]sd.Dropped, error) {
	t, done, err := a.turn(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	if scope == "" || tenant == "" {
		return nil, fmt.Errorf("%w: Purge needs a scope and a tenant", sd.ErrSpec)
	}
	h, err := a.mint.Mint(tenant)
	if err != nil {
		return nil, fmt.Errorf("durable: mint tenant %q: %w", tenant, err)
	}
	ctx, stop := t.within(tenants.With(ctx, h))
	defer stop()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := a.unused(scope); err != nil {
		return nil, err
	}
	var dropped []sd.Dropped
	var outside []string
	needed := map[sd.Kind]bool{}
	for _, ns := range a.memory.Namespaces(scope, tenant) {
		if ns.State != StatePurged && ns.Kind == sd.KindExternal {
			outside = append(outside, ns.Name)
		} else if ns.State != StatePurged {
			dropped, needed[ns.Kind] = append(dropped, sd.Dropped{Kind: ns.Kind, Name: ns.Name}), true
		}
	}
	a.mu.Lock()
	reconcilers := maps.Clone(a.kinds)
	a.mu.Unlock()
	maps.DeleteFunc(needed, func(k sd.Kind, _ bool) bool { return reconcilers[k] != nil })
	if len(outside) != 0 {
		return nil, fmt.Errorf("%w: external %v of %s: attach the plugin again and have it purge what it made there, or clear that by hand and name each with plugin purge --external-cleared",
			sd.ErrNoReconciler, outside, scope)
	}
	if len(needed) != 0 {
		return nil, fmt.Errorf("%w: kind %v of %s", sd.ErrNoReconciler, slices.Sorted(maps.Keys(needed)), scope)
	}
	if s, ok := a.memory.Schema(scope); ok && s.Version != 0 {
		if err := a.alone(ctx, s.Name); err != nil {
			return nil, fmt.Errorf("durable: purge of %s: %w", scope, err)
		}
	}

	a.forget(scope) // whatever happens now, an enable makes it again
	var errs []error
	for _, k := range slices.Sorted(maps.Keys(reconcilers)) {
		if err := reconcilers[k](ctx, sd.OpPurge, scope); err != nil {
			errs = append(errs, fmt.Errorf("kind %s: %w", k, err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("durable: purge of %s: %w", scope, err)
	}
	s, whole := a.memory.Schema(scope)
	others := a.memory.OtherTenants(scope, tenant)
	if tenant != defaultTenant && len(a.memory.Namespaces(scope, tenant)) == 0 {
		// The record of a schema names no tenant: it is the site's, whose tenant is the default.
		others = append(others, defaultTenant)
	}
	if len(others) == 0 {
		if err := a.purgePlatform(ctx, scope, reconcilers); err != nil {
			return nil, fmt.Errorf("durable: purge of %s for the platform: %w", scope, err)
		}
	} else if whole {
		whole = false
		a.log.Info("durable: a purge keeps the schema and the roles, which other tenants use", "plugin", scope, "tenant", tenant, "others", others)
	}
	if whole {
		own := sd.Dropped{Kind: sd.KindRoles, Name: s.Name}
		if s.Version != 0 || s.Digest != "" {
			own.Kind = sd.KindSchema
			if err := a.dropSchema(ctx, s.Name); err != nil {
				return nil, fmt.Errorf("durable: purge of %s: schema %s: %w", scope, s.Name, err)
			}
		}
		if err := a.revokeOwned(ctx, scope); err != nil {
			return nil, fmt.Errorf("durable: purge of %s: %w", scope, err)
		}
		if err := a.dropRoles(ctx, scope, s.Name); err != nil {
			return nil, fmt.Errorf("durable: purge of %s: %w", scope, err)
		}
		if err := a.memory.MoveOwned(scope, StatePurged); err != nil {
			return nil, fmt.Errorf("durable: purge of %s: registry: %w", scope, err)
		}
		dropped = slices.Insert(dropped, 0, own)
	}
	if err := a.memory.Purged(scope, tenant, whole); err != nil {
		return nil, fmt.Errorf("durable: purge of %s: registry: %w", scope, err)
	}
	return dropped, nil
}

// purgePlatform drops the jobs, the subscriptions and the acknowledgements that a scope has for
// the platform and for no tenant. They go with the last tenant, as the schema does.
func (a *activation) purgePlatform(ctx context.Context, scope string, reconcilers map[sd.Kind]sd.Reconciler) error {
	h, err := a.mint.Mint(tenants.Platform)
	if err != nil {
		return err
	}
	var errs []error
	for _, k := range []sd.Kind{sd.KindEvents, sd.KindJobs} {
		if r := reconcilers[k]; r != nil {
			errs = append(errs, r(tenants.With(ctx, h), sd.OpPurge, scope))
		}
	}
	return errors.Join(errs...)
}

// unused refuses a scope that a row of the composition uses, by its plugin id or by its
// artifact: a committed row, mounted or not, or one that is mounted for a candidate (ADR-042
// decision 3). It refuses each scope while the composition cannot be read, or has an artifact
// whose rows nobody can read.
func (a *activation) unused(scope string) error {
	g, ok := a.comp.Committed(composition.ScopeProcess)
	if !ok {
		return fmt.Errorf("%w: %s: no committed composition to compare with", sd.ErrInUse, scope)
	}
	if len(g.Uncomposed) != 0 {
		return fmt.Errorf("%w: nobody can tell of which plugins the rows of the installed artifacts %v are, whose bundles do not compose: repair or remove these, and purge %s then", sd.ErrInUse, g.Uncomposed, scope)
	}
	rows, off := map[string]bool{}, []string(nil)
	if scope == ID {
		rows[ID] = true // it runs this
	}
	for _, row := range slices.Concat(g.Rows, a.comp.Mounted(composition.ScopeProcess)) {
		if row.Plugin == scope || row.Origin == scope {
			rows[row.ID] = true
		}
	}
	for _, row := range g.Unmounted {
		if (row.Plugin == scope || row.Origin == scope) && !rows[row.ID] {
			rows[row.ID], off = true, append(off, row.ID)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	err := fmt.Errorf("%w: %s: rows %v", sd.ErrInUse, scope, slices.Sorted(maps.Keys(rows)))
	if slices.Sort(off); len(off) != 0 {
		err = fmt.Errorf("%w, of which %v are disabled or of another role: they count, since their data is kept for them. "+
			"Remove the artifact that brought them, or see ADR-042 decision 3 for a row of a shipped bundle", err, off)
	}
	return err
}

// dependents names what would go with the schema $1 and is not part of it. A constraint, a
// rule, a trigger, a policy or a default is part of what it is on. Anything else is when all
// that it depends on is, as a cast between two types of the schema; one in another schema
// depends on that one, the membership in a publication on the publication, and an event
// trigger, which no plugin may make, on its function alone.
const dependents = `WITH own AS (SELECT classid, objid FROM pg_depend WHERE refclassid = 'pg_namespace'::regclass AND refobjid = $1::text::regnamespace AND deptype = 'n'
		UNION SELECT 'pg_class'::regclass, oid FROM pg_class WHERE relnamespace = $1::text::regnamespace
		UNION SELECT 'pg_type'::regclass, oid FROM pg_type WHERE typnamespace = $1::text::regnamespace
		UNION SELECT 'pg_namespace'::regclass, $1::text::regnamespace)
	SELECT DISTINCT concat(pg_describe_object(d.classid, d.objid, 0), ' on domain ' || t.oid::regtype) FROM pg_depend d
	LEFT JOIN pg_class c ON c.oid = CASE d.classid WHEN 'pg_constraint'::regclass THEN (SELECT conrelid FROM pg_constraint WHERE oid = d.objid)
		WHEN 'pg_rewrite'::regclass THEN (SELECT ev_class FROM pg_rewrite WHERE oid = d.objid)
		WHEN 'pg_trigger'::regclass THEN (SELECT tgrelid FROM pg_trigger WHERE oid = d.objid)
		WHEN 'pg_policy'::regclass THEN (SELECT polrelid FROM pg_policy WHERE oid = d.objid)
		WHEN 'pg_attrdef'::regclass THEN (SELECT adrelid FROM pg_attrdef WHERE oid = d.objid) END
	LEFT JOIN pg_type t ON d.classid = 'pg_constraint'::regclass AND t.oid = (SELECT contypid FROM pg_constraint WHERE oid = d.objid)
	WHERE d.deptype IN ('n', 'a') AND (d.refclassid, d.refobjid) IN (TABLE own) AND (d.classid, d.objid) NOT IN (TABLE own)
		AND coalesce(coalesce(c.relnamespace, t.typnamespace) <> $1::text::regnamespace,
			d.classid = 'pg_event_trigger'::regclass OR EXISTS (SELECT FROM pg_depend o
				WHERE (o.classid, o.objid) = (d.classid, d.objid) AND (o.refclassid, o.refobjid) NOT IN (TABLE own))) ORDER BY 1`

// alone refuses a schema that something of another one depends on. The migration lint allows
// no plugin that, and is no boundary (ADR-064 decision 27).
func (a *activation) alone(ctx context.Context, schema string) error {
	return a.migration.MigrationTx(ctx, schema, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, dependents, pgx.Identifier{schema}.Sanitize())
		if err != nil {
			return err
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err == nil && len(names) != 0 {
			err = fmt.Errorf("schema %s: nothing is deleted while others depend on it: %s", schema, strings.Join(names, "; "))
		}
		return err
	})
}

// dropSchema drops a schema with its version table, and has every process read again what
// is applied.
func (a *activation) dropSchema(ctx context.Context, schema string) error {
	// Check 1 lets no plugin own one: the providers of its definition share it.
	if slices.ContainsFunc(ownedNamespaces(), func(ns sd.Namespace) bool { return ns.Name == schema }) {
		return fmt.Errorf("%w: it is the namespace of a definition", ledger.ErrDeclaration)
	}
	return a.migration.MigrationTx(ctx, schema, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, driver.NotifyVersionSQL, driver.VersionChannel, schema)
		return err
	})
}

// dropRoles drops the roles of a plugin. PostgreSQL refuses one that still holds a right on
// anything in the database and names it, so no grant stays behind in silence.
func (a *activation) dropRoles(ctx context.Context, pluginID, schema string) error {
	return a.eachRole(ctx, pluginID, schema, func(tx pgx.Tx, role string) error {
		_, err := tx.Exec(ctx, "DROP ROLE "+pgx.Identifier{role}.Sanitize())
		if pg := (*pgconn.PgError)(nil); errors.As(err, &pg) && pg.Detail != "" {
			return fmt.Errorf("role %s: %w: %s", role, err, pg.Detail)
		}
		return err
	})
}

// revokeRoles takes the roles of a plugin from the logins of the site.
func (a *activation) revokeRoles(ctx context.Context, pluginID, schema string) error {
	return a.eachRole(ctx, pluginID, schema, func(tx pgx.Tx, role string) error {
		for _, principal := range []string{driver.PrincipalRuntimeLogin, driver.PrincipalPlatformLogin} {
			login, err := driver.BootstrapRole(a.prefix, principal)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "REVOKE "+pgx.Identifier{role}.Sanitize()+" FROM "+pgx.Identifier{login}.Sanitize()); err != nil {
				return err
			}
		}
		return nil
	})
}

// eachRole runs fn for each role that a plugin has, in one role transaction, which notifies
// the version channel (ADR-064 decision 8).
func (a *activation) eachRole(ctx context.Context, pluginID, schema string, fn func(tx pgx.Tx, role string) error) error {
	plugin, err := driver.PluginRole(a.prefix, pluginID)
	if err != nil {
		return err
	}
	maintenance, err := driver.MaintenanceRole(a.prefix, pluginID)
	if err != nil {
		return err
	}
	return a.migration.RoleTx(ctx, func(tx pgx.Tx) error {
		for _, role := range []string{plugin, maintenance} {
			var exists bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", role).Scan(&exists); err != nil {
				return err
			}
			if exists {
				if err := fn(tx, role); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(ctx, driver.NotifyVersionSQL, driver.VersionChannel, schema)
		return err
	})
}
