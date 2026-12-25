// SPDX-License-Identifier: Apache-2.0

package sidecars_test

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const name, other = "test/upstream", "test/other"

// tree mounts what tenant-trees is for one tenant: a fiber on the context of its tree that
// needs sidecars and provides the bound view, here in a realm of its own.
func tree(t *testing.T, roots tenants.Roots, tenant string) (at *kernel.Context, trees *kernel.Fiber) {
	h, _ := tenants.FromContext(tenantsfake.As(t.Context(), tenant))
	scoped, err := roots.Tree(h)
	if err != nil {
		t.Fatal(err)
	}
	host := scoped.Plugin(kernel.Define(kernel.Plugin{ID: "test/realm", Provides: []kernel.AnyKey{sidecars.Bound},
		Apply: func(c *kernel.Context, _ any) error {
			at = c.Isolate(sidecars.Bound)
			trees = at.Plugin(kernel.Define(kernel.Plugin{ID: "test/trees", Inject: []kernel.Dep{kernel.Need(sidecars.Key)}, Provides: []kernel.AnyKey{sidecars.Bound},
				Apply: func(c *kernel.Context, _ any) error {
					return sidecars.Bound.ProvideFor(c, func(caller *kernel.Context) sidecars.Sidecars { return sidecars.Bind(c, caller) })
				}}), nil)
			return nil
		}}), nil)
	deftest.Active(t, host)
	deftest.Active(t, trees)
	return at, trees
}

// row mounts a row in the tree at that declares name, and returns its view.
func row(t *testing.T, at *kernel.Context) (v sidecars.Sidecars) {
	deftest.Active(t, at.Plugin(kernel.Define(kernel.Plugin{ID: "test/row", Inject: []kernel.Dep{kernel.NeedWith(sidecars.Bound, sidecars.Instances{name})},
		Apply: func(c *kernel.Context, _ any) error { v = sidecars.Bound.Of(c); return nil }}), nil))
	return v
}

// mountTrees mounts the fake with a line of each name, and the contexts of the tenants' trees.
func mountTrees(t *testing.T) (*kernel.Root, *fake.Sidecars, tenants.Roots) {
	root := kerneltest.New(t)
	f, p := fake.New()
	f.Set(name, "a.test.invalid:1", "try1")
	f.Set(other, "b.test.invalid:1", "try1")
	_, tp := tenantsfake.New()
	kerneltest.Mount(root, p, tp)
	_, _, roots := deftest.Consume(t, root, tenants.RootsKey)
	return root, f, roots
}

// A call names no tenant, so the provider has it from the tree: the rows of two trees reach
// it each as their own tenant, for the names that they declare with the bound key.
func TestBoundIgnoresTheCallersHandle(t *testing.T) {
	_, f, roots := mountTrees(t)
	var want []string
	for _, tenant := range []string{"acme", "globex"} {
		at, _ := tree(t, roots, tenant)
		v := row(t, at)
		if e, err := v.Endpoint(name); err != nil || e.Address != "a.test.invalid:1" || e.Attempt != "try1" {
			t.Errorf("Endpoint of a declared name in the tree of %s = %+v, %v", tenant, e, err)
		}
		if e, err := v.Endpoint(other); err == nil || errors.Is(err, sidecars.ErrNotReady) || e != (sidecars.Endpoint{}) {
			t.Errorf("Endpoint of a name that was not declared in the tree of %s = %+v, %v; want a refusal", tenant, e, err)
		}
		v.Report(name, "try0")
		if doors := deftest.SideDoors[sidecars.Sidecars](v); len(doors) > 0 {
			t.Errorf("the view has methods outside its interface: %v", doors)
		}
		want = append(want, tenant, tenant, tenant)
	}
	var got []string
	for _, c := range f.TenantCalls() {
		got = append(got, c.Tenant)
	}
	if !slices.Equal(got, want) || len(f.Reports()) != 2 {
		t.Errorf("the provider was called under %q with %d reports, want %q and 2", got, len(f.Reports()), want)
	}
}

// The view ends with the activation that provides it, though the provider of sidecars goes on.
func TestBoundEndsWithItsProvider(t *testing.T) {
	root, f, roots := mountTrees(t)
	at, trees := tree(t, roots, "acme")
	v := row(t, at)
	deftest.Dispose(t, root, trees)
	if e, err := v.Endpoint(name); !errors.Is(err, kernel.ErrInactive) || e != (sidecars.Endpoint{}) {
		t.Errorf("Endpoint after the release = %+v, %v; want ErrInactive", e, err)
	}
	v.Report(name, "try1")
	if len(f.Reports()) != 0 {
		t.Error("a report after the release reaches the provider")
	}
}

// The suite holds for bound views: a consumer gets the view that Bind makes, on an activation
// beside it that declares no name, for the names that the consumer declares.
func TestConformanceThroughBind(t *testing.T) {
	var owner atomic.Pointer[kernel.Context]
	var trees *kernel.Fiber
	conformance.RunThrough(t, func(t *testing.T) (*kernel.Root, *kernel.Fiber, conformance.Lines) {
		f, p := fake.New()
		root := kerneltest.New(t)
		f.Recheck = func() { _ = root.Notify(context.Background(), sidecars.Key) }
		fiber := root.Plugin(p, nil)
		deftest.Active(t, fiber)
		trees = root.Plugin(kernel.Define(kernel.Plugin{ID: "test/trees", Inject: []kernel.Dep{kernel.Need(sidecars.Key)},
			Apply: func(c *kernel.Context, _ any) error { owner.Store(c); return nil }}), nil)
		deftest.Active(t, trees)
		return root, fiber, f
	}, func(c *kernel.Context) sidecars.Sidecars {
		// A consumer of the bound key waits for its provider, which restarts with that of sidecars.
		for st := kernel.Pending; st != kernel.Active && c.Std().Err() == nil; time.Sleep(time.Millisecond) {
			st, _ = trees.State(c.Std())
		}
		declares := c
		for _, names := range kernel.Intercepts[sidecars.Instances](c, sidecars.Key) {
			declares = declares.Intercept(sidecars.Bound, names)
		}
		return sidecars.Bind(owner.Load(), declares)
	})
}
