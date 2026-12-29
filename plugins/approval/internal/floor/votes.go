// SPDX-License-Identifier: Apache-2.0

package floor

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// sweepAttempts is the bound of a sweep, which fails only while its stores are out of reach.
const sweepAttempts = 10_000

// said writes what tx did to t to the outbox and to the chain of its tenant, under one name, so the
// ticket, the event and the record commit together; the votes of void have a record each before it. The
// event is first: that is the order of the two locks (ADR-045). A ticket that ended is measured.
func (r *row) said(ctx context.Context, tx sql.Tx, topic, actor string, t approval.Ticket, more map[string]string, void ...string) error {
	payload, err := json.Marshal(t.Event())
	if err != nil {
		return err
	}
	if err := r.events.EmitTx(tx, events.Event{Topic: topic, Payload: payload}); err != nil {
		return err
	}
	if t.State != approval.Open {
		tx.AfterCommit(func() { r.waited.Record(ctx, max(0, r.now().Sub(t.Created).Seconds()), string(t.State)) })
	}
	if err := r.voided(tx, t, void); err != nil {
		return err
	}
	return r.audit.AppendTx(tx, audit.Record{Actor: actor, Action: topic, Object: t.ID, Detail: detail(t, more)})
}

func (r *row) voided(tx sql.Tx, t approval.Ticket, void []string) error {
	for _, who := range void {
		if err := r.audit.AppendTx(tx, audit.Record{Action: approval.ActionVoided, Object: t.ID, Detail: detail(t, map[string]string{"subject": who})}); err != nil {
			return err
		}
	}
	return nil
}

// waits says that t waits for votes, and has it swept when its time is over.
func (r *row) waits(ctx context.Context, tx sql.Tx, actor string, t approval.Ticket, void ...string) error {
	if _, err := r.jobs.EnqueueTx(tx, jobs.Job{Kind: SweepKind, Payload: []byte(t.Expires.Format(time.RFC3339Nano)), RunAt: t.Expires, MaxAttempts: sweepAttempts}); err != nil {
		return err
	}
	return r.said(ctx, tx, approval.TopicRequested, actor, t, nil, void...)
}

// ends puts a ticket that tx holds in the state, for the reason.
func (r *row) ends(ctx context.Context, tx sql.Tx, actor string, t approval.Ticket, state approval.State, reason string, void ...string) (approval.Ticket, error) {
	t.State, t.Reason = state, reason
	if err := set(ctx, tx, t, r.now()); err != nil {
		return t, err
	}
	return t, r.said(ctx, tx, approval.TopicDecided, actor, t, nil, void...)
}

// view is what the row provides.
type view struct{ r *row }

// errRaced is a write that failed, as it does where somebody else has just opened a ticket for the
// digest.
var errRaced = errors.New("approval: the ticket was not written")

func (v view) Request(ctx context.Context, q approval.Request) (approval.Ticket, error) {
	r := v.r
	_, leave, err := r.enter(ctx)
	if err != nil {
		return approval.Ticket{}, err
	}
	defer leave()
	if err := q.Check(); err != nil {
		return approval.Ticket{}, err
	}
	table, err := r.table(ctx)
	if err != nil {
		return approval.Ticket{}, err
	}
	now := r.now()
	t := approval.Ticket{ID: strings.ToLower(rand.Text()), Digest: q.Digest, ActionClass: q.ActionClass, Targets: slices.Clone(q.Targets), Requester: q.Requester, Warning: q.Warning, For: q.For, Asked: q.Tier, State: approval.Open, Created: now}
	verdict, reason, err := r.ask(ctx, t)
	if err != nil {
		return approval.Ticket{}, err
	}
	var rule approval.Tier
	t.Tier, rule = table.At(q.ActionClass, q.Tier, verdict == approval.Raise)
	t.Quorum, t.Expires = rule.Approvers, now.Add(rule.TTL)
	var out approval.Ticket
	open := func(tx sql.Tx) error {
		found, there, err := r.joins(ctx, tx, t, verdict, reason)
		if out = found; err != nil || there {
			return err
		}
		if out = t; verdict == approval.Deny {
			out.State, out.Reason = approval.Denied, reason
		}
		if err := add(ctx, tx, out); err != nil {
			return fmt.Errorf("%w: %w", errRaced, err)
		}
		if verdict == approval.Deny {
			return r.said(ctx, tx, approval.TopicDecided, q.Requester, out, nil)
		}
		return r.waits(ctx, tx, q.Requester, out)
	}
	if err = r.db.InTx(ctx, open); errors.Is(err, errRaced) {
		err = r.db.InTx(ctx, open)
	}
	if err != nil {
		return approval.Ticket{}, err
	}
	return out, nil
}

// opened holds the open ticket for the digest. there is false for none, and for one whose time is
// over, which it ends.
func (r *row) opened(ctx context.Context, tx sql.Tx, digest [32]byte, now time.Time) (at approval.Ticket, there bool, err error) {
	ids, err := sql.ExecList(ctx, tx, openTicket, ofDigest{string(approval.Open), digest[:]})
	if err != nil || len(ids) == 0 {
		return at, false, err
	}
	at, err = hold(ctx, tx, ids[0].ID, approval.Open, now)
	switch {
	case errors.Is(err, approval.ErrClosed): // it ended meanwhile
		return at, false, nil
	case err == nil && at.Over(now):
		_, err = r.ends(ctx, tx, "", at, approval.Expired, "")
		return at, false, err
	}
	return at, err == nil, err
}

// joins looks for an open ticket for the digest of t, which is the ticket of this request too: at
// the higher tier of the two, or denied where the gate denies now.
func (r *row) joins(ctx context.Context, tx sql.Tx, t approval.Ticket, verdict approval.Verdict, reason string) (approval.Ticket, bool, error) {
	now := r.now()
	at, there, err := r.opened(ctx, tx, t.Digest, now)
	switch {
	case err != nil || !there:
		return approval.Ticket{}, false, err
	case at.Requester != t.Requester:
		return approval.Ticket{}, false, approval.ErrTaken
	case verdict == approval.Deny:
		at, err = r.ends(ctx, tx, t.Requester, at, approval.Denied, reason)
	case t.Tier > at.Tier || t.Quorum > at.Quorum:
		at.Asked, at.Tier, at.Quorum = max(t.Asked, at.Asked), max(t.Tier, at.Tier), max(t.Quorum, at.Quorum)
		if err = set(ctx, tx, at, now); err == nil {
			err = r.said(ctx, tx, approval.TopicRequested, t.Requester, at, nil)
		}
	}
	return at, true, err
}

func (v view) Rule(ctx context.Context, t approval.Ticket) (approval.Tier, error) {
	_, leave, err := v.r.enter(ctx)
	if err != nil {
		return approval.Tier{}, err
	}
	defer leave()
	table, err := v.r.table(ctx)
	if err != nil {
		return approval.Tier{}, err
	}
	_, rule := table.At(t.ActionClass, t.Tier, false)
	rule.Roles = slices.Clone(rule.Roles)
	return rule, nil
}

func (v view) Decide(ctx context.Context, id string, by identities.Caller, vote approval.Vote, digest [32]byte, source string, read approval.Revision) (approval.Ticket, error) {
	r := v.r
	tenant, leave, err := r.enter(ctx)
	if err != nil {
		return approval.Ticket{}, err
	}
	defer leave()
	if err := approval.CheckVote(tenant, by, vote, source); err != nil {
		return approval.Ticket{}, err
	}
	table, err := r.table(ctx)
	if err != nil {
		return approval.Ticket{}, err
	}
	who := by.Subject()
	if err := r.may(ctx, who, nil); err != nil {
		return approval.Ticket{}, err
	}
	for { // each turn but the last has met a vote or a raise that came in between, of which a ticket takes few
		t, err := r.decide(ctx, table, id, who, vote, digest, source, read)
		if err == nil {
			return t, nil
		}
		if !errors.Is(err, errMoved) {
			return approval.Ticket{}, err
		}
	}
}

// errMoved is a ticket that has got votes or a tier since it was read.
var errMoved = errors.New("approval: the ticket has changed since it was read")

// decide is one attempt at the vote. The bindings and the gate are read before the transaction, which
// holds a connection. A role that goes in between is what Recheck is for. seen is the revision that the
// person read, "" for none.
func (r *row) decide(ctx context.Context, table approval.Table, id, who string, vote approval.Vote, digest [32]byte, source string, seen approval.Revision) (approval.Ticket, error) {
	t, err := view{r}.get(ctx, id)
	if err == nil {
		err = t.Admits(who, digest, r.now())
	}
	if err != nil {
		return approval.Ticket{}, err
	}
	verdict, reason := approval.Allow, ""
	if vote == approval.VoteApprove {
		if verdict, reason, err = r.ask(ctx, t); err != nil {
			return approval.Ticket{}, err
		}
	}
	tier, rule := table.At(t.ActionClass, t.Asked, verdict == approval.Raise)
	if tier < t.Tier {
		tier, rule = table.At(t.ActionClass, t.Tier, false)
	}
	if err := r.may(ctx, who, rule.Roles); err != nil {
		return approval.Ticket{}, err
	}
	// Who approved before a raise holds what the higher tier asks for, or does not count for it.
	read, gone := t, map[string]bool{}
	if len(rule.Roles) > 0 {
		if gone, err = r.gone(ctx, t, rule.Roles); err != nil {
			return approval.Ticket{}, err
		}
	}
	err = r.db.InTx(ctx, func(tx sql.Tx) (err error) {
		now := r.now()
		if t, err = hold(ctx, tx, id, approval.Open, now); err != nil {
			return err
		}
		if err := t.Admits(who, digest, now); err != nil {
			return err
		}
		// Nobody changes the ticket from here to the end of the transaction, so what counts is what was read.
		if seen != "" && t.Revision() != seen {
			return approval.ErrRevision
		}
		if t.Tier > tier || len(rule.Roles) > 0 && !slices.Equal(t.Approvers(), read.Approvers()) {
			return errMoved
		}
		t.Tier, t.Quorum = max(t.Tier, tier), max(t.Quorum, rule.Approvers)
		if verdict == approval.Deny {
			t, err = r.ends(ctx, tx, who, t, approval.Denied, reason)
			return err
		}
		d := approval.Decision{Subject: who, Vote: vote, Source: source, At: now}
		if err := put(ctx, tx, id, d); err != nil {
			return err
		}
		void, err := voids(ctx, tx, t, gone)
		if err != nil {
			return err
		}
		t.Decisions = append(slices.DeleteFunc(t.Decisions, func(old approval.Decision) bool { return old.Subject == who }), d)
		t.State = t.Settle()
		if err := set(ctx, tx, t, now); err != nil {
			return err
		}
		return r.said(ctx, tx, approval.TopicDecided, who, t, map[string]string{"vote": string(vote), "source": source}, void...)
	})
	if err != nil {
		return approval.Ticket{}, err
	}
	return t, nil
}

// gone are the people whose approval counts for t and who have no vote any more, or lack one of roles.
// They are behind their requests, so what their groups were last counts (ADR-071 decision 6).
func (r *row) gone(ctx context.Context, t approval.Ticket, roles []string) (map[string]bool, error) {
	gone := map[string]bool{}
	for _, who := range t.Approvers() {
		if err := r.may(tenants.LastSeen(ctx), who, roles); errors.Is(err, tenants.ErrDenied) {
			gone[who] = true
		} else if err != nil {
			return nil, err
		}
	}
	return gone, nil
}

// voids makes the votes of gone on t void, which tx holds, and returns whose they were.
func voids(ctx context.Context, tx sql.Tx, t approval.Ticket, gone map[string]bool) (void []string, err error) {
	for i, d := range t.Decisions {
		if gone[d.Subject] && !d.Void {
			t.Decisions[i].Void = true
			void = append(void, d.Subject)
			if err := put(ctx, tx, t.ID, t.Decisions[i]); err != nil {
				return nil, err
			}
		}
	}
	return void, nil
}

// recheckTries is how often Recheck begins again because the ticket went to another state while the
// bindings were read, as a vote or another Recheck makes it.
const recheckTries = 5

func (v view) Recheck(ctx context.Context, id string) (approval.Ticket, error) {
	r := v.r
	_, leave, err := r.enter(ctx)
	if err != nil {
		return approval.Ticket{}, err
	}
	defer leave()
	table, err := r.table(ctx)
	if err != nil {
		return approval.Ticket{}, err
	}
	for range recheckTries {
		var t approval.Ticket
		if t, err = v.get(ctx, id); err == nil {
			t, err = r.recheck(ctx, table, t)
		}
		if err == nil {
			return t, nil
		}
		if !errors.Is(err, approval.ErrClosed) && !errors.Is(err, errRaced) {
			break
		}
	}
	return approval.Ticket{}, err
}

func (r *row) recheck(ctx context.Context, table approval.Table, t approval.Ticket) (approval.Ticket, error) {
	if t.State != approval.Open && t.State != approval.Approved {
		return t, nil
	}
	tier, rule := table.At(t.ActionClass, t.Tier, false)
	gone, err := r.gone(ctx, t, rule.Roles)
	if err != nil {
		return t, err
	}
	asks := t
	asks.Quorum = max(t.Quorum, rule.Approvers)
	if len(gone) == 0 && (t.State == approval.Open || asks.Holds()) {
		return t, nil
	}
	err = r.db.InTx(ctx, func(tx sql.Tx) error {
		now := r.now()
		at, err := hold(ctx, tx, t.ID, t.State, now)
		if err != nil {
			return err
		}
		at.Tier, at.Quorum = max(at.Tier, tier), max(at.Quorum, rule.Approvers)
		void, err := voids(ctx, tx, at, gone)
		if err != nil {
			return err
		}
		if at.State == approval.Open || at.Holds() {
			if t = at; len(void) == 0 && at.State == approval.Approved {
				return nil // somebody voted it whole meanwhile
			}
			if err := set(ctx, tx, at, now); err != nil {
				return err
			}
			return r.voided(tx, at, void)
		}
		if _, there, err := r.opened(ctx, tx, at.Digest, now); err != nil {
			return err
		} else if there { // one ticket of a plan is open at a time, and people vote on that one
			t, err = r.ends(ctx, tx, "", at, approval.Denied, approval.ReasonSuperseded, void...)
			return err
		}
		at.State, at.Expires = approval.Open, now.Add(rule.TTL)
		if err := set(ctx, tx, at, now); err != nil {
			return fmt.Errorf("%w: %w", errRaced, err)
		}
		t = at
		return r.waits(ctx, tx, "", at, void...)
	})
	return t, err
}

func (v view) Withdraw(ctx context.Context, id string) (t approval.Ticket, err error) {
	r := v.r
	_, leave, err := r.enter(ctx)
	if err != nil {
		return t, err
	}
	defer leave()
	err = r.db.InTx(ctx, func(tx sql.Tx) (err error) {
		if t, err = hold(ctx, tx, id, approval.Open, r.now()); errors.Is(err, approval.ErrClosed) {
			t, err = load(ctx, tx, id) // it ended before, or there is none
			return err
		}
		if err == nil {
			t, err = r.ends(ctx, tx, "", t, approval.Denied, approval.ReasonWithdrawn)
		}
		return err
	})
	if err != nil {
		return approval.Ticket{}, err
	}
	return t, nil
}

func (v view) get(ctx context.Context, id string) (t approval.Ticket, err error) {
	err = v.r.db.InTx(ctx, func(tx sql.Tx) (err error) { t, err = load(ctx, tx, id); return err })
	return t, err
}

func (v view) Get(ctx context.Context, id string) (approval.Ticket, error) {
	_, leave, err := v.r.enter(ctx)
	if err != nil {
		return approval.Ticket{}, err
	}
	defer leave()
	return v.get(ctx, id)
}

func (v view) List(ctx context.Context, state approval.State) (out []approval.Ticket, err error) {
	_, leave, err := v.r.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	err = v.r.db.InTx(ctx, func(tx sql.Tx) error {
		var held []record
		if state == "" {
			held, err = sql.ExecList(ctx, tx, allTickets, none{})
		} else {
			held, err = sql.ExecList(ctx, tx, someTickets, ofState{string(state)})
		}
		for _, x := range held {
			t, bad := x.read()
			if bad != nil {
				return bad
			}
			out = append(out, t)
		}
		return err
	})
	return out, err
}

// sweep denies each ticket of the tenant whose time is over. The job comes at the end of the time of
// one ticket, and takes the others that are overdue with it.
func (r *row) sweep(ctx context.Context, j jobs.Job) error {
	for {
		var ids []ofID
		now := r.now()
		if err := r.db.InTx(ctx, func(tx sql.Tx) (err error) {
			ids, err = sql.ExecList(ctx, tx, overdue, before{string(approval.Open), now})
			return err
		}); err != nil {
			return err
		}
		var errs []error
		for _, x := range ids {
			errs = append(errs, r.db.InTx(ctx, func(tx sql.Tx) error {
				t, err := hold(ctx, tx, x.ID, approval.Open, now)
				if errors.Is(err, approval.ErrClosed) || err == nil && !t.Over(now) {
					return nil // somebody else ended it
				}
				if err == nil {
					_, err = r.ends(ctx, tx, "", t, approval.Expired, "")
				}
				return err
			}))
		}
		if err := errors.Join(errs...); err != nil {
			return err
		}
		if len(ids) < sweepPage {
			break
		}
	}
	if due, err := time.Parse(time.RFC3339Nano, string(j.Payload)); err == nil && r.now().Before(due) {
		return jobs.SnoozeFor(due.Sub(r.now())) // the queue is ahead of the clock
	}
	return nil
}
