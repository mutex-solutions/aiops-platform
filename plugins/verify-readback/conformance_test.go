// SPDX-License-Identifier: Apache-2.0

package verifyreadback_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	verifyreadback "github.com/mutex-solutions/aiops-platform/plugins/verify-readback"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	executorsfake "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0/conformance"
	verifiersfake "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// reader is an executor whose target shows what the parameter state of the plan says.
type reader struct{ executors.Executor }

func (reader) Verify(_ context.Context, r *executors.ReadbackRequest) (*executors.Readback, error) {
	var p struct{ State executors.ReadState }
	if err := json.Unmarshal(r.Plan.Params, &p); err != nil || p.State == "" {
		return nil, errors.New("the far end does not answer")
	}
	return &executors.Readback{State: p.State}, nil
}

// site mounts the row beside a dispatcher that has the reader.
func site(t *testing.T) (*kernel.Fiber, *kernel.Root) {
	t.Helper()
	root := kerneltest.New(t)
	_, ep := executorsfake.New()
	kerneltest.Mount(root, ep, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(executors.Key)},
		Apply: func(c *kernel.Context, _ any) error { return executors.Key.Of(c).Register(c, "world", reader{}) }}))
	return root.Plugin(verifyreadback.Plugin, nil), root
}

func change(t *testing.T, state string) changes.Change {
	t.Helper()
	target, err := entity.Parse("workload:prod/shop/Deployment/web")
	if err != nil {
		t.Fatal(err)
	}
	return changes.Change{ID: "change-" + state, State: changes.Verifying, Plan: changes.Plan{Executor: "world", Action: "scale", Target: target, Params: json.RawMessage(`{"state":"` + state + `"}`), Rollback: changes.Noop}}
}

// The obligations half of the suite of verifiers runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountVerifiers) }

// MountVerifiers is the mount that step 5 of plugin check looks up by its name.
func MountVerifiers(t *testing.T) (conformance.Subject, *kernel.Root) {
	f, root := site(t)
	return conformance.Contribution(f, map[verifiers.Finding]changes.Change{
		verifiers.Written: change(t, "applied"), verifiers.NotWritten: change(t, "not_applied"), verifiers.Unreadable: change(t, "unreadable")}), root
}

// The read-back answers for the write alone. So a write that is there completes nothing by itself,
// one that is not there fails, and a target that nobody can read leaves the change uncertain.
func TestAReadBackIsNoWordOnTheCondition(t *testing.T) {
	_, root := site(t)
	rec, vp := verifiersfake.New()
	kerneltest.Mount(root, vp)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	for state, want := range map[string]struct {
		verdict changes.Verdict
		reason  string
	}{"applied": {changes.VerdictUncertain, changes.NoData}, "not_applied": {changes.VerdictFailed, ""}, "unreadable": {changes.VerdictUncertain, changes.Unreadable}, "": {changes.VerdictUncertain, changes.Unreadable}} {
		v, reason, ok, err := rec.Round(tenantsfake.As(t.Context(), "acme"), change(t, state), true)
		if err != nil || !ok || v != want.verdict || reason != want.reason {
			t.Errorf("with a target that reads %q the verdict is %q for %q, %v, %v; want %q for %q", state, v, reason, ok, err, want.verdict, want.reason)
		}
		if _, _, ok, _ := rec.Round(tenantsfake.As(t.Context(), "acme"), change(t, state), false); ok {
			t.Errorf("a round before the last ends with a verdict on a target that reads %q", state)
		}
	}
}
