// SPDX-License-Identifier: Apache-2.0

// Package gatewayprobe is the test-distribution consumer of gateway.Key. The first consumer of
// a release is the row that rotates the signing keys.
package gatewayprobe

import (
	gateway "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/gateway-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(gateway.Key)},
	Apply:  func(c *kernel.Context, _ *Config) error { _ = gateway.Key.Of(c); return nil },
})
