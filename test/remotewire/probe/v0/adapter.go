// SPDX-License-Identifier: Apache-2.0

// Package probe is the wire Go of the test definition probe in the wire directory of the
// tests (ADR-054 decision 56; ADR-063 decision 51): the wire types and the glue that the
// adapter generator writes from test/dist/def/probe/v0/probe.proto, and in this file,
// written by hand, the plugin half of the definition, the callback client and the plugin
// half of the listen method (ADR-063 decision 8, its note of 2026-12-01; ADR-041
// decisions 13 and 14). The generator writes no adapter for a definition marked callback
// before S3 (ADR-041 decision 13).
package probe

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	def "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
)

// Definition is the definition of the adapter, as Identify names it and a Callback and a
// Register carry it.
const Definition = "probe@0.1"

// Adapter is the plugin half of probe@0.1 that the main of a remote test plugin passes to
// sdk/remotehost. In the plugin process it provides def.Key: Echo crosses as a Callback
// of the activation and Listen as a Register of kind listener. It serves the service
// Probe, each call of the kernel on the listener that it names.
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

// client is def.Probe in a plugin process.
type client struct{ s remote.Session }

// Echo sends the Callback Echo with the encoded request, whose timeout is what is left of
// the deadline of ctx, and returns the result of the reply that its Result carries. A msg
// that is not valid UTF-8 is the error of remote.ValidUTF8, with no Callback.
func (c client) Echo(ctx context.Context, msg string) (string, error) {
	req := &EchoRequest{Msg: msg}
	if err := remote.ValidUTF8(req); err != nil {
		return "", err
	}
	in, err := proto.Marshal(req)
	if err != nil {
		return "", err
	}
	out, err := c.s.Callback(ctx, Definition, "Echo", in, nil)
	if err != nil {
		return "", err
	}
	reply := new(EchoReply)
	if err := proto.Unmarshal(out, reply); err != nil {
		return "", fmt.Errorf("the answer of the callback Echo: %w", err)
	}
	return reply.GetResult(), nil
}

// Listen sends a Register of kind listener for hook at stage and holds fn as that
// registration, labelled with both.
func (c client) Listen(cx *kernel.Context, hook *kernel.Event[string], stage string, fn def.Listener) error {
	if hook == nil || fn == nil {
		return errors.New("probe: a listener with no hook or no function")
	}
	return c.s.Register(cx, remote.Registration{Definition: Definition, Label: "probe:" + hook.Name() + "/" + stage, Hook: hook.Name(), Stage: stage}, fn)
}

// server serves the calls of the kernel, each on the listener that it names. A refusal of
// target crosses as it is, and an error of the listener, or a result that
// remote.ValidUTF8 refuses, as remote.ContributionStatus has it (ADR-041 decision 10).
type server struct {
	target func(context.Context, string) (any, error)
}

func (s server) Echo(ctx context.Context, in *EchoRequest) (*EchoReply, error) {
	t, err := s.target(ctx, Definition)
	if err != nil {
		return nil, err
	}
	result, err := t.(def.Listener)(ctx, in.GetMsg())
	reply := &EchoReply{Result: result}
	if err == nil {
		err = remote.ValidUTF8(reply)
	}
	if err != nil {
		return nil, remote.ContributionStatus(ctx, err).Err()
	}
	return reply, nil
}
