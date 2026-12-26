// SPDX-License-Identifier: Apache-2.0

// Package router is the row router of aiops-base, the provider of routing (03-c3-kernel.md section 4
// and section 10 A16; 06-c3-chatops-oncall.md sections 1.4, 3.1 and 5.3; ADR-030, the addition of
// 2026-12-24). It says which pillar has an incident or a turn of a chat, by the group rows of the
// committed composition. It is also the one plugin that sends notices: it reads the events of the
// incidents, of their investigations and of the approvals, writes a notice in plain words, and has the
// dispatcher of notifiers send it to each target that receives its class. It never sends a page.
//
// This file holds the row; the provider is in internal/core.
package router

import (
	"errors"

	"github.com/mutex-solutions/aiops-platform/plugins/router/internal/core"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	routing "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/router"

// Config is the row config.
type Config = core.Config

// Plugin is the row. It takes notifiers and executors in a When, bound keys that it runs without: the pillar of
// an incident is asked for while no notice can leave, and a notice leaves while no action can be asked for.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(composition.Key), kernel.Need(jobs.Key), kernel.Need(events.Key), kernel.Need(kv.Key), kernel.Need(clock.Key), kernel.Need(kernel.LoggerKey), kernel.Want(incidents.Key), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{routing.Key},
	Durable:  durable.Spec{KV: true, JobKinds: []durable.JobKind{{Name: core.KindNotify, Class: durable.QueueNotify}}},
	Validate: func(cfg *Config) error {
		if cfg.DefaultPillar == "" {
			return errors.New("defaultPillar is empty")
		}
		return nil
	},
	Apply: core.Apply,
})
