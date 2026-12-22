// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		f, p := fake.New()
		return envOf(t, f, p)
	})
}

func envOf(t *testing.T, f *fake.Fake, p kernel.Plugin) *conformance.Env {
	root := kerneltest.New(t)
	fiber := root.Plugin(p, nil)
	deftest.Active(t, fiber)
	return &conformance.Env{Root: root, Provider: fiber, Term: fake.Term, Advance: f.Advance, Peer: func(t *testing.T) *conformance.Env {
		f, p := f.Peer()
		return envOf(t, f, p)
	}}
}

// The inventory and Held show a test what the plugin under it left behind.
func TestInventoryListsTheLeases(t *testing.T) {
	f, p := fake.New()
	env := envOf(t, f, p)
	_, c, v := deftest.Consume(t, env.Root, limiter.Key)
	ctx := tenantsfake.As(t.Context(), "acme")
	l, err := v.Acquire(c, ctx, limiter.Request{Name: "slots", Amount: 2, Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := f.Inventory(), []string{"lease of 2 slots of acme"}; !slices.Equal(got, want) || f.Held("acme", "slots") != 2 {
		t.Errorf("Inventory = %q with %d held; want %q", got, f.Held("acme", "slots"), want)
	}
	if err := l.Release(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if got := f.Inventory(); len(got) != 0 || f.Held("acme", "slots") != 1 {
		t.Errorf("Inventory after the release = %q with %d held; want nothing and the unit that was used", got, f.Held("acme", "slots"))
	}
}
