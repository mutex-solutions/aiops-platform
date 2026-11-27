// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	stampers "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the guard half, as the real dispatcher does.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		_, p := fake.New()
		return conformance.Dispatcher(root.Plugin(p, nil)), root
	})
}

type upper struct{}

func (upper) Stamp(_ context.Context, body string) (string, error) { return "up:" + body, nil }

// The fake records every call and every registered stamper.
func TestRecords(t *testing.T) {
	root := kerneltest.New(t)
	rec, p := fake.New()
	kerneltest.Mount(root, p, kernel.Define(kernel.Plugin{ID: "test/upper", Inject: []kernel.Dep{kernel.Need(stampers.Key)},
		Apply: func(c *kernel.Context, _ any) error { return stampers.Key.Of(c).Register(c, "up", upper{}) }}))
	if r, err := rec.Stamp(t.Context(), "up", "hi"); r != "up:hi" || err != nil {
		t.Fatalf("Stamp = %q, %v", r, err)
	}
	_, _ = rec.Stamp(t.Context(), "nope", "x")
	if got := rec.Calls(); !slices.Equal(got, []fake.Call{{Name: "up", Body: "hi"}, {Name: "nope", Body: "x"}}) {
		t.Errorf("Calls = %v", got)
	}
	if x, ok := rec.Contribution("up"); !ok || x != (upper{}) {
		t.Errorf("Contribution(up) = %v, %v", x, ok)
	}
	if _, ok := rec.Contribution("nope"); ok {
		t.Error("Contribution(nope) found a stamper")
	}
}

// boomer is a contribution that panics.
type boomer struct{}

func (boomer) Stamp(context.Context, string) (string, error) { panic("boom") }

// A contribution that panics fails its call and no more: the caller of the fake gets an
// error and no panic, the panic counts towards the breaker of the row, and the place of
// the call is given back, so more calls than the cap allows in flight still answer.
func TestAPanicOfAContributionIsAFailureOfItsRow(t *testing.T) {
	expectfail.Test(t, "the fake calls a contribution with nothing that contains a panic", func(t *testing.T) {
		root := kerneltest.New(t)
		rec, p := fake.New()
		kerneltest.Mount(root, p, kernel.Define(kernel.Plugin{ID: "test/boomer", Inject: []kernel.Dep{kernel.Need(stampers.Key)},
			Apply: func(c *kernel.Context, _ any) error { return stampers.Key.Of(c).Register(c, "boom", boomer{}) }}))
		for i := range 12 {
			var r string
			var err error
			panicked := func() (p any) {
				defer func() { p = recover() }()
				r, err = rec.Stamp(t.Context(), "boom", "hi")
				return nil
			}()
			// An open breaker lets a trial through each rest: a call after the third is the
			// fallback or the error of a trial.
			failed := err != nil && strings.Contains(err.Error(), "panicked") && strings.Contains(err.Error(), "boom")
			switch {
			case panicked != nil:
				t.Fatalf("call %d: the panic of the stamper reached the caller: %v", i+1, panicked)
			case i < 3 && !failed, i >= 3 && !failed && (r != "unstamped" || err != nil):
				t.Errorf("call %d: Stamp = %q, %v; want an error that says the contribution panicked, or from the fourth call the fallback unstamped", i+1, r, err)
			}
		}
	})
}
