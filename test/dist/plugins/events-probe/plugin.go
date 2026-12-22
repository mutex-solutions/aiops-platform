// SPDX-License-Identifier: Apache-2.0

// Package eventsprobe is the test-distribution consumer of events.Key.
package eventsprobe

import (
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/events-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(events.Key)},
	Apply:  func(c *kernel.Context, _ *Config) error { _ = events.Key.Of(c); return nil },
})
