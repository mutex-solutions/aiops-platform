// SPDX-License-Identifier: Apache-2.0

// Package remote is the proxy plugin aiops/remote of the release module table, whose
// code runs every locked remote plugin: one plugin value per locked remote id, built
// from the plugin.yaml that install kept, counts as aiops/remote for the binding lists
// (ADR-063 decisions 10, 12 and 41; ADR-044 decision 39). It has no row of its own and
// is in no shipped bundle. It is the first consumer of sidecars (ADR-063 decision 39).
//
// This file is a stand-in: Proxy builds no value until the proxy is written, so that
// the module table, the definition lint and the tests committed before the proxy
// build.
package remote

import (
	"errors"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id of the proxy plugin.
const ID = "aiops/remote"

// Config is the config of the defined value, which has none: the config of a row is
// that of the manifest that the row's value is built from.
type Config struct{}

// Plugin is the defined value of the proxy plugin, with its fixed needs: sidecars,
// which tells it the endpoint of the instance; cmdline, from which it reads the home
// (ADR-041 decision 35, the addition of 2026-12-05 on group 2); remoteHandshake, the
// handshake entry of the gate, whose one consumer it is (ADR-063 decision 57); and the
// kernel's logger. Its entry is the one that the binding lists name.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sidecars.Key), kernel.Need(launch.CmdlineKey), kernel.Need(launch.RemoteHandshakeKey),
		kernel.Need(kernel.LoggerKey)},
})

// errNotBuilt is why the stand-in builds no value.
var errNotBuilt = errors.New("aiops/remote: the proxy is not built")

// Proxy is the factory of the module table: it turns the plugin.yaml that install kept
// of a locked remote plugin into that plugin's value (ADR-044 decision 39). The
// stand-in refuses every manifest.
func Proxy(manifest []byte) (kernel.Plugin, error) { return kernel.Plugin{}, errNotBuilt }
