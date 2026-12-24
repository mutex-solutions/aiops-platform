// SPDX-License-Identifier: Apache-2.0

// Package tokensprobe is the test-distribution consumer of tokens.Key. The first
// consumers of a release are the endpoints of the agents and fleet.
package tokensprobe

import (
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/tokens-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(tokens.Key)},
	Apply:  func(c *kernel.Context, _ *Config) error { _ = tokens.Key.Of(c); return nil },
})
