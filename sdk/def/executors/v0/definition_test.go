// SPDX-License-Identifier: Apache-2.0

package executors_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{executors.Key}})
}

// No consumer of the key can apply (ADR-066 decision 1).
func TestTheRegistryHasNoApply(t *testing.T) {
	r := reflect.TypeFor[executors.Registry]()
	for i := range r.NumMethod() {
		if n := r.Method(i).Name; n == "Apply" || n == "Rollback" || n == "Lease" {
			t.Errorf("the registry has the method %s", n)
		}
	}
}

func action() executors.ActionSpec {
	return executors.ActionSpec{Name: "scale", Title: "Scale", Tier: 1, Params: json.RawMessage(`{"type":"object"}`), Targets: []changes.TargetKind{"workload", "host:ext"},
		Effects: executors.Write, Rollback: "scale back", Deadline: executors.MaxDeadline, Window: time.Minute}
}

func TestCheckOfASpec(t *testing.T) {
	if err := (&executors.Spec{Actions: []executors.ActionSpec{action()}}).Check(); err != nil {
		t.Fatal(err)
	}
	for name, do := range map[string]func(*executors.ActionSpec){
		"no name": func(a *executors.ActionSpec) { a.Name = "" }, "two words": func(a *executors.ActionSpec) { a.Name = "scale up" }, "no title": func(a *executors.ActionSpec) { a.Title = "" },
		"no rollback": func(a *executors.ActionSpec) { a.Rollback = "" }, "tier 4": func(a *executors.ActionSpec) { a.Tier = 4 }, "tier -1": func(a *executors.ActionSpec) { a.Tier = -1 },
		"no schema": func(a *executors.ActionSpec) { a.Params = nil }, "a schema of a list": func(a *executors.ActionSpec) { a.Params = json.RawMessage(`{"type":"array"}`) },
		"no target": func(a *executors.ActionSpec) { a.Targets = nil }, "a storm": func(a *executors.ActionSpec) { a.Targets = []changes.TargetKind{"storm"} },
		"no effect": func(a *executors.ActionSpec) { a.Effects = "" }, "a read": func(a *executors.ActionSpec) { a.Effects = "read" },
		"no deadline": func(a *executors.ActionSpec) { a.Deadline = 0 }, "a long deadline": func(a *executors.ActionSpec) { a.Deadline++ }, "no window": func(a *executors.ActionSpec) { a.Window = 0 },
	} {
		a := action()
		do(&a)
		if err := (&executors.Spec{Actions: []executors.ActionSpec{a}}).Check(); !errors.Is(err, executors.ErrSpec) {
			t.Errorf("%s: Check = %v, want ErrSpec", name, err)
		}
	}
	for name, s := range map[string]*executors.Spec{"none": nil, "empty": {}, "an action twice": {Actions: []executors.ActionSpec{action(), action()}}} {
		if err := s.Check(); !errors.Is(err, executors.ErrSpec) {
			t.Errorf("%s: Check = %v, want ErrSpec", name, err)
		}
	}
}

func TestPlanOfAnAction(t *testing.T) {
	target, _ := entity.Parse("workload:prod/shop/Deployment/web")
	req := &executors.PlanRequest{Executor: "world", Action: "scale", Target: target, Params: json.RawMessage(`{"replicas":3}`)}
	found := &executors.Plan{Resolved: json.RawMessage(`{"uid":"u"}`), PreState: json.RawMessage(`{"replicas":2}`), Blast: []entity.Ref{target}}
	p, err := action().Plan(req, found)
	want := changes.Plan{Executor: "world", Action: "scale", Target: target, Params: req.Params, Resolved: found.Resolved, PreState: found.PreState, Blast: found.Blast, Tier: 1, Rollback: "scale back", Window: time.Minute}
	if err != nil || !reflect.DeepEqual(p, want) || !reflect.DeepEqual(executors.Request(p), req) {
		t.Fatalf("Plan = %+v, %v; want %+v, and the request back", p, err, want)
	}
	found.Blast[0] = entity.Ref{}
	if p.Blast[0] != target {
		t.Error("the executor holds on to the plan")
	}
	for _, f := range []*executors.Plan{nil, found, {Resolved: json.RawMessage(`[]`)}} {
		if _, err := action().Plan(req, f); !errors.Is(err, executors.ErrSpec) {
			t.Errorf("Plan of %+v = %v, want ErrSpec", f, err)
		}
	}
	for s, ok := range map[string]bool{"workload:prod/shop/Deployment/web": true, "host:ext/db01": true, "host:agent/7f3c": false, "cluster:prod": false, "control:x": false} {
		r, _ := entity.Parse(s)
		if err := action().Takes(r); (err == nil) != ok || err != nil && !errors.Is(err, executors.ErrTarget) {
			t.Errorf("Takes(%s) = %v", s, err)
		}
	}
	if err := action().Takes(entity.Ref{}); !errors.Is(err, executors.ErrTarget) {
		t.Errorf("Takes of no reference = %v", err)
	}
}

func TestOutcome(t *testing.T) {
	r := &changes.Receipt{Ref: "r"}
	for _, c := range []struct {
		r    *changes.Receipt
		err  error
		want changes.Outcome
	}{
		{r, nil, changes.Outcome{Result: changes.ResultApplied, Receipt: r}}, {nil, nil, changes.Outcome{Result: changes.ResultLost}},
		{r, errors.New("x"), changes.Outcome{Result: changes.ResultFailed, Reason: "x"}}, {nil, errors.New(""), changes.Outcome{Result: changes.ResultFailed, Reason: "the executor does not say why"}},
		{nil, fmt.Errorf("%w: y", executors.ErrRefused), changes.Outcome{Result: changes.ResultRefused, Reason: "executors: the call wrote nothing: y"}},
		{nil, fmt.Errorf("x after release: %w", kernel.ErrInactive), changes.Outcome{Result: changes.ResultLost}},
		{nil, fmt.Errorf("%w: %w", executors.ErrRefused, kernel.ErrInactive), changes.Outcome{Result: changes.ResultRefused, Reason: "executors: the call wrote nothing: inactive context"}},
	} {
		if got := executors.Outcome(c.r, c.err); got != c.want || got.Check() != nil {
			t.Errorf("Outcome(%v, %v) = %+v, want %+v", c.r, c.err, got, c.want)
		}
	}
	for r, ok := range map[*executors.Readback]bool{nil: false, {}: false, {State: "cleared"}: false, {State: executors.Unreadable}: true} {
		if err := r.Check(); (err == nil) != ok {
			t.Errorf("Check of %+v = %v", r, err)
		}
	}
}
