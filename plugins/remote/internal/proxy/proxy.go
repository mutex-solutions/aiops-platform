// SPDX-License-Identifier: Apache-2.0

// Package proxy is the logic of the proxy plugin aiops/remote: the in-process fiber of
// a locked remote plugin, one row per remote instance, which dials its instance over
// mutual TLS, handshakes before the row is ACTIVE, registers the plugin's contributions
// with the dispatchers that serve their definition versions and carries their calls
// (ADR-063 decision 11; ADR-041 decisions 4 to 19). plugins/remote reaches it through New
// alone, from its seam (answer G2-Q4 of the owner answers of 2026-12-05 on group 2, under
// ADR-041 decision 35).
//
// This file is a stand-in: New builds a value whose activation fails, so that the tests
// committed before the proxy build.
package proxy

import (
	"context"
	"errors"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
)

// Adapter is one entry of the table of the generated adapters (answer G2-Q14): the
// definition, as Register names it, the key of its registry, and Register, which
// registers the kernel half of the adapter, made on call and effect, under name with the
// registry that c injects.
type Adapter struct {
	Definition string
	Key        kernel.AnyKey
	Register   func(c *kernel.Context, name string, call remote.Invoker, effect uint64) error
}

// Options is what the caller of New passes besides the manifest: the dial of the seam,
// which takes the endpoint that sidecars gave and the files under the home (answers
// G2-Q4 and G2-QC), the construction data of the kernel side (ADR-041 decision 16), the
// table of the adapters and the release that Hello.diagnostics carries.
type Options struct {
	Dial     func(ctx context.Context, endpoint string, files kernelside.Files) (*kernelside.Conn, error)
	Timings  kernelside.Timings
	Adapters []Adapter
	Release  string
}

var errNotBuilt = errors.New("the proxy is not built")

// New returns the value of the remote plugin m, whose plugin.yaml install kept as kept.
// The stand-in's activation fails.
func New(defined kernel.Plugin, kept []byte, m plugin.Manifest, set plugin.ContributionSet, o Options) (kernel.Plugin, error) {
	return plugin.FromManifest(defined, m, set, func(*kernel.Context, plugin.Manifest, *plugin.ManifestConfig) error { return errNotBuilt })
}
