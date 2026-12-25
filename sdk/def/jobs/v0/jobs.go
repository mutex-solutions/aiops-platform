// SPDX-License-Identifier: Apache-2.0

// Package jobs is the definition of job handlers as effects and durable job
// enqueueing (00-decisions.md:216; ADR-064 decision 11). Handlers and periodic
// schedules are effects of the registrant's fiber; Enqueue and EnqueueTx carry the
// caller's tenant handle, and EnqueueTx joins the caller's sql transaction.
//
// A job of the platform has no tenant: it comes from an EnqueueTx in a transaction of
// platformSql, or from a schedule that a consumer of platformSql registered with no handle,
// waits on a queue apart from those of the tenants, and runs with no handle (ADR-065 decision
// 10). A handler that fans out mints a handle for each tenant and enqueues under it.
//
// A kind is named by its bare name and belongs to the calling plugin, which declares it
// with its queue class in Spec.Durable: two plugins may use one name and never see each
// other's jobs. A job of a kind that no live handler owns waits, uses no attempt and
// holds up no other job.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the jobs key, class P: provider-bound, with an open consumer side.
var Key = kernel.NewKey[Jobs]("jobs", 0, kernel.ProviderBound())

// Errors of the jobs definition.
var (
	ErrKindRequired   = errors.New("jobs: kind is required")
	ErrKindTaken      = errors.New("jobs: a handler is already registered for the kind")
	ErrKindUndeclared = errors.New("jobs: the caller declares no such kind")
	ErrScheduleTaken  = errors.New("jobs: a schedule is already registered under the id")
	ErrTenantRequired = errors.New("jobs: a tenant handle is required")
	ErrNotFound       = errors.New("jobs: job not found")
	ErrRunning        = errors.New("jobs: the job is running elsewhere")
	ErrInvalidSpec    = errors.New("jobs: invalid job specification")
	// ErrRule4 names rule 4 of the transaction contract: work with no tenant needs a
	// transaction of platformSql, and a schedule with none a caller that has that key
	// (ADR-064 decision 8; ADR-065 decision 10).
	ErrRule4 = errors.New("jobs: rule 4: work with no tenant handle needs platformSql")
)

// MaxPriority is the highest Priority of a job. The lowest, and the default, is 0.
const MaxPriority = 3

// Job is one enqueue request, or the job that a handler receives.
type Job struct {
	// ID is assigned by the provider; an enqueue ignores it. It is the same on every
	// attempt.
	ID string
	// Kind is the bare name of a kind that the caller declares in Spec.Durable.
	Kind    string
	Payload []byte
	// Unique, when set, allows one job that is not final per tenant, kind and key: while
	// one waits or runs, an enqueue inserts nothing and returns its id. It does not hold
	// that job back, which may run and end before the transaction of an EnqueueTx commits
	// and so without seeing what it wrote. An enqueue whose key another open transaction
	// has just inserted waits for the end of that one.
	Unique string
	// RunAt is the time before which the job does not start. Zero means now.
	RunAt time.Time
	// Priority orders the waiting jobs of a queue, from 0, the lowest, to MaxPriority,
	// which goes first. Jobs of one priority go by RunAt and then in enqueue order.
	Priority int
	// MaxAttempts is how many attempts the job has before it is discarded. Zero means the
	// provider's default. An attempt whose process was killed counts, since nobody knows
	// what it did: a job with one attempt ends discarded then.
	MaxAttempts int
}

// Validate checks what every provider refuses in an enqueue: no kind, a priority outside
// 0 to MaxPriority and a negative MaxAttempts.
func (j Job) Validate() error {
	switch {
	case j.Kind == "":
		return ErrKindRequired
	case j.Priority < 0 || j.Priority > MaxPriority:
		return fmt.Errorf("%w: priority %d is not from 0 to %d", ErrInvalidSpec, j.Priority, MaxPriority)
	case j.MaxAttempts < 0:
		return fmt.Errorf("%w: maxAttempts %d is negative", ErrInvalidSpec, j.MaxAttempts)
	}
	return nil
}

// Handler runs one attempt of a job. Its context carries the handle of the tenant that
// the job was written under, none for a job of the platform, and ends when the registrant or
// the provider unloads and when the job is cancelled.
//
// An attempt that returns nil completes the job. One that returns SnoozeFor ends as a
// snooze. Any other error, or a panic, is a failed attempt: the job runs again after a
// backoff of at least half a second that grows with the attempts, and is discarded after
// MaxAttempts. An attempt that fails because the registrant or the provider unloaded is
// not counted, and the job runs again.
type Handler func(ctx context.Context, job Job) error

type snooze struct{ after time.Duration }

func (s snooze) Error() string { return "jobs: snooze for " + s.after.String() }

// SnoozeFor is what a handler returns to end its attempt without counting it and to have
// the job run again after d. A negative d counts as zero.
func SnoozeFor(d time.Duration) error { return snooze{max(d, 0)} }

// Snoozed reports whether err is or wraps the result of SnoozeFor, and for how long. A
// provider asks it of what a handler returned.
func Snoozed(err error) (time.Duration, bool) {
	var s snooze
	ok := errors.As(err, &s)
	return s.after, ok
}

// Schedule is one periodic registration.
type Schedule struct {
	// ID is the caller's id of the schedule. With the tenant and the plugin it names the
	// schedule, so every replica that registers it shares its runs.
	ID string
	// Kind is a kind that the caller declares, as in Job.
	Kind string
	// Cron is an expression of ParseCron. Each minute that it matches gives one run, but
	// for one at whose start no process leads or the store does not answer.
	Cron    string
	Payload []byte
}

// Parse checks what every provider refuses in a registration, no id, no kind and a cron
// expression that ParseCron refuses, and returns the expression parsed.
func (s Schedule) Parse() (Cron, error) {
	switch {
	case s.ID == "":
		return Cron{}, fmt.Errorf("%w: a schedule needs an id", ErrInvalidSpec)
	case s.Kind == "":
		return Cron{}, ErrKindRequired
	}
	return ParseCron(s.Cron)
}

// Rate is a number of jobs a minute.
type Rate int

// DefaultRate is the Rate that sets no limit of the tenant's own.
const DefaultRate Rate = -1

// CheckLimit checks what every provider refuses in a Limit: a class that is none of the
// eight queue classes, and a rate below DefaultRate.
func CheckLimit(class durable.QueueClass, rate Rate) error {
	if _, err := (durable.Spec{JobKinds: []durable.JobKind{{Name: "any", Class: class}}}).Entries(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSpec, err)
	}
	if rate < DefaultRate {
		return fmt.Errorf("%w: a rate of %d a minute", ErrInvalidSpec, rate)
	}
	return nil
}

// Bucket is the token bucket of a tenant and kind, the same rule for every provider. The zero
// value is a full one.
type Bucket struct {
	Left float64   `json:"left"`
	At   time.Time `json:"at"`
}

// Take refills the bucket at rate up to now, takes one token, and returns 0, or how long to
// wait for one. A rate of 0 has none, and looks again in a minute.
func (b *Bucket) Take(rate Rate, now time.Time) time.Duration {
	if rate <= 0 {
		return time.Minute
	}
	full := float64(rate)
	if b.At.IsZero() {
		b.Left, b.At = full, now
	}
	b.Left = min(full, b.Left+max(0, now.Sub(b.At).Minutes())*full)
	if b.At.Before(now) {
		b.At = now
	}
	// A wait that ended leaves the bucket at one token but for a rounding error.
	if b.Left < 1-1e-6 {
		return time.Duration(math.Ceil((1 - b.Left) / full * float64(time.Minute)))
	}
	b.Left--
	return 0
}

// Jobs is the jobs view of one plugin. Every method but Drained returns
// kernel.ErrInactive once the provider is released.
type Jobs interface {
	// Enqueue inserts a job under the handle of ctx, in a transaction of its own, and
	// returns its id. Without a handle it is ErrTenantRequired.
	Enqueue(ctx context.Context, job Job) (string, error)
	// EnqueueTx inserts a job in the caller's transaction, stamped with its tenant: the
	// job exists once tx commits, and never when it rolls back. In a transaction of
	// platformSql it is a job of the platform. A tx of sql with no tenant is refused with
	// ErrRule4.
	EnqueueTx(tx sql.Tx, job Job) (string, error)
	// Handle registers h for the caller's kind as an effect of c, and refuses a second
	// one while the first is registered (ErrKindTaken). A release of c waits for the
	// attempts that h is running. In the tree of a tenant h is one of that tree and gets the
	// jobs of its tenant alone; those of a tenant with no handler wait for one.
	Handle(c *kernel.Context, kind string, h Handler) error
	// Schedule registers a periodic schedule as an effect of c. ctx carries the handle of
	// the tenant whose runs it makes. Without one the runs are jobs of the platform, and a
	// caller that does not inject platformSql is refused with ErrRule4. Of the
	// replicas that registered a schedule the leader makes its runs, one for each minute
	// that matches; a minute at whose start there is no leader, or the store does not
	// answer the leader, is not made up for.
	Schedule(c *kernel.Context, ctx context.Context, s Schedule) error
	// Cancel ends a job of the caller's plugin and of the tenant of ctx. A waiting job
	// never runs; the context of a running attempt ends, and no other follows it. A job
	// that is final, unknown or another's is ErrNotFound. A ctx with no handle names the
	// jobs of the platform for a caller that injects platformSql, and is ErrTenantRequired
	// for any other.
	Cancel(ctx context.Context, id string) error
	// CancelTx is Cancel in the caller's transaction, for a job of its tenant, one that tx
	// enqueued included: the job ends once tx commits, and goes on when it rolls back. It
	// frees the unique key of a job that waits for a later EnqueueTx of tx. ErrNotFound
	// leaves tx as it was. In a transaction of platformSql it ends a job of the platform. A tx
	// of sql with no tenant is refused with ErrRule4.
	//
	// A job that runs goes on until the commit, and its context ends soon after. One whose
	// attempt ends before the commit, and that waits again, is final with the commit, which
	// frees its unique key. One that waits is held by tx and starts for nobody before tx
	// ends, so a tx that cancels one has to end soon: a provider may hold back every job that
	// has become due behind it.
	//
	// A tx that cancels several jobs may meet, in CancelTx or at its commit, another tx or the
	// provider at the same jobs, and the store then ends one of them with a deadlock or a
	// serialization error. It has rolled back as a whole, and its caller may run it again.
	CancelTx(tx sql.Tx, id string) error
	// Snooze lets a job, chosen as in Cancel, wait until the given time. A handler that
	// snoozes the job it is running ends that attempt as a snooze, whatever it returns. A
	// job that another process runs is ErrRunning, and so is one that a process holds for a
	// moment without running it, so the call may be tried again.
	Snooze(ctx context.Context, id string, until time.Time) error
	// Limit sets the token bucket of the tenant of ctx for the kinds of one queue class,
	// whichever plugin declares them, until the next call: up to rate jobs of each kind
	// start at once after a pause, and rate a minute from then on. 0 starts none, which pauses the class for the tenant, and
	// DefaultRate gives it back to the config of the provider. A job over the budget waits
	// and uses no attempt; one that waits when the rate rises starts within a minute, or
	// after those of its tenant that come back before it where many wait. The jobs of the
	// platform have no bucket. It is for the owner of the limits of a tenant, tenant-directory
	// (ADR-065 decision 15), and no provider refuses another caller: this is a convention. A ctx with no handle is ErrTenantRequired.
	Limit(ctx context.Context, class durable.QueueClass, rate Rate) error
	// Leader reports whether this process holds the leadership of the provider, which one
	// process of a site holds at a time.
	Leader(ctx context.Context) (bool, error)
	// Drained is true only when the provider holds no job of any plugin or tenant in any
	// state, final ones included (ADR-064 decision 29). It takes no lease on the
	// provider, so it answers from a disposer after the provider quiesced.
	Drained(ctx context.Context) (bool, error)
}
