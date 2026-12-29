// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// JobKind is the kind of the job that works a run which a process with no worker role recorded.
const JobKind = "run"

const (
	attempts = 3                // starts of a run by its job, after each of which it may fail
	killed   = 25               // attempts of the job, which those of a killed process count against
	overdue  = 15 * time.Second // past its next look, when a run that waits for a slot holds up nobody any more
)

type payload struct {
	Run string `json:"run"`
}

func (r registry) Dispatch(ctx context.Context, t *harnesses.Task) (*harnesses.Result, error) {
	d := r.d
	h, leave, err := d.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	if err := t.Check(); err != nil {
		return nil, err
	}
	task := *t
	task.Run, task.Actor = cmp.Or(task.Run, harnesses.NewRunID()), cmp.Or(task.Actor, tools.PlatformActor)
	priority := task.Priority // which is no part of the run
	task.Priority = 0
	if !d.worker {
		return d.hand(ctx, task, priority)
	}
	res, err := d.do(ctx, h, task, priority, false)
	if w := harnesses.Waits(err, d.clk.Now()); w != nil {
		return nil, w
	}
	return res, err
}

// hand records a run for a process with the worker role, with the job that works it, as one.
func (d *dispatcher) hand(ctx context.Context, task harnesses.Task, priority int) (*harnesses.Result, error) {
	g, _ := d.comp.Committed(composition.ScopeProcess)
	var w *harnesses.Wait // the rows of the run are those of the other process
	if _, _, err := harnesses.PillarOf(g, task.Agent, task.Kind); err != nil && !errors.As(err, &w) {
		return nil, err
	}
	if _, _, err := harnesses.HistoryOf(&task, func(id string) (*harnesses.Record, error) { return d.earlier(ctx, id) }); err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload{task.Run})
	if err != nil {
		return nil, err
	}
	for {
		out, err := d.handOnce(ctx, task, priority, body)
		if !errors.Is(err, harnesses.ErrEnded) { // the worker wrote between the read and the write
			return out, err
		}
	}
}

func (d *dispatcher) handOnce(ctx context.Context, task harnesses.Task, priority int, body []byte) (*harnesses.Result, error) {
	out := &harnesses.Result{Run: task.Run}
	return out, d.db.InTx(ctx, func(tx sql.Tx) error {
		row, err := sql.Exec(ctx, tx, getRun, runKey{task.Run})
		switch {
		case errors.Is(err, sql.ErrNotFound):
			row = rowOf(task, d.clk.Now())
			row.Handed = true
			_, err = sql.Exec(ctx, tx, addRun, row)
		case err != nil:
		case row.task() != task:
			err = taken(task.Run)
		case row.State == ended && !harnesses.StoppedBy(row.Stopped).Again():
			rec, bad := row.record(d.clk.Now())
			if bad == nil {
				*out = rec.Result
			}
			return bad
		default:
			if err = hold(ctx, tx, row); err != nil {
				return err
			}
			row.Handed, row.Waits = true, ""
			if row.State == ended {
				row.State = queued
			}
			_, err = sql.Exec(ctx, tx, handRun, row)
		}
		if err != nil {
			return err
		}
		if priority = max(priority, 1); task.Kind != harnesses.Investigate { // a question goes behind each run that nobody watches for
			priority = 0
		}
		_, err = d.jobs.EnqueueTx(tx, jobs.Job{Kind: JobKind, Payload: body, Unique: task.Run, Priority: priority, MaxAttempts: killed})
		return err
	})
}

func taken(run string) error {
	return fmt.Errorf("%w: the run %s is of another task", harnesses.ErrTask, run)
}

// work is one attempt of the job of a run.
func (d *dispatcher) work(ctx context.Context, job jobs.Job) error {
	h, leave, err := d.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	var p payload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return err
	}
	row, err := d.row(ctx, p.Run)
	if err != nil || row == nil || row.State == ended { // the tenant was purged, or an attempt that lost its answer ended the run
		return err
	}
	_, err = d.do(ctx, h, row.task(), job.Priority, true)
	if errors.Is(err, tenanttrees.ErrNoTree) { // the tree of the tenant is away: the job snoozes, and the attempt does not count
		return jobs.SnoozeFor(15 * time.Second)
	}
	w := harnesses.Waits(err, d.clk.Now())
	if w == nil && !errors.Is(err, harnesses.ErrTask) && !errors.Is(err, harnesses.ErrNotFound) {
		return err
	}
	// What waits says so where the run is followed, and a run that cannot start any more ends.
	within, cancel := context.WithTimeout(context.WithoutCancel(ctx), late)
	defer cancel()
	defer d.changed(h.Tenant(), p.Run)
	if w == nil {
		return d.close(within, row, &harnesses.Result{Run: p.Run, StoppedBy: harnesses.Failed, Failure: err.Error()}, nil)
	}
	if w.Why != harnesses.Going {
		to := *row
		to.State, to.Waits = queued, w.Error()
		if err := d.set(within, *row, waitRun, to); err != nil && !errors.Is(err, harnesses.ErrEnded) { // an attempt that began has written it
			return err
		}
	}
	return jobs.SnoozeFor(w.After)
}

// lease takes one unit of a lease of the tenant for the length of a run.
func (d *dispatcher) lease(ctx context.Context, name string, limit int64, full *harnesses.Wait) (func(), error) {
	l, err := d.leases.Acquire(d.act, ctx, limiter.Request{Name: name, Amount: 1, Limit: limit})
	if errors.Is(err, limiter.ErrLimit) {
		return nil, full
	}
	if err != nil {
		return nil, err
	}
	return func() {
		within, cancel := context.WithTimeout(context.WithoutCancel(ctx), late)
		defer cancel()
		_ = l.Release(within, 0) // which the provider goes on trying
	}, nil
}

// turn is the place of a run among those of the tenant that wait for a slot.
type turn struct {
	d      *dispatcher
	me     waitingRow
	filed  bool
	before int // the runs that go first
}

// turn finds the place of a run, by 05-c3-pillars.md section 5.4: incidents before questions, the higher priority
// first, and then who has waited longest. Whoever consumes the runs has its own jobs, which wake when they wake,
// so a run that finds no slot is filed, and one that comes while a run before it is filed leaves the slot to that
// one: the error is then its wait. The first one looks each second, and one behind it as soon as its turn can be,
// where a run takes a second. A question is not filed: nobody waits for one, and who asked may have left.
//
// ponytail: a filed run that is cancelled holds up the others until it is overdue, some 15 s. Have the consumers
// say that a run is not wanted any more when that shows.
func (d *dispatcher) turn(ctx context.Context, task harnesses.Task, priority int) (*turn, error) {
	now := d.clk.Now()
	t := &turn{d: d, me: waitingRow{Run: task.Run, Since: now}}
	if task.Kind == harnesses.Investigate {
		t.me.Rank = int32(1 + priority)
	}
	if err := d.db.InTx(ctx, func(tx sql.Tx) error { // which holds no row of a question
		was, err := sql.Exec(ctx, tx, getWaiting, ofRun{task.Run})
		if err == nil {
			t.filed, t.me.Since = true, was.Since
		} else if !errors.Is(err, sql.ErrNotFound) {
			return err
		}
		all, err := sql.ExecList(ctx, tx, listWaiting, dueAfter{now})
		for _, x := range all {
			if x.Run != t.me.Run && cmp.Or(cmp.Compare(t.me.Rank, x.Rank), x.Since.Compare(t.me.Since), cmp.Compare(x.Run, t.me.Run)) < 0 {
				t.before++
			}
		}
		return err
	}); err != nil {
		return nil, err
	}
	if t.before > 0 {
		return nil, t.waits(ctx)
	}
	return t, nil
}

// waits files the run, unless it is a question, and returns its wait.
func (t *turn) waits(ctx context.Context) error {
	after := min(max(time.Duration(t.before)*time.Second/time.Duration(t.d.Slots), time.Second), time.Minute)
	if t.me.Rank == 0 {
		return &harnesses.Wait{Why: harnesses.NoSlot, After: max(after, 5*time.Second)}
	}
	t.me.Until = t.d.clk.Now().Add(after + overdue)
	if _, err := exec(ctx, t.d, putWaiting, t.me); err != nil {
		return err
	}
	return &harnesses.Wait{Why: harnesses.NoSlot, After: after}
}

// slot takes one of the slots of the tenant for the run whose turn it is.
func (t *turn) slot(ctx context.Context) (func(), error) {
	full := &harnesses.Wait{Why: harnesses.NoSlot}
	back, err := t.d.lease(ctx, "agent-runs/slots", t.d.Slots, full)
	if errors.Is(err, full) {
		return nil, t.waits(ctx)
	}
	if err == nil && t.filed {
		if _, err = exec(ctx, t.d, dropWaiting, ofRun{t.me.Run}); err != nil {
			back()
		}
	}
	return back, err
}

// do does a run in the order of ADR-051 decision 6: the kill switch, the selection, the slot, the
// budget, the row, the first message, the harness, its answer, and the leases back. ours is a run of a
// job of this row, which starts again after what a caller would hear of.
func (d *dispatcher) do(ctx context.Context, h tenants.Handle, task harnesses.Task, priority int, ours bool) (*harnesses.Result, error) {
	// One place at a time has a run, over every process: the lease of one that died ends by itself.
	free, err := d.lease(ctx, "agent-runs/run/"+task.Run, 1, &harnesses.Wait{Why: harnesses.Going, What: task.Run, After: 15 * time.Second})
	if err != nil {
		return nil, err
	}
	defer free()
	row, err := d.row(ctx, task.Run)
	switch {
	case err != nil:
		return nil, err
	case row != nil && row.task() != task:
		return nil, taken(task.Run)
	case row != nil && row.State == ended && !harnesses.StoppedBy(row.Stopped).Again():
		rec, err := row.record(d.clk.Now())
		if err != nil {
			return nil, err
		}
		return &rec.Result, nil
	}
	if d.switches.On(launch.AgentsPaused) {
		return nil, llm.ErrPaused
	}
	if err := d.trees(ctx); err != nil {
		return nil, err
	}
	g, _ := d.comp.Committed(composition.ScopeProcess)
	pillar, by, err := harnesses.PillarOf(g, task.Agent, task.Kind)
	if err == nil {
		err = by.On(ctx, d.tenants, task.Agent)
	}
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	texts := d.texts
	d.mu.Unlock()
	if err := pillar.Load(ctx, texts); err != nil {
		return nil, err
	}
	history, stays, err := harnesses.HistoryOf(&task, func(id string) (*harnesses.Record, error) { return d.earlier(ctx, id) })
	if err != nil {
		return nil, err
	}
	name, e, is, instead, err := d.choose(ctx, h, task, pillar, stays)
	if err != nil {
		return nil, err
	}
	limits, err := d.tenants.Limits(ctx)
	if err != nil {
		return nil, err
	}
	aud, err := d.tenants.Audience(ctx)
	if err != nil {
		return nil, err
	}
	budget := harnesses.BudgetOf(limits, task.Agent, task.Kind)
	at := cmp.Or(e.Row, name) // in the guard
	// withheld says why the harness is not asked, which err of the guard tells.
	withheld := func(err error) *harnesses.Wait {
		w := &harnesses.Wait{Why: harnesses.Busy, What: name, After: time.Minute}
		switch {
		case errors.Is(err, guard.ErrOpen):
			w.Why, w.After = harnesses.Resting, max(d.guard.Rests(h.Tenant(), at), time.Second)
		case errors.Is(err, guard.ErrLeaving):
			w.Why = harnesses.NoHarness
		}
		return w
	}
	line, err := d.turn(ctx, task, priority)
	if err != nil {
		return nil, err
	}
	// The place at the harness comes before anything that is taken or counted for the run, which keeps it
	// until the call: of the runs that wait for a breaker one is the trial, and the others wait on.
	place, err := d.guard.Take(h.Tenant(), at)
	if err != nil {
		return nil, withheld(err)
	}
	defer place.Leave()
	if leave, ok := e.Enter(); ok {
		leave()
	} else {
		return nil, withheld(guard.ErrLeaving)
	}
	if is.Instance != "" { // its key opens one run at a time, and which one it is says the lease
		one, err := d.lease(ctx, "agent-runs/instance/"+is.Instance, 1, &harnesses.Wait{Why: harnesses.Busy, What: name, After: 15 * time.Second})
		if err != nil {
			return nil, err
		}
		defer one()
	}
	back, err := line.slot(ctx)
	if err != nil {
		return nil, err
	}
	defer back()
	// The tools are asked before the models open: the clock of the run starts at Open, and the wrap-up
	// of the harness needs time of its own.
	as := tools.Run{ID: task.Run, Pillar: task.Agent, Kind: string(task.Kind), Actor: task.Actor, Tools: pillar.Tools, Subject: task.Subject}
	offered, err := d.tools.Specs(ctx, as)
	if err != nil {
		return nil, err
	}
	view, err := d.models.Open(d.act, ctx, llm.Run{ID: task.Run, Pillar: task.Agent, Kind: string(task.Kind), Instance: is.Instance, Lowest: d.Tiers.Lowest, Highest: d.Tiers.Highest,
		Caps: llm.Caps{Steps: budget.Steps, InputTokens: budget.InputTokens, OutputTokens: budget.OutputTokens, Deadline: budget.Deadline}})
	if errors.Is(err, llm.ErrInstance) {
		return nil, &harnesses.Wait{Why: harnesses.NoKey, What: name, After: time.Minute}
	}
	if err != nil {
		return nil, err
	}
	closes := func() llm.Totals { // twice is once
		within, cancel := context.WithTimeout(context.WithoutCancel(ctx), late)
		defer cancel()
		used, err := view.Close(within)
		if err != nil && !errors.Is(err, kernel.ErrInactive) {
			d.log.WarnContext(within, "the models of a run were not closed", "run", task.Run, "error", err)
		}
		return used
	}
	defer closes()

	for _, name := range pillar.Tools {
		if !slices.ContainsFunc(offered, func(o tools.ToolSpec) bool { return o.Name == name }) {
			d.log.InfoContext(ctx, "a tool that the pillar names is not offered to a run: its row is not active, or the actor may not use it", "tenant", h.Tenant(), "run", task.Run, "pillar", task.Agent, "tool", name)
		}
	}

	fresh := row == nil
	if fresh {
		first := rowOf(task, d.clk.Now())
		row = &first
	}
	was := *row
	seq := int64(0)
	row.State, row.Waits, row.Stopped, row.Result, row.First, row.Models = running, "", "", "{}", "[]", "[]"
	row.Attempt, row.Harness, row.Version, row.Upstream, row.Instead, row.Caps = row.Attempt+1, name, is.Version, is.Upstream, instead, text(budget.RunBudget)
	row.Started = d.clk.Now()
	row.Ends = row.Started.Add(budget.Deadline + time.Minute + late) // the hooks and the grace are inside the minute
	if err := d.db.InTx(ctx, func(tx sql.Tx) error {
		if fresh {
			_, err := sql.Exec(ctx, tx, addRun, *row)
			return err
		}
		if err := hold(ctx, tx, was); err != nil {
			return err
		}
		last, err := sql.ExecList(ctx, tx, lastStep, ofRun{task.Run})
		if err == nil && len(last) > 0 {
			seq = last[0].Seq
		}
		if err == nil {
			_, err = sql.Exec(ctx, tx, startRun, *row)
		}
		return err
	}); err != nil {
		return nil, err
	}
	d.changed(h.Tenant(), task.Run)
	if instead != "" {
		d.log.WarnContext(ctx, "a run goes to the default harness, since the selected one is not active or has no runs of the kind", "tenant", h.Tenant(), "run", task.Run, "selected", instead, "harness", name)
	}

	live := harnesses.Start(ctx, harnesses.LiveRun{Leaves: d.act.Std(), Handle: harnesses.NewRunHandle(task.Run), Tenant: h, Instance: is.Instance, Rows: d.tenants, Budget: budget, Model: view, Tools: d.tools, As: as, Offered: offered,
		Keep: func(ctx context.Context, s *harnesses.Step, whole string) error { // one at a time
			name := ""
			if s.ToolResult != nil {
				name = s.ToolResult.Result
			}
			if s.Answer != nil {
				name = opaque
			}
			if err := d.write(ctx, *row, stepRow{Run: task.Run, Seq: seq + 1, Attempt: row.Attempt, At: d.clk.Now(), Kind: kindOf(s), Step: text(s)}, whole, name); err != nil {
				return err
			}
			seq++
			d.changed(h.Tenant(), task.Run)
			return nil
		},
		Dropped: func(why string) {
			d.dropped.Record(ctx, 1, why)
			d.log.Warn("a step of a harness is not kept", "tenant", h.Tenant(), "run", task.Run, "harness", name, "why", why)
		}})
	d.mu.Lock()
	d.live[live] = true
	d.mu.Unlock()
	defer func() { d.mu.Lock(); defer d.mu.Unlock(); delete(d.live, live) }()

	var res *harnesses.Result
	if row.Attempt > 1 && slices.ContainsFunc(offered, func(o tools.ToolSpec) bool { return o.Effects != tools.Read }) {
		live.End()
		res = &harnesses.Result{Run: task.Run, StoppedBy: harnesses.Failed, Harness: name, Version: is.Version, Upstream: is.Upstream, Instead: instead,
			Failure: "the run does not start again, since it is offered a tool that does more than read"}
		ours = false
	} else {
		res, err = live.Play(harnesses.Play{Task: task, Name: name, Is: is, Instead: instead, Pillar: pillar, Rows: by, History: history, Tiers: d.Tiers, Audience: aud,
			First: func(ctx context.Context, x *harnesses.First) ([]harnesses.Block, error) {
				return harnesses.Build(x, aud, func(to kernel.Audience, x *harnesses.First) ([]harnesses.Block, error) {
					return d.first.Run(ctx, to, x)
				})
			},
			Judge: func(ctx context.Context, x *harnesses.Check) (*harnesses.Checked, error) {
				return harnesses.Judge(x, aud, func(to kernel.Audience, x *harnesses.Check) (*harnesses.Checked, error) {
					return d.judge.RunWith(ctx, to, x, func(context.Context, *harnesses.Check) (*harnesses.Checked, error) { return &harnesses.Checked{}, nil })
				})
			},
			Told: func(ctx context.Context, blocks []harnesses.Block) error {
				row.First = text(blocks)
				return d.set(ctx, *row, tellRun, *row)
			},
			Call: func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
				held, stop := guard.While(ctx, e.Std)
				defer stop()
				asked, said := false, error(nil)
				err := place.Do(held, e.Enter, func(ctx context.Context) error {
					asked = true
					if said = e.Value.Run(ctx, req, out); said == nil || harnesses.NoFault(said, d.clk.Now()) {
						return nil
					}
					return errFailed
				}, "name", name)
				if !asked && err != nil { // it began to leave since, or this is the turn after an answer
					return withheld(err)
				}
				if err == nil || err == errFailed {
					return said
				}
				if said != nil && errors.Is(err, guard.ErrLeaving) {
					return fmt.Errorf("%w: %w", guard.ErrLeaving, said)
				}
				return err
			}})
	}
	if d.act.Std().Err() != nil { // the row restarts: the run is still there for whoever starts it again
		return nil, fmt.Errorf("agent-runs is leaving: %w", kernel.ErrInactive)
	}
	if err != nil {
		return nil, d.again(ctx, h, row, err)
	}
	if ours && (res.StoppedBy == harnesses.Cancelled || res.StoppedBy == harnesses.Failed && row.Attempt < attempts) {
		return nil, d.again(ctx, h, row, fmt.Errorf("agent-runs: the attempt %d of the run %s ended as %s: %s", row.Attempt, task.Run, res.StoppedBy, res.Failure))
	}
	live.Settle(res, is, closes())
	end, stop := context.WithTimeout(context.WithoutCancel(ctx), late)
	defer stop()
	defer d.changed(h.Tenant(), task.Run)
	if err := d.close(end, row, res, live.Aliases()); err != nil {
		return nil, err
	}
	d.ended.Record(end, 1, string(task.Kind), name, string(res.StoppedBy))
	if task.Kind == harnesses.Investigate {
		d.took.Record(end, d.clk.Now().Sub(row.Started).Seconds(), name, string(res.StoppedBy))
	}
	return res, nil
}

// close writes the end of a run.
func (d *dispatcher) close(ctx context.Context, row *runRow, res *harnesses.Result, models []string) error {
	to := *row
	to.State, to.Waits, to.Stopped, to.Result, to.Models, to.Closed = ended, "", string(res.StoppedBy), text(res), text(append([]string{}, models...)), d.clk.Now()
	return d.set(ctx, *row, endRun, to)
}

// again puts a run back that starts again, with why, and returns that.
func (d *dispatcher) again(ctx context.Context, h tenants.Handle, row *runRow, why error) error {
	within, cancel := context.WithTimeout(context.WithoutCancel(ctx), late)
	defer cancel()
	defer d.changed(h.Tenant(), row.ID)
	to := *row
	to.State, to.Waits = queued, why.Error()
	switch err := d.set(within, *row, waitRun, to); {
	case errors.Is(err, harnesses.ErrEnded):
		return err // whatever came of an attempt that is over is nobody's
	case err != nil:
		return errors.Join(why, err)
	}
	return why
}

// errFailed stands for the error of a harness in the log of the guard, which may repeat what an upstream
// said of a request (ADR-012 decision 10). The run keeps the words.
var errFailed = errors.New("the harness failed; the rows of agent_runs.run say how")

// choose finds the harness of a run: that of its conversation, of the tenant, of the pillar, or the default
// one.
func (d *dispatcher) choose(ctx context.Context, h tenants.Handle, task harnesses.Task, p *harnesses.Pillar, stays *harnesses.Stays) (string, tenants.Entry[harnesses.Registered], *harnesses.Descriptor, string, error) {
	own, allowed, err := d.Selected(ctx, task.Agent)
	if err != nil {
		return "", tenants.Entry[harnesses.Registered]{}, nil, "", err
	}
	if own != "" && !allowed {
		d.log.WarnContext(ctx, "the harness that a tenant selects is not taken: tenantSelectable does not list it", "tenant", h.Tenant(), "pillar", task.Agent, "selected", own)
		own = ""
	}
	return harnesses.Choice[tenants.Entry[harnesses.Registered]]{Names: []string{own, p.Harness}, Default: d.Default, Kind: task.Kind, Cold: d.Cold, Stays: stays,
		May: func(ctx context.Context, is *harnesses.Descriptor) (bool, error) { return is.Asks(ctx, &task, d.authz) },
		Look: func(ctx context.Context, name string) (tenants.Entry[harnesses.Registered], *harnesses.Descriptor, error) {
			e, err := d.table.Lookup(ctx, name)
			if err != nil {
				return e, nil, err
			}
			return e, e.Value.Is, nil
		}}.Choose(ctx)
}
