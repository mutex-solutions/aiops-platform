// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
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
	// claimed is how long the job of an event waits that the attempt before it goes on to.
	// No other process delivers the event meanwhile, and one does if this one dies.
	claimed = time.Minute
	// again is the wait of an event that failed behind another, before its own first attempt,
	// and of one whose subscription is still at work.
	again = time.Second
	// A process with no live subscriber gives a job back at once for longer than the interval
	// at which another process looks for jobs, and then keeps it back, at first for twice as
	// long. A wait of any other length would leave the job to whichever process looks first
	// after it, which may be this one each time.
	offered  = 1200 * time.Millisecond
	withheld = 2 * offered
	longest  = 30 * time.Second
)

// work is the argument of a job. It names the event and the subscription, and no scope.
type work struct {
	Event        string    `json:"event_id"`
	Seq          int64     `json:"seq"`
	Subscription string    `json:"subscription"`
	Made         time.Time `json:"made"` // when the job was due for the first time
}

// job is the one job of the event for the subscription, for as long as it is not final.
func (w work) job(at time.Time) jobs.Job {
	if w.Made = at; at.IsZero() {
		w.Made = time.Now()
	}
	args, _ := json.Marshal(w) // a string, a number and a time of now always marshal
	return jobs.Job{Kind: deliverKind, Payload: args, Unique: w.Event + ":" + w.Subscription, RunAt: at, MaxAttempts: attempts}
}

// item is the lowest event that a subscription has not acknowledged, as its tenant sees it.
type item struct {
	topicKey
	event events.Event
}

// next reads the item of a subscription, and nil when it waits for none or is gone.
func (r *row) next(ctx context.Context, tx sql.Tx, subscription string) (*item, error) {
	var i item
	err := r.drv.Pgx(tx).QueryRow(ctx, `SELECT s.scope, s.topic, o.event_id::text, o.seq, o.payload
		FROM events_outbox.subscription s JOIN events_outbox.outbox o ON o.tenant_id = s.tenant_id AND o.topic = s.topic AND o.seq > s.acked_through
		WHERE s.id = $1 AND NOT EXISTS (SELECT 1 FROM events_outbox.ack a WHERE a.subscription_id = s.id AND a.seq = o.seq)
		ORDER BY o.seq LIMIT 1`, subscription).Scan(&i.scope, &i.topic, &i.event.ID, &i.event.Seq, &i.event.Payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	i.event.Topic = i.topic
	return &i, err
}

// deliver is the handler of a job, under the handle of its tenant. It calls the subscriber
// with the event of the job, acknowledges it, and goes on to the events behind it for a
// slice. A failure of the first is a failed attempt of the job; one of another is left to
// the job of that event.
func (r *row) deliver(ctx context.Context, j jobs.Job) error {
	var w work
	if err := json.Unmarshal(j.Payload, &w); err != nil {
		return fmt.Errorf("events-outbox: the argument of a deliver job: %w", err)
	}
	var i *item
	if err := r.drv.InTx(ctx, func(tx sql.Tx) (err error) { i, err = r.next(ctx, tx, w.Subscription); return err }); err != nil {
		return err
	}
	if i == nil || i.event.Seq != w.Seq {
		return nil // the subscription is gone, or another job delivered the event
	}
	s, run, end, wait := r.begin(ctx, w, i.topicKey)
	if s == nil {
		return jobs.SnoozeFor(wait)
	}
	defer end()
	id := "" // of the job of i, once it is not j
	for until := time.Now().Add(slice); i != nil; {
		on := time.Now().Before(until) && s.c.Std().Err() == nil && r.act.Std().Err() == nil
		err := call(run, s.h, i.event)
		var behind *item
		var next string
		if err == nil {
			behind, next, err = r.acknowledge(ctx, w.Subscription, i.event.Seq, on)
		}
		switch {
		case err != nil && id != "":
			r.log.Warn("an event was not delivered and is tried again", "event", i.event.ID, "topic", i.topic, "scope", i.scope, "error", err)
			r.settle(r.jobs.Snooze(ctx, id, time.Now().Add(again)))
			return nil
		case err != nil && s.c.Std().Err() != nil: // the subscriber unloads, which is no failure of its own
			return jobs.SnoozeFor(again)
		case err != nil:
			return err
		case id != "":
			r.settle(r.jobs.Cancel(ctx, id))
		}
		if i, id = behind, next; !on {
			break
		}
	}
	return nil
}

// settle logs a failure to move or to end the job of an event that is settled in the outbox
// already: that job runs later, and finds what is left to do.
func (r *row) settle(err error) {
	if err != nil && !errors.Is(err, jobs.ErrNotFound) && !errors.Is(err, jobs.ErrRunning) {
		r.log.Warn("a deliver job stays until its time", "error", err)
	}
}

// begin finds the live subscriber of k and holds it until end, with the context of its
// handler, which ends with ctx and with the unload of the subscriber. Without one it
// returns how long the job waits.
func (r *row) begin(ctx context.Context, w work, k topicKey) (s *subscriber, run context.Context, end func(), wait time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s = r.live[k]
	if s != nil && s.running[w.Subscription] != nil {
		// The attempt before it has just enqueued it and is about to end, or its delivery takes
		// longer than the claim. The unique key keeps this job, so a long wait would hold up
		// the subscription.
		return nil, nil, nil, again
	}
	var leave func()
	ok := s != nil
	if ok {
		leave, ok = s.c.Enter()
	}
	if !ok {
		return nil, nil, nil, elsewhere(time.Since(r.since), time.Since(w.Made))
	}
	run, cancel := context.WithCancel(ctx)
	if s.c.Std().Err() != nil {
		cancel() // the unload may have passed over this delivery
	}
	s.running[w.Subscription] = cancel
	return s, run, func() {
		cancel()
		r.mu.Lock()
		delete(s.running, w.Subscription)
		r.mu.Unlock()
		leave()
		r.ring() // the relay passed over the subscription
	}, 0
}

// elsewhere is how long a job waits whose subscriber lives on another process, or on none,
// given how long this row runs and how old the job is: nothing while the row offers such
// jobs, and otherwise until it does again. An old job is offered less often, since each round
// writes it several times.
func elsewhere(runs, age time.Duration) time.Duration {
	off := withheld
	for off < longest && age > 10*off {
		off *= 2
	}
	off = min(off, longest)
	if at := runs % (offered + off); at >= offered {
		return offered + off - at
	}
	return 0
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

// acknowledge settles an event for a subscription and enqueues the job of the event behind
// it, in one transaction. With on the caller goes on to that event, whose job waits. An
// event that was acknowledged already has no event behind it here: whoever did it goes on.
func (r *row) acknowledge(ctx context.Context, subscription string, seq int64, on bool) (behind *item, id string, err error) {
	err = r.drv.InTx(ctx, func(tx sql.Tx) error {
		var first bool
		if err := r.drv.Pgx(tx).QueryRow(ctx, "SELECT events_outbox.ack($1::uuid, $2)", subscription, seq).Scan(&first); err != nil || !first {
			return err
		}
		if behind, err = r.next(ctx, tx, subscription); err != nil || behind == nil {
			return err
		}
		var at time.Time
		if on {
			at = time.Now().Add(claimed)
		}
		id, err = r.jobs.EnqueueTx(tx, work{Event: behind.event.ID, Seq: behind.event.Seq, Subscription: subscription}.job(at))
		return err
	})
	return behind, id, err
}
