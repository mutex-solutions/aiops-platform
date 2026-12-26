// SPDX-License-Identifier: Apache-2.0

// Package ledger is the working copy of the registry that the leader of durable keeps: the
// names, the schemas, the tenant namespaces and the providers of a definition-owned one,
// each change written through a Writer first. Package core reads the tables into it.
package ledger

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"sync"
	"time"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
)

// ErrDeclaration refuses a declaration or a record that is malformed (ADR-064 decision 26).
var ErrDeclaration = errors.New("durable: invalid declaration")

// States of a registry record (ADR-064 decision 9): disable keeps active, remove detaches
// and purge drops. A purged record stays, since it holds its derived name (decision 26), and
// a purge that was interrupted leaves its records as they were (ADR-042 decision 4).
const (
	StateActive   = "active"
	StateDetached = "detached"
	StatePurged   = "purged"
)

// Writer persists registry changes outside the in-memory ledger (ADR-064 decisions 9 and
// 21). It deletes nothing: a record outlives its namespace.
type Writer interface {
	SaveSchema(s Schema) error
	SaveNamespace(ns Namespace) error
	SaveOwned(o Owned) error
}

// Memory is the ledger of the leader: name claims, schemas and tenant namespaces, each
// change written through its Writer first (ADR-064 decisions 9, 26 and 27).
type Memory struct {
	mu      sync.Mutex
	names   *NameRegistry
	writer  Writer
	schemas map[string]Schema // by plugin id
	spaces  map[spaceKey]spaceRecord
	owned   map[Owned]string // the state, by key and plugin id
}

// Schema is one record of the registry for the derived name of a plugin: its schema with
// the applied version, or version 0 for one that has roles alone, whose digest is empty, or
// a schema that is not applied yet.
type Schema struct {
	PluginID string
	Name     string
	Version  int
	Digest   string
	State    string
}

type spaceKey struct {
	Scope  string
	Tenant string
	Kind   sd.Kind
	Name   string
}

type spaceRecord struct {
	PluginID  string
	State     string
	ClearedBy string
	ClearedAt time.Time
}

// Namespace is one recorded tenant namespace. A purged external one that an operator cleared
// by hand names who recorded that and when (ADR-042 decision 11); "" is the plugin itself.
type Namespace struct {
	Scope     string
	Tenant    string
	Kind      sd.Kind
	Name      string
	PluginID  string
	State     string
	ClearedBy string
	ClearedAt time.Time
}

func validState(s string) bool {
	return s == StateActive || s == StateDetached || s == StatePurged
}

// NewMemory returns an empty in-memory ledger.
func NewMemory() *Memory {
	return &Memory{names: NewNameRegistry(), schemas: map[string]Schema{}, spaces: map[spaceKey]spaceRecord{}, owned: map[Owned]string{}}
}

// SetWriter installs the durable writer used to persist registry changes. A nil
// writer keeps the ledger in memory only.
func (m *Memory) SetWriter(w Writer) {
	m.mu.Lock()
	m.writer = w
	m.mu.Unlock()
}

// Clear empties the ledger before a new term reads the registry.
func (m *Memory) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.names, m.schemas, m.spaces, m.owned = NewNameRegistry(), map[string]Schema{}, map[spaceKey]spaceRecord{}, map[Owned]string{}
}

// LoadSchema loads a schema row read from the durable registry without persisting it.
func (m *Memory) LoadSchema(s Schema) error {
	if s.PluginID == "" || s.Name == "" || s.Version < 0 || !validState(s.State) {
		return fmt.Errorf("%w: registry schema row %+v", ErrDeclaration, s)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.names.hold(s.Name, s.PluginID); err != nil {
		return err
	}
	m.schemas[s.PluginID] = s
	return nil
}

// LoadNamespace loads a namespace row read from the durable registry without persisting
// it. Its plugin id holds the derived name of its job kinds (ADR-064 decision 26).
func (m *Memory) LoadNamespace(ns Namespace) error {
	k, err := key(ns)
	if err != nil {
		return err
	}
	if !validState(ns.State) {
		return fmt.Errorf("%w: registry namespace row %+v", ErrDeclaration, ns)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.names.Claim(ns.PluginID); err != nil {
		return err
	}
	m.spaces[k] = spaceRecord{ns.PluginID, ns.State, ns.ClearedBy, ns.ClearedAt}
	return nil
}

func key(ns Namespace) (spaceKey, error) {
	if ns.Scope == "" || ns.Tenant == "" || ns.Name == "" {
		return spaceKey{}, fmt.Errorf("%w: namespace needs scope, tenant and name", ErrDeclaration)
	}
	if _, ok := KeyOfKind(ns.Kind); !ok {
		return spaceKey{}, fmt.Errorf("%w: unknown namespace kind %q", ErrDeclaration, ns.Kind)
	}
	return spaceKey{Scope: ns.Scope, Tenant: ns.Tenant, Kind: ns.Kind, Name: ns.Name}, nil
}

// ClaimName claims the derived name of pluginID, refusing a collision with another
// id, detached or purged entries included (ADR-064 decision 26).
func (m *Memory) ClaimName(pluginID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.names.Claim(pluginID)
}

// ClaimSchema records the derived name of a plugin before its roles and its schema are
// made, at version 0. The digest of a schema that is about to be made says that there is
// one to drop, whatever version the leader comes to record. What the registry holds
// already stays, but for a purged record, which begins again.
func (m *Memory) ClaimSchema(pluginID, digest string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	name, err := m.names.Claim(pluginID)
	if err != nil {
		return err
	}
	s, ok := m.schemas[pluginID]
	if !ok || s.State == StatePurged {
		s = Schema{PluginID: pluginID, Name: name, State: m.stateOf(pluginID)}
	}
	if s.Version == 0 {
		s.Digest = digest
	}
	return m.save(s)
}

// RecordSchema records the applied version and catalog digest of a plugin's schema, as the
// version table in the schema has them. The state of a known schema stays.
func (m *Memory) RecordSchema(pluginID string, version int, digest string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	name, err := m.names.Claim(pluginID)
	if err != nil {
		return err
	}
	if version < 1 {
		return fmt.Errorf("%w: schema %q needs a positive version", ErrDeclaration, name)
	}
	state := m.schemas[pluginID].State
	if state == "" || state == StatePurged {
		state = m.stateOf(pluginID)
	}
	return m.save(Schema{PluginID: pluginID, Name: name, Version: version, Digest: digest, State: state})
}

// save writes a changed schema record and then keeps it. m.mu is held.
func (m *Memory) save(s Schema) error {
	if m.schemas[s.PluginID] == s {
		return nil
	}
	if m.writer != nil {
		if err := m.writer.SaveSchema(s); err != nil {
			return err
		}
	}
	m.schemas[s.PluginID] = s
	return nil
}

// Scopes lists the scopes of which the registry holds a record in state: of a namespace, and
// of a schema, whose scope is its plugin id.
func (m *Memory) Scopes(state string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	found := map[string]bool{}
	for id, s := range m.schemas {
		if s.State == state {
			found[id] = true
		}
	}
	for k, rec := range m.spaces {
		if rec.State == state {
			found[k.Scope] = true
		}
	}
	return slices.Sorted(maps.Keys(found))
}

// Known reports whether the registry holds a record of a scope that is not purged.
func (m *Memory) Known(scope string) bool { return m.Holds(scope, StateActive, StateDetached) }

// Holds reports whether the registry holds a record of a scope in one of states.
func (m *Memory) Holds(scope string, states ...string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.Contains(states, m.schemas[scope].State) {
		return true
	}
	for k, rec := range m.spaces {
		if k.Scope == scope && slices.Contains(states, rec.State) {
			return true
		}
	}
	return false
}

// Schema returns the record of a plugin's schema and roles, unless it is purged.
func (m *Memory) Schema(pluginID string) (Schema, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.schemas[pluginID]
	return s, ok && s.State != StatePurged
}

// stateOf is the state of a new record of a scope: detached where the scope is, as when a
// second candidate of it declares more, and active otherwise. m.mu is held.
func (m *Memory) stateOf(scope string) string {
	if m.schemas[scope].State == StateDetached {
		return StateDetached
	}
	for k, rec := range m.spaces {
		if k.Scope == scope && rec.State == StateDetached {
			return StateDetached
		}
	}
	return StateActive
}

// Detach marks what the registry holds of a scope detached: kept, not dropped.
func (m *Memory) Detach(scope string) error { return m.move(scope, StateActive, StateDetached) }

// Attach marks what Detach marked active again.
func (m *Memory) Attach(scope string) error { return m.move(scope, StateDetached, StateActive) }

func (m *Memory) move(scope, from, to string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.schemas[scope]; ok && s.State == from {
		s.State = to
		if err := m.save(s); err != nil {
			return err
		}
	}
	for k, rec := range m.spaces {
		if k.Scope == scope && rec.State == from {
			if err := m.saveSpace(k, spaceRecord{PluginID: rec.PluginID, State: to}); err != nil {
				return err
			}
		}
	}
	return nil
}

// SchemaVersion returns the applied version of a plugin's schema, 0 for none.
func (m *Memory) SchemaVersion(pluginID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.schemas[pluginID].Version
}

// Detached reports whether the schema of pluginID is detached.
func (m *Memory) Detached(pluginID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.schemas[pluginID].State == StateDetached
}

// RecordNamespace records a namespace of a scope and tenant, with the plugin that needed it
// first: the rows of several plugins under one artifact share its scope, and so its
// prefixes (ADR-064 decision 26). A known record stays as it is, unless it is purged.
func (m *Memory) RecordNamespace(pluginID, scope, tenant string, kind sd.Kind, name string) error {
	k, err := key(Namespace{Scope: scope, Tenant: tenant, Kind: kind, Name: name})
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec, ok := m.spaces[k]; ok && rec.State != StatePurged {
		return nil
	}
	return m.saveSpace(k, spaceRecord{PluginID: pluginID, State: m.stateOf(scope)})
}

// saveSpace writes a changed namespace record and then keeps it. m.mu is held.
func (m *Memory) saveSpace(k spaceKey, rec spaceRecord) error {
	if m.writer != nil {
		if err := m.writer.SaveNamespace(k.namespace(rec)); err != nil {
			return err
		}
	}
	m.spaces[k] = rec
	return nil
}

func (k spaceKey) namespace(rec spaceRecord) Namespace {
	return Namespace{Scope: k.Scope, Tenant: k.Tenant, Kind: k.Kind, Name: k.Name, PluginID: rec.PluginID, State: rec.State, ClearedBy: rec.ClearedBy, ClearedAt: rec.ClearedAt}
}

// Purged marks every namespace of scope and tenant purged, and with schema the schema and
// the roles of the plugin.
func (m *Memory) Purged(scope, tenant string, schema bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, rec := range m.spaces {
		if k.Scope == scope && k.Tenant == tenant && rec.State != StatePurged {
			if err := m.saveSpace(k, spaceRecord{PluginID: rec.PluginID, State: StatePurged}); err != nil {
				return err
			}
		}
	}
	if s, ok := m.schemas[scope]; ok && schema {
		return m.save(Schema{PluginID: scope, Name: s.Name, State: StatePurged})
	}
	return nil
}

// PurgedExternal marks the external namespaces names of a plugin and tenant purged: by the
// plugin itself for "", and else cleared by hand by whom. One that is purged already keeps what
// it says, and one that is not on record is left out.
func (m *Memory) PurgedExternal(pluginID, tenant, by string, names []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	to := spaceRecord{State: StatePurged, ClearedBy: by}
	if by != "" {
		to.ClearedAt = time.Now().UTC()
	}
	for _, name := range names {
		k := spaceKey{Scope: pluginID, Tenant: tenant, Kind: sd.KindExternal, Name: name}
		if rec, ok := m.spaces[k]; ok && rec.State != StatePurged {
			to.PluginID = rec.PluginID
			if err := m.saveSpace(k, to); err != nil {
				return err
			}
		}
	}
	return nil
}

// OtherTenants lists the tenants, but for tenant, of whom the registry holds a namespace of
// scope that is not purged.
func (m *Memory) OtherTenants(scope, tenant string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	found := map[string]bool{}
	for k, rec := range m.spaces {
		if k.Scope == scope && k.Tenant != tenant && rec.State != StatePurged {
			found[k.Tenant] = true
		}
	}
	return slices.Sorted(maps.Keys(found))
}

// Namespaces returns the namespaces recorded for scope and tenant, purged ones included,
// sorted.
func (m *Memory) Namespaces(scope, tenant string) []Namespace {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Namespace, 0)
	for k, rec := range m.spaces {
		if k.Scope == scope && k.Tenant == tenant {
			out = append(out, k.namespace(rec))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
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

// LoadOwned loads the state of a provider read from the durable registry.
func (m *Memory) LoadOwned(o Owned) error {
	if !validState(o.State) {
		return fmt.Errorf("%w: registry row of a provider %+v", ErrDeclaration, o)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.owned[Owned{Key: o.Key, PluginID: o.PluginID}] = o.State
	return nil
}

// MoveOwned records the state of a plugin in each namespace that it has, or had, rights in.
func (m *Memory) MoveOwned(pluginID, state string) error {
	for _, o := range m.Owned() {
		if o.PluginID == pluginID && o.State != StatePurged {
			if err := m.RecordOwned(Owned{o.Key, pluginID, state}); err != nil {
				return err
			}
		}
	}
	return nil
}

// KeyOfKind is the name of the definition key whose provider may declare a namespace kind,
// which is that of the kind (ADR-064 decision 9), but for external, which has no provider.
func KeyOfKind(kind sd.Kind) (string, bool) {
	return string(kind), slices.Contains([]sd.Kind{sd.KindKV, sd.KindBlob, sd.KindJobs, sd.KindEvents, sd.KindSecrets, sd.KindSidecars, sd.KindExternal}, kind)
}
