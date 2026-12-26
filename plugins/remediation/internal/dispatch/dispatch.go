// SPDX-License-Identifier: Apache-2.0

// Package dispatch is the provider behind plugins/remediation: this file holds the row and what a
// consumer of executors calls, which writes nothing, and job.go the one job that applies.
package dispatch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config.
type Config struct {
	// Patience is how long after the vote that approved it a change may be written: it waits so long
	// for an executor that cannot plan or has no place for the call, for the gate, for the ledger to
	// hear of the vote, or for the job. Then it goes back for approval: nobody expects a write a day later.
	Patience time.Duration `json:"patience" default:"15m"`
	Guard    Guard         `json:"guard"`
}

// Guard bounds the calls of an executor for each row and tenant. An Apply and a Rollback have a cap
// and a breaker of their own, so that an executor which plans well and does not write is withheld too.
type Guard struct {
	// Deadline bounds a call that writes nothing. That of an Apply is in the catalogue of its
	// executor. InFlight is how many calls run at once.
	Deadline time.Duration `json:"deadline" default:"10s"`
	InFlight int           `json:"inFlight" default:"8"`
	// BreakAfter is how many failures in a row open the breaker, which lets a trial through once
	// each Rest.
	BreakAfter int           `json:"breakAfter" default:"5"`
	Rest       time.Duration `json:"rest" default:"15s"`
}

// Validate refuses a config that lets no call through, or has a change wait for ever.
func Validate(cfg *Config) error {
	if cfg.Patience < time.Second || cfg.Patience > 24*time.Hour {
		return errors.New("patience must be from 1s to 24h")
	}
	if g := cfg.Guard; g.Deadline <= 0 || g.Rest <= 0 || g.InFlight < 1 || g.BreakAfter < 1 {
		return errors.New("deadline, inFlight, breakAfter and rest of guard must be positive")
	}
	return nil
}

type row struct {
	act           *kernel.Context
	cfg           *Config
	log           *slog.Logger
	ledger        changes.Changes
	leases        credentials.Leases
	jobs          jobs.Jobs
	audit         audit.Audit
	clock         clock.Clock
	trees         func(context.Context) error
	table         *tenants.Table[executors.Executor]
	reads, writes *guard.Guard
	took          metrics.Instrument
}

// Apply provides executors.
func Apply(c *kernel.Context, cfg *Config) error {
	log, clk := kernel.LoggerKey.Of(c).For(c), clock.Key.Of(c)
	guarded := func(what string, deadline time.Duration) *guard.Guard {
		return guard.New(guard.Limits{Deadline: deadline, InFlight: cfg.Guard.InFlight, BreakAfter: cfg.Guard.BreakAfter, Rest: cfg.Guard.Rest},
			clk.Now, log.With("registry", executors.Key.Name(), "calls", what))
	}
	r := &row{act: c, cfg: cfg, log: log, ledger: changes.Key.Of(c), leases: credentials.Key.Of(c), jobs: jobs.Key.Of(c), audit: audit.Key.Of(c), clock: clk, trees: tenanttrees.Follow(c),
		table: tenants.NewTable[executors.Executor](c, executors.Key, tenants.Key.Of(c), composition.Key.Of(c)),
		reads: guarded("read", cfg.Guard.Deadline), writes: guarded("write", executors.MaxDeadline+ahead),
		took: metrics.For(c).Histogram("aiops_change_apply_seconds", "The time that an executor took for an Apply or a Rollback, by what became of it.",
			[]float64{.1, .5, 1, 5, 15, 30, 60, 120, 300}, "result")}
	if err := r.jobs.Handle(c, Kind, r.applies); err != nil {
		return err
	}
	if err := events.Key.Of(c).Subscribe(c, changes.TopicApproved, r.approved); err != nil {
		return err
	}
	return executors.Key.Provide(c, registry{r})
}

func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}

// find returns the executor that has the name for the tenant of ctx now.
func (r *row) find(ctx context.Context, name string) (e tenants.Entry[executors.Executor], err error) {
	if err = r.trees(ctx); err == nil {
		e, err = r.table.Lookup(ctx, name)
	}
	return e, err
}

// answers reports whether err is a refusal of the request, which no wait changes and which says
// nothing against the row of the executor.
func answers(err error) bool {
	return errors.Is(err, executors.ErrAction) || errors.Is(err, executors.ErrTarget) || errors.Is(err, executors.ErrParams)
}

// asks makes a call that writes nothing, which ends soon after the fiber of the executor or this one
// begins to unload. do gets the catalogue of the executor with it: read on its
// own, a catalogue that answers would close the breaker of an executor that does nothing else.
func (r *row) asks(ctx context.Context, name string, do func(context.Context, executors.Executor, *executors.Spec) error) error {
	e, err := r.find(ctx, name)
	if err != nil {
		return err
	}
	held, stop := guard.While(ctx, e.Std, r.act.Std())
	defer stop()
	var said error
	err = r.reads.Do(held, tenantOf(ctx), cmp.Or(e.Row, e.Name), e.Enter, func(ctx context.Context) error {
		s, err := e.Value.Describe(ctx)
		if err == nil {
			err = s.Check()
		}
		if err == nil {
			err = do(ctx, e.Value, s)
		}
		if answers(err) {
			said, err = err, nil
		}
		return err
	}, "executor", name)
	return cmp.Or(err, said)
}

// plans has the executor plan req, and says how long an Apply of the action may take.
func (r *row) plans(ctx context.Context, req *executors.PlanRequest) (p changes.Plan, limit time.Duration, err error) {
	err = r.asks(ctx, req.Executor, func(ctx context.Context, x executors.Executor, s *executors.Spec) error {
		a, err := s.Action(req.Action)
		if err != nil {
			return err
		}
		if err := a.Takes(req.Target); err != nil {
			return err
		}
		mine := *req
		mine.Params = slices.Clone(req.Params)
		found, err := x.Plan(ctx, &mine)
		if err != nil {
			return err
		}
		p, err = a.Plan(req, found)
		limit = a.Deadline
		return err
	})
	return p, limit, err
}

// registry is what the row provides: the methods of executors.Registry and no other, so whoever has
// the key can plan and read back, and has no way to a write.
type registry struct{ r *row }

func (g registry) enter(ctx context.Context) (leave func(), err error) {
	leave, ok := g.r.act.Enter()
	if !ok {
		return func() {}, fmt.Errorf("remediation after release: %w", kernel.ErrInactive)
	}
	if tenantOf(ctx) == "" {
		return leave, tenants.ErrNoTenant
	}
	return leave, ctx.Err()
}

func (g registry) Register(c *kernel.Context, name string, e executors.Executor) error {
	if e == nil {
		return executors.ErrExecutor
	}
	return c.Effect(executors.Label(name), func() (kernel.Disposer, error) { return g.r.table.Add(c, name, e) })
}

func (g registry) Inventory() []executors.Registration { return g.r.table.Inventory() }

func (g registry) Catalogue(ctx context.Context) (out []executors.ActionSpec, err error) {
	leave, err := g.enter(ctx)
	defer leave()
	if err == nil {
		err = g.r.trees(ctx)
	}
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, e := range g.r.table.All(ctx) {
		if err := g.r.asks(ctx, e.Name, func(_ context.Context, _ executors.Executor, s *executors.Spec) error {
			for _, a := range s.Actions {
				a.Executor, a.Params, a.Targets = e.Name, slices.Clone(a.Params), slices.Clone(a.Targets)
				out = append(out, a)
			}
			return nil
		}); err != nil {
			errs = append(errs, fmt.Errorf("the executor %q: %w", e.Name, err))
		}
	}
	return out, errors.Join(errs...)
}

func (g registry) Plan(ctx context.Context, req *executors.PlanRequest) (p changes.Plan, err error) {
	leave, err := g.enter(ctx)
	defer leave()
	if err == nil {
		p, _, err = g.r.plans(ctx, req)
	}
	return p, err
}

func (g registry) Verify(ctx context.Context, c changes.Change) (out executors.Readback, err error) {
	leave, err := g.enter(ctx)
	defer leave()
	if err != nil {
		return out, err
	}
	err = g.r.asks(ctx, c.Plan.Executor, func(ctx context.Context, x executors.Executor, _ *executors.Spec) error {
		got, err := x.Verify(ctx, &executors.ReadbackRequest{Plan: c.Plan.Clone()})
		if err == nil {
			err = got.Check()
		}
		if err == nil {
			out = *got
		}
		return err
	})
	return out, err
}
