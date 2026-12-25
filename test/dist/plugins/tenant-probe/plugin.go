// SPDX-License-Identifier: Apache-2.0

// Package tenantprobe is the toy consumer of tenantMint and durable of the test
// distribution (ADR-064 decisions 6 and 7). It injects both and proves that each key has a
// consumer there: every provider of a namespace kind takes durable in a When sub-fiber,
// which no manifest states. No shipped profile mounts it.
package tenantprobe

import (
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/tenant-probe"

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(tenants.MintKey), kernel.Need(sd.Key)},
	Apply: func(c *kernel.Context, _ *Config) error {
		_, _ = tenants.MintKey.Of(c), sd.Key.Of(c)
		return nil
	},
})
