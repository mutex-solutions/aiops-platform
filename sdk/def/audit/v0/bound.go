// SPDX-License-Identifier: Apache-2.0

package audit

import (
	"context"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Bind returns inner for the tenant of h alone, what tenant-trees provides under Bound: each
// call with a context runs under h, whatever handle that context carries, and AppendTx
// refuses a transaction of any other chain. Once owner, the activation that provides Bound, is
// released, every method returns kernel.ErrInactive.
func Bind(owner *kernel.Context, inner Audit, h tenants.Handle) Audit { return bound{owner, inner, h} }

type bound struct {
	owner *kernel.Context
	inner Audit
	h     tenants.Handle
}

func (b bound) AppendTx(tx sql.Tx, r Record) error {
	leave, ok := b.owner.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	id, err := ChainOf(tx)
	if err != nil {
		return err
	}
	if id != b.h.Tenant() {
		return ErrOtherTenant
	}
	return b.inner.AppendTx(tx, r)
}

func (b bound) Append(ctx context.Context, r Record) error {
	leave, ok := b.owner.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	return b.inner.Append(tenants.With(ctx, b.h), r)
}

func (b bound) Export(ctx context.Context, after int64, limit int) (Page, error) {
	leave, ok := b.owner.Enter()
	if !ok {
		return Page{}, kernel.ErrInactive
	}
	defer leave()
	return b.inner.Export(tenants.With(ctx, b.h), after, limit)
}
