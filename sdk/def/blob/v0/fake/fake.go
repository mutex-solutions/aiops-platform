// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the blob definition, for tests only
// (07-c4-plugin-sdk.md:1473; DR-15; ADR-064 decision 16). Objects are isolated by caller
// scope, tenant and key. It imports the standard library, sdk/kernel and sdk/def only.
package fake

import (
	"context"
	"fmt"
	"maps"
	"sync"

	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// MaxObject is the size of the largest object that the fake takes.
const MaxObject = 64 << 20

// scope is the scope of a row by the module table, or, for a row that no table names, its
// entry and its origin.
type scope struct {
	name   string
	entry  kernel.Entry
	origin string
}

type objectKey struct {
	scope       scope
	tenant, key string
}

// Fake is the in-memory object store.
type Fake struct {
	calllog.Log

	mu      sync.Mutex
	objects map[objectKey][]byte
	lookup  func(kernel.Entry, string) (launch.ModuleInfo, bool)
}

// New returns the fake and the plugin that provides blob.Key.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{objects: map[objectKey][]byte{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/blob-fake", Provides: []kernel.AnyKey{blob.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return blob.Key.ProvideFor(c, func(caller *kernel.Context) blob.Blob { return view{f: f, act: c, caller: caller} })
		}})
}

// Modules sets the lookup of the module table that names the scope of a caller.
func (f *Fake) Modules(lookup func(kernel.Entry, string) (launch.ModuleInfo, bool)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookup = lookup
}

// Inventory returns nothing: the fake registers nothing.
func (*Fake) Inventory() []string { return nil }

// Drained is what a provider registers with the launcher.
func (f *Fake) Drained(ctx context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objects) == 0, ctx.Err()
}

// Reconcile is what a provider declares to durable: a purge drops the objects of scope and
// of the tenant of ctx.
func (f *Fake) Reconcile(ctx context.Context, op durable.Operation, name string) error {
	if op != durable.OpPurge {
		return ctx.Err()
	}
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return blob.ErrTenantRequired
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	maps.DeleteFunc(f.objects, func(k objectKey, _ []byte) bool { return k.scope.name == name && k.tenant == h.Tenant() })
	return ctx.Err()
}

type view struct {
	f           *Fake
	act, caller *kernel.Context
}

func (v view) scope() scope {
	entry, _ := kernel.EntryOf(v.caller)
	origin, _ := loader.OriginScope.From(v.caller)
	if v.f.lookup != nil {
		if info, ok := v.f.lookup(entry, origin); ok && info.Scope != "" {
			return scope{name: info.Scope}
		}
	}
	return scope{entry: entry, origin: origin}
}

// call checks a call and runs fn with the object that it names, under a lease on the fake.
func (v view) call(ctx context.Context, method, key string, value []byte, fn func(objectKey)) error {
	v.f.Add(ctx, method, value)
	leave, ok := v.act.Enter()
	if !ok {
		return fmt.Errorf("blob fake after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := blob.CheckKey(key); err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return blob.ErrTenantRequired
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	fn(objectKey{v.scope(), h.Tenant(), key})
	return nil
}

// clone copies a value; a nil one becomes empty.
func clone(value []byte) []byte { return append([]byte{}, value...) }

func (v view) Put(ctx context.Context, key string, value []byte) error {
	if len(value) > MaxObject {
		return blob.ErrTooLarge
	}
	return v.call(ctx, "Put", key, value, func(k objectKey) { v.f.objects[k] = clone(value) })
}

func (v view) Get(ctx context.Context, key string) (value []byte, found bool, err error) {
	err = v.call(ctx, "Get", key, nil, func(k objectKey) {
		if b, ok := v.f.objects[k]; ok {
			value, found = clone(b), true
		}
	})
	return value, found, err
}

func (v view) Delete(ctx context.Context, key string) error {
	return v.call(ctx, "Delete", key, nil, func(k objectKey) { delete(v.f.objects, k) })
}

func (v view) Drained(ctx context.Context) (bool, error) { return v.f.Drained(ctx) }
