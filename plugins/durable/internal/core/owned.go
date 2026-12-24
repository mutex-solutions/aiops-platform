// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"slices"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	driver "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// ownedNamespace returns the namespace that a definition owns, by the name of its key. The
// outbox of events is the one instance at S3 (ADR-064 decision 26). The leader makes it
// from this data and never from the copy of a provider.
func ownedNamespace(key string) (sd.Namespace, bool) {
	if key == events.Key.Name() {
		return events.Outbox, true
	}
	return sd.Namespace{}, false
}

// parseOwned reads one definitionOwned entry and refuses one that is not the namespace of
// this binary: its provider was built against another version of the definition.
func parseOwned(e map[string]any) (string, error) {
	key, _ := e["key"].(string)
	ns, ok := ownedNamespace(key)
	if !ok {
		return "", fmt.Errorf("%w: the definition of %q owns no namespace", ErrDeclaration, key)
	}
	digest, err := ns.Digest()
	if err != nil {
		return "", err
	}
	if version, _ := asInt(e["version"]); e["name"] != ns.Name || version != ns.Version || e["digest"] != digest {
		return "", fmt.Errorf("%w: the provider was built against another %s: it declares %v version %v with digest %.12v, and this binary has %s version %d with digest %.12s",
			ErrDeclaration, key, e["name"], e["version"], e["digest"], ns.Name, ns.Version, digest)
	}
	return key, nil
}

// Owned records what one provider holds of the namespace of a definition: active while it
// has its rights and policy there, and detached once they are revoked. The namespace itself
// has no record and is never dropped (ADR-064 decision 12).
type Owned struct{ Key, PluginID, State string }

// RecordOwned records the state of a provider in the namespace of a definition.
func (m *Memory) RecordOwned(o Owned) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := Owned{Key: o.Key, PluginID: o.PluginID}
	if m.owned[k] == o.State {
		return nil
	}
	if m.writer != nil {
		if err := m.writer.SaveOwned(o); err != nil {
			return err
		}
	}
	m.owned[k] = o.State
	return nil
}

// Owned lists the providers of every definition-owned namespace, sorted.
func (m *Memory) Owned() []Owned {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Owned
	for k, state := range m.owned {
		out = append(out, Owned{k.Key, k.PluginID, state})
	}
	slices.SortFunc(out, func(a, b Owned) int { return slices.Compare([]string{a.Key, a.PluginID}, []string{b.Key, b.PluginID}) })
	return out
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
	a.memory.mu.Lock()
	defer a.memory.mu.Unlock()
	for _, r := range rows {
		if !validState(r.State) {
			return fmt.Errorf("%w: registry row of a provider %+v", ErrDeclaration, r)
		}
		a.memory.owned[Owned{Key: r.Key, PluginID: r.PluginID}] = r.State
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
		if err := a.memory.RecordOwned(Owned{key, pluginID, StateActive}); err != nil {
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
			return fmt.Errorf("%w: this binary knows no namespace of %q", ErrDeclaration, o.Key)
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

// moveOwned records the state of a plugin in each namespace that it has, or had, rights in.
func (m *Memory) moveOwned(pluginID, state string) error {
	for _, o := range m.Owned() {
		if o.PluginID == pluginID && o.State != StatePurged {
			if err := m.RecordOwned(Owned{o.Key, pluginID, state}); err != nil {
				return err
			}
		}
	}
	return nil
}
