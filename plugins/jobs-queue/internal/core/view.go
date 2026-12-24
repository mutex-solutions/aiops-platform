// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// view is the jobs view of one consumer.
type view struct {
	r *row
	c *kernel.Context
}

var _ jobs.Jobs = (*view)(nil)

func (r *row) enter() (func(), error) {
	leave, ok := r.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	return leave, nil
}

func handleOf(ctx context.Context) (tenants.Handle, error) {
	h, ok := tenants.FromContext(ctx)
	if !ok || h.Tenant() == "" {
		return h, jobs.ErrTenantRequired
	}
	return h, nil
}

// tenantOf is the tenant of ctx, or "" with no handle for a caller that may open a transaction
// of platformSql: those are the jobs of the platform (ADR-065 decision 10).
func (v *view) tenantOf(ctx context.Context) (string, error) {
	h, err := handleOf(ctx)
	if err == nil {
		return h.Tenant(), nil
	}
	info, unknown := v.r.caller(v.c)
	if unknown != nil {
		return "", unknown
	}
	if slices.Contains(info.Inject, sql.PlatformKey.Name()) {
		return "", nil
	}
	return "", err
}

// envelope is what River stores as the arguments of a job.
type envelope struct {
	kind string
	// Key alone decides, with the kind, whether two jobs are one.
	Key     *key   `json:"key,omitempty" river:"unique"`
	Payload []byte `json:"payload,omitempty"`
}

// key names a unique job of a tenant, or a schedule of a tenant. No code reads the tenant
// of a job from here: that is the stamp in the metadata.
type key struct {
	Tenant   string `json:"tenant"`
	Unique   []byte `json:"unique,omitempty"`
	Schedule []byte `json:"schedule,omitempty"`
}

func (e envelope) Kind() string { return e.kind }

// stamp is the metadata of every job, from which the database derives the columns
// tenant_id and scope.
type stamp struct {
	Tenant string `json:"aiops_tenant"` // "" for a job of the platform
	Scope  string `json:"aiops_scope"`
	// Unowned is since when the job waits for a handler, in seconds of Unix time, 0 for one
	// that had a handler at its last attempt.
	Unowned int64 `json:"aiops_unowned,omitempty"`
}

func (k kind) stamp(tenant string) []byte {
	b, _ := json.Marshal(stamp{Tenant: tenant, Scope: k.plugin}) // two strings always marshal
	return b
}

// notFinal are the states in which a job holds its unique key.
func notFinal() []rivertype.JobState {
	return []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
		rivertype.JobStateRetryable, rivertype.JobStateScheduled}
}

// River's priorities run from 1, the first, to 4.
func priority(p int) int { return jobs.MaxPriority + 1 - p }

// insert writes j with River's InsertTx in tx, which runs under the role of the provider.
func (r *row) insert(ctx context.Context, tx pgx.Tx, k kind, tenant string, j jobs.Job) (string, error) {
	args := envelope{kind: k.river, Payload: j.Payload}
	opts := &river.InsertOpts{Queue: queueOf(k.class, tenant), Priority: priority(j.Priority), ScheduledAt: j.RunAt,
		MaxAttempts: min(j.MaxAttempts, math.MaxInt16), Metadata: k.stamp(tenant)}
	if j.Unique != "" {
		args.Key = &key{Tenant: tenant, Unique: []byte(j.Unique)}
		opts.UniqueOpts = river.UniqueOpts{ByArgs: true, ByState: notFinal()}
		// River's insert locks the row that holds the key until tx ends, and no fetch takes a
		// locked row: writers that overlap would run one after the other and hold the job back
		// for as long as they come. So a job that is there is only read. The unique index
		// still decides between two that insert, and the savepoint of the second gives the
		// lock back.
		var id string
		err := tx.QueryRow(ctx, "SELECT id::text FROM river_job WHERE tenant_id = $1 AND kind = $2 AND sha256(decode(args->'key'->>'unique', 'base64')) = sha256($3) AND finalized_at IS NULL LIMIT 1",
			tenant, k.river, args.Key.Unique).Scan(&id)
		if !errors.Is(err, pgx.ErrNoRows) {
			return id, err
		}
		if tx, err = tx.Begin(ctx); err != nil {
			return "", err
		}
		defer func() { _ = tx.Rollback(ctx) }() // nothing after the commit below
	}
	res, err := r.inserts.InsertTx(ctx, tx, args, opts)
	if err == nil && j.Unique != "" && !res.UniqueSkippedAsDuplicate {
		err = tx.Commit(ctx)
	}
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(res.Job.ID, 10), nil
}

// promptly is the interval at which River's leader looks for jobs that have become due.
const promptly = 5 * time.Second

// due is a hook of River that lets the workers find a job that is due before the leader
// looks again, as River itself does with a short snooze. A fetch takes no job early.
type due struct{ river.HookDefaults }

func (*due) InsertBegin(_ context.Context, p *rivertype.JobInsertParams) error {
	if p.State == rivertype.JobStateScheduled && time.Until(*p.ScheduledAt) <= promptly {
		p.State = rivertype.JobStateAvailable
	}
	return nil
}

func (v *view) Enqueue(ctx context.Context, j jobs.Job) (id string, err error) {
	leave, err := v.r.enter()
	if err != nil {
		return "", err
	}
	defer leave()
	h, err := handleOf(ctx)
	if err != nil {
		return "", err
	}
	if err := j.Validate(); err != nil {
		return "", err
	}
	k, err := v.r.kindOf(v.c, j.Kind)
	if err != nil {
		return "", err
	}
	err = v.r.drv.InTx(ctx, func(tx sql.Tx) (err error) {
		id, err = v.r.insert(ctx, v.r.drv.Pgx(tx), k, h.Tenant(), j)
		return err
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

func (v *view) EnqueueTx(tx sql.Tx, j jobs.Job) (id string, err error) {
	leave, err := v.r.enter()
	if err != nil {
		return "", err
	}
	defer leave()
	if tx == nil {
		return "", fmt.Errorf("%w: EnqueueTx needs a transaction", jobs.ErrInvalidSpec)
	}
	tenant := tx.Tenant().Tenant()
	if tenant == "" && !sql.OfPlatform(tx) {
		return "", fmt.Errorf("EnqueueTx in a transaction with no tenant: %w", jobs.ErrRule4)
	}
	if err := j.Validate(); err != nil {
		return "", err
	}
	k, err := v.r.kindOf(v.c, j.Kind)
	if err != nil {
		return "", err
	}
	err = v.r.drv.As(tx, func(ctx context.Context) (err error) {
		id, err = v.r.insert(ctx, v.r.drv.Pgx(tx), k, tenant, j)
		return err
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

func (v *view) Handle(c *kernel.Context, name string, fn jobs.Handler) error {
	leave, err := v.r.enter()
	if err != nil {
		return err
	}
	defer leave()
	if name == "" {
		return jobs.ErrKindRequired
	}
	if fn == nil {
		return fmt.Errorf("%w: nil handler", jobs.ErrInvalidSpec)
	}
	k, err := v.r.kindOf(v.c, name)
	if err != nil {
		return err
	}
	tree, _ := tenants.Scope.From(v.c)
	return v.r.handlers.add(c, owned{tree.Tenant(), k.river}, name, fn)
}

// own locks the job id of the caller's plugin and of the tenant of ctx, or of the platform,
// unless it is final, and runs fn with its state in the same transaction.
func (v *view) own(ctx context.Context, id string, fn func(tx pgx.Tx, id int64, state rivertype.JobState) error) error {
	leave, err := v.r.enter()
	if err != nil {
		return err
	}
	defer leave()
	tenant, err := v.tenantOf(ctx)
	if err != nil {
		return err
	}
	return v.r.drv.InTx(ctx, func(tx sql.Tx) error { return v.find(ctx, v.r.drv.Pgx(tx), tenant, id, fn) })
}

// find is own in tx, which runs under the role of the provider.
func (v *view) find(ctx context.Context, tx pgx.Tx, tenant, id string, fn func(tx pgx.Tx, id int64, state rivertype.JobState) error) error {
	info, err := v.r.caller(v.c)
	if err != nil {
		return err
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return fmt.Errorf("%w: %q", jobs.ErrNotFound, id)
	}
	var state rivertype.JobState
	err = tx.QueryRow(ctx, "SELECT state::text FROM river_job WHERE id = $1 AND tenant_id = $2 AND scope = $3 AND finalized_at IS NULL FOR UPDATE",
		n, tenant, info.ID).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: %s", jobs.ErrNotFound, id)
	}
	if err != nil {
		return err
	}
	return fn(tx, n, state)
}

// Cancel is River's: a job that waits is final at once, and the process that runs one is
// told to end the context of the attempt, whose result then changes nothing.
func (v *view) Cancel(ctx context.Context, id string) error {
	return v.own(ctx, id, v.cancel(ctx))
}

func (v *view) cancel(ctx context.Context) func(pgx.Tx, int64, rivertype.JobState) error {
	return func(tx pgx.Tx, id int64, _ rivertype.JobState) error {
		_, err := v.r.inserts.JobCancelTx(ctx, tx, id)
		return err
	}
}

var errRuns = errors.New("the job runs")

// CancelTx locks a job that waits until tx ends, so no process fetches it. A lock on one that
// runs would hold back the end of its attempt, and with it the results of every other job of
// its client, which River writes together. So the savepoint gives that lock back, and tx
// enqueues a job of this row, whose trigger cancels the other one as tx commits, whatever has
// become of its attempt by then.
func (v *view) CancelTx(tx sql.Tx, id string) error {
	leave, err := v.r.enter()
	if err != nil {
		return err
	}
	defer leave()
	if tx == nil {
		return fmt.Errorf("%w: CancelTx needs a transaction", jobs.ErrInvalidSpec)
	}
	tenant := tx.Tenant().Tenant()
	if tenant == "" && !sql.OfPlatform(tx) {
		return fmt.Errorf("CancelTx in a transaction with no tenant: %w", jobs.ErrRule4)
	}
	return v.r.drv.As(tx, func(ctx context.Context) error {
		raw := v.r.drv.Pgx(tx)
		err := pgx.BeginFunc(ctx, raw, func(tx pgx.Tx) error {
			return v.find(ctx, tx, tenant, id, func(tx pgx.Tx, id int64, state rivertype.JobState) error {
				if state == rivertype.JobStateRunning {
					return errRuns
				}
				return v.cancel(ctx)(tx, id, state)
			})
		})
		if !errors.Is(err, errRuns) {
			return err
		}
		info, err := v.r.caller(v.c)
		if err != nil {
			return err
		}
		_, err = v.r.inserts.InsertTx(ctx, raw, envelope{kind: cancelKind, Payload: []byte(id)},
			&river.InsertOpts{Queue: queueOf(cancelClass, cohort), Metadata: kind{plugin: info.ID}.stamp(tenant)})
		return err
	})
}

// Snooze moves a job that waits by a statement of its own, since River has no call for it.
func (v *view) Snooze(ctx context.Context, id string, until time.Time) error {
	return v.own(ctx, id, func(tx pgx.Tx, id int64, state rivertype.JobState) error {
		if state == rivertype.JobStateRunning {
			if !v.r.running.snooze(id, until) {
				return fmt.Errorf("%w: %d", jobs.ErrRunning, id)
			}
			return nil
		}
		to := rivertype.JobStateScheduled
		if time.Until(until) <= promptly {
			to = rivertype.JobStateAvailable
		}
		_, err := tx.Exec(ctx, "UPDATE river_job SET state = $2::text::river_job_state, scheduled_at = $3 WHERE id = $1", id, string(to), until)
		return err
	})
}

// Leader asks the table of River's election for the client of this process.
func (v *view) Leader(ctx context.Context) (leads bool, err error) {
	leave, err := v.r.enter()
	if err != nil {
		return false, err
	}
	defer leave()
	v.r.mu.Lock()
	client := v.r.client
	v.r.mu.Unlock()
	if client == nil {
		return false, ctx.Err()
	}
	pool, err := v.r.drv.Pool(ctx)
	if err != nil {
		return false, err
	}
	err = pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM river_leader WHERE leader_id = $1 AND expires_at > now())", client.ID()).Scan(&leads)
	return leads, err
}

func (v *view) Drained(ctx context.Context) (bool, error) { return v.r.drained(ctx) }
