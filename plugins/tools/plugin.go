// SPDX-License-Identifier: Apache-2.0

// Package tools is the row tools of aiops-base: the provider of tools and the only caller of a tool
// (05-c3-pillars.md section 5.5; ADR-053 part 2). It offers a run the read tools of its pillar that
// the actor may use. A call of one passes the check of its arguments, the gate tools/pre-execute and
// the leases of its run and its tenant, and its answer the cap of tools/post-execute and the scrub.
// Each call has an audit record.
//
// This file holds the row; the dispatcher is in internal/core.
package tools

import (
	"github.com/mutex-solutions/aiops-platform/plugins/tools/internal/core"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/tools"

// Config is the row config.
type Config = core.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(pii.Key), kernel.Need(audit.Key), kernel.Need(limiter.Key), kernel.Need(clock.Key), kernel.Need(tenants.Key),
		kernel.Need(tenants.AuthzKey), kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key), kernel.Want(tenanttrees.Key)},
	Provides: []kernel.AnyKey{tools.Key},
	Validate: core.Validate,
	Apply:    core.Apply,
})
