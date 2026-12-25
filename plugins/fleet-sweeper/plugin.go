// SPDX-License-Identifier: Apache-2.0

// Package fleetsweeper is the row fleet-sweeper of aiops-stack, on the worker role
// (04-c3-agent-fleet-gateway.md section 3.2 sweep; ADR-068 decisions 5, 8 and 37). Once a minute
// a job of the platform enqueues one sweep for each active tenant. A sweep has fleet report the
// agents that fell silent or were heard again and remove what nobody uses, and answers what fleet
// asks: auth knows whether an agent has a client, and the series of the agent whether its
// telemetry still arrives. Where the composition has no provider of metricsQuery, a silent agent has
// lapsed and the number of the pods of a cluster stays what its enrolment said. As a row of the stack bundle it
// may hold query text.
package fleetsweeper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"sync/atomic"
	"time"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metricsquery "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/fleet-sweeper"

// The kinds of the row: a round is a job of the platform, and a sweep one of a tenant.
const roundKind, sweepKind = "round", "sweep"

// Config is the row config, which has none: the interval of the polls, from which an agent is
// silent, is a constant of the fleet definition.
type Config struct{}

// Plugin is the row. It takes platformSql, on which it runs nothing, because a schedule with no
// tenant is for a consumer of that key alone (jobs.ErrRule4).
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(jobs.Key), kernel.Need(sql.PlatformKey), kernel.Need(tenants.Key), kernel.Need(tenants.MintKey), kernel.Need(fleet.Key),
		kernel.Need(tokens.Key), kernel.Need(clock.Key), kernel.Need(composition.Key), kernel.Need(launch.CatalogKey), kernel.Need(kernel.LoggerKey), kernel.Want(metricsquery.Key)},
	Durable: durable.Spec{JobKinds: []durable.JobKind{{Name: roundKind, Class: durable.QueueReconcile}, {Name: sweepKind, Class: durable.QueueReconcile}}},
	Apply:   apply,
})

type row struct {
	log     *slog.Logger
	jobs    jobs.Jobs
	tenants tenants.Tenants
	mint    tenants.Mint
	fleet   fleet.Fleet
	tokens  tokens.Tokens
	clock   clock.Clock
	rows    composition.Reader
	catalog launch.Catalog
	stored  *kernel.Fiber                        // it takes metricsQuery up
	series  atomic.Pointer[metricsquery.Querier] // nil while the key has no provider
}

func apply(c *kernel.Context, _ *Config) error {
	r := &row{log: kernel.LoggerKey.Of(c).For(c), jobs: jobs.Key.Of(c), tenants: tenants.Key.Of(c), mint: tenants.MintKey.Of(c),
		fleet: fleet.Key.Of(c), tokens: tokens.Key.Of(c), clock: clock.Key.Of(c), rows: composition.Key.Of(c), catalog: launch.CatalogKey.Of(c)}
	r.stored = c.When([]kernel.Dep{kernel.Need(metricsquery.Key)}, func(w *kernel.Context) error {
		return w.Effect("fleet-sweeper series", func() (kernel.Disposer, error) {
			q := metricsquery.Key.Of(w)
			r.series.Store(&q)
			return func(context.Context) error { r.series.Store(nil); return nil }, nil
		})
	})
	return errors.Join(r.jobs.Handle(c, roundKind, r.round), r.jobs.Handle(c, sweepKind, r.sweep),
		r.jobs.Schedule(c, context.Background(), jobs.Schedule{ID: roundKind, Kind: roundKind, Cron: "* * * * *"}))
}

// round enqueues a sweep for each active tenant whose sweep before it has ended.
func (r *row) round(ctx context.Context, _ jobs.Job) error {
	if h, _ := tenants.FromContext(ctx); h.Tenant() != "" {
		return fmt.Errorf("fleet-sweeper: a round is of the platform, and not of the tenant %s", h.Tenant())
	}
	ids, err := r.tenants.List(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		h, err := r.mint.Mint(id)
		if err == nil {
			// One attempt: the round after this one is a minute away.
			_, err = r.jobs.Enqueue(tenants.With(ctx, h), jobs.Job{Kind: sweepKind, Unique: sweepKind, MaxAttempts: 1})
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("fleet-sweeper: the tenant %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// errAway ends a sweep that would call an agent lapsed because its store is not there yet.
var errAway = errors.New("fleet-sweeper: the composition has a provider of metricsQuery that is not active, or a row that may be one, so nobody is judged")

func (r *row) sweep(ctx context.Context, _ jobs.Job) error {
	// The row may just have been mounted, or the provider: an agent that lapses unasked is never deaf.
	away := r.away()
	taken := r.stored.Await(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	p, count := fleet.Probe{HasClient: r.hasClient}, func(context.Context) error { return nil }
	q := r.series.Load()
	if q == nil && (away || r.away()) {
		return errors.Join(errAway, taken)
	}
	if q != nil {
		p.Arriving = r.arriving(*q)
		count = func(ctx context.Context) error { return r.countPods(ctx, *q) }
	}
	got, err := r.fleet.Sweep(ctx, p)
	if got != (fleet.SweepReport{}) {
		r.log.InfoContext(ctx, "the fleet was swept", "lapsed", got.Lapsed, "deaf", got.Deaf, "recovered", got.Recovered, "removed", got.Removed, "compositions", got.Compositions)
	}
	return errors.Join(err, taken, count(ctx))
}

// away reports whether the committed composition has a provider of metricsQuery that is to run here and
// is not ACTIVE, or that admission alone keeps out. One that is ACTIVE and gives the row nothing is in a
// realm of its own. With no generation yet nobody can tell, and it is true, as it is of a row that
// nothing describes, such as one of an installed artifact whose bundle did not compose.
func (r *row) away() bool {
	g, ok := r.rows.Committed(composition.ScopeProcess)
	is := func(x composition.Row) bool {
		e, known := r.catalog.Lookup(x.Plugin)
		return slices.Contains(e.Provides, metricsquery.Key.Name()) || x.Denied && !known
	}
	return !ok || slices.ContainsFunc(g.Rows, func(x composition.Row) bool { return x.State != kernel.Active && is(x) }) ||
		slices.ContainsFunc(g.Unmounted, func(x composition.Row) bool { return x.Denied && is(x) })
}

func (r *row) hasClient(ctx context.Context, id string) (bool, error) {
	_, err := r.tokens.Client(ctx, id)
	if errors.Is(err, tokens.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// agentLabel is the label that every pipeline of an agent stamps (04 section 2.8).
const agentLabel = "fleet_collector_id"

// Both queries read the series that each agent has of its own build, which the self-monitoring
// template of a host and the collectors of a cluster ship: when its newest sample is from, in
// seconds, and from how many pods it comes. A collector of a host has no label pod.
const (
	newestQuery = `max by (` + agentLabel + `) (timestamp(alloy_build_info{` + agentLabel + `!=""}))`
	podsQuery   = `count by (` + agentLabel + `) (count by (` + agentLabel + `, namespace, pod) (alloy_build_info{` + agentLabel + `!="",pod!=""}))`
)

// fresh is how old the newest sample of an agent may be that still ships (04 section 3.2 sweep).
const fresh = 5 * time.Minute

var errPartial = errors.New("the metrics store left out a part of its answer")

// byAgent answers q now, by agent. partial says that the store left something out.
func (r *row) byAgent(ctx context.Context, q metricsquery.Querier, query string) (out map[string]float64, partial bool, err error) {
	got, err := q.Instant(ctx, query, r.clock.Now())
	if err != nil {
		return nil, false, err
	}
	out = map[string]float64{}
	for _, s := range got.Series {
		if id := s.Labels[agentLabel]; id != "" && len(s.Points) > 0 && !math.IsNaN(s.Points[0].Value) && !math.IsInf(s.Points[0].Value, 0) {
			out[id] = s.Points[0].Value
		}
	}
	return out, len(got.Warnings) > 0, nil
}

// arriving returns the answer of one sweep to fleet.Probe.Arriving: the newest sample of the agent
// is fresh, and from more than one poll after the last one that was heard. A host that lost its
// power shipped until then as well, and has lapsed; one that ships on without a poll is deaf. The
// store is asked once, and only when an agent fell silent.
func (r *row) arriving(q metricsquery.Querier) func(context.Context, string) (bool, error) {
	var newest map[string]float64
	var partial, asked bool
	var failed error
	return func(ctx context.Context, id string) (bool, error) {
		if !asked {
			newest, partial, failed = r.byAgent(ctx, q, newestQuery)
			asked = true
		}
		seconds, ok := newest[id]
		switch {
		case failed != nil:
			return false, failed
		case !ok && partial:
			return false, errPartial
		case !ok:
			return false, nil
		}
		got, err := r.fleet.Agents(ctx, fleet.AgentQuery{ID: id})
		if err != nil || len(got) != 1 {
			return false, err
		}
		at := time.UnixMilli(int64(seconds * 1000))
		return r.clock.Now().Sub(at) <= fresh && at.After(got[0].LastSeen.Add(fleet.PollInterval)), nil
	}
}

// countPods gives auth the number of the pods that ship for each cluster, by which it sizes the
// budget of the tokens. A cluster of which no series arrives keeps the number that it has, and so
// does every one where the store left something out.
func (r *row) countPods(ctx context.Context, q metricsquery.Querier) error {
	pods, partial, err := r.byAgent(ctx, q, podsQuery)
	if err == nil && partial {
		err = errPartial
	}
	if err != nil {
		return fmt.Errorf("fleet-sweeper: the pods of the clusters: %w", err)
	}
	var errs []error
	for _, id := range slices.Sorted(maps.Keys(pods)) {
		// Whoever writes metrics of the tenant writes this label, so it may name no agent.
		c, err := r.tokens.Client(ctx, id)
		if n := int(pods[id]); err == nil && c.Kind == tokens.Cluster && !c.Revoked && n != c.Pods {
			err = r.tokens.SetPods(ctx, id, n)
		}
		if err != nil && !errors.Is(err, tokens.ErrNotFound) {
			errs = append(errs, fmt.Errorf("fleet-sweeper: the pods of %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}
