// SPDX-License-Identifier: Apache-2.0

// Package harnessnative is the row harness-native of aiops-base: the first-party loop, and the
// default harness of every shipped profile (ADR-052; 05-c3-pillars.md section 5.4). It reaches a model
// and a tool by the two views of its request alone, keeps nothing outside a run, and holds no text for
// a model: what a run says beside the texts of the request are the words of its pillar.
//
// This file holds the row; the loop is in internal/loop.
package harnessnative

import (
	"github.com/mutex-solutions/aiops-platform/plugins/harness-native/internal/loop"
	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name the name of the harness, which is that of the row.
const (
	ID   = "aiops/harness-native"
	Name = "harness-native"
)

// Version is that of the manifest, which a test holds it to.
const Version = "0.1.0"

// Config is the row config, which has no field: the caps of a run come with its request, and the rest
// is of the rows of the loop.
type Config struct{}

// Plugin is the row. It provides agentLoop, so it owns the hooks loop/pre-step and loop/tool-result.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(harnesses.Key)},
	Provides:  []kernel.AnyKey{agentloop.Key},
	Registers: []kernel.AnyKey{harnesses.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		// No departure: the loop meets the whole contract.
		h := loop.Harness{C: c, Hooks: agentloop.Bind(c), Name: Name, Is: harnesses.Descriptor{ID: ID, Version: Version, Kinds: harnesses.Kinds()}}
		if err := agentloop.Key.Provide(c, struct{}{}); err != nil {
			return err
		}
		return harnesses.Key.Of(c).Register(c, Name, h)
	},
})
