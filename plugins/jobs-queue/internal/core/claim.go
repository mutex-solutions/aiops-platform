// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"
)

// claims is River's driver with one call of its own, with which a client takes jobs. River reads
// the kinds of a client once, so a client would take the jobs of a handler that has left, and
// give them back, for as long as it runs, and which process found such a job first was chance.
type claims struct {
	*riverpgxv5.Driver
	r *row
}

func (d claims) GetExecutor() riverdriver.Executor { return claimer{d.Driver.GetExecutor(), d.r} }

type claimer struct {
	riverdriver.Executor
	r *row
}

// JobGetAvailable asks for the jobs of a queue where something rang for it, where the look before found as
// many as it could take, or where its pace says so.
func (e claimer) JobGetAvailable(ctx context.Context, p *riverdriver.JobGetAvailableParams) (*riverdriver.JobGetAvailableResult, error) {
	if !e.r.looks(p.Queue) {
		return &riverdriver.JobGetAvailableResult{}, nil
	}
	res, err := e.take(ctx, p)
	if err == nil && len(res.Jobs) == p.MaxToLock {
		e.r.ring(p.Queue)
	}
	return res, err
}

// take takes only jobs of the kinds that have a handler here now, and leaves those on
// offer to the other processes: it takes them and gives them back in one transaction, which
// nobody else sees, and which rolls back when it took nothing else.
func (e claimer) take(ctx context.Context, p *riverdriver.JobGetAvailableParams) (*riverdriver.JobGetAvailableResult, error) {
	e.r.mu.Lock()
	q, others := *p, e.r.offered(p.Queue)
	e.r.mu.Unlock()
	q.Kind = e.r.handlers.here(p.Kind)
	if len(others) == 0 {
		return e.Executor.JobGetAvailable(ctx, &q)
	}
	q.MaxToLock += len(others)
	tx, err := e.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }() // nothing after the commit below
	res, err := tx.JobGetAvailable(ctx, &q)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(res.Jobs, func(a, b *rivertype.JobRow) int {
		return cmp.Or(cmp.Compare(a.Priority, b.Priority), a.ScheduledAt.Compare(b.ScheduledAt), cmp.Compare(a.ID, b.ID))
	})
	var mine []*rivertype.JobRow
	var back []int64
	for _, j := range res.Jobs {
		if len(mine) == p.MaxToLock || slices.Contains(others, j.ID) {
			back = append(back, j.ID)
		} else {
			mine = append(mine, j)
		}
	}
	if res.Jobs = mine; len(mine) == 0 {
		return res, nil
	}
	if err := tx.Exec(ctx, "UPDATE "+schema+".river_job SET state = 'available', attempt = attempt - 1, attempted_by = trim_array(attempted_by, 1) WHERE id = ANY ($1)", back); err != nil {
		return nil, err
	}
	return res, tx.Commit(ctx)
}

// A job that this process took and cannot run, one of a tenant without the handler or one that
// its handler gave back with a snooze of nothing, is on offer: this process leaves it alone for
// longer than another one takes to look for jobs. When it finds the job soon after that, or as many
// are on offer as a look passes over, which would keep it from the jobs behind, it withholds the job
// for a tenth of the time for which it has seen it do so. One that comes later is on offer anew.
const (
	offeredFor = 2 * time.Second // over River's poll of a second, its jitter and a slow commit
	withheld   = 2400 * time.Millisecond
	longest    = 30 * time.Second // of a job that has waited for over three minutes
)

type offer struct {
	queue        string
	first, since time.Time // first is when this process first had the job
}

// offered are the jobs of a queue on offer, no more than there are workers. The caller holds r.mu.
func (r *row) offered(queue string) (ids []int64) {
	maps.DeleteFunc(r.offers, func(_ int64, o offer) bool { return time.Since(o.since) > 2*longest })
	for id, o := range r.offers {
		if o.queue == queue && time.Since(o.since) < offeredFor && len(ids) < r.cfg.Workers {
			ids = append(ids, id)
		}
	}
	return ids
}

// lacks is how long a job that this process cannot run waits: not at all while it is on offer.
// One that its handler gave back is on offer from now on.
func (r *row) lacks(job *river.Job[envelope], given bool) time.Duration {
	r.mu.Lock()
	now, o, off := time.Now(), r.offers[job.ID], time.Duration(0)
	if o.queue == "" {
		o = offer{queue: job.Queue, first: now}
	}
	switch age := now.Sub(o.since); {
	case given || age >= 2*offeredFor && len(r.offered(job.Queue)) < r.cfg.Workers:
		o.since = now
	case age >= offeredFor:
		o.since = now.Add(-2 * offeredFor)
		for off = withheld; off < longest && now.Sub(o.first) > 10*off; {
			off *= 2
		}
	}
	r.offers[job.ID] = o
	r.mu.Unlock()
	if off == 0 {
		return 0
	}
	return r.wait(job.Queue, job.Kind, 0, min(off, longest))
}
