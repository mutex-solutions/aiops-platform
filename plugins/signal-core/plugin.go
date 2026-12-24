// SPDX-License-Identifier: Apache-2.0

// Package signalcore is the row signal-core of aiops-base: the provider of signals, by which every
// alert, change and finding comes in (03-c3-kernel.md section 4; 05-c3-pillars.md section 3;
// ADR-047 decisions 78 to 80). On the api role it takes a payload: the token names the tenant, the
// bucket and signal/admit admit it before anything is written, and one transaction with the
// payload and its job comes before the acknowledgement. On the worker role the job has the
// contribution parse it, maps the labels, asks correlator where each alert belongs and writes the
// signals with the event signal.received.
//
// This file holds the row; the dispatcher is in internal/core.
package signalcore

import (
	"github.com/mutex-solutions/aiops-platform/plugins/signal-core/internal/core"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/signal-core"

// Config is the row config.
type Config = core.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(httpdef.Key), kernel.Need(tenants.MintKey), kernel.Need(limiter.Key), kernel.Need(sql.Key), kernel.Need(jobs.Key),
		kernel.Need(events.Key), kernel.Need(audit.Key), kernel.Need(secrets.Key), kernel.Need(tenants.Key), kernel.Need(composition.Key), kernel.Need(clock.Key),
		kernel.Need(kernel.LoggerKey), kernel.Want(correlator.Key), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{signals.Key},
	Durable:  core.Durable(),
	Validate: core.Validate,
	Apply:    core.Apply,
})
