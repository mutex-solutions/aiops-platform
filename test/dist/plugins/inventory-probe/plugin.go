// SPDX-License-Identifier: Apache-2.0

// Package inventoryprobe is the test-distribution consumer of pluginInventory and health. It
// declares its probes as a plugin does, through For, and writes at each round what the
// inventory lists and inspects to <home>/run/inventory-probe.json, which a test reads.
package inventoryprobe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id and File the state file.
const (
	ID   = "aiops-test/inventory-probe"
	File = "inventory-probe.json"
)

// Config is the row config.
type Config struct {
	Every time.Duration `json:"every" default:"20ms"`
	// Health is what one of the two probes of the row answers; the other one is ok.
	Health string `json:"health" default:"ok"`
	// Inspect is the row that the probe inspects.
	Inspect string `json:"inspect" default:"nobody"`
}

// State is the state file.
type State struct {
	Rounds    int                   `json:"rounds"`
	Rows      []plugininventory.Row `json:"rows"`
	Inspected plugininventory.Row   `json:"inspected"`
	NotFound  bool                  `json:"notFound"` // Inspect answered ErrNotFound
	Error     string                `json:"error"`
}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(plugininventory.Key), kernel.Want(health.Key), kernel.Need(launch.CmdlineKey)},
	Validate: func(cfg *Config) error {
		if cfg.Every <= 0 {
			return errors.New("inventory-probe: every must be positive")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		home, ok := launch.CmdlineKey.Of(c).Flag("home")
		if !ok {
			return errors.New("inventory-probe: no --home")
		}
		h := health.For(c)
		h.Probe("ok", func(context.Context) (health.Status, string) { return health.OK, "" })
		h.Probe("set", func(context.Context) (health.Status, string) { return health.Status(cfg.Health), "set by the config" })
		inv := plugininventory.Key.Of(c)
		c.Go("inventory-probe", func(ctx context.Context) error {
			tick := time.NewTicker(cfg.Every)
			defer tick.Stop()
			for round := 1; ; round++ {
				s, err := read(ctx, inv, cfg.Inspect)
				if ctx.Err() != nil {
					return nil
				}
				if err != nil {
					s.Error = err.Error()
				}
				s.Rounds = round
				body, err := json.Marshal(s)
				if err == nil {
					err = runfile.Write(runfile.Dir(home), File, body)
				}
				if err != nil {
					return fmt.Errorf("inventory-probe: %w", err)
				}
				select {
				case <-ctx.Done():
				case <-tick.C:
				}
			}
		})
		return nil
	},
})

func read(ctx context.Context, inv plugininventory.Inventory, row string) (s State, err error) {
	if s.Rows, err = inv.List(ctx); err != nil {
		return s, err
	}
	s.Inspected, err = inv.Inspect(ctx, row)
	if s.NotFound = errors.Is(err, plugininventory.ErrNotFound); s.NotFound {
		err = nil
	}
	return s, err
}
