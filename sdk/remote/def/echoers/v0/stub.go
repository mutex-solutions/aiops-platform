// SPDX-License-Identifier: Apache-2.0

// Package echoers stands for the Go of the definition echoers at its contrib minor until
// the adapter generator writes it from the proto of the definition (ADR-063 decisions 13
// and 44): the wire types, the full name of the call, and the adapter on both sides.
// Each is a stub that answers that it is not generated, written by hand so that the
// tests of the adapter compile.
package echoers

import (
	"context"
	"errors"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/reflect/protoreflect"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

var errStub = errors.New("the adapter of echoers is not generated")

// Echoer_Echo_FullMethodName is the full name of the call Echo.
const Echoer_Echo_FullMethodName = "/aiops.def.echoers.v0.Echoer/Echo"

// EchoRequest is the request of Echo, a stub.
type EchoRequest struct{ Msg string }

func (*EchoRequest) ProtoReflect() protoreflect.Message { return nil }
func (x *EchoRequest) GetMsg() string                   { return x.Msg }

// EchoReply is the reply of Echo, a stub.
type EchoReply struct{ Result string }

func (*EchoReply) ProtoReflect() protoreflect.Message { return nil }
func (x *EchoReply) GetResult() string                { return x.Result }

// Adapter is the adapter of echoers@0.2, a stub that provides nothing and serves nothing.
var Adapter remote.Adapter = adapter{}

type adapter struct{}

func (adapter) Definition() string                                                      { return "echoers@0.2" }
func (adapter) Key() kernel.AnyKey                                                      { return def.Key }
func (adapter) Provide(*kernel.Context, remote.Session) error                           { return errStub }
func (adapter) Serve(grpc.ServiceRegistrar, func(context.Context, string) (any, error)) {}

// NewEchoer is the kernel half of the adapter, a stub that makes no call.
func NewEchoer(remote.Invoker, uint64) def.Echoer { return echoer{} }

type echoer struct{}

func (echoer) Echo(context.Context, string) (string, error) { return "", errStub }
