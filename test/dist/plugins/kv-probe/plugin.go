// SPDX-License-Identifier: Apache-2.0

// Package kvprobe is the test-distribution consumer of kv.Key.
package kvprobe

import (
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/kv-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(kv.Key)},
	Apply:  func(c *kernel.Context, _ *Config) error { _ = kv.Key.Of(c); return nil },
})
