// SPDX-License-Identifier: Apache-2.0

// Package hub is the provider behind plugins/change-hub: hub.go holds the row and its config,
// store.go its schema, ledger.go the moves of a change, view.go what a consumer of changes calls,
// token.go the tokens and their key, checks.go the verifiers and the jobs, routes.go /v1/changes, and
// candidates.go what changed on what an incident is about.
package hub

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config.
type Config struct {
	// TokenTTL is how long a token opens the way to a write credential.
	TokenTTL time.Duration `json:"tokenTTL" default:"5m"`
	// RotateEvery is how long a key signs tokens.
	RotateEvery time.Duration `json:"rotateEvery" default:"24h"`
	// VerifyWindow is how long the checks after a write go on, where the catalogue of the executor
	// names no window of the action.
	VerifyWindow time.Duration `json:"verifyWindow" default:"5m"`
	// CandidateLookback is how long before the first alert of an incident a change is a candidate.
	CandidateLookback time.Duration `json:"candidateLookback" default:"24h"`
	Guard             Guard         `json:"guard"`
}

// Guard bounds the calls of a verifier for each row and tenant.
type Guard struct {
	// Deadline bounds one call, and InFlight how many run at once.
	Deadline time.Duration `json:"deadline" default:"15s"`
	InFlight int           `json:"inFlight" default:"8"`
	// BreakAfter is how many failures in a row open the breaker, which lets a trial through once
	// each Rest.
	BreakAfter int           `json:"breakAfter" default:"5"`
	Rest       time.Duration `json:"rest" default:"15s"`
}

const (
	longest = 5 * time.Minute  // that one call of an executor may take (ADR-019 decision 4)
	think   = 2 * time.Second  // of the listeners of one check of the gate (ADR-066 decision 7)
	beat    = 10 * time.Second // between two signs of life of the process that signed an open token
	silent  = time.Minute      // without one, after which that process counts as gone
	askFor  = time.Hour        // that a change waits for an approval that cannot even be asked for
)

const maxTokenTTL = time.Hour

// Validate refuses a config under which a token would outlive its key or a check never end.
func Validate(cfg *Config) error {
	switch {
	case cfg.TokenTTL < time.Second || cfg.TokenTTL > maxTokenTTL:
		return errors.New("tokenTTL must be from 1s to 1h")
	case cfg.RotateEvery < cfg.TokenTTL+longest:
		return fmt.Errorf("rotateEvery must be %s more than tokenTTL at least, the longest call that may still report", longest)
	case cfg.VerifyWindow < time.Second || cfg.VerifyWindow > 24*time.Hour:
		return errors.New("verifyWindow must be from 1s to 24h")
	case cfg.CandidateLookback < time.Minute || cfg.CandidateLookback > 30*24*time.Hour:
		return errors.New("candidateLookback must be from 1m to 720h")
	case cfg.Guard.Deadline <= 0 || cfg.Guard.Rest <= 0 || cfg.Guard.InFlight < 1 || cfg.Guard.BreakAfter < 1:
		return errors.New("deadline, inFlight, breakAfter and rest of guard must be positive")
	}
	return nil
}

// row is one activation.
type row struct {
	act      *kernel.Context
	cfg      *Config
	log      *slog.Logger
	db       sql.DB
	audit    audit.Audit
	events   events.Events
	jobs     jobs.Jobs
	clock    clock.Clock
	approval approval.Approval
	dir      tenants.Tenants
	trees    func(context.Context) error
	gate     gate.Checker[changes.GateRequest, changes.Ruling]
	table    *tenants.Table[check]
	guard    *guard.Guard
	checked  metrics.Instrument
	keys     ring
	open     *Memory
	pii      atomic.Pointer[pii.PII] // nil while nothing scrubs
}

// Apply provides changes and verifiers. Every role answers; the jobs run where the provider of jobs
// works them, on the worker role.
func (m *Memory) Apply(c *kernel.Context, cfg *Config) error {
	dir, comp, clk, log := tenants.Key.Of(c), composition.Key.Of(c), clock.Key.Of(c), kernel.LoggerKey.Of(c).For(c)
	r := &row{open: m, act: c, cfg: cfg, log: log, db: sql.Key.Of(c), audit: audit.Key.Of(c), events: events.Key.Of(c), jobs: jobs.Key.Of(c), clock: clk,
		approval: approval.Key.Of(c), dir: dir, trees: tenanttrees.Follow(c), gate: changes.PreDispatch.Bind(c, dir, comp), table: tenants.NewTable[check](c, verifiers.Key, dir, comp),
		guard:   guard.New(guard.Limits{Deadline: cfg.Guard.Deadline, InFlight: cfg.Guard.InFlight, BreakAfter: cfg.Guard.BreakAfter, Rest: cfg.Guard.Rest}, clk.Now, log.With("registry", verifiers.Key.Name())),
		checked: metrics.For(c).Counter("aiops_verify_checks_total", "The checks after a write, by what each asks and what it found.", "question", "finding")}
	if err := r.keys.rotate(r.now(), cfg.RotateEvery); err != nil {
		return err
	}
	for kind, h := range map[string]jobs.Handler{AskKind: r.asks, WatchKind: r.watches, VerifyKind: r.verifies} {
		if err := r.jobs.Handle(c, kind, h); err != nil {
			return err
		}
	}
	if err := r.events.Subscribe(c, approval.TopicDecided, r.decided); err != nil {
		return err
	}
	c.When([]kernel.Dep{kernel.Need(signals.Key)}, r.harvests)
	c.Defer("open calls", func(context.Context) error { m.leave(r); return nil })
	for nonce, o := range m.of(nil) {
		if err := r.gone(tenants.With(c.Std(), o.handle), o.change, nonce); err != nil {
			r.log.Warn("a call that a restart cut is not yet recorded as lost, and its job sees to it", "change", o.change, "error", err)
		}
	}
	r.serve(c)
	c.Go("tokens", func(ctx context.Context) error { r.beats(ctx); return nil })
	if err := changes.Key.Provide(c, view{r}); err != nil {
		return err
	}
	return verifiers.Key.Provide(c, registry{r})
}

func (r *row) enter(ctx context.Context) (h tenants.Handle, leave func(), err error) {
	leave, ok := r.act.Enter()
	if !ok {
		return h, func() {}, fmt.Errorf("change-hub after release: %w", kernel.ErrInactive)
	}
	if h, _ = tenants.FromContext(ctx); h.Tenant() == "" {
		return h, leave, tenants.ErrNoTenant
	}
	return h, leave, ctx.Err()
}

// now is the time as the tables keep it.
func (r *row) now() time.Time { return r.clock.Now().UTC().Truncate(time.Microsecond) }

// beats rotates the key when it is due and says that the open calls of this process have somebody
// who can still take their report. The key is in the memory of each process, so no job of the queue,
// which one process runs, could rotate it.
func (r *row) beats(ctx context.Context) {
	for {
		t, err := r.clock.After(r.act, beat)
		if err != nil {
			return // the row unloads
		}
		select {
		case <-t.C():
		case <-ctx.Done():
			return
		}
		if err := r.keys.rotate(r.now(), r.cfg.RotateEvery); err != nil {
			r.log.Error("the key of the change tokens was not rotated and is tried again", "in", beat, "error", err)
		}
		for token, o := range r.open.of(r) {
			err := r.db.InTx(tenants.With(ctx, o.handle), func(tx sql.Tx) error {
				_, err := sql.Exec(ctx, tx, seeCall, seen{o.change, token, r.now()})
				return err
			})
			switch {
			case errors.Is(err, sql.ErrNotFound):
				r.open.drop(token) // it ended without us
			case err != nil && ctx.Err() == nil:
				r.log.Warn("the ledger does not hear that a call is still open", "change", o.change, "error", err)
			}
		}
	}
}

// judge has the listeners of the gate judge q, and says who objects. An error says that nobody could
// be asked, or that nobody but a listener that could not be objects, which decides nothing (ADR-046
// decision 6): the change stays as it is, and there is no token.
func (r *row) judge(ctx context.Context, q changes.GateRequest) (changes.Ruling, string, error) {
	if err := r.trees(ctx); err != nil {
		return changes.Deny, "", err
	}
	to, err := r.dir.Audience(ctx)
	if err != nil {
		return changes.Deny, "", err
	}
	within, cancel := context.WithTimeout(ctx, think)
	defer cancel()
	d := r.gate.Check(within, to, q)
	if err := ctx.Err(); err != nil {
		return changes.Deny, "", err // the caller left: that says nothing of the change
	}
	var who []string
	var faults []error
	for _, v := range d.Votes {
		switch {
		case v.Err != nil:
			faults = append(faults, v.Err)
		case v.Verdict == d.Verdict:
			who = append(who, cmp.Or(v.Row, "with no id"))
		}
	}
	if len(who) == 0 && len(faults) > 0 {
		return changes.Deny, "", errors.Join(faults...)
	}
	return d.Verdict, "of the row " + strings.Join(who, " and the row "), nil
}
