// SPDX-License-Identifier: Apache-2.0

// Package annotationsprobe is the test-distribution consumer of annotations.Key.
package annotationsprobe

import (
	annotations "github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/annotations-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(annotations.Key)},
	Apply:  func(c *kernel.Context, _ *Config) error { _ = annotations.Key.Of(c); return nil },
})
