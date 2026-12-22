// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
)

// tokens is the state of one bucket, an entry of this row in kv under the tenant of the
// job. The entry expires a minute after the bucket is full again, so no entry is a full one.
type tokens struct {
	Left float64   `json:"left"`
	At   time.Time `json:"at"`
}

func bucketKey(kind string) string { return "bucket/" + kind }

// step refills a bucket of rate tokens a minute up to now, takes one, and returns 0, or
// the time until there is one.
func (t *tokens) step(rate int, now time.Time) time.Duration {
	full := float64(rate)
	t.Left = min(full, t.Left+max(0, now.Sub(t.At).Minutes())*full)
	if t.At.Before(now) {
		t.At = now
	}
	// A wait that ended leaves the bucket at one token but for a rounding error.
	if t.Left < 1-1e-6 {
		return time.Duration(math.Ceil((1 - t.Left) / full * float64(time.Minute)))
	}
	t.Left--
	return 0
}

// take takes a token for a job of kind and tenant. The lock in the database makes the
// processes of a site take turns, and is held on a connection of the pool of the row while
// kv works on its own, so no connection waits for a second one of its pool. A failure
// after the write loses one token, which the next minute gives back.
func (r *row) take(ctx context.Context, tenant, kind string) (wait time.Duration, err error) {
	switch rate := r.cfg.RatePerMinute; {
	case rate < 0:
		return 0, nil
	case rate == 0:
		return time.Minute, nil
	}
	// ponytail: one step at a time in a process; a lock for each tenant if it shows
	r.bucket.Lock()
	defer r.bucket.Unlock()
	pool, err := r.drv.Pool(ctx)
	if err != nil {
		return 0, err
	}
	name := bucketKey(kind)
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", name+" of "+tenant); err != nil {
			return err
		}
		now := r.clk.Now()
		t := tokens{Left: float64(r.cfg.RatePerMinute), At: now}
		if raw, ok, err := r.kv.Get(ctx, name); err != nil {
			return err
		} else if ok {
			if err := json.Unmarshal(raw, &t); err != nil {
				return err
			}
		}
		if wait = t.step(r.cfg.RatePerMinute, now); wait > 0 {
			return nil
		}
		raw, err := json.Marshal(t)
		if err != nil {
			return err
		}
		return r.kv.Set(ctx, name, raw, 2*time.Minute)
	})
	return wait, err
}
