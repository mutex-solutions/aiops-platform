// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	crand "crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// schema is the derived name of ID.
const schema = "jobs_queue"

// cancelKind is a kind that no plugin can declare. The insert of one of its jobs cancels the job
// that it names as the transaction commits (migrate.go), and its attempt tells the process that
// runs that one to end the context, for CancelTx. River starts no client without a worker, so a site whose plugins declare no kind
// still has a leader and a cleaner. The queue is one of its own, since the job to cancel may
// hold the last worker of its class.
const (
	cancelKind  = schema + ".-"
	cancelClass = "cancel"
)

// fetchCooldown is how long the client rests between two looks for the jobs of one class. Each
// look takes no more jobs than the class has free workers, so Workers jobs in this time are
// the most that a class starts. River's default of 100 ms gives ten workers 100 jobs a second,
// however short the jobs are: a load of that rate, as that of ADR-064 decision 40, leaves what
// waits after a restart there for good. This one gives them 500.
const fetchCooldown = 20 * time.Millisecond

// resultsStop is how long an unload waits for the results of the last attempts.
const resultsStop = 4 * time.Second

// work runs River's client until the row unloads. A database that does not answer is no
// failure of the row (ADR-064 decision 8): the client is made again until it starts, and
// one that runs goes on by itself.
func (r *row) work(std context.Context) error {
	for {
		client, pool, err := r.start(std)
		if err == nil {
			r.watch(std, pool, client)
			r.leave()
			return nil
		}
		if std.Err() != nil {
			return nil
		}
		r.log.Warn("the client of the jobs did not start and is tried again", "error", err)
		select {
		case <-std.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}

// start makes a client that knows the kind of every module linked in the process, and of
// every job in the store: River has no way to add or to remove a kind later, and its
// leader discards a stuck job of a kind that it does not know.
func (r *row) start(ctx context.Context) (*river.Client[pgx.Tx], *pgxpool.Pool, error) {
	pool, err := r.drv.Pool(ctx)
	if err != nil {
		return nil, nil, err
	}
	linked, err := r.linked()
	if err != nil {
		return nil, nil, err
	}
	rows, err := pool.Query(ctx, "SELECT DISTINCT kind FROM river_job")
	if err != nil {
		return nil, nil, err
	}
	stored, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, nil, err
	}
	workers, known := river.NewWorkers(), map[string]bool{}
	for name := range linked {
		stored = append(stored, name)
	}
	for _, name := range append(stored, cancelKind) {
		if !known[name] {
			known[name] = true
			river.AddWorkerArgs(workers, envelope{kind: name}, &worker{r: r, name: linked[name].name})
		}
	}
	client, err := r.join(pool, workers)
	if err != nil {
		return nil, nil, err
	}
	if err := client.Start(ctx); err != nil {
		r.leave()
		return nil, nil, err
	}
	return client, pool, nil
}

// join makes the client with the schedules of now. One registered from here on finds it.
func (r *row) join(pool *pgxpool.Pool, workers *river.Workers) (*river.Client[pgx.Tx], error) {
	queues := map[string]river.QueueConfig{queueOf(cancelClass): {MaxWorkers: r.cfg.Workers}}
	for _, class := range classes() {
		queues[queueOf(class)] = river.QueueConfig{MaxWorkers: r.cfg.Workers}
	}
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		ID: "aiops-" + crand.Text(), Schema: schema, Logger: r.log, Queues: queues, Workers: workers, FetchOnlyKnownKinds: true,
		JobTimeout: r.cfg.JobTimeout, RescueStuckJobsAfter: r.cfg.RescueAfter, SoftStopTimeout: r.cfg.SoftStop,
		CompletedJobRetentionPeriod: r.cfg.KeepCompleted, CancelledJobRetentionPeriod: r.cfg.KeepCancelled,
		DiscardedJobRetentionPeriod: r.cfg.KeepDiscarded,
		FetchCooldown:               fetchCooldown,
		// Each client looks for jobs at a pace of its own. Two that keep one pace look one just
		// behind the other for as long as they run, and the second never finds a job that the
		// first takes and gives back, since it has no handler or no subscriber for it.
		FetchPollInterval: time.Second - rand.N(time.Second/2),
		// To reindex needs the ownership of the indexes, which the jobs role must not have.
		ReindexerIndexNames: []string{},
	})
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.schedules {
		if err := s.add(client.PeriodicJobs()); err != nil {
			return nil, err
		}
	}
	r.client = client
	return client, nil
}

func (r *row) leave() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.client = nil
}

// worker works the jobs of one kind.
type worker struct {
	river.WorkerDefaults[envelope]
	r    *row
	name string // the bare name of the kind, "" where no linked module declares it
}

// bare is a context without the values of its parent: that of River holds its client.
type bare struct{ context.Context }

func (bare) Value(any) any { return nil }

// Work runs one attempt. An attempt that ends as a snooze is not counted by River.
func (w *worker) Work(ctx context.Context, job *river.Job[envelope]) error {
	r := w.r
	h := r.handlers.get(job.Kind)
	switch {
	case job.Kind == cancelKind:
		id, err := strconv.ParseInt(string(job.Args.Payload), 10, 64)
		if err != nil {
			return err
		}
		if _, err = river.ClientFromContext[pgx.Tx](ctx).JobCancel(ctx, id); errors.Is(err, river.ErrNotFound) {
			return nil // purged
		}
		return err
	case w.name == "": // left by a plugin that is not linked here, until its purge
		return river.JobSnooze(r.wait(job.Kind, time.Minute))
	}
	var by stamp // the columns of the row, which the database derives from the metadata
	if err := json.Unmarshal(job.Metadata, &by); err != nil {
		return err
	}
	lacking := func() error {
		if by.Unowned == 0 {
			by.Unowned = time.Now().Unix()
			if err := river.MetadataSet(ctx, unownedSince, by.Unowned); err != nil {
				return err
			}
		}
		return river.JobSnooze(r.unowned(job.Kind, time.Unix(by.Unowned, 0)))
	}
	if h == nil {
		return lacking()
	}
	if by.Unowned != 0 {
		if err := river.MetadataSet(ctx, unownedSince, 0); err != nil {
			return err
		}
		by.Unowned = 0
	}
	tenant, err := r.mint.Mint(by.Tenant)
	if err != nil {
		r.log.Warn("no handle for the tenant of a job, which waits", "job", job.ID, "error", err)
		return river.JobSnooze(r.wait(job.Kind, offered+withheld))
	}
	run := tenants.With(bare{ctx}, tenant)
	switch wait, err := r.take(run, by.Tenant, job.Kind); {
	case err != nil:
		r.log.Warn("the token bucket of a job was not read, and the job waits", "job", job.ID, "error", err)
		return river.JobSnooze(r.wait(job.Kind, offered+withheld))
	case wait > 0:
		return river.JobSnooze(r.wait(job.Kind+" of "+by.Tenant, wait))
	}
	j := jobs.Job{ID: strconv.FormatInt(job.ID, 10), Kind: w.name, Payload: job.Args.Payload,
		RunAt: job.ScheduledAt, Priority: priority(job.Priority), MaxAttempts: job.MaxAttempts}
	if job.Args.Key != nil {
		j.Unique = string(job.Args.Key.Unique)
	}
	began, outcome := time.Now(), "error" // also when the handler panics
	defer func() { r.took.Record(run, time.Since(began).Seconds(), job.Kind, outcome) }()
	counted, err, until := r.attempt(run, job.ID, h, j)
	after, snoozed := jobs.Snoozed(err)
	outcome = "snoozed"
	switch {
	case until != nil:
		return river.JobSnooze(max(0, time.Until(*until)))
	case snoozed:
		return river.JobSnooze(after)
	case !counted:
		return lacking()
	case err != nil && r.act.Std().Err() != nil: // the row unloads, so the failure may be its own
		return river.JobSnooze(0)
	}
	if outcome = "ok"; err != nil {
		outcome = "error"
	}
	return err // River retries it, discards it after the last attempt, and recovers a panic
}

func (r *row) attempt(ctx context.Context, id int64, h *handler, j jobs.Job) (counted bool, err error, snoozed *time.Time) {
	r.running.begin(id)
	defer func() { snoozed = r.running.end(id) }()
	counted, err = h.call(ctx, j)
	return counted, err, nil
}

// A process that has no handler for a job cannot keep its client from fetching it, since
// River takes the kinds of a client once. It offers such jobs back at once for longer than
// the interval at which any other process looks for jobs, so that one that has the handler
// finds them, and then withholds them for twice as long, in which its workers are free for
// the jobs behind them. Each round writes every such job twice, so a job that has waited for
// a handler for long, as one of a disabled plugin has, is withheld for longer: a tenth of
// that time. The job holds since when, as every process that lacks the handler gives it back
// and a process may start anew.
const (
	offered  = 1200 * time.Millisecond // over River's poll of a second and its jitter
	withheld = 2 * offered
	longest  = 30 * time.Second // of a job that has waited for over three minutes
)

// unownedSince is the name of stamp.Unowned in the metadata of a job.
const unownedSince = "aiops_unowned"

// unowned is how long a job that this process cannot run now waits, given since when no
// process that fetched it could.
func (r *row) unowned(kind string, since time.Time) time.Duration {
	off := withheld
	for age := time.Since(since); off < longest && age > 10*off; {
		off *= 2
	}
	off = min(off, longest)
	at := time.Since(r.since) % (offered + off)
	if at < offered {
		return 0
	}
	return r.wait(kind, offered+off-at)
}

// wait returns d, or longer, so that the jobs that wait for one thing come back one after
// the other, at half of workers in 100 ms, and take at most a tenth of what this process can
// fetch of their queue. Many of them at a high priority would otherwise hold up every job behind them.
func (r *row) wait(what string, d time.Duration) time.Duration {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	maps.DeleteFunc(r.waits, func(_ string, end time.Time) bool { return end.Before(now) })
	at := now.Add(d)
	if next := r.waits[what].Add(200 * time.Millisecond / time.Duration(r.cfg.Workers)); next.After(at) {
		at = next
	}
	r.waits[what] = at
	return at.Sub(now)
}
