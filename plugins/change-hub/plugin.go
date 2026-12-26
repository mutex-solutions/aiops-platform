// SPDX-License-Identifier: Apache-2.0

// Package changehub is the row change-hub of aiops-base, which every role runs: the ledger of what
// the platform writes to a target (00-decisions.md section 2.2; 03-c3-kernel.md sections 5, 8.3 and
// 8.4; ADR-066 decisions 1, 5, 6 and 8). It keeps a change for each plan, has it approved, asks the
// listeners of change/pre-dispatch, signs the token of the one call, and records what became of it
// and the one verdict of the checks. A move of a change commits together with its audit record and
// its event. It calls no executor. On the api role it serves /v1/changes, over which a person asks for a change.
// While something provides signals it records what the senders of changes tell of too, and it gives the
// changes on what an incident is about (05-c3-pillars.md section 5.2).
//
// This file holds the row; the provider is in internal/hub.
package changehub

import (
	"github.com/mutex-solutions/aiops-platform/plugins/change-hub/internal/hub"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/change-hub"

// Config is the row config.
type Config = hub.Config

// New returns the row. Its activations share the calls that are open, so a binary makes one value.
func New() kernel.Plugin {
	return plugin.Define(plugin.Spec[Config]{
		ID: ID,
		Inject: []kernel.Dep{kernel.Need(approval.Key), kernel.Need(sql.Key), kernel.Need(audit.Key), kernel.Need(events.Key), kernel.Need(jobs.Key), kernel.Need(clock.Key),
			kernel.Need(tenants.Key), kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey), kernel.Want(signals.Key), kernel.Want(tenanttrees.Key), kernel.Want(metrics.Key)},
		Provides: []kernel.AnyKey{changes.Key, verifiers.Key},
		Durable:  hub.Durable(),
		Validate: hub.Validate,
		Apply:    new(hub.Memory).Apply,
	})
}
