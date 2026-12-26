// SPDX-License-Identifier: Apache-2.0

// Package chat is the row chat of aiops-base, on the api and the worker role: the dispatcher of chat-ops
// (06-c3-chatops-oncall.md sections 1.1, 2 and 3), the provider of chatSurfaces and chatCommands and the
// only caller of a surface or a command. It names no chat service and holds no schema. With no surface
// registered it is ACTIVE and idle.
//
// This file holds the row; the dispatcher is in internal/core.
package chat

import (
	"github.com/mutex-solutions/aiops-platform/plugins/chat/internal/core"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	routing "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/chat"

// Config is the row config.
type Config = core.Config

// Plugin is the row. It takes harnesses and routing in a sub-fiber that holds the handler of the questions
// (ADR-051 decision 5): without them the envelopes are taken and the commands run, and the questions wait.
// Where incidents is, the timeline of an incident says that a question on it waits.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(tenants.MintKey), kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey), kernel.Need(identities.Key), kernel.Need(pii.Key), kernel.Need(kv.Key),
		kernel.Need(jobs.Key), kernel.Need(clock.Key), kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey), kernel.Want(routing.Key), kernel.Want(incidents.Key),
		kernel.Want(metrics.Key), kernel.Want(tenanttrees.Key)},
	Provides: []kernel.AnyKey{chatsurfaces.Key, chatsurfaces.CommandsKey},
	Durable:  core.Durable(),
	Validate: core.Validate,
	Apply:    core.Apply,
})
