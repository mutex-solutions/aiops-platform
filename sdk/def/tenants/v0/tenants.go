// SPDX-License-Identifier: Apache-2.0

package tenants

import (
	"context"
	"errors"

	"github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/internal"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Handle is the opaque tenant handle carried in a call's context (03-c3-kernel.md:153;
// ADR-064 decision 7). It has no exported constructor: its value comes from Mint, from
// tenantsfake.As in tests, or from internal.New inside this package's tree.
type Handle = internal.Handle

// Platform is the reserved tenant id of what belongs to the platform and to no tenant: its
// outbox rows, its audit chain and the tables that list the tenants. No tenant is made with it
// (ADR-065 decision 3).
const Platform = "platform"

// ErrNoTenant reports a call with no tenant: a handle asked for the empty tenant id, which is
// the zero handle's, or a context with no handle where the call needs one.
var ErrNoTenant = errors.New("tenants: no tenant")

// Mint is the tenantMint key, class PC (03-c3-kernel.md:142; ADR-064 decision 7).
type Mint interface {
	// Mint returns the handle of tenant, and ErrNoTenant for the empty id. Once the provider's activation is released
	// it returns an error that matches kernel.ErrInactive.
	Mint(tenant string) (Handle, error)
}

// MintKey is the tenantMint key: provider-bound to aiops/tenant-handle and consumer-bound
// to the entry dispatchers the distribution manifest lists.
var MintKey = kernel.NewKey[Mint]("tenantMint", 0, kernel.ProviderBound(), kernel.ConsumerBound())

// mint is the unexported implementation of Mint. It holds the activation context of
// the provider's fiber so a call after release returns kernel.ErrInactive.
type mint struct{ act *kernel.Context }

func (m mint) Mint(tenant string) (Handle, error) {
	leave, ok := m.act.Enter()
	if !ok {
		return Handle{}, kernel.ErrInactive
	}
	defer leave()
	if tenant == "" {
		return Handle{}, ErrNoTenant
	}
	return internal.New(tenant), nil
}

// ProvideMint provides tenantMint on c with the unexported implementation. The kernel
// admits it only for a fiber that declares MintKey in Provides and, when bindings are on,
// the entry aiops/tenant-handle (ADR-064 decision 7).
func ProvideMint(c *kernel.Context) error {
	return MintKey.Provide(c, mint{act: c})
}

type contextKey struct{}

// With returns ctx carrying h.
func With(ctx context.Context, h Handle) context.Context {
	return context.WithValue(ctx, contextKey{}, h)
}

// FromContext returns the handle carried by ctx.
func FromContext(ctx context.Context) (Handle, bool) {
	h, ok := ctx.Value(contextKey{}).(Handle)
	return h, ok
}
