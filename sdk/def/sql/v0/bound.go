// SPDX-License-Identifier: Apache-2.0

package sql

import (
	"context"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Bound is the form of Key inside a tenant's tree, class P: aiops/tenant-trees alone
// provides it (03-c3-kernel.md section 3; ADR-065 decision 4). platformSql and the two
// driver keys have no bound form.
var Bound = kernel.NewKey[DB]("sql.Bound", 0, kernel.ProviderBound())

// Bind returns inner for the tenant of h alone, what aiops/tenant-trees provides under
// Bound: each transaction is one of h, whatever handle the context of the call carries, so a
// participant that takes it acts for h as well. inner is the view of the row that gets it,
// so the schema and the role stay those of its plugin. Once owner, the activation that
// provides Bound, is released, every method returns kernel.ErrInactive.
func Bind(owner *kernel.Context, inner DB, h tenants.Handle) DB { return bound{owner, inner, h} }

type bound struct {
	owner *kernel.Context
	inner DB
	h     tenants.Handle
}

func (b bound) InTx(ctx context.Context, fn func(Tx) error) error {
	leave, ok := b.owner.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	return b.inner.InTx(tenants.With(ctx, b.h), fn)
}

func (b bound) SchemaVersion(ctx context.Context) (int, error) {
	leave, ok := b.owner.Enter()
	if !ok {
		return 0, kernel.ErrInactive
	}
	defer leave()
	return b.inner.SchemaVersion(tenants.With(ctx, b.h))
}
