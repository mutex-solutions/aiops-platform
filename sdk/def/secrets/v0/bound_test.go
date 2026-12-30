// SPDX-License-Identifier: Apache-2.0

package secrets_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	durablefake "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// inner notes the tenant of each call that reaches it.
type inner struct{ calls []string }

func (i *inner) Get(ctx context.Context, _ string) ([]byte, error) { i.of(ctx); return nil, nil }
func (i *inner) Put(ctx context.Context, _ string, _ []byte) error { i.of(ctx); return nil }
func (i *inner) PutIfAbsent(ctx context.Context, _ string, _ []byte) ([]byte, error) {
	i.of(ctx)
	return nil, nil
}
func (i *inner) Delete(ctx context.Context, _ string) error { i.of(ctx); return nil }

// calls has one call of each method.
func calls(v secrets.Secrets) map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"Get": func(ctx context.Context) error { _, err := v.Get(ctx, "k"); return err },
		"Put": func(ctx context.Context) error { return v.Put(ctx, "k", nil) },
		"PutIfAbsent": func(ctx context.Context) error {
			_, err := v.PutIfAbsent(ctx, "k", nil)
			return err
		},
		"Delete": func(ctx context.Context) error { return v.Delete(ctx, "k") },
	}
}

func (i *inner) of(ctx context.Context) {
	h, _ := tenants.FromContext(ctx)
	i.calls = append(i.calls, h.Tenant())
}

func handle(t *testing.T, id string) tenants.Handle {
	h, _ := tenants.FromContext(tenantsfake.As(t.Context(), id))
	return h
}

// trees returns an activation that stands for the one of tenant-trees, and its release.
func trees(t *testing.T) (*kernel.Context, func()) {
	var c *kernel.Context
	root := kerneltest.New(t)
	f := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/trees", Apply: func(cc *kernel.Context, _ any) error { c = cc; return nil }}), nil)
	deftest.Active(t, f)
	return c, func() { deftest.Dispose(t, root, f) }
}

func TestBoundIgnoresTheCallersHandle(t *testing.T) {
	in := &inner{}
	owner, _ := trees(t)
	b := secrets.Bind(owner, in, handle(t, "acme"))
	for name, ctx := range map[string]context.Context{"no handle": t.Context(), "another tenant": tenantsfake.As(t.Context(), "other"), "no tenant": tenantsfake.As(t.Context(), "")} {
		for method, call := range calls(b) {
			in.calls = nil
			if err := call(ctx); err != nil || !slices.Equal(in.calls, []string{"acme"}) {
				t.Errorf("%s with %s = %v, under %q; want one call under acme", method, name, err, in.calls)
			}
		}
	}
	if doors := deftest.SideDoors[secrets.Secrets](b); len(doors) > 0 {
		t.Errorf("the view has methods outside its interface: %v", doors)
	}
}

// The view ends with the activation that provides it, though the provider of secrets goes on.
func TestBoundEndsWithItsProvider(t *testing.T) {
	in := &inner{}
	owner, release := trees(t)
	b := secrets.Bind(owner, in, handle(t, "acme"))
	release()
	for method, call := range calls(b) {
		if err := call(t.Context()); !errors.Is(err, kernel.ErrInactive) || len(in.calls) != 0 {
			t.Errorf("%s after the release = %v with the calls %q, want ErrInactive", method, err, in.calls)
		}
	}
}

// The suite holds for bound views: each call goes through the view that Bind makes for its
// tenant, under a context that carries the handle of another.
func TestConformanceThroughBind(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		f, p := fake.New()
		_, dp := durablefake.New()
		_, directory := tenantsfake.NewDirectory(conformance.Tenants()...)
		root := kerneltest.New(t)
		rows := conformance.NewRows(t, root)
		f.Modules(rows.Table("aiops/secrets-fake"))
		kerneltest.Mount(root, directory, dp, kernel.Define(kernel.Plugin{ID: "test/declares", Inject: []kernel.Dep{kernel.Need(durable.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				return durable.Key.Of(c).Declare(c, durable.KindSecrets, f.Reconcile)
			}}))
		_, _, purge := deftest.Consume(t, root, durable.PurgeKey)
		owner, _ := trees(t)
		rows.View = func(v secrets.Secrets) secrets.Secrets { return perTenant{owner, v} }
		env := &conformance.Env{Root: root, Provider: root.Plugin(p, nil), Rows: rows,
			Damage: func(t *testing.T, at conformance.At) { held(t, f.Damage(fake.At(at))) },
			Copy:   func(t *testing.T, from, to conformance.At) { held(t, f.Copy(fake.At(from), fake.At(to))) },
			Purge: func(ctx context.Context, scope, tenant string) error {
				_, err := purge.Purge(ctx, scope, tenant)
				return err
			}}
		deftest.Active(t, env.Provider)
		return env
	})
}

func held(t *testing.T, ok bool) {
	t.Helper()
	if !ok {
		t.Fatal("no secret is stored there")
	}
}

type perTenant struct {
	owner *kernel.Context
	inner secrets.Secrets
}

func (p perTenant) bind(ctx context.Context) (context.Context, secrets.Secrets) {
	h, _ := tenants.FromContext(ctx)
	return tenantsfake.As(ctx, "of the caller"), secrets.Bind(p.owner, p.inner, h)
}

func (p perTenant) Get(ctx context.Context, name string) ([]byte, error) {
	ctx, b := p.bind(ctx)
	return b.Get(ctx, name)
}
func (p perTenant) Put(ctx context.Context, name string, value []byte) error {
	ctx, b := p.bind(ctx)
	return b.Put(ctx, name, value)
}
func (p perTenant) PutIfAbsent(ctx context.Context, name string, value []byte) ([]byte, error) {
	ctx, b := p.bind(ctx)
	return b.PutIfAbsent(ctx, name, value)
}
func (p perTenant) Delete(ctx context.Context, name string) error {
	ctx, b := p.bind(ctx)
	return b.Delete(ctx, name)
}
