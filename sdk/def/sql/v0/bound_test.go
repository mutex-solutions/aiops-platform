// SPDX-License-Identifier: Apache-2.0

package sql_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// inner notes the tenant of each call that reaches it.
type inner struct{ calls []string }

func (i *inner) InTx(ctx context.Context, fn func(sql.Tx) error) error { i.of(ctx); return fn(nil) }
func (i *inner) SchemaVersion(ctx context.Context) (int, error)        { i.of(ctx); return 1, nil }

// calls has one call of each method.
func calls(v sql.DB) map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"InTx":          func(ctx context.Context) error { return v.InTx(ctx, func(sql.Tx) error { return nil }) },
		"SchemaVersion": func(ctx context.Context) error { _, err := v.SchemaVersion(ctx); return err },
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
	b := sql.Bind(owner, in, handle(t, "acme"))
	for name, ctx := range map[string]context.Context{"no handle": t.Context(), "another tenant": tenantsfake.As(t.Context(), "other"), "no tenant": tenantsfake.As(t.Context(), "")} {
		for method, call := range calls(b) {
			in.calls = nil
			if err := call(ctx); err != nil || !slices.Equal(in.calls, []string{"acme"}) {
				t.Errorf("%s with %s = %v, under %q; want one call under acme", method, name, err, in.calls)
			}
		}
	}
	if doors := deftest.SideDoors[sql.DB](b); len(doors) > 0 {
		t.Errorf("the view has methods outside its interface: %v", doors)
	}
}

// The view ends with the activation that provides it, though the provider of sql goes on.
func TestBoundEndsWithItsProvider(t *testing.T) {
	in := &inner{}
	owner, release := trees(t)
	b := sql.Bind(owner, in, handle(t, "acme"))
	release()
	for method, call := range calls(b) {
		if err := call(t.Context()); !errors.Is(err, kernel.ErrInactive) || len(in.calls) != 0 {
			t.Errorf("%s after the release = %v with the calls %q, want ErrInactive", method, err, in.calls)
		}
	}
}

// The suite holds for bound views, on PostgreSQL: each call goes through the view that Bind
// makes for its tenant, under a context that carries the handle of another.
func TestConformanceThroughBind(t *testing.T) {
	conformance.Run(t, func(t *testing.T) conformance.Site {
		b := sqlfake.New(t)
		owner, _ := trees(t)
		var roots []*kernel.Root
		return conformance.Site{DSN: b.DSN, Server: b.ServerDSN, Prefix: b.RolePrefix,
			View: func(db sql.DB) sql.DB { return perTenant{owner, db} },
			Provision: func(t *testing.T, m conformance.Module) error {
				_, _, err := b.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: m.Name, Maintenance: true,
					PlatformTables: m.PlatformTables, Migrations: m.Migrations(), Catalog: m.Catalog})
				for _, root := range roots { // the fake has no listener on the version channel
					err = errors.Join(err, root.Notify(t.Context(), sql.Key), root.Notify(t.Context(), driver.DriverKey))
				}
				return err
			},
			Mount: func(t *testing.T, m conformance.Module, consumer kernel.Plugin) conformance.Mounted {
				b.Fake.Version = m.Version
				root := kerneltest.New(t)
				f := root.Plugin(b.Plugin, nil)
				deftest.Active(t, f)
				roots = append(roots, root)
				return conformance.Mounted{Root: root, Providers: []*kernel.Fiber{f}, Consumer: root.Plugin(consumer, nil)}
			}}
	})
}

type perTenant struct {
	owner *kernel.Context
	inner sql.DB
}

func (p perTenant) bind(ctx context.Context) (context.Context, sql.DB) {
	h, _ := tenants.FromContext(ctx)
	return tenantsfake.As(ctx, "of the caller"), sql.Bind(p.owner, p.inner, h)
}

func (p perTenant) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	ctx, b := p.bind(ctx)
	return b.InTx(ctx, fn)
}
func (p perTenant) SchemaVersion(ctx context.Context) (int, error) {
	ctx, b := p.bind(ctx)
	return b.SchemaVersion(ctx)
}
