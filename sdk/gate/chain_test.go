// SPDX-License-Identifier: Apache-2.0

package gate_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var (
	chainKey = kernel.NewKey[owner]("chainOwner", 0, kernel.ProviderBound())
	chain    = gate.Chain[string, []string]{Waterfall: kernel.NewWaterfall[string, []string]("chainOwner/words", kernel.OwnedBy(chainKey))}
)

// A round of a chain has each listener once that concerns the tenant, whichever audiences reach it, and
// a listener that is passed over calls the rest of the chain.
func TestAChainAsksWhoItConcernsOnce(t *testing.T) {
	root := kerneltest.New(t)
	rows, comp := compositionfake.New()
	dir, directory := tenantsfake.NewWithComposition()
	var d kernel.WaterfallDispatcher[string, []string]
	var reader tenants.Tenants
	var roots tenants.Roots
	kerneltest.Mount(root, comp, directory, kernel.Define(kernel.Plugin{ID: "test/owner", Provides: []kernel.AnyKey{chainKey}, Inject: []kernel.Dep{kernel.Need(tenants.Key), kernel.Need(tenants.RootsKey)},
		Apply: func(c *kernel.Context, _ any) error {
			d, reader, roots = chain.Bind(c), tenants.Key.Of(c), tenants.RootsKey.Of(c)
			return chainKey.Provide(c, owner{})
		}}))
	listens := func(at *kernel.Context, row string) {
		t.Helper()
		if err := at.Intercept(composition.Key, composition.RowInfo{ID: row}).Plugin(kernel.Define(kernel.Plugin{ID: "test/listener", Hooks: []kernel.HookUse{chain.Use(kernel.DefaultStage)},
			Apply: func(c *kernel.Context, _ any) error {
				for _, n := range []string{" 1", " 2"} { // two listeners of one fiber are two
					chain.On(c, kernel.DefaultStage, func(_ context.Context, _ string, next kernel.Next[[]string]) ([]string, error) {
						rest, err := next()
						return append(rest, row+n), err
					})
				}
				return nil
			}}), nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	under, err := rows.Under("pack")
	if err != nil {
		t.Fatal(err)
	}
	listens(root.Context(), "plain")
	listens(root.Context(), "off")
	listens(under, "pack")
	for _, tenant := range []string{"acme", "globex"} {
		h, _ := tenants.FromContext(tenantsfake.As(t.Context(), tenant))
		tree, err := roots.Tree(h)
		if err != nil {
			t.Fatal(err)
		}
		listens(tree, "@"+tenant+"/own")
		if tree, err = compositionfake.UnderIn(t.Context(), tree, "pack"); err != nil {
			t.Fatal(err)
		}
		listens(tree, "@"+tenant+"/copy")
	}
	dir.Disable("off", "acme")
	for range 2 { // each round begins anew
		ctx := tenantsfake.As(t.Context(), "acme")
		aud, err := reader.Audience(ctx)
		round, got := gate.For(ctx, reader), []string{}
		for _, to := range aud {
			heard, failed := d.Run(round, to, "a")
			got, err = append(got, heard...), errors.Join(err, failed)
		}
		slices.Sort(got)
		if want := []string{"@acme/copy 1", "@acme/copy 2", "@acme/own 1", "@acme/own 2", "pack 1", "pack 2", "plain 1", "plain 2"}; err != nil || !slices.Equal(got, want) {
			t.Errorf("a round reaches %q, %v; want %q", got, err, want)
		}
	}
}
