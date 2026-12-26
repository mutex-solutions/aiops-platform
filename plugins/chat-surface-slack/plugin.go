// SPDX-License-Identifier: Apache-2.0

// Package chatsurfaceslack is the row chat-surface-slack of the optional bundle aiops-chatops-slack, on the
// api and the worker role: the contribution to chatSurfaces for Slack (06-c3-chatops-oncall.md sections 1.1,
// 2 and 4). It holds the connection and the tokens, says which tenant an envelope is of from its own record
// of the installation, and is the one row that calls the Web API. What an envelope does, who sent it and
// what leaves is the work of chat, which alone calls it.
//
// This file holds the row; the surface is in internal/surface, over internal/slackapi.
package chatsurfaceslack

import (
	"github.com/mutex-solutions/aiops-platform/plugins/chat-surface-slack/internal/surface"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name the name of the surface.
const (
	ID   = "aiops/chat-surface-slack"
	Name = surface.Name
)

// Config is the row config.
type Config = surface.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key), kernel.Need(chatsurfaces.CommandsKey), kernel.Need(sql.Key), kernel.Need(sql.PlatformKey), kernel.Need(kv.Key), kernel.Need(kek.Key), kernel.Need(audit.Key), kernel.Need(tenants.MintKey), kernel.Need(tenants.AuthzKey),
		kernel.Need(dialer.Key), kernel.Need(clock.Key), kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
	Registers: []kernel.AnyKey{chatsurfaces.Key, chatsurfaces.CommandsKey},
	Durable:   surface.Durable(),
	Validate:  surface.Validate,
	Apply:     surface.Apply,
})
