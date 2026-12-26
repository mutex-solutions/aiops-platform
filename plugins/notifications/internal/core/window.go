// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// held is a notice on its way, and what is stored of one that waits: it is scrubbed.
type held struct {
	N     notifiers.Notification `json:"n"`
	Key   string                 `json:"key"`   // the mark of its target and its dedupe key
	Place string                 `json:"place"` // the mark of its incident
	At    time.Time              `json:"at"`    // when it came
}

func (h held) sentAt() string { return "sent/" + h.Key }

// place names a window: it is the payload of the job that ends it.
type place struct {
	Target string `json:"target"`
	Place  string `json:"place"`
	ID     string `json:"id"` // of the window, so that a job ends no other
}

func (p place) window() string         { return "window/" + p.Target + "/" + p.Place }
func (p place) fold(key string) string { return "fold/" + p.Target + "/" + p.Place + "/" + key }

// window is the digest window of an incident on a target. It is there from the first notice until
// an end at which nothing was folded into it, and the one job of its id ends it each time.
type window struct {
	ID   string `json:"id"`
	Open bool   `json:"open"` // false after a failure: the next notice leaves at once
	// First is the notice that opened the window. Its call may still run, or have ended with its
	// process. With Partly it has ended at an address that does not take the message, while others may
	// have it (notifiers.ErrAddress): its repeat goes to the notifier, and every other notice folds.
	First  string   `json:"first,omitempty"`
	Partly bool     `json:"partly,omitempty"`
	Folded []string `json:"folded,omitempty"` // the keys of the notices since then, each kept in an entry of its own
	// Batch are the notices of the digest that is due, which stays as it is until it is delivered,
	// Since when it became due, and Slot its place in the pace of the target.
	Batch []string  `json:"batch,omitempty"`
	Since time.Time `json:"since,omitzero"`
	Slot  time.Time `json:"slot,omitzero"`
}

func (w window) holds(key string) bool {
	return slices.Contains(w.Folded, key) || slices.Contains(w.Batch, key)
}

// lock runs fn in a transaction that has the windows and the pace of the target for itself, in
// every process of the site.
func (d *dispatcher) lock(ctx context.Context, name string, fn func(sql.Tx) error) error {
	done, err := d.targets.Take(ctx, tenantOf(ctx)+"/"+name)
	if err != nil {
		return err
	}
	defer done()
	return d.db.InTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, takeTurn, turn{name, d.clk.Now()}); err != nil {
			return err
		}
		return fn(tx)
	})
}

// reserve takes the next place in the pace of a target, under its lock.
func (d *dispatcher) reserve(ctx context.Context, tx sql.Tx, name string, now time.Time) (slot time.Time, err error) {
	next, _, err := read[time.Time](ctx, d.kv, "pace/"+name)
	if err != nil {
		return slot, err
	}
	if slot = now; next.After(now) {
		slot = next
	}
	return slot, write(tx, d.kv, "pace/"+name, slot.Add(d.gap), slot.Add(d.gap+time.Minute).Sub(now))
}

// notice sends m if it is the first of its window, and else folds it.
func (d *dispatcher) notice(ctx context.Context, e tenants.Entry[target], m held) (id string, err error) {
	at := place{Target: m.N.Target, Place: m.Place}
	first, slot := false, time.Time{}
	if err := d.lock(ctx, at.Target, func(tx sql.Tx) error {
		var known bool
		if id, known, err = read[string](ctx, d.kv, m.sentAt()); err != nil || known { // by a digest, while a listener had it
			return err
		}
		w, _, err := read[window](ctx, d.kv, at.window())
		if err != nil || w.holds(m.Key) {
			return err
		}
		now := d.clk.Now()
		ends := now.Add(d.digest)
		if !w.Open || w.Partly && w.First == m.Key {
			if slot, err = d.reserve(ctx, tx, at.Target, now); err != nil {
				return err
			}
			if w.Open, w.ID = true, cmp.Or(w.ID, rand.Text()); slot.Sub(now) <= patience {
				first, w.First, w.Partly = true, m.Key, false
			} else { // the pace is taken for longer than a call may wait: the job of the window sends it
				w.Slot, ends = slot, slot.Add(-patience)
			}
		}
		if !first {
			w.Folded = append(w.Folded, m.Key)
			if err := write(tx, d.kv, at.fold(m.Key), m, 0); err != nil {
				return err
			}
		}
		if err := write(tx, d.kv, at.window(), w, 0); err != nil {
			return err
		}
		// For each notice, so that a window whose job was lost gets another one.
		at.ID = w.ID
		payload, err := json.Marshal(at)
		if err != nil {
			return err
		}
		_, err = d.jobs.EnqueueTx(tx, jobs.Job{Kind: kindDigest, Payload: payload, Unique: w.ID, RunAt: ends, MaxAttempts: attempts})
		return err
	}); err != nil {
		return "", err
	}
	if !first {
		return id, nil
	}
	if err = d.pause(ctx, slot); err == nil {
		id, err = d.send(ctx, e, m.N, m.Place, []string{m.Key}, nothing)
	}
	if err != nil {
		d.reopen(ctx, at, m.Key, errors.Is(err, notifiers.ErrAddress))
		return "", err
	}
	return id, nil
}

// pause waits for a place in the pace.
func (d *dispatcher) pause(ctx context.Context, until time.Time) error {
	wait := until.Sub(d.clk.Now())
	if wait <= 0 {
		return ctx.Err()
	}
	t, err := d.clk.After(d.act, wait)
	if err != nil {
		return err
	}
	defer t.Stop()
	select {
	case <-t.C():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-d.act.Std().Done():
		return kernel.ErrInactive
	}
}

// reopen lets the next notice of a place be the first, since the one with key did not leave. Where that
// fails too, the notices fold until the window ends. One that left partly is still the first, or each
// notice behind it would reach at once everybody who has it.
func (d *dispatcher) reopen(ctx context.Context, at place, key string, partly bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), late)
	defer cancel()
	if err := d.lock(ctx, at.Target, func(tx sql.Tx) error {
		w, _, err := read[window](ctx, d.kv, at.window())
		if err != nil || w.ID != at.ID || w.First != key {
			return err
		}
		if w.Partly = partly; partly {
			return write(tx, d.kv, at.window(), w, 0)
		}
		if w.Open, w.First = false, ""; len(w.Folded)+len(w.Batch) == 0 {
			return d.kv.DeleteTx(tx, at.window())
		}
		return write(tx, d.kv, at.window(), w, 0)
	}); err != nil {
		d.log.Warn("the window of a notice that failed stays open", "tenant", tenantOf(ctx), "target", at.Target, "error", err)
	}
}

// end is the job of a window: what was folded into it leaves as one message, which opens the next
// window. With nothing folded the window is over.
func (d *dispatcher) end(ctx context.Context, j jobs.Job) error {
	var at place
	if err := json.Unmarshal(j.Payload, &at); err != nil {
		d.log.Error("a job names no digest window and is dropped", "error", err)
		return nil
	}
	var w window
	err := d.lock(ctx, at.Target, func(tx sql.Tx) (err error) {
		if w, _, err = read[window](ctx, d.kv, at.window()); err != nil || w.ID != at.ID {
			w = window{}
			return err
		}
		if len(w.Batch) == 0 {
			if slices.Contains(w.Folded, w.First) { // it came again while its first call ran
				_, known, err := read[string](ctx, d.kv, held{Key: w.First}.sentAt())
				if err != nil {
					return err
				}
				if known {
					w.Folded = slices.DeleteFunc(w.Folded, func(key string) bool { return key == w.First })
					if err := d.kv.DeleteTx(tx, at.fold(w.First)); err != nil {
						return err
					}
				}
			}
			w.Batch, w.Folded, w.First, w.Partly, w.Since = w.Folded, nil, "", false, d.clk.Now()
		}
		if len(w.Batch) == 0 {
			return d.kv.DeleteTx(tx, at.window())
		}
		w.Open = true
		if now := d.clk.Now(); now.Sub(w.Slot) > patience { // it has none, or has missed it, and many that catch up would be a burst
			if w.Slot, err = d.reserve(ctx, tx, at.Target, now); err != nil {
				return err
			}
		}
		return write(tx, d.kv, at.window(), w, 0)
	})
	if err != nil {
		return d.retry(ctx, "the end of a digest window", at.Target, err)
	}
	if len(w.Batch) == 0 {
		return nil
	}
	if wait := w.Slot.Sub(d.clk.Now()); wait > patience {
		return jobs.SnoozeFor(wait - patience) // a job may start seconds late
	}
	n, err := d.compose(ctx, at, w.Batch)
	if err == nil {
		err = d.deliver(ctx, at, w, n)
	}
	if err == nil {
		return jobs.SnoozeFor(d.digest)
	}
	expired := ctx.Err() == nil && d.clk.Now().Sub(w.Since) > remember
	if expired {
		d.log.Error("a digest could not be delivered and is dropped", "tenant", tenantOf(ctx), "target", at.Target, "notices", len(w.Batch), "error", err)
		if failed := d.drop(ctx, n, len(w.Batch), "expired"); failed != nil {
			return d.retry(ctx, "the drop of a digest", at.Target, failed)
		}
	}
	// Behind a digest that left partly, or one that failed with its batch still due, notices fold.
	open := errors.Is(err, notifiers.ErrAddress) || len(w.Batch) > 0 && !expired
	if failed := d.lock(ctx, at.Target, func(tx sql.Tx) error { return d.settle(ctx, tx, at, w.Batch, expired, open) }); failed != nil {
		err = errors.Join(err, failed)
	} else if expired {
		return jobs.SnoozeFor(d.digest)
	}
	return d.retry(ctx, "a digest", at.Target, err)
}

// deliver sends the digest n of w, to the target as it is registered and enabled now.
func (d *dispatcher) deliver(ctx context.Context, at place, w window, n notifiers.Notification) error {
	e, err := d.find(ctx, at.Target, n.Class)
	if err == nil {
		err = d.pause(ctx, w.Slot)
	}
	if err == nil {
		_, err = d.send(ctx, e, n, at.Place, w.Batch, func(ctx context.Context, tx sql.Tx) error { return d.settle(ctx, tx, at, w.Batch, true, true) })
	}
	return err
}

// settle ends the turn of a digest, under the lock of its target. gone says that its notices are
// not to be sent any more, and open whether the window stays open behind it.
func (d *dispatcher) settle(ctx context.Context, tx sql.Tx, at place, batch []string, gone, open bool) error {
	w, _, err := read[window](ctx, d.kv, at.window())
	if err != nil || w.ID != at.ID {
		return err
	}
	w.Open, w.Slot = open, time.Time{}
	if gone {
		w.Batch = nil
		for _, key := range batch {
			if err := d.kv.DeleteTx(tx, at.fold(key)); err != nil {
				return err
			}
		}
	}
	return write(tx, d.kv, at.window(), w, 0)
}

// retry has a job look again after a digest interval. It uses no attempt, so nothing that it holds
// is lost with them.
func (d *dispatcher) retry(ctx context.Context, what, name string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err() // the row or the provider of jobs unloads, and the job runs again
	}
	d.log.Warn("a notice waits and is tried again", "what", what, "in", d.digest, "tenant", tenantOf(ctx), "target", name, "error", err)
	return jobs.SnoozeFor(d.digest)
}

// compose returns the message that stands for the notices of a batch. One notice is sent as it is. The most
// urgent of several come first, each with all that it says and with its actions, until the message is as long
// as a chat service takes; of the others it has the number.
func (d *dispatcher) compose(ctx context.Context, at place, batch []string) (notifiers.Notification, error) {
	n := notifiers.Notification{Target: at.Target} // which a record of its drop names, whatever fails here
	var all []held
	for _, key := range batch {
		m, found, err := read[held](ctx, d.kv, at.fold(key))
		if err != nil {
			return n, err
		}
		if !found {
			return n, fmt.Errorf("the notice %s is gone from kv", key)
		}
		all = append(all, m)
	}
	slices.SortStableFunc(all, func(a, b held) int {
		return cmp.Or(cmp.Compare(rank(a.N), rank(b.N)), strings.Compare(a.N.Severity, b.N.Severity))
	})
	n = all[0].N
	if len(all) == 1 {
		return n, nil
	}
	n.Kind, n.Title, n.Fields, n.Actions, n.Update = string(notifiers.Digest), fmt.Sprintf("%d more notices", len(all)), nil, nil, false
	var body strings.Builder
	var notices []notifiers.Notification
	keys, left := []string{string(notifiers.Digest)}, 0
	for i, m := range all {
		keys = append(keys, m.N.DedupeKey)
		n.Folded = append(n.Folded, m.N.Kind)
		notices = append(notices, m.N)
		text := strings.TrimSpace(m.N.Severity+" "+m.N.Title) + "\n"
		if m.N.Body != "" {
			text += m.N.Body + "\n"
		}
		for _, f := range m.N.Fields {
			text += f.Name + ": " + f.Value + "\n"
		}
		if left > 0 || i > 0 && body.Len()+len(text) > maxDigest {
			left++
			continue
		}
		body.WriteString(text + "\n")
	}
	if left > 0 {
		fmt.Fprintf(&body, "and %d more, of the same or a lower priority\n", left)
	}
	n.Actions = notifiers.Steps(notices...)
	n.Body, n.DedupeKey = strings.TrimSpace(body.String()), string(notifiers.Digest)+"-"+mark(keys...)
	return n, nil
}

// rank puts the notices with a priority first.
func rank(n notifiers.Notification) int {
	if n.Severity == "" {
		return 1
	}
	return 0
}

// later has a listener that delays m asked again after a digest interval.
func (d *dispatcher) later(ctx context.Context, m held) error {
	payload, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = d.jobs.Enqueue(ctx, jobs.Job{Kind: kindLater, Payload: payload, Unique: m.Key, RunAt: d.clk.Now().Add(d.digest), MaxAttempts: attempts})
	return err
}

// again is the job of a delayed notice: it goes the way of one that comes now.
func (d *dispatcher) again(ctx context.Context, j jobs.Job) error {
	var m held
	if err := json.Unmarshal(j.Payload, &m); err != nil {
		d.log.Error("a job holds no notice and is dropped", "error", err)
		return nil
	}
	done, err := d.messages.Take(ctx, tenantOf(ctx)+"/"+m.Key)
	if err != nil {
		return err
	}
	defer done()
	_, known, err := read[string](ctx, d.kv, m.sentAt())
	if known {
		return nil
	}
	verdict := notifiers.Allow
	var e tenants.Entry[target]
	if err == nil {
		e, err = d.find(ctx, m.N.Target, m.N.Class)
	}
	if err == nil {
		verdict, err = d.ask(ctx, m.N)
	}
	switch {
	case err == nil && verdict == notifiers.Drop:
		return nil
	case err == nil && verdict == notifiers.Allow:
		if _, err = d.notice(ctx, e, m); err == nil {
			return nil
		}
	}
	if ctx.Err() == nil && d.clk.Now().Sub(m.At) > remember {
		d.log.Error("a delayed notice could not be delivered and is dropped", "tenant", tenantOf(ctx), "target", m.N.Target, "error", err)
		if err = d.drop(ctx, m.N, 1, "expired"); err == nil {
			return nil
		}
	}
	if err == nil {
		return jobs.SnoozeFor(d.digest) // the listener delays it still
	}
	return d.retry(ctx, "a delayed notice", m.N.Target, err)
}
