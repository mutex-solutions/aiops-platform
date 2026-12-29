// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the secrets definition (ADR-064 decision 13).
// Beside each value it keeps a digest of it with the tenant, the scope and the name, so a
// value that was changed or moved to another row is refused as a sealed one is. It imports
// the standard library, sdk/kernel and definitions only.
package fake

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// scope is the scope of a row by the module table, or, for a row that no table names, its
// entry and its origin.
type scope struct {
	name   string
	entry  kernel.Entry
	origin string
}

// At names one stored secret.
type At struct{ Tenant, Scope, Name string }

type key struct {
	tenant string
	scope  scope
	name   string
}

func (a At) key() key { return key{a.Tenant, scope{name: a.Scope}, a.Name} }

type stored struct {
	value  []byte
	digest [sha256.Size]byte
}

// digest covers value and the row it is for, each part after its length.
func digest(k key, value []byte) [sha256.Size]byte {
	var in []byte
	for _, part := range []string{k.tenant, k.scope.name, k.scope.origin, k.name, string(value)} {
		in = append(binary.BigEndian.AppendUint64(in, uint64(len(part))), part...)
	}
	return sha256.Sum256(in)
}

// Fake is the in-memory store, over every activation of its plugin.
type Fake struct {
	calllog.Log

	mu     sync.Mutex
	held   map[key]stored
	lookup func(kernel.Entry, string) (launch.ModuleInfo, bool)
}

// New returns the fake and the plugin that provides both keys. It takes no argument, so
// the generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{held: map[key]stored{}, lookup: func(kernel.Entry, string) (launch.ModuleInfo, bool) { return launch.ModuleInfo{}, false }}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/secrets-fake",
		Provides: []kernel.AnyKey{secrets.Key, secrets.AdminKey},
		Apply: func(c *kernel.Context, _ any) error {
			a := &admin{f: f, act: c}
			a.authz.Follow(c, tenants.AuthzKey)
			return errors.Join(secrets.AdminKey.Provide(c, a),
				secrets.Key.ProvideFor(c, func(caller *kernel.Context) secrets.Secrets { return view{f, c, f.scopeOf(caller)} }))
		},
	})
}

// Modules sets the lookup of the module table that names the scope of a caller. Without one
// each row has a scope of its own, which At, Seed and Reconcile cannot name.
func (f *Fake) Modules(lookup func(kernel.Entry, string) (launch.ModuleInfo, bool)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookup = lookup
}

func (f *Fake) scopeOf(caller *kernel.Context) scope {
	entry, _ := kernel.EntryOf(caller)
	origin, _ := loader.OriginScope.From(caller)
	f.mu.Lock()
	lookup := f.lookup
	f.mu.Unlock()
	if info, ok := lookup(entry, origin); ok && info.Scope != "" {
		return scope{name: info.Scope}
	}
	return scope{entry: entry, origin: origin}
}

// Inventory returns nothing: a fake leaves no registration behind.
func (*Fake) Inventory() []string { return nil }

// Seed stores value as name for the rows of the plugin id, or of the artifact origin when it
// is not "", as a Put of such a row under a handle of tenant does.
func (f *Fake) Seed(tenant, id, origin, name string, value []byte) {
	f.put(At{tenant, cmp.Or(origin, id), name}.key(), value)
}

func (f *Fake) put(k key, value []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held[k] = stored{append([]byte{}, value...), digest(k, value)}
}

// Damage changes what is stored at a and says whether there was a secret.
func (f *Fake) Damage(a At) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.held[a.key()]
	if ok {
		s.digest[0] ^= 1
		f.held[a.key()] = s
	}
	return ok
}

// Copy stores at to what is stored at from, unchanged, and says whether there was a secret.
func (f *Fake) Copy(from, to At) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.held[from.key()]
	if ok {
		f.held[to.key()] = s
	}
	return ok
}

// Reconcile is what a provider declares to durable: a purge drops the secrets of the scope
// name and of the tenant of ctx.
func (f *Fake) Reconcile(ctx context.Context, op durable.Operation, name string) error {
	if op != durable.OpPurge {
		return ctx.Err()
	}
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return secrets.ErrTenantRequired
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	maps.DeleteFunc(f.held, func(k key, _ stored) bool { return k.scope.name == name && k.tenant == h.Tenant() })
	return nil
}

type view struct {
	f     *Fake
	act   *kernel.Context
	scope scope
}

// enter checks a call and returns the row it is for and the end of its lease. err is what the
// call is refused with already.
func (v view) enter(ctx context.Context, method, name string, value []byte, err error) (key, func(), error) {
	v.f.Add(ctx, method, value)
	leave, ok := v.act.Enter()
	if !ok {
		return key{}, nil, fmt.Errorf("secrets fake after release: %w", kernel.ErrInactive)
	}
	h, _ := tenants.FromContext(ctx)
	if err == nil && h.Tenant() == "" {
		err = secrets.ErrTenantRequired
	}
	if err = cmp.Or(err, ctx.Err()); err != nil {
		leave()
		return key{}, nil, err
	}
	return key{h.Tenant(), v.scope, name}, leave, nil
}

func (v view) Get(ctx context.Context, name string) ([]byte, error) {
	k, leave, err := v.enter(ctx, "Get", name, nil, secrets.CheckName(name))
	if err != nil {
		return nil, err
	}
	defer leave()
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	return v.f.read(k)
}

// read is Get with the lock held.
func (f *Fake) read(k key) ([]byte, error) {
	s, ok := f.held[k]
	if !ok {
		return nil, secrets.ErrNotFound
	}
	if s.digest != digest(k, s.value) {
		return nil, secrets.ErrDamaged
	}
	return bytes.Clone(s.value), nil
}

func (v view) Put(ctx context.Context, name string, value []byte) error {
	k, leave, err := v.enter(ctx, "Put", name, value, secrets.CheckName(name))
	if err != nil {
		return err
	}
	defer leave()
	v.f.put(k, value)
	return nil
}

func (v view) PutIfAbsent(ctx context.Context, name string, value []byte) ([]byte, error) {
	k, leave, err := v.enter(ctx, "PutIfAbsent", name, value, secrets.CheckName(name))
	if err != nil {
		return nil, err
	}
	defer leave()
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	if there, err := v.f.read(k); !errors.Is(err, secrets.ErrNotFound) {
		return there, err
	}
	v.f.held[k] = stored{append([]byte{}, value...), digest(k, value)}
	return bytes.Clone(value), nil
}

func (v view) Delete(ctx context.Context, name string) error {
	k, leave, err := v.enter(ctx, "Delete", name, nil, secrets.CheckName(name))
	if err != nil {
		return err
	}
	defer leave()
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	delete(v.f.held, k)
	return nil
}

// admin is what AdminKey serves: the view of any scope.
type admin struct {
	f     *Fake
	act   *kernel.Context
	authz calllog.Followed[tenants.Authz]
}

// write runs do on the view of any scope for a caller who may, or for the site, which is no caller.
func (a *admin) write(ctx context.Context, name string, do func(view) error) error {
	leave, ok := a.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if who, ok := identities.FromContext(ctx); ok {
		check := a.authz.Get()
		if check == nil {
			return tenants.ErrDenied
		}
		if err := (*check).Check(ctx, who.Subject(), tenants.SecretsWrite); err != nil {
			return err
		}
	}
	if err := secrets.CheckScope(name); err != nil {
		return err
	}
	return do(view{a.f, a.act, scope{name: name}})
}

func (a *admin) Put(ctx context.Context, scope, name string, value []byte) error {
	return a.write(ctx, scope, func(v view) error { return v.Put(ctx, name, value) })
}

func (a *admin) Delete(ctx context.Context, scope, name string) error {
	return a.write(ctx, scope, func(v view) error { return v.Delete(ctx, name) })
}

func (a *admin) Names(ctx context.Context, id string) (names []string, _ error) {
	at, leave, err := view{a.f, a.act, scope{name: id}}.enter(ctx, "Names", "", nil, secrets.CheckScope(id))
	if err != nil {
		return nil, err
	}
	defer leave()
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	for k := range a.f.held {
		if k.tenant == at.tenant && k.scope == at.scope {
			names = append(names, k.name)
		}
	}
	slices.Sort(names)
	return names, nil
}
