// SPDX-License-Identifier: Apache-2.0

// Package web is the row web of aiops-selfhost, the web interface (ADR-072): pages that the server renders,
// under /ui/ on the public listener of the api role. A person signs in at the issuer of the site, the browser
// holds an opaque session and never a token, and each section of a page asks for the permission that the
// public route of the same data asks for. The pages read; the one write is the sign-out.
//
// This file holds the row and the files that it serves; what it does is in internal/core.
package web

import (
	"embed"

	"github.com/mutex-solutions/aiops-platform/plugins/web/internal/core"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/web"

// Config is the row config.
type Config = core.Config

//go:embed assets/ui.css assets/ui.js assets/fonts/*.woff2 templates/*.html
//kernelcheck:allow-var an embedded file is a variable, and nothing writes it
var files embed.FS

// Plugin is the row. It takes approval and changes in a When, which are bound keys that it runs without.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(identities.Key), kernel.Need(tenants.AuthzKey), kernel.Need(tenants.MintKey), kernel.Need(kv.Key), kernel.Need(httpdef.Key),
		kernel.Need(dialer.Key), kernel.Need(clock.Key), kernel.Need(kernel.LoggerKey), kernel.Want(incidents.Key), kernel.Want(oncallproviders.Key)},
	Registers: []kernel.AnyKey{identities.Key},
	Validate:  core.Validate,
	Apply:     func(c *kernel.Context, cfg *Config) error { return core.Apply(c, cfg, files) },
})
