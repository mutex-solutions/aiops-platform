// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

const (
	fallback   = time.Second // between two passes when no doorbell rings (03-c3-kernel.md:409)
	sweepEvery = time.Minute
	// resend is how long the relay takes a job that it enqueued to be there still. One that
	// was discarded after its last attempt is made again then, so no event is lost.
	resend = time.Minute
	// stalled is how long an event is the head before its job is brought forward, once: the
	// attempt that went on to it on another process may have ended with that process and left
	// the job on its claim. One that still runs keeps the event (work.After), and the first
	// retry of an event that failed is due by then.
	stalled    = time.Second
	maxBackoff = 10 * time.Second
)

// ring asks for a pass of the relay, once however often it is called before that pass.
func (r *row) ring() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// pause waits for d, and reports false when ctx ended first.
func pause(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// backoff is the wait after the nth failure in a row, from 0.
func backoff(n int) time.Duration { return min(time.Second<<min(n, 10), maxBackoff) }

// doorbell rings for each notification of a commit that emitted an event, on a connection
// of its own. A lost connection is made again, and rings once, since PostgreSQL repeats no
// notification.
func (r *row) doorbell(std context.Context) error {
	for failed := 0; ; failed++ {
		l, err := r.drv.Listen(std, events.Doorbell)
		if err == nil {
			failed = 0
			for err == nil {
				r.ring()
				_, err = l.WaitForNotification(std)
			}
			_ = l.Close(std) // it is lost, or the row unloads
		}
		if std.Err() != nil {
			return nil
		}
		wait := backoff(failed)
		r.log.Warn("the doorbell of the outbox is lost and is connected again", "in", wait, "error", err)
		if !pause(std, wait) {
			return nil
		}
	}
}

// relay makes a pass whenever it is asked to and at every fallback. No failure ends it.
func (r *row) relay(std context.Context) error {
	tick := time.NewTicker(fallback)
	defer tick.Stop()
	p := &pass{row: r, swept: time.Now(), failed: map[string]time.Time{}}
	for failed := 0; ; {
		select {
		case <-std.Done():
			return nil
		case <-tick.C:
		case <-r.wake:
		}
		begun := time.Now()
		err := p.run(std)
		// Emits that never stop ring at once after each pass, so a relay under load rests for
		// as long as it worked.
		wait := min(time.Since(begun), fallback)
		if err == nil {
			failed = 0
		} else if std.Err() == nil {
			wait = backoff(failed)
			failed++
			r.log.Warn("a pass of the outbox relay failed and runs again", "in", wait, "error", err)
		}
		if !pause(std, wait) {
			return nil
		}
	}
}

// pass is what the relay remembers between its passes.
type pass struct {
	*row
	swept  time.Time
	failed map[string]time.Time // by tenant, until when it is left alone
}

// sent is the last job that the relay enqueued for a subscription.
type sent struct {
	seq       int64
	since, at time.Time // when the event was first seen as the head, and the job last enqueued
	moved     bool      // the job was brought forward since
}

// head is the lowest event that a subscription has not acknowledged.
type head struct {
	Tenant, Subscription, Scope, Topic, Event string
	Seq                                       int64
}

// run is one pass. It registers the live subscribers of this process again, makes the
// subscriptions that are missing, and enqueues a job for the head of each subscription that
// has a live subscriber here. A subscriber on another process is that one's.
func (p *pass) run(ctx context.Context) error {
	now := time.Now()
	if now.Sub(p.swept) >= sweepEvery {
		p.swept = now
		if err := p.sweep(ctx); err != nil && ctx.Err() == nil { // which holds up no delivery
			p.log.Warn("the sweep of the outbox failed and runs again", "in", sweepEvery, "error", err)
		}
	}
	var live []topicKey
	err := p.holding(ctx, func(topicKey) bool { return true }, func(ctx context.Context, all []topicKey) error {
		if live = all; len(live) == 0 {
			return nil
		}
		return p.register(ctx, live)
	})
	switch {
	case errors.Is(err, errLeaves): // the next pass is for the others
		p.ring()
		return nil
	case err != nil:
		return err
	case len(live) == 0:
		return nil // as on a role whose rows only emit
	}
	for tenant, until := range p.failed {
		if now.After(until) {
			delete(p.failed, tenant)
		}
	}
	missing, err := collect[head](ctx, p.row, "SELECT tenant_id, '', scope, topic, '', 0::bigint FROM events_outbox.missing() ORDER BY tenant_id, scope, topic")
	if err != nil {
		return err
	}
	p.eachTenant(ctx, missing, p.subscribe)
	scopes, topics := split(live)
	due, err := collect[head](ctx, p.row, `SELECT tenant_id, subscription_id::text, scope, topic, event_id::text, seq
		FROM events_outbox.due($1, $2) ORDER BY tenant_id, subscription_id`, scopes, topics)
	if err != nil {
		return err
	}
	p.eachTenant(ctx, due, p.enqueue)
	return ctx.Err()
}

// collect runs a query of the relay over every tenant, under the maintenance role.
func collect[T any](ctx context.Context, r *row, query string, args ...any) (out []T, err error) {
	err = r.drv.Maintain(ctx, func(tx sql.Tx) error {
		rows, err := r.drv.Pgx(tx).Query(ctx, query, args...)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[T])
		return err
	})
	return out, err
}

// sweep drops the events older than the retention that no subscriber waits for.
func (p *pass) sweep(ctx context.Context) error {
	return p.drv.Maintain(ctx, func(tx sql.Tx) error {
		_, err := p.drv.Pgx(tx).Exec(ctx, "SELECT events_outbox.sweep(make_interval(secs => $1))", p.cfg.Retain.Seconds())
		return err
	})
}

// eachTenant calls fn for the rows of each tenant, which are together, under the handle of
// that tenant. A tenant that fails is left alone for a while and holds up no other.
func (p *pass) eachTenant(ctx context.Context, rows []head, fn func(context.Context, []head) error) {
	for len(rows) > 0 && ctx.Err() == nil {
		tenant := rows[0].Tenant
		n := slices.IndexFunc(rows, func(h head) bool { return h.Tenant != tenant })
		if n < 0 {
			n = len(rows)
		}
		of := rows[:n]
		rows = rows[n:]
		if _, wait := p.failed[tenant]; wait {
			continue
		}
		h, err := p.mint.Mint(tenant)
		if err == nil {
			err = within(tenants.With(ctx, h), func(ctx context.Context) error { return fn(ctx, of) })
		}
		if err != nil && ctx.Err() == nil {
			p.failed[tenant] = time.Now().Add(maxBackoff)
			p.log.Warn("the relay of the outbox leaves a tenant alone for a while", "tenant", tenant, "for", maxBackoff, "error", err)
		}
	}
}

// within bounds the work for one tenant, which may wait for a lock that another process holds.
func within(ctx context.Context, fn func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, maxBackoff)
	defer cancel()
	return fn(ctx)
}

// subscribe makes the subscriptions of one tenant that are missing. The function answers
// NULL for a scope that was purged since missing named it, and there is nothing to do then.
func (p *pass) subscribe(ctx context.Context, of []head) error {
	return p.drv.InTx(ctx, func(tx sql.Tx) error {
		for _, m := range of {
			var id *string
			if err := p.drv.Pgx(tx).QueryRow(ctx, "SELECT events_outbox.subscribe($1, $2)::text", m.Scope, m.Topic).Scan(&id); err != nil {
				return err
			}
		}
		return nil
	})
}

// enqueue makes the jobs of the heads of one tenant, in one transaction. The job of a head
// may be there already, waiting out a backoff or a snooze from before the subscriber came, or
// the claim of a process that has stopped: the first time that a subscriber has an event due,
// and once for an event that stays the head, the job is brought forward.
func (p *pass) enqueue(ctx context.Context, of []head) error {
	type job struct {
		head
		id          string
		to          *subscriber
		sent        sent // to be recorded
		first, move bool
	}
	var made []job
	p.mu.Lock()
	for _, h := range of {
		s := p.subscriber(h.Tenant, topicKey{h.Scope, h.Topic})
		if s == nil || s.running[h.Subscription] != nil {
			continue // the delivery that runs rings when it ends
		}
		last, known := s.sent[h.Subscription]
		same := known && last.seq == h.Seq
		stays := same && !last.moved && time.Since(last.since) >= stalled
		if same && !stays && time.Since(last.at) < resend {
			continue
		}
		next := sent{seq: h.Seq, since: time.Now(), at: time.Now()}
		if same {
			next.since, next.moved = last.since, last.moved
		}
		made = append(made, job{head: h, to: s, sent: next, first: !known, move: !known || stays})
	}
	p.mu.Unlock()
	if len(made) == 0 {
		return nil
	}
	if err := p.drv.InTx(ctx, func(tx sql.Tx) (err error) {
		for i, j := range made {
			if made[i].id, err = p.jobs.EnqueueTx(tx, work{Event: j.Event, Seq: j.Seq, Subscription: j.Subscription}.job(time.Time{})); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	var errs []error
	for _, j := range made {
		if j.move {
			err := p.jobs.Snooze(ctx, j.id, time.Now())
			runs := errors.Is(err, jobs.ErrRunning)
			switch {
			case errors.Is(err, jobs.ErrNotFound), runs && j.first:
				continue // it ends now, or has ended, and the next pass looks again
			case err != nil && !runs:
				errs = append(errs, fmt.Errorf("bring the job %s forward: %w", j.id, err))
				continue
			}
			j.sent.moved = true
		}
		p.mu.Lock()
		j.to.sent[j.Subscription] = j.sent
		p.mu.Unlock()
	}
	return errors.Join(errs...)
}
