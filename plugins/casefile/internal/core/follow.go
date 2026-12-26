// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// touched returns the ids of the open incidents that one of the targets of a change is about: the key
// of the incident, or an entity that its alerts name (05-c3-pillars.md section 5.2).
func touched(ctx context.Context, tx sql.Tx, targets []entity.Ref) (out []string, err error) {
	take := func(id string) {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	for _, t := range targets {
		k, _, err := absent(sql.Exec(ctx, tx, getKey, ofKey{t.String()}))
		if err != nil {
			return nil, err
		}
		take(k.Incident)
		for after := ""; ; {
			rows, err := sql.ExecList(ctx, tx, onOneOf, onEntity{t.String(), after})
			if err != nil {
				return nil, err
			}
			for _, r := range rows { // of open incidents alone: an end drops them
				take(r.Incident)
				after = r.Incident
			}
			if len(rows) < page {
				break
			}
		}
	}
	return out, nil
}

// landed records a change that a sender told of on each open incident that it touches.
func (r *row) landed(ctx context.Context, s signals.Stored) error {
	var on []string
	if err := r.in(ctx, func(tx sql.Tx) (err error) { on, err = touched(ctx, tx, s.Targets); return err }); err != nil {
		return err
	}
	for _, id := range on {
		if err := r.write(ctx, func(u *unit) error {
			x, err := u.hold(id)
			if err != nil || !x.Open {
				return err
			}
			if _, known, err := absent(exec(u, getChange, ofChange{id, "signal:" + s.ID})); known || err != nil {
				return err
			}
			if _, err := exec(u, putChange, changeRow{Incident: id, Ref: "signal:" + s.ID, At: u.now}); err != nil {
				return err
			}
			c := s.Change
			return u.recorded(x, fmt.Sprintf("A change landed on what the incident is about: %s %s at the revision %s is %s", line(c.Source, 100), line(c.App, 200), line(c.Revision, 100), c.Outcome),
				map[string]string{"signal": s.ID})
		}); err != nil {
			return err
		}
	}
	return nil
}

// recorded writes the line of a change that landed and counts it for the last answer.
func (u *unit) recorded(x *incidentRow, says string, detail map[string]string) error {
	uncovered, run, err := u.uncover(x, 0, 1)
	if err == nil {
		err = u.tell(x, incidents.TopicJoined, incidents.Entry{Text: says, Detail: detail}, func(e *incidents.Event) { e.Uncovered, e.Run = uncovered, run })
	}
	if err == nil {
		err = u.save(x)
	}
	return err
}

// follows subscribes to what is told of the changes that somebody asked for. The topics come each in
// their own order, so an event says which change to look at, and the ledger where it stands. The one
// thing that the ledger does not say yet is the end of a ticket, which it hears of as this row does.
func (r *row) follows(w *kernel.Context, ledger changes.Changes) error {
	for _, topic := range []string{changes.TopicApproved, changes.TopicApplied, changes.TopicVerdict, changes.TopicReturned} {
		if err := r.events.Subscribe(w, topic, func(ctx context.Context, e events.Event) error {
			var said changes.Event
			if err := json.Unmarshal(e.Payload, &said); err != nil {
				return fmt.Errorf("casefile: the event %s does not read: %w", e.ID, err)
			}
			c, err := ledger.Get(ctx, said.ChangeID)
			if errors.Is(err, changes.ErrUnknown) {
				return nil
			}
			if err != nil {
				return err
			}
			return r.stands(ctx, c)
		}); err != nil {
			return err
		}
	}
	for _, topic := range []string{approval.TopicRequested, approval.TopicDecided} {
		if err := r.events.Subscribe(w, topic, func(ctx context.Context, e events.Event) error {
			var said approval.Event
			if err := json.Unmarshal(e.Payload, &said); err != nil {
				return fmt.Errorf("casefile: the event %s does not read: %w", e.ID, err)
			}
			return r.ticket(ctx, ledger, topic, said)
		}); err != nil {
			return err
		}
	}
	return nil
}

// ticket looks at the changes that wait on a ticket, which names them by the digest of their plan. A
// ticket of something else than a change has none.
func (r *row) ticket(ctx context.Context, ledger changes.Changes, topic string, said approval.Event) error {
	ended := map[approval.State]changes.State{approval.Denied: changes.Denied, approval.Expired: changes.Expired}[said.State]
	if topic == approval.TopicDecided && (ended == "" || said.Reason == approval.ReasonWithdrawn) {
		return nil // a vote, an approval, or a request that was taken back, of which the ledger tells for each change
	}
	for after := ""; ; {
		list, err := ledger.List(ctx, changes.Filter{States: []changes.State{changes.Planned, changes.PendingApproval}, After: after, Limit: 100})
		if err != nil {
			return err
		}
		for _, c := range list {
			after = c.ID
			if digest := c.Plan.Digest(); hex.EncodeToString(digest[:]) != said.Digest {
				continue
			}
			c.State = cmp.Or(ended, changes.PendingApproval)
			if ended != "" {
				c.Reason = said.Reason
			}
			if err := r.stands(ctx, c); err != nil {
				return err
			}
		}
		if len(list) < 100 {
			break
		}
	}
	if ended == "" {
		return nil
	}
	// The ledger was faster: the incidents that waited on the ticket know its digest.
	var rows []changeRow
	if err := r.in(ctx, func(tx sql.Tx) (err error) {
		rows, err = sql.ExecList(ctx, tx, withDigest, ofDigest{said.Digest})
		return err
	}); err != nil {
		return err
	}
	for _, v := range rows {
		if v.State != string(changes.PendingApproval) {
			continue
		}
		c, err := ledger.Get(ctx, v.Ref)
		if err != nil && !errors.Is(err, changes.ErrUnknown) {
			return err
		}
		if err == nil && c.State == ended {
			if err := r.stands(ctx, c); err != nil {
				return err
			}
		}
	}
	return nil
}

// leads returns the state of an incident whose change stands at c, "" for a state of c that says
// nothing of it (05-c3-pillars.md sections 5.3 and 5.6).
func leads(c changes.Change) incidents.State {
	switch c.State {
	case changes.PendingApproval:
		return incidents.AwaitingApproval
	case changes.Approved, changes.Applying:
		return incidents.Remediating
	case changes.Applied, changes.Verifying:
		return incidents.Verifying
	case changes.Completed, changes.Denied, changes.Uncertain:
		return incidents.Open // and resolved, where its alerts have cleared
	case changes.Expired:
		return incidents.Escalated
	case changes.Failed:
		// Its rollback asks for an approval. One that cannot be undone, and a rollback that failed itself,
		// leave no fix.
		if c.Plan.Rollback == changes.Noop || c.Plan.RollbackOf != "" {
			return incidents.Escalated
		}
		return incidents.AwaitingApproval
	}
	return ""
}

// over reports whether nothing more comes of a change in the state.
func over(s changes.State) bool {
	return slices.Contains([]changes.State{changes.Completed, changes.Denied, changes.Expired, changes.Uncertain, changes.Failed}, s)
}

// stands brings each open incident that c touches to where c stands. An incident follows one change at
// a time, and then the one that still goes on. A rollback is a change of each incident of the change that
// it undoes too, one that has ended among them: Behind answers for it.
func (r *row) stands(ctx context.Context, c changes.Change) error {
	to := leads(c)
	if to == "" {
		return nil
	}
	var on []string
	if err := r.in(ctx, func(tx sql.Tx) (err error) {
		if on, err = touched(ctx, tx, []entity.Ref{c.Plan.Target}); err != nil || c.Plan.RollbackOf == "" {
			return err
		}
		undone, err := sql.ExecList(ctx, tx, withRef, ofRef{c.Plan.RollbackOf})
		for _, v := range undone {
			if !slices.Contains(on, v.Incident) {
				on = append(on, v.Incident)
			}
		}
		return err
	}); err != nil {
		return err
	}
	digest := c.Plan.Digest()
	for _, id := range on {
		if err := r.write(ctx, func(u *unit) error {
			x, err := u.hold(id)
			if err != nil {
				return err
			}
			was, known, err := absent(exec(u, getChange, ofChange{id, c.ID}))
			at := changeRow{id, c.ID, string(c.State), hex.EncodeToString(digest[:]), u.now}
			if err != nil || known && was.State == at.State && was.Digest == at.Digest || known && over(changes.State(was.State)) {
				return err
			}
			if _, err := exec(u, putChange, at); err != nil || !x.Open {
				return err
			}
			if err := u.follow(x, c, to); err != nil {
				return err
			}
			return u.save(x)
		}); err != nil {
			return fmt.Errorf("casefile: the change %s on the incident %s: %w", c.ID, id, err)
		}
	}
	return nil
}

// taken is what the job of a change that is taken back gets.
type taken struct {
	Change string `json:"change"`
	By     string `json:"by"`
	Why    string `json:"why"`
}

// withdraw leaves each change that waits on x to a job, which takes it back once this is committed: the
// ledger has a transaction of its own, and may be away. A change whose approval came meanwhile is among
// them, since nothing is written before its token.
func (u *unit) withdraw(x *incidentRow, by, why string) error {
	for _, s := range []changes.State{changes.PendingApproval, changes.Approved} {
		for after, more := "", true; more; {
			rows, err := sql.ExecList(u.ctx, u.tx, changesIn, inState{x.ID, string(s), after})
			if err != nil {
				return err
			}
			more = len(rows) == page
			for _, v := range rows {
				after = v.Ref
				payload, err := json.Marshal(taken{v.Ref, by, why})
				if err != nil {
					return err
				}
				if _, err := u.r.jobs.EnqueueTx(u.tx, jobs.Job{Kind: kindWithdraw, Payload: payload, MaxAttempts: killed}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// withdraws takes one change back. One whose token is out by now goes on: its verdict comes to the
// incident that has the alerts.
func (r *row) withdraws(ctx context.Context, ledger changes.Changes, j jobs.Job) error {
	var w taken
	if err := json.Unmarshal(j.Payload, &w); err != nil {
		return err
	}
	switch err := ledger.Withdraw(ctx, w.Change, w.By, w.Why); {
	case errors.Is(err, changes.ErrState):
		r.log.WarnContext(ctx, "a change goes on that waited on a merged incident, since its write had begun", "change", w.Change)
		return nil
	case !errors.Is(err, changes.ErrUnknown):
		return err
	}
	return nil // purged
}

// follow writes where c stands on the timeline of x and moves x with it, where x follows c.
func (u *unit) follow(x *incidentRow, c changes.Change, to incidents.State) error {
	says := fmt.Sprintf("The change %s, %s of %s, is %s", c.ID, c.Plan.Action, c.Plan.Target, c.State)
	if c.Plan.RollbackOf != "" {
		says = fmt.Sprintf("The rollback %s of the change %s is %s", c.ID, c.Plan.RollbackOf, c.State)
	}
	if c.Verdict != "" {
		says += ", with the verdict " + string(c.Verdict)
	}
	if c.Reason != "" {
		says += ": " + line(c.Reason, 1000)
	}
	l := incidents.Entry{Text: says, Detail: map[string]string{"change": c.ID, "state": string(c.State)}}
	event := func(*incidents.Event) {}
	if c.State == changes.Applied || c.State == changes.Verifying {
		uncovered, run, err := u.uncover(x, 0, 1)
		if err != nil {
			return err
		}
		event = func(e *incidents.Event) { e.Uncovered, e.Run = uncovered, run }
	}
	mine := x.Change == "" || x.Change == c.ID || x.Change == c.Plan.RollbackOf
	if !mine || !x.move(to) {
		l.Kind = incidents.KindChange
		_, err := u.line(x, l)
		return err
	}
	if to == incidents.Open {
		if on, err := u.goesOn(x); err != nil {
			return err
		} else if on { // the change is over, and the run is not
			x.State = string(incidents.Investigating)
		}
	}
	x.Change = c.ID
	if over(c.State) && to != incidents.AwaitingApproval {
		x.Change = ""
	}
	topic := incidents.TopicMoved
	if to == incidents.Escalated {
		topic = incidents.TopicEscalated
	}
	if err := u.tell(x, topic, l, event); err != nil {
		return err
	}
	if to == incidents.Open {
		if err := u.next(x); err != nil {
			return err
		}
	}
	return u.settle(x)
}

// next has x, whose change has ended, follow another one that goes on.
func (u *unit) next(x *incidentRow) error {
	rows, err := sql.ExecList(u.ctx, u.tx, changesOn, ofIncident{x.ID})
	if err != nil {
		return err
	}
	for _, v := range rows {
		s := changes.State(v.State)
		if to := leads(changes.Change{State: s}); s != "" && !over(s) && x.move(to) {
			x.Change = v.Ref
			_, err := u.line(x, incidents.Entry{Kind: incidents.KindChange, Text: fmt.Sprintf("The change %s is %s still", v.Ref, s), Detail: map[string]string{"change": v.Ref}})
			return err
		}
	}
	return nil
}
