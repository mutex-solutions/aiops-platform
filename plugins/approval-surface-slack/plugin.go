// SPDX-License-Identifier: Apache-2.0

// Package approvalsurfaceslack is the row approval-surface-slack of the optional bundle
// aiops-chatops-slack, on the worker role: approvals in a thread of Slack (06-c3-chatops-oncall.md
// sections 3 and 7). It shows each ticket as a card, hands the click of a person to approval.Decide, and
// turns a click on an action of the catalogue into a proposal of a change. It authorises nothing: approval
// checks the voter and counts the quorum, and the dispatcher of executors makes the plan.
//
// This file holds the row; what it does is in internal/core.
package approvalsurfaceslack

import (
	"github.com/mutex-solutions/aiops-platform/plugins/approval-surface-slack/internal/core"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/approval-surface-slack"

// Config is the row config.
type Config = core.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(approval.Key), kernel.Need(changes.Key), kernel.Need(executors.Key), kernel.Need(events.Key), kernel.Need(kv.Key), kernel.Need(chatsurfaces.Key), kernel.Need(chatsurfaces.CommandsKey),
		kernel.Need(kernel.LoggerKey)},
	Registers: []kernel.AnyKey{chatsurfaces.CommandsKey},
	Durable:   durable.Spec{KV: true},
	Validate:  core.Validate,
	Apply:     core.Apply,
})
