// SPDX-License-Identifier: Apache-2.0

// Package managerprobe is a listener of plugin-manager/changed in the test distribution. It writes
// every change that it heard to <home>/run/manager-probe.json, which a test reads.
package managerprobe

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id and File the state file.
const (
	ID   = "aiops-test/manager-probe"
	File = "manager-probe.json"
)

// Config is the row config, which has none.
type Config struct{}

// Plugin is the listener.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(launch.CmdlineKey)},
	Hooks:  []kernel.HookUse{pluginmanager.Changed.Use(kernel.DefaultStage)},
	Apply: func(c *kernel.Context, _ *Config) error {
		home, ok := launch.CmdlineKey.Of(c).Flag("home")
		if !ok {
			return errors.New("manager-probe: no --home")
		}
		var mu sync.Mutex
		heard := []pluginmanager.Change{}
		pluginmanager.Changed.On(c, kernel.DefaultStage, func(_ context.Context, ch pluginmanager.Change) (any, error) {
			mu.Lock()
			defer mu.Unlock()
			heard = append(heard, ch)
			body, err := json.Marshal(heard)
			if err == nil {
				err = runfile.Write(runfile.Dir(home), File, body)
			}
			return nil, err
		})
		return nil
	},
})
