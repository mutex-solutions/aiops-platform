// SPDX-License-Identifier: Apache-2.0

// Package casefile is the row casefile of aiops-base, the provider of incidents (05-c3-pillars.md
// section 5.3; 03-c3-kernel.md sections 4 and 8.4; ADR-030, the addition of 2026-12-24). It takes the
// alerts of the event signal.received to the incidents that correlate placed them on, each in one
// transaction with the timeline, the event that tells of it and the record of the audit chain. It has
// a run of the agent of the pillar investigate an incident, after the gate incident/investigate, and
// keeps the answer with a mark where alerts or changes came later. It follows the change that somebody
// asked for, and serves /v1/incidents, over which a person investigates, resolves, merges and rates.
//
// This file holds the row; the provider is in internal/core.
package casefile

import (
	"github.com/mutex-solutions/aiops-platform/plugins/casefile/internal/core"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	routing "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/casefile"

// Config is the row config.
type Config = core.Config

// Plugin is the row. It takes harnesses, changes and http in a When, which are bound keys that it runs
// without: incidents open while no agent, no ledger and no listener is there.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(jobs.Key), kernel.Need(events.Key), kernel.Need(audit.Key), kernel.Need(clock.Key), kernel.Need(tenants.Key),
		kernel.Need(composition.Key), kernel.Need(launch.KillSwitchesKey), kernel.Need(kernel.LoggerKey),
		kernel.Want(signals.Key), kernel.Want(routing.Key), kernel.Want(metrics.Key), kernel.Want(tenanttrees.Key)},
	Provides: []kernel.AnyKey{incidents.Key},
	Durable:  core.Durable(),
	Apply:    core.Apply,
})
