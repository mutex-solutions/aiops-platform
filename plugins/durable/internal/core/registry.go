// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/durable/internal/ledger"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	driver "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The ledger of the leader, which the tables below persist.
type (
	Memory    = ledger.Memory
	Schema    = ledger.Schema
	Namespace = ledger.Namespace
	Owned     = ledger.Owned
)

// The states of its records.
const (
	StateActive   = ledger.StateActive
	StateDetached = ledger.StateDetached
	StatePurged   = ledger.StatePurged
)

// ownVersion is the version of the durable schema, which the leader applies first
// (ADR-064 decision 28). It goes through the applier of every other schema, as platform
// tables, which carry no tenant_id column and no tenant policy.
const ownVersion = 2

const ownMigrationSQL = `create table durable_schema (
  plugin_id text primary key,
  schema_name text not null unique, -- held also by a plugin that has roles and no schema
  version integer not null check (version >= 0), -- 0 while no version is applied
  catalog_digest text not null, -- empty for a plugin that has roles and no schema
  state text not null check (state in ('active', 'detached', 'purged'))
);
create table durable_namespace (
  scope text not null,
  tenant text not null,
  kind text not null,
  name text not null, -- the prefix of the job kinds; the scope for every other kind
  plugin_id text not null,
  state text not null check (state in ('active', 'detached', 'purged')),
  primary key (scope, tenant, kind, name)
);
create index durable_namespace_plugin on durable_namespace (plugin_id);` + ownedSQL

// Version 2 says of an external namespace that an operator cleared by hand, whose state is then
// purged, who recorded that and when (ADR-042 decision 11). A leader of version 1 reads it as a
// purged one, so the state has no value that it would refuse.
const clearedSQL = `alter table durable_namespace add column cleared_by text not null default '', add column cleared_at timestamptz;`

// SchemaRow is one row of durable_schema.
type SchemaRow struct {
	PluginID      string `sql:"plugin_id"`
	SchemaName    string `sql:"schema_name"`
	Version       int    `sql:"version"`
	CatalogDigest string `sql:"catalog_digest"`
	State         string `sql:"state"`
}

// NamespaceRow is one row of durable_namespace.
type NamespaceRow struct {
	Scope    string `sql:"scope"`
	Tenant   string `sql:"tenant"`
	Kind     string `sql:"kind"`
	Name     string `sql:"name"`
	PluginID string `sql:"plugin_id"`
	State    string `sql:"state"`

	ClearedBy string     `sql:"cleared_by"`
	ClearedAt *time.Time `sql:"cleared_at"`
}

// SchemasAfter and NamespacesFrom ask for the next page of a list.
type SchemasAfter struct {
	PluginID string `sql:"plugin_id"`
}

type NamespacesFrom struct {
	Scope string `sql:"scope"`
}

// pageSize is the number of rows of one page of the registry.
const pageSize = 10000

var (
	upsertSchemaOp = sql.Upsert[SchemaRow, SchemaRow]("upsert_schema", "durable_schema", []string{"plugin_id"})
	listSchemasOp  = sql.List[SchemasAfter, SchemaRow]("list_schemas", "durable_schema",
		[]sql.Filter{{Column: "plugin_id", Op: sql.FilterGreater}}, []sql.Order{{Column: "plugin_id"}}, pageSize)

	upsertNamespaceOp = sql.Upsert[NamespaceRow, NamespaceRow]("upsert_namespace", "durable_namespace", []string{"scope", "tenant", "kind", "name"})
	listNamespacesOp  = sql.List[NamespacesFrom, NamespaceRow]("list_namespaces", "durable_namespace",
		[]sql.Filter{{Column: "scope", Op: sql.FilterGreaterOrEqual}},
		[]sql.Order{{Column: "scope"}, {Column: "tenant"}, {Column: "kind"}, {Column: "name"}}, pageSize)
)

// OwnCatalog returns the typed operation catalog of the durable plugin's own schema.
func OwnCatalog() sql.Catalog {
	return sql.Catalog{Operations: []sql.OperationDecl{
		upsertSchemaOp, listSchemasOp, upsertNamespaceOp, listNamespacesOp, upsertOwnedOp, listOwnedOp,
	}}
}

// OwnDurable is the declaration of the durable schema, which its manifest carries.
func OwnDurable() sd.Spec {
	return sd.Spec{
		Schema: &sd.Schema{
			Version:        ownVersion,
			Migrations:     []sd.Migration{{Version: 1, Kind: sd.MigrationExpand, SQL: ownMigrationSQL}, {Version: 2, Kind: sd.MigrationExpand, SQL: clearedSQL}},
			Catalog:        OwnCatalog(),
			PlatformTables: []string{"durable_namespace", "durable_owned", "durable_schema"},
		},
	}
}

// openRegistry makes the role and the schema of durable and reads its registry into the
// ledger, which is the working copy until the term of ctx ends.
func (a *activation) openRegistry(ctx context.Context) error {
	name, err := a.memory.ClaimName(ID)
	if err != nil {
		return err
	}
	role, err := driver.PluginRole(a.prefix, ID)
	if err != nil {
		return err
	}
	if err := a.ensureRoles(ctx, name, grant{role, []string{driver.PrincipalRuntimeLogin, driver.PrincipalPlatformLogin}}); err != nil {
		return fmt.Errorf("durable: own role: %w", err)
	}
	own := OwnDurable().Schema
	digest, err := own.Catalog.Digest()
	if err != nil {
		return err
	}
	src := driver.Source{Version: own.Version, Digest: digest}
	for _, m := range own.Migrations {
		src.Files = append(src.Files, driver.Migration{Version: m.Version, Mark: driver.Mark(m.Kind), SQL: m.SQL})
	}
	spec := driver.SchemaSpec{Name: name, Role: role, PlatformTables: own.PlatformTables}
	version, digest, err := driver.ApplySchema(ctx, driver.Checked(ctx, a.begin(ctx, name), spec, src, own.Catalog), spec, src)
	a.migrated(ctx, err)
	if err != nil {
		return fmt.Errorf("durable: own schema: %w", err)
	}
	if err := a.loadRegistry(ctx); err != nil {
		return fmt.Errorf("durable: load registry: %w", err)
	}
	a.memory.SetWriter(writer{a.platform, ctx})
	return a.memory.RecordSchema(ID, version, digest)
}

// loadRegistry reads the registry page by page. Another process may have led since this one
// read it last.
func (a *activation) loadRegistry(ctx context.Context) error {
	a.memory.Clear()
	return a.platform.InTx(ctx, func(tx sql.Tx) error {
		for page := (SchemasAfter{}); ; {
			rows, err := sql.ExecList(ctx, tx, listSchemasOp, page)
			if err != nil {
				return err
			}
			for _, r := range rows {
				if err := a.memory.LoadSchema(Schema{PluginID: r.PluginID, Name: r.SchemaName, Version: r.Version, Digest: r.CatalogDigest, State: r.State}); err != nil {
					return err
				}
			}
			if len(rows) < pageSize {
				break
			}
			page.PluginID = rows[len(rows)-1].PluginID
		}
		// A page begins at the last scope of the one before, whose rows it may have cut.
		for page := (NamespacesFrom{}); ; {
			rows, err := sql.ExecList(ctx, tx, listNamespacesOp, page)
			if err != nil {
				return err
			}
			for _, r := range rows {
				ns := Namespace{Scope: r.Scope, Tenant: r.Tenant, Kind: sd.Kind(r.Kind), Name: r.Name, PluginID: r.PluginID, State: r.State, ClearedBy: r.ClearedBy}
				if r.ClearedAt != nil {
					ns.ClearedAt = *r.ClearedAt
				}
				if err := a.memory.LoadNamespace(ns); err != nil {
					return err
				}
			}
			if len(rows) < pageSize {
				return a.loadOwned(ctx, tx)
			}
			last := rows[len(rows)-1].Scope
			if last == page.Scope {
				return fmt.Errorf("scope %q holds more than %d namespaces", last, pageSize)
			}
			page.Scope = last
		}
	})
}

// recordSchema records what the version table in a schema says. That table is what is in
// the database, so the registry follows it, also back: a purge that was interrupted after
// it dropped the schema left the old version on record (ADR-042 decision 4).
func (a *activation) recordSchema(pluginID string, version int, digest string) error {
	if had := a.memory.SchemaVersion(pluginID); had > version {
		a.log.Warn("durable: the schema of a plugin was behind its record and is applied again, as after a purge that was interrupted",
			"plugin", pluginID, "recorded", had, "applied", version)
	}
	return a.memory.RecordSchema(pluginID, version, digest)
}

// writer writes the registry in one term. Each write runs under the lease of the term, so
// a leader that lost its session writes nothing (ADR-064 decision 9, "Handover during a
// migration").
type writer struct {
	platform sql.Platform
	ctx      context.Context
}

var _ ledger.Writer = writer{}

// SaveSchema persists a schema row through platformSql under the durable role.
func (w writer) SaveSchema(s Schema) error {
	return save(w, upsertSchemaOp, SchemaRow{PluginID: s.PluginID, SchemaName: s.Name, Version: s.Version, CatalogDigest: s.Digest, State: s.State})
}

// SaveNamespace persists one namespace row through platformSql.
func (w writer) SaveNamespace(ns Namespace) error {
	r := NamespaceRow{Scope: ns.Scope, Tenant: ns.Tenant, Kind: string(ns.Kind), Name: ns.Name, PluginID: ns.PluginID, State: ns.State, ClearedBy: ns.ClearedBy}
	if !ns.ClearedAt.IsZero() {
		r.ClearedAt = &ns.ClearedAt
	}
	return save(w, upsertNamespaceOp, r)
}

func save[R any](w writer, op sql.Operation[R, R], row R) error {
	if w.ctx.Err() != nil {
		return kernel.ErrInactive
	}
	return w.platform.InTx(w.ctx, func(tx sql.Tx) error {
		_, err := sql.Exec(w.ctx, tx, op, row)
		return err
	})
}
