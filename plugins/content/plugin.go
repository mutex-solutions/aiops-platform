// SPDX-License-Identifier: Apache-2.0

// Package content is the row content of aiops-base, the provider of content: it serves the texts that
// ship beside the rows of the bundles, what install unpacked of a pack, under its plugin id, and the
// runbooks that a tenant keeps in Git (05-c3-pillars.md sections 5.5 and 5.8; ADR-053 part 5). All of
// it is data, and the row writes nothing.
//
// The files of the bundles and the packs come from the launcher, which reads those of a pack only while
// they are the ones that install verified. The repositories are read through dialer, and with no
// provider of dialer or of secrets the row serves the rest and says that it cannot read them.
//
// This file holds the row; internal/core has the names, the form of a runbook and the repositories.
package content

import (
	"github.com/mutex-solutions/aiops-platform/plugins/content/internal/core"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/content"

// Config is the row config.
type Config = core.Config

// Plugin is the row. It takes dialer and secrets in a When, which are bound keys that it runs without.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(launch.CatalogKey), kernel.Need(tenants.Key), kernel.Need(clock.Key)},
	Provides: []kernel.AnyKey{def.Key},
	Durable:  sd.Spec{Secrets: true},
	Validate: core.Validate,
	Apply:    core.Apply,
})
