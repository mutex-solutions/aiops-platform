// SPDX-License-Identifier: Apache-2.0

package kv

import (
	"context"
	"errors"
	"time"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Bound is the form of Key inside a tenant's tree, class P: aiops/tenant-trees alone
// provides it (03-c3-kernel.md section 3; ADR-065 decision 4).
var Bound = kernel.NewKey[KV]("kv.Bound", 0, kernel.ProviderBound())

// ErrOtherTenant is the answer of a bound view to a transaction that is not of its tenant.
var ErrOtherTenant = errors.New("kv: the transaction is of another tenant")

// Bind returns inner for the tenant of h alone, what aiops/tenant-trees provides under
// Bound: each call runs under h, whatever handle its context carries, and SetTx and DeleteTx
// refuse a transaction of another tenant. inner is the view of the row that gets it, so the
// entries stay in the scope of that row. Once owner, the activation that provides Bound, is
// released, every method but Drained returns kernel.ErrInactive. Sweep and Drained name no
// tenant: they reach the whole store, as KV says.
func Bind(owner *kernel.Context, inner KV, h tenants.Handle) KV { return bound{owner, inner, h} }

type bound struct {
	owner *kernel.Context
	inner KV
	h     tenants.Handle
}

func (b bound) Get(ctx context.Context, key string) ([]byte, bool, error) {
	leave, ok := b.owner.Enter()
	if !ok {
		return nil, false, kernel.ErrInactive
	}
	defer leave()
	return b.inner.Get(tenants.With(ctx, b.h), key)
}

func (b bound) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	leave, ok := b.owner.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	return b.inner.Set(tenants.With(ctx, b.h), key, value, ttl)
}

func (b bound) Delete(ctx context.Context, key string) error {
	leave, ok := b.owner.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	return b.inner.Delete(tenants.With(ctx, b.h), key)
}

func (b bound) SetTx(tx sql.Tx, key string, value []byte, ttl time.Duration) error {
	return b.join(tx, func() error { return b.inner.SetTx(tx, key, value, ttl) })
}

func (b bound) DeleteTx(tx sql.Tx, key string) error {
	return b.join(tx, func() error { return b.inner.DeleteTx(tx, key) })
}

// join runs call for a transaction of the tenant. One of no tenant is ErrTenantRequired, as
// in every view, and the provider refuses a nil one.
func (b bound) join(tx sql.Tx, call func() error) error {
	leave, ok := b.owner.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if tx != nil {
		switch tx.Tenant().Tenant() {
		case "":
			return ErrTenantRequired
		case b.h.Tenant():
		default:
			return ErrOtherTenant
		}
	}
	return call()
}

func (b bound) Sweep(ctx context.Context) (int, error) {
	leave, ok := b.owner.Enter()
	if !ok {
		return 0, kernel.ErrInactive
	}
	defer leave()
	return b.inner.Sweep(tenants.With(ctx, b.h))
}

func (b bound) Drained(ctx context.Context) (bool, error) {
	return b.inner.Drained(tenants.With(ctx, b.h))
}
