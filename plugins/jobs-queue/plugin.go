// SPDX-License-Identifier: Apache-2.0

// Package jobsqueue is the jobs-queue row of aiops-base: the provider of jobs on River
// v0.51.2, linked unmodified (03-c3-kernel.md:106; ADR-064 decision 11). River's own client
// inserts, fetches, retries, elects the leader, makes the periodic runs and cleans, on the
// tables that River's own migrator makes in schema jobs_queue (decisions 24 and 27). The id
// names a role until the mark of the library is cleared (decision 53).
//
// This file holds the row; the provider is in internal/core.
package jobsqueue

import (
	"github.com/mutex-solutions/aiops-platform/plugins/jobs-queue/internal/core"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = core.ID

// Config is the row config.
type Config = core.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(driver.DriverKey), kernel.Need(tenants.MintKey), kernel.Need(kv.Key), kernel.Need(clock.Key),
		kernel.Need(launch.ModuleTableKey), kernel.Need(launch.DrainedKey), kernel.Need(launch.CmdlineKey), kernel.Need(kernel.LoggerKey),
		kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{jobs.Key},
	Validate: core.Validate,
	Durable:  core.Durable(),
	Apply:    core.Apply,
})
