// SPDX-License-Identifier: Apache-2.0

// Package indexprobe is the test-distribution consumer of pluginIndex. It asks for what its config
// names once, when it is applied, as the manager does on an operator's command, and writes the
// answer to <home>/run/index-probe.json, which a test reads.
package indexprobe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginindex "github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id and File the state file.
const (
	ID   = "aiops-test/index-probe"
	File = "index-probe.json"
)

// Config is the row config.
type Config struct {
	Query string `json:"query"` // what the search asks for, "" for all
	// Resolve is the plugin id that is resolved at its newest version, "" for none.
	Resolve string `json:"resolve"`
}

// State is the state file.
type State struct {
	Found    []operations.Found `json:"found"`
	Resolved operations.Found   `json:"resolved"`
	NoIndex  bool               `json:"noIndex"` // the site names no index
	Error    string             `json:"error"`
}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(pluginindex.Key), kernel.Need(launch.CmdlineKey)},
	Apply: func(c *kernel.Context, cfg *Config) error {
		home, ok := launch.CmdlineKey.Of(c).Flag("home")
		if !ok {
			return errors.New("index-probe: no --home")
		}
		idx := pluginindex.Key.Of(c)
		c.Go("index-probe", func(ctx context.Context) error {
			var s State
			var err error
			if s.Found, err = idx.Search(ctx, cfg.Query); err == nil && cfg.Resolve != "" {
				s.Resolved, err = idx.Resolve(ctx, cfg.Resolve, "", "")
			}
			if ctx.Err() != nil {
				return nil
			}
			if s.NoIndex = errors.Is(err, pluginindex.ErrNoIndex); err != nil {
				s.Error = err.Error()
			}
			body, err := json.Marshal(s)
			if err == nil {
				err = runfile.Write(runfile.Dir(home), File, body)
			}
			if err != nil {
				return fmt.Errorf("index-probe: %w", err)
			}
			return nil
		})
		return nil
	},
})
