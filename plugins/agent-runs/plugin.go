// SPDX-License-Identifier: Apache-2.0

// Package agentruns is the row agent-runs of aiops-base: the provider of harnesses and the only caller
// of a harness (ADR-051; 05-c3-pillars.md sections 2.5 and 5.4). It chooses the harness of a run,
// holds a slot and the budget of the tenant while it goes on, offers it the read tools of its pillar
// and the models by tier, writes each step to its schema agent_runs before anybody sees it, and calls
// the hooks run/first-message and run/answer around it.
//
// This file holds the row; the dispatcher is in internal/core.
package agentruns

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/agent-runs/internal/core"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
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
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/agent-runs"

// Config is the row config.
type Config struct {
	// DefaultHarness is the name of the harness of every run that neither its tenant nor its pillar
	// gives another one.
	DefaultHarness string `json:"defaultHarness" default:"harness-native"`
	// HarnessFor is the harness that a tenant selects, by the id of the pillar. One that
	// TenantSelectable does not list is not taken.
	HarnessFor plugin.Volatile[map[string]string] `json:"harnessFor" aiops:"tenant"`
	// TenantSelectable are the harnesses that a tenant may select.
	TenantSelectable []string `json:"tenantSelectable"`
	// Cold is how long a run waits for a selected harness that is not active before the default one
	// gets it.
	Cold time.Duration `json:"cold" default:"60s"`
	// ModelParallel is how many requests the endpoint of the model takes at once. A tenant has that
	// many runs at a time, and two at the most.
	ModelParallel int `json:"modelParallel" default:"2"`
	// Tiers are the lowest and the highest tier of model that a run may ask for.
	Tiers Tiers `json:"tiers"`
	// Guard withholds a harness whose runs fail for a tenant.
	Guard Guard `json:"guard"`
}

// Tiers is a range of tiers, fast, standard or deep.
type Tiers struct {
	Lowest  string `json:"lowest" default:"fast"`
	Highest string `json:"highest" default:"deep"`
}

// Guard says when the breaker of a harness opens, for one tenant.
type Guard struct {
	// BreakAfter is how many runs that fail in a row open it, and Rest how long it withholds every run
	// before it lets one through.
	BreakAfter int           `json:"breakAfter" default:"5"`
	Rest       time.Duration `json:"rest" default:"1m"`
}

func validate(cfg *Config) error {
	switch {
	case cfg.DefaultHarness == "":
		return errors.New("defaultHarness is empty")
	case cfg.Cold < 0 || cfg.ModelParallel < 1:
		return errors.New("cold is not negative, and modelParallel positive")
	case llm.Between(llm.Tier(cfg.Tiers.Lowest), llm.Tier(cfg.Tiers.Highest)) == nil:
		return errors.New("tiers.lowest and tiers.highest are no range of fast, standard and deep")
	case cfg.Guard.BreakAfter < 1 || cfg.Guard.Rest <= 0:
		return errors.New("breakAfter and rest of guard are positive")
	}
	return nil
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(jobs.Key), kernel.Need(clock.Key), kernel.Need(limiter.Key), kernel.Need(llm.Key), kernel.Need(tools.Key),
		kernel.Need(launch.KillSwitchesKey), kernel.Need(launch.CmdlineKey), kernel.Need(composition.Key), kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey), kernel.Need(kernel.LoggerKey),
		kernel.Want(metrics.Key), kernel.Want(tenanttrees.Key), kernel.Want(content.Key)},
	Provides: []kernel.AnyKey{harnesses.Key},
	Durable:  durable.Spec{Schema: core.Schema(), JobKinds: []durable.JobKind{{Name: core.JobKind, Class: durable.QueueInvestigate}}},
	Validate: validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		of := tenants.ConfigFor[Config](c)
		return core.Apply(c, core.Config{
			Default: cfg.DefaultHarness,
			Selected: func(ctx context.Context, pillar string) (string, bool, error) {
				own, err := of(ctx)
				if err != nil {
					return "", false, err
				}
				name := own.HarnessFor.Get()[pillar]
				return name, slices.Contains(cfg.TenantSelectable, name), nil
			},
			Cold: cfg.Cold, Slots: int64(min(cfg.ModelParallel, core.MostSlots)), Tiers: harnesses.TierRange{Lowest: llm.Tier(cfg.Tiers.Lowest), Highest: llm.Tier(cfg.Tiers.Highest)},
			BreakAfter: cfg.Guard.BreakAfter, Rest: cfg.Guard.Rest,
		})
	},
})
