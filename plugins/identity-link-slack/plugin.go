// SPDX-License-Identifier: Apache-2.0

// Package identitylinkslack is the row identity-link-slack of the optional bundle aiops-chatops-slack, on
// the api and the worker role: the contribution to identities that says which account a user of Slack has
// (06-c3-chatops-oncall.md sections 2, 3 and 5.4). It decides no permission. The pair of a workspace and a
// user comes from the envelope that chat works on and from nowhere else, so no request can name one.
//
// There are two links. One rests on the address that Slack has for the user: it is made at the first
// contact, where exactly one account of the tenant goes by that address, and lets a person ask and act. The
// other one is made by signing in to the site and to Slack, and is the only one that is verified, as an
// approval asks for.
//
// This file holds the row; what it does is in internal/core.
package identitylinkslack

import (
	"github.com/mutex-solutions/aiops-platform/plugins/identity-link-slack/internal/core"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/identity-link-slack"

// Config is the row config.
type Config = core.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(identities.Key), kernel.Need(chatsurfaces.Key), kernel.Need(chatsurfaces.CommandsKey), kernel.Need(tenants.Key), kernel.Need(tenants.MintKey), kernel.Need(httpdef.Key), kernel.Need(dialer.Key),
		kernel.Need(clock.Key), kernel.Need(kernel.LoggerKey)},
	Registers: []kernel.AnyKey{identities.Key, chatsurfaces.CommandsKey},
	Validate:  core.Validate,
	Apply:     core.Apply,
})
