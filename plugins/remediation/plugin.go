// SPDX-License-Identifier: Apache-2.0

// Package remediation is the row remediation of aiops-base, which the worker role runs: the
// dispatcher of executors and their only caller (00-decisions.md section 2.2; 03-c3-kernel.md
// sections 5, 8.2 and 10, A16; 05-c3-pillars.md section 6.2; ADR-066 decisions 1, 8 and 9). It plans
// and reads back for others. It applies nothing for them: an approved change is applied by the job
// of the row, on the plan that was approved, with the token that the ledger signs for it and the
// lease that comes for the token, and the ledger hears how it ended.
//
// The row needs approval, of which it calls nothing: the ledger asks for the decision and checks it
// again. So without the floor there is no dispatcher, and no way to an executor (03-c3-kernel.md
// section 8.3, rule 7).
//
// This file holds the row; the provider is in internal/dispatch.
package remediation

import (
	"github.com/mutex-solutions/aiops-platform/plugins/remediation/internal/dispatch"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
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
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/remediation"

// Config is the row config.
type Config = dispatch.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(approval.Key), kernel.Need(changes.Key), kernel.Need(credentials.Key), kernel.Need(jobs.Key), kernel.Need(events.Key), kernel.Need(audit.Key),
		kernel.Need(clock.Key), kernel.Need(tenants.Key), kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey), kernel.Want(tenanttrees.Key), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{executors.Key},
	Durable:  dispatch.Durable(),
	Validate: dispatch.Validate,
	Apply:    dispatch.Apply,
})
