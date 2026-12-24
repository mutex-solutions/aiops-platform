// SPDX-License-Identifier: Apache-2.0

package deftest

import (
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Site is a root with the fake of tenants, on which the guard half of the suite of a registry
// mounts contributions as the rows of the process and of the trees of tenants.
type Site struct {
	*tenantsfake.Fake
	root  *kernel.Root
	trees tenants.Roots
}

// Tenants mounts the fake of tenants on root, where nothing provides tenants yet, and waits
// for what needs it.
func Tenants(tb testing.TB, root *kernel.Root) *Site {
	tb.Helper()
	f, p := tenantsfake.New()
	Active(tb, root.Plugin(p, nil))
	_, _, trees := Consume(tb, root, tenants.RootsKey)
	if err := root.Settle(tb.Context()); err != nil {
		tb.Fatal(err)
	}
	return &Site{Fake: f, root: root, trees: trees}
}

// Row mounts p as the row id of the process, as the loader does.
func (s *Site) Row(tb testing.TB, id string, p kernel.Plugin) {
	tb.Helper()
	mountRow(tb, s.root.Context(), id, p)
}

// Copy mounts p as the copy that the tree of the tenant holds of the row id, of tenant scope.
func (s *Site) Copy(tb testing.TB, tenant, id string, p kernel.Plugin) {
	tb.Helper()
	h, _ := tenants.FromContext(tenantsfake.As(tb.Context(), tenant))
	tree, err := s.trees.Tree(h)
	if err != nil {
		tb.Fatalf("the tree of %s: %v", tenant, err)
	}
	mountRow(tb, tree, "@"+tenant+"/"+id, p)
}

// Tree returns the context of the tree of the tenant, for a suite whose root may have a provider of
// tenants or none: the one that writes the scope here is in a realm of its own.
func Tree(tb testing.TB, root *kernel.Root, tenant string) (tree *kernel.Context) {
	tb.Helper()
	h, _ := tenants.FromContext(tenantsfake.As(tb.Context(), tenant))
	Active(tb, root.Context().Isolate(tenants.Key).Plugin(kernel.Define(kernel.Plugin{ID: "conformance/trees", Provides: []kernel.AnyKey{tenants.Key},
		Apply: func(c *kernel.Context, _ any) (err error) {
			if err = tenants.Key.Provide(c, struct{ tenants.Tenants }{}); err == nil {
				tree, err = tenants.Scope.With(c, h)
			}
			return err
		}}), nil))
	return tree
}

func mountRow(tb testing.TB, c *kernel.Context, id string, p kernel.Plugin) {
	tb.Helper()
	Active(tb, c.Intercept(composition.Key, composition.RowInfo{ID: id}).Plugin(p, nil))
}
