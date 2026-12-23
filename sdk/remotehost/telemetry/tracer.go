// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"context"
	"slices"

	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotetracer "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tracer/v0"
)

// Tracer provides tracer.Key in a plugin process. Record collects, and Finished holds
// nothing there. The last line of the activation says how many spans the kernel did not
// take.
var Tracer remote.Adapter = remote.CallbackAdapter(remotetracer.Definition, tracer.Key, func(c *kernel.Context, s remote.Session) error {
	calls := remotetracer.Client{S: s}
	r := &recorder{client[tracer.SpanData]{what: "spans", encode: spans, export: func(ctx context.Context, data []byte) error {
		_, err := calls.Export(ctx, &remotetracer.ExportRequest{Data: data}) // the kernel counts what it drops
		return err
	}}}
	// It runs after the last flush, and after the disposers of the plugin.
	c.Defer("spans that are left", func(context.Context) error {
		r.mu.Lock()
		n := len(r.wait) + r.lost
		r.mu.Unlock()
		if n > 0 {
			r.log.Warn("the activation ended, and the kernel did not confirm these spans of it", "spans", n)
		}
		return nil
	})
	r.start(c)
	return tracer.Key.Provide(c, tracer.Tracer(r))
})

type recorder struct{ client[tracer.SpanData] }

func (r *recorder) Record(_ context.Context, s tracer.SpanData) error {
	leave, err := r.enter()
	if err != nil {
		return err
	}
	defer leave()
	if err := s.Check(); err != nil {
		return err
	}
	s.Attrs = slices.Clone(s.Attrs)
	r.add(s)
	return nil
}

func (r *recorder) Finished(ctx context.Context) ([]tracer.SpanData, error) {
	leave, err := r.enter()
	if err != nil {
		return nil, err
	}
	leave()
	return nil, ctx.Err()
}

// spans is one OTLP TracesData that holds each span.
func spans(ss []tracer.SpanData) proto.Message {
	out := &tracev1.ScopeSpans{}
	for _, s := range ss {
		o := &tracev1.Span{TraceId: s.Trace[:], SpanId: s.Span[:], Name: text(s.Name), Kind: tracev1.Span_SPAN_KIND_INTERNAL,
			StartTimeUnixNano: uint64(s.Start.UnixNano()), EndTimeUnixNano: uint64(s.End.UnixNano())}
		if s.Parent != [8]byte{} {
			o.ParentSpanId = s.Parent[:]
		}
		for _, a := range s.Attrs {
			o.Attributes = append(o.Attributes, attribute(a.Key, a.Value))
		}
		if s.Error != "" {
			o.Status = &tracev1.Status{Code: tracev1.Status_STATUS_CODE_ERROR, Message: text(s.Error)}
		}
		out.Spans = append(out.Spans, o)
	}
	return &tracev1.TracesData{ResourceSpans: []*tracev1.ResourceSpans{{ScopeSpans: []*tracev1.ScopeSpans{out}}}}
}
