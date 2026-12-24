// SPDX-License-Identifier: Apache-2.0

// Package llmprobe is the test-distribution consumer of llm.Key, until agent-runs opens runs.
package llmprobe

import (
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/llm-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(llm.Key)},
	Apply:  func(c *kernel.Context, _ *Config) error { _ = llm.Key.Of(c); return nil },
})
