// SPDX-License-Identifier: Apache-2.0

package tenanttrees_test

import (
	"context"
	"errors"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{
		Keys:    []kernel.AnyKey{tenanttrees.Key},
		Provide: func(c *kernel.Context) error { return tenanttrees.Key.Provide(c, nil) },
	})
}

// A dispatcher asks the provider that is there now, and with none it goes on to its lookup.
func TestFollowAsksTheProviderThatIsThere(t *testing.T) {
	root := kerneltest.New(t)
	var ensure func(context.Context) error
	deftest.Active(t, root.Plugin(deftest.Plugin("test/dispatcher", []kernel.Dep{kernel.Want(tenanttrees.Key)}, nil, nil, func(c *kernel.Context) error {
		ensure = tenanttrees.Follow(c)
		return nil
	}), nil))
	asks := func(when string, want error) {
		t.Helper()
		if err := root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := ensure(tenantsfake.As(t.Context(), "nobody")); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", when, err, want)
		}
	}
	asks("with no provider", nil)
	for range 2 {
		_, p := fake.New()
		f := root.Plugin(p, nil)
		deftest.Active(t, f)
		asks("with a provider", tenanttrees.ErrNoTree)
		deftest.Dispose(t, root, f)
		asks("once the provider has left", nil)
	}
}
