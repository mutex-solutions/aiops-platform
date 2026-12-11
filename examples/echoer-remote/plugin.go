// SPDX-License-Identifier: Apache-2.0

// Package echoerremote is example/echoer-remote, the remote Go example of S2b: the
// remote Go form of the echoers template, its echoer filled in as examples/echoer's is
// (ADR-063 decisions 31 and 60; G3-D15). Its main, cmd/echoer-remote, serves Plugin over
// the remote protocol; the same value passes the suite of echoers in process, in its own
// tests, and in the runtime remote. It is in no module table, in no shipped bundle and
// not in examples.Plugins.
//
// Its config is Config, decoded by the rules of sdk/plugin.
package echoerremote

import (
	_ "embed"

	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"

	"github.com/mutex-solutions/aiops-platform/examples/echoer-remote/internal/echo"
)

// ID is the plugin id.
const ID = "example/echoer-remote"

// Manifest is plugin.yaml, which the main passes to sdk/remotehost, so that the handshake
// names its digest (ADR-061 decision 51, its note of 2026-12-07; G3-D17).
//
//go:embed plugin.yaml
//kernelcheck:allow-var the bytes of plugin.yaml, embedded at build time and never written
var Manifest []byte

// Config is the row config.
type Config struct {
	// Name is the name the echoer registers under.
	Name string `default:"echoer-remote"`
	// Prefix is what the reply puts before the message; empty, it is "<name>: ".
	Prefix string
}

// Plugin is the plugin: it registers one echoer under the name of its config.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(echoers.Key)},
	Registers: []kernel.AnyKey{echoers.Key},
	Apply: func(c *kernel.Context, cfg *Config) error {
		prefix := cfg.Prefix
		if prefix == "" {
			prefix = cfg.Name + ": "
		}
		return echoers.Key.Of(c).Register(c, cfg.Name, echo.New(c, prefix))
	},
})
