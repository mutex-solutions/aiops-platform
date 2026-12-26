// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// owes: what the provider of a page was not told yet. The end of a page includes its acknowledgement.
const owesAck, owesResolve = "ack", "resolve"

// ask is the payload of the job of a page.
type ask struct {
	Incident string `json:"incident"`
}

// heard takes an event of an incident. The event commits with the incident, and the job of the page is
// unique on it, so an incident that meets the threshold has a page, and one.
func (r *row) heard(ctx context.Context, e events.Event) error {
	var said incidents.Event
	if err := json.Unmarshal(e.Payload, &said); err != nil {
		return fmt.Errorf("paging: the event %s does not read: %w", e.ID, err)
	}
	if e.Topic == incidents.TopicResolved || e.Topic == incidents.TopicMerged {
		return r.in(ctx, func(u *unit) error { return u.ended(said.Incident) })
	}
	return r.in(ctx, func(u *unit) error {
		list, err := u.bindings()
		if err != nil {
			return err
		}
		b, _ := oncallproviders.For(list, said.Key)
		if !oncallproviders.Wants(e.Topic, said, cmp.Or(b.MinPriority, oncallproviders.DefaultPriority)) {
			return nil
		}
		return u.leaves(kindPage, said.Incident, patient, ask{said.Incident})
	})
}

// ended resolves the pages of an incident that has ended.
func (u *unit) ended(incident string) error {
	pages, err := sql.ExecList(u.ctx, u.tx, listPages, ofIncident{incident})
	if err != nil {
		return err
	}
	for _, p := range pages {
		p, err := exec(u, holdPage, pageHeld{p.Incident, p.Provider, u.now})
		if err != nil {
			return err
		}
		if p.Status == string(oncallproviders.Resolved) {
			continue
		}
		if p.Status != string(oncallproviders.Failed) { // the provider may have one of these too, and its answers were lost
			p.Status = string(oncallproviders.Resolved)
		}
		if err := u.owes(&p, owesResolve); err != nil {
			return err
		}
	}
	return nil
}

// owes writes p, whose provider is still to be told what. One that nobody was asked for yet owes nothing: the
// job of the page sees its status. An attempt that failed may have paged all the same.
func (u *unit) owes(p *pageRow, what string) error {
	p.Owes, p.Live, p.Looks = "", false, 0
	if what != "" && (p.Ref != "" || p.Attempts > 0) {
		p.Owes, p.Live = what, true
		if err := u.leaves(kindSettle, p.Incident+"/"+p.Provider, 1, *p); err != nil {
			return err
		}
	}
	_, err := exec(u, setPage, *p)
	return err
}

// work is one attempt of the job of a page.
func (r *row) work(ctx context.Context, job jobs.Job) error {
	var a ask
	if err := json.Unmarshal(job.Payload, &a); err != nil {
		return err
	}
	cases := r.cases.Load()
	if cases == nil {
		return jobs.SnoozeFor(oncallproviders.Reconcile)
	}
	in, err := (*cases).Get(ctx, a.Incident)
	if errors.Is(err, incidents.ErrNotFound) { // purged
		return nil
	}
	if err != nil {
		return err
	}
	p, err := r.first(ctx, in)
	if err != nil || p == nil {
		return err
	}
	if p.Status != string(oncallproviders.Pending) {
		if p.Ref != "" || p.Attempts > 0 || p.owed() == "" {
			return nil
		}
		// Another attempt made the row, and it may have ended with its process inside the call.
		return r.in(ctx, func(u *unit) error {
			now, err := exec(u, holdPage, pageHeld{p.Incident, p.Provider, u.now})
			if err != nil {
				return err
			}
			now.Attempts = max(now.Attempts, 1)
			return u.owes(&now, now.owed())
		})
	}
	// The incident may have ended since it was read, and its end found no page yet. One that ends from here on
	// finds the row.
	if in, err = (*cases).Get(ctx, a.Incident); err != nil && !errors.Is(err, incidents.ErrNotFound) {
		return err
	}
	if err != nil || in.State.Ended() {
		return r.in(ctx, func(u *unit) error { return u.ended(a.Incident) })
	}
	req := oncallproviders.PageRequest{IncidentID: in.ID, Policy: p.Policy, Key: in.Key.String(), Priority: in.Priority, Title: in.Priority + ": an incident on " + in.Key.String(), URL: r.link(in.ID)}
	var ref oncallproviders.PageRef
	failed := r.call(ctx, p.Provider, func(ctx context.Context, x oncallproviders.Provider) error {
		got, err := x.Page(ctx, &req)
		if err == nil {
			err = got.Check(req.IncidentID)
		}
		if err == nil {
			ref = *got
		}
		return err
	})
	if err := ctx.Err(); err != nil { // the row or the process is leaving: the attempt says nothing
		return err
	}
	return r.answered(ctx, *p, ref, failed)
}

// first returns the page of the incident, and makes it where there is none. It is nil for an incident
// that nobody is paged for, whose timeline says so.
func (r *row) first(ctx context.Context, in incidents.Record) (out *pageRow, err error) {
	var b oncallproviders.Binding
	var bound bool
	if err := r.in(ctx, func(u *unit) error {
		pages, err := sql.ExecList(ctx, u.tx, listPages, ofIncident{in.ID})
		if err != nil {
			return err
		}
		if len(pages) > 0 {
			out = &pages[0]
			return nil
		}
		list, err := u.bindings()
		b, bound = oncallproviders.For(list, in.Key)
		return err
	}); err != nil || out != nil || in.State.Ended() {
		return out, err
	}
	switch err := r.usable(ctx, b, bound); {
	case errors.Is(err, oncallproviders.ErrNoProvider):
		return nil, r.in(ctx, func(u *unit) error { return u.says(in.ID, oncallproviders.SaysNoProvider) })
	case errors.Is(err, oncallproviders.ErrNoPolicy):
		return nil, r.in(ctx, func(u *unit) error { return u.says(in.ID, oncallproviders.SaysNoPolicy) })
	case err != nil:
		return nil, err
	}
	p := pageRow{Incident: in.ID, Provider: b.Provider, Policy: b.Policy, Status: string(oncallproviders.Pending), Live: true, Key: in.Key.String(), Pillar: in.Pillar, Priority: in.Priority}
	err = r.in(ctx, func(u *unit) error {
		p.Asked, p.Held = u.now, u.now
		_, err := exec(u, addPage, p)
		return err
	})
	return &p, err
}

// answered writes what the provider said to the page.
func (r *row) answered(ctx context.Context, was pageRow, ref oncallproviders.PageRef, failed error) error {
	away := errors.Is(failed, errAway)
	over, tries := false, 0
	if err := r.in(ctx, func(u *unit) error {
		p, err := exec(u, holdPage, pageHeld{was.Incident, was.Provider, u.now})
		if err != nil {
			return err
		}
		if !away {
			p.Attempts++
		}
		tries = int(p.Attempts)
		pending := p.Status == string(oncallproviders.Pending)
		switch {
		case failed == nil:
			p.Ref, p.Sent = ref.Ref, &u.now
			if err := u.says(p.Incident, "One page is out by the provider "+p.Provider); err != nil {
				return err
			}
			if !pending { // somebody was faster: the incident ended, or a person acknowledged it
				return u.owes(&p, p.owed())
			}
			p.Status = string(oncallproviders.Sent)
		case !pending:
			over = true
			if !away { // it may be out, and the look for it may have come before it was
				return u.owes(&p, p.owed())
			}
		case !away && int(p.Attempts) >= r.cfg.Attempts:
			over = true
			p.Status, p.Live = string(oncallproviders.Failed), false
			e, err := p.event("", "")
			if err == nil {
				err = u.tells(oncallproviders.TopicFailed, e)
			}
			if err == nil {
				err = u.says(p.Incident, "The page has failed: the provider "+p.Provider+" did not accept it")
			}
			if err != nil {
				return err
			}
		default:
			if err := u.says(p.Incident, "The page is pending: the provider "+p.Provider+" does not accept it yet"); err != nil {
				return err
			}
		}
		_, err = exec(u, setPage, p)
		return err
	}); err != nil {
		return err
	}
	switch {
	case failed == nil:
		return nil
	case over:
		r.log.WarnContext(ctx, "a page was not accepted", "tenant", tenantOf(ctx), "incident", was.Incident, "provider", was.Provider, "error", failed)
		return nil
	case away:
		return jobs.SnoozeFor(r.cfg.Guard.Rest)
	}
	// Not the backoff of the queue, which grows to hours: whoever is on call hears of the incident within
	// a minute once the provider is well.
	r.log.WarnContext(ctx, "a page is not accepted yet and is asked for again", "tenant", tenantOf(ctx), "incident", was.Incident, "provider", was.Provider, "error", failed)
	return jobs.SnoozeFor(min(time.Second<<min(tries, 6), longest))
}

// longest is the longest wait between two attempts of a page.
const longest = time.Minute

// settles tells the provider of one page what it was not told yet. An attempt that fails is made up for
// by the next look.
func (r *row) settles(ctx context.Context, job jobs.Job) error {
	var p pageRow
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return err
	}
	return r.settle(ctx, p)
}

// settle is one such attempt. A page with no reference may not be there at all, and its policy may be none
// that the provider knows, so that one is given up after as many answers, and the timeline says so.
func (r *row) settle(ctx context.Context, was pageRow) error {
	var now pageRow
	var known bool
	if err := r.in(ctx, func(u *unit) (err error) {
		now, known, err = absent(exec(u, holdPage, pageHeld{was.Incident, was.Provider, u.now}))
		return err
	}); err != nil || !known || now.Owes == "" {
		return err
	}
	act := oncallproviders.PageAction{Page: now.ref(), Policy: now.Policy, By: now.By, Via: now.Via}
	told := false
	failed := r.call(ctx, now.Provider, func(ctx context.Context, x oncallproviders.Provider) error {
		told = true
		if now.Owes == owesAck {
			return x.Ack(ctx, &act)
		}
		return x.Resolve(ctx, &act)
	})
	gone := errors.Is(failed, oncallproviders.ErrGone)
	if gone {
		failed = nil
	}
	if failed != nil && (now.Ref != "" || !told || errors.Is(failed, errAway)) { // no answer of a provider that is away
		return failed
	}
	return errors.Join(failed, r.in(ctx, func(u *unit) error {
		p, err := exec(u, holdPage, pageHeld{was.Incident, was.Provider, u.now})
		if err != nil || p.Owes != now.Owes || p.Ref != now.Ref { // the incident ended meanwhile, or the answer came, and the next look says so
			return err
		}
		p.Looks++
		if gone { // a page that the provider has no more is over (ADR-055 decision 22)
			p.Status = string(oncallproviders.Resolved)
		}
		switch {
		case failed == nil:
			p.Owes, p.Live = "", false
		case int(p.Looks) >= 2*r.cfg.Attempts:
			p.Owes, p.Live = "", false
			err = u.says(p.Incident, "The provider "+p.Provider+" may still ask somebody: it could not be told what became of its page, and is asked no more")
		}
		if err == nil {
			_, err = exec(u, setPage, p)
		}
		return err
	}))
}

// acks writes that somebody acknowledged p, whose row the unit holds.
func (u *unit) acks(p *pageRow, by string, via oncallproviders.Via) error {
	p.Status, p.By, p.Via = string(oncallproviders.Acked), by, string(via)
	e, err := p.event(by, via)
	if err == nil {
		err = u.tells(oncallproviders.TopicAcked, e)
	}
	if err == nil {
		err = u.says(p.Incident, "The page is acknowledged by "+cmp.Or(by, "somebody")+", by the way of "+string(via))
	}
	return err
}

// reads asks the provider where one page stands, and writes what somebody did there.
func (r *row) reads(ctx context.Context, was pageRow) error {
	var got oncallproviders.PageStatus
	ref, ends := was.ref(), " ended the page"
	if err := r.call(ctx, was.Provider, func(ctx context.Context, x oncallproviders.Provider) error {
		st, err := x.Status(ctx, &ref)
		if err == nil {
			err = st.Check()
		}
		if err == nil {
			got = *st
		}
		return err
	}); errors.Is(err, oncallproviders.ErrGone) {
		got.State, ends = oncallproviders.PageResolved, " has the page no more"
	} else if err != nil {
		return err
	}
	if got.State == oncallproviders.PageOpen && (!got.Unanswered || was.Status == string(oncallproviders.Unacknowledged)) {
		return nil
	}
	return r.in(ctx, func(u *unit) error {
		p, err := exec(u, holdPage, pageHeld{was.Incident, was.Provider, u.now})
		if err != nil || p.Status != was.Status { // somebody was faster
			return err
		}
		switch got.State {
		case oncallproviders.PageAcked:
			p.Live = false
			err = u.acks(&p, got.By, oncallproviders.ViaProvider)
		case oncallproviders.PageResolved:
			p.Status, p.Live = string(oncallproviders.Resolved), false
			err = u.says(p.Incident, "The provider "+p.Provider+ends)
		default:
			p.Status = string(oncallproviders.Unacknowledged)
			var e oncallproviders.PageEvent
			if e, err = p.event("", ""); err == nil {
				err = u.tells(oncallproviders.TopicUnacknowledged, e)
			}
			if err == nil {
				err = u.says(p.Incident, "Nobody acknowledged the page, and the provider "+p.Provider+" asks nobody any more")
			}
		}
		if err == nil {
			_, err = exec(u, setPage, p)
		}
		return err
	})
}
