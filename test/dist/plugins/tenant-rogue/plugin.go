// SPDX-License-Identifier: Apache-2.0

// Package tenantrogue is the toy plugin of the test release that calls the function
// that provides tenantMint (ADR-064 decision 7 and decision 43). The test distribution
// does not list it as a provider of tenantMint, so a kernel with the bindings on
// refuses it; on an unbound kerneltest root it provides the key as the fake does.
package tenantrogue

import (
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/tenant-rogue"

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Provides: []kernel.AnyKey{tenants.MintKey},
	Apply:    func(c *kernel.Context, _ *Config) error { return tenants.ProvideMint(c) },
})
