// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/jackc/pgx/v5"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// deliverKind is the one job kind of the row, in the queue class deliver
// (03-c3-kernel.md section 8.2).
const deliverKind = "deliver"

const (
	attempts = 25
	// slice is how long one attempt goes on from an event to those behind it. Each has a job
	// of its own, but a provider of jobs fetches a new one only after a while, at which a
	// subscription, whose events come one after the other, would fall behind its emitters.
	slice = 5 * time.Second
	// ahead is how many events an attempt goes on to at a time, and gather how long it calls the
	// subscriber with them before it acknowledges those that are through and ends their jobs, in
	// one transaction. With one for each event, each would wait for a flush of the log of the
	// database, at which a subscription on a slow disk falls behind its emitters. A process that
	// dies has at most those events delivered again. Where the acknowledgement before it took
	// long, as on a disk that slows down, a batch goes on for worth times as long: a bound of
	// its own would leave it with one event just there. So acknowledgements take at most about
	// a fifth of an attempt, and a handler that is slow beside them has each event acknowledged.
	ahead  = 10
	gather = 50 * time.Millisecond
	worth  = 4
	// claimed is how long the job of an event waits that another attempt goes on to. It names
	// that attempt, and waits on for as long as that runs.
	claimed = time.Minute
	// again is the wait of an event that failed behind another, before its own first attempt,
	// and of one whose subscription is still at work, here or on another process.
	again = time.Second
	// moment is how long a job has to run on another process to be taken for an attempt: a
	// process without the subscriber holds a job too, until the provider of jobs has written that
	// it gives it back, a quarter of a second or more on a slow disk.
	moment = 500 * time.Millisecond
	// A process with no live subscriber gives a job back at once for longer than the interval
	// at which another process looks for jobs, for which jobs-queue leaves it to the others, and
	// then keeps it back. A wait of any other length would leave the job to whichever process
	// looks first after it, which may be this one each time.
	offered  = 2 * time.Second
	withheld = 2400 * time.Millisecond
	longest  = 30 * time.Second
)

// work is the argument of a job. It names the event and the subscription, and no scope.
type work struct {
	Event        string    `json:"event_id"`
	Seq          int64     `json:"seq"`
	Subscription string    `json:"subscription"`
	Made         time.Time `json:"made"` // when the job was due for the first time
	// After holds the id of the job whose attempt goes on to the event, and those of the jobs of
	// the events in between, one of which takes over if that attempt ends early. None where no
	// attempt went on to it.
	After []string `json:"after,omitempty"`
}

// job is the one job of the event for the subscription, for as long as it is not final.
func (w work) job(at time.Time) jobs.Job {
	if w.Made = at; at.IsZero() {
		w.Made = time.Now()
	}
	args, _ := json.Marshal(w) // a string, a number and a time of now always marshal
	return jobs.Job{Kind: deliverKind, Payload: args, Unique: w.Event + ":" + w.Subscription, RunAt: at, MaxAttempts: attempts}
}

// item is an event that a subscription has not acknowledged, as its tenant sees it.
type item struct {
	topicKey
	event events.Event
	job   string // its id, "" for the job of the attempt itself
}

// next reads the lowest n items of a subscription, and none when it waits for none or is gone.
// As a plain join PostgreSQL would read every event that the sweep has not taken yet, or that
// waits, and so it may where n is a parameter, which a plan for any n takes for a large one.
func (r *row) next(ctx context.Context, tx sql.Tx, subscription string, n int) ([]item, error) {
	rows, err := r.drv.Pgx(tx).Query(ctx, fmt.Sprintf(`SELECT s.scope, s.topic, h.event_id::text, h.seq, h.payload
		FROM events_outbox.subscription s CROSS JOIN LATERAL (
			SELECT o.event_id, o.seq, o.payload FROM events_outbox.outbox o
			WHERE o.tenant_id = s.tenant_id AND o.topic = s.topic AND o.seq > s.acked_through
				AND NOT EXISTS (SELECT 1 FROM events_outbox.ack a WHERE a.subscription_id = s.id AND a.seq = o.seq)
			ORDER BY o.seq LIMIT %d) h
		WHERE s.id = $1 ORDER BY h.seq`, n), subscription)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (i item, err error) {
		err = row.Scan(&i.scope, &i.topic, &i.event.ID, &i.event.Seq, &i.event.Payload)
		i.event.Topic = i.topic
		return i, err
	})
}

// deliver is the handler of a job, under the handle of its tenant. It calls the subscriber
// with the event of the job, acknowledges it, and goes on to the events behind it for a
// slice. A failure of the first is a failed attempt of the job; one of another is left to
// the job of that event.
func (r *row) deliver(ctx context.Context, j jobs.Job) (failed error) {
	var w work
	if err := json.Unmarshal(j.Payload, &w); err != nil {
		return fmt.Errorf("events-outbox: the argument of a deliver job: %w", err)
	}
	var due []item
	look := func(ctx context.Context) error {
		return r.drv.InTx(ctx, func(tx sql.Tx) (err error) { due, err = r.next(ctx, tx, w.Subscription, 1); return err })
	}
	if err := look(ctx); err != nil {
		return err
	}
	if len(due) == 0 || due[0].event.Seq != w.Seq {
		return nil // the subscription is gone, or another job delivers the event
	}
	s, own, run, end, wait := r.begin(ctx, w, j.ID, due[0].topicKey)
	if s == nil {
		return jobs.SnoozeFor(wait)
	}
	defer func() { end(failed == nil) }()
	for _, id := range w.After {
		if on, err := r.runs(own, w.Subscription, id); err != nil {
			return err
		} else if on {
			return jobs.SnoozeFor(again)
		}
	}
	if len(w.After) > 0 { // the attempt before may have taken the event between the look and its end
		if err := look(own); err != nil {
			return err
		}
		if len(due) == 0 || due[0].event.Seq != w.Seq {
			return nil
		}
	}
	leaves := func() bool { return s.c.Std().Err() != nil }
	batch := gather
	for until := time.Now().Add(slice); len(due) > 0; {
		n, on, err := 0, true, error(nil)
		for begun := time.Now(); on && err == nil && n < len(due) && (n == 0 || time.Since(begun) < batch); {
			on = time.Now().Before(until) && !leaves() && r.act.Std().Err() == nil
			if err = call(run, s.h, due[n].event); err == nil {
				n++
			}
		}
		early, tried := n < len(due), 1 // the job of the next event waits out a claim, and what failed
		gone := r.act.Std().Err()
		if gone == nil && n > 0 {
			begun := time.Now()
			behind, lost := r.acknowledge(own, w.Subscription, due[:n], on && err == nil, j.ID)
			batch = max(gather, worth*time.Since(begun))
			if lost != nil {
				err, tried, gone = lost, n, r.act.Std().Err()
			} else {
				r.done.Record(ctx, float64(n), "ok")
				due = behind
			}
		}
		if gone != nil { // the row unloads, and what it still writes is refused
			r.done.Record(ctx, float64(max(n, 1)), "snoozed")
			if due[0].job != "" { // which waits out its claim, or until another process brings it forward
				return nil
			}
			return gone
		}
		if err != nil {
			outcome := "error"
			if leaves() {
				outcome = "snoozed"
			}
			r.done.Record(ctx, float64(tried), outcome)
		}
		switch {
		case err == nil && on:
		case len(due) == 0: // another attempt goes on
			return nil
		case err == nil:
			if early {
				r.move(own, s, w.Subscription, due[0].job, 0)
			}
			return nil
		case due[0].job != "":
			i := due[0]
			if !leaves() { // which is no failure of the subscriber
				r.log.Warn("an event was not delivered and is tried again", "event", i.event.ID, "topic", i.topic, "scope", i.scope, "error", err)
			}
			r.move(own, s, w.Subscription, i.job, again)
			return nil
		case leaves():
			return jobs.SnoozeFor(again)
		default:
			return err
		}
	}
	return nil
}

// move has the job id of the head of a subscription, which waits out a claim, run after d. When
// that fails, as in an outage, the relay moves the job once it reaches the database. That of a
// row which unloads is the next one's, which is no warning.
func (r *row) move(ctx context.Context, s *subscriber, subscription, id string, d time.Duration) {
	if err := r.jobs.Snooze(ctx, id, time.Now().Add(d)); err != nil && r.act.Std().Err() == nil && !errors.Is(err, jobs.ErrNotFound) && !errors.Is(err, jobs.ErrRunning) {
		r.log.Warn("a deliver job is left to the relay", "error", err)
		r.mu.Lock()
		delete(s.sent, subscription)
		r.mu.Unlock()
	}
}

// runs says whether another process runs an attempt of the job id: a job that waits is moved
// to now, which does no harm to one whose event is settled, and one that is final is not
// found. The job of a process that was killed runs until the provider of jobs gives it back.
// A job that a process holds for a moment is asked for again: to take it for an attempt would
// give the job of the caller back, which has to be found again, seconds later.
// The caller holds the subscription here, so no attempt of this process has the job: one that
// was done here has ended, though the provider of jobs may take a moment to write that.
func (r *row) runs(ctx context.Context, subscription, id string) (bool, error) {
	r.mu.Lock()
	ended := r.last[subscription] == id
	r.mu.Unlock()
	if ended {
		return false, nil
	}
	for until := time.Now().Add(moment); ; {
		err := r.jobs.Snooze(ctx, id, time.Now())
		switch {
		case err == nil, errors.Is(err, jobs.ErrNotFound):
			return false, nil
		case !errors.Is(err, jobs.ErrRunning):
			return false, err
		case time.Now().After(until) || !pause(ctx, moment/10):
			return true, nil
		}
	}
}

// begin finds the live subscriber of k and holds it until end, with the context of the
// attempt and that of its handler. Both end with ctx, and once the subscriber unloads: that of
// the handler at once, and that of the attempt, which writes how it went, after a grace. The
// caller tells end whether the job id is done. Without a subscriber it returns how long that
// job waits.
func (r *row) begin(ctx context.Context, w work, id string, k topicKey) (s *subscriber, own, run context.Context, end func(done bool), wait time.Duration) {
	h, _ := tenants.FromContext(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	s = r.subscriber(h.Tenant(), k)
	if s != nil && s.running[w.Subscription] != nil {
		// The attempt before it has just enqueued it and is about to end, or its delivery takes
		// longer than the claim. The unique key keeps this job, so a long wait would hold up
		// the subscription.
		return nil, ctx, nil, nil, again
	}
	var leave func()
	ok := s != nil
	if ok {
		leave, ok = s.c.Enter()
	}
	if !ok {
		return nil, ctx, nil, nil, r.elsewhere(time.Now(), id, w.Made)
	}
	own, stop := context.WithCancelCause(ctx)
	s.hold(&stop)
	run, cancel := context.WithCancel(events.Delivered(own))
	if s.c.Std().Err() != nil {
		cancel() // the unload may have passed over this delivery
	}
	s.running[w.Subscription] = cancel
	return s, own, run, func(done bool) {
		cancel()
		r.drop(s, &stop)
		stop(nil)
		r.mu.Lock()
		delete(s.running, w.Subscription)
		if done { // the job does not come back, here or elsewhere
			r.last[w.Subscription] = id
		}
		r.mu.Unlock()
		leave()
		r.ring() // the relay passed over the subscription
	}, 0
}

// elsewhere is how long the job id waits whose subscriber lives on another process, or on none:
// nothing while this process offers it, from when it first comes, and then until it offers it
// anew. One that comes long after an offer, or that a relay brought forward since it was kept
// back, is offered anew. An old job, given when it was made, is offered less often, since each
// round writes it several times. The mutex of the row is held.
func (r *row) elsewhere(now time.Time, id string, made time.Time) time.Duration {
	maps.DeleteFunc(r.offers, func(_ string, since time.Time) bool { return now.Sub(since) > 3*offered })
	since, again := r.offers[id]
	switch {
	case !again:
		r.offers[id] = now
		return 0
	case now.Sub(since) < offered:
		return 0
	}
	delete(r.offers, id)
	off := withheld
	for age := now.Sub(made); off < longest && age > 10*off; {
		off *= 2
	}
	return min(off, longest)
}

// call runs the handler of a subscriber. A panic is a failed delivery.
func call(ctx context.Context, h events.Handler, e events.Event) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("events-outbox: the handler of %q panicked: %v", e.Topic, p)
		}
	}()
	return h(ctx, e)
}

// acknowledge settles the events of done, which come one after the other, for a subscription,
// ends their jobs, and enqueues those of the events behind them, in one transaction. With on
// the caller, an attempt of the job by, goes on to those events, whose jobs wait. When one of
// done was acknowledged already there is none behind here: whoever did it goes on.
func (r *row) acknowledge(ctx context.Context, subscription string, done []item, on bool, by string) (behind []item, err error) {
	seqs := make([]int64, len(done))
	for i := range done {
		seqs[i] = done[i].event.Seq
	}
	err = r.drv.InTx(ctx, func(tx sql.Tx) error {
		var first bool
		if err := r.drv.Pgx(tx).QueryRow(ctx, "SELECT bool_and(events_outbox.ack($1::uuid, n)) FROM unnest($2::bigint[]) AS n", subscription, seqs).Scan(&first); err != nil || !first {
			return err
		}
		for _, i := range done {
			if i.job == "" {
				continue // the job by ends with its attempt
			}
			if err := r.jobs.CancelTx(tx, i.job); err != nil && !errors.Is(err, jobs.ErrNotFound) {
				return err
			}
		}
		n, at, after := 1, time.Time{}, []string(nil)
		if on {
			n, at, after = ahead, time.Now().Add(claimed), []string{by}
		}
		if behind, err = r.next(ctx, tx, subscription, n); err != nil {
			return err
		}
		for i, b := range behind {
			w := work{Event: b.event.ID, Seq: b.event.Seq, Subscription: subscription, After: after}
			if behind[i].job, err = r.jobs.EnqueueTx(tx, w.job(at)); err != nil {
				return err
			}
			after = append(after, behind[i].job)
		}
		return nil
	})
	return behind, err
}
