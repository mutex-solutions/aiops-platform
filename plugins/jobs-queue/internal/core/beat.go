// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
)

const (
	// beatEvery is the pause between two signs of life of a client, and between two looks at
	// those of the others.
	beatEvery = 10 * time.Second
	// goneAfter is how long a client gives none before its jobs are given back. It is longer
	// than the unload of a row, whose client writes its last results then.
	goneAfter = time.Minute
)

// sign is the last sign of life of the client of a running job, "" for one that left none.
type sign struct{ Client, At string }

// watch adds the queues of the classes to the client, gives its signs of life until it has
// stopped, and gives back the jobs of each client that gives none. A killed process leaves its
// jobs running, and River's rescuer goes by the age of an attempt alone, which has to be longer
// than the longest one.
//
// The end of std stops the client: it fetches no more, waits for the handlers, whose contexts
// end after SoftStop, and writes their results. The kernel runs no disposer before this
// returns, so nothing is inserted after the last ask of Drained(). Only the results can
// outlast it: River tries each for up to a minute while the database is away, and the unload
// does not wait for that.
func (r *row) watch(std context.Context, pool *pgxpool.Pool, client *river.Client[pgx.Tx]) {
	tick := time.NewTicker(beatEvery)
	defer tick.Stop()
	ends, bound := std.Done(), beatEvery
	var stopped <-chan struct{}
	var over <-chan time.Time
	var w watcher
	var missing []string
	for _, class := range classes() { // for the jobs of any tenant, and of the platform
		missing = append(missing, queueOf(class, cohort), queueOf(class, ""))
	}
	for ctx := std; ; {
		var again <-chan time.Time
		for len(missing) > 0 && std.Err() == nil {
			name := missing[0]
			if err := r.add(std, client, name); err != nil {
				if again = time.After(time.Second); std.Err() == nil {
					r.log.Warn("a queue of the jobs did not start and is tried again", "queue", name, "error", err)
				}
				break
			}
			missing = missing[1:]
		}
		if err := r.look(ctx, bound, pool, client.ID(), &w); err != nil && std.Err() == nil {
			r.log.Warn("the clients of the jobs were not looked at and are again", "in", beatEvery, "error", err)
		}
		select {
		case <-tick.C:
		case <-again:
		case <-ends:
			ctx, bound, ends = context.WithoutCancel(std), time.Second, nil
			stopped, over = client.Stopped(), time.After(r.cfg.SoftStop+resultsStop)
		case <-stopped:
			return
		case <-over:
			r.log.Error("the database takes no results: a job whose attempt has just ended here stays running until another client gives it back", "after", goneAfter)
			return
		}
	}
}

// add has the queue join the client, unless the row unloads. Add and Remove wait for a lock that
// River's stop holds until the results are written, so end leaves the client alone meanwhile.
func (r *row) add(std context.Context, client *river.Client[pgx.Tx], name string) error {
	r.joins <- struct{}{}
	defer func() { <-r.joins }()
	if err := std.Err(); err != nil {
		return err
	}
	err := client.Queues().Add(name, river.QueueConfig{MaxWorkers: r.cfg.Workers})
	if err != nil && std.Err() == nil {
		_ = client.Queues().Remove(std, name) // which River has nevertheless
	}
	return err
}

// look is one sign of life and one look at the others, for no longer than bound.
func (r *row) look(ctx context.Context, bound time.Duration, pool *pgxpool.Pool, id string, w *watcher) error {
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	now, err := beat(ctx, pool, id)
	if err != nil {
		return err
	}
	dead := w.look(time.Now(), now)
	if len(dead) == 0 {
		return nil
	}
	r.log.Warn("a client of the jobs gives no sign of life, and its jobs are given back", "clients", dead)
	return r.giveBack(ctx, pool, dead)
}

// beat gives a sign of life of the client id, and reads that of each client with a running job.
func beat(ctx context.Context, pool *pgxpool.Pool, id string) (now []sign, err error) {
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO client_beat AS b (client, at) VALUES ($1, clock_timestamp()) ON CONFLICT (client) DO UPDATE SET at = excluded.at", id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM client_beat WHERE at < now() - interval '1 day'"); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT DISTINCT j.attempted_by[cardinality(j.attempted_by)], coalesce(b.at::text, '')
			FROM river_job j LEFT JOIN client_beat b ON b.client = j.attempted_by[cardinality(j.attempted_by)]
			WHERE j.state = 'running' AND cardinality(j.attempted_by) > 0`)
		if err != nil {
			return err
		}
		now, err = pgx.CollectRows(rows, pgx.RowToStructByPos[sign])
		return err
	})
	return now, err
}

// giveBack has River's rescuer, which looks every half minute on the leader, take the attempts
// of the clients for older than rescueAfter. River then counts them and retries or discards.
func (r *row) giveBack(ctx context.Context, pool *pgxpool.Pool, clients []string) error {
	_, err := pool.Exec(ctx, `UPDATE river_job SET attempted_at = attempted_at - make_interval(secs => $2)
		WHERE state = 'running' AND attempted_by[cardinality(attempted_by)] = ANY ($1) AND attempted_at > now() - make_interval(secs => $2)`,
		clients, r.cfg.RescueAfter.Seconds())
	return err
}

// watcher is what a process has seen of the clients with running jobs. It compares no clock
// of another machine: a client is gone when its sign does not change while this process looks.
type watcher struct {
	last time.Time
	seen map[string]seen
}

type seen struct {
	at    string // the sign
	since time.Time
}

// look takes the signs of now and returns the clients that are gone. A look that was missed,
// as while the database was away or this process stood still, begins anew: the others may not
// have reached the database either.
func (w *watcher) look(at time.Time, now []sign) (gone []string) {
	was := w.seen
	if at.Sub(w.last) > 2*beatEvery {
		was = nil
	}
	w.last, w.seen = at, map[string]seen{}
	for _, s := range now {
		old, ok := was[s.Client]
		if !ok || old.at != s.At {
			old = seen{s.At, at}
		}
		w.seen[s.Client] = old
	}
	for c, s := range w.seen {
		if at.Sub(s.since) >= goneAfter {
			gone = append(gone, c)
		}
	}
	slices.Sort(gone)
	return gone
}
