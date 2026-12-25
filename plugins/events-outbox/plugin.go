// SPDX-License-Identifier: Apache-2.0

// Package eventsoutbox is the events-outbox row of aiops-base: the provider of events over
// the outbox that the definition owns, events.Outbox, with a LISTEN/NOTIFY doorbell and one
// deliver job for each event and subscription (03-c3-kernel.md:107; ADR-064 decision 12).
//
// This file holds the row; the provider is in internal/core.
package eventsoutbox

import (
	"github.com/mutex-solutions/aiops-platform/plugins/events-outbox/internal/core"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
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
	Inject: []kernel.Dep{kernel.Need(driver.DriverKey), kernel.Need(tenants.MintKey), kernel.Need(jobs.Key),
		kernel.Need(launch.ModuleTableKey), kernel.Need(launch.DrainedKey), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{events.Key},
	Validate: core.Validate,
	Durable:  core.Durable(),
	Apply:    core.Apply,
})
