// SPDX-License-Identifier: Apache-2.0

// Package core is the provider behind plugins/jobs-queue: core.go holds the row, its
// config and the purge, view.go what a consumer gets, client.go the client of River that
// works the jobs, bell.go when it looks for them, claim.go which of them it takes, beat.go
// the signs of life of the clients, handlers.go the handler table, schedule.go the periodic
// schedules, bucket.go the token bucket, kinds.go the names and migrate.go the schema.
package core

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ID is the plugin id.
const ID = "aiops/jobs-queue"

// Config is the row config.
type Config struct {
	// RatePerMinute is the token bucket of each tenant and job kind that has no Limit of its
	// own: how many jobs start in a minute, and how many may start at once after a pause. 0
	// starts none, the seals of the audit chains among them, and -1 sets no bucket.
	RatePerMinute int `json:"ratePerMinute" default:"-1"`
	// Workers is how many jobs of one queue class this process runs at a time.
	Workers int `json:"workers" default:"10"`
	// JobTimeout ends the context of an attempt.
	JobTimeout time.Duration `json:"jobTimeout" default:"15m"`
	// RescueAfter is how long an attempt may run before the leader takes it for stuck and
	// gives the job to another one. The default is jobTimeout and an hour. The jobs of a
	// process that is gone wait for about a minute and a half, however long this is.
	RescueAfter time.Duration `json:"rescueAfter"`
	// SoftStop is how long a running handler has before its context ends when the row
	// unloads. The drain deadline of the launcher has to be five seconds longer, in which
	// the results are written.
	SoftStop time.Duration `json:"softStop" default:"3s"`
	// How long a finished job is kept, by how it ended.
	KeepCompleted time.Duration `json:"keepCompleted" default:"24h"`
	KeepCancelled time.Duration `json:"keepCancelled" default:"24h"`
	KeepDiscarded time.Duration `json:"keepDiscarded" default:"168h"`
}

// maxWorkers is River's bound for one queue.
const maxWorkers = river.QueueNumWorkersMax

// Validate checks a config and fills in the default of RescueAfter.
func Validate(cfg *Config) error {
	if cfg.RescueAfter == 0 {
		cfg.RescueAfter = cfg.JobTimeout + time.Hour
	}
	switch {
	case cfg.RatePerMinute < -1:
		return errors.New("jobs-queue: ratePerMinute must be -1, for no bucket, or more")
	case cfg.Workers < 1 || cfg.Workers > maxWorkers:
		return errors.New("jobs-queue: workers must be from 1 to 10000")
	case cfg.JobTimeout <= 0 || cfg.SoftStop <= 0:
		return errors.New("jobs-queue: jobTimeout and softStop must be positive")
	case cfg.RescueAfter <= cfg.JobTimeout:
		return errors.New("jobs-queue: rescueAfter must be longer than jobTimeout, or the leader gives away a job that still runs")
	case cfg.KeepCompleted <= 0 || cfg.KeepCancelled <= 0 || cfg.KeepDiscarded <= 0:
		return errors.New("jobs-queue: keepCompleted, keepCancelled and keepDiscarded must be positive")
	}
	return nil
}

type row struct {
	act     *kernel.Context
	cfg     Config
	log     *slog.Logger
	drv     driver.Driver
	modules launch.ModuleTable
	mint    tenants.Mint
	clk     clock.Clock
	kv      kv.KV
	took    metrics.Instrument

	// inserts writes jobs, and cancels them, in transactions that it is given. It has no
	// pool and works nothing.
	inserts  *river.Client[pgx.Tx]
	handlers table
	running  attempts
	bucket   sync.Mutex // one step of a token bucket at a time in a process

	life  context.Context // of the client, which stop ends once the row unloads
	stop  context.CancelFunc
	joins chan struct{} // full while a queue joins the client

	mu        sync.Mutex
	client    *river.Client[pgx.Tx] // the one that works the jobs, once it is made
	schedules map[scheduleID]*schedule
	waits     map[waiting]awaited
	offers    map[int64]offer  // by job id
	bells     map[string]*bell // by queue
	pace      time.Duration    // between two looks for the jobs of a queue for which nothing rings
}

// Apply provides jobs. On the worker role the row also works them; on the edge and api
// roles it only inserts (03-c3-kernel.md section 9 and A19).
func Apply(c *kernel.Context, cfg *Config) error {
	r := &row{act: c, cfg: *cfg, log: kernel.LoggerKey.Of(c).For(c), drv: driver.DriverKey.Of(c), modules: launch.ModuleTableKey.Of(c),
		mint: tenants.MintKey.Of(c), clk: clock.Key.Of(c), kv: kv.Key.Of(c), schedules: map[scheduleID]*schedule{}, joins: make(chan struct{}, 1), waits: map[waiting]awaited{}, offers: map[int64]offer{},
		took: metrics.For(c).Histogram("aiops_jobs_run_seconds", "The time of an attempt of a job.",
			[]float64{.01, .05, .25, 1, 5, 15, 60, 180, 600, 900}, // seconds: a handler may write one row or wait minutes for a model, up to jobTimeout
			"kind", "outcome")}
	var err error
	if r.inserts, err = river.NewClient(riverpgxv5.New(nil), &river.Config{Schema: schema, Logger: r.log, Hooks: []rivertype.Hook{&due{}},
		FetchCooldown: river.FetchCooldownMin, // it fetches nothing, and rings for a queue once in this time
	}); err != nil {
		return err
	}
	if err := jobs.Key.ProvideFor(c, func(caller *kernel.Context) jobs.Jobs { return &view{r, caller} }); err != nil {
		return err
	}
	if err := launch.DrainedKey.Of(c).Register(c, jobs.Key, r.drained); err != nil {
		return err
	}
	c.When([]kernel.Dep{kernel.Need(sd.Key)}, func(w *kernel.Context) error {
		return sd.Key.Of(w).Declare(w, sd.KindJobs, r.reconcile)
	})
	if role, _ := launch.CmdlineKey.Of(c).Flag("role"); role == "" || role == launch.RoleAll || role == "worker" {
		r.life, r.stop = context.WithCancel(context.WithoutCancel(c.Std()))
		c.Go("jobs-queue client", r.work)
		c.Go("jobs-queue doorbell", r.listen)
		c.Go("jobs-queue end", r.end)
	}
	return nil
}

// drained counts the jobs of every plugin and tenant in every state. It takes no lease on
// the row, since the launcher asks a last time from the disposer of the registration, when
// the row has quiesced and its client has stopped (ADR-064 decisions 29 and 30).
func (r *row) drained(ctx context.Context) (empty bool, err error) {
	pool, err := r.drv.Pool(ctx)
	if err != nil {
		return false, err
	}
	err = pool.QueryRow(ctx, "SELECT NOT EXISTS (SELECT 1 FROM river_job)").Scan(&empty)
	return empty && err == nil, err
}

// reconcile is the reconciler of the job kinds: a namespace of theirs is rows alone, so
// there is nothing to create. A purge drops the jobs of one plugin and tenant in every
// state, running ones too, whose result then finds no row, and their token buckets. Under the
// reserved id of the platform it drops the jobs that have no tenant as well: those are its.
func (r *row) reconcile(ctx context.Context, op sd.Operation, scope string) error {
	if op != sd.OpPurge {
		return nil
	}
	h, err := handleOf(ctx)
	if err != nil {
		return err
	}
	linked, err := r.linked()
	if err != nil {
		return err
	}
	of := []string{h.Tenant()}
	if h.Tenant() == tenants.Platform {
		of = append(of, "")
	}
	kinds := map[string]bool{}
	for name, k := range linked {
		if k.plugin == scope {
			kinds[name] = true
		}
	}
	if err := r.drv.InTx(ctx, func(tx sql.Tx) error {
		rows, err := r.drv.Pgx(tx).Query(ctx, `WITH gone AS (DELETE FROM river_job WHERE scope = $1 AND tenant_id = ANY ($2) RETURNING kind)
			SELECT DISTINCT kind FROM gone`, scope, of)
		if err != nil {
			return err
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, name := range names {
			kinds[name] = true
		}
		return err
	}); err != nil {
		return err
	}
	for name := range kinds {
		if err := r.kv.Delete(ctx, bucketKey(name)); err != nil {
			return err
		}
	}
	return nil
}
