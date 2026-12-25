// SPDX-License-Identifier: Apache-2.0

package blob

import (
	"context"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Bound is the form of Key inside a tenant's tree, class P: aiops/tenant-trees alone
// provides it (03-c3-kernel.md section 3; ADR-065 decision 4).
var Bound = kernel.NewKey[Blob]("blob.Bound", 0, kernel.ProviderBound())

// Bind returns inner for the tenant of h alone, what aiops/tenant-trees provides under
// Bound: each call runs under h, whatever handle its context carries. inner is the view of
// the row that gets it, so the objects stay in the scope of that row. Once owner, the
// activation that provides Bound, is released, every method but Drained returns
// kernel.ErrInactive. Drained names no tenant: it answers for the whole store, as Blob says.
func Bind(owner *kernel.Context, inner Blob, h tenants.Handle) Blob { return bound{owner, inner, h} }

type bound struct {
	owner *kernel.Context
	inner Blob
	h     tenants.Handle
}

func (b bound) Put(ctx context.Context, key string, value []byte) error {
	leave, ok := b.owner.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	return b.inner.Put(tenants.With(ctx, b.h), key, value)
}

func (b bound) Get(ctx context.Context, key string) ([]byte, bool, error) {
	leave, ok := b.owner.Enter()
	if !ok {
		return nil, false, kernel.ErrInactive
	}
	defer leave()
	return b.inner.Get(tenants.With(ctx, b.h), key)
}

func (b bound) Delete(ctx context.Context, key string) error {
	leave, ok := b.owner.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	return b.inner.Delete(tenants.With(ctx, b.h), key)
}

func (b bound) Drained(ctx context.Context) (bool, error) {
	return b.inner.Drained(tenants.With(ctx, b.h))
}
