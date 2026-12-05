// SPDX-License-Identifier: Apache-2.0

// Package sidecarsstatic is the row sidecars-static, the provider of the sidecars key
// on a self-host (ADR-063 decision 39; ADR-047 decisions 61 to 67). This file is a
// stand-in: its row admits no consumer that names an instance and answers every call
// with errNotBuilt, so that the tables, the definition lint and the tests committed
// before the row build.
package sidecarsstatic

import (
	"errors"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/sidecars-static"

// Config is the config of the row, which has none (ADR-047 decision 65).
type Config struct{}

var errNotBuilt = errors.New("sidecars-static: not built")

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(clock.Key), kernel.Need(launch.CmdlineKey), kernel.Need(launch.SidecarsRecheckKey),
		kernel.Need(kernel.LoggerKey)},
	Provides: []kernel.AnyKey{def.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		return def.Key.Provide(c, standIn{}, kernel.Available(func(caller *kernel.Context) bool {
			return len(kernel.Intercepts[def.Instances](caller, def.Key)) == 0
		}))
	},
})

type standIn struct{}

func (standIn) Endpoint(string) (def.Endpoint, error) { return def.Endpoint{}, errNotBuilt }
func (standIn) Report(string, string)                 {}
