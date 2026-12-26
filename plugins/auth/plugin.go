// SPDX-License-Identifier: Apache-2.0

// Package auth is the row auth of aiops-stack, which every role runs (03-c3-kernel.md section 3;
// 04-c3-agent-fleet-gateway.md sections 3.1 to 3.3; ADR-001; ADR-002; ADR-068 decisions 2 to 6).
// It keeps the bootstrap tokens and the client secrets of the agents as hashes, the signing keys
// of the cell under kek, and the denylist, and makes and checks the tokens that the gateway
// takes. The endpoints and the rotation of the keys are the rows auth-endpoints and auth-keys.
//
// This file holds the row; the provider is in internal/issuer.
package auth

import (
	"github.com/mutex-solutions/aiops-platform/plugins/auth/internal/issuer"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/auth"

// Config is the row config.
type Config = issuer.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(sql.PlatformKey), kernel.Need(kek.Key), kernel.Need(tenants.Key), kernel.Need(tenants.MintKey),
		kernel.Need(audit.Key), kernel.Need(events.Key), kernel.Need(clock.Key), kernel.Need(launch.CmdlineKey), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{tokens.Key},
	Durable:  durable.Spec{Schema: issuer.Schema()},
	Validate: issuer.Validate,
	Apply:    issuer.Apply,
})
