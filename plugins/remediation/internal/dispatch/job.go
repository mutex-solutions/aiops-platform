// SPDX-License-Identifier: Apache-2.0

package dispatch

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Kind is the one job kind of the row, of the class remediate: to apply one approved change.
const Kind = "remediate"

// Durable is what the row declares to durable. It keeps no state: that of a change is the ledger's.
func Durable() durable.Spec {
	return durable.Spec{JobKinds: []durable.JobKind{{Name: Kind, Class: durable.QueueRemediate}}}
}

// Called is the action of the audit record that is written before an executor is called to write.
const Called = "executor.called"

const (
	attempts = 10_000 // of a job, which snoozes while it waits: only a process that is killed uses one

	soonest = 5 * time.Second // between two looks at a change that cannot be applied yet
	latest  = time.Minute

	ahead = time.Minute            // from the place of a call to the call: the dispatch, its token and the lease
	late  = 500 * time.Millisecond // that an executor may be behind its deadline before it is given up
	tail  = 5 * time.Second        // for the end of a lease, and for one try to report

	// Once the row unloads, a call has grace to end by itself, and what follows it hurry for each
	// step, so that the ledger hears of it before the kernel gives the row up.
	grace = 3 * time.Second
	hurry = 2 * time.Second
)

type work struct {
	Change string `json:"change"`
}

// approved leaves the job for a change that may be applied now. A change that goes back and is
// approved again has an event of its own, and so a job of its own: that of the approval before may
// be about to end, and would not see it.
func (r *row) approved(ctx context.Context, e events.Event) error {
	var said changes.Event
	if json.Unmarshal(e.Payload, &said) != nil || said.ChangeID == "" {
		return nil
	}
	payload, err := json.Marshal(work{said.ChangeID})
	if err == nil {
		_, err = r.jobs.Enqueue(ctx, jobs.Job{Kind: Kind, Payload: payload, Unique: said.ChangeID + "/" + e.ID, MaxAttempts: attempts})
	}
	return err
}

// applies has the ledger dispatch the change of the job and applies it. A change that is not approved
// has nothing to do: it was applied, or it went back, and another event tells of its next approval.
func (r *row) applies(ctx context.Context, j jobs.Job) error {
	var w work
	if json.Unmarshal(j.Payload, &w) != nil {
		return nil
	}
	c, err := r.ledger.Get(ctx, w.Change)
	waited := time.Duration(0)
	if err == nil {
		if c.State != changes.Approved {
			return nil
		}
		waited = r.clock.Now().Sub(c.Updated)
		err = r.remedy(ctx, c, waited)
	}
	switch {
	case err == nil || errors.Is(err, changes.ErrReturned) || errors.Is(err, changes.ErrState) || errors.Is(err, changes.ErrUnknown):
		return nil // it is applied, it went back, another job had it, or its tenant is gone
	case ctx.Err() != nil:
		return err
	}
	r.log.Warn("an approved change cannot be applied yet", "change", w.Change, "for", waited.Round(time.Second), "error", err)
	return jobs.SnoozeFor(min(max(waited, soonest), latest))
}

// remedy plans the write of c again, takes a place for the call, has the ledger sign its token, and
// makes it. The place comes first: a token that is not used sends the change back to the people who
// approved it, and a full row is no reason for that. After the patience of the row nothing is written,
// whatever has come back by then. An error says that nothing was applied and that the change is
// approved still.
func (r *row) remedy(ctx context.Context, c changes.Change, waited time.Duration) error {
	fresh, limit, err := r.again(ctx, c.Plan)
	var s *seat
	over := waited >= r.cfg.Patience
	if err == nil && !over {
		s, err = r.sits(ctx, fresh.Executor)
	}
	switch {
	case ctx.Err() != nil && s == nil:
		return ctx.Err()
	case over || answers(err):
		why := ""
		if err != nil {
			why = fmt.Sprintf("the executor cannot do it now: %v", err)
		}
		if over {
			why = strings.TrimSuffix(fmt.Sprintf("it waited longer than %s: %s", r.cfg.Patience, why), ": ")
		}
		return r.returns(ctx, c, why)
	case err != nil:
		return err
	}
	defer s.leave()
	token, err := r.ledger.Dispatch(ctx, c.ID, fresh)
	if err != nil {
		return err
	}
	o := r.calls(ctx, s, limit, c.ID, token, fresh)
	s.leave() // the place, before the ledger has the report
	r.reports(ctx, c.ID, token, o)
	return nil
}

// again makes the plan of an approved change anew, and says how long its call may take. A rollback is
// not made again: what it undoes and what it writes is fixed.
func (r *row) again(ctx context.Context, p changes.Plan) (fresh changes.Plan, limit time.Duration, err error) {
	if p.RollbackOf == "" {
		return r.plans(ctx, executors.Request(p))
	}
	err = r.asks(ctx, p.Executor, func(_ context.Context, _ executors.Executor, s *executors.Spec) error {
		a, err := s.Action(p.Action)
		limit = a.Deadline
		return err
	})
	return p, limit, err
}

// returns sends a change back for approval that is not to be applied, for the reason why. The ledger
// takes that as the report of a call that was refused, so it signs a token, for which nobody asks a
// lease and with which nobody is called.
func (r *row) returns(ctx context.Context, c changes.Change, why string) error {
	token, err := r.ledger.Dispatch(ctx, c.ID, c.Plan)
	if err == nil {
		r.reports(ctx, c.ID, token, changes.Outcome{Result: changes.ResultRefused, Reason: why})
	}
	return err
}

func refused(what string, err error) changes.Outcome {
	return changes.Outcome{Result: changes.ResultRefused, Reason: fmt.Sprintf("%s: %v", what, err)}
}

// calls makes the one call that the token is for, and returns what became of it. Each step before the
// call may refuse it, and then nothing is written: the token has to be for this plan of this change,
// a mechanism has to give the lease, the record of the call has to be in the chain, and the lease, which
// ends with the token at the latest, has to be good still. The lease ends
// with the call, before the report spends the token.
func (r *row) calls(ctx context.Context, s *seat, limit time.Duration, id string, token changes.ChangeToken, p changes.Plan) changes.Outcome {
	undo := p.RollbackOf != ""
	is, err := r.ledger.Check(ctx, token)
	is.Expires = time.Time{}
	if want := (changes.Claims{ChangeID: id, Digest: p.Digest(), Action: p.Action, Target: p.Target, Rollback: undo}); err == nil && is != want {
		err = errors.New("it is not for this plan of this change")
	}
	if err != nil {
		return refused("the token of the change does not hold", err)
	}
	defer func() {
		within, cancel := after(ctx)
		defer cancel()
		if err := r.leases.End(within, token); err != nil {
			r.log.Warn("the lease of a call did not end with it, and its provider sees to it", "change", id, "error", err)
		}
	}()
	lease, err := r.leases.Write(ctx, token)
	if err != nil {
		return refused("there is no lease", err)
	}
	digest := p.Digest()
	detail := map[string]string{"call": "apply", "executor": p.Executor, "row": s.row, "action": p.Action, "digest": hex.EncodeToString(digest[:])}
	if undo {
		detail["call"] = "rollback"
	}
	if err := r.audit.Append(ctx, audit.Record{Action: Called, Object: id, Detail: detail}); err != nil {
		return refused("the call cannot be put on record", err)
	}
	if !lease.Valid(r.clock.Now()) { // the record may have waited behind others for longer than the token
		return refused("the lease of the call", errors.New("it ended before the call"))
	}
	calling, end := context.WithCancel(context.Background())
	defer end()
	began := r.clock.Now()
	o := s.call(ctx, limit, executors.ApplyRequest{Token: token, ChangeID: id, Plan: p, Lease: func(context.Context) (credentials.Lease, error) {
		if calling.Err() != nil {
			return credentials.Lease{}, fmt.Errorf("%w: the time of the call is over", executors.ErrRefused)
		}
		return lease, nil
	}})
	r.took.Record(ctx, r.clock.Now().Sub(began).Seconds(), string(o.Result))
	if o.Result == changes.ResultLost {
		r.log.Error("the call of an executor is lost: nobody knows what it wrote", "change", id, "executor", p.Executor, "row", s.row)
	}
	return o
}

// after is a context for what has to follow a call, whether the row unloads or not.
func after(ctx context.Context) (context.Context, context.CancelFunc) {
	limit := tail
	if ctx.Err() != nil {
		limit = hurry
	}
	return context.WithTimeout(context.WithoutCancel(ctx), limit)
}

// reports tells the ledger what became of the call of token, and goes on until the ledger has it or
// has ended the call by itself, as it does with one that nobody reports.
func (r *row) reports(ctx context.Context, id string, token changes.ChangeToken, o changes.Outcome) {
	for wait := 100 * time.Millisecond; ; wait = min(2*wait, 10*time.Second) {
		last := ctx.Err() != nil
		within, cancel := after(ctx)
		err := r.ledger.Report(within, token, o)
		cancel()
		if err == nil {
			return
		}
		if last || errors.Is(err, changes.ErrToken) || errors.Is(err, kernel.ErrInactive) {
			r.log.Error("the ledger does not hear what became of a call, and ends it as lost", "change", id, "result", o.Result, "error", err)
			return
		}
		r.log.Warn("the ledger did not take the report of a call, which is tried again", "change", id, "in", wait, "error", err)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
		}
	}
}

// seat is the place of one call under the guard, taken with the lease on the fiber of the executor. It
// is of a goroutine of the row, which waits there for the call and makes it: one that never comes back
// keeps its place and its goroutine, and holds up nobody else.
//
// ponytail: the job waits for the call, so until its deadline a call takes one of the workers that the
// process has for the class remediate, ten by default, and a tenant can take eight of them. Have the
// job snooze while the seat works when several tenants hang at once.
type seat struct {
	row   string // of the executor
	do    chan func(context.Context, executors.Executor) error
	done  chan struct{}   // closed once the goroutine has left
	err   error           // why, for one that was not let in
	used  bool            // call was called
	end   func()          // of the context of the call
	ended <-chan struct{} // closed with that context, as it is a grace after the fiber of the executor begins to unload
}

// leave ends the context of the call. A place that nobody called from is free then, so that the next
// change finds it. A call may never come back, and nobody waits for one.
func (s *seat) leave() {
	s.end()
	if !s.used {
		<-s.done
	}
}

// sits returns a place, or why there is none: the row of the executor is away, full or withheld.
func (r *row) sits(ctx context.Context, name string) (*seat, error) {
	e, err := r.find(ctx, name)
	if err != nil {
		return nil, err
	}
	within, leave := guard.While(context.WithoutCancel(ctx), e.Std)
	s := &seat{row: cmp.Or(e.Row, e.Name), do: make(chan func(context.Context, executors.Executor) error, 1), done: make(chan struct{}), end: leave, ended: within.Done()}
	in := make(chan struct{})
	if err := r.tracked(func() {
		defer close(s.done)
		s.err = r.writes.Do(within, tenantOf(ctx), s.row, e.Enter, func(ctx context.Context) error {
			close(in)
			select {
			case do := <-s.do:
				return do(ctx, e.Value)
			case <-ctx.Done():
				return ctx.Err()
			}
		}, "executor", name)
	}); err != nil {
		leave()
		return nil, err
	}
	select {
	case <-in:
		return s, nil
	case <-s.done:
		leave()
		return nil, s.err
	}
}

// tracked runs fn on a goroutine that the kernel tracks, and returns why it takes none: the row
// unloads.
func (r *row) tracked(fn func()) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%w: %v", kernel.ErrInactive, p)
		}
	}()
	r.act.Go("call of an executor", func(context.Context) error { fn(); return nil })
	return nil
}

// call has the goroutine of the seat call the executor, and gives the call up a little after limit,
// its deadline, or once the row or that of the executor has to go.
func (s *seat) call(ctx context.Context, limit time.Duration, req executors.ApplyRequest) changes.Outcome {
	lost := changes.Outcome{Result: changes.ResultLost}
	o := refused("the executor was not called", errors.New("its place was gone")) // of the goroutine until done
	s.used = true
	s.do <- func(ctx context.Context, x executors.Executor) error {
		o = lost // as a panic leaves it
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		mine := req
		mine.Plan = req.Plan.Clone()
		var receipt *changes.Receipt
		var err error
		if mine.Plan.RollbackOf == "" {
			receipt, err = x.Apply(ctx, &mine)
		} else {
			back := executors.RollbackRequest(mine)
			receipt, err = x.Rollback(ctx, &back)
		}
		no := errors.Is(err, executors.ErrRefused)
		if err == nil || no || ctx.Err() == nil { // and not cut, when what it says is that it was
			o = executors.Outcome(receipt, err)
		}
		switch {
		case no:
			return nil // which says nothing against the row
		case o.Result == changes.ResultLost && err == nil:
			return errors.New("the executor gives no receipt")
		}
		return err
	}
	deadline := time.NewTimer(limit + late)
	defer deadline.Stop()
	select {
	case <-s.done:
		return o
	case <-deadline.C:
		return lost
	case <-s.ended:
	case <-ctx.Done():
	}
	waits := []time.Duration{grace, late}
	if ctx.Err() == nil { // the grace is over
		waits = waits[1:]
	}
	for _, wait := range waits {
		select {
		case <-s.done:
			return o
		case <-deadline.C:
			return lost
		case <-time.After(wait):
			s.leave()
		}
	}
	return lost
}
