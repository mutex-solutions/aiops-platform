// SPDX-License-Identifier: Apache-2.0

// Package stampers stands for the Go of the definition stampers at its contrib minor until
// the adapter generator writes it from the proto of the definition (ADR-063 decisions 13
// and 44): the wire types, the full name of the call, and the adapter on both sides.
// Each is a stub that answers that it is not generated, written by hand so that the
// tests of the adapter compile.
package stampers

import (
	"context"
	"errors"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/reflect/protoreflect"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

var errStub = errors.New("the adapter of stampers is not generated")

// Stamper_Stamp_FullMethodName is the full name of the call Stamp.
const Stamper_Stamp_FullMethodName = "/aiops.def.stampers.v0.Stamper/Stamp"

// StampRequest is the request of Stamp, a stub.
type StampRequest struct{ Body string }

func (*StampRequest) ProtoReflect() protoreflect.Message { return nil }
func (x *StampRequest) GetBody() string                  { return x.Body }

// StampReply is the reply of Stamp, a stub.
type StampReply struct{ Result string }

func (*StampReply) ProtoReflect() protoreflect.Message { return nil }
func (x *StampReply) GetResult() string                { return x.Result }

// Adapter is the adapter of stampers@0.2, a stub that provides nothing and serves nothing.
var Adapter remote.Adapter = adapter{}

type adapter struct{}

func (adapter) Definition() string                                                      { return "stampers@0.2" }
func (adapter) Key() kernel.AnyKey                                                      { return def.Key }
func (adapter) Provide(*kernel.Context, remote.Session) error                           { return errStub }
func (adapter) Serve(grpc.ServiceRegistrar, func(context.Context, string) (any, error)) {}

// NewStamper is the kernel half of the adapter, a stub that makes no call.
func NewStamper(remote.Invoker, uint64) def.Stamper { return stamper{} }

type stamper struct{}

func (stamper) Stamp(context.Context, string) (string, error) { return "", errStub }
