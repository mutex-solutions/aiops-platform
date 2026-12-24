// SPDX-License-Identifier: Apache-2.0

// Package complianceprobe is the test-distribution consumer of compliance.Key.
package complianceprobe

import (
	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/compliance-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(compliance.Key)},
	Apply:  func(c *kernel.Context, _ *Config) error { _ = compliance.Key.Of(c); return nil },
})
