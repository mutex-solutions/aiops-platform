// SPDX-License-Identifier: Apache-2.0

package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// attempts is the bound of a job, which snoozes while it waits and fails only while its stores are
// out of reach.
const attempts = 10_000

// unit is one transaction on the ledger. The changes that it moves are locked one after the other,
// a rollback before the change that it undoes, and its events and then its records are written at the
// end: the outbox and the chain of a tenant have one writer at a time, and every row takes the two in
// this order (ADR-045).
type unit struct {
	r       *row
	ctx     context.Context
	tx      sql.Tx
	foreign bool     // the reasons are the words of an executor, which stay out of the audit chain
	asks    []string // the changes whose approval is to be asked for once this is committed
	events  []events.Event
	records []audit.Record
}

// write runs fn in one transaction and then asks for the approvals that it left to ask for. One that
// cannot be asked for now is left to its job.
func (r *row) write(ctx context.Context, fn func(*unit) error) error {
	var asks []string
	if err := r.db.InTx(ctx, func(tx sql.Tx) error {
		u := &unit{r: r, ctx: ctx, tx: tx}
		if err := fn(u); err != nil {
			return err
		}
		for _, e := range u.events {
			if err := r.events.EmitTx(tx, e); err != nil {
				return err
			}
		}
		for _, x := range u.records {
			if err := r.audit.AppendTx(tx, x); err != nil {
				return err
			}
		}
		asks = u.asks
		return nil
	}); err != nil {
		return err
	}
	for _, id := range asks {
		if err := r.ask(ctx, id); err != nil {
			r.log.Debug("the approval of a change cannot be asked for yet, and its job asks again", "change", id, "error", err)
		}
	}
	return nil
}

// hold is load for a change that nobody else moves before the end of the transaction.
func (u *unit) hold(id string) (held, error) {
	x, err := sql.Exec(u.ctx, u.tx, holdChange, touched{id, u.r.now()})
	return read(u.ctx, u.tx, id, x, err)
}

// step is the one place where a change gets another state (03-c3-kernel.md section 8.4).
func (c *held) step(to changes.State, reason string, now time.Time) error {
	if !c.State.To(to) {
		return fmt.Errorf("%w: it is %s and does not become %s", changes.ErrState, c.State, to)
	}
	// An executor says why in whatever bytes it has, and the store takes text.
	c.State, c.Reason, c.Updated = to, strings.ReplaceAll(strings.ToValidUTF8(reason, "\uFFFD"), "\x00", "\uFFFD"), now
	if to != changes.Applying {
		c.token = ""
	}
	return nil
}

// topic is that of the outbox event that reports a move to the state, "" for none. An end with no
// verdict, of an apply that failed, is told under the topic of the verdicts too.
func (c *held) topic(from changes.State) string {
	switch c.State {
	case changes.Approved:
		return changes.TopicApproved
	case changes.Applied:
		return changes.TopicApplied
	case changes.Completed, changes.Failed, changes.Uncertain:
		return changes.TopicVerdict
	case changes.PendingApproval:
		if from != changes.Planned {
			return changes.TopicReturned
		}
	case changes.Denied, changes.Expired:
		if c.back || c.ticket == "" { // there is no ticket whose event says so
			return changes.TopicVerdict
		}
	}
	return ""
}

// move takes c, which the unit holds, to another state, with its record and its event, and the
// change that it undoes with it.
func (u *unit) move(c *held, to changes.State, reason, actor string) error {
	return u.moveSince(c, to, reason, actor, u.r.now())
}

// moveSince is move for a state that began at since.
func (u *unit) moveSince(c *held, to changes.State, reason, actor string, since time.Time) error {
	from := c.State
	if err := c.step(to, reason, since); err != nil {
		return err
	}
	if err := u.set(c); err != nil {
		return err
	}
	var err error
	switch { // what a call writes is a candidate from its start on, and one that wrote nothing is none
	case to == changes.Applying:
		err = lands(u.ctx, u.tx, c.ID, false, []entity.Ref{c.Plan.Target}, c.Updated)
	case from == changes.Applying && to == changes.PendingApproval:
		err = left(u.ctx, u.tx, c.ID, []entity.Ref{c.Plan.Target})
	}
	if err != nil {
		return err
	}
	if err := u.say(*c, c.topic(from), actor); err != nil {
		return err
	}
	return u.follow(c)
}

func (u *unit) set(c *held) error {
	x, err := c.write(u.ctx, u.tx)
	if err == nil {
		_, err = sql.Exec(u.ctx, u.tx, setChange, x)
	}
	return err
}

// say has the state of c written to the chain and, under topic, to the outbox. A record holds ids
// and digests: what is written is in the ledger.
func (u *unit) say(c held, topic, actor string) error {
	digest := c.Plan.Digest()
	detail := map[string]string{"digest": hex.EncodeToString(digest[:]), "state": string(c.State), "tier": fmt.Sprint(c.Tier)}
	for k, v := range map[string]string{"approval": c.ticket, "rollbackOf": c.Plan.RollbackOf, "verdict": string(c.Verdict), "reason": c.Reason} {
		if v != "" && !(k == "reason" && u.foreign) {
			detail[k] = v
		}
	}
	u.records = append(u.records, audit.Record{Actor: actor, Action: "change." + string(c.State), Object: c.ID, Detail: detail})
	if topic == "" {
		return nil
	}
	payload, err := json.Marshal(c.Event())
	u.events = append(u.events, events.Event{Topic: topic, Payload: payload})
	return err
}

// follow moves the change that c undoes: it is rolling_back with the approval of c, rolled_back
// once c completes, and failed again where c does not.
func (u *unit) follow(c *held) error {
	if c.Plan.RollbackOf == "" {
		return nil
	}
	var to changes.State
	reason := ""
	switch c.State {
	case changes.Approved:
		to = changes.RollingBack
	case changes.Completed:
		to = changes.RolledBack
	case changes.Denied, changes.Expired, changes.Failed, changes.Uncertain:
		to, reason = changes.Failed, "its rollback is "+string(c.State)
	default:
		return nil
	}
	of, err := u.hold(c.Plan.RollbackOf)
	if err != nil || !of.State.To(to) || to == changes.Failed && of.State != changes.RollingBack {
		return err
	}
	defer func(was bool) { u.foreign = was }(u.foreign)
	u.foreign = false
	return u.move(&of, to, reason, "")
}

// add writes a new change and asks for its approval.
func (u *unit) add(p changes.Plan, requester string, tier int) (held, error) {
	now := u.r.now()
	// The id begins with the time in microseconds, so the ids of a tenant are in the order of the
	// changes. It holds the letters and digits that every collation puts in one order.
	id := fmt.Sprintf("%013x", now.UnixMicro()) + strings.ToLower(rand.Text())
	c := held{ends: now, seen: now, Change: changes.Change{ID: id, Plan: p, State: changes.Planned, Requester: requester, Tier: tier, Created: now, Updated: now}}
	x, err := c.write(u.ctx, u.tx)
	if err == nil {
		_, err = sql.Exec(u.ctx, u.tx, addChange, x)
	}
	if err != nil {
		return c, err
	}
	return c, errors.Join(u.say(c, "", requester), u.later(id))
}

// denied writes a change that is over as it begins: the one that an executor refuses to plan, for the reason why.
// Nobody is asked for its approval.
func (r *row) denied(ctx context.Context, by identities.Caller, p changes.Plan, why string) (id string, err error) {
	h, leave, err := r.enter(ctx)
	defer leave()
	if err == nil && (by.Tenant() != h.Tenant() || by.Subject() == "") {
		err = changes.ErrCaller
	}
	if err != nil {
		return "", err
	}
	err = r.write(ctx, func(u *unit) error {
		c, err := u.add(p, by.Subject(), p.Tier)
		if err == nil {
			err = u.move(&c, changes.PendingApproval, "", "")
		}
		if err != nil {
			return err
		}
		id, u.foreign = c.ID, true
		return u.move(&c, changes.Denied, why, "")
	})
	return id, err
}

const (
	maxWords = 1000 // of a reason of an executor, in characters: a line of a timeline has as many
	withheld = "the reason is in the log of the server alone, since nothing scrubs it now"
)

// words is what an executor says of a refusal or a failure as the ledger keeps it and everybody who sees
// the change reads it: scrubbed of credentials and personal data, on one line and bounded. Where nothing scrubs
// it goes to the log. It is called before a transaction, since a scrub may read a secret.
func (r *row) words(ctx context.Context, why string) string {
	err := errors.New("no provider of pii is there")
	if p := r.pii.Load(); p != nil {
		var out string
		if out, err = (*p).Scrub(ctx, strings.ToValidUTF8(why, "\uFFFD")); err == nil {
			line := []rune(strings.Map(func(c rune) rune {
				switch {
				case unicode.IsSpace(c):
					return ' '
				case !unicode.IsPrint(c):
					return '\uFFFD'
				}
				return c
			}, out))
			if len(line) > maxWords {
				line = append(line[:maxWords], '…')
			}
			return string(line)
		}
	}
	r.log.WarnContext(ctx, "the reason of an executor stays out of the ledger, since nothing scrubs it", "reason", why, "error", err)
	return withheld
}

// later leaves the approval of a change to ask for, or to look at, to this process and to a job in case
// it does not come to it.
func (u *unit) later(id string) error {
	u.asks = append(u.asks, id)
	return u.job(AskKind, id, "", u.r.now().Add(askAgain))
}

// back returns c, whose dispatch or call stopped before anything was written, for approval. A ticket
// that is open again serves it, and else a new one does. Either is looked at after this: a vote may
// have ended the open one by now, whose event found c approved still.
func (u *unit) back(c *held, reason string, ticket string) error {
	c.ticket = ticket
	if err := u.later(c.ID); err != nil {
		return err
	}
	return u.move(c, changes.PendingApproval, reason, "")
}

// fail ends c as failed and starts the rollback policy: one that can be undone asks for that at its
// own tier, and any other waits for a person (03-c3-kernel.md section 10, A7).
func (u *unit) fail(c *held, reason string) error {
	if err := u.move(c, changes.Failed, reason, ""); err != nil {
		return err
	}
	if c.Plan.Rollback == changes.Noop || c.Plan.RollbackOf != "" {
		return nil
	}
	p := c.Plan.Clone()
	p.RollbackOf = c.ID
	_, err := u.add(p, c.Requester, c.Tier)
	return err
}

// conclude records the one verdict of c, which verification takes once.
func (u *unit) conclude(c *held, v changes.Verdict, reason string) error {
	if _, err := sql.Exec(u.ctx, u.tx, addVerdict, verdictRow{c.ID, string(v), reason, u.r.now()}); err != nil {
		return err
	}
	if c.Verdict = v; v == changes.VerdictFailed {
		return u.fail(c, "the target does not show the write")
	}
	return u.move(c, v.State(), reason, "")
}

// gone ends the call of token, on which nobody can report any more. Nothing says what it wrote, so
// the change is never applied again and nothing is rolled back.
func (r *row) gone(ctx context.Context, id, token string) error {
	defer r.open.drop(token)
	return r.write(ctx, func(u *unit) error {
		c, err := u.hold(id)
		if errors.Is(err, changes.ErrUnknown) {
			return nil // purged
		}
		if err != nil || c.State != changes.Applying || c.token != token {
			return err
		}
		return u.conclude(&c, changes.VerdictUncertain, changes.ExecutorLost)
	})
}

func request(c held) approval.Request {
	q := c.Request(c.Plan)
	return approval.Request{Digest: q.Digest, ActionClass: q.ActionClass, Targets: q.Targets, Tier: c.Tier, Requester: c.Requester, Warning: c.Plan.Warning(),
		For: approval.Matter{Kind: approval.ForChange, ID: c.ID}}
}

// unasked reports whether c waits for an approval that nobody was asked for yet.
func (c held) unasked() bool {
	return c.State == changes.Planned || c.State == changes.PendingApproval && c.ticket == ""
}

// ask has the change id wait on an approval: it asks for one where none is asked for yet, and then
// does what became of it, since a ticket that ended before the change had it was told to nobody. It may
// run any number of times, and picks up what a process that died left: the ticket of an open request is
// the same each time.
func (r *row) ask(ctx context.Context, id string) error {
	c, err := r.get(ctx, id)
	if err != nil {
		return err
	}
	if c.unasked() {
		t, err := r.approval.Request(ctx, request(c))
		if err != nil {
			return err
		}
		if err := r.write(ctx, func(u *unit) (err error) {
			if c, err = u.hold(id); err != nil || !c.unasked() {
				return err
			}
			if c.ticket = t.ID; c.State == changes.PendingApproval {
				return u.set(&c)
			}
			return u.move(&c, changes.PendingApproval, "", "")
		}); err != nil {
			return err
		}
	}
	switch c.State {
	case changes.Denied, changes.Expired:
		if c.ticket == "" {
			return r.orphan(ctx, c)
		}
		return r.frees(ctx, c.ticket)
	case changes.PendingApproval:
	default:
		return nil
	}
	t, err := r.approval.Get(ctx, c.ticket)
	if err != nil {
		return err
	}
	return r.settle(ctx, t)
}

// frees gives back a ticket whose change was denied, unless another change waits on it. One that ended,
// which is why a change is denied otherwise, stays as it is.
func (r *row) frees(ctx context.Context, ticket string) error {
	if ticket == "" {
		return nil
	}
	waits := false
	if err := r.db.InTx(ctx, func(tx sql.Tx) error {
		return onEach(ctx, tx, ticket, func(id string) error {
			c, err := load(ctx, tx, id)
			waits = waits || c.State == changes.PendingApproval
			return err
		})
	}); err != nil || waits {
		return err
	}
	if _, err := r.approval.Withdraw(ctx, ticket); !errors.Is(err, approval.ErrUnknown) {
		return err
	}
	return nil // purged
}

// orphan gives back the ticket of c that never got as far as the ledger: c ended, or the process did,
// between the request and the write of its id. The open one of a plan and a requester is one.
func (r *row) orphan(ctx context.Context, c held) error {
	open, err := r.approval.List(ctx, approval.Open)
	i := slices.IndexFunc(open, func(t approval.Ticket) bool { return t.Digest == c.Plan.Digest() && t.Requester == c.Requester })
	if err != nil || i < 0 {
		return err
	}
	return r.frees(ctx, open[i].ID)
}

// onEach does do for each change that has the ticket, the oldest first.
func onEach(ctx context.Context, tx sql.Tx, ticket string, do func(id string) error) error {
	for after, more := "", true; more; {
		ids, err := sql.ExecList(ctx, tx, listOnTicket, onTicket{ticket, after})
		if err != nil {
			return err
		}
		more = len(ids) == page
		for _, x := range ids {
			if err := do(x.ID); err != nil {
				return err
			}
			after = x.ID
		}
	}
	return nil
}

// closed is when the last approval that counts for t was given.
func closed(t approval.Ticket) (at time.Time) {
	for _, d := range t.Decisions {
		if d.Vote == approval.VoteApprove && !d.Void && d.At.After(at) {
			at = d.At
		}
	}
	return at
}

// settle does what the end of a ticket asks for. A denial and an end of its time are for every change
// of the plan that waits on it. An approval is for one, since every write needs its own: the oldest
// takes it, and the others ask again. So does a change that came to a ticket as that was taken back, which
// says nothing of the plan. It is approved since the vote, whose event may have waited for long:
// what the vote is worth ends with its age, whenever the ledger hears of it.
func (r *row) settle(ctx context.Context, t approval.Ticket) error {
	to, ended := map[approval.State]changes.State{approval.Approved: changes.Approved, approval.Denied: changes.Denied, approval.Expired: changes.Expired}[t.State]
	if !ended {
		return nil
	}
	return r.write(ctx, func(u *unit) error {
		since := u.r.now()
		if at := closed(t); to == changes.Approved && at.Before(since) { // and not since a time to come, where another clock is ahead
			since = at
		}
		var wait []held
		taken := false
		if err := onEach(u.ctx, u.tx, t.ID, func(id string) error {
			c, err := u.hold(id)
			switch {
			case err != nil || c.ticket != t.ID:
			case c.State == changes.PendingApproval:
				wait = append(wait, c)
			case c.State != changes.Denied && c.State != changes.Expired:
				taken = true
			}
			return err
		}); err != nil {
			return err
		}
		for i := range wait {
			c := &wait[i]
			var err error
			if to == changes.Approved && (taken || i > 0) || t.Reason == approval.ReasonWithdrawn {
				c.ticket, c.Updated = "", u.r.now() // from when on nobody is asked for it
				err = errors.Join(u.later(c.ID), u.set(c))
			} else {
				err = u.moveSince(c, to, t.Reason, "", since)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// job leaves work of a kind on a change, for the token of a call where there is one.
func (u *unit) job(kind, id, token string, at time.Time) error {
	payload, err := json.Marshal(work{id, token})
	if err != nil {
		return err
	}
	_, err = u.r.jobs.EnqueueTx(u.tx, jobs.Job{Kind: kind, Payload: payload, RunAt: at, MaxAttempts: attempts})
	return err
}

type work struct {
	Change string `json:"change"`
	Token  string `json:"token,omitempty"`
}
