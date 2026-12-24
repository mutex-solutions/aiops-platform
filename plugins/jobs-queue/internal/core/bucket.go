// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
)

// The entries of this row in kv, under the tenant that they are of. That of a bucket expires a
// minute after the bucket is full again, so no entry is a full one. That of a rate stays until
// the next Limit.
func bucketKey(kind string) string       { return "bucket/" + kind }
func rateKey(class sd.QueueClass) string { return "rate/" + string(class) }

// Limit keeps the rate where every process of the site reads it.
func (v *view) Limit(ctx context.Context, class sd.QueueClass, rate jobs.Rate) error {
	leave, err := v.r.enter()
	if err != nil {
		return err
	}
	defer leave()
	if _, err := handleOf(ctx); err != nil {
		return err
	}
	if err := jobs.CheckLimit(class, rate); err != nil {
		return err
	}
	if rate == jobs.DefaultRate {
		return v.r.kv.Delete(ctx, rateKey(class))
	}
	return v.r.kv.Set(ctx, rateKey(class), []byte(strconv.Itoa(int(rate))), 0)
}

// rate is that of the tenant of ctx for a class, or else that of the row config.
// ponytail: one read of kv for each start of a job; a copy of a second if it shows
func (r *row) rate(ctx context.Context, class sd.QueueClass) (jobs.Rate, error) {
	raw, ok, err := r.kv.Get(ctx, rateKey(class))
	if err != nil || !ok {
		return jobs.Rate(r.cfg.RatePerMinute), err
	}
	n, err := strconv.Atoi(string(raw))
	return jobs.Rate(n), err
}

// take takes a token for a job of kind and tenant, which is that of ctx. The lock in the
// database makes the processes of a site take turns, and is held on a connection of the pool
// of the row while kv works on its own, so no connection waits for a second one of its pool.
// A failure after the write loses one token, which the next minute gives back.
func (r *row) take(ctx context.Context, tenant string, class sd.QueueClass, kind string) (wait time.Duration, rate jobs.Rate, err error) {
	rate, err = r.rate(ctx, class)
	switch {
	case err != nil || rate < 0:
		return 0, rate, err
	case rate == 0:
		return time.Minute, 0, nil
	}
	// ponytail: one step at a time in a process; a lock for each tenant if it shows
	r.bucket.Lock()
	defer r.bucket.Unlock()
	pool, err := r.drv.Pool(ctx)
	if err != nil {
		return 0, rate, err
	}
	name := bucketKey(kind)
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", name+" of "+tenant); err != nil {
			return err
		}
		var b jobs.Bucket
		if raw, ok, err := r.kv.Get(ctx, name); err != nil {
			return err
		} else if ok {
			if err := json.Unmarshal(raw, &b); err != nil {
				return err
			}
		}
		if wait = b.Take(rate, r.clk.Now()); wait > 0 {
			return nil
		}
		raw, err := json.Marshal(b)
		if err != nil {
			return err
		}
		return r.kv.Set(ctx, name, raw, 2*time.Minute)
	})
	return wait, rate, err
}
