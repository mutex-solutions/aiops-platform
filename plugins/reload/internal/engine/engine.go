// SPDX-License-Identifier: Apache-2.0

// Package engine is the queue and the pipeline of the reload row: one queue, one
// goroutine, and for each submission compose, admit, plan, apply in one loader batch,
// settle and judge, then publish composition/applied (03-c3-kernel.md:65, :374-382;
// plugin-system-2026-11.md §9).
//
// On one process it is the committer (ADR-065 decision 9): under the commit lock a passed
// verdict is committed to the launcher with Profile.Commit, and a failed one is rolled back
// at once with one inverse plan through the loader (ADR-059 decision 12).
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Deps is what the pipeline reads and calls.
type Deps struct {
	Profile launch.ProfileContext
	Catalog launch.Catalog
	Loader  loader.Loader
	// Publish emits composition/applied.
	Publish func(ctx context.Context, a composition.Applied) error
	// Progress emits reload/operation.
	Progress func(ctx context.Context, r def.Result) error
	// Self is the plugin id of the row that runs the engine (see split).
	Self string
	// Go starts a tracked goroutine of the row (kernel.Context.Go). It returns the
	// kernel's refusal, instead of panicking, when the row is unloading.
	Go func(label string, run func(context.Context) error) error
	// Refuse is why no submission is accepted now, nil when one is.
	Refuse func() error
	// Hold waits a while until this process may commit c, and says why it may not.
	Hold func(ctx context.Context, c launch.Composition) error
	// Record writes a verdict to the audit chain.
	Record func(ctx context.Context, v Verdict)
	// Loss writes the losses that the operator of v accepts, and returns once they are on the
	// audit chain, or why they are not: nothing is lost then (ADR-066 decision 17).
	Loss func(ctx context.Context, v Verdict) error
	// Act writes what a person did beside the queue.
	Act func(ctx context.Context, r audit.Record) error
}

// Verdict is what the audit chain keeps of one judged generation, or of one restore.
type Verdict struct {
	Composition launch.Composition // that was judged, or restored
	Generation  uint64             // its number, 0 for a restore that failed
	Restores    uint64             // of a restore, the number of the generation that failed
	Report      composition.Report
	// Applying says that the composition is about to be applied and is not judged yet, and
	// Abandoned that it runs and never was.
	Applying, Abandoned bool
	// Result is that of the operation as it stands. It says who asked for what, and is the zero
	// value for a restore, which reload does by itself. Refused says that it ends with it, and
	// that nothing was applied.
	Result  def.Result
	Refused bool
}

// Track starts a tracked goroutine of c, and returns the kernel's refusal of a row that is
// unloading, which Context.Go panics with.
func Track(c *kernel.Context, label string, run func(context.Context) error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = p.(error)
		}
	}()
	c.Go(label, run)
	return nil
}

// Engine is the queue and its worker. It serves reload.Reload.
type Engine struct {
	Deps
	*Memory
	queueMax, historyMax int

	closed bool
	wake   chan struct{}
	judges map[string]judge // by name, under mu

	// The worker's own: it applied a restart of its own row, so the next activation
	// takes the queue over.
	handover bool
}

// Memory is what the engines of one reload row keep across its activations: the last
// operation id, the waiting operations, the number of the last generation, the results
// of the final operations and whether the state of the tree is known. A restart of the
// row (a generation that changes its config) then numbers no operation or generation
// again from 1, keeps the result of the operation that restarted it and runs what
// waited behind it.
type Memory struct {
	mu       sync.Mutex
	last     def.ID
	jobs     map[def.ID]*job
	finished []def.ID // ids of final jobs, oldest first, for the bound on history
	queue    []*job
	unknown  bool // after RollbackFailed, or an abandon after the apply: every later operation is refused (ADR-059)

	// The worker's own. Only one worker runs at a time: an activation starts once the
	// last one has unloaded.
	generation uint64      // the number of the last generation applied or restored
	announce   *def.Result // a final result that left the state unknown and whose event was not emitted
}

// NewMemory returns a memory with no operation.
func NewMemory() *Memory { return &Memory{jobs: map[def.ID]*job{}} }

var _ def.Reload = (*Engine)(nil)

// judge is a function that Judge was given, and the row that gave it.
type judge struct {
	c  *kernel.Context
	fn def.JudgeFunc
}

type job struct {
	res  def.Result
	done chan struct{}
}

// nested marks the context of the worker's own work.
type nested struct{}

// New returns an engine over m whose queue holds at most queueMax waiting operations and
// whose history keeps the results of the last historyMax final ones. The tree runs
// Profile.Committed as it is at each operation.
func New(d Deps, m *Memory, queueMax, historyMax int) *Engine {
	return &Engine{Deps: d, Memory: m, queueMax: queueMax, historyMax: historyMax, wake: make(chan struct{}, 1), judges: map[string]judge{}}
}

// Submit queues op. It takes a lock for a few instructions and never waits for the
// worker, so it is safe in a leased call: the apply waits for a fiber's lease, and a
// Submit that waited for the apply would wait for itself.
func (e *Engine) Submit(ctx context.Context, op def.Op) (def.ID, error) {
	if ctx.Value(nested{}) != nil {
		return 0, def.ErrNested
	}
	refused := e.Refuse()
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case e.closed:
		return 0, def.ErrClosed
	case e.unknown:
		return 0, def.ErrStateUnknown
	case refused != nil:
		return 0, refused
	case len(e.queue) >= e.queueMax:
		return 0, def.ErrQueueFull
	}
	e.last++
	j := &job{res: def.Result{ID: e.last, Op: op, Status: def.Queued}, done: make(chan struct{})}
	e.queue = append(e.queue, j)
	e.jobs[j.res.ID] = j
	select {
	case e.wake <- struct{}{}:
	default:
	}
	return j.res.ID, nil
}

// Result returns the result of id as it stands.
func (e *Engine) Result(id def.ID) (def.Result, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	j, ok := e.jobs[id]
	if !ok {
		return def.Result{}, false
	}
	return j.res, true
}

// Await waits until id is final.
func (e *Engine) Await(ctx context.Context, id def.ID) (def.Result, error) {
	e.mu.Lock()
	j, ok := e.jobs[id]
	e.mu.Unlock()
	if !ok {
		return def.Result{}, def.ErrUnknown
	}
	select {
	case <-j.done:
		e.mu.Lock() // the job holds its result even after the history evicted its id
		defer e.mu.Unlock()
		return j.res, nil
	case <-ctx.Done():
		return def.Result{}, ctx.Err()
	}
}

// Drained returns what the running provider of each durable-class key says. It runs beside
// the queue and changes nothing.
func (e *Engine) Drained(ctx context.Context) ([]launch.DrainedAnswer, error) {
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return nil, def.ErrClosed
	}
	return e.Profile.Drained(ctx), nil
}

// Audit has r, of a person, written to the audit chain.
func (e *Engine) Audit(ctx context.Context, r audit.Record) error {
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return def.ErrClosed
	}
	return e.Act(ctx, r)
}

// Judge has fn take part in every verdict until c unloads.
func (e *Engine) Judge(c *kernel.Context, name string, fn def.JudgeFunc) error {
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	switch {
	case closed:
		return def.ErrClosed
	case name == "" || fn == nil:
		return errors.New("reload: a judge needs a name and a function")
	}
	return c.Effect("reload judge "+name, func() (kernel.Disposer, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if _, taken := e.judges[name]; taken {
			return nil, fmt.Errorf("reload: the name %q of a judge is taken", name)
		}
		e.judges[name] = judge{c, fn}
		return func(context.Context) error {
			e.mu.Lock()
			defer e.mu.Unlock()
			delete(e.judges, name)
			return nil
		}, nil
	})
}

// ask has every judge follow plan, one after the other in the order of their names, and
// returns the rows that they report. Each runs on a tracked goroutine of its own row, so
// that row does not leave under it and a panic is that row's failure. A judge that gives no
// answer, an outcome that no verdict has or an error counts as a failed row.
//
// A judge whose row was leaving before it was asked, or leaves while a rollback asks it, has
// no part in the verdict: ask adds it to left and returns false with what was said before it, for
// the caller to settle the rows and to ask again, which passes over those of left. It stays
// registered until its row has unloaded, and nothing waits for that where the generation takes the
// row away.
func (e *Engine) ask(ctx context.Context, plan launch.Plan, restore bool, left map[*kernel.Context]bool) ([]composition.RowReport, bool) {
	e.mu.Lock()
	judges := maps.Clone(e.judges)
	e.mu.Unlock()
	var out []composition.RowReport
	for _, name := range slices.Sorted(maps.Keys(judges)) {
		j, done := judges[name], make(chan struct{})
		if left[j.c] {
			continue
		}
		panicked := false
		var rows []composition.RowReport
		err := errors.New("the judge gave no answer")
		jctx, cancel := context.WithCancel(ctx)
		if gone := Track(j.c, "reload judge", func(context.Context) error {
			defer func() {
				p := recover()
				panicked = p != nil
				close(done)
				if p != nil {
					panic(p)
				}
			}()
			rows, err = j.fn(jctx, plan)
			return nil
		}); gone != nil {
			err = gone
			left[j.c] = errors.Is(gone, kernel.ErrInactive)
		} else {
			select {
			case <-done:
			case <-j.c.Std().Done():
				cancel()
				<-done
			}
			if panicked { // its row fails: what is read of it from here on is after that
				select {
				case <-j.c.Std().Done():
				case <-ctx.Done():
				}
			} else if restore && j.c.Std().Err() != nil {
				left[j.c] = true
			}
		}
		cancel()
		if left[j.c] {
			return out, false
		}
		if err != nil {
			rows = append(rows, composition.RowReport{ID: name, Outcome: "fail", Detail: err.Error()})
		}
		for _, r := range rows {
			if r.Outcome != "pass" && r.Outcome != "warning" {
				r.Outcome = "fail"
			}
			out = append(out, r)
		}
	}
	return out, true
}

// Run is the one goroutine. It returns when ctx ends, which is when the reload fiber
// unloads. A queued operation is then abandoned, not applied: applying a generation
// while the process is disposing the plugin that applies it would leave the tree
// half way with no one to judge it (ADR-059 decision 48). Once the
// worker has applied a restart of its own row, it takes no more operations and leaves
// them queued for the next activation. Run first emits the final event of an operation
// that left the state unknown when the activation that ran it could not.
func (e *Engine) Run(ctx context.Context) error {
	wctx := context.WithValue(ctx, nested{}, struct{}{})
	if a := e.announce; a != nil && e.Progress(wctx, *a) == nil {
		e.announce = nil
	}
	for {
		if ctx.Err() != nil || e.handover {
			e.close()
			return nil
		}
		j := e.pop()
		if j == nil {
			select {
			case <-ctx.Done():
			case <-e.wake:
			}
			continue
		}
		e.finish(j, e.process(wctx, j.res))
	}
}

// pop takes the oldest waiting job and marks it Running.
func (e *Engine) pop() *job {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.queue) == 0 {
		return nil
	}
	j := e.queue[0]
	e.queue = e.queue[1:]
	j.res.Status = def.Running
	return j
}

// close refuses every later Submit to this engine and abandons what is queued, unless
// the next activation takes it over.
func (e *Engine) close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	if e.handover {
		return
	}
	for _, j := range e.queue {
		j.res.Status, j.res.Err = def.Abandoned, def.ErrAbandoned
		e.final(j)
	}
	e.queue = nil
}

func (e *Engine) finish(j *job, r def.Result) {
	e.mu.Lock()
	defer e.mu.Unlock()
	j.res = r
	e.final(j)
}

// final records a finished job: it wakes the waiters and keeps the id in the history,
// of which only the newest historyMax are kept. e.mu is held.
func (e *Engine) final(j *job) {
	close(j.done)
	e.finished = append(e.finished, j.res.ID)
	for len(e.finished) > e.historyMax {
		delete(e.jobs, e.finished[0])
		e.finished = e.finished[1:]
	}
}

// process runs the stages of one operation. It touches no field of the engine that a
// Submit reads but unknown, under the lock. An operation that gets as far as applying
// emits reload/operation as it begins to apply and again with its final result, after
// any rollback was judged and committed: in between, restart-policy holds its give-ups
// and the retries of the plan's rows. Once the state of the tree is unknown, every
// operation is rejected before it composes.
func (e *Engine) process(ctx context.Context, r def.Result) (final def.Result) {
	applying := false
	defer func() {
		if applying && e.progress(ctx, &final) != nil && errors.Is(final.Err, def.ErrStateUnknown) {
			a := final // the activation is unloading: the next one emits it
			e.announce = &a
		}
	}()
	var tree *launch.Composition // set once the loader's entries hold the candidate
	stop := func(stage def.Stage, err error) def.Result {
		r.Stage, r.Err, r.Status = stage, err, def.Rejected
		if tree != nil { // applied and never judged
			e.commit(&r, *tree) // readiness follows the real tree
			e.lose(&r)
			e.Record(ctx, Verdict{Composition: *tree, Generation: r.Generation, Report: r.Report, Abandoned: true, Result: r})
		} else if r.Op.Actor != "" && !errors.Is(err, def.ErrNotCommitter) { // whose chain another process writes
			e.Record(ctx, Verdict{Result: r, Refused: true})
		}
		if tree != nil || ctx.Err() != nil {
			r.Status, r.Err = def.Abandoned, errors.Join(def.ErrAbandoned, r.Err)
		}
		return r
	}
	e.mu.Lock()
	unknown := e.unknown
	e.mu.Unlock()
	if unknown {
		return stop(def.StageCompose, def.ErrStateUnknown)
	}
	prev := e.Profile.Committed()
	r.Previous = prev
	if err := e.Hold(ctx, prev); err != nil {
		return stop(def.StageCompose, err)
	}
	cand, err := e.Profile.Compose(ctx)
	if err != nil {
		return stop(def.StageCompose, err)
	}
	r.Digest, cand.AcceptLoss = cand.Digest, r.Op.AcceptLoss
	r.Admission, err = e.Profile.Admit(ctx, cand)
	if len(r.Admission.Denied) > 0 {
		// At boot a denied optional row is detached as disabled; a live generation is
		// rejected as a whole (ADR-059 decision 15). A denied required row is listed
		// with Admit's error.
		err = errors.Join(denied(r.Admission), err)
	}
	if err != nil {
		return stop(def.StageAdmit, err)
	}
	r.Plan, err = e.Profile.Plan(ctx, prev, cand)
	if err == nil {
		err = e.selfEnds(r.Plan, prev, cand)
	}
	if err != nil {
		return stop(def.StagePlan, err)
	}
	// Drained() of each provider that the generation takes away, with that provider
	// ACTIVE: a refusal here has changed nothing (ADR-064 decision 30).
	endSwap, err := e.Profile.BeginSwap(ctx, prev, cand)
	if err != nil {
		return stop(def.StageApply, err)
	}
	if len(r.Admission.Losses) > 0 {
		if err := e.Loss(ctx, Verdict{Composition: cand, Generation: e.generation + 1, Result: r}); err != nil {
			_ = endSwap(false)
			return stop(def.StageApply, fmt.Errorf("%w: a loss is accepted once it is audited, and it is not: %w", def.ErrNotDrained, err))
		}
	}
	// With every provider still ACTIVE: a chain that this generation ends holds no later record.
	e.Record(ctx, Verdict{Composition: cand, Generation: e.generation + 1, Applying: true, Result: r})
	before, led := e.activeBefore(prev), e.leading(r.Plan, cand)
	ops, last := e.split(operations(r.Plan, prev, cand), prev)
	last = e.unapplied(last, cand)
	r.Stage, applying = def.StageApply, true
	e.progress(ctx, &r)
	var partial error
	if len(ops) > 0 {
		// The loader refuses a plan whole and with no effect. An error that comes with
		// results is one after its first batch committed (loader.Loader.Apply): the tree
		// is the candidate's entries, and the judge sees the rows left with no fiber.
		if r.Applied, partial = e.Loader.Apply(ctx, ops); len(r.Applied) == 0 && partial != nil {
			_ = endSwap(false)
			return stop(def.StageApply, partial)
		}
		tree = &cand
	}
	undrained := endSwap(tree != nil)
	e.generation++
	r.Generation, r.Stage, r.Err = e.generation, def.StageSettle, partial
	if undrained != nil {
		// A write landed after the check and is still in the store of the provider that
		// is gone: the running generation is restored at once. The candidate is neither
		// settled nor judged, as its consumers write to the new store meanwhile.
		r.Err = errors.Join(undrained, partial)
		r.Report = composition.Report{Rows: []composition.RowReport{{ID: "durable swap", Outcome: "fail",
			Detail: "a provider that the generation takes away was not drained when it was disposed"}}}
		e.publish(ctx, &r, Verdict{Composition: cand, Generation: r.Generation, Report: r.Report})
		return e.rollback(ctx, r, cand, prev, before, false)
	}
	r.Report, err = e.judge(ctx, cand, r.Plan, r.Applied, before, false, led)
	if err != nil {
		return stop(def.StageSettle, errors.Join(partial, err))
	}
	if r.Report.Pass {
		// The generation may have restarted the provider of the lock. Without the lock
		// another process may commit, so this one does not.
		if err := e.Hold(ctx, cand); err != nil {
			r.Err = errors.Join(r.Err, err)
			r.Report.Pass = false
			r.Report.Rows = append(r.Report.Rows, composition.RowReport{ID: "commit lock", Outcome: "fail", Detail: err.Error()})
		}
	}
	r.Stage = def.StagePublish
	if !r.Report.Pass {
		// The failed generation is published as failed, then rolled back; what it
		// restored is published after it. The committed composition stays the previous
		// one until the rollback says what the tree runs.
		r.Err = errors.Join(def.ErrVerdict, r.Err)
		e.publish(ctx, &r, Verdict{Composition: cand, Generation: r.Generation, Report: r.Report})
		return e.rollback(ctx, r, cand, prev, before, true)
	}
	// Committed before it is published: a listener of composition/applied, readiness
	// among them, reads the required set of this generation.
	r.Status = def.Passed
	e.commit(&r, cand)
	e.publish(ctx, &r, Verdict{Composition: cand, Generation: r.Generation, Report: r.Report})
	if len(last) > 0 {
		// The generation is judged: the operation is final for reload/operation now, as
		// the change of the reload row may end the activation that would emit it.
		applying = false
		e.progress(ctx, &r)
		res, err := e.Loader.Apply(ctx, last)
		r.Applied = append(r.Applied, res...)
		if err != nil {
			// A refusal (Admit decoded the config and selfEnds refused a new reference, so a
			// veto of internal/commit) leaves the row its instance and the generation passed
			// and committed: the next generation that passes applies the change (unapplied).
			r.Err = errors.Join(r.Err, fmt.Errorf("apply the reload row: %w", err))
		}
		// The restart of the row ends this activation; the next one runs what waits.
		// ponytail: a restart that a listener of internal/update vetoes leaves the queue
		// to the row's next activation; no S1 row listens there.
		e.handover = slices.ContainsFunc(res, func(x loader.Result) bool { return x.Outcome == loader.Restarted })
	}
	return r
}

// lose marks the state of the tree unknown (ADR-059): the operation of r applied a
// generation that it could neither judge nor roll back. Every later operation is
// refused, so none plans from a composition the loader may not hold.
func (e *Engine) lose(r *def.Result) {
	e.mu.Lock()
	e.unknown = true
	e.mu.Unlock()
	r.Err = errors.Join(r.Err, def.ErrStateUnknown)
}

// errSelf is why a generation that would end the activation applying it is rejected.
var errSelf = errors.New("reload: the generation ends the activation that applies it; restart the process to apply it")

// errSelfRef is why a change of the reload row's config that holds a reference is rejected.
var errSelfRef = errors.New("reload: the reload row's new config holds a reference, which cannot be resolved before the rest of the generation is committed; restart the process to apply it")

// selfEnds refuses, before anything is applied, a plan that would end the activation
// that applies it half way. split defers the reload row's own config change to the end,
// where it restarts the row in one loader batch; but a replacement of the row (its
// plugin, inject, isolate or intercept changes) is a dispose and then a mount once the
// old fiber is DISPOSED, which the disposed activation cannot wait for, and a restart
// of the row through its group or a provider of a key its row injects (rows of the
// plan's restart closure) cancels the apply of the rest. It also refuses a change of
// the row's config to one that holds a reference: the deferred change is applied after
// the generation was committed and published, too late to reject it when the kernel
// does not resolve it (08 §1.6). A change of anything else leaves a reference in the
// unchanged config as it is, with nothing to resolve.
func (e *Engine) selfEnds(p launch.Plan, prev, cand launch.Composition) error {
	next := map[string]launch.Row{}
	for _, r := range cand.Rows {
		next[r.ID] = r
	}
	changed := map[string]bool{}
	for _, pe := range p.Entries {
		changed[pe.ID] = pe.Action != launch.ActionUnchanged
	}
	for _, o := range prev.Rows {
		n, ok := next[o.ID]
		switch {
		case o.Plugin != e.Self:
		case ok && replaced(spec(o), spec(n)):
			return fmt.Errorf("%w: row %q is replaced, as its plugin, inject, isolate or intercept changes", errSelf, o.ID)
		case slices.Contains(p.Closure, o.ID) && (!changed[o.ID] || e.gatedOn(n, p.Closure, next)):
			return fmt.Errorf("%w: row %q restarts through its group or a provider it needs", errSelf, o.ID)
		case changed[o.ID] && loader.HoldsRef(n.Config) && !reflect.DeepEqual(n.Config, o.Config):
			return fmt.Errorf("%w: row %q", errSelfRef, o.ID)
		}
	}
	return nil
}

// gatedOn reports whether a row of the closure other than r is a group above r or
// provides a key that r's row injects: r restarts through it (the closure holds every
// row that restarts, its dependants included).
func (e *Engine) gatedOn(r launch.Row, closure []string, rows map[string]launch.Row) bool {
	for _, id := range closure {
		en, _ := e.Catalog.Lookup(rows[id].Plugin)
		if id != r.ID && slices.ContainsFunc(en.Provides, func(k string) bool { return slices.Contains(r.Inject, k) }) {
			return true
		}
	}
	for g, ok := rows[r.Parent]; ok; g, ok = rows[g.Parent] {
		if slices.Contains(closure, g.ID) {
			return true
		}
	}
	return false
}

func sameSet(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// split takes out of ops those on a row of from that runs the plugin of the engine.
// Applied with the others, such an operation restarts or disposes the fiber whose
// goroutine applies the plan, and the plan's context ends with it half way: before the
// loader's second batch and before the verdict. They are applied last, once the
// verdict passed and is published; a rollback leaves them out, as they were not
// applied. selfEnds has refused the plans whose change of the row is not one batch.
func (e *Engine) split(ops []loader.Op, from launch.Composition) (rest, self []loader.Op) {
	for _, op := range ops {
		if slices.ContainsFunc(from.Rows, func(r launch.Row) bool { return r.ID == op.Entry.ID && r.Plugin == e.Self }) {
			self = append(self, op)
		} else {
			rest = append(rest, op)
		}
	}
	return rest, self
}

// unapplied adds to last an update of each reload row of cand whose config the loader
// does not hold: a passed generation committed the row's change, which the loader then
// refused, and no plan from the committed composition lists it. It is applied with the
// row's own operations, after the next verdict that passes. (An abandon after the apply
// and a failed rollback commit such a change too, but leave the state unknown, after
// which nothing is planned.)
func (e *Engine) unapplied(last []loader.Op, cand launch.Composition) []loader.Op {
	for _, row := range cand.Rows {
		held, ok := e.Loader.Locate(row.ID)
		if row.Plugin == e.Self && ok && !reflect.DeepEqual(held.Spec.Config, row.Config) &&
			!slices.ContainsFunc(last, func(op loader.Op) bool { return op.Entry.ID == row.ID }) {
			last = append(last, loader.Op{Kind: loader.OpUpdate, Entry: spec(row)})
		}
	}
	return last
}

// rollback restores prev after the verdict on cand failed (ADR-059 decision 12): one
// inverse plan through the loader, which creates the rows that cand removed once
// their previous fibers are DISPOSED (the loader's rule), removes the rows that cand
// created, gives the rows that cand changed their previous config, reverts its
// volatile commits through the commit path and restarts every row that was ACTIVE
// before and failed in the generation (restartFailed). The restored rows are settled and
// judged against the state before cand (judge, restore): every row that was ACTIVE before
// and every required row must be ACTIVE, and a row that was not ACTIVE before is a
// warning, whatever the inverse plan did to it. It is tried once: a failure is reported with both verdicts and is not retried, the committed
// composition is the one the loader's entries hold afterwards, and the state of the
// tree is unknown (lose). What the failed generation wrote to a store stays there, and so
// does the schema that its migrations expanded: the record of the restore says so (ADR-065
// decision 9). The operation is final once the lock is held again, or not for a while: what
// is restored may wait for a database that is away, and the committer goes on trying.
//
// settled says that the rows of cand settled. When they did not, a row of the restart
// closure may still fail against a provider of cand after its state is read, so each one
// that was ACTIVE before is restarted. The rollback takes away the providers that cand
// brought: what their Drained() says stops nothing, and an answer that is not true is
// named in the result, since rows that consumers wrote meanwhile stay in a store that no
// row reaches (ADR-064, note of 2026-12-22).
func (e *Engine) rollback(ctx context.Context, r def.Result, cand, prev launch.Composition, before map[string]bool, settled bool) def.Result {
	rb := &def.Rollback{}
	r.Rollback, r.Stage = rb, def.StageRollback
	tree := cand // what the loader's entries hold
	fail := func(err error) def.Result {
		rb.Err = err
		e.commit(&r, tree)
		if ctx.Err() != nil {
			r.Status, r.Err = def.Abandoned, errors.Join(r.Err, def.ErrAbandoned, err)
		} else {
			r.Status, r.Err = def.RollbackFailed, errors.Join(r.Err, def.ErrRollback, err)
		}
		e.lose(&r)
		e.Record(ctx, Verdict{Composition: tree, Restores: r.Generation, Report: rb.Report})
		return r
	}
	var err error
	if rb.Plan, err = e.Profile.Plan(ctx, cand, prev); err != nil {
		return fail(err)
	}
	unsettled := rb.Plan.Closure
	if settled {
		// But for the row of a judge that panicked or left since: restartFailed reads it.
		if _, err = e.settle(ctx, cand.Rows, make([]reading, len(cand.Rows))); err != nil {
			return fail(err)
		}
		unsettled = nil
	}
	ops, _ := e.split(e.restartFailed(operations(rb.Plan, cand, prev), prev, before, unsettled), prev)
	endSwap, left := e.Profile.BeginSwap(ctx, cand, prev)
	if len(ops) > 0 {
		rb.Applied, err = e.Loader.Apply(ctx, ops)
	}
	if left == nil {
		left = endSwap(len(rb.Applied) > 0)
	}
	if left != nil { // its text alone: it is no cause of the result
		r.Err = errors.Join(r.Err, fmt.Errorf("the rollback may leave rows behind in the store of a provider that it takes away: %v", left))
	}
	if err != nil {
		if len(rb.Applied) > 0 { // applied half way: the entries are the previous ones
			tree = prev
		}
		return fail(err)
	}
	tree = prev
	if rb.Report, err = e.judge(ctx, prev, rb.Plan, rb.Applied, before, true, nil); err != nil {
		return fail(err)
	}
	if !rb.Report.Pass {
		return fail(errNotRestored)
	}
	e.generation++
	rb.Generation, r.Status = e.generation, def.RolledBack
	e.commit(&r, prev)
	if err := e.Hold(ctx, prev); err != nil && !errors.Is(r.Err, def.ErrNotCommitter) {
		r.Err = errors.Join(r.Err, err)
	}
	r.Stage = def.StagePublish
	e.publish(ctx, &r, Verdict{Composition: prev, Generation: rb.Generation, Restores: r.Generation, Report: rb.Report})
	return r
}

// restartFailed adds to the inverse plan ops a restart (loader.OpRestart) of each row of
// prev that was ACTIVE before the generation, is FAILED now and that no operation of ops
// restarts. Such a row failed in the generation: a dependant that a restart of its
// provider restarted (a row of the closure), or a row whose change restarts nothing. The
// kernel keeps it FAILED until something updates it, an update that changes nothing the
// loader sees leaves it so, and restart-policy holds its retry until the operation is
// final, so without the restart the rollback could never pass. A row of unsettled may fail
// yet, so it is restarted in whatever state it is.
func (e *Engine) restartFailed(ops []loader.Op, prev launch.Composition, before map[string]bool, unsettled []string) []loader.Op {
	for _, row := range prev.Rows {
		en, ok := e.Loader.Locate(row.ID)
		if before[row.ID] && ok && (en.State == kernel.Failed || slices.Contains(unsettled, row.ID)) &&
			!slices.ContainsFunc(ops, func(op loader.Op) bool { return op.Entry.ID == row.ID && restarts(op, en.Spec) }) {
			ops = append(ops, loader.Op{Kind: loader.OpRestart, Entry: loader.EntrySpec{ID: row.ID}})
		}
	}
	return ops
}

// restarts reports whether op restarts or replaces the FAILED fiber of the entry that
// holds held, by the loader's rule (loader.Loader.Update): an update does only when it
// changes the plugin, inject, isolate or intercept, or a config path of a row that is not
// a group. One of only what the loader does not see (required, roles that keep it
// mounted, a group's config) leaves the fiber FAILED.
func restarts(op loader.Op, held loader.EntrySpec) bool {
	n := op.Entry
	paths, _ := loader.VolatileOnly(held.Config, n.Config, nil)
	return op.Kind != loader.OpUpdate || replaced(held, n) ||
		len(paths) > 0 && n.Plugin != loader.GroupPlugin && n.Plugin != loader.IncludePlugin
}

// replaced reports whether the loader replaces the fiber of an entry whose spec goes from
// o to n: a fiber's plugin, needs and context are fixed when it is mounted.
func replaced(o, n loader.EntrySpec) bool {
	return n.Plugin != o.Plugin || !sameSet(n.Inject, o.Inject) || !sameSet(n.Isolate, o.Isolate) ||
		!(len(n.Intercept) == 0 && len(o.Intercept) == 0 || reflect.DeepEqual(n.Intercept, o.Intercept))
}

// errNotRestored is why a rollback fails when its loader plan was applied and the
// restored rows are not ACTIVE: its report says which.
var errNotRestored = errors.New("the rows of the previous composition are not ACTIVE again")

// commit tells the launcher what the tree runs, so that Committed and Required follow
// it. A refusal is reported on the result and changes no status.
func (e *Engine) commit(r *def.Result, c launch.Composition) {
	if err := e.Profile.Commit(c); err != nil {
		r.Err = errors.Join(r.Err, fmt.Errorf("commit the composition: %w", err))
	}
}

// publish emits composition/applied for a generation, and writes its verdict to the audit
// chain. A failure of the event is reported on the result and changes no status.
func (e *Engine) publish(ctx context.Context, r *def.Result, v Verdict) {
	if v.Restores == 0 {
		v.Result = *r
	}
	if err := e.Publish(ctx, composition.Applied{Digest: composition.Digest(v.Composition.Digest), Generation: v.Generation, Report: v.Report}); err != nil {
		r.Err = errors.Join(r.Err, fmt.Errorf("publish composition/applied: %w", err))
	}
	e.Record(ctx, v)
}

// progress emits reload/operation with r. A failure is reported on the result, changes
// no status, and is returned.
func (e *Engine) progress(ctx context.Context, r *def.Result) error {
	err := e.Progress(ctx, *r)
	if err != nil {
		r.Err = errors.Join(r.Err, fmt.Errorf("emit reload/operation: %w", err))
	}
	return err
}

// denied is the cause of a rejected generation: the gate denied these rows.
func denied(a launch.Admission) error {
	parts := make([]string, len(a.Denied))
	for i, d := range a.Denied {
		parts[i] = fmt.Sprintf("row %q (%s): %s", d.Row, d.Check, d.Reason)
	}
	return fmt.Errorf("%w: %s", def.ErrDenied, strings.Join(parts, "; "))
}

// operations turns a plan into the one batch the loader applies: removes, children
// before their groups, then updates, then creates, parents before children
// (03-c3-kernel.md:379; sdk/def/loader/v0 Loader).
func operations(p launch.Plan, from, to launch.Composition) []loader.Op {
	action := map[string]launch.Action{}
	for _, e := range p.Entries {
		action[e.ID] = e.Action
	}
	var ops []loader.Op
	for _, row := range slices.Backward(from.Rows) {
		if action[row.ID] == launch.ActionRemove {
			ops = append(ops, loader.Op{Kind: loader.OpRemove, Entry: loader.EntrySpec{ID: row.ID}})
		}
	}
	for _, kind := range []struct {
		a launch.Action
		k loader.OpKind
	}{{launch.ActionUpdate, loader.OpUpdate}, {launch.ActionCreate, loader.OpCreate}} {
		for _, row := range to.Rows {
			if action[row.ID] == kind.a {
				ops = append(ops, loader.Op{Kind: kind.k, Entry: spec(row)})
			}
		}
	}
	return ops
}

func spec(r launch.Row) loader.EntrySpec {
	return loader.EntrySpec{ID: r.ID, Parent: r.Parent, Plugin: r.Plugin, Config: r.Config, Enabled: r.Enabled,
		Roles: r.Roles, Inject: r.Inject, Isolate: r.Isolate, Intercept: r.Intercept, Origin: r.Origin, Scoped: r.Scoped, Revision: r.Revision}
}

// activeBefore lists the rows of the composition c, the one the tree runs, that are ACTIVE
// now.
func (e *Engine) activeBefore(c launch.Composition) map[string]bool {
	out := map[string]bool{}
	for _, row := range c.Rows {
		if en, ok := e.Loader.Locate(row.ID); ok && en.Mount == loader.Mounted && en.State == kernel.Active {
			out[row.ID] = true
		}
	}
	return out
}

// leading lists the rows of the durable leader, the plugin that needs moduleSchemas, that p
// starts, but for one that says already that it cannot lead: an outage from before the
// generation is no fault of it.
func (e *Engine) leading(p launch.Plan, cand launch.Composition) map[string]bool {
	starts := slices.Clone(p.Closure)
	for _, pe := range p.Entries {
		if pe.Action == launch.ActionCreate || pe.Action == launch.ActionUpdate {
			starts = append(starts, pe.ID)
		}
	}
	out, waits := map[string]bool{}, e.Profile.Waits()
	for _, row := range cand.Rows {
		en, _ := e.Catalog.Lookup(row.Plugin)
		out[row.ID] = slices.Contains(starts, row.ID) && waits[row.ID] == "" && slices.Contains(en.Needs, launch.ModuleSchemasKey.Name())
	}
	return out
}

// judge settles and judges the generation by the rule of 03-c3-kernel.md:380 and
// plugin-system-2026-11.md §9, step 5: every row this generation created, changed or enabled
// (by the loader's outcomes; a row of the restart closure is none of these) must be
// ACTIVE, and so must every required row, and a row that was ACTIVE must still be; a
// row that was inactive and is untouched is a warning. A row that the loader did not
// mount (disabled, of another role) is not judged unless it is required, and then it
// fails. The required set is cand's own for the process role (Profile.RequiredOf): the
// candidate forward, the composition restored for a rollback. A rollback (restore) is
// judged against the state before the generation, not by what its inverse plan touched:
// a row it puts back that was not ACTIVE before (FAILED, given up on; PENDING, its
// provider absent) is a warning, as it was before the generation; every row that was
// ACTIVE before and every required row must be ACTIVE.
//
// led holds the rows of leading. Such a row is ACTIVE without a leadership, so it fails when
// the leader says why it has none: nothing else shows a generation that took it away. A
// rollback has none of them, since what it restores may wait for a database that is away.
//
// The judges follow plan once the rows have settled, and what they report is judged with
// them (ADR-065 decision 6). When the row of one is found leaving (ask), the rows are settled
// again: one that comes back brings its judge, and one that does not is judged as a row.
func (e *Engine) judge(ctx context.Context, cand launch.Composition, plan launch.Plan, applied []loader.Result, before map[string]bool, restore bool, led map[string]bool) (composition.Report, error) {
	need, needErr := e.Profile.RequiredOf(cand)
	required := map[string]bool{}
	for _, id := range need.Rows {
		required[id] = true
	}
	touched, untouched := map[string]bool{}, "was not ACTIVE and this generation did not touch it"
	if restore {
		applied, untouched = nil, "was not ACTIVE before the generation either"
	}
	for _, r := range applied {
		if r.Outcome == loader.Created || r.Outcome == loader.Restarted || r.Outcome == loader.Committed {
			touched[r.ID] = true
		}
	}
	var reads []reading
	var waits map[string]string
	var asked []composition.RowReport
	failed := make([]reading, len(cand.Rows))
	var said []composition.RowReport
	in := func(rows []composition.RowReport, r composition.RowReport) bool {
		return slices.ContainsFunc(rows, func(o composition.RowReport) bool { return o.ID == r.ID })
	}
	for all, left := false, map[*kernel.Context]bool{}; !all; {
		var err error
		if reads, err = e.settle(ctx, cand.Rows, failed); err != nil {
			return composition.Report{}, err
		}
		waits = e.Profile.Waits()
		asked, all = e.ask(ctx, plan, restore, left)
		for _, r := range asked { // what a judge said failed stays so, as in settle, but a rollback misses none that left
			if !all && !restore && r.Outcome == "fail" && !in(said, r) {
				said = append(said, r)
			}
		}
	}
	asked = append(slices.DeleteFunc(asked, func(r composition.RowReport) bool { return in(said, r) }), said...)
	var states []launch.RowState
	var rep composition.Report
	if needErr != nil { // with no required set, the generation cannot pass
		rep.Rows = append(rep.Rows, composition.RowReport{ID: "required set", Outcome: "fail", Detail: needErr.Error()})
	}
	for i, row := range cand.Rows {
		st, err := reads[i].state, reads[i].err
		switch {
		case err != nil && required[row.ID]:
			rep.Rows = append(rep.Rows, composition.RowReport{ID: row.ID, Outcome: "fail", Detail: "required row is not mounted: " + err.Error()})
			continue
		case err != nil:
			continue // not mounted (disabled, other role): nothing runs, nothing to judge
		}
		states = append(states, launch.RowState{ID: row.ID, Plugin: row.Plugin, State: st})
		switch {
		case st == kernel.Active && led[row.ID] && waits[row.ID] != "":
			rep.Rows = append(rep.Rows, composition.RowReport{ID: row.ID, Outcome: "fail", State: st, Detail: waits[row.ID]})
		case st == kernel.Active && (touched[row.ID] || required[row.ID] || before[row.ID]):
			rep.Rows = append(rep.Rows, composition.RowReport{ID: row.ID, Outcome: "pass", State: st})
		case touched[row.ID] || required[row.ID] || before[row.ID]:
			// Use the words of the proxy, or of the durable leader for a row that is
			// PENDING, whole, never infer a reason from a state or a plugin id (ADR-061
			// decisions 52 and 61).
			if st != kernel.Pending {
				delete(waits, row.ID)
			}
			detail := cmp.Or(reads[i].reason, waits[row.ID], why(row.ID, touched, required))
			rep.Rows = append(rep.Rows, composition.RowReport{ID: row.ID, Outcome: "fail", State: st, Detail: detail})
		case st != kernel.Active:
			rep.Rows = append(rep.Rows, composition.RowReport{ID: row.ID, Outcome: "warning", State: st, Detail: untouched})
		}
	}
	// The required keys: each needs an ACTIVE provider. A required row that is absent
	// from the candidate is as unmet as one that is not ACTIVE.
	unmet := launch.RequiredSet{Keys: need.Keys}.Unmet(states, func(plugin string) []string {
		en, _ := e.Catalog.Lookup(plugin)
		return en.Provides
	})
	for _, u := range unmet {
		rep.Rows = append(rep.Rows, composition.RowReport{ID: u, Outcome: "fail", Detail: "required key has no ACTIVE provider"})
	}
	for id := range required {
		if !slices.ContainsFunc(cand.Rows, func(r launch.Row) bool { return r.ID == id }) {
			rep.Rows = append(rep.Rows, composition.RowReport{ID: "row:" + id, Outcome: "fail", Detail: "required row is not in the generation"})
		}
	}
	rep.Rows = append(rep.Rows, asked...)
	if err := ctx.Err(); err != nil {
		return composition.Report{}, err
	}
	slices.SortFunc(rep.Rows, func(a, b composition.RowReport) int { return cmp.Compare(a.ID, b.ID) })
	rep.Pass = !slices.ContainsFunc(rep.Rows, func(r composition.RowReport) bool { return r.Outcome == "fail" })
	return rep, nil
}

// reading is what loader.Await said of one row.
type reading struct {
	state  kernel.State
	err    error
	reason string // the reason of a proxy in this state, if it reported one
}

func same(a, b reading) bool { return a.state == b.state && (a.err == nil) == (b.err == nil) }

// settle reads the rows, each once it is out of its transition (loader.Await), and reads
// them again until a pass reads what the one before it read: a PENDING fiber is not in a
// transition, so a dependant read while its provider loaded is read again after
// ("settle, then judge", 03-c3-kernel.md:380). The rows of a pass are read together, so
// each is read when it settles, whatever another takes. A row read FAILED stays FAILED
// for the verdict: failure is sticky in the kernel, and a retry by restart-policy since
// does not undo an Apply that failed in this generation (08-profiles-roadmap-adrs.md
// §1.6: a live Apply error is a failed verdict). failed keeps those, one for each of rows,
// from one call for a verdict to the next. The kernel's deadlines bound each read
// and ctx ends them at disposal.
func (e *Engine) settle(ctx context.Context, rows []launch.Row, failed []reading) ([]reading, error) {
	var last []reading
	for {
		reads := make([]reading, len(rows))
		done := make(chan struct{}, len(rows))
		var err error
		started := 0
		for i, row := range rows {
			// A tracked goroutine of the row, joined below. Its read ends with the row's
			// Std, so none outlives the row.
			if err = e.Go("reload settle", func(ctx context.Context) error {
				r := &reads[i]
				r.state, r.err = e.Loader.Await(ctx, row.ID)
				if r.err == nil && (r.state == kernel.Pending || r.state == kernel.Failed) {
					if en, ok := e.Loader.Locate(row.ID); ok && en.Spec.ID == row.ID && en.Spec.Plugin == row.Plugin &&
						en.Mount == loader.Mounted && en.State == r.state {
						r.reason = en.RemoteReason
					}
				}
				done <- struct{}{}
				return nil
			}); err != nil {
				break
			}
			started++
		}
		for range started {
			<-done
		}
		if err := errors.Join(err, ctx.Err()); err != nil {
			return nil, err
		}
		for i, rd := range reads {
			// Keep the first failure with its own reason, even if a retry
			// has changed the entry by the time the other rows settle.
			if rd.state == kernel.Failed && failed[i].state == "" {
				failed[i] = rd
			}
		}
		if slices.EqualFunc(reads, last, same) {
			last = reads
			break
		}
		last = reads
	}
	for i := range last {
		if failed[i].state == kernel.Failed {
			last[i].state, last[i].reason = kernel.Failed, failed[i].reason
		}
	}
	return last, nil
}

func why(id string, touched, required map[string]bool) string {
	switch {
	case touched[id]:
		return "created, changed or enabled by this generation and not ACTIVE"
	case required[id]:
		return "required and not ACTIVE"
	}
	return "was ACTIVE and is not any more"
}
