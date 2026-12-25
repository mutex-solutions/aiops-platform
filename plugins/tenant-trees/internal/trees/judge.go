// SPDX-License-Identifier: Apache-2.0

package trees

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// operation is a reload operation that is not final: what the trees held before it changed
// anything, by which its verdict on a copy is the one that reload gives on a row (ADR-065
// decision 6), and the rows that it brings, which the committed composition does not name yet.
type operation struct {
	id       reload.ID
	from, to launch.Digest
	ids      []string
	before   map[string]held // by entry; no group
}

type held struct {
	spec   loader.EntrySpec
	active bool
}

func newOperation(plan launch.Plan) *operation {
	op := &operation{from: plan.From, to: plan.To, before: map[string]held{}}
	for _, e := range plan.Entries {
		op.ids = append(op.ids, e.ID)
	}
	return op
}

// operation follows reload/operation. The event of one that is about to be applied comes while
// everything is as it was, and that of its end may show another composition than the last
// verdict, as after one that was abandoned.
func (r *row) operation(res reload.Result) {
	var op *operation
	if !res.Status.Done() {
		op = newOperation(res.Plan)
		op.id = res.ID
		for _, row := range r.rows.Mounted(composition.ScopeProcess) {
			if e, ok := r.loader.Locate(row.ID); ok && strings.HasPrefix(row.ID, "@") && e.Spec.Plugin != loader.GroupPlugin {
				op.before[row.ID] = held{e.Spec, e.State == kernel.Active}
			}
		}
	}
	r.m.mu.Lock()
	r.m.op = op
	r.m.mu.Unlock()
	if op == nil {
		r.poke()
	}
}

// resume forgets an operation that ended while no activation of the row was there to hear it.
func (r *row) resume() {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	if r.m.op == nil {
		return
	}
	if res, ok := r.reload.Result(r.m.op.id); !ok || res.Status.Done() {
		r.m.op = nil
	}
}

// judge brings the trees to the generation that reload has applied, or restored, and says of
// each copy what reload says of a row: one that the generation created or changed is to be
// ACTIVE, and so is one that was. Any other that is not ACTIVE is a warning, and what a
// rollback restores is held to the state before the generation alone.
func (r *row) judge(ctx context.Context, plan launch.Plan) (out []composition.RowReport, err error) {
	r.m.mu.Lock()
	op := r.m.op
	if op == nil { // it began before this activation: whatever stands is new
		op = newOperation(plan)
		r.m.op = op
	}
	r.m.mu.Unlock()
	restore := op.from == plan.To && op.to == plan.From && plan.From != plan.To
	err = r.alone(ctx, func(ctx context.Context) error {
		out = r.wrong(r.follow(ctx), restore)
		return r.report(ctx, op, restore, &out)
	})
	return out, err
}

// wrong reports each tenant whose tree could not be brought, and the directory.
func (r *row) wrong(err error, restore bool) (out []composition.RowReport) {
	outcome := "fail"
	if restore { // the copies that were ACTIVE before say whether anything is missing
		outcome = "warning"
	}
	var errs []error
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs = joined.Unwrap()
	} else if err != nil {
		errs = []error{err}
	}
	for _, err := range errs {
		id := "tenant-trees"
		if t := (*TreeError)(nil); errors.As(err, &t) {
			id = "@" + t.Tenant
		}
		out = append(out, composition.RowReport{ID: id, Outcome: outcome, Detail: err.Error()})
	}
	return out
}

func (r *row) report(ctx context.Context, op *operation, restore bool, out *[]composition.RowReport) error {
	specs := map[string]loader.EntrySpec{}
	var ids []string
	for _, tenant := range r.standing() {
		for _, id := range r.present(tenant) {
			if e, ok := r.loader.Locate(id); ok && e.Spec.Plugin != loader.GroupPlugin {
				specs[id], ids = e.Spec, append(ids, id)
			}
		}
	}
	states, err := r.settle(ctx, ids)
	if err != nil {
		return err
	}
	if restore {
		// The kernel keeps a copy that failed in the generation FAILED where the way back changes
		// nothing of it.
		var ops []loader.Op
		for _, id := range ids {
			if op.before[id].active && states[id] == kernel.Failed {
				ops = append(ops, loader.Op{Kind: loader.OpRestart, Entry: loader.EntrySpec{ID: id}})
			}
		}
		if len(ops) > 0 {
			if err := r.apply(ctx, ops); err != nil {
				return err
			}
			if states, err = r.settle(ctx, ids); err != nil {
				return err
			}
		}
		for id, was := range op.before {
			if _, there := specs[id]; !there && was.active {
				*out = append(*out, composition.RowReport{ID: id, Outcome: "fail", Detail: "was ACTIVE in the tree of its tenant and is not in it any more"})
			}
		}
	}
	for _, id := range ids {
		was, known := op.before[id]
		changed := !restore && (!known || !same(was.spec, specs[id]))
		rep := composition.RowReport{ID: id, State: states[id]}
		switch {
		case !changed && !was.active && states[id] == kernel.Active:
			continue
		case states[id] == kernel.Active:
			rep.Outcome = "pass"
		case changed:
			rep.Outcome, rep.Detail = "fail", "created or changed in the tree of its tenant by this generation and not ACTIVE"
		case was.active:
			rep.Outcome, rep.Detail = "fail", "was ACTIVE in the tree of its tenant and is not any more"
		default:
			rep.Outcome, rep.Detail = "warning", "was not ACTIVE in the tree of its tenant before the generation either"
		}
		*out = append(*out, rep)
	}
	slices.SortFunc(*out, func(a, b composition.RowReport) int { return strings.Compare(a.ID, b.ID) })
	return nil
}

// same compares two specs but for the revision, which says no more than the config.
func same(a, b loader.EntrySpec) bool {
	a.Revision, b.Revision = "", ""
	return reflect.DeepEqual(a, b)
}
