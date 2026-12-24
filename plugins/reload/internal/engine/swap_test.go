// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/plugins/reload/internal/engine"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// tree is a loader that records what the engine asks of it, in the log it shares with the
// launcher. A row starts ACTIVE.
type tree struct {
	log    *log
	mu     sync.Mutex
	rows   map[string]loader.Entry
	refuse error  // the next Apply is refused whole
	half   error  // the next Apply returns it with its results
	bad    string // the plugin whose rows are FAILED
}

type log struct {
	mu sync.Mutex
	s  []string
}

func (l *log) add(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.s = append(l.s, fmt.Sprintf(format, a...))
}

func (l *log) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.s
	l.s = nil
	return s
}

func (t *tree) Apply(_ context.Context, ops []loader.Op) ([]loader.Result, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var res []loader.Result
	var said []string
	for _, op := range ops {
		said = append(said, string(op.Kind)+" "+op.Entry.ID+" "+op.Entry.Plugin)
	}
	t.log.add("apply %s", strings.Join(said, ", "))
	if err := t.refuse; err != nil {
		t.refuse = nil
		return nil, err
	}
	for _, op := range ops {
		e := t.rows[op.Entry.ID]
		e.Mount, e.State = loader.Mounted, kernel.Active
		if op.Kind != loader.OpRestart {
			e.Spec = op.Entry
		}
		if e.Spec.Plugin == t.bad {
			e.State = kernel.Failed
		}
		t.rows[op.Entry.ID] = e
		res = append(res, loader.Result{ID: op.Entry.ID, Outcome: loader.Restarted})
	}
	err := t.half
	t.half = nil
	return res, err
}

func (t *tree) Await(_ context.Context, id string) (kernel.State, error) {
	t.log.add("await")
	e, ok := t.Locate(id)
	if !ok {
		return "", loader.ErrNotFound
	}
	return e.State, nil
}

func (t *tree) Locate(id string) (loader.Entry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.rows[id]
	return e, ok
}

func (t *tree) Create(context.Context, loader.EntrySpec) error { return nil }
func (t *tree) Update(context.Context, loader.EntrySpec) error { return nil }
func (t *tree) Remove(context.Context, string) error           { return nil }

// swaps is an engine whose tree runs the row "store" on acme/old, with "user" in its
// restart closure, and whose candidate runs it on acme/new.
type swaps struct {
	t      *testing.T
	log    *log
	tree   *tree
	l      *launchfake.Launcher
	e      *engine.Engine
	old    launch.Composition
	events []def.Result
	// What each of the two ends of BeginSwap says: first the generation's, then the
	// rollback's.
	begin, end [2]error
}

func newSwaps(t *testing.T) *swaps {
	t.Helper()
	rows := func(store string) []launch.Row {
		return []launch.Row{{ID: "store", Plugin: store, Enabled: true}, {ID: "user", Plugin: "acme/user", Enabled: true}, {ID: "idle", Plugin: "acme/user", Enabled: true}}
	}
	w := &swaps{t: t, log: &log{}, old: launch.Composition{Digest: launch.Digest{1}, Rows: rows("acme/old")}}
	w.tree = &tree{log: w.log, rows: map[string]loader.Entry{}}
	for _, r := range w.old.Rows {
		w.tree.rows[r.ID] = loader.Entry{Spec: loader.EntrySpec{ID: r.ID, Plugin: r.Plugin, Enabled: true}, Mount: loader.Mounted, State: kernel.Active}
	}
	next := launch.Composition{Digest: launch.Digest{2}, Rows: rows("acme/new")}
	w.l, _ = launchfake.New()
	w.l.Current = w.old
	w.l.ComposeFn = func(context.Context) (launch.Composition, error) { return next, nil }
	w.l.PlanFn = func(_ context.Context, from, to launch.Composition) (launch.Plan, error) {
		return launch.Plan{From: from.Digest, To: to.Digest, Closure: []string{"store", "user"},
			Entries: []launch.PlanEntry{{ID: "store", Action: launch.ActionUpdate}, {ID: "user", Action: launch.ActionUnchanged}, {ID: "idle", Action: launch.ActionUnchanged}}}, nil
	}
	n := 0
	w.l.BeginSwapFn = func(_ context.Context, from, to launch.Composition) (func(bool) error, error) {
		i := n % 2
		n++
		w.log.add("begin %d>%d", from.Digest[0], to.Digest[0])
		if err := w.begin[i]; err != nil {
			return nil, err
		}
		return func(applied bool) error { w.log.add("end %t", applied); return w.end[i] }, nil
	}
	w.e = engine.New(engine.Deps{Profile: w.l, Catalog: w.l, Loader: w.tree, Self: "aiops/reload",
		Publish: func(_ context.Context, a composition.Applied) error {
			w.log.add("publish %d %t", a.Generation, a.Report.Pass)
			return nil
		},
		Progress: func(_ context.Context, r def.Result) error {
			w.log.add("event %s", r.Status)
			return nil
		},
		Go: func(_ string, run func(context.Context) error) error {
			go func() { _ = run(t.Context()) }()
			return nil
		},
		Refuse: func() error { return nil },
		Hold:   func(context.Context, launch.Composition) error { return nil },
		Record: func(_ context.Context, v engine.Verdict) {
			if v.Applying {
				w.log.add("applying %d", v.Generation)
				return
			}
			w.log.add("record %d %d %t", v.Generation, v.Restores, v.Report.Pass)
		},
	}, engine.NewMemory(), 4, 8)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = w.e.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return w
}

// submit runs one operation and returns its result and its log, the reads of the rows
// left out but for the first of each settle.
func (w *swaps) submit() (def.Result, []string) {
	w.t.Helper()
	w.log.take()
	id, err := w.e.Submit(w.t.Context(), def.Op{Source: "test"})
	if err != nil {
		w.t.Fatal(err)
	}
	r, err := w.e.Await(w.t.Context(), id)
	if err != nil {
		w.t.Fatal(err)
	}
	return r, slices.Compact(w.log.take())
}

func notDrained(what string) error { return fmt.Errorf("%w: %s", launch.ErrNotDrained, what) }

// A provider that is not drained once its batch is about to be applied stops the
// operation before it: nothing is applied and no reload/operation says that it is.
func TestUndrainedSwapStopsBeforeTheBatch(t *testing.T) {
	w := newSwaps(t)
	w.begin[0] = notDrained("the old provider holds rows")
	r, said := w.submit()
	if r.Status != def.Rejected || r.Stage != def.StageApply || r.Generation != 0 || !errors.Is(r.Err, launch.ErrNotDrained) {
		t.Fatalf("result = %+v", r)
	}
	if want := []string{"begin 1>2"}; !slices.Equal(said, want) {
		t.Errorf("order = %q, want %q", said, want)
	}
	if w.l.Committed().Digest != w.old.Digest {
		t.Error("a rejected generation was committed")
	}
	// The queue goes on, and the same swap passes once the provider is drained.
	w.begin[0], w.begin[1] = nil, nil
	if r, said = w.submit(); r.Status != def.Passed || !slices.Contains(said, "end true") {
		t.Errorf("a drained swap = %+v, %q", r, said)
	}
}

// A write lands after the check and before the quiesce, so the disposer of the old
// provider says false. The running generation is restored at once: the candidate is
// neither settled nor judged, the rows of the closure are started again whatever their
// state, and the result names Drained() (ADR-064 decision 30).
func TestWriteAfterTheCheckRestores(t *testing.T) {
	w := newSwaps(t)
	w.end[0] = notDrained("a write landed")
	w.tree.half = errors.New("the second batch did not run")
	r, said := w.submit()
	if r.Status != def.RolledBack || r.Generation != 1 || r.Rollback == nil || r.Rollback.Err != nil || r.Rollback.Generation != 2 {
		t.Fatalf("result = %+v (rollback %+v)", r, r.Rollback)
	}
	if !errors.Is(r.Err, launch.ErrNotDrained) || errors.Is(r.Err, def.ErrVerdict) || !strings.Contains(r.Err.Error(), "a write landed") ||
		!strings.Contains(r.Err.Error(), "the second batch did not run") {
		t.Errorf("err = %v", r.Err)
	}
	if r.Report.Pass || len(r.Report.Rows) != 1 || r.Report.Rows[0].Outcome != "fail" {
		t.Errorf("report = %+v", r.Report)
	}
	want := []string{"begin 1>2", "applying 1", "event running", "apply update store acme/new", "end true", "publish 1 false", "record 1 0 false",
		"begin 2>1", "apply update store acme/old, restart user ", "end true", "await", "publish 2 true", "record 2 1 true", "event rolled back"}
	if !slices.Equal(said, want) {
		t.Errorf("order =\n%s\nwant\n%s", strings.Join(said, "\n"), strings.Join(want, "\n"))
	}
	if w.l.Committed().Digest != w.old.Digest {
		t.Error("the committed composition is not the restored one")
	}
	if _, err := w.e.Submit(t.Context(), def.Op{}); err != nil {
		t.Errorf("Submit after the restore = %v", err)
	}
}

// A batch that the loader refuses disposed nothing: its end is told so, and what it says
// is no reason of the refusal.
func TestRefusedBatchEndsTheSwapUnapplied(t *testing.T) {
	w := newSwaps(t)
	refused := errors.New("refused")
	w.tree.refuse = refused
	r, said := w.submit()
	if r.Status != def.Rejected || r.Stage != def.StageApply || !errors.Is(r.Err, refused) || errors.Is(r.Err, launch.ErrNotDrained) {
		t.Fatalf("result = %+v", r)
	}
	if want := []string{"begin 1>2", "applying 1", "event running", "apply update store acme/new", "end false", "event rejected"}; !slices.Equal(said, want) {
		t.Errorf("order = %q, want %q", said, want)
	}
}

// A rollback takes the new provider away. It asks that one as well, goes on whatever it
// says, and names an answer that is not true, so the operator learns of the rows that the
// consumers wrote meanwhile. The refusal is no cause of the result.
func TestRollbackNamesWhatTheNewProviderKeeps(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(w *swaps, left error)
	}{
		{"before its batch", func(w *swaps, left error) { w.begin[1] = left }},
		{"in its disposer", func(w *swaps, left error) { w.end[1] = left }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newSwaps(t)
			w.tree.bad = "acme/new" // the verdict fails
			tc.setup(w, notDrained("the new provider holds rows"))
			r, _ := w.submit()
			if r.Status != def.RolledBack || !strings.Contains(r.Err.Error(), "the new provider holds rows") || errors.Is(r.Err, launch.ErrNotDrained) || !errors.Is(r.Err, def.ErrVerdict) {
				t.Errorf("result = %+v", r)
			}
		})
	}
}
