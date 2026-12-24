// SPDX-License-Identifier: Apache-2.0

// Package fleet is the row fleet of aiops-stack, the provider of the key fleet
// (04-c3-agent-fleet-gateway.md section 3; ADR-025 part 2; ADR-068). It keeps the agents of each
// tenant with what they report, the published revisions of the features documents and the
// configurations that were composed of them, in a schema that no other row reads. Every change of
// an operator or of an enrolment commits together with its audit record and its event. On the
// api role it serves the management API, which reaches the tokens of the agents through tokens
// (ADR-068 decision 35).
//
// The row is one process's until S9b: it enrols, and it publishes, one call at a time.
//
// This file holds the row; the provider is in internal/core, and the API in internal/mgmt.
package fleet

import (
	"github.com/mutex-solutions/aiops-platform/plugins/fleet/internal/core"
	"github.com/mutex-solutions/aiops-platform/plugins/fleet/internal/mgmt"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/fleet"

// Config is the row config, which has none: the interval of the polls is in the configuration of
// every host, and so a constant of the definition.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(audit.Key), kernel.Need(events.Key), kernel.Need(fleettemplates.Key), kernel.Need(clock.Key),
		kernel.Need(tokens.Key), kernel.Need(httpdef.Key), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{fleet.Key},
	Durable:  durable.Spec{Schema: core.Schema()},
	Apply: func(c *kernel.Context, _ *Config) error {
		f, err := core.Provide(c)
		if err != nil {
			return err
		}
		return mgmt.Serve(c, f)
	},
})
