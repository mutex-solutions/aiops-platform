// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The generated cycle test calls New with no argument and reads Inventory
// (ADR-060 decision 12).
var (
	_ func() (*fake.Fake, kernel.Plugin) = fake.New
	_ interface{ Inventory() []string }  = (*fake.Fake)(nil)
)

// As is the only way a test mints a handle.
func TestAsMintsAHandleInContext(t *testing.T) {
	ctx := fake.As(context.Background(), "acme")
	h, ok := tenants.FromContext(ctx)
	if !ok || h.Tenant() != "acme" {
		t.Fatalf("FromContext(As(background, acme)) = %q, %v; want acme, true", h.Tenant(), ok)
	}
	if _, ok := tenants.FromContext(context.Background()); ok {
		t.Fatal("FromContext of a plain context reported a handle")
	}
}

// A handle minted through the fake provider works on its root.
func TestFakeProviderMintsAndEndsAtDispose(t *testing.T) {
	root := kerneltest.New(t)
	var got tenants.Mint
	var h tenants.Handle
	consumer := kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(tenants.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			got = tenants.Key.Of(c)
			var err error
			h, err = got.Mint("default")
			return err
		}})
	_, p := fake.New()
	kerneltest.Mount(root, p)
	f := root.Plugin(consumer, nil)
	deftest.Active(t, f)
	if h.Tenant() != "default" {
		t.Fatalf("minted handle = %q, want default", h.Tenant())
	}
	if err := f.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = f.Await(t.Context())
}
