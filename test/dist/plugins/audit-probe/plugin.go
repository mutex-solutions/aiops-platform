// SPDX-License-Identifier: Apache-2.0

// Package auditprobe is the test-distribution consumer of audit.Key.
package auditprobe

import (
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/audit-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(audit.Key)},
	Apply:  func(c *kernel.Context, _ *Config) error { _ = audit.Key.Of(c); return nil },
})
