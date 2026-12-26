// SPDX-License-Identifier: Apache-2.0

// Package harnesses maps harnesses@0.1 by hand (ADR-051 decisions 9 and 14; ADR-041 decision 35, the
// addition of 2026-12-24 on a remote harness). A turn of a run is one call, a stream in both directions:
// the request, then the steps, each answered once it is written, so that Send of the sink says in both
// runtimes what became of a step. The views of the run are callbacks (runs).
package harnesses

import (
	"context"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/def/harnesses/v0/runs"
)

// served is a harness in the plugin process, with the session by which it reaches its runs.
type served struct {
	def.Harness
	s remote.Session
}

func (r registry) Register(c *kernel.Context, name string, h def.Harness) error {
	if h == nil {
		return fmt.Errorf("%w: %q has no harness", def.ErrDescriptor, name)
	}
	b, err := proto.Marshal(&RegisterSpec{Harness: wireDescriptor(h.Describe())})
	if err != nil { // a text that is not UTF-8
		return fmt.Errorf("%w: %w", def.ErrDescriptor, err)
	}
	return r.s.Register(c, remote.Registration{Definition: Definition, Label: def.Label(name), Name: name, Spec: b}, served{h, r.s})
}

func (r registry) Inventory() (out []def.Entry) {
	for _, name := range r.s.Names(Definition) {
		out = append(out, def.Entry{Registration: tenants.Registration{Name: name}})
	}
	return out
}

// The handle of a run is its secret on the wire, which the harness of the plugin process never sees.
func wireRunHandle(h *def.RunHandle) *RunHandle          { return &RunHandle{Id: h.ID, Secret: h.Secret()} }
func readRunHandle(w *RunHandle) (*def.RunHandle, error) { return &def.RunHandle{ID: w.GetId()}, nil }

func (s server) Run(stream grpc.BidiStreamingServer[RunRequest, RunReply]) error {
	ctx := stream.Context()
	t, err := s.target(ctx, Definition)
	if err != nil {
		return err
	}
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	if req, _ := readRequest(first.GetRequest()); req != nil { // no field of it can be wrong
		h, secret := t.(served), first.Request.GetRun().GetSecret()
		req.Model = runs.Model(ctx, h.s, secret)
		if req.Tools, err = runs.Set(ctx, h.s, secret); err == nil {
			err = h.Run(ctx, req, &runReplies{stream: stream})
		}
	}
	if err != nil {
		return failed(ctx, err)
	}
	return nil
}

// NewHarness returns the kernel half of the registration effect, with what its spec says of it. Its runs
// are known to table, by which the callbacks of the instance find them, and views is that of the registry.
func NewHarness(call remote.Invoker, effect uint64, spec []byte, table *runs.Table, views runs.Views) (def.Harness, error) {
	w := new(RegisterSpec)
	if len(spec) > 64<<10 || proto.Unmarshal(spec, w) != nil {
		return nil, fmt.Errorf("%w: the spec of the registration does not decode, or is over 64 KiB", def.ErrDescriptor)
	}
	return harness{call, effect, w.Harness, table, views}, nil
}

type harness struct {
	call   remote.Invoker
	effect uint64
	is     *Descriptor
	table  *runs.Table
	views  runs.Views
}

func (x harness) Describe() *def.Descriptor { d, _ := readDescriptor(x.is); return d }

func (x harness) Run(ctx context.Context, req *def.Request, out def.Sink) error {
	run, done := x.table.Open(ctx, req.Run, x.views)
	defer done()
	w := *req
	w.Task.Trigger, w.Task.Actor, w.Task.Priority = "", "", 0 // which are for the process of the consumer
	return run.Why(callRun(run.Context(), x.call, x.effect, &w, run.Steps(out.Send)))
}
