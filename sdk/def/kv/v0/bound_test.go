// SPDX-License-Identifier: Apache-2.0

package kv_test

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// inner notes the tenant of each call that reaches it.
type inner struct{ calls []string }

func (i *inner) note(h tenants.Handle) { i.calls = append(i.calls, h.Tenant()) }

func (i *inner) of(ctx context.Context) {
	h, _ := tenants.FromContext(ctx)
	i.note(h)
}

func (i *inner) Get(ctx context.Context, _ string) ([]byte, bool, error) {
	i.of(ctx)
	return []byte("v"), true, nil
}
func (i *inner) Set(ctx context.Context, _ string, _ []byte, _ time.Duration) error {
	i.of(ctx)
	return nil
}
func (i *inner) Delete(ctx context.Context, _ string) error { i.of(ctx); return nil }
func (i *inner) SetTx(tx sql.Tx, _ string, _ []byte, _ time.Duration) error {
	if tx == nil {
		return errNoTx
	}
	i.note(tx.Tenant())
	return nil
}
func (i *inner) DeleteTx(tx sql.Tx, key string) error   { return i.SetTx(tx, key, nil, 0) }
func (i *inner) Sweep(ctx context.Context) (int, error) { i.of(ctx); return 1, nil }
func (i *inner) Drained(ctx context.Context) (bool, error) {
	i.of(ctx)
	return true, nil
}

var errNoTx = errors.New("no transaction")

type tx struct {
	sql.Tx
	h tenants.Handle
}

func (t tx) Tenant() tenants.Handle { return t.h }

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

// calls has one call of each method with a context.
func calls(v kv.KV) map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"Get":    func(ctx context.Context) error { _, _, err := v.Get(ctx, "k"); return err },
		"Set":    func(ctx context.Context) error { return v.Set(ctx, "k", nil, 0) },
		"Delete": func(ctx context.Context) error { return v.Delete(ctx, "k") },
		"Sweep":  func(ctx context.Context) error { _, err := v.Sweep(ctx); return err },
		"Drained": func(ctx context.Context) error {
			if ok, err := v.Drained(ctx); err != nil || !ok {
				return errors.New("not the answer of the provider")
			}
			return nil
		},
	}
}

func TestBoundIgnoresTheCallersHandle(t *testing.T) {
	in := &inner{}
	owner, _ := trees(t)
	for name, ctx := range map[string]context.Context{"no handle": t.Context(), "another tenant": tenantsfake.As(t.Context(), "other"), "no tenant": tenantsfake.As(t.Context(), "")} {
		for method, call := range calls(kv.Bind(owner, in, handle(t, "acme"))) {
			in.calls = nil
			if err := call(ctx); err != nil || !slices.Equal(in.calls, []string{"acme"}) {
				t.Errorf("%s with %s = %v, under %q; want one call under acme", method, name, err, in.calls)
			}
		}
	}
	if doors := deftest.SideDoors[kv.KV](kv.Bind(owner, in, handle(t, "acme"))); len(doors) > 0 {
		t.Errorf("the view has methods outside its interface: %v", doors)
	}
}

func TestBoundRefusesATxOfAnotherTenant(t *testing.T) {
	in := &inner{}
	owner, _ := trees(t)
	b := kv.Bind(owner, in, handle(t, "acme"))
	for name, c := range map[string]struct {
		tx   sql.Tx
		want error
	}{
		"its own tenant": {tx{h: handle(t, "acme")}, nil}, "another tenant": {tx{h: handle(t, "other")}, kv.ErrOtherTenant},
		"no tenant": {tx{}, kv.ErrTenantRequired}, "no transaction": {nil, errNoTx},
	} {
		for method, call := range map[string]func() error{"SetTx": func() error { return b.SetTx(c.tx, "k", nil, 0) }, "DeleteTx": func() error { return b.DeleteTx(c.tx, "k") }} {
			in.calls = nil
			if err := call(); !errors.Is(err, c.want) || (len(in.calls) == 1) != (c.want == nil) {
				t.Errorf("%s with %s = %v with the calls %q, want %v", method, name, err, in.calls, c.want)
			}
		}
	}
	if err := kv.Bind(owner, in, tenants.Handle{}).SetTx(tx{}, "k", nil, 0); !errors.Is(err, kv.ErrTenantRequired) {
		t.Errorf("SetTx of a view with no tenant = %v, want ErrTenantRequired", err)
	}
}

// The view ends with the activation that provides it, though the provider of kv goes on.
func TestBoundEndsWithItsProvider(t *testing.T) {
	in := &inner{}
	owner, release := trees(t)
	b := kv.Bind(owner, in, handle(t, "acme"))
	release()
	all := calls(b)
	delete(all, "Drained")
	all["SetTx"] = func(context.Context) error { return b.SetTx(tx{h: handle(t, "acme")}, "k", nil, 0) }
	all["DeleteTx"] = func(context.Context) error { return b.DeleteTx(tx{h: handle(t, "acme")}, "k") }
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
	conformance.Run(t, func(t *testing.T, sweepEvery time.Duration) *conformance.Env {
		env := mount(t, sweepEvery)
		owner, _ := trees(t)
		consumer := env.Consumer
		env.Consumer = func(t *testing.T, plugin, origin string) *conformance.Consumer {
			c := consumer(t, plugin, origin)
			c.KV = perTenant{owner, c.KV}
			return c
		}
		return env
	})
}

type perTenant struct {
	owner *kernel.Context
	inner kv.KV
}

func (p perTenant) bind(ctx context.Context) (context.Context, kv.KV) {
	h, _ := tenants.FromContext(ctx)
	return tenantsfake.As(ctx, "of the caller"), kv.Bind(p.owner, p.inner, h)
}

func (p perTenant) bindTx(tx sql.Tx) kv.KV {
	if tx == nil {
		return kv.Bind(p.owner, p.inner, tenants.Handle{})
	}
	return kv.Bind(p.owner, p.inner, tx.Tenant())
}

func (p perTenant) Get(ctx context.Context, key string) ([]byte, bool, error) {
	ctx, b := p.bind(ctx)
	return b.Get(ctx, key)
}
func (p perTenant) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	ctx, b := p.bind(ctx)
	return b.Set(ctx, key, value, ttl)
}
func (p perTenant) Delete(ctx context.Context, key string) error {
	ctx, b := p.bind(ctx)
	return b.Delete(ctx, key)
}
func (p perTenant) SetTx(tx sql.Tx, key string, value []byte, ttl time.Duration) error {
	return p.bindTx(tx).SetTx(tx, key, value, ttl)
}
func (p perTenant) DeleteTx(tx sql.Tx, key string) error { return p.bindTx(tx).DeleteTx(tx, key) }
func (p perTenant) Sweep(ctx context.Context) (int, error) {
	ctx, b := p.bind(ctx)
	return b.Sweep(ctx)
}
func (p perTenant) Drained(ctx context.Context) (bool, error) {
	ctx, b := p.bind(ctx)
	return b.Drained(ctx)
}

// mount runs the fake as its own suite does, with the fake of launch and the rows around it.
func mount(t *testing.T, sweepEvery time.Duration) *conformance.Env {
	var mu sync.Mutex
	at := time.Unix(1000, 0)
	f, p := fake.NewWith(func() time.Time { mu.Lock(); defer mu.Unlock(); return at })
	f.SweepEvery = cmp.Or(sweepEvery, f.SweepEvery)
	root := kerneltest.New(t)
	site := conformance.NewSite(t, root)
	launcher, lp := launchfake.New()
	kerneltest.Mount(root, lp)
	f.Modules(site.Table("aiops/kv-fake"))
	return &conformance.Env{
		Provider: site.Provider(t, launcher, launchfake.Registers(p, kv.Key, f.Drained), nil),
		Consumer: site.Consumer,
		Purge:    func(ctx context.Context, scope string) error { return f.Reconcile(ctx, durable.OpPurge, scope) },
		Advance:  func(d time.Duration) { mu.Lock(); defer mu.Unlock(); at = at.Add(d) },
		CallerRows: func(ctx context.Context) (int, error) {
			h, _ := tenants.FromContext(ctx)
			return f.Rows(h.Tenant()), nil
		},
		ReadOutside: func(context.Context) error { return errors.New("the fake holds no table of another plugin") },
	}
}
