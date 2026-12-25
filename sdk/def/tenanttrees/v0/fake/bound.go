// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"context"
	"slices"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Bound stands for the tree of the tenant acme, in the test of one plugin of tenant scope.
type Bound struct{}

// Inventory returns nothing: a view leaves nothing behind.
func (Bound) Inventory() []string { return nil }

// view is one bound key: the need of the process key below it, and what provides it.
type boundView struct {
	key     kernel.AnyKey
	need    kernel.Dep
	provide func(c *kernel.Context, h tenants.Handle) error
}

var boundViews = []boundView{
	{audit.Bound, kernel.Need(audit.Key), func(c *kernel.Context, h tenants.Handle) error {
		return audit.Bound.ProvideFor(c, func(*kernel.Context) audit.Audit { return audit.Bind(c, audit.Key.Of(c), h) })
	}},
	{blob.Bound, kernel.Need(blob.Key), func(c *kernel.Context, h tenants.Handle) error {
		return blob.Bound.ProvideFor(c, func(*kernel.Context) blob.Blob { return blob.Bind(c, blob.Key.Of(c), h) })
	}},
	{kv.Bound, kernel.Need(kv.Key), func(c *kernel.Context, h tenants.Handle) error {
		return kv.Bound.ProvideFor(c, func(*kernel.Context) kv.KV { return kv.Bind(c, kv.Key.Of(c), h) })
	}},
	{secrets.Bound, kernel.Need(secrets.Key), func(c *kernel.Context, h tenants.Handle) error {
		return secrets.Bound.ProvideFor(c, func(*kernel.Context) secrets.Secrets { return secrets.Bind(c, secrets.Key.Of(c), h) })
	}},
	{sidecars.Bound, kernel.Need(sidecars.Key), func(c *kernel.Context, _ tenants.Handle) error {
		return sidecars.Bound.ProvideFor(c, func(caller *kernel.Context) sidecars.Sidecars { return sidecars.Bind(c, caller) })
	}},
	{sql.Bound, kernel.Need(sql.Key), func(c *kernel.Context, h tenants.Handle) error {
		return sql.Bound.ProvideFor(c, func(*kernel.Context) sql.DB { return sql.Bind(c, sql.Key.Of(c), h) })
	}},
	{tenants.Bound, kernel.Need(tenants.Key), func(c *kernel.Context, h tenants.Handle) error {
		return tenants.Bound.ProvideFor(c, func(caller *kernel.Context) tenants.BoundTenant { return tenants.Bind(c, caller, tenants.Key.Of(c), h) })
	}},
}

// NewBound returns a provider of the bound keys that p needs, on the fakes of the process keys
// below them, which it needs. The generated cycle test of a plugin of tenant scope mounts it.
// The views are those of the provider's own row, so no fake tells p from it.
func NewBound(p kernel.Plugin) (Bound, kernel.Plugin) {
	views := slices.DeleteFunc(slices.Clone(boundViews), func(v boundView) bool {
		return !slices.ContainsFunc(p.Inject, func(d kernel.Dep) bool { return d.Key().Name() == v.key.Name() })
	})
	out := kernel.Plugin{ID: "aiops/tenant-trees-fake-bound", Apply: func(c *kernel.Context, _ any) error {
		h, _ := tenants.FromContext(tenantsfake.As(context.Background(), "acme"))
		for _, v := range views {
			if err := v.provide(c, h); err != nil {
				return err
			}
		}
		return nil
	}}
	for _, v := range views {
		out.Inject, out.Provides = append(out.Inject, v.need), append(out.Provides, v.key)
	}
	return Bound{}, kernel.Define(out)
}
