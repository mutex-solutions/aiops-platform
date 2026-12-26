// SPDX-License-Identifier: Apache-2.0

// Package approval is the row approval of aiops-base, which every role runs: the approval floor
// (00-decisions.md section 2.2; 03-c3-kernel.md section 8.3; ADR-066 decisions 2, 5 and 6). It keeps
// the ticket of each write, counts the votes of verified people on it, asks the listeners of
// approval/gates, and lets a ticket expire. A change of a ticket commits together with its audit
// record and its event.
//
// This file holds the row; the provider is in internal/floor.
package approval

import (
	"github.com/mutex-solutions/aiops-platform/plugins/approval/internal/floor"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/approval"

// Config is the row config.
type Config = floor.Config

// Plugin is the row. It calls nothing of identities, whose Caller it takes: with no provider of that
// key nobody is verified, so nobody could vote (03-c3-kernel.md section 5).
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(audit.Key), kernel.Need(events.Key), kernel.Need(jobs.Key), kernel.Need(clock.Key), kernel.Need(identities.Key),
		kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey), kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey),
		kernel.Want(tenanttrees.Key), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{def.Key},
	Durable:  floor.Durable(),
	Validate: floor.Validate,
	Apply:    floor.Apply,
})
