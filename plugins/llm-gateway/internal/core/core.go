// SPDX-License-Identifier: Apache-2.0

// Package core is the gateway of llm-gateway: the runs with their caps, the budget, the meter, the
// keys of external harnesses and the HTTP surface (ADR-012; 03-c3-kernel.md section 8.7).
package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Entry is a model that the gateway serves tiers with.
type Entry struct {
	Alias, Provider, Model      string
	Price                       Price
	ContextTokens, OutputTokens int64
	Parallel                    int           // calls at once of one tenant
	Deadline                    time.Duration // of one call

	guard *guard.Guard
}

// Config is what the row config says.
type Config struct {
	Serves  map[llm.Tier]*Entry // each tier
	Unit    llm.Unit            // of the budget of a day
	Amount  int64               // of a day, for a tenant whose limits name none
	Surface bool
}

const (
	breakAfter = 5               // calls of an entry that fail in a row for a tenant open its breaker
	rest       = 5 * time.Second // of an open breaker, before a trial
)

// Apply provides llm and llmProviders on c, and opens the surface where cfg turns it on.
func Apply(c *kernel.Context, cfg Config) error {
	dir, comp, m := tenants.Key.Of(c), composition.Key.Of(c), metrics.For(c)
	g := &gateway{Config: cfg, act: c, db: sql.Key.Of(c), audit: audit.Key.Of(c), clk: clock.Key.Of(c), log: kernel.LoggerKey.Of(c).For(c), pii: pii.Key.Of(c),
		leases: limiter.Key.Of(c), switches: launch.KillSwitchesKey.Of(c), tenants: dir,
		table: tenants.NewTable[llmproviders.Provider](c, llmproviders.Key, dir, comp), trees: tenanttrees.Follow(c),
		asks: llm.Requests.Bind(c, dir, comp), routes: llm.Routes.Bind(c), wake: make(chan struct{}, 1), open: map[*run]bool{},
		requests: m.Counter("aiops_llm_request_total", "The requests that reached a model.", "alias", "ended"),
		tokens:   m.Counter("aiops_llm_token_total", "The tokens of the requests that reached a model.", "alias", "direction")}
	for _, e := range cfg.Serves {
		e.guard = guard.New(guard.Limits{Deadline: e.Deadline, InFlight: e.Parallel, BreakAfter: breakAfter, Rest: rest}, g.clk.Now, g.log)
	}
	c.Go("llm-gateway runs", g.watch)
	if err := llm.Key.Provide(c, view{g}); err != nil {
		return err
	}
	if err := llmproviders.Key.Provide(c, registry{g}); err != nil {
		return err
	}
	if !cfg.Surface {
		return nil
	}
	return g.serve(c, tenants.MintKey.Of(c), identities.Key.Of(c), httpdef.Key.Of(c))
}

// gateway is one activation of the row.
type gateway struct {
	Config
	act      *kernel.Context
	db       sql.DB
	audit    audit.Audit
	clk      clock.Clock
	log      *slog.Logger
	pii      pii.PII
	leases   limiter.Limiter
	switches launch.KillSwitches
	tenants  tenants.Tenants
	table    *tenants.Table[llmproviders.Provider]
	trees    func(context.Context) error // tenanttrees.Trees.Ensure
	asks     gate.Checker[llm.Asked, llm.Verdict]
	routes   kernel.WaterfallDispatcher[llm.Asked, llm.Tier]
	requests metrics.Instrument
	tokens   metrics.Instrument

	wake chan struct{} // one slot: watch has something to look at

	mu   sync.Mutex
	open map[*run]bool // the runs of this activation, true for one of an instance
}

// enter takes the lease of a call and returns the tenant of its handle.
func (g *gateway) enter(ctx context.Context) (tenants.Handle, func(), error) {
	leave, ok := g.act.Enter()
	if !ok {
		return tenants.Handle{}, nil, fmt.Errorf("llm-gateway after release: %w", kernel.ErrInactive)
	}
	h, _ := tenants.FromContext(ctx)
	err := ctx.Err()
	if err == nil && h.Tenant() == "" {
		err = tenants.ErrNoTenant
	}
	if err != nil {
		leave()
		return tenants.Handle{}, nil, err
	}
	return h, leave, nil
}

// stopped refuses while the agents are paused, and for a tenant that is not active.
func (g *gateway) stopped(ctx context.Context) error {
	if g.switches.On(launch.AgentsPaused) {
		return llm.ErrPaused
	}
	r, err := g.tenants.Record(ctx)
	if err == nil && r.Status != tenants.StatusActive {
		err = llm.ErrSuspended
	}
	return err
}

// registry is what the row serves under llmProviders.
type registry struct{ g *gateway }

func (r registry) Register(c *kernel.Context, name string, p llmproviders.Provider) error {
	if p == nil {
		return llmproviders.ErrName
	}
	return c.Effect(llmproviders.Label(name), func() (kernel.Disposer, error) {
		out, err := r.g.table.Add(c, name, p)
		if errors.Is(err, tenants.ErrName) {
			err = fmt.Errorf("%w: %w", llmproviders.ErrName, err)
		}
		return out, err
	})
}

func (r registry) Inventory() []string {
	var out []string
	for _, reg := range r.g.table.Inventory() {
		out = append(out, reg.Name)
	}
	return slices.Compact(out)
}

// asked puts a request to the hooks and returns the tier that serves it.
func (g *gateway) asked(ctx context.Context, a llm.Asked) (llm.Tier, error) {
	if err := g.trees(ctx); err != nil { // a gate that asks with no tree has no verdict of its rows
		return "", err
	}
	aud, err := g.tenants.Audience(ctx)
	if err != nil {
		return "", err
	}
	within, cancel := context.WithTimeout(gate.For(ctx, g.tenants), 5*time.Second)
	defer cancel()
	d := g.asks.Check(within, aud, a)
	if d.Verdict != llm.Allow {
		var why []error
		for _, v := range d.Votes {
			if v.Verdict != llm.Allow {
				why = append(why, fmt.Errorf("%w: the row %q: %w", llm.ErrDenied, v.Row, cmp.Or(v.Err, errors.New("denied"))))
			}
		}
		return "", errors.Join(why...)
	}
	for _, to := range aud {
		if a.Tier, err = g.routes.RunWith(within, to, a, func(_ context.Context, a llm.Asked) (llm.Tier, error) { return a.Tier, nil }); err != nil {
			return "", fmt.Errorf("%w: %w", llm.ErrDenied, err)
		}
	}
	return a.Tier, nil
}
