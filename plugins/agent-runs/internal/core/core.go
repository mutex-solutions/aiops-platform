// SPDX-License-Identifier: Apache-2.0

// Package core is the dispatcher of agent-runs (ADR-051; 05-c3-pillars.md section 5.4). This file has
// the row and its registry, run.go the way of a run, and store.go its schema.
package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is what the row config says.
type Config struct {
	Default string
	// Selected returns the harness that the tenant of ctx selects for a pillar, "" for none, and
	// whether an operator lets tenants select it.
	Selected   func(ctx context.Context, pillar string) (name string, allowed bool, err error)
	Cold       time.Duration
	Slots      int64
	Tiers      harnesses.TierRange
	BreakAfter int
	Rest       time.Duration
}

// MostSlots is how many runs a tenant has at once at the most (00-decisions.md section 5.5).
const MostSlots = 2

const (
	inFlight = 8                // runs of one harness for a tenant, above the slots
	longest  = 24 * time.Hour   // of a run, whose own deadline is the one that holds
	poll     = time.Second      // for the steps that another process writes
	late     = 10 * time.Second // for what is written after the end of a caller
)

// dispatcher is one activation of the row.
type dispatcher struct {
	Config
	act      *kernel.Context
	log      *slog.Logger
	db       sql.DB
	jobs     jobs.Jobs
	clk      clock.Clock
	leases   limiter.Limiter
	models   llm.Gateway
	tools    tools.Registry
	switches launch.KillSwitches
	comp     composition.Reader
	tenants  tenants.Tenants
	authz    tenants.Authz
	trees    func(context.Context) error // tenanttrees.Trees.Ensure
	table    *harnesses.Table
	first    kernel.WaterfallDispatcher[*harnesses.First, []harnesses.Block]
	judge    kernel.WaterfallDispatcher[*harnesses.Check, *harnesses.Checked]
	guard    *guard.Guard
	worker   bool // this process works runs, and else hands them over
	ended    metrics.Instrument
	took     metrics.Instrument
	dropped  metrics.Instrument

	mu     sync.Mutex
	texts  content.Content // of the pillars, nil while nothing provides content
	live   map[*harnesses.Live]bool
	change map[[2]string]*watch // of the runs that somebody follows, by tenant and id
}

// Apply provides harnesses on c.
func Apply(c *kernel.Context, cfg Config) error {
	role, _ := launch.CmdlineKey.Of(c).Flag("role")
	dir, comp, clk, m, log := tenants.Key.Of(c), composition.Key.Of(c), clock.Key.Of(c), metrics.For(c), kernel.LoggerKey.Of(c).For(c)
	d := &dispatcher{Config: cfg, act: c, log: log, db: sql.Key.Of(c), jobs: jobs.Key.Of(c), clk: clk, leases: limiter.Key.Of(c), models: llm.Key.Of(c), tools: tools.Key.Of(c),
		switches: launch.KillSwitchesKey.Of(c), comp: comp, tenants: dir, authz: tenants.AuthzKey.Of(c), trees: tenanttrees.Follow(c), table: harnesses.NewTable(c, dir, comp),
		first: harnesses.FirstMessage.Bind(c), judge: harnesses.RunAnswer.Bind(c),
		guard:  guard.New(guard.Limits{Deadline: longest, InFlight: inFlight, BreakAfter: cfg.BreakAfter, Rest: cfg.Rest}, clk.Now, log.With("registry", harnesses.Key.Name())),
		worker: role == "" || role == launch.RoleAll || role == "worker",
		ended:  m.Counter("aiops_agent_run_total", "The runs that ended, by why.", "kind", "harness", "stopped_by"),
		took: m.Histogram("aiops_investigation_run_seconds", "The time of an investigation, from the start of the attempt that ended it: what waited for a slot, a budget or a harness is not in it.",
			[]float64{5, 15, 30, 60, 120, 180, 300, 600, 1200}, "harness", "stopped_by"),
		dropped: m.Counter("aiops_agent_run_step_dropped_total", "The steps that a harness sent and that were not kept.", "why"),
		live:    map[*harnesses.Live]bool{}, change: map[[2]string]*watch{}}
	reads := func(from content.Content) { d.mu.Lock(); defer d.mu.Unlock(); d.texts = from }
	c.When([]kernel.Dep{kernel.Need(content.Key)}, func(w *kernel.Context) error {
		reads(content.Key.Of(w))
		w.Defer("the texts of the pillars", func(context.Context) error { reads(nil); return nil })
		return nil
	})
	if d.worker {
		if err := d.jobs.Handle(c, JobKind, d.work); err != nil {
			return err
		}
	}
	return harnesses.Key.Provide(c, registry{d})
}

// registry is what the row serves: the methods of harnesses.Registry and no other.
type registry struct{ d *dispatcher }

func (r registry) Register(c *kernel.Context, name string, h harnesses.Harness) error {
	is, err := r.d.table.Register(c, name, h, harnesses.MadeGood()...)
	if err != nil {
		return err
	}
	r.d.log.Info("a harness is registered", "name", name, "id", is.ID, "version", is.Version, "upstream", is.Upstream, "departures", is.Departures)
	if is.Departs(harnesses.NativeReads) { // each of its runs says so too (harnesses.Result)
		r.d.log.Warn("a harness reads with toolsets and a credential of its own: its calls of tools pass no filter of the actor, no gate on effects, no cap on an answer, no scrub and no audit, and it answers the questions of those alone who may read all that it reads",
			"name", name, "reads", is.Reads)
	}
	return nil
}

func (r registry) Inventory() []harnesses.Entry { return r.d.table.Entries() }

// enter takes the lease of a call and returns the tenant of its handle.
func (d *dispatcher) enter(ctx context.Context) (tenants.Handle, func(), error) {
	leave, ok := d.act.Enter()
	if !ok {
		return tenants.Handle{}, nil, fmt.Errorf("agent-runs after release: %w", kernel.ErrInactive)
	}
	h, _ := tenants.FromContext(ctx)
	err := ctx.Err()
	if err == nil && h.Tenant() == "" {
		err = tenants.ErrNoTenant
	}
	if err != nil {
		leave()
		return h, nil, err
	}
	return h, leave, nil
}

func (r registry) Get(ctx context.Context, run string) (*harnesses.Record, error) {
	_, leave, err := r.d.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	return r.d.record(ctx, run)
}

func (r registry) Leased(ctx context.Context, instance, run string) (*harnesses.Views, error) {
	h, leave, err := r.d.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	r.d.mu.Lock()
	defer r.d.mu.Unlock()
	return harnesses.Leased(slices.Collect(maps.Keys(r.d.live)), h, instance, run)
}

func (r registry) Views(_ context.Context, secret []byte) (*harnesses.Views, error) {
	leave, ok := r.d.act.Enter()
	if !ok {
		return nil, fmt.Errorf("agent-runs after release: %w", kernel.ErrInactive)
	}
	defer leave()
	r.d.mu.Lock()
	defer r.d.mu.Unlock()
	for l := range r.d.live {
		if l.Handle.Opens(secret) {
			return l.Views(), nil
		}
	}
	return nil, harnesses.ErrEnded
}

// watch is what those who follow a run wait for: next is closed at the next change that this process
// makes. The last one who goes takes it away.
type watch struct {
	next chan struct{}
	by   int
}

// watch has the caller follow a run until he calls leave.
func (d *dispatcher) watch(tenant, run string) (next func() <-chan struct{}, leave func()) {
	at := [2]string{tenant, run}
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.change[at]
	if w == nil {
		w = &watch{next: make(chan struct{})}
		d.change[at] = w
	}
	w.by++
	return func() <-chan struct{} { d.mu.Lock(); defer d.mu.Unlock(); return w.next }, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if w.by--; w.by == 0 {
			delete(d.change, at)
		}
	}
}

func (d *dispatcher) changed(tenant, run string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w := d.change[[2]string{tenant, run}]; w != nil {
		close(w.next)
		w.next = make(chan struct{})
	}
}

// Follow reads the rows. A step of this process wakes it at once.
//
// ponytail: a step of another process is seen within a second, since no definition gives a plugin the
// doorbell of the outbox. Take the doorbell when S9b splits the roles, for which the second is made.
func (r registry) Follow(ctx context.Context, run string, after int64, out func(*harnesses.Written) error) (*harnesses.Record, error) {
	d := r.d
	h, leave, err := d.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	next, gone := d.watch(h.Tenant(), run)
	defer gone()
	for {
		change := next() // before the rows are read
		rec, err := d.record(ctx, run)
		if err != nil && !errors.Is(err, harnesses.ErrNotFound) {
			return nil, err
		}
		for full := err == nil; full; { // the record was read first, so that no step of a run that has ended is missed
			steps, err := d.steps(ctx, run, after)
			if err != nil {
				return nil, err
			}
			for _, w := range steps {
				if err := out(w); err != nil {
					return nil, err
				}
				after = w.Seq
			}
			full = len(steps) == page
		}
		if err == nil && rec.Result.StoppedBy != "" {
			return rec, nil
		}
		again := time.NewTimer(poll)
		select {
		case <-change:
		case <-again.C:
		case <-ctx.Done():
		case <-d.act.Std().Done():
			err = kernel.ErrInactive
		}
		again.Stop()
		if err := cmp.Or(ctx.Err(), err); err != nil && !errors.Is(err, harnesses.ErrNotFound) {
			return nil, err
		}
	}
}
