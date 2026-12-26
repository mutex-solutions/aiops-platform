// SPDX-License-Identifier: Apache-2.0

// Package fleetcomposer is the fleet composer (04-c3-agent-fleet-gateway.md section 2.4): the
// provider of the fleetTemplates registry and the dispatcher of its templates. It is stateless
// and needs no sql, so fleet serves with it and aiopsctl renders with it from the same rows.
package fleetcomposer

import (
	"errors"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/fleet-composer/internal/composer"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/fleet-composer"

// Config is the row config: the limits of the guard, each per row and tenant, and positive.
type Config struct {
	// Deadline is how long one call of a template may take, the wait for its place included.
	Deadline time.Duration `default:"2s"`
	// InFlight is how many calls of one row may be in flight at once. Others wait.
	InFlight int `default:"8"`
	// BreakAfter is how many calls of one row fail in a row before its breaker opens.
	BreakAfter int `default:"3"`
	// Rest is how long an open breaker withholds every call before it lets a trial through.
	Rest time.Duration `default:"5s"`
}

// Plugin is the fleet composer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(kernel.LoggerKey)},
	Provides: []kernel.AnyKey{fleettemplates.Key},
	Validate: func(cfg *Config) error {
		if cfg.Deadline <= 0 || cfg.InFlight <= 0 || cfg.BreakAfter <= 0 || cfg.Rest <= 0 {
			return errors.New("deadline, inFlight, breakAfter and rest are each positive")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		return fleettemplates.Key.Provide(c, composer.New(c, composer.Limits(*cfg), kernel.LoggerKey.Of(c).For(c)))
	},
})
