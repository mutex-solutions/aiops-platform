// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the tenants definition's group-1 surface: what
// every provider of tenantMint and the fake must do (ADR-064 decision 7; 07-c4-plugin-sdk.md
// §8.2). The obligations half holds a provider to minting handles that carry the tenant
// and travel in a context. The guard half holds it to what it refuses and ends: mint
// after release fails with kernel.ErrInactive, the key after release fails with
// kernel.ErrInactive, no side door is offered, no zero handle is forged, and the empty
// tenant id is refused.
package conformance

import (
	"context"
	"errors"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts a provider of tenantMint on a root of its own and returns the root and
// the provider's fiber, ACTIVE.
type Mount func(t *testing.T) (*kernel.Root, *kernel.Fiber)

// Run runs the suite, each case on a provider of its own.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "tenants", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "tenants.O1 mint returns a handle of the tenant", func(t *testing.T) {
			u := use(t, mount)
			h, err := u.mint.Mint("acme")
			if err != nil || h.Tenant() != "acme" {
				t.Errorf("Mint(acme) = %q, %v; want a handle of acme", h.Tenant(), err)
			}
		})

		rec.Run(t, "tenants.O2 handles of one tenant are equal and another tenant differs", func(t *testing.T) {
			u := use(t, mount)
			a, err := u.mint.Mint("acme")
			if err != nil {
				t.Fatal(err)
			}
			b, err := u.mint.Mint("acme")
			if err != nil {
				t.Fatal(err)
			}
			c, err := u.mint.Mint("other")
			if err != nil {
				t.Fatal(err)
			}
			if a != b || a == c {
				t.Errorf("handles: acme %q, acme %q, other %q", a.Tenant(), b.Tenant(), c.Tenant())
			}
		})

		rec.Run(t, "tenants.O3 a handle travels in the context", func(t *testing.T) {
			u := use(t, mount)
			h, err := u.mint.Mint("default")
			if err != nil {
				t.Fatal(err)
			}
			ctx := tenants.With(context.Background(), h)
			got, ok := tenants.FromContext(ctx)
			if !ok || got != h {
				t.Errorf("FromContext = %q, %v; want %q, true", got.Tenant(), ok, h.Tenant())
			}
			if _, ok := tenants.FromContext(context.Background()); ok {
				t.Error("FromContext of a context without a handle reported one")
			}
		})
	})

	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "tenants.G1 mint after release returns ErrInactive", func(t *testing.T) {
			u := use(t, mount)
			deftest.Dispose(t, u.root, u.provider)
			if h, err := u.mint.Mint("acme"); !errors.Is(err, kernel.ErrInactive) || h.Tenant() != "" {
				t.Errorf("Mint after release = %q, %v; want ErrInactive and no handle", h.Tenant(), err)
			}
		})

		rec.Run(t, "tenants.G2 the key after release returns ErrInactive", func(t *testing.T) {
			u := use(t, mount)
			deftest.Dispose(t, u.root, u.provider)
			if err := deftest.ReadError(func() { _ = tenants.Key.Of(u.c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("a read of the key after release = %v, want ErrInactive", err)
			}
		})

		rec.Run(t, "tenants.G3 no side door", func(t *testing.T) {
			u := use(t, mount)
			if doors := deftest.SideDoors[tenants.Mint](u.mint); len(doors) > 0 {
				t.Errorf("the provided value has methods outside tenants.Mint: %v", doors)
			}
		})

		rec.Run(t, "tenants.G4 a zero handle is no tenant", func(t *testing.T) {
			if h := (tenants.Handle{}); h.Tenant() != "" {
				t.Errorf("zero Handle.Tenant() = %q, want empty", h.Tenant())
			}
		})

		rec.Run(t, "tenants.G6 the empty tenant id gets no handle", func(t *testing.T) {
			u := use(t, mount)
			if h, err := u.mint.Mint(""); !errors.Is(err, tenants.ErrNoTenant) || h != (tenants.Handle{}) {
				t.Errorf("Mint of the empty id = %q, %v; want ErrNoTenant and no handle", h.Tenant(), err)
			}
		})

		rec.Run(t, "tenants.G5 tenantMint is provider- and consumer-bound", func(t *testing.T) {
			pb, cb, ok := kernel.KeyClasses(tenants.Key)
			if !ok || !pb || !cb {
				t.Errorf("KeyClasses(tenantMint) = provider-bound %v, consumer-bound %v, %v; want true, true, true", pb, cb, ok)
			}
		})
	})
}

type user struct {
	t        *testing.T
	root     *kernel.Root
	provider *kernel.Fiber
	c        *kernel.Context
	mint     tenants.Mint
}

func use(t *testing.T, mount Mount) *user {
	t.Helper()
	u := &user{t: t}
	u.root, u.provider = mount(t)
	u.c, u.mint = consume(t, u.root)
	return u
}

func consume(t *testing.T, root *kernel.Root) (*kernel.Context, tenants.Mint) {
	t.Helper()
	var c *kernel.Context
	var m tenants.Mint
	f := root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/tenant-mint-consumer",
		Inject: []kernel.Dep{kernel.Need(tenants.Key)},
		Apply:  func(cc *kernel.Context, _ any) error { c, m = cc, tenants.Key.Of(cc); return nil }}), nil)
	deftest.Active(t, f)
	return c, m
}
