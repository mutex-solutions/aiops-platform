// SPDX-License-Identifier: Apache-2.0

package probe

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"

	def "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
)

// The kernel side of probe, written by hand, as the kernel side of a test callback is
// test code (ADR-041 decision 13): what the provider of the key probe in test/dist gives
// the proxy through the wire forms of the root package of sdk/remote (the owner answers of
// 2026-12-05 on group 2, answer G2-Q7).

// ServeCallback answers a Callback of probe with p: Echo, whose payload is an EchoRequest,
// with the EchoReply of p.Echo. Any other method is errors.ErrUnsupported.
func ServeCallback(ctx context.Context, p def.Probe, method string, payload []byte) ([]byte, error) {
	if method != "Echo" {
		return nil, fmt.Errorf("probe has no callback %q: %w", method, errors.ErrUnsupported)
	}
	in := new(EchoRequest)
	if err := proto.Unmarshal(payload, in); err != nil {
		return nil, fmt.Errorf("the payload of the callback Echo: %w", err)
	}
	result, err := p.Echo(ctx, in.GetMsg())
	if err != nil {
		return nil, err
	}
	return proto.Marshal(&EchoReply{Result: result})
}

// Listener is the kernel side of a listener on a hook of probe: a listener that calls Echo
// of the service Probe of the plugin through call, on the registration that call is for.
func Listener(call func(ctx context.Context, method string, in, out any) error) def.Listener {
	return func(ctx context.Context, msg string) (string, error) {
		out := new(EchoReply)
		if err := call(ctx, Probe_Echo_FullMethodName, &EchoRequest{Msg: msg}, out); err != nil {
			return "", err
		}
		return out.GetResult(), nil
	}
}
