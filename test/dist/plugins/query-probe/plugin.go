// SPDX-License-Identifier: Apache-2.0

// Package queryprobe is the test-distribution consumer of the two query keys,
// metricsquery.Key and logsquery.Key.
package queryprobe

import (
	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	metricsquery "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/query-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(metricsquery.Key), kernel.Need(logsquery.Key)},
	Apply: func(c *kernel.Context, _ *Config) error {
		_, _ = metricsquery.Key.Of(c), logsquery.Key.Of(c)
		return nil
	},
})
