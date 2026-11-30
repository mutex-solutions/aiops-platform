// SPDX-License-Identifier: Apache-2.0

package handshake

// The names below stand for the Go of the handshake until the first run of the compiler
// writes it (ADR-063 decisions 6 and 45): the message Hello and its enum Kind, which
// protoc-gen-go writes, and the glue of the call, which tools/adaptergen writes. Each is
// written by hand, does nothing and answers that it is not generated, so that the tests
// of the glue compile; that run deletes this file.

import (
	"context"
	"errors"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Kind stands for the enum Kind of handshake.proto.
type Kind int32

const (
	Kind_KIND_UNSPECIFIED Kind = 0
	Kind_KERNEL           Kind = 1
	Kind_PLUGIN           Kind = 2
)

// Hello stands for the message Hello of handshake.proto.
type Hello struct {
	Majors      []uint32
	Kind        Kind
	Diagnostics map[string]string
}

func (*Hello) GetMajors() []uint32                { return nil }
func (*Hello) ProtoReflect() protoreflect.Message { return nil }

// Handshake_Hello_FullMethodName and Handshake_ServiceDesc stand for the names of the
// glue, which hold nothing here.
const Handshake_Hello_FullMethodName = ""

var Handshake_ServiceDesc = grpc.ServiceDesc{}

// HandshakeServer and HandshakeClient stand for the two sides of the call.
type HandshakeServer interface {
	Hello(context.Context, *Hello) (*Hello, error)
}

type HandshakeClient interface {
	Hello(ctx context.Context, in *Hello, opts ...grpc.CallOption) (*Hello, error)
}

// RegisterHandshakeServer registers nothing.
func RegisterHandshakeServer(grpc.ServiceRegistrar, HandshakeServer) {}

// NewHandshakeClient returns a client whose call answers that the glue is not generated.
func NewHandshakeClient(grpc.ClientConnInterface) HandshakeClient { return stubClient{} }

type stubClient struct{}

func (stubClient) Hello(context.Context, *Hello, ...grpc.CallOption) (*Hello, error) {
	return nil, errors.New("the glue of the handshake is not generated")
}
