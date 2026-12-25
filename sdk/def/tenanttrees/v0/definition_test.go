// SPDX-License-Identifier: Apache-2.0

package tenanttrees_test

import (
	"context"
	"errors"
	"testing"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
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

// dispatcher mounts one on root, with a composition that has no committed generation yet.
func dispatcher(t testing.TB, root *kernel.Root) (*compositionfake.Reader, func(context.Context) error) {
	t.Helper()
	rows, p := compositionfake.New()
	kerneltest.Mount(root, p)
	var ensure func(context.Context) error
	deftest.Active(t, root.Plugin(deftest.Plugin("test/dispatcher", []kernel.Dep{kernel.Need(composition.Key), kernel.Want(tenanttrees.Key)}, nil, nil, func(c *kernel.Context) error {
		ensure = tenanttrees.Follow(c)
		return nil
	}), nil))
	return rows, ensure
}

// A dispatcher asks the provider that is there now, and with none it goes on to its lookup.
func TestFollowAsksTheProviderThatIsThere(t *testing.T) {
	root := kerneltest.New(t)
	rows, ensure := dispatcher(t, root)
	rows.Commit(composition.Generation{Scope: composition.ScopeProcess})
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

type noTree struct{}

func (noTree) Ensure(context.Context) error { return tenanttrees.ErrNoTree }

// A dispatcher is ACTIVE before the fiber that takes its provider up is. A call in between waits
// for that one: an answer of nil would have the lookup go on with no tree.
func TestFollowWaitsForTheProviderThatItTakesUp(t *testing.T) {
	root, begun, held := kerneltest.New(t), make(chan struct{}), make(chan struct{})
	deftest.Active(t, root.Plugin(deftest.Plugin("test/trees", nil, []kernel.AnyKey{tenanttrees.Key}, nil, func(c *kernel.Context) error {
		return tenanttrees.Key.ProvideFor(c, func(*kernel.Context) tenanttrees.Trees { close(begun); <-held; return noTree{} })
	}), nil))
	_, ensure := dispatcher(t, root)
	<-begun
	brief, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := ensure(brief); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("while the provider is taken up: %v, want a call that waits until its context ends", err)
	}
	close(held)
	if err := ensure(t.Context()); !errors.Is(err, tenanttrees.ErrNoTree) {
		t.Errorf("once it may go on: %v, want the answer of the provider", err)
	}
}

// The trees of a composition that has their provider come with it. While that is not there no tree is
// mounted, and nil would have a gate deny for good what the sender would try again.
func TestFollowKnowsOfAProviderThatIsAway(t *testing.T) {
	root := kerneltest.New(t)
	rows, ensure := dispatcher(t, root)
	row := func(state kernel.State) composition.Row {
		return composition.Row{ID: "tenant-trees", Plugin: "aiops/tenant-trees", State: state}
	}
	away, denied, elsewhere := row(kernel.Failed), row(kernel.Pending), row(kernel.Pending)
	denied.Denied = true
	scoped := composition.Row{ID: "rule", Plugin: "acme/rule", Scoped: true}
	if err := ensure(tenantsfake.As(t.Context(), "acme")); err != nil {
		t.Errorf("with no generation yet, of which a gate has an error of its own: %v", err)
	}
	for name, x := range map[string]struct {
		mounted, unmounted []composition.Row
		want               error
	}{
		"PENDING":                     {[]composition.Row{row(kernel.Pending)}, []composition.Row{scoped}, tenanttrees.ErrNoTree},
		"LOADING":                     {[]composition.Row{row(kernel.Loading)}, []composition.Row{scoped}, tenanttrees.ErrNoTree},
		"FAILED":                      {[]composition.Row{away}, []composition.Row{scoped}, tenanttrees.ErrNoTree},
		"detached by admission":       {nil, []composition.Row{denied, scoped}, tenanttrees.ErrNoTree},
		"disabled or of another role": {nil, []composition.Row{elsewhere, scoped}, nil},
		"in no row":                   {[]composition.Row{{ID: "other", Plugin: "aiops/other"}}, []composition.Row{scoped}, nil},
		"FAILED and has no row to mount, and the site serves on": {[]composition.Row{away}, nil, nil},
	} {
		rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: x.mounted, Unmounted: x.unmounted})
		if err := ensure(tenantsfake.As(t.Context(), "acme")); !errors.Is(err, x.want) {
			t.Errorf("with a provider that is %s: %v, want %v", name, err, x.want)
		}
	}
}
