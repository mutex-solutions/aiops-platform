// SPDX-License-Identifier: Apache-2.0

// Package tools maps tools@0.1 by hand (ADR-048 decision 16). What a tool says of itself crosses once, in
// its Register. The callbacks of the service ToolSet are those of a harness (runs, below harnesses).
package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

// The mapping of the messages that the callbacks have too, whose fields cannot be wrong.
func WireSpec(s *def.ToolSpec) *ToolSpec                    { return wireToolSpec(s) }
func ReadSpec(w *ToolSpec) *def.ToolSpec                    { s, _ := readToolSpec(w); return s }
func WireCall(r *def.InvokeRequest) *InvokeRequest          { return wireInvokeRequest(r) }
func ReadCall(w *InvokeRequest) *def.InvokeRequest          { r, _ := readInvokeRequest(w); return r }
func WireResult(r *def.InvokeResult) *InvokeResult          { return wireInvokeResult(r) }
func ReadResult(w *InvokeResult) (*def.InvokeResult, error) { return readInvokeResult(w) }

func (r registry) Register(c *kernel.Context, name string, o def.Options, t def.Tool) error {
	if t == nil {
		return fmt.Errorf("%w: %q has no tool", def.ErrSpec, name)
	}
	s, err := t.Describe(c.Std())
	b, bad := proto.Marshal(&RegisterSpec{Tool: wireToolSpec(s), Options: wireOptions(&o)}) // a text that is not UTF-8
	if err = cmp.Or(err, o.Check(), s.Check(), bad); err != nil {
		return err
	}
	return r.s.Register(c, remote.Registration{Definition: Definition, Label: def.Label(name), Name: name, Spec: b}, t)
}

// Describe asks for the tenant of the instance: the empty handle in ctx says that it is for one.
func (s server) Describe(ctx context.Context, _ *DescribeRequest) (*DescribeReply, error) {
	t, err := s.target(ctx, Definition)
	if err != nil {
		return nil, err
	}
	if _, err = t.(def.Tool).Describe(tenants.With(ctx, tenants.Handle{})); err != nil && !errors.Is(err, def.ErrPrerequisite) {
		return nil, failed(ctx, err)
	}
	return &DescribeReply{Lacks: err != nil}, nil
}

func (s server) Invoke(ctx context.Context, in *InvokeRequest) (*InvokeReply, error) {
	t, err := s.target(ctx, Definition)
	if err != nil {
		return nil, err
	}
	got, err := t.(def.Tool).Invoke(ctx, ReadCall(in))
	reply := &InvokeReply{Result: wireInvokeResult(got)}
	_, bad := proto.Marshal(reply)
	if err = cmp.Or(err, bad); err != nil {
		return nil, failed(ctx, err)
	}
	return reply, nil
}

// NewTool returns the kernel half of the registration effect, with what its spec says.
func NewTool(call remote.Invoker, effect uint64, spec []byte) (def.Options, def.Tool, error) {
	w := new(RegisterSpec)
	if len(spec) > 256<<10 || proto.Unmarshal(spec, w) != nil {
		return def.Options{}, nil, fmt.Errorf("%w: that of the registration does not decode, or is over 256 KiB", def.ErrSpec)
	}
	o, _ := readOptions(cmp.Or(w.Options, new(Options)))
	return *o, tool{call, effect, w.Tool}, o.Check()
}

type tool struct {
	call   remote.Invoker
	effect uint64
	spec   *ToolSpec
}

func (x tool) Describe(ctx context.Context) (*def.ToolSpec, error) {
	s, err := readToolSpec(x.spec)
	reply := new(DescribeReply)
	if _, asked := tenants.FromContext(ctx); asked && len(s.Prerequisites) > 0 {
		err = x.call.Invoke(ctx, x.effect, Tool_Describe_FullMethodName, &DescribeRequest{}, reply)
	}
	if err == nil && reply.Lacks {
		err = def.ErrPrerequisite
	}
	return s, err
}

func (x tool) Invoke(ctx context.Context, req *def.InvokeRequest) (*def.InvokeResult, error) {
	reply := new(InvokeReply)
	err := x.call.Invoke(ctx, x.effect, Tool_Invoke_FullMethodName, wireInvokeRequest(req), reply)
	r, bad := readInvokeResult(reply.Result) // nil after an error
	return r, cmp.Or(known(err), bad)
}
