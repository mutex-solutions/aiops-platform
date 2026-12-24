// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory reload of the reload definition: it queues nothing,
// records each submission and answers it with the result a test scripts. Its plugin
// provides reload.Key and binds composition/applied and reload/operation, so a
// listener of either event can be driven with Publish and Progress
// (07-c4-plugin-sdk.md:1410). It imports the standard library,
// sdk/kernel and its definition only.
package fake

import (
	"context"
	"slices"
	"sync"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Reload is an in-memory reload.Reload. Every submission is Passed at once unless
// Next says otherwise. A result that is not final stays as it stands until Finish
// makes it final, and Await waits until then.
type Reload struct {
	// Next, when set before a Submit, is the result the submission gets; its ID and
	// Op are overwritten. SubmitErr, when set, is what Submit returns.
	Next      *reload.Result
	SubmitErr error
	// Answers is what Drained returns, nil for a tree with no durable-class provider.
	Answers []launch.DrainedAnswer

	mu        sync.Mutex
	results   map[reload.ID]reload.Result
	changed   chan struct{} // closed and replaced by each Finish
	subs      []reload.Op
	applied   kernel.EventDispatcher[composition.Applied]
	operation kernel.EventDispatcher[reload.Result]
}

var _ reload.Reload = (*Reload)(nil)

// New returns an empty reload and the plugin that provides it under reload.Key.
// Each call returns a new plugin value, a new entry of its own. Each activation
// provides the methods of reload.Reload only, as served: Publish, Progress and
// Submissions are the test's (no side door, 07-c4-plugin-sdk.md §4.3).
func New() (*Reload, kernel.Plugin) {
	f := &Reload{results: map[reload.ID]reload.Result{}, changed: make(chan struct{})}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/reload-fake",
		Provides: []kernel.AnyKey{reload.Key},
		Apply: func(c *kernel.Context, _ any) error {
			f.applied = reload.Applied.Bind(c)
			f.operation = reload.Operation.Bind(c)
			return reload.Key.Provide(c, served{f, c.Std()})
		},
	})
}

// Inventory is empty: a submission is a call, not a registration, so a caller
// leaves nothing behind (ADR-060 decision 12).
func (*Reload) Inventory() []string { return nil }

// served is what an activation provides: the reload, whose Submit and Drained are refused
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

// Submit records op and gives it the next result.
func (f *Reload) Submit(_ context.Context, op reload.Op) (reload.ID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.SubmitErr != nil {
		return 0, f.SubmitErr
	}
	id := reload.ID(len(f.subs) + 1)
	f.subs = append(f.subs, op)
	r := reload.Result{Status: reload.Passed}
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
