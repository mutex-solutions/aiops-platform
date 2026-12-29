// SPDX-License-Identifier: Apache-2.0

// Package executors is the registry of what can write to a target (00-decisions.md section 2.2;
// 03-c3-kernel.md section 5; 07-c4-plugin-sdk.md section 4.3; ADR-066 decisions 1 and 8 to 10). An
// executor is a contribution with a closed catalogue of typed actions. The provider of Key is its
// dispatcher and its only caller. The registry plans and reads back for others; it has no way to
// apply, since only the job of the dispatcher itself does, for a change that is approved, with a
// token that the ledger signed and the lease that comes for it.
package executors

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the executors registry, class P: provider-bound and with an open consumer side.
var Key = kernel.NewKey[Registry]("executors", 0, kernel.ProviderBound())

// The refusals of the registry and of an executor, beside those of tenants.Table for a name.
var (
	// ErrExecutor refuses a registration of no executor.
	ErrExecutor = errors.New("executors: the registration has no executor")
	// ErrAction reports an action that is not in the catalogue of the executor.
	ErrAction = errors.New("executors: no such action")
	// ErrTarget refuses a target of a kind that the action does not declare, a key-only one always,
	// and one that the executor does not know or does not write to.
	ErrTarget = errors.New("executors: the action does not take this target")
	// ErrParams refuses parameters outside the schema of the action.
	ErrParams = errors.New("executors: the parameters do not fit the action")
	// ErrRefused is the error of an Apply or a Rollback that wrote nothing, for a conflict or for a
	// lease that it did not get: the change goes back for approval. kernel.ErrInactive leaves open
	// whether it wrote. Every other error says that the executor began to act.
	ErrRefused = errors.New("executors: the call wrote nothing")
	// ErrSpec reports an executor whose catalogue or plan is not valid.
	ErrSpec = errors.New("executors: the executor does not say what it does")
)

// Executor is the contribution. Its methods may be called at once. Each returns ctx's error once ctx
// ends, and kernel.ErrInactive once its row is released, and no error holds a credential.
type Executor interface {
	// Describe returns the catalogue, the same for the life of a registration.
	Describe(ctx context.Context) (*Spec, error)
	// Plan says what the action would do and writes nothing. It reads with a read credential of the
	// executor's own. It returns ErrAction, ErrTarget and ErrParams, in this order: a target that the
	// executor does not write to is ErrTarget whatever the parameters are, so that a plan with none says
	// whether the action can be offered. An object that is gone may be found out later.
	Plan(ctx context.Context, req *PlanRequest) (*Plan, error)
	// Apply makes the write that req.Plan says. It is idempotent on the token: a second call with
	// one token writes nothing more and returns a receipt too. It takes its write credential from
	// req.Lease and from nowhere else. An error that matches ErrRefused says that it wrote nothing.
	Apply(ctx context.Context, req *ApplyRequest) (*changes.Receipt, error)
	// Rollback undoes what an Apply of req.Plan wrote, a part of it included, and goes back to
	// req.Plan.PreState. It is deterministic and idempotent on the token. For an action whose
	// rollback is changes.Noop it sends nothing.
	Rollback(ctx context.Context, req *RollbackRequest) (*changes.Receipt, error)
	// Verify reads back whether the target shows what req.Plan says, or, for a rollback, what was
	// there before it. It has no token and writes nothing.
	Verify(ctx context.Context, req *ReadbackRequest) (*Readback, error)
}

// Spec is the catalogue of an executor.
type Spec struct{ Actions []ActionSpec }

// ActionSpec is one typed action.
type ActionSpec struct {
	Executor string // the name of the registration; the registry sets it
	Name     string
	Title    string               // for the person who picks it
	Tier     int                  // 0 to changes.MaxTier: the size of the blast radius, fixed
	Params   json.RawMessage      // a JSON Schema of an object
	Targets  []changes.TargetKind // what it takes
	Effects  Effects
	Rollback string        // what undoes it, in words, or changes.Noop
	Deadline time.Duration // of one Apply or Rollback, MaxDeadline at most
	Window   time.Duration // in which the checks after the write may find the condition gone
}

// Effects says whether an action writes. A catalogue has write actions alone: a read is a tool.
type Effects string

// Write is the one kind of effect.
const Write Effects = "write"

// MaxDeadline is the longest that one call may take (ADR-019 decision 4).
const MaxDeadline = 5 * time.Minute

// PlanRequest asks for one action on one target.
type PlanRequest struct {
	Executor, Action string
	Target           entity.Ref
	Params           json.RawMessage // a JSON object; none is {}
}

// Plan is what an executor finds. The registry makes the changes.Plan of it, with the tier and the
// rollback of the catalogue, so that no executor says another one for a single plan.
type Plan struct {
	Resolved, PreState json.RawMessage // as in changes.Plan
	Blast              []entity.Ref    // what else the write touches
}

// ApplyRequest asks for one write.
type ApplyRequest struct {
	Token    changes.ChangeToken // what the call is idempotent on; it opens nothing for an executor
	ChangeID string
	Plan     changes.Plan
	// Lease returns the write credential of this call, which the dispatcher took before it. Every
	// call of it gives the one lease, which ends when Apply returns: from then on the error matches
	// ErrRefused.
	Lease func(ctx context.Context) (credentials.Lease, error)
}

// RollbackRequest asks to undo one write. Plan.RollbackOf is the change that made it, and ChangeID
// the one of the rollback.
type RollbackRequest ApplyRequest

// ReadbackRequest asks what the target shows of a plan, which is a rollback where Plan.RollbackOf
// says so.
type ReadbackRequest struct{ Plan changes.Plan }

// Readback is what an executor read, and never a verdict (07-c4-plugin-sdk.md section 4.6).
type Readback struct {
	State  ReadState
	Detail string // what was read, for the timeline: no credential and no personal data
}

// ReadState is a closed list.
type ReadState string

// The states.
const (
	Applied    ReadState = "applied"
	NotApplied ReadState = "not_applied"
	Unreadable ReadState = "unreadable"
)

// Registration says where an executor is filed: its tenant, "" for one of process scope, its row
// and its name.
type Registration = tenants.Registration

// Registry is what Key serves, for the tenant of the handle in ctx. It has no Apply. Once the
// provider's activation is released every method returns kernel.ErrInactive or nothing.
type Registry interface {
	// Register adds e under name as an effect of c's fiber, labelled Label(name). The tenant is
	// that of the tree that c is in. It returns ErrExecutor, and tenants.ErrName for a name that is
	// empty or taken.
	Register(c *kernel.Context, name string, e Executor) error
	// Catalogue returns the actions of every executor of the tenant, sorted by executor, each in
	// the order of its Spec. The error is of those that did not answer; the others are there.
	Catalogue(ctx context.Context) ([]ActionSpec, error)
	// Plan has the executor plan the action, and writes nothing. It refuses a target of a kind that
	// the action does not declare before the executor plans.
	Plan(ctx context.Context, req *PlanRequest) (changes.Plan, error)
	// Verify has the executor of c read back what c wrote.
	Verify(ctx context.Context, c changes.Change) (Readback, error)
	// Inventory returns every registration, of every tenant, sorted by name, then tenant.
	Inventory() []Registration
}

// Label is the ledger label of the registration of name.
func Label(name string) string { return "executors:" + name }

// Check returns an error that matches ErrSpec for a catalogue that is not valid, or nil.
func (s *Spec) Check() error {
	if s == nil || len(s.Actions) == 0 {
		return fmt.Errorf("%w: it has no action", ErrSpec)
	}
	for i, a := range s.Actions {
		bad := func(what string) error { return fmt.Errorf("%w: the action %q %s", ErrSpec, a.Name, what) }
		var schema struct{ Type string }
		switch {
		case a.Name == "" || strings.ContainsFunc(a.Name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }):
			return bad("has no name of one word")
		case slices.ContainsFunc(s.Actions[:i], func(b ActionSpec) bool { return b.Name == a.Name }):
			return bad("is there twice")
		case a.Title == "" || a.Rollback == "":
			return bad("says no title or no rollback")
		case a.Tier < 0 || a.Tier > changes.MaxTier:
			return bad("has no tier of 0 to 3")
		case json.Unmarshal(a.Params, &schema) != nil || schema.Type != "object":
			return bad("has no JSON Schema of an object")
		case len(a.Targets) == 0 || slices.ContainsFunc(a.Targets, func(k changes.TargetKind) bool { return !k.Valid() }):
			return bad("declares no kind of target, or one that is none")
		case a.Effects != Write:
			return bad("does not declare that it writes")
		case a.Deadline <= 0 || a.Deadline > MaxDeadline || a.Window <= 0:
			return bad("has no deadline within five minutes, or no window")
		}
	}
	return nil
}

// Action returns the action name of the catalogue, or ErrAction.
func (s *Spec) Action(name string) (ActionSpec, error) {
	for _, a := range s.Actions {
		if a.Name == name {
			return a, nil
		}
	}
	return ActionSpec{}, fmt.Errorf("%w: %q", ErrAction, name)
}

// Takes returns ErrTarget unless the action takes target.
func (a ActionSpec) Takes(target entity.Ref) error {
	if k := changes.KindOf(target); k == "" || !slices.Contains(a.Targets, k) {
		return fmt.Errorf("%w: %q takes %v and not %q", ErrTarget, a.Name, a.Targets, target)
	}
	return nil
}

// Plan makes the plan of a change from what the executor of a found for req, and checks it.
func (a ActionSpec) Plan(req *PlanRequest, p *Plan) (changes.Plan, error) {
	if p == nil {
		return changes.Plan{}, fmt.Errorf("%w: it gives no plan of %q", ErrSpec, a.Name)
	}
	out := changes.Plan{Executor: req.Executor, Action: a.Name, Target: req.Target, Params: req.Params, Resolved: p.Resolved, PreState: p.PreState,
		Blast: p.Blast, Tier: a.Tier, Rollback: a.Rollback, Window: a.Window}.Clone()
	if err := out.Check(); err != nil {
		return changes.Plan{}, fmt.Errorf("%w: %w", ErrSpec, err)
	}
	return out, nil
}

// Request returns the request that a plan was made for, to make it again.
func Request(p changes.Plan) *PlanRequest {
	return &PlanRequest{Executor: p.Executor, Action: p.Action, Target: p.Target, Params: slices.Clone(p.Params)}
}

// Outcome is what an Apply or a Rollback that was called, and that returned in time, reports to the
// ledger. A call that did not return in time or that panicked is changes.ResultLost, and one that
// was never made changes.ResultRefused, which its dispatcher knows. kernel.ErrInactive is lost too: the
// row of the executor ended before the write, or cut it, and the error does not say which.
func Outcome(r *changes.Receipt, err error) changes.Outcome {
	switch {
	case errors.Is(err, ErrRefused):
		return changes.Outcome{Result: changes.ResultRefused, Reason: reason(err)}
	case errors.Is(err, kernel.ErrInactive):
		return changes.Outcome{Result: changes.ResultLost}
	case err != nil:
		return changes.Outcome{Result: changes.ResultFailed, Reason: reason(err)}
	case r == nil: // it may have written and does not say so
		return changes.Outcome{Result: changes.ResultLost}
	}
	return changes.Outcome{Result: changes.ResultApplied, Receipt: r}
}

func reason(err error) string { return cmp.Or(err.Error(), "the executor does not say why") }

// Check returns an error that matches ErrSpec for a read-back of no state of the list, or nil.
func (r *Readback) Check() error {
	if r == nil || !slices.Contains([]ReadState{Applied, NotApplied, Unreadable}, r.State) {
		return fmt.Errorf("%w: its read-back has no state of the list", ErrSpec)
	}
	return nil
}
