// SPDX-License-Identifier: Apache-2.0

// Package auditchain is the audit-chain row of aiops-base: the PostgreSQL provider of audit
// (03-c3-kernel.md section 8.5; ADR-066 decision 18). The chains are in the namespace of the
// definition, audit.Chains, whose functions alone write it. An append joins the caller's
// transaction through sqlDriver and enqueues the job that seals its chain at the end of the
// interval. GET /v1/audit exports the chain of the caller's tenant, where a row provides http.
//
// This file holds the row; the provider is in internal/core.
package auditchain

import (
	"github.com/mutex-solutions/aiops-platform/plugins/audit-chain/internal/core"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = core.ID

// Config is the row config.
type Config = core.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(driver.DriverKey), kernel.Need(jobs.Key), kernel.Need(clock.Key), kernel.Need(launch.ModuleTableKey), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{audit.Key},
	Validate: core.Validate,
	Durable:  core.Durable(),
	Apply:    core.Apply,
})
