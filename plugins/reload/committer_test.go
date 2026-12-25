// SPDX-License-Identifier: Apache-2.0

package reload_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/reload"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// store is platformSql and audit in memory: one lock, which another process may have, and
// one chain, whose appends may fail. The cases on a database are in test/recomposition.
// The cases run on the time of a bubble, so the waits of the committer take none.
type store struct {
	mu     sync.Mutex
	taken  bool // by another process
	lease  *lease
	broken error // every append
	chain  []audit.Record
	tries  int // of an append
}

type lease struct {
	context.Context
	end  func()
	dead atomic.Bool // its session is gone and the lease does not know it
}

func (l *lease) Check(context.Context) error {
	if l.dead.Load() {
		l.end()
	}
	if l.Err() != nil {
		return kernel.ErrInactive
	}
	return nil
}

func (l *lease) Release(context.Context) error { l.end(); return nil }

func (s *store) Lock(ctx context.Context, _ int64) (sql.Lease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taken || s.lease != nil && s.lease.Err() == nil {
		return nil, sql.ErrLocked
	}
	s.lease = &lease{}
	s.lease.Context, s.lease.end = context.WithCancel(ctx)
	return s.lease, nil
}

func (s *store) InTx(ctx context.Context, fn func(sql.Tx) error) error { return s.PlatformTx(ctx, fn) }
func (s *store) PlatformTx(_ context.Context, fn func(sql.Tx) error) error {
	return fn(nil)
}

func (s *store) AppendTx(_ sql.Tx, r audit.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tries++; s.broken != nil {
		return s.broken
	}
	s.chain = append(s.chain, r)
	return nil
}
func (s *store) Append(context.Context, audit.Record) error { return errors.ErrUnsupported }
func (s *store) Export(context.Context, int64, int) (audit.Page, error) {
	return audit.Page{}, errors.ErrUnsupported
}

// take has another process take the lock, or give it back.
func (s *store) take(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taken = on; on && s.lease != nil {
		s.lease.end()
	}
}

// steal has another process take the lock, of which this one hears nothing.
func (s *store) steal() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.taken = true
	s.lease.dead.Store(true)
}

func (s *store) set(broken error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.broken = broken
}

func (s *store) records() []audit.Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.chain)
}

func provides[T any](id string, k kernel.Key[T], v T) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: id, Provides: []kernel.AnyKey{k},
		Apply: func(c *kernel.Context, _ any) error { return k.Provide(c, v) }})
}

// cworld is a world whose composition has the rows of ids, each providing the key named so.
type cworld struct {
	*world
	st       *store
	platform *kernel.Fiber
	chain    *kernel.Fiber

	mu    sync.Mutex
	heard def.CommitterState
	times int
}

func newCommitter(t *testing.T, st *store, ids ...string) *cworld {
	t.Helper()
	w := &cworld{world: base(t), st: st}
	var rows []launch.Row
	for _, id := range ids {
		w.l.Modules = append(w.l.Modules, launch.CatalogEntry{ID: "aiops/" + id, Provides: []string{id}})
		rows = append(rows, row(id, "aiops/"+id, nil))
	}
	w.seed(rows...)
	w.next = launch.Composition{Digest: launch.Digest{2}, Rows: rows}
	active(t, w.root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops/latch", Hooks: []kernel.HookUse{def.Committer.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			def.Committer.On(c, kernel.DefaultStage, func(_ context.Context, s def.CommitterState) (any, error) {
				w.mu.Lock()
				defer w.mu.Unlock()
				w.heard, w.times = s, w.times+1
				return nil, nil
			})
			return nil
		}}), nil))
	if slices.Contains(ids, "platformSql") {
		w.platform = w.root.Plugin(provides[sql.Platform]("aiops/platformSql", sql.PlatformKey, st), nil)
		active(t, w.platform)
	}
	if slices.Contains(ids, "audit") {
		w.chain = w.root.Plugin(provides[audit.Audit]("aiops/audit", audit.Key, st), nil)
		active(t, w.chain)
	}
	w.fiber = w.root.Plugin(reload.New(), map[string]any{"queue": int64(4), "history": int64(8)})
	active(t, w.fiber)
	w.svc = w.consumer("aiops/submitter")
	return w
}

// told waits until the last reload/committer is one that ok takes.
func (w *cworld) told(what string, ok func(s def.CommitterState) bool) {
	w.t.Helper()
	var s def.CommitterState
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		w.mu.Lock()
		s = w.heard
		heard := w.times > 0
		w.mu.Unlock()
		if heard && ok(s) {
			return
		}
	}
	w.t.Fatalf("%s: reload/committer says %+v", what, s)
}

func held(s def.CommitterState) bool { return s.Held && s.Reason == "" }

// While another process has the lock, a composition with a provider of platformSql accepts
// no submission, and the event names composer and goes on doing so for whoever listens
// late. The lock is taken as soon as a try finds it free.
func TestNoSubmissionWithoutTheLock(t *testing.T) { synctest.Test(t, noSubmissionWithoutTheLock) }

func noSubmissionWithoutTheLock(t *testing.T) {
	w := newCommitter(t, &store{taken: true}, "platformSql")
	composer := func(s def.CommitterState) bool {
		return !s.Held && strings.Contains(s.Reason, "composer") && strings.Contains(s.Reason, "another process holds it")
	}
	w.told("with the lock taken", composer)
	if _, err := w.svc.Submit(t.Context(), def.Op{}); !errors.Is(err, def.ErrNotCommitter) || !strings.Contains(err.Error(), "composer") {
		t.Fatalf("Submit = %v, want ErrNotCommitter", err)
	}
	w.mu.Lock()
	n := w.times
	w.mu.Unlock()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
		w.mu.Lock()
		again := w.times > n+1
		w.mu.Unlock()
		if again {
			break
		}
		if time.Now().After(end) {
			t.Fatal("reload/committer was not repeated")
		}
	}
	w.st.take(false)
	w.told("with the lock free", held)
	if r := w.submit("test"); r.Status != def.Passed || r.Err != nil {
		t.Errorf("result = %+v", r)
	}
}

// An operation that was queued while the lock was held is not applied once it is lost.
func TestOperationQueuedBeforeTheLockWasLostIsRejected(t *testing.T) {
	synctest.Test(t, operationQueuedBeforeTheLockWasLostIsRejected)
}

func operationQueuedBeforeTheLockWasLostIsRejected(t *testing.T) {
	w := newCommitter(t, &store{}, "platformSql")
	w.told("at the start", held)
	g := newGate()
	w.l.ComposeFn = func(ctx context.Context) (launch.Composition, error) {
		if err := g.wait(ctx); err != nil {
			return launch.Composition{}, err
		}
		return w.next, nil
	}
	first, err := w.svc.Submit(t.Context(), def.Op{})
	if err != nil {
		t.Fatal(err)
	}
	<-g.entered
	second, err := w.svc.Submit(t.Context(), def.Op{})
	if err != nil {
		t.Fatal(err)
	}
	w.st.take(true)
	w.told("once it is lost", func(s def.CommitterState) bool { return !s.Held })
	close(g.release)
	// The first was composed and applied, and finds at its end that it may not commit.
	r, err := w.svc.Await(t.Context(), first)
	if err != nil || r.Status != def.RolledBack || !errors.Is(r.Err, def.ErrNotCommitter) || !errors.Is(r.Err, def.ErrVerdict) || r.Report.Pass || w.l.Committed().Digest != (launch.Digest{1}) {
		t.Errorf("the running operation = %+v, %v", r, err)
	}
	r, err = w.svc.Await(t.Context(), second)
	if err != nil || r.Status != def.Rejected || r.Stage != def.StageCompose || !errors.Is(r.Err, def.ErrNotCommitter) {
		t.Errorf("the queued operation = %+v, %v", r, err)
	}
}

// A process whose session of the lock has died commits nothing from then on, though its lease
// has not found it out.
func TestNoCommitOnADeadSession(t *testing.T) {
	synctest.Test(t, noCommitOnADeadSession)
}

func noCommitOnADeadSession(t *testing.T) {
	w := newCommitter(t, &store{}, "platformSql")
	w.told("at the start", held)
	calls := 0
	if err := judgeOf(t, w.world, func(context.Context, launch.Plan) ([]composition.RowReport, error) {
		if calls++; calls == 1 {
			w.st.steal() // while the first generation is judged
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := w.submit("one"); r.Status != def.RolledBack || !errors.Is(r.Err, def.ErrNotCommitter) || w.l.Committed().Digest != (launch.Digest{1}) {
		t.Errorf("a generation during which the lock was lost: %+v", r)
	}
	w.st.take(false)
	w.told("with the lock free", held)
	w.st.steal()
	if r := w.submit("two"); r.Status != def.Rejected || !errors.Is(r.Err, def.ErrNotCommitter) {
		t.Errorf("a generation after the lock was lost: %+v", r)
	}
}

// A provider that restarts in place takes the lock away, and it is taken again.
func TestLockFollowsItsProvider(t *testing.T) { synctest.Test(t, lockFollowsItsProvider) }

func lockFollowsItsProvider(t *testing.T) {
	w := newCommitter(t, &store{}, "platformSql")
	w.told("at the start", held)
	if err := w.platform.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.told("without the provider", func(s def.CommitterState) bool { return !s.Held && strings.Contains(s.Reason, "has left") })
	active(t, w.root.Plugin(provides[sql.Platform]("aiops/platformSql", sql.PlatformKey, w.st), nil))
	w.told("with the provider again", held)
}

// An append that fails undoes no commit. The record is kept, across a restart of the row as
// well, the event says that the chain misses it, and the records land in their order.
func TestFailedAppendIsTriedAgainAndHoldsReadiness(t *testing.T) {
	synctest.Test(t, failedAppendIsTriedAgainAndHoldsReadiness)
}

func failedAppendIsTriedAgainAndHoldsReadiness(t *testing.T) {
	st := &store{broken: errors.New("the chain is away")}
	w := newCommitter(t, st, "platformSql", "audit")
	w.told("at the start", held)
	if r := w.submit("one"); r.Status != def.Passed || r.Err != nil || w.l.Committed().Digest != (launch.Digest{2}) {
		t.Fatalf("result = %+v", r)
	}
	misses := func(s def.CommitterState) bool {
		return s.Held && strings.Contains(s.Reason, "misses a verdict")
	}
	w.told("after the append failed", misses)
	w.next.Digest = launch.Digest{3}
	if r := w.submit("two"); r.Status != def.Passed {
		t.Fatalf("result = %+v", r)
	}
	if err := w.fiber.Update(t.Context(), map[string]any{"queue": int64(4), "history": int64(9)}); err != nil {
		t.Fatal(err)
	}
	active(t, w.fiber)
	w.told("after a restart of the row", misses)
	st.set(nil)
	w.told("once the appends pass", held)
	got := st.records()
	if len(got) != 2 || got[0].Object != "1" || got[1].Object != "2" || got[0].Detail["verdict"] != "pass" {
		t.Errorf("the chain holds %+v", got)
	}
}

// without is the composition with the rows of ids alone.
func (w *cworld) without(digest byte, ids ...string) launch.Composition {
	c := launch.Composition{Digest: launch.Digest{digest}}
	for _, r := range w.next.Rows {
		if slices.Contains(ids, r.ID) {
			c.Rows = append(c.Rows, r)
		}
	}
	return c
}

// The generation that takes the audit row away is in the chain that it ends.
func TestTheGenerationThatEndsTheChainIsInIt(t *testing.T) {
	synctest.Test(t, theGenerationThatEndsTheChainIsInIt)
}

func theGenerationThatEndsTheChainIsInIt(t *testing.T) {
	w := newCommitter(t, &store{}, "platformSql", "audit")
	w.told("at the start", held)
	w.next = w.without(2, "platformSql")
	if r := w.submit("test"); r.Status != def.Passed || r.Err != nil {
		t.Fatalf("result = %+v", r)
	}
	got := w.st.records()
	if len(got) != 1 || got[0].Action != "composition.applying" || got[0].Object != "1" || !strings.HasPrefix(got[0].Detail["digest"], "sha256:02") || got[0].Detail["verdict"] != "" {
		t.Errorf("the chain holds %+v", got)
	}
	w.told("without a chain", held)
}

// To take the row of a broken chain away is its repair: nothing waits for the records that
// have no chain any more, and the log names each generation that it misses.
func TestABrokenChainThatLeavesHoldsNothingBack(t *testing.T) {
	synctest.Test(t, aBrokenChainThatLeavesHoldsNothingBack)
}

func aBrokenChainThatLeavesHoldsNothingBack(t *testing.T) {
	w := newCommitter(t, &store{broken: errors.New("the chain is away")}, "platformSql", "audit")
	w.told("at the start", held)
	if r := w.submit("one"); r.Status != def.Passed {
		t.Fatalf("result = %+v", r)
	}
	w.told("after the append failed", func(s def.CommitterState) bool { return strings.Contains(s.Reason, "misses a verdict") })
	w.next = w.without(3, "platformSql")
	if r := w.submit("two"); r.Status != def.Passed {
		t.Fatalf("result = %+v", r)
	}
	if err := w.chain.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.told("without the chain", held)
}

// A generation that is applied, and whose activation ends before its verdict, runs and is the
// committed one: the chain says so.
func TestAnAbandonedGenerationIsInTheChain(t *testing.T) {
	synctest.Test(t, anAbandonedGenerationIsInTheChain)
}

func anAbandonedGenerationIsInTheChain(t *testing.T) {
	w := newCommitter(t, &store{}, "platformSql", "audit")
	w.told("at the start", held)
	w.next.Rows = append(slices.Clone(w.next.Rows), row("born", "aiops/p", nil))
	judging := make(chan struct{})
	if err := judgeOf(t, w.world, func(ctx context.Context, _ launch.Plan) ([]composition.RowReport, error) {
		close(judging)
		<-ctx.Done()
		return nil, ctx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Submit(t.Context(), def.Op{}); err != nil {
		t.Fatal(err)
	}
	<-judging
	if err := w.fiber.Update(t.Context(), map[string]any{"queue": int64(4), "history": int64(9)}); err != nil {
		t.Fatal(err)
	}
	active(t, w.fiber)
	w.told("after a restart of the row", held)
	for end := time.Now().Add(20 * time.Second); len(w.st.records()) == 0 && time.Now().Before(end); time.Sleep(time.Millisecond) {
	}
	if got := w.st.records(); len(got) != 1 || got[0].Object != "1" || got[0].Detail["verdict"] != "abandoned" || w.l.Committed().Digest != (launch.Digest{2}) {
		t.Errorf("the chain holds %+v and the committed composition is %x", got, w.l.Committed().Digest)
	}
}

// Without an audit row nobody misses a record: none is kept and the process stays ready.
func TestNoRecordWithoutAnAuditRow(t *testing.T) { synctest.Test(t, noRecordWithoutAnAuditRow) }

func noRecordWithoutAnAuditRow(t *testing.T) {
	for _, ids := range [][]string{{"platformSql"}, {"audit"}} {
		w := newCommitter(t, &store{}, ids...)
		start := time.Now()
		if ids[0] == "platformSql" {
			w.told("at the start", held)
		}
		if r := w.submit("test"); r.Status != def.Passed || r.Err != nil {
			t.Fatalf("%v: result = %+v", ids, r)
		}
		if took := time.Since(start); took > 4*time.Second {
			t.Errorf("%v: the operation waited %s for a record that nobody keeps", ids, took)
		}
		w.told("after the operation", func(s def.CommitterState) bool { return !strings.Contains(s.Reason, "misses") })
	}
}

// The record names each failed row and each signer, holds nothing that the chain refuses,
// and says where the list of many rows ends.
func TestRecordOfManyFailedRowsFitsTheChain(t *testing.T) {
	synctest.Test(t, recordOfManyFailedRowsFitsTheChain)
}

func recordOfManyFailedRowsFitsTheChain(t *testing.T) {
	w := newCommitter(t, &store{}, "platformSql", "audit")
	w.told("at the start", held)
	w.l.Signers = map[string]string{"acme/b": "", "acme/a": "sha256:k"}
	calls := 0
	if err := judgeOf(t, w.world, func(context.Context, launch.Plan) ([]composition.RowReport, error) {
		if calls++; calls > 1 {
			return nil, nil
		}
		rows := []composition.RowReport{{ID: "\x00\xff", Outcome: "fail"}}
		for range 3000 {
			rows = append(rows, composition.RowReport{ID: "@" + strings.Repeat("a", 60) + "/notes", Outcome: "fail"})
		}
		return rows, nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := w.submit("test"); r.Status != def.RolledBack {
		t.Fatalf("result = %+v", r)
	}
	got := w.st.records()
	if len(got) != 2 {
		t.Fatalf("the chain holds %+v", got)
	}
	for _, r := range got {
		if err := r.Check(); err != nil {
			t.Error(err)
		}
	}
	if d := got[0].Detail; !strings.HasPrefix(d["failed"], "\uFFFD\uFFFD,@aaa") || !strings.HasSuffix(d["failed"], " more") || d["signers"] != "acme/a=sha256:k,acme/b=unknown" {
		t.Errorf("detail = %.80q ... %q", d["failed"], d["signers"])
	}
}

// judgeOf registers fn for a row of its own.
func judgeOf(t *testing.T, w *world, fn def.JudgeFunc) (err error) {
	t.Helper()
	active(t, w.root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops/trees", Inject: []kernel.Dep{kernel.Need(def.Key)},
		Apply: func(c *kernel.Context, _ any) error { err = def.Key.Of(c).Judge(c, "trees", fn); return nil }}), nil))
	return err
}

// A judge that panics, or whose row leaves while it runs, gives no answer: the generation
// fails and the queue goes on.
func TestJudgeThatGivesNoAnswerFailsTheVerdict(t *testing.T) {
	t.Run("a panic", func(t *testing.T) {
		w := newWorld(t, 4, 8)
		w.seed(row("keep", "aiops/p", nil))
		w.next = launch.Composition{Digest: launch.Digest{2}, Rows: []launch.Row{row("keep", "aiops/p", nil)}}
		if err := judgeOf(t, w, func(context.Context, launch.Plan) ([]composition.RowReport, error) { panic("no tree") }); err != nil {
			t.Fatal(err)
		}
		if r := w.submit("test"); r.Report.Pass || outcome(r.Report, "trees").Outcome != "fail" {
			t.Errorf("result = %+v", r)
		}
	})
	t.Run("its row leaves", func(t *testing.T) {
		w := newWorld(t, 4, 8)
		w.seed(row("keep", "aiops/p", nil))
		w.next = launch.Composition{Digest: launch.Digest{2}, Rows: []launch.Row{row("keep", "aiops/p", nil)}}
		running := make(chan struct{})
		f := w.root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops/trees", Inject: []kernel.Dep{kernel.Need(def.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				return def.Key.Of(c).Judge(c, "trees", func(ctx context.Context, _ launch.Plan) ([]composition.RowReport, error) {
					close(running)
					<-ctx.Done()
					return nil, ctx.Err()
				})
			}}), nil)
		active(t, f)
		id, err := w.svc.Submit(t.Context(), def.Op{})
		if err != nil {
			t.Fatal(err)
		}
		<-running
		if err := f.Dispose(t.Context()); err != nil {
			t.Fatal(err)
		}
		// The judge has left with its row, so the rollback asks nobody.
		if r, err := w.svc.Await(t.Context(), id); err != nil || r.Status != def.RolledBack || outcome(r.Report, "trees").Outcome != "fail" {
			t.Errorf("result = %+v, %v", r, err)
		}
	})
}

// leaver mounts a row whose judge is fn, and which stays UNLOADING until held is closed.
func leaver(t *testing.T, w *world, held <-chan struct{}, fn def.JudgeFunc) *kernel.Fiber {
	t.Helper()
	f := w.root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops/trees", Inject: []kernel.Dep{kernel.Need(def.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			c.Go("held", func(context.Context) error { <-held; return nil })
			return def.Key.Of(c).Judge(c, "trees", fn)
		}}), nil)
	active(t, f)
	return f
}

// A judge takes part in a verdict for as long as its row lives: one whose row is on its way
// out, and still registered, is asked nothing, and one whose row leaves while a rollback asks
// it takes nothing from what is restored. The rows of the composition say whether it is missed.
func TestAJudgeWhoseRowIsLeavingIsNotMissed(t *testing.T) {
	keep := []launch.Row{row("keep", "aiops/p", nil)}
	ready := func(t *testing.T) (*world, chan struct{}) {
		w, held := newWorld(t, 4, 8), make(chan struct{})
		t.Cleanup(func() { close(held) }) // before the root of w closes
		w.seed(keep...)
		w.next = launch.Composition{Digest: launch.Digest{2}, Rows: keep}
		return w, held
	}
	t.Run("before the verdict", func(t *testing.T) {
		w, held := ready(t)
		f := leaver(t, w, held, func(context.Context, launch.Plan) ([]composition.RowReport, error) { return nil, nil })
		if err := f.Dispose(t.Context()); err != nil {
			t.Fatal(err)
		}
		if r := w.submit("test"); r.Status != def.Passed {
			t.Errorf("result = %+v", r)
		}
	})
	// left disposes the row while its call number at runs. The calls before that one fail.
	left := func(t *testing.T, at int) def.Result {
		w, held := ready(t)
		running, calls := make(chan struct{}), 0
		f := leaver(t, w, held, func(ctx context.Context, _ launch.Plan) ([]composition.RowReport, error) {
			if calls++; calls < at {
				return nil, errors.New("no tree")
			}
			close(running)
			<-ctx.Done()
			return nil, ctx.Err()
		})
		id, err := w.svc.Submit(t.Context(), def.Op{})
		if err != nil {
			t.Fatal(err)
		}
		<-running
		if err := f.Dispose(t.Context()); err != nil {
			t.Fatal(err)
		}
		r, err := w.svc.Await(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for at, name := range map[int]string{1: "between the verdict and the rollback", 2: "during the rollback"} {
		t.Run(name, func(t *testing.T) {
			if r := left(t, at); r.Status != def.RolledBack || outcome(r.Report, "trees").Outcome != "fail" || outcome(r.Rollback.Report, "keep").Outcome != "pass" {
				t.Errorf("result = %+v, rollback %+v", r, r.Rollback)
			}
		})
	}
}

// What the way back needs is still missed: the row of the judge itself, where it ran before
// and does not again, and the answer of a judge that panics, though its row leaves with it.
func TestARollbackThatMissesItsJudgeFails(t *testing.T) {
	t.Run("the row is not back", func(t *testing.T) {
		w, held := newWorld(t, 4, 8), make(chan struct{})
		t.Cleanup(func() { close(held) })
		rows := []launch.Row{row("keep", "aiops/p", nil), row("trees", "aiops/trees", nil)}
		w.seed(rows...)
		w.next = launch.Composition{Digest: launch.Digest{2}, Rows: rows}
		var f *kernel.Fiber
		f = leaver(t, w, held, func(ctx context.Context, _ launch.Plan) ([]composition.RowReport, error) {
			err := f.Dispose(t.Context())
			w.ld.SetState("trees", kernel.Pending)
			<-ctx.Done()
			return nil, errors.Join(err, ctx.Err())
		})
		if r := w.submit("test"); r.Status != def.RollbackFailed || !errors.Is(r.Err, def.ErrStateUnknown) || outcome(r.Rollback.Report, "trees").State != kernel.Pending {
			t.Errorf("result = %+v, rollback %+v", r, r.Rollback)
		}
	})
	t.Run("a panic", func(t *testing.T) {
		w, calls := newWorld(t, 4, 8), 0
		w.seed(row("keep", "aiops/p", nil))
		w.next = launch.Composition{Digest: launch.Digest{2}, Rows: []launch.Row{row("keep", "aiops/p", nil)}}
		if err := judgeOf(t, w, func(context.Context, launch.Plan) ([]composition.RowReport, error) {
			if calls++; calls == 1 {
				return nil, errors.New("no tree")
			}
			panic("no tree")
		}); err != nil {
			t.Fatal(err)
		}
		if r := w.submit("test"); r.Status != def.RollbackFailed || outcome(r.Rollback.Report, "trees").Outcome != "fail" {
			t.Errorf("result = %+v, rollback %+v", r, r.Rollback)
		}
	})
}
