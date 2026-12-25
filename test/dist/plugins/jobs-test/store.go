// SPDX-License-Identifier: Apache-2.0

package jobstest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	defaultAttempts = 25
	retention       = time.Minute // of a final job, short so that a swap can be tried
)

type state int

const (
	waiting state = iota
	running
	final
)

type limit struct{ tenant, class string }

type bucket struct {
	owner
	kind string
}

// owner is what a kind, a unique key and a schedule belong to.
type owner struct{ plugin, tenant string }

type job struct {
	jobs.Job
	owner
	handle   tenants.Handle
	state    state
	attempts int
	ended    time.Time

	by        *worker // of a running attempt, with the three below
	stop      context.CancelFunc
	cancelled bool
	snoozed   *time.Time
}

type handler struct {
	c      *kernel.Context
	tree   string // of a tenant, whose jobs alone it runs, "" for a row of the process
	plugin string
	kind   string
	run    jobs.Handler
}

type schedule struct {
	jobs.Schedule
	owner
	handle tenants.Handle
	cron   jobs.Cron
	since  time.Time
}

// worker is one activation of the provider: it runs the jobs of its own handlers.
type worker struct {
	s         *store
	c         *kernel.Context
	handlers  []*handler
	schedules []*schedule
}

// store holds the jobs in the order in which they were written.
type store struct {
	mu      sync.Mutex
	now     func() time.Time
	seq     int
	jobs    []*job
	open    map[sql.Tx]*writes   // of each open transaction
	workers []*worker            // the first one leads
	led     time.Time            // since when
	classes map[[2]string]string // of each kind, by its plugin and name
	rates   map[limit]jobs.Rate
	buckets map[bucket]*jobs.Bucket
}

// writes are the jobs that a transaction enqueued and those that it cancelled.
type writes struct{ made, ends []*job }

// ended reports whether j waited and the transaction cancelled it.
func (w *writes) ended(j *job) bool { return j.state != running && slices.Contains(w.ends, j) }

// writes returns those of tx, which take effect when it commits.
func (s *store) writes(tx sql.Tx) *writes {
	if w := s.open[tx]; w != nil {
		return w
	}
	if s.open == nil {
		s.open = map[sql.Tx]*writes{}
	}
	w := &writes{}
	s.open[tx] = w
	tx.AfterCommit(func() {
		defer s.lock()()
		delete(s.open, tx)
		for _, j := range w.ends {
			if j.state != final { // it may have ended meanwhile
				_ = s.cancel(j)
			}
		}
		for _, j := range w.made {
			s.insert(j)
		}
	})
	tx.OnRollback(func() {
		defer s.lock()()
		delete(s.open, tx)
	})
	return w
}

// find returns the job id of o in one of lists that is not final.
func (s *store) find(o owner, id string, lists ...[]*job) (*job, error) {
	for _, j := range slices.Concat(lists...) {
		if j.ID == id && j.owner == o && j.state != final {
			return j, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", jobs.ErrNotFound, id)
}

// ending reports whether an open transaction has cancelled j.
func (s *store) ending(j *job) bool {
	for _, w := range s.open {
		if slices.Contains(w.ends, j) {
			return true
		}
	}
	return false
}

// cancel ends a job, or the attempt that runs of it.
func (s *store) cancel(j *job) error {
	if j.state == running {
		j.cancelled = true
		j.stop()
		return nil
	}
	j.state, j.ended = final, s.now()
	return nil
}

func (s *store) lock() func() { s.mu.Lock(); return s.mu.Unlock }

func (s *store) time() time.Time {
	defer s.lock()()
	return s.now()
}

// join makes w a worker of the store for as long as its fiber lives.
func (s *store) join(w *worker) error {
	return w.c.Effect("jobs-test worker", func() (kernel.Disposer, error) {
		defer s.lock()()
		if len(s.workers) == 0 {
			s.led = s.now()
		}
		s.workers = append(s.workers, w)
		return func(context.Context) error {
			defer s.lock()()
			if s.workers[0] == w {
				s.led = s.now()
			}
			s.workers = slices.DeleteFunc(s.workers, func(o *worker) bool { return o == w })
			return nil
		}, nil
	})
}

func (s *store) make(o owner, h tenants.Handle, j jobs.Job) *job {
	s.seq++
	j.ID, j.Payload = fmt.Sprintf("t%d", s.seq), slices.Clone(j.Payload)
	j.MaxAttempts = cmp.Or(j.MaxAttempts, defaultAttempts)
	if j.RunAt.IsZero() {
		j.RunAt = s.now()
	}
	return &job{Job: j, owner: o, handle: h}
}

// holder returns the job in list that is not final and has the unique key of j, or nil.
func (j *job) holder(list []*job) *job {
	i := slices.IndexFunc(list, func(o *job) bool {
		return j.Unique != "" && o.Unique == j.Unique && o.Kind == j.Kind && o.owner == j.owner && o.state != final
	})
	if i < 0 {
		return nil
	}
	return list[i]
}

// insert stores j, or finds the job that holds its unique key, and returns the id.
func (s *store) insert(j *job) string {
	if h := j.holder(s.jobs); h != nil && j.state != final { // its own transaction may have cancelled j
		return h.ID
	}
	s.jobs = append(s.jobs, j)
	return j.ID
}

func (s *store) drained(ctx context.Context) (bool, error) {
	defer s.lock()()
	return len(s.jobs) == 0, ctx.Err()
}

// reconcile is the reconciler of the job kinds.
func (s *store) reconcile(ctx context.Context, op durable.Operation, scope string) error {
	switch op {
	case durable.OpCreate:
		return nil
	case durable.OpPurge:
	default:
		return fmt.Errorf("jobs-test: unknown operation %q", op)
	}
	h, err := handleOf(ctx)
	if err != nil {
		return err
	}
	defer s.lock()()
	s.jobs = slices.DeleteFunc(s.jobs, func(j *job) bool {
		purged := j.plugin == scope && cmp.Or(j.tenant, tenants.Platform) == h.Tenant()
		if purged && j.state == running {
			j.stop()
		}
		return purged
	})
	return nil
}

func handleOf(ctx context.Context) (tenants.Handle, error) {
	h, ok := tenants.FromContext(ctx)
	if !ok || h.Tenant() == "" {
		return h, jobs.ErrTenantRequired
	}
	return h, ctx.Err()
}

// work runs the jobs that are due, one at a time, until none is or ctx ends.
func (w *worker) work(ctx context.Context) {
	for ctx.Err() == nil {
		run := w.claim(ctx)
		if run == nil {
			return
		}
		run()
	}
}

// end stops the attempts of h that run here.
func (w *worker) end(h *handler) {
	defer w.s.lock()()
	for _, j := range w.s.jobs {
		if j.state == running && j.by == w && j.plugin == h.plugin && j.Kind == h.kind {
			j.stop()
		}
	}
}

// claim takes the first due job and returns its attempt, nil when no job is due. A job
// that finds no live handler here stays as it is for another worker: one that put it off
// could be the first to look each time that it is due again.
func (w *worker) claim(ctx context.Context) func() {
	s := w.s
	defer s.lock()()
	now := s.now()
	s.jobs = slices.DeleteFunc(s.jobs, func(j *job) bool { return j.state == final && now.Sub(j.ended) >= retention })
	if len(s.workers) > 0 && s.workers[0] == w {
		w.schedule(now)
	}
	passed := map[*job]bool{}
	for {
		var j *job
		for _, o := range s.jobs {
			if !passed[o] && o.state == waiting && !s.ending(o) && !o.RunAt.After(now) && (j == nil ||
				cmp.Or(cmp.Compare(j.Priority, o.Priority), o.RunAt.Compare(j.RunAt)) < 0) {
				j = o
			}
		}
		if j == nil {
			return nil
		}
		if run := w.start(ctx, j); run != nil {
			return run
		}
		passed[j] = true
	}
}

// take takes a token of the bucket of j, or returns how long j waits for one.
func (s *store) take(j *job, now time.Time) time.Duration {
	rate, ok := s.rates[limit{j.tenant, s.classes[[2]string{j.plugin, j.Kind}]}]
	if !ok || rate < 0 || j.tenant == "" {
		return 0
	}
	k := bucket{j.owner, j.Kind}
	if s.buckets == nil {
		s.buckets = map[bucket]*jobs.Bucket{}
	}
	if s.buckets[k] == nil {
		s.buckets[k] = &jobs.Bucket{}
	}
	return s.buckets[k].Take(rate, now)
}

// schedule inserts the runs of the minutes since the last look.
func (w *worker) schedule(now time.Time) {
	for _, sc := range w.schedules {
		from := sc.since
		if w.s.led.After(from) {
			from = w.s.led
		}
		for at := sc.cron.Next(from); !at.After(now); at = sc.cron.Next(at) {
			sc.since = at
			w.s.insert(w.s.make(sc.owner, sc.handle, jobs.Job{Kind: sc.Kind, Payload: sc.Payload, RunAt: at}))
		}
	}
}

// start marks j as running and returns its attempt, which holds a lease on the registrant
// until its result is stored; nil without a live handler or a token. The provider waits for it as
// for its own goroutine.
func (w *worker) start(ctx context.Context, j *job) func() {
	i := slices.IndexFunc(w.handlers, func(h *handler) bool {
		return h.plugin == j.plugin && h.kind == j.Kind && (h.tree == "" || h.tree == j.tenant)
	})
	if i < 0 {
		return nil
	}
	h := w.handlers[i]
	leave, ok := h.c.Enter()
	if !ok {
		return nil
	}
	if h.c.Std().Err() != nil { // the end of its attempts may have passed
		leave()
		return nil
	}
	if wait := w.s.take(j, w.s.now()); wait > 0 {
		j.RunAt = w.s.now().Add(wait)
		leave()
		return nil
	}
	hctx, stop := context.WithCancel(tenants.With(ctx, j.handle))
	j.state, j.by, j.stop, j.cancelled, j.snoozed = running, w, stop, false, nil
	given := j.Job
	given.Payload = slices.Clone(given.Payload)
	return func() {
		defer leave()
		defer stop()
		err := errors.New("jobs-test: the handler did not return")
		defer func() {
			if v := recover(); v != nil {
				err = fmt.Errorf("jobs-test: the handler panicked: %v", v)
			}
			w.s.settle(j, err, ctx.Err() != nil || h.c.Std().Err() != nil)
		}()
		err = h.run(hctx, given)
	}
}

// settle stores the result of an attempt; revoked says that a side of it was leaving.
func (s *store) settle(j *job, err error, revoked bool) {
	defer s.lock()()
	now := s.now()
	after, snoozed := jobs.Snoozed(err)
	j.state = waiting
	switch {
	case j.cancelled && (err != nil || j.snoozed != nil):
		j.state = final
	case j.snoozed != nil:
		j.RunAt = *j.snoozed
	case snoozed:
		j.RunAt = now.Add(after)
	case err == nil:
		j.state = final
	case revoked:
		j.RunAt = now
	default:
		if j.attempts++; j.attempts >= j.MaxAttempts {
			j.state = final
		}
		j.RunAt = now.Add(time.Duration(j.attempts*j.attempts) * time.Second)
	}
	if j.state == final {
		j.ended = now
	}
}
