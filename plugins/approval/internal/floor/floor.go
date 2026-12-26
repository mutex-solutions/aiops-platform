// SPDX-License-Identifier: Apache-2.0

// Package floor is the provider behind plugins/approval: floor.go holds the row and its config,
// store.go its schema, and votes.go what a consumer calls.
package floor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// Config is the row config.
type Config struct {
	// TTL is how long a ticket waits for its votes, where its tier names no time of its own.
	TTL time.Duration `json:"ttl" default:"1h"`
	// Tiers says what each tier asks for, all of 0 to 3, and Raise which actions are decided at a
	// higher tier than their catalogue says, as "delete-pod: L2". A tenant may store either, whole,
	// and can only ask more: what does not hold denies every write of the tenant.
	Tiers plugin.Volatile[approval.Tiers]  `json:"tiers" aiops:"tenant"`
	Raise plugin.Volatile[approval.Raises] `json:"raise" aiops:"tenant"`
}

// Validate checks a config, that of the row and, at each call, the one with the table of a tenant.
func Validate(cfg *Config) error {
	if cfg.TTL < time.Second {
		return errors.New("ttl must be at least 1s")
	}
	return cfg.table().Check()
}

func (cfg *Config) table() approval.Table {
	return approval.Table{Tiers: cfg.Tiers.Get(), Raise: cfg.Raise.Get()}.Within(cfg.TTL)
}

// SweepKind is the one job kind of the row, of the class reconcile (03-c3-kernel.md section 8.2).
const SweepKind = "sweep"

type row struct {
	act    *kernel.Context
	cfg    *Config
	of     func(context.Context) (*Config, error) // the config with the table of the tenant
	db     sql.DB
	audit  audit.Audit
	events events.Events
	jobs   jobs.Jobs
	clock  clock.Clock
	dir    tenants.Tenants
	authz  tenants.Authz
	tree   func(context.Context) error
	gate   gate.Checker[approval.GateRequest, approval.Verdict]
	waited metrics.Instrument
}

// Apply provides approval. Every role answers; the sweeps run where the provider of jobs works
// them, on the worker role.
func Apply(c *kernel.Context, cfg *Config) error {
	r := &row{act: c, cfg: cfg, of: tenants.ConfigFor[Config](c), db: sql.Key.Of(c), audit: audit.Key.Of(c), events: events.Key.Of(c), jobs: jobs.Key.Of(c), clock: clock.Key.Of(c),
		dir: tenants.Key.Of(c), authz: tenants.AuthzKey.Of(c), tree: tenanttrees.Follow(c),
		waited: metrics.For(c).Histogram("aiops_approval_wait_seconds", "The time from the request of an approval to its end.",
			[]float64{10, 30, 60, 120, 300, 600, 1800, 3600, 7200, 14400, 43200, 86400}, "state")}
	r.gate = approval.Gates.Bind(c, r.dir, composition.Key.Of(c))
	if err := r.jobs.Handle(c, SweepKind, r.sweep); err != nil {
		return err
	}
	return approval.Key.Provide(c, view{r})
}

func (r *row) enter(ctx context.Context) (tenant string, leave func(), err error) {
	leave, ok := r.act.Enter()
	if !ok {
		return "", nil, fmt.Errorf("approval after release: %w", kernel.ErrInactive)
	}
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		leave()
		return "", nil, tenants.ErrNoTenant
	}
	return h.Tenant(), leave, nil
}

// now is the time as the tables keep it.
func (r *row) now() time.Time { return r.clock.Now().UTC().Truncate(time.Microsecond) }

// table is the tier table of the tenant. Without one that holds nothing is approved: to go back to
// that of the site would drop what the tenant asks more.
func (r *row) table(ctx context.Context) (approval.Table, error) {
	cfg, err := r.of(ctx)
	if err == nil {
		var own approval.Table
		if own, err = cfg.table().Over(r.cfg.table()); err == nil {
			return own, nil
		}
	}
	return approval.Table{}, fmt.Errorf("%w: %w", approval.ErrPolicy, err)
}

// ask has the listeners of the gate judge t.
func (r *row) ask(ctx context.Context, t approval.Ticket) (approval.Verdict, string, error) {
	within, cancel := context.WithTimeout(ctx, approval.GateTime)
	defer cancel()
	err := r.tree(within)
	var to []kernel.Audience
	if err == nil {
		to, err = r.dir.Audience(within)
	}
	if err != nil {
		return approval.Deny, "", fmt.Errorf("%w: %w", approval.ErrGate, err)
	}
	return approval.Ruled(r.gate.Check(within, to, t.Gate(r.now())))
}

// may returns nil where subject may vote in the tenant at a tier that asks for roles too, and an
// error that matches tenants.ErrDenied where it may not.
func (r *row) may(ctx context.Context, subject string, roles []string) error {
	if err := r.authz.Check(ctx, subject, tenants.ApprovalsDecide); err != nil || len(roles) == 0 {
		return err
	}
	bound, err := r.dir.Bindings(ctx)
	if err != nil {
		return err
	}
	for _, role := range roles {
		if !slices.Contains(bound, tenants.Binding{Subject: subject, Role: tenants.Role(role)}) {
			return fmt.Errorf("%w: the tier asks for the role %s", tenants.ErrDenied, role)
		}
	}
	return nil
}

// detail is what an audit record says of t, with more.
func detail(t approval.Ticket, more map[string]string) map[string]string {
	e := t.Event()
	out := map[string]string{"digest": e.Digest, "state": string(e.State), "tier": fmt.Sprint(t.Tier), "quorum": fmt.Sprint(t.Quorum)}
	if t.Reason != "" {
		out["reason"] = t.Reason
	}
	maps.Copy(out, more)
	return out
}
