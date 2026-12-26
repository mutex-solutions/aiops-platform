// SPDX-License-Identifier: Apache-2.0

// Package notifiersprobe is the test-distribution consumer of notifiers.Key.
package notifiersprobe

import (
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/notifiers-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(notifiers.Key)},
	Apply:  func(c *kernel.Context, _ *Config) error { _ = notifiers.Key.Of(c); return nil },
})
