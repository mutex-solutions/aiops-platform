// SPDX-License-Identifier: Apache-2.0

// Package limiterprobe is the test-distribution consumer of limiter.Key.
package limiterprobe

import (
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/limiter-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(limiter.Key)},
	Apply:  func(c *kernel.Context, _ *Config) error { _ = limiter.Key.Of(c); return nil },
})
