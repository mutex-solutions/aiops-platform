// SPDX-License-Identifier: Apache-2.0

package tenanthandle_test

import (
	"context"
	"errors"
	"testing"
	"time"

	tenanthandle "github.com/mutex-solutions/aiops-platform/plugins/tenant-handle"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The row provides tenantMint and injects nothing (03-c3-kernel.md:142; ADR-064
// decision 7). It holds no constructor of tenants.Handle.
func TestRowProvidesTenantMintAndInjectsNothing(t *testing.T) {
	if len(tenanthandle.Plugin.Inject) != 0 {
		t.Errorf("Inject = %v, want none", tenanthandle.Plugin.Inject)
	}
	if len(tenanthandle.Plugin.Provides) != 1 || tenanthandle.Plugin.Provides[0] != kernel.AnyKey(tenants.MintKey) {
		t.Errorf("Provides = %v, want tenantMint alone", tenanthandle.Plugin.Provides)
	}
}

func TestMintsHandleAndEndsAtDispose(t *testing.T) {
	root := kerneltest.New(t)
	provider := root.Plugin(tenanthandle.Plugin, nil)
	active(t, provider)
	var mint tenants.Mint
	consumer := kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(tenants.MintKey)},
		Apply: func(c *kernel.Context, _ any) error { mint = tenants.MintKey.Of(c); return nil }})
	cf := root.Plugin(consumer, nil)
	active(t, cf)
	h, err := mint.Mint("acme")
	if err != nil || h.Tenant() != "acme" {
		t.Fatalf("Mint(acme) = %q, %v; want acme", h.Tenant(), err)
	}
	ctx := tenants.With(context.Background(), h)
	if got, ok := tenants.FromContext(ctx); !ok || got != h {
		t.Fatalf("FromContext = %q, %v; want the minted handle", got.Tenant(), ok)
	}
	dispose(t, root, provider)
	if _, err := mint.Mint("acme"); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Mint after release = %v, want ErrInactive", err)
	}
}

// The provider binding admits aiops/tenant-handle alone: another plugin that calls
// ProvideMint is refused by the kernel (ADR-064 decision 7).
func TestProviderBindingRefusesAnotherPlugin(t *testing.T) {
	rogue := kernel.Define(kernel.Plugin{ID: "test/rogue-provider", Provides: []kernel.AnyKey{tenants.MintKey},
		Apply: func(c *kernel.Context, _ any) error { return tenants.ProvideMint(c) }})
	cfg := boundConfig(kernel.Bindings{tenants.MintKey: {tenanthandle.Plugin}}, nil)
	root := bound(t, cfg)
	active(t, root.Plugin(tenanthandle.Plugin, nil))
	err := failure(t, root.Plugin(rogue, nil))
	if !errors.Is(err, kernel.ErrBinding) {
		t.Errorf("a rogue provider of tenantMint: err = %v, want ErrBinding", err)
	}
}

// A plugin whose Provides does not hold tenantMint is refused by Provide even with
// bindings off.
func TestProvideMintNeedsTheKeyInProvides(t *testing.T) {
	rogue := kernel.Define(kernel.Plugin{ID: "test/no-provides",
		Apply: func(c *kernel.Context, _ any) error { return tenants.ProvideMint(c) }})
	root := kerneltest.New(t)
	err := failure(t, root.Plugin(rogue, nil))
	if !errors.Is(err, kernel.ErrUndeclared) {
		t.Errorf("ProvideMint without Provides: err = %v, want ErrUndeclared", err)
	}
}

// tenantMint is consumer-bound too: a consumer the distribution does not list is
// refused by the kernel.
func TestConsumerBindingRefusesAnUnlistedConsumer(t *testing.T) {
	allowed := kernel.Define(kernel.Plugin{ID: "test/allowed-consumer", Inject: []kernel.Dep{kernel.Need(tenants.MintKey)},
		Apply: func(c *kernel.Context, _ any) error { _ = tenants.MintKey.Of(c); return nil }})
	other := kernel.Define(kernel.Plugin{ID: "test/other-consumer", Inject: []kernel.Dep{kernel.Need(tenants.MintKey)},
		Apply: func(c *kernel.Context, _ any) error { _ = tenants.MintKey.Of(c); return nil }})
	cfg := boundConfig(
		kernel.Bindings{tenants.MintKey: {tenanthandle.Plugin}},
		kernel.Bindings{tenants.MintKey: {allowed}})
	root := bound(t, cfg)
	active(t, root.Plugin(tenanthandle.Plugin, nil))
	active(t, root.Plugin(allowed, nil))
	err := failure(t, root.Plugin(other, nil))
	if !errors.Is(err, kernel.ErrBinding) {
		t.Errorf("an unlisted consumer of tenantMint: err = %v, want ErrBinding", err)
	}
}

// The helpers below are local because sdk/def/internal/deftest is closed to the
// plugin package (ADR-064 decision 7).
func boundConfig(providers, consumers kernel.Bindings) kernel.Config {
	const n = 64
	return kernel.Config{
		LoadDeadline: 10 * time.Second, DrainDeadline: 10 * time.Second, DisposeDeadline: 10 * time.Second,
		ArchiveLimit: n, EventWindow: n, ObserverQueue: n, OwnerInbox: n, TerminalLimit: n,
		Providers: providers, Consumers: consumers,
	}
}

func bound(t *testing.T, cfg kernel.Config) *kernel.Root {
	t.Helper()
	r, err := kernel.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	return r
}

func active(t *testing.T, f *kernel.Fiber) {
	t.Helper()
	err := f.Await(t.Context())
	st, _ := f.State(t.Context())
	if st != kernel.Active || err != nil {
		t.Fatalf("state = %s, err = %v, want ACTIVE", st, err)
	}
}

func failure(t *testing.T, f *kernel.Fiber) error {
	t.Helper()
	err := f.Await(t.Context())
	st, _ := f.State(t.Context())
	if st != kernel.Failed || err == nil {
		t.Fatalf("state = %s, err = %v, want FAILED with an error", st, err)
	}
	return err
}

func dispose(t *testing.T, root *kernel.Root, f *kernel.Fiber) {
	t.Helper()
	if err := f.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = f.Await(t.Context())
	_ = root.Settle(t.Context())
}
