// SPDX-License-Identifier: Apache-2.0

// Package approvalprobe is the test-distribution consumer of approval.Key, until the surfaces and
// the ledger of S5 are its consumers.
package approvalprobe

import (
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/approval-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(approval.Key)},
	Apply:  func(c *kernel.Context, _ *Config) error { _ = approval.Key.Of(c); return nil },
})
