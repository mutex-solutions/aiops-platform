// SPDX-License-Identifier: Apache-2.0

// Package kvtest is the test-distribution provider of kv.Key. It keeps the entries in
// memory with TTL, joins a sql.Tx through AfterCommit and takes part as every provider of a
// durable-class key does: it registers Drained() with the launcher, sweeps, and declares the
// reconciler of the kv namespaces where a durable row runs. Its entries are lost when it
// leaves. It is written apart from the fake of the definition, since the gate refuses every
// row of a binary that links a fake (ADR-060 decision 58).
package kvtest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ID is the plugin id.
const ID = "aiops-test/kv-test"

// Dispatched is the message that the row logs for each call of its reconciler, with the
// attributes op, scope and tenant, so that a case sees what durable dispatched in a process
// of the test distribution (ADR-064 decision 9).
const Dispatched = "kv-test: durable dispatched"

// Plugin is the test provider. Each activation starts with an empty store.
var Plugin = provider(func() *store { return newStore(time.Now) }, time.Minute)

// New returns the plugin.
func New() kernel.Plugin { return Plugin }

func provider(open func() *store, sweepEvery time.Duration) kernel.Plugin {
	return kernel.Define(kernel.Plugin{
		ID:       ID,
		Inject:   []kernel.Dep{kernel.Need(launch.ModuleTableKey), kernel.Need(launch.DrainedKey), kernel.Need(kernel.LoggerKey)},
		Provides: []kernel.AnyKey{kv.Key},
		Apply: func(c *kernel.Context, _ any) error {
			s, modules := open(), launch.ModuleTableKey.Of(c)
			if err := kv.Key.ProvideFor(c, func(caller *kernel.Context) kv.KV {
				return &view{s: s, act: c, modules: modules, caller: caller}
			}); err != nil {
				return err
			}
			if err := launch.DrainedKey.Of(c).Register(c, kv.Key, s.drained); err != nil {
				return err
			}
			c.When([]kernel.Dep{kernel.Need(durable.Key)}, func(d *kernel.Context) error {
				log := kernel.LoggerKey.Of(c).For(d)
				return durable.Key.Of(d).Declare(d, durable.KindKV, func(ctx context.Context, op durable.Operation, scope string) error {
					h, _ := tenants.FromContext(ctx)
					log.InfoContext(ctx, Dispatched, "op", string(op), "scope", scope, "tenant", h.Tenant())
					if op != durable.OpPurge {
						return nil // a scope has a place in the store with its first entry
					}
					return s.purge(scope, h.Tenant())
				})
			})
			c.Go("kv-test sweep", func(ctx context.Context) error {
				for tick := time.NewTicker(sweepEvery); ; {
					select {
					case <-ctx.Done():
						tick.Stop()
						return nil
					case <-tick.C:
						s.remove(s.expired)
					}
				}
			})
			return nil
		},
	})
}

type key struct{ scope, tenant, name string }

type entry struct {
	value   []byte
	expires time.Time
}

type store struct {
	mu      sync.Mutex
	entries map[key]entry
	now     func() time.Time
}

func newStore(now func() time.Time) *store { return &store{entries: map[key]entry{}, now: now} }

func (s *store) expired(_ key, e entry) bool {
	return !e.expires.IsZero() && !s.now().Before(e.expires)
}

// remove drops the entries that match and returns their number.
func (s *store) remove(match func(key, entry) bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for k, e := range s.entries {
		if match(k, e) {
			delete(s.entries, k)
			n++
		}
	}
	return n
}

func (s *store) purge(scope, tenant string) error {
	if tenant == "" {
		return kv.ErrTenantRequired
	}
	s.remove(func(k key, _ entry) bool { return k.scope == scope && k.tenant == tenant })
	return nil
}

func (s *store) drained(ctx context.Context) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries) == 0, ctx.Err()
}

// entry returns the entry of a call that is made now, whenever it is written.
func (s *store) entry(value []byte, ttl time.Duration) entry {
	e := entry{value: clone(value)}
	if ttl > 0 {
		e.expires = s.now().Add(ttl)
	}
	return e
}

func (s *store) set(k key, e entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[k] = e
}

func (s *store) delete(k key) { s.remove(func(other key, _ entry) bool { return other == k }) }

type view struct {
	s           *store
	act, caller *kernel.Context
	modules     launch.ModuleTable
}

var _ kv.KV = (*view)(nil)

// clone copies a value; a nil one becomes empty.
func clone(value []byte) []byte { return append([]byte{}, value...) }

// call checks a call and runs fn with the entry that it names, under a lease on the row.
func (v *view) call(tenant, name string, ttl time.Duration, fn func(key)) error {
	leave, ok := v.act.Enter()
	if !ok {
		return fmt.Errorf("kv-test after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := kv.CheckKey(name); err != nil {
		return err
	}
	switch {
	case ttl < 0:
		return kv.ErrInvalidTTL
	case tenant == "":
		return kv.ErrTenantRequired
	}
	origin, _ := loader.OriginScope.From(v.caller)
	if e, ok := kernel.EntryOf(v.caller); ok {
		if info, ok := v.modules.Lookup(e, origin); ok && info.Scope != "" {
			fn(key{info.Scope, tenant, name})
			return nil
		}
	}
	return errors.New("kv-test: the caller has no scope in the module table")
}

func (v *view) callCtx(ctx context.Context, name string, ttl time.Duration, fn func(key)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	return v.call(h.Tenant(), name, ttl, fn)
}

func (v *view) callTx(tx sql.Tx, name string, ttl time.Duration, fn func(key)) error {
	if tx == nil {
		return errors.New("kv-test: the call needs a transaction")
	}
	return v.call(tx.Tenant().Tenant(), name, ttl, func(k key) { tx.AfterCommit(func() { fn(k) }) })
}

func (v *view) Get(ctx context.Context, name string) (value []byte, found bool, err error) {
	err = v.callCtx(ctx, name, 0, func(k key) {
		v.s.mu.Lock()
		defer v.s.mu.Unlock()
		if e, ok := v.s.entries[k]; ok && !v.s.expired(k, e) {
			value, found = clone(e.value), true
		}
	})
	return value, found, err
}

func (v *view) Set(ctx context.Context, name string, value []byte, ttl time.Duration) error {
	e := v.s.entry(value, ttl)
	return v.callCtx(ctx, name, ttl, func(k key) { v.s.set(k, e) })
}

func (v *view) Delete(ctx context.Context, name string) error {
	return v.callCtx(ctx, name, 0, v.s.delete)
}

func (v *view) SetTx(tx sql.Tx, name string, value []byte, ttl time.Duration) error {
	e := v.s.entry(value, ttl)
	return v.callTx(tx, name, ttl, func(k key) { v.s.set(k, e) })
}

func (v *view) DeleteTx(tx sql.Tx, name string) error { return v.callTx(tx, name, 0, v.s.delete) }

func (v *view) Sweep(ctx context.Context) (int, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return 0, fmt.Errorf("kv-test after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return v.s.remove(v.s.expired), nil
}

func (v *view) Drained(ctx context.Context) (bool, error) { return v.s.drained(ctx) }
