// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"

	"github.com/mutex-solutions/aiops-platform/plugins/durable/internal/ledger"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	driver "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// ownedNamespaces are those of the definitions that own one: the outbox of events (ADR-064
// decision 26) and the chains of audit (ADR-066 decision 18). The leader makes each from this
// data and never from the copy of a provider.
func ownedNamespaces() []sd.Namespace { return []sd.Namespace{events.Outbox, audit.Chains} }

// ownedNamespace returns the namespace that a definition owns, by the name of its key.
func ownedNamespace(key string) (sd.Namespace, bool) {
	for _, ns := range ownedNamespaces() {
		if ns.Key.Name() == key {
			return ns, true
		}
	}
	return sd.Namespace{}, false
}

// parseOwned reads one definitionOwned entry and refuses one that is not the namespace of
// this binary: its provider was built against another version of the definition.
func parseOwned(e map[string]any) (string, error) {
	key, _ := e["key"].(string)
	ns, ok := ownedNamespace(key)
	if !ok {
		return "", fmt.Errorf("%w: the definition of %q owns no namespace", ledger.ErrDeclaration, key)
	}
	digest, err := ns.Digest()
	if err != nil {
		return "", err
	}
	if version, _ := asInt(e["version"]); e["name"] != ns.Name || version != ns.Version || e["digest"] != digest {
		return "", fmt.Errorf("%w: the provider was built against another %s: it declares %v version %v with digest %.12v, and this binary has %s version %d with digest %.12s",
			ledger.ErrDeclaration, key, e["name"], e["version"], e["digest"], ns.Name, ns.Version, digest)
	}
	return key, nil
}

// OwnedRow is one row of durable_owned.
type OwnedRow struct {
	Key      string `sql:"key"`
	PluginID string `sql:"plugin_id"`
	State    string `sql:"state"`
}

const ownedSQL = `
create table durable_owned (
  key text not null, -- of the definition that owns the namespace
  plugin_id text not null, -- of a provider that has, or had, rights in it
  state text not null check (state in ('active', 'detached', 'purged')),
  primary key (key, plugin_id)
);`

var (
	upsertOwnedOp = sql.Upsert[OwnedRow, OwnedRow]("upsert_owned", "durable_owned", []string{"key", "plugin_id"})
	listOwnedOp   = sql.List[struct{}, OwnedRow]("list_owned", "durable_owned", nil, []sql.Order{{Column: "key"}, {Column: "plugin_id"}}, pageSize)
)

// SaveOwned persists the state of one provider through platformSql.
func (w writer) SaveOwned(o Owned) error { return save(w, upsertOwnedOp, OwnedRow(o)) }

// loadOwned reads durable_owned into the ledger. It holds a row for each plugin that ever
// provided one of a few definitions, so one page is all of it, and a longer one is refused.
func (a *activation) loadOwned(ctx context.Context, tx sql.Tx) error {
	rows, err := sql.ExecList(ctx, tx, listOwnedOp, struct{}{})
	if err != nil {
		return err
	}
	if len(rows) == pageSize {
		return fmt.Errorf("durable_owned holds %d providers or more", pageSize)
	}
	for _, r := range rows {
		if err := a.memory.LoadOwned(Owned(r)); err != nil {
			return err
		}
	}
	return nil
}

// provider names the roles of a plugin in the namespace of a definition.
func (a *activation) provider(pluginID string) (p driver.Provider, err error) {
	if p.Role, err = driver.PluginRole(a.prefix, pluginID); err != nil {
		return p, err
	}
	p.MaintenanceRole, err = driver.MaintenanceRole(a.prefix, pluginID)
	return p, err
}

// expandOwned makes the namespaces of the definitions that a mounted row provides and gives
// its roles, which exist, their rights there. The record comes first, so that a crash
// leaves no right that a detach or a purge does not know.
func (a *activation) expandOwned(ctx context.Context, pluginID string, keys []string) error {
	for _, key := range keys {
		ns, _ := ownedNamespace(key)
		p, err := a.provider(pluginID)
		if err != nil {
			return err
		}
		if err := a.memory.RecordOwned(Owned{Key: key, PluginID: pluginID, State: StateActive}); err != nil {
			return err
		}
		_, err = driver.ApplyNamespace(ctx, a.migration, a.prefix, ns)
		a.migrated(ctx, err)
		if err != nil {
			return err
		}
		if err := driver.GrantNamespace(ctx, a.migration, a.prefix, ns, p); err != nil {
			return fmt.Errorf("rights of %s in the namespace of %s: %w", pluginID, key, err)
		}
	}
	return nil
}

// revokeOwned takes what a provider holds in the namespaces of definitions, whichever
// version gave it. It may run again. A detach and a purge record what follows.
func (a *activation) revokeOwned(ctx context.Context, pluginID string) error {
	for _, o := range a.memory.Owned() {
		if o.PluginID != pluginID || o.State == StatePurged {
			continue
		}
		ns, ok := ownedNamespace(o.Key)
		if !ok {
			return fmt.Errorf("%w: this binary knows no namespace of %q", ledger.ErrDeclaration, o.Key)
		}
		p, err := a.provider(pluginID)
		if err != nil {
			return err
		}
		if err := driver.RevokeNamespace(ctx, a.migration, a.prefix, ns, p); err != nil {
			return fmt.Errorf("revoke the rights of %s in the namespace of %s: %w", pluginID, o.Key, err)
		}
	}
	return nil
}
