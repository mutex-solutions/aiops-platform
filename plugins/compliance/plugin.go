// SPDX-License-Identifier: Apache-2.0

// Package compliance is the row compliance of the Compliance pillar (05-c3-pillars.md section 7;
// 03-c3-kernel.md section 5; ADR-018). It reads the findings that a job of the customer pushes from
// its scanners as signals, opens and closes them, reads them against the control catalogue of the
// project, and keeps the score of each day. A control that fails has one incident. A person asks
// that a risk be accepted, another one signs it, and it leaves the score until it expires.
//
// What a scanner wrote is kept only where its rule is known to be free of a restricted source, so
// neither a reader nor the store has the rest. This file holds the row; the catalogue is in
// internal/catalogue and the provider in internal/core.
package compliance

import (
	"github.com/mutex-solutions/aiops-platform/plugins/compliance/internal/core"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/compliance"

// Config is the row config.
type Config = core.Config

// Plugin is the row. It takes approval in a sub-fiber: where the composition has nobody to
// sign, the findings and the score go on, and a decision on a risk is refused.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(jobs.Key), kernel.Need(events.Key), kernel.Need(audit.Key), kernel.Need(signals.Key), kernel.Need(httpdef.Key),
		kernel.Need(clock.Key), kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey), kernel.Want(incidents.Key), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{def.Key},
	Durable:  core.Durable(),
	Validate: core.Validate,
	Apply:    core.Apply,
})
