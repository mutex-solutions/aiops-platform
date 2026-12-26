// SPDX-License-Identifier: Apache-2.0

// Package paging is the row paging of aiops-base, the provider of oncallProviders
// (06-c3-chatops-oncall.md sections 1.1 and 8; ADR-055 part 2). It turns the event with which an
// incident first meets the threshold of its binding into one page by the provider that the tenant
// bound, keeps who acknowledged it, tells the provider of the end, and answers from a cache who is on
// call. It keeps the dead-man watch of the alerting path too (ADR-021): a beat that stays away is told
// to the notifiers, unless a bound provider has a monitor of its own.
//
// No provider ships in 0.1.0. The row is ACTIVE without one, and each incident that somebody would be
// paged for says that nobody is.
//
// This file holds the row; the provider of the key is in internal/core.
package paging

import (
	"github.com/mutex-solutions/aiops-platform/plugins/paging/internal/core"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/paging"

// Config is the row config.
type Config = core.Config

// Plugin is the row. It takes http in a When, a bound key that it runs without: a page is asked for while
// no listener is there to take its acknowledgement.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(kv.Key), kernel.Need(jobs.Key), kernel.Need(events.Key), kernel.Need(clock.Key), kernel.Need(tenants.Key),
		kernel.Need(tenants.MintKey), kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey), kernel.Want(incidents.Key), kernel.Want(signals.Key), kernel.Want(health.Key), kernel.Want(tenanttrees.Key)},
	Provides: []kernel.AnyKey{oncallproviders.Key},
	Durable:  core.Durable(),
	Validate: core.Validate,
	Apply:    core.Apply,
})
