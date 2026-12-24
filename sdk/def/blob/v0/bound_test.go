// SPDX-License-Identifier: Apache-2.0

package blob_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/fake"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// inner notes the tenant of each call that reaches it.
type inner struct{ calls []string }

func (i *inner) Put(ctx context.Context, _ string, _ []byte) error { i.of(ctx); return nil }
func (i *inner) Get(ctx context.Context, _ string) ([]byte, bool, error) {
	i.of(ctx)
	return []byte("v"), true, nil
}
func (i *inner) Delete(ctx context.Context, _ string) error { i.of(ctx); return nil }
func (i *inner) Drained(ctx context.Context) (bool, error)  { i.of(ctx); return true, nil }

// calls has one call of each method.
func calls(v blob.Blob) map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"Put":    func(ctx context.Context) error { return v.Put(ctx, "k", nil) },
		"Get":    func(ctx context.Context) error { _, _, err := v.Get(ctx, "k"); return err },
		"Delete": func(ctx context.Context) error { return v.Delete(ctx, "k") },
		"Drained": func(ctx context.Context) error {
			if ok, err := v.Drained(ctx); err != nil || !ok {
				return errors.New("not the answer of the provider")
			}
			return nil
		},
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
	b := blob.Bind(owner, in, handle(t, "acme"))
	for name, ctx := range map[string]context.Context{"no handle": t.Context(), "another tenant": tenantsfake.As(t.Context(), "other"), "no tenant": tenantsfake.As(t.Context(), "")} {
		for method, call := range calls(b) {
			in.calls = nil
			if err := call(ctx); err != nil || !slices.Equal(in.calls, []string{"acme"}) {
				t.Errorf("%s with %s = %v, under %q; want one call under acme", method, name, err, in.calls)
			}
		}
	}
	if doors := deftest.SideDoors[blob.Blob](b); len(doors) > 0 {
		t.Errorf("the view has methods outside its interface: %v", doors)
	}
}

// The view ends with the activation that provides it, though the provider of blob goes on.
func TestBoundEndsWithItsProvider(t *testing.T) {
	in := &inner{}
	owner, release := trees(t)
	b := blob.Bind(owner, in, handle(t, "acme"))
	release()
	all := calls(b)
	delete(all, "Drained")
	for method, call := range all {
		if err := call(t.Context()); !errors.Is(err, kernel.ErrInactive) || len(in.calls) != 0 {
			t.Errorf("%s after the release = %v with the calls %q, want ErrInactive", method, err, in.calls)
		}
	}
	if ok, err := b.Drained(t.Context()); err != nil || !ok {
		t.Errorf("Drained after the release = %t, %v; want the answer of the provider", ok, err)
	}
}

// The suite holds for bound views: each call goes through the view that Bind makes for its
// tenant, under a context that carries the handle of another.
func TestConformanceThroughBind(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		f, p := fake.New()
		root := kerneltest.New(t)
		site := conformance.NewSite(t, root)
		launcher, lp := launchfake.New()
		kerneltest.Mount(root, lp)
		f.Modules(site.Table("aiops/blob-fake"))
		owner, _ := trees(t)
		return &conformance.Env{
			Provider: site.Provider(t, launcher, launchfake.Registers(p, blob.Key, f.Drained), nil),
			Consumer: func(t *testing.T, plugin, origin string) *conformance.Consumer {
				c := site.Consumer(t, plugin, origin)
				c.Blob = perTenant{owner, c.Blob}
				return c
			},
			Purge: func(ctx context.Context, scope string) error { return f.Reconcile(ctx, durable.OpPurge, scope) },
		}
	})
}

type perTenant struct {
	owner *kernel.Context
	inner blob.Blob
}

func (p perTenant) bind(ctx context.Context) (context.Context, blob.Blob) {
	h, _ := tenants.FromContext(ctx)
	return tenantsfake.As(ctx, "of the caller"), blob.Bind(p.owner, p.inner, h)
}

func (p perTenant) Put(ctx context.Context, key string, value []byte) error {
	ctx, b := p.bind(ctx)
	return b.Put(ctx, key, value)
}
func (p perTenant) Get(ctx context.Context, key string) ([]byte, bool, error) {
	ctx, b := p.bind(ctx)
	return b.Get(ctx, key)
}
func (p perTenant) Delete(ctx context.Context, key string) error {
	ctx, b := p.bind(ctx)
	return b.Delete(ctx, key)
}
func (p perTenant) Drained(ctx context.Context) (bool, error) {
	ctx, b := p.bind(ctx)
	return b.Drained(ctx)
}
