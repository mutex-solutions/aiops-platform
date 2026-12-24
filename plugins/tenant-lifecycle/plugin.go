// SPDX-License-Identifier: Apache-2.0

// Package tenantlifecycle is the row tenant-lifecycle of aiops-base, which runs on the worker
// role alone (03-c3-kernel.md section 3; 00-decisions.md section 5.6; ADR-065 decision 11).
// At S4a it makes the tenants that its config names: one job of the platform for each tenant
// asks every listener of tenant/create for its step, and lifecycle_step holds where that is.
package tenantlifecycle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	lifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/tenant-lifecycle"

// Config is the row config.
type Config struct {
	// Tenants are the ids of the tenants that the site has, which the row makes where they
	// are not there. A self-host has the one tenant default. An id that leaves the list
	// deletes nothing.
	Tenants []string `json:"tenants"`
	// Attempts is how often the steps of a tenant are asked for before each is undone, and
	// how often the undo is.
	Attempts int `json:"attempts" default:"5"`
}

const (
	kind = "create" // of the job, whose payload is the id of the tenant
	// waitEvery is the pause before the next look at a row that is not ACTIVE, at a process
	// that still boots and at a database that did not take the jobs.
	waitEvery = 2 * time.Second
	// stepEvery is the pause before a step that is not to be had yet is asked for again.
	stepEvery = 10 * time.Second
	writeLate = 10 * time.Second // for the result of an attempt that used all the time of its job
	// jobAttempts is the bound of the job, far above that of the saga, which lifecycle_step
	// counts: a job also fails where that table is out of reach.
	jobAttempts = 10_000
	undoMark    = "; undo: " // in the detail, before what an undo failed with or waits for
	detailBytes = 2000       // of either part of the detail
)

const schema = `CREATE TABLE lifecycle_step (
	tenant text NOT NULL,
	saga text NOT NULL,
	step text NOT NULL,
	status text NOT NULL,
	attempts int NOT NULL,
	error text NOT NULL,
	updated_at timestamptz NOT NULL,
	run bigint NOT NULL,
	PRIMARY KEY (tenant, saga, step)
);`

type stepKey struct {
	Tenant string `sql:"tenant"`
	Saga   string `sql:"saga"`
	Step   string `sql:"step"`
}

type stepRow struct {
	Tenant    string    `sql:"tenant"`
	Saga      string    `sql:"saga"`
	Step      string    `sql:"step"`
	Status    string    `sql:"status"`
	Attempts  int32     `sql:"attempts"`
	Error     string    `sql:"error"`
	UpdatedAt time.Time `sql:"updated_at"`
	// Run is one more at each write, which takes the row away that it was read from: of two
	// attempts that overlap one writes (swap).
	Run int64 `sql:"run"`
}

// stepRun is one write of the row.
type stepRun struct {
	Tenant string `sql:"tenant"`
	Saga   string `sql:"saga"`
	Step   string `sql:"step"`
	Run    int64  `sql:"run"`
}

var (
	getStep  = sql.Get[stepKey, stepRow]("get_step", "lifecycle_step", []string{"tenant", "saga", "step"})
	dropStep = sql.Delete[stepRun, struct{}]("drop_step", "lifecycle_step", []string{"tenant", "saga", "step", "run"})
	addStep  = sql.Insert[stepRow, struct{}]("add_step", "lifecycle_step")

	// errLost is an attempt that found its row written by another one.
	errLost = errors.New("another attempt went on with the saga")
)

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.PlatformKey), kernel.Need(tenants.MintKey), kernel.Need(jobs.Key), kernel.Need(composition.Key),
		kernel.Need(launch.ReadyKey), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{lifecycle.Key},
	Durable: durable.Spec{
		JobKinds: []durable.JobKind{{Name: kind, Class: durable.QueueReconcile}},
		Schema: &durable.Schema{
			Version:        1,
			Migrations:     []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
			Catalog:        sql.Catalog{Operations: []sql.OperationDecl{getStep, dropStep, addStep}},
			PlatformTables: []string{"lifecycle_step"},
		},
	},
	Validate: func(cfg *Config) error {
		for i, id := range cfg.Tenants {
			if err := checkID(id); err != nil {
				return err
			}
			if slices.Contains(cfg.Tenants[:i], id) {
				return fmt.Errorf("tenants names %q twice", id)
			}
		}
		if cfg.Attempts < 1 || cfg.Attempts > 100 {
			return errors.New("attempts must be from 1 to 100")
		}
		return nil
	},
	Apply: apply,
})

// checkID admits the reserved id of the tenant of a self-host, which only a config can name,
// beside the ids of new tenants (00-decisions.md section 5.1).
func checkID(id string) error {
	if id == "default" {
		return nil
	}
	return lifecycle.CheckID(id)
}

type row struct {
	act      *kernel.Context
	attempts int32
	log      *slog.Logger
	db       sql.Platform
	mint     tenants.Mint
	jobs     jobs.Jobs
	rows     composition.Reader
	booted   <-chan struct{}
	create   kernel.EventDispatcher[lifecycle.Step]
	ends     metrics.Instrument // ok, error or failed, which is a saga that made no tenant
}

func apply(c *kernel.Context, cfg *Config) error {
	r := &row{act: c, attempts: int32(cfg.Attempts), log: kernel.LoggerKey.Of(c).For(c), db: sql.PlatformKey.Of(c), mint: tenants.MintKey.Of(c),
		jobs: jobs.Key.Of(c), rows: composition.Key.Of(c), booted: launch.ReadyKey.Of(c).Booted(), create: lifecycle.Create.Bind(c),
		ends: metrics.For(c).Counter("aiops_tenant_saga_total", "The attempts of the sagas of the tenants, by how each ended.", "outcome")}
	if err := lifecycle.Key.Provide(c, view{r}); err != nil {
		return err
	}
	if err := r.jobs.Handle(c, kind, r.run); err != nil {
		return err
	}
	if len(cfg.Tenants) > 0 {
		c.Go("tenants", func(std context.Context) error { r.want(std, slices.Clone(cfg.Tenants)); return nil })
	}
	return nil
}

// want enqueues the saga of each tenant that is not made, once the process has booted. It
// tries until the database takes them all, since at the first boot of a site the schema may come
// after the row, and until the saga of each is one of this activation.
func (r *row) want(ctx context.Context, ids []string) {
	select {
	case <-r.booted:
	case <-ctx.Done():
		return
	}
	failed := map[string]int64{}
	for {
		ids = slices.DeleteFunc(ids, func(id string) bool {
			begun, err := r.look(ctx, id, failed)
			if err != nil && ctx.Err() == nil {
				r.log.Warn("the saga of a tenant was not enqueued and is again", "tenant", id, "in", waitEvery, "error", err)
			}
			return err == nil && begun
		})
		if len(ids) == 0 {
			return
		}
		select {
		case <-time.After(waitEvery):
		case <-ctx.Done():
			return
		}
	}
}

// look enqueues the saga of a tenant that is not made. begun is false where that may be the
// saga of an earlier activation at its end: one that is undoing or has used its attempts, whose
// job swallows this one, and one that failed, whose job may not have ended. The next look then
// goes on from there, and failed holds the write with which each such saga failed.
func (r *row) look(ctx context.Context, id string, failed map[string]int64) (begun bool, err error) {
	err = r.db.InTx(ctx, func(tx sql.Tx) error {
		st, err := read(ctx, tx, id)
		if err != nil {
			return err
		}
		was, ended := failed[id]
		switch state := lifecycle.State(st.Status); {
		case state == lifecycle.Done, ended && st.Run != was:
			begun = true
			return nil
		case state == lifecycle.Failed:
			failed[id] = st.Run
		default:
			begun = state != lifecycle.Undoing && st.Attempts < r.attempts
		}
		_, err = r.enqueue(tx, id)
		return err
	})
	return begun, err
}

// enqueue is unique for each tenant, so the saga is one, however many processes want it.
func (r *row) enqueue(tx sql.Tx, id string) (string, error) {
	return r.jobs.EnqueueTx(tx, jobs.Job{Kind: kind, Payload: []byte(id), Unique: id, MaxAttempts: jobAttempts})
}

// run is one attempt of the job: one dispatch at most, with its result written.
func (r *row) run(ctx context.Context, j jobs.Job) error {
	id := string(j.Payload)
	if err := checkID(id); err != nil {
		r.log.Error("a job names no tenant that can be made and is dropped", "error", err)
		return nil
	}
	select {
	case <-r.booted:
	default:
		return jobs.SnoozeFor(waitEvery)
	}
	st, err := r.load(ctx, id)
	if err != nil || st.Status == string(lifecycle.Done) {
		return err
	}
	undo := st.Status == string(lifecycle.Undoing)
	if err = r.attempt(ctx, id, st); errors.Is(err, errLost) {
		return r.lost(ctx, j, undo)
	}
	return err
}

// attempt goes on with the saga of a tenant from st. It is errLost once another attempt did.
func (r *row) attempt(ctx context.Context, id string, st stepRow) error {
	switch {
	case st.Status == "" || st.Status == string(lifecycle.Failed): // a job of a failed saga is of an activation that wants the tenant
		st = stepRow{Tenant: id, Saga: lifecycle.SagaCreate, Step: lifecycle.Create.Name(), Status: string(lifecycle.Creating), Run: st.Run}
	case st.Attempts >= r.attempts:
		return r.exhausted(ctx, st, errors.New("the process ended during the last attempt"))
	}
	undo := st.Status == string(lifecycle.Undoing)

	rows, waits := r.listeners()
	if waits != "" {
		if text := detail(st, waits); st.Error != text {
			r.log.Info("the saga of a tenant waits", "tenant", id, "undo", undo, "for", waits)
			st.Error = text
			if err := r.save(ctx, &st); err != nil {
				return err
			}
		}
		return jobs.SnoozeFor(waitEvery)
	}
	h, err := r.mint.Mint(id)
	if err != nil {
		return err
	}
	st.Attempts++ // before the dispatch, so one that kills the process counts, and one that lost the row asks nobody
	if err := r.save(ctx, &st); err != nil {
		return err
	}
	// Each listener is in one of the two audiences. No tree of a tenant is: Listen refuses a
	// row there.
	err = lifecycle.Dispatch(tenants.With(ctx, h), r.create, []kernel.Audience{kernel.Unscoped, r.rows.Artifacts()}, rows, undo)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) { // of the job: the step failed, and that is written
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), writeLate)
		defer cancel()
	}
	switch {
	case ctx.Err() != nil: // the row or the provider of jobs unloads, and the job runs again
		return ctx.Err()
	case err == nil && undo:
		st.Status = string(lifecycle.Failed)
		r.log.Error("a tenant was not made and its steps are undone; the next activation of the row tries again", "tenant", id, "error", st.Error)
		return r.end(ctx, &st, "failed")
	case err == nil:
		st.Status, st.Error = string(lifecycle.Done), ""
		r.log.Info("a tenant is made", "tenant", id, "attempts", st.Attempts)
		return r.end(ctx, &st, "ok")
	case !undo && errors.Is(err, lifecycle.ErrNotYet):
		st.Attempts--
		if text := detail(st, err.Error()); st.Error != text {
			r.log.Info("a step of the saga of a tenant waits", "tenant", id, "for", err)
			st.Error = text
		}
		return errors.Join(r.save(ctx, &st), jobs.SnoozeFor(stepEvery))
	case st.Attempts >= r.attempts:
		return r.exhausted(ctx, st, err)
	}
	r.log.Warn("a step of the saga of a tenant failed", "tenant", id, "undo", undo, "attempt", st.Attempts, "error", err)
	st.Error = detail(st, err.Error())
	return errors.Join(err, r.end(ctx, &st, "error")) // the job runs again after its backoff
}

// end writes how an attempt ended, and counts it once that is written.
func (r *row) end(ctx context.Context, st *stepRow, outcome string) error {
	err := r.save(ctx, st)
	if err == nil {
		r.ends.Record(ctx, 1, outcome)
	}
	return err
}

// exhausted ends the phase of st, whose last attempt failed with err: the undo follows the
// steps, and nothing the undo.
func (r *row) exhausted(ctx context.Context, st stepRow, err error) error {
	st.Error = detail(st, err.Error())
	if st.Status == string(lifecycle.Creating) {
		r.log.Error("a tenant is not made and its steps are undone", "tenant", st.Tenant, "attempts", st.Attempts, "error", err)
		st.Status, st.Attempts = string(lifecycle.Undoing), 0
		if err := r.end(ctx, &st, "error"); err != nil {
			return err
		}
		return jobs.SnoozeFor(0)
	}
	st.Status = string(lifecycle.Failed)
	r.log.Error("the steps of a tenant are not all undone; the next activation of the row makes the tenant again", "tenant", st.Tenant, "error", err)
	return r.end(ctx, &st, "failed")
}

// lost ends an attempt whose saga another one went on with: this process stood still for so long
// that the provider of jobs gave its job away. What its dispatch did last may be the opposite of
// what the other one recorded. That phase then runs again, with all its attempts.
func (r *row) lost(ctx context.Context, j jobs.Job, undo bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeLate) // the time of the job may be over
	defer cancel()
	id, job, ended := string(j.Payload), "", false
	enqueue := func(tx sql.Tx) (err error) { job, err = r.enqueue(tx, id); return err }
	if err := r.db.InTx(ctx, func(tx sql.Tx) error {
		st, err := read(ctx, tx, id)
		if err != nil {
			return err
		}
		state := lifecycle.State(st.Status)
		again, over := lifecycle.Undoing, lifecycle.Failed
		if undo {
			again, over = lifecycle.Creating, lifecycle.Done
		}
		if state != again && state != over {
			ended = state == lifecycle.Failed || state == lifecycle.Done
			return nil
		}
		r.log.Warn("an attempt of a saga that stood still ended behind another one, and what it did is made good", "tenant", id, "undo", undo, "state", again)
		st.Status, st.Attempts = string(again), 0
		if err := swap(ctx, tx, &st); err != nil {
			return err
		}
		return enqueue(tx)
	}); errors.Is(err, errLost) { // to one that wrote behind the read
		return r.lost(ctx, j, undo)
	} else if err != nil || ended {
		return err
	}
	// The job of the other attempt holds the key until it has ended, which may be now.
	if job == j.ID {
		select {
		case <-time.After(waitEvery):
		case <-ctx.Done():
		}
		if err := r.db.InTx(ctx, enqueue); err != nil {
			return err
		}
	}
	return jobs.SnoozeFor(waitEvery)
}

// detail is the error column of st with text in it: beside why the steps failed, once they
// are undone.
func detail(st stepRow, text string) string {
	// PostgreSQL stores no NUL and no broken UTF-8, and text is that of a listener.
	text = strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", ""), "?")
	if len(text) > detailBytes {
		text = strings.ToValidUTF8(text[:detailBytes], "")
	}
	if st.Status != string(lifecycle.Undoing) {
		return text
	}
	why, _, _ := strings.Cut(st.Error, undoMark)
	return why + undoMark + text
}

// listeners returns the ids of the rows of the committed generation that declare
// tenant/create, or what the saga waits for: a listener that is absent would lose its one
// chance to do its step. A row that admission detached is waited for as a gate waits for it,
// until an operator disables it, on every hook where nothing says which (ADR-066 decision 6).
// A row of tenant scope hears no saga.
func (r *row) listeners() (ids []string, waits string) {
	gen, ok := r.rows.Committed(composition.ScopeProcess)
	if !ok {
		return nil, "a committed generation"
	}
	hears := func(x composition.Row) bool { return slices.Contains(x.Hooks, lifecycle.Create.Name()) }
	for _, x := range gen.Rows {
		switch {
		case !hears(x):
		case x.State != kernel.Active:
			return nil, fmt.Sprintf("row %q, which is %s", x.ID, x.State)
		default:
			ids = append(ids, x.ID)
		}
	}
	for _, x := range gen.Unmounted {
		if x.Denied && !x.Scoped && (x.Hooks == nil || hears(x)) {
			return nil, fmt.Sprintf("row %q, which admission detached", x.ID)
		}
	}
	return ids, ""
}

// read returns the saga of a tenant, the zero row for none.
func read(ctx context.Context, tx sql.Tx, id string) (stepRow, error) {
	st, err := sql.Exec(ctx, tx, getStep, stepKey{id, lifecycle.SagaCreate, lifecycle.Create.Name()})
	if errors.Is(err, sql.ErrNotFound) {
		return stepRow{}, nil
	}
	return st, err
}

func (r *row) load(ctx context.Context, id string) (st stepRow, err error) {
	err = r.db.InTx(ctx, func(tx sql.Tx) error { st, err = read(ctx, tx, id); return err })
	return st, err
}

func (r *row) save(ctx context.Context, st *stepRow) error {
	return r.db.InTx(ctx, func(tx sql.Tx) error { return swap(ctx, tx, st) })
}

// swap writes st over the row that it was read from, and is errLost where that is not there
// any more. The first row of a saga has none before it, and the second of two is an error.
func swap(ctx context.Context, tx sql.Tx, st *stepRow) error {
	if st.Run > 0 {
		if _, err := sql.Exec(ctx, tx, dropStep, stepRun{st.Tenant, st.Saga, st.Step, st.Run}); errors.Is(err, sql.ErrNotFound) {
			return errLost
		} else if err != nil {
			return err
		}
	}
	st.Run, st.UpdatedAt = st.Run+1, time.Now().UTC()
	_, err := sql.Exec(ctx, tx, addStep, *st)
	return err
}

type view struct{ r *row }

func (v view) Status(ctx context.Context) (lifecycle.Status, error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return lifecycle.Status{}, fmt.Errorf("tenant-lifecycle after release: %w", kernel.ErrInactive)
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return lifecycle.Status{}, lifecycle.ErrTenantRequired
	}
	st, err := v.r.load(ctx, h.Tenant())
	if err != nil {
		return lifecycle.Status{}, err
	}
	if st.Status == "" {
		return lifecycle.Status{}, lifecycle.ErrNotFound
	}
	return lifecycle.Status{Saga: st.Saga, State: lifecycle.State(st.Status), Attempts: int(st.Attempts), Detail: st.Error, UpdatedAt: st.UpdatedAt}, nil
}
