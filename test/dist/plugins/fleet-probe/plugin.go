// SPDX-License-Identifier: Apache-2.0

// Package fleetprobe is the test-distribution consumer of fleettemplates.Key and fleet.Key.
package fleetprobe

import (
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/fleet-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(fleettemplates.Key), kernel.Need(fleet.Key)},
	Apply:  func(c *kernel.Context, _ *Config) error { _, _ = fleettemplates.Key.Of(c), fleet.Key.Of(c); return nil },
})
