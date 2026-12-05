// SPDX-License-Identifier: Apache-2.0

// Package probe is the wire Go of the test definition probe in the wire directory of the
// tests (ADR-054 decision 56; ADR-063 decision 51): the wire types and the glue that the
// adapter generator writes from test/dist/def/probe/v0/probe.proto, and in this file,
// written by hand, the plugin half of the definition, the callback client and the plugin
// half of the listen method (ADR-063 decision 8, its note of 2026-12-01; ADR-041
// decisions 13 and 14), which are stand-ins until their commit. The generator writes no
// adapter for a definition marked callback before S3 (ADR-041 decision 13).
package probe

import (
	"context"
	"errors"

	"google.golang.org/grpc"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	def "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
)

// Definition is the definition of the adapter, as Identify names it and a Callback and a
// Register carry it.
const Definition = "probe@0.1"

// Adapter is the plugin half of probe@0.1 that the main of a remote test plugin passes to
// sdk/remotehost. In the plugin process it provides def.Key and serves the service Probe.
var Adapter remote.Adapter = adapter{}

type adapter struct{}

func (adapter) Definition() string { return Definition }

func (adapter) Key() kernel.AnyKey { return def.Key }

func (adapter) Provide(c *kernel.Context, s remote.Session) error {
	return def.Key.Provide(c, client{s})
}

func (adapter) Serve(r grpc.ServiceRegistrar, target func(context.Context, string) (any, error)) {
	RegisterProbeServer(r, server{target})
}

// errStandIn is what each stand-in returns.
var errStandIn = errors.New("probe: the plugin half is a stand-in")

// client is def.Probe in a plugin process, a stand-in.
type client struct{ s remote.Session }

func (client) Echo(context.Context, string) (string, error) { return "", errStandIn }

func (client) Listen(*kernel.Context, *kernel.Event[string], string, def.Listener) error {
	return errStandIn
}

// server serves the calls of the kernel, a stand-in.
type server struct {
	target func(context.Context, string) (any, error)
}

func (server) Echo(context.Context, *EchoRequest) (*EchoReply, error) { return nil, errStandIn }
