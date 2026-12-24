// SPDX-License-Identifier: Apache-2.0

// Package secretsprobe is the test-distribution consumer of secrets.Key.
package secretsprobe

import (
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/secrets-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(secrets.Key)},
	Apply:  func(c *kernel.Context, _ *Config) error { _ = secrets.Key.Of(c); return nil },
})
