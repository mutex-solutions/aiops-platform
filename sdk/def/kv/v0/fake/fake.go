// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the kv definition (07-c4-plugin-sdk.md:1472;
// ADR-064 decision 10). Entries are isolated by caller scope, tenant and key; TTL uses
// the injected clock; SetTx and DeleteTx join a sql.Tx through AfterCommit so a
// rollback leaves nothing written. It imports the standard library, sdk/kernel,
// sdk/def and the driver-free sdk/def/sql/v0 only.
package fake

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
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

type entryKey struct {
	scope  scope
	tenant string
	key    string
}

type entry struct {
	value   []byte
	expires time.Time
}

// Fake is the in-memory kv store. SweepEvery is how often an activation sweeps, a minute by
// default; set it before the plugin mounts. Inventory returns nothing: the fake registers
// nothing.
type Fake struct {
	calllog.Log
	SweepEvery time.Duration

	mu      sync.Mutex
	entries map[entryKey]entry
	lookup  func(kernel.Entry, string) (launch.ModuleInfo, bool)
	now     func() time.Time
}

// New returns the fake and the plugin that provides kv.Key. It takes no argument,
// so the generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) { return NewWith(time.Now) }

// NewWith returns the fake using now for TTL checks and its plugin.
func NewWith(now func() time.Time) (*Fake, kernel.Plugin) {
	f := &Fake{SweepEvery: time.Minute, entries: map[entryKey]entry{}, now: now}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/kv-fake",
		Provides: []kernel.AnyKey{kv.Key},
		Apply: func(c *kernel.Context, _ any) error {
			c.Go("kv fake sweep", func(ctx context.Context) error {
				for tick := time.NewTicker(f.SweepEvery); ; {
					select {
					case <-ctx.Done():
						tick.Stop()
						return nil
					case <-tick.C:
						f.sweep()
					}
				}
			})
			return kv.Key.ProvideFor(c, func(caller *kernel.Context) kv.KV { return &view{f: f, act: c, caller: caller} })
		},
	})
}

// Modules sets the lookup of the module table that names the scope of a caller.
func (f *Fake) Modules(lookup func(kernel.Entry, string) (launch.ModuleInfo, bool)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookup = lookup
}

// Inventory returns nothing: a fake leaves no registration behind.
func (*Fake) Inventory() []string { return nil }

// Drained is what a provider registers with the launcher.
func (f *Fake) Drained(ctx context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.entries) == 0, ctx.Err()
}

// Reconcile is what a provider declares to durable: a purge drops the entries of scope and
// of the tenant of ctx.
func (f *Fake) Reconcile(ctx context.Context, op durable.Operation, name string) error {
	if op != durable.OpPurge {
		return ctx.Err()
	}
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return kv.ErrTenantRequired
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for k := range f.entries {
		if k.scope.name == name && k.tenant == h.Tenant() {
			delete(f.entries, k)
		}
	}
	return nil
}

// Rows counts the entries of tenant in every scope, expired ones included.
func (f *Fake) Rows(tenant string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for k := range f.entries {
		if k.tenant == tenant {
			n++
		}
	}
	return n
}

func (f *Fake) sweep() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, now := 0, f.now()
	for k, e := range f.entries {
		if e.expired(now) {
			delete(f.entries, k)
			n++
		}
	}
	return n
}

func (e entry) expired(now time.Time) bool { return !e.expires.IsZero() && !now.Before(e.expires) }

type view struct {
	f           *Fake
	act, caller *kernel.Context
}

var _ kv.KV = (*view)(nil)

func (v *view) enter() (func(), error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("kv fake after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}

func (v *view) scope() scope {
	entry, _ := kernel.EntryOf(v.caller)
	origin, _ := loader.OriginScope.From(v.caller)
	v.f.mu.Lock()
	lookup := v.f.lookup
	v.f.mu.Unlock()
	if lookup != nil {
		if info, ok := lookup(entry, origin); ok && info.Scope != "" {
			return scope{name: info.Scope}
		}
	}
	return scope{entry: entry, origin: origin}
}

// call checks a call and runs fn with the entry that it names, under a lease on the fake.
func (v *view) call(tenant, key string, ttl time.Duration, fn func(entryKey)) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	if err := kv.CheckKey(key); err != nil {
		return err
	}
	switch {
	case ttl < 0:
		return kv.ErrInvalidTTL
	case tenant == "":
		return kv.ErrTenantRequired
	}
	fn(entryKey{v.scope(), tenant, key})
	return nil
}

func (v *view) callCtx(ctx context.Context, method, key string, value []byte, ttl time.Duration, fn func(entryKey)) error {
	v.f.Add(ctx, method, value)
	if err := ctx.Err(); err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	return v.call(h.Tenant(), key, ttl, fn)
}

func (v *view) callTx(tx sql.Tx, method, key string, value []byte, ttl time.Duration, fn func(entryKey)) error {
	if tx == nil {
		return errors.New("kv fake: the call needs a transaction")
	}
	v.f.AddFor(tx.Tenant(), method, value)
	return v.call(tx.Tenant().Tenant(), key, ttl, func(k entryKey) { tx.AfterCommit(func() { fn(k) }) })
}

// entry returns the entry of a call that is made now, whenever it is written.
func (f *Fake) entry(value []byte, ttl time.Duration) entry {
	e := entry{value: clone(value)}
	if ttl > 0 {
		e.expires = f.now().Add(ttl)
	}
	return e
}

func (f *Fake) set(k entryKey, e entry) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries[k] = e
}

func (f *Fake) remove(k entryKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.entries, k)
}

// clone copies a value; a nil one becomes empty.
func clone(value []byte) []byte { return append([]byte{}, value...) }

func (v *view) Get(ctx context.Context, key string) (value []byte, found bool, err error) {
	err = v.callCtx(ctx, "Get", key, nil, 0, func(k entryKey) {
		v.f.mu.Lock()
		defer v.f.mu.Unlock()
		if e, ok := v.f.entries[k]; ok && !e.expired(v.f.now()) {
			value, found = clone(e.value), true
		}
	})
	return value, found, err
}

func (v *view) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	e := v.f.entry(value, ttl)
	return v.callCtx(ctx, "Set", key, value, ttl, func(k entryKey) { v.f.set(k, e) })
}

func (v *view) Delete(ctx context.Context, key string) error {
	return v.callCtx(ctx, "Delete", key, nil, 0, v.f.remove)
}

func (v *view) SetTx(tx sql.Tx, key string, value []byte, ttl time.Duration) error {
	e := v.f.entry(value, ttl)
	return v.callTx(tx, "SetTx", key, value, ttl, func(k entryKey) { v.f.set(k, e) })
}

func (v *view) DeleteTx(tx sql.Tx, key string) error {
	return v.callTx(tx, "DeleteTx", key, nil, 0, v.f.remove)
}

func (v *view) Sweep(ctx context.Context) (int, error) {
	leave, err := v.enter()
	if err != nil {
		return 0, err
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return v.f.sweep(), nil
}

func (v *view) Drained(ctx context.Context) (bool, error) { return v.f.Drained(ctx) }
