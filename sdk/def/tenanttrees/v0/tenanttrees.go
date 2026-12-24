// SPDX-License-Identifier: Apache-2.0

// Package tenanttrees is the definition of the key tenantTrees, by which a dispatcher knows
// that the tree of a tenant is mounted before it looks a contribution up or asks a gate for
// that tenant (03-c3-kernel.md section 3; 07-c4-plugin-sdk.md sections 3.4 and 4.1).
//
// Its provider mounts one copy of each row of tenant scope in the tree of each tenant of the
// directory: an entry of the loader with the id "@<tenant>/<row id>", under tenants.Scope,
// where data is reached through the seven bound keys alone (ADR-065 decisions 4 and 5).
//
// The package imports the standard library and sdk/kernel only.
package tenanttrees

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the tenantTrees key, class `-` (open), at major 0 (00-decisions.md section 4.1).
var Key = kernel.NewKey[Trees]("tenantTrees", 0)

// ErrNoTree reports a tenant whose tree is not mounted. It says nothing of why: the tenant may
// be new, suspended or unknown, or the provider may be starting. A job snoozes on it, a gate
// denies and a synchronous path answers 503.
var ErrNoTree = errors.New("tenanttrees: the tree of the tenant is not mounted")

// Trees is what Key serves.
type Trees interface {
	// Ensure returns nil once the tree of the tenant whose handle ctx carries is mounted, with
	// an entry for each row that is to run there. That a copy is ACTIVE it does not say: for one
	// that is not, tenants.Table answers ErrNotMounted and a gate denies. Until S4b every tree is
	// mounted ahead, so Ensure waits for nothing and returns an error that matches ErrNoTree
	// where there is none; from then on it waits for a tree that it has mounted. For a ctx with
	// no handle it returns tenants.ErrNoTenant, and after the provider's release
	// kernel.ErrInactive.
	Ensure(ctx context.Context) error
}

// Follow returns the Ensure of the provider that c has at each call, and nil while it has none:
// then no tree is mounted, and tenants.Table answers so for each row of a tenant. A dispatcher
// calls it once in its Apply, lists kernel.Want(Key) in its Spec, and calls what it returns
// before it looks anything up for a tenant.
func Follow(c *kernel.Context) func(ctx context.Context) error {
	var now atomic.Pointer[Trees]
	c.When([]kernel.Dep{kernel.Need(Key)}, func(w *kernel.Context) error {
		return w.Effect("tenant trees", func() (kernel.Disposer, error) {
			t := Key.Of(w)
			now.Store(&t)
			return func(context.Context) error { now.Store(nil); return nil }, nil
		})
	})
	return func(ctx context.Context) error {
		if t := now.Load(); t != nil {
			return (*t).Ensure(ctx)
		}
		return nil
	}
}
