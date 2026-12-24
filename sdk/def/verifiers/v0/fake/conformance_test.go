// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the guard half of the suite, which aiops/change-hub has to pass.
func TestGuard(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		tf, tp := tenantsfake.New()
		f, p := fake.New()
		kerneltest.Mount(root, tp)
		var n atomic.Int32
		return conformance.Dispatcher(root.Plugin(p, nil), conformance.Site{Tenants: tf, Round: func(ctx context.Context, tenant string, last bool) (changes.Change, error) {
			c := changes.Change{ID: fmt.Sprint("change-", n.Add(1)), State: changes.Verifying, Plan: changes.Plan{Params: []byte(`{"replicas":3}`)}}
			v, reason, ok, err := f.Round(tenantsfake.As(ctx, tenant), c, last)
			if c.Verdict, c.Reason = v, reason; ok {
				c.State = v.State()
			}
			return c, err
		}}), root
	})
}

// gauge is a verifier that finds what the tier of a change says.
type gauge struct{ c *kernel.Context }

func (g gauge) Verify(ctx context.Context, c changes.Change) (verifiers.Finding, error) {
	leave, ok := g.c.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return []verifiers.Finding{verifiers.Unreadable, verifiers.Cleared, verifiers.NotYet}[c.Tier], nil
}

var gaugePlugin = kernel.Define(kernel.Plugin{ID: "test/gauge", Inject: []kernel.Dep{kernel.Need(verifiers.Key)},
	Apply: func(c *kernel.Context, _ any) error {
		return verifiers.Key.Of(c).Register(c, "gauge", verifiers.Condition, gauge{c})
	}})

// A verifier passes the obligations half under the fake, with and without what the suite knows.
func TestObligations(t *testing.T) {
	known := map[verifiers.Finding]changes.Change{verifiers.Unreadable: {ID: "a"}, verifiers.Cleared: {ID: "b", Tier: 1}, verifiers.NotYet: {ID: "c", Tier: 2}}
	for name, more := range map[string][]map[verifiers.Finding]changes.Change{"known": {known}, "unknown": nil} {
		t.Run(name, func(t *testing.T) {
			conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
				root := kerneltest.New(t)
				return conformance.Contribution(root.Plugin(gaugePlugin, nil), more...), root
			})
		})
	}
}

// A test of a verifier reads what it was asked and what it said.
func TestRecords(t *testing.T) {
	f, p := fake.New()
	kerneltest.Mount(kerneltest.New(t), p, gaugePlugin)
	ctx := tenantsfake.As(t.Context(), "acme")
	if v, _, ok, err := f.Round(ctx, changes.Change{ID: "c-1", Tier: 1}, false); err != nil || !ok || v != changes.VerdictCleared {
		t.Errorf("Round = %q, %v, %v", v, ok, err)
	}
	want := []fake.Asked{{Tenant: "acme", Name: "gauge", ChangeID: "c-1", Answer: verifiers.Answer{Question: verifiers.Condition, Finding: verifiers.Cleared}}}
	if got := f.Asked(); !slices.Equal(got, want) {
		t.Errorf("Asked = %+v, want %+v", got, want)
	}
	if err := f.Drive(ctx); err != nil {
		t.Error(err)
	}
}
