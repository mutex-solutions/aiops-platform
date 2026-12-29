// SPDX-License-Identifier: Apache-2.0

// Package core is the dispatcher of tools (05-c3-pillars.md section 5.5; ADR-053 part 2). This file
// has the row and what a run is offered, and call.go the way of a call to its tool.
package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config. Its numbers are those of ADR-053 decision 10.
type Config struct {
	// MaxOutput is the most bytes that the model sees of an answer.
	MaxOutput int    `json:"maxOutput" default:"32768"`
	Leases    Leases `json:"leases"`
	Guard     Guard  `json:"guard"`
}

// Leases bound the calls that are under way at once, over every replica.
type Leases struct {
	PerRun    int64 `json:"perRun" default:"4"`
	PerTenant int64 `json:"perTenant" default:"8"`
	// Wait is how long a call that finds no lease waits before it is refused.
	Wait time.Duration `json:"wait" default:"5s"`
}

// Guard bounds the calls of the tools of a row for each tenant.
type Guard struct {
	// Deadline bounds one call. It is above the 30 seconds that the client of a tool gives a store,
	// which says more of what went wrong.
	Deadline time.Duration `json:"deadline" default:"35s"`
	// InFlight is how many calls run at once.
	InFlight int `json:"inFlight" default:"8"`
	// BreakAfter is how many failures in a row open the breaker, which lets a trial through once each
	// Rest.
	BreakAfter int           `json:"breakAfter" default:"5"`
	Rest       time.Duration `json:"rest" default:"15s"`
}

// Validate refuses a config under which no call is served, or an answer is longer than the
// definition allows.
func Validate(cfg *Config) error {
	switch {
	case cfg.MaxOutput < tools.MinOutput || cfg.MaxOutput > tools.MaxOutput:
		return fmt.Errorf("maxOutput must be from %d to %d", tools.MinOutput, tools.MaxOutput)
	case cfg.Leases.PerRun < 1 || cfg.Leases.PerTenant < 1 || cfg.Leases.PerRun > limiter.MaxLimit || cfg.Leases.PerTenant > limiter.MaxLimit || cfg.Leases.Wait < 0:
		return errors.New("perRun and perTenant of leases must be positive, and wait not negative")
	case cfg.Guard.Deadline <= 0 || cfg.Guard.Rest <= 0 || cfg.Guard.InFlight < 1 || cfg.Guard.BreakAfter < 1:
		return errors.New("deadline, inFlight, breakAfter and rest of guard must be positive")
	}
	return nil
}

const (
	hookTime     = time.Second      // for the listeners of a hook, as ADR-066 decision 7 has it for a notice
	describeTime = 5 * time.Second  // for a tool to say what it is, or whether a tenant has what it needs
	late         = 10 * time.Second // for what is still to do after a call, when the caller has left
)

// tool is one registration.
type tool struct {
	tools.Tool
	spec tools.ToolSpec // as a run is offered it
	opts tools.Options
}

// dispatcher is one activation of the row.
type dispatcher struct {
	Config
	act     *kernel.Context
	log     *slog.Logger
	pii     pii.PII
	audit   audit.Audit
	leases  limiter.Limiter
	clk     clock.Clock
	tenants tenants.Tenants
	authz   tenants.Authz
	table   *tenants.Table[tool]
	trees   func(context.Context) error // tenanttrees.Trees.Ensure
	gate    gate.Checker[tools.Call, tools.Verdict]
	caps    kernel.WaterfallDispatcher[tools.Answered, int]
	count   metrics.Instrument

	calls, asks *guard.Guard // of Invoke, and of Describe
}

// Apply provides tools on c.
func Apply(c *kernel.Context, cfg *Config) error {
	dir, comp, log, clk := tenants.Key.Of(c), composition.Key.Of(c), kernel.LoggerKey.Of(c).For(c), clock.Key.Of(c)
	guarded := func(what string, deadline time.Duration, inFlight int) *guard.Guard {
		return guard.New(guard.Limits{Deadline: deadline, InFlight: inFlight, BreakAfter: cfg.Guard.BreakAfter, Rest: cfg.Guard.Rest},
			clk.Now, log.With("registry", tools.Key.Name(), "calls", what))
	}
	d := &dispatcher{Config: *cfg, act: c, log: log, pii: pii.Key.Of(c), audit: audit.Key.Of(c), leases: limiter.Key.Of(c), clk: clk,
		tenants: dir, authz: tenants.AuthzKey.Of(c), table: tenants.NewTable[tool](c, tools.Key, dir, comp), trees: tenanttrees.Follow(c),
		gate: tools.PreExecute.Bind(c, dir, comp), caps: tools.PostExecute.Bind(c),
		count: metrics.For(c).Counter("aiops_tool_call_total", "The calls of tools, by how they ended.", "tool", "status"),
		calls: guarded("invoke", cfg.Guard.Deadline, cfg.Guard.InFlight), asks: guarded("describe", describeTime, 64)}
	return tools.Key.Provide(c, registry{d})
}

// registry is what the row serves: the methods of tools.Registry and no other.
type registry struct{ d *dispatcher }

func (r registry) Register(c *kernel.Context, name string, o tools.Options, t tools.Tool) error {
	if t == nil {
		return fmt.Errorf("%w: %q has no tool", tools.ErrSpec, name)
	}
	if err := o.Check(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.Std(), describeTime)
	defer cancel()
	s, err := t.Describe(ctx)
	if err == nil {
		err = s.Check()
	}
	if err == nil && name != "" && s.Name != name {
		err = fmt.Errorf("%w: it is %q and registers as %q", tools.ErrSpec, s.Name, name)
	}
	if err != nil {
		return err
	}
	e := tool{t, s.Offered(), tools.Options{Pillars: slices.Clone(o.Pillars)}}
	return c.Effect(tools.Label(name), func() (kernel.Disposer, error) { return r.d.table.Add(c, name, e) })
}

func (r registry) Inventory() []tools.Registration { return r.d.table.Inventory() }

// enter takes the lease of a call for run and returns the tenant of its handle.
func (d *dispatcher) enter(ctx context.Context, run tools.Run) (tenant string, leave func(), err error) {
	leave, ok := d.act.Enter()
	if !ok {
		return "", nil, fmt.Errorf("tools after release: %w", kernel.ErrInactive)
	}
	h, _ := tenants.FromContext(ctx)
	switch err = ctx.Err(); {
	case err != nil:
	case h.Tenant() == "":
		err = tenants.ErrNoTenant
	default:
		if err = run.Check(); err == nil {
			err = d.trees(ctx)
		}
	}
	if err != nil {
		leave()
		return "", nil, err
	}
	return h.Tenant(), leave, nil
}

func (r registry) Specs(ctx context.Context, run tools.Run) ([]tools.ToolSpec, error) {
	d := r.d
	tenant, leave, err := d.enter(ctx, run)
	if err != nil {
		return nil, err
	}
	defer leave()
	var out []tools.ToolSpec
	for _, e := range d.table.All(ctx) {
		switch s, err := d.offers(ctx, tenant, run, e); {
		case err != nil:
			return nil, err
		case s == tools.OK:
			out = append(out, e.Value.spec)
		}
	}
	return out, nil
}

// offers says whether run is offered e: OK, Refused, or Unavailable where the tool does not say
// whether the tenant has what it needs. The error is of a policy that cannot be asked.
func (d *dispatcher) offers(ctx context.Context, tenant string, run tools.Run, e tenants.Entry[tool]) (tools.Status, error) {
	s := e.Value.spec
	if !run.Gets(e.Name, e.Value.opts) || s.Effects != tools.Read {
		return tools.Refused, nil
	}
	if run.Actor == tools.PlatformActor {
		if !tenants.Viewer.Allows(s.Permission) {
			return tools.Refused, nil
		}
	} else if err := d.authz.Check(tenants.LastSeen(ctx), run.Actor, s.Permission); errors.Is(err, tenants.ErrDenied) {
		return tools.Refused, nil
	} else if err != nil {
		return "", err
	}
	if len(s.Prerequisites) == 0 {
		return tools.OK, nil
	}
	held, stop := guard.While(ctx, e.Std, d.act.Std())
	defer stop()
	lacks := false
	err := d.asks.Do(held, tenant, rowOf(e), e.Enter, func(ctx context.Context) error {
		_, err := e.Value.Describe(ctx)
		if lacks = errors.Is(err, tools.ErrPrerequisite); lacks {
			return nil
		}
		return err
	}, "name", e.Name)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case err != nil:
		d.log.WarnContext(ctx, "a tool is not offered, since it does not say whether the tenant has what it needs", "tool", e.Name, "tenant", tenant, "error", err)
		return tools.Unavailable, nil
	case lacks:
		return tools.Refused, nil
	}
	return tools.OK, nil
}

// rowOf is whose guard the calls of e share.
func rowOf(e tenants.Entry[tool]) string {
	if e.Row != "" {
		return e.Row
	}
	return e.Name
}
