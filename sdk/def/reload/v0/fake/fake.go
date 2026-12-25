// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory reload of the reload definition: it queues nothing,
// records each submission and answers it with the result a test scripts, or with the
// verdict of the functions that Judge was given. Its plugin
// provides reload.Key and binds composition/applied, reload/operation and
// reload/committer, so a listener of each can be driven with Publish, Progress and Tell
// (07-c4-plugin-sdk.md:1410). It imports the standard library,
// sdk/kernel and its definition only.
package fake

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Reload is an in-memory reload.Reload. Every submission is Passed at once unless
// Next says otherwise, or, without Next, a function given to Judge does. A result that is not final stays as it stands until Finish
// makes it final, and Await waits until then.
type Reload struct {
	// Next, when set before a Submit, is the result the submission gets; its ID and
	// Op are overwritten. SubmitErr, when set, is what Submit returns.
	Next      *reload.Result
	SubmitErr error
	// Answers is what Drained returns, nil for a tree with no durable-class provider.
	Answers []launch.DrainedAnswer

	mu        sync.Mutex
	records   []audit.Record
	results   map[reload.ID]reload.Result
	changed   chan struct{} // closed and replaced by each Finish
	subs      []reload.Op
	judges    map[string]judge
	applied   kernel.EventDispatcher[composition.Applied]
	operation kernel.EventDispatcher[reload.Result]
	committer kernel.EventDispatcher[reload.CommitterState]
}

type judge struct {
	c  *kernel.Context
	fn reload.JudgeFunc
}

var _ reload.Reload = (*Reload)(nil)

// New returns an empty reload and the plugin that provides it under reload.Key.
// Each call returns a new plugin value, a new entry of its own. Each activation
// provides the methods of reload.Reload only, as served: Publish, Progress and
// Submissions are the test's (no side door, 07-c4-plugin-sdk.md §4.3).
func New() (*Reload, kernel.Plugin) {
	f := &Reload{results: map[reload.ID]reload.Result{}, changed: make(chan struct{}), judges: map[string]judge{}}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/reload-fake",
		Provides: []kernel.AnyKey{reload.Key},
		Apply: func(c *kernel.Context, _ any) error {
			f.applied = reload.Applied.Bind(c)
			f.operation = reload.Operation.Bind(c)
			f.committer = reload.Committer.Bind(c)
			return reload.Key.Provide(c, served{f, c.Std()})
		},
	})
}

// Inventory lists what callers registered: "judge/<name>" for each function that Judge
// holds. A submission is a call and leaves nothing behind (ADR-060 decision 12).
func (f *Reload) Inventory() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, n := range slices.Sorted(maps.Keys(f.judges)) {
		out = append(out, "judge/"+n)
	}
	return out
}

// served is what an activation provides: the reload, whose Submit, Drained, Judge and Audit are refused
// with reload.ErrClosed once that activation unloads, as the reload row refuses it.
type served struct {
	reload.Reload
	std context.Context
}

func (s served) Submit(ctx context.Context, op reload.Op) (reload.ID, error) {
	if s.std.Err() != nil {
		return 0, reload.ErrClosed
	}
	return s.Reload.Submit(ctx, op)
}

func (s served) Drained(ctx context.Context) ([]launch.DrainedAnswer, error) {
	if s.std.Err() != nil {
		return nil, reload.ErrClosed
	}
	return s.Reload.Drained(ctx)
}

func (s served) Judge(c *kernel.Context, name string, fn reload.JudgeFunc) error {
	if s.std.Err() != nil {
		return reload.ErrClosed
	}
	return s.Reload.Judge(c, name, fn)
}

func (s served) Audit(ctx context.Context, r audit.Record) error {
	if s.std.Err() != nil {
		return reload.ErrClosed
	}
	return s.Reload.Audit(ctx, r)
}

// Audit keeps r, and refuses one that no chain takes.
func (f *Reload) Audit(_ context.Context, r audit.Record) error {
	if err := r.Check(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records = append(f.records, r)
	return nil
}

// Records lists what Audit kept, oldest first.
func (f *Reload) Records() []audit.Record {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.records)
}

// Judge registers fn until c unloads. Submit calls it when Next scripts nothing.
func (f *Reload) Judge(c *kernel.Context, name string, fn reload.JudgeFunc) error {
	if name == "" || fn == nil {
		return errors.New("reload fake: a judge needs a name and a function")
	}
	return c.Effect("reload judge "+name, func() (kernel.Disposer, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if _, taken := f.judges[name]; taken {
			return nil, fmt.Errorf("reload fake: the judge %q is taken", name)
		}
		f.judges[name] = judge{c, fn}
		return func(context.Context) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			delete(f.judges, name)
			return nil
		}, nil
	})
}

// verdict asks every judge about an empty plan, in the order of the names. One whose row is leaving is
// not asked, and one whose row leaves while a rollback asks it has no part in the verdict.
func (f *Reload) verdict(restore bool) composition.Report {
	f.mu.Lock()
	judges := maps.Clone(f.judges)
	f.mu.Unlock()
	rep := composition.Report{Pass: true}
	for _, n := range slices.Sorted(maps.Keys(judges)) {
		row := judges[n].c.Std()
		if row.Err() != nil {
			continue
		}
		rows, err := judges[n].fn(row, launch.Plan{})
		if restore && row.Err() != nil {
			continue
		}
		if err != nil {
			rows = append(rows, composition.RowReport{ID: n, Outcome: "fail", Detail: err.Error()})
		}
		rep.Rows = append(rep.Rows, rows...)
	}
	rep.Pass = !slices.ContainsFunc(rep.Rows, func(r composition.RowReport) bool { return r.Outcome == "fail" })
	return rep
}

// judged is the result of an operation that a script says nothing of.
func (f *Reload) judged() reload.Result {
	r := reload.Result{Status: reload.Passed, Report: f.verdict(false)}
	if r.Report.Pass {
		return r
	}
	r.Status, r.Err, r.Rollback = reload.RolledBack, reload.ErrVerdict, &reload.Rollback{Report: f.verdict(true)}
	if !r.Rollback.Report.Pass {
		r.Status, r.Err = reload.RollbackFailed, errors.Join(reload.ErrVerdict, reload.ErrRollback, reload.ErrStateUnknown)
	}
	return r
}

// Submit records op and gives it the next result.
func (f *Reload) Submit(_ context.Context, op reload.Op) (reload.ID, error) {
	var r reload.Result
	if f.Next == nil && f.SubmitErr == nil {
		r = f.judged()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.SubmitErr != nil {
		return 0, f.SubmitErr
	}
	id := reload.ID(len(f.subs) + 1)
	f.subs = append(f.subs, op)
	if f.Next != nil {
		r = *f.Next
	}
	r.ID, r.Op = id, op
	f.results[id] = r
	return id, nil
}

// Submissions lists the operations submitted so far, oldest first.
func (f *Reload) Submissions() []reload.Op {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.subs)
}

// Result returns the result of id.
func (f *Reload) Result(id reload.ID) (reload.Result, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.results[id]
	return r, ok
}

// Await returns the result of id once it is final, and ctx's error if ctx ends
// first.
func (f *Reload) Await(ctx context.Context, id reload.ID) (reload.Result, error) {
	for {
		if err := ctx.Err(); err != nil {
			return reload.Result{}, err
		}
		f.mu.Lock()
		r, ok := f.results[id]
		changed := f.changed
		f.mu.Unlock()
		if !ok {
			return reload.Result{}, reload.ErrUnknown
		}
		if r.Status.Done() {
			return r, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
		}
	}
}

// Drained returns Answers.
func (f *Reload) Drained(context.Context) ([]launch.DrainedAnswer, error) {
	return slices.Clone(f.Answers), nil
}

// Finish replaces the result of a submitted id with r, keeping its ID and Op, and
// wakes every Await. r need not be final. An id never submitted is left unknown.
func (f *Reload) Finish(id reload.ID, r reload.Result) {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, ok := f.results[id]
	if !ok {
		return
	}
	r.ID, r.Op = old.ID, old.Op
	f.results[id] = r
	close(f.changed)
	f.changed = make(chan struct{})
}

// Publish emits composition/applied to every listener.
func (f *Reload) Publish(ctx context.Context, a composition.Applied) error {
	return f.applied.Emit(ctx, kernel.Unscoped, a)
}

// Progress emits reload/operation with r to every listener, as reload does when an
// operation is about to apply a generation and when it is final. ctx stands for the
// context of the reload goroutine.
func (f *Reload) Progress(ctx context.Context, r reload.Result) error {
	return f.operation.Emit(ctx, kernel.Unscoped, r)
}

// Tell emits reload/committer with s to every listener.
func (f *Reload) Tell(ctx context.Context, s reload.CommitterState) error {
	return f.committer.Emit(ctx, kernel.Unscoped, s)
}
