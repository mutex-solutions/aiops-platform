// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"testing"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	durablefake "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func mount(t *testing.T) (*fake.Fake, *conformance.Env) {
	f, p := fake.New()
	_, dp := durablefake.New()
	_, directory := tenantsfake.NewDirectory(conformance.Tenants()...)
	root := kerneltest.New(t)
	rows := conformance.NewRows(t, root)
	f.Modules(rows.Table("aiops/secrets-fake"))
	kerneltest.Mount(root, directory, dp, kernel.Define(kernel.Plugin{ID: "aiops-test/declares", Inject: []kernel.Dep{kernel.Need(durable.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return durable.Key.Of(c).Declare(c, durable.KindSecrets, f.Reconcile)
		}}))
	_, _, purge := deftest.Consume(t, root, durable.PurgeKey)
	env := &conformance.Env{Root: root, Provider: root.Plugin(p, nil), Rows: rows,
		Damage: func(t *testing.T, at conformance.At) { held(t, f.Damage(fake.At(at))) },
		Copy:   func(t *testing.T, from, to conformance.At) { held(t, f.Copy(fake.At(from), fake.At(to))) },
		Purge: func(ctx context.Context, scope, tenant string) error {
			_, err := purge.Purge(ctx, scope, tenant)
			return err
		}}
	deftest.Active(t, env.Provider)
	return f, env
}

func held(t *testing.T, ok bool) {
	t.Helper()
	if !ok {
		t.Fatal("no secret is stored there")
	}
}

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env { _, env := mount(t); return env })
}

// A test of a consumer seeds what its row reads, by the plugin or by the artifact.
func TestSeed(t *testing.T) {
	f, env := mount(t)
	value := []byte("of the plugin")
	f.Seed("acme", conformance.Pack, "", "k", value)
	clear(value)
	f.Seed("acme", conformance.Pack, "acme/a", "k", []byte("of the artifact"))
	for origin, want := range map[string]string{"": "of the plugin", "acme/a": "of the artifact"} {
		_, v := env.Rows.Mount(conformance.Pack, origin)
		if got, err := v.Get(tenantsfake.As(t.Context(), "acme"), "k"); err != nil || string(got) != want {
			t.Errorf("a row under %q reads %q, %v; want %q", origin, got, err, want)
		}
	}
}
