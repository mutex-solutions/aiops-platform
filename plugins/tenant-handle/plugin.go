// SPDX-License-Identifier: Apache-2.0

// Package tenanthandle is the stateless row tenant-handle of aiops-base: it provides
// tenantMint and injects nothing (03-c3-kernel.md:142; ADR-064 decision 7). It holds
// no constructor of tenants.Handle; it calls tenants.ProvideMint, and the kernel's
// provider binding, which lists aiops/tenant-handle alone, is the fence.
package tenanthandle

import (
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/tenant-handle"

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Provides: []kernel.AnyKey{tenants.MintKey},
	Apply:    func(c *kernel.Context, _ *Config) error { return tenants.ProvideMint(c) },
})
