// SPDX-License-Identifier: Apache-2.0

// Package harnessremote is example/harness-remote, the remote reference harness (ADR-051 decision 14;
// 07-c4-plugin-sdk.md section 5): a small loop in a process of its own that reaches the model and the
// tools of a run by the callbacks of the remote protocol alone. It has no network, no credential and no
// judgement of its own, and shows what the contract of a harness asks for: the steps, the caps, the last
// request and the cancel.
//
// Its main, cmd/harness-remote, serves Plugin over the remote protocol; the same value passes the suite of
// harnesses in process, in its own tests, and in the runtime remote. It is in no module table, in no
// shipped bundle and not in examples.Plugins.
package harnessremote

import (
	_ "embed"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"

	"github.com/mutex-solutions/aiops-platform/examples/harness-remote/internal/loop"
)

// ID is the plugin id.
const ID = "example/harness-remote"

// Manifest is plugin.yaml, which the main passes to sdk/remotehost, so that the handshake
// names its digest (ADR-061 decision 51, its note of 2026-12-07; G3-D17).
//
//go:embed plugin.yaml
//kernelcheck:allow-var the bytes of plugin.yaml, embedded at build time and never written
var Manifest []byte

// Config is the row config.
type Config struct {
	// Name is the name that the harness registers under, which a pillar selects it by.
	Name string `default:"harness-remote"`
}

// Plugin is the plugin. It reads neither llm nor tools, since the request of a run has the views of both.
// It needs them because the manifest of a remote plugin names each definition that it calls back.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(llm.Key), kernel.Need(tools.Key)},
	Registers: []kernel.AnyKey{harnesses.Key},
	Apply: func(c *kernel.Context, cfg *Config) error {
		return harnesses.Key.Of(c).Register(c, cfg.Name, loop.New(ID, "0.1.0"))
	},
})
