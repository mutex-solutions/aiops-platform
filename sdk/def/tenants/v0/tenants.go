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

// ErrNoTenant reports a handle asked for the empty tenant id, which is the zero handle's:
// it would pass for a call with no handle at all.
var ErrNoTenant = errors.New("tenants: empty tenant id")

// Mint is the tenantMint key, class PC (03-c3-kernel.md:142; ADR-064 decision 7).
type Mint interface {
	// Mint returns the handle of tenant, and ErrNoTenant for the empty id. Once the provider's activation is released
	// it returns an error that matches kernel.ErrInactive.
	Mint(tenant string) (Handle, error)
}

// Key is the tenantMint key: provider-bound to aiops/tenant-handle and consumer-bound
// to the entry dispatchers the distribution manifest lists.
var Key = kernel.NewKey[Mint]("tenantMint", 0, kernel.ProviderBound(), kernel.ConsumerBound())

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
// admits it only for a fiber that declares Key in Provides and, when bindings are on,
// the entry aiops/tenant-handle (ADR-064 decision 7).
func ProvideMint(c *kernel.Context) error {
	return Key.Provide(c, mint{act: c})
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
