// SPDX-License-Identifier: Apache-2.0

// Package changesprobe is the test-distribution consumer of verifiers.Key, of
// credentials.MechanismKey and of executors.Key.
package changesprobe

import (
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/changes-probe"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(verifiers.Key), kernel.Need(credentials.MechanismKey), kernel.Need(executors.Key)},
	Apply: func(c *kernel.Context, _ *Config) error {
		_, _, _ = verifiers.Key.Of(c), credentials.MechanismKey.Of(c), executors.Key.Of(c)
		return nil
	},
})
