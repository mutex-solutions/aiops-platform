// SPDX-License-Identifier: Apache-2.0

package remotev0

// The names below stand for the Go of aiops.remote.v0 until the compiler writes it from
// remote.proto (ADR-041 decisions 4 and 8; ADR-063 decision 13): the frames of the
// session, which protoc-gen-go writes, and the glue of the session, which
// tools/adaptergen writes. Each is written by hand, does nothing and answers that it is
// not generated, so that the tests of the glue compile; the commit that declares the
// messages deletes this file.

import (
	"context"
	"errors"

	"google.golang.org/grpc"
)

type isKernelFrame_Message interface{ isKernelFrame_Message() }
type isPluginFrame_Message interface{ isPluginFrame_Message() }

// KernelFrame and PluginFrame stand for the frames of the two sides.
type KernelFrame struct {
	Id, Re  uint64
	Message isKernelFrame_Message
}

type PluginFrame struct {
	Id, Re  uint64
	Message isPluginFrame_Message
}

type Ping struct{}
type Pong struct{}
type KernelFrame_Ping struct{ Ping *Ping }
type PluginFrame_Pong struct{ Pong *Pong }

func (*KernelFrame_Ping) isKernelFrame_Message() {}
func (*PluginFrame_Pong) isPluginFrame_Message() {}

func (*KernelFrame) GetId() uint64  { return 0 }
func (*KernelFrame) GetPing() *Ping { return nil }
func (*PluginFrame) GetId() uint64  { return 0 }
func (*PluginFrame) GetRe() uint64  { return 0 }
func (*PluginFrame) GetPong() *Pong { return nil }

// Remote_Session_FullMethodName and Remote_ServiceDesc stand for the names of the glue,
// which hold nothing here.
const Remote_Session_FullMethodName = ""

var Remote_ServiceDesc = grpc.ServiceDesc{}

// RemoteServer and RemoteClient stand for the two sides of the session.
type RemoteServer interface {
	Session(grpc.BidiStreamingServer[KernelFrame, PluginFrame]) error
}

type RemoteClient interface {
	Session(ctx context.Context, opts ...grpc.CallOption) (grpc.BidiStreamingClient[KernelFrame, PluginFrame], error)
}

// RegisterRemoteServer registers nothing.
func RegisterRemoteServer(grpc.ServiceRegistrar, RemoteServer) {}

// NewRemoteClient returns a client whose session answers that the glue is not generated.
func NewRemoteClient(grpc.ClientConnInterface) RemoteClient { return stubClient{} }

type stubClient struct{}

func (stubClient) Session(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[KernelFrame, PluginFrame], error) {
	return nil, errors.New("the glue of the session is not generated")
}
