// SPDX-License-Identifier: Apache-2.0

package otlp

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/sdk/instrumentation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"
	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	metricsv1 "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcev1 "go.opentelemetry.io/proto/otlp/resource/v1"

	logs "github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
)

// instance returns a new service.instance.id, a random UUID of version 4. Two processes that
// send the same series are two sources.
func instance() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // it never fails (crypto/rand)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// from is the resource of everything that the process instance sends.
func from(instance string) *resource.Resource {
	return resource.NewSchemaless(attribute.String("service.name", "aiops"), attribute.String("service.instance.id", instance))
}

// text returns s as the UTF-8 that protobuf wants, since one string that is none would fail a
// whole export.
func text(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

// series turns what Gather returns, totals since the provider or the fiber began, into
// cumulative data points. The metrics SDK has no exporter without gRPC's compressor, so these
// are the messages of OTLP themselves. It remembers each series, since a total means nothing without the
// time from which it counts, which Gather does not give.
type series struct {
	next  time.Time // from when a series counts that was not there at the last export
	known map[string]begun
}

// begun is a series at the last export.
type begun struct {
	at    time.Time
	value float64
	count uint64
}

func (s *series) data(instance string, all []metrics.Series, now time.Time) *metricsv1.MetricsData {
	const cumulative = metricsv1.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE
	known := make(map[string]begun, len(all))
	var ms []*metricsv1.Metric
	at := map[[3]string]int{} // two plugins may declare one name in two ways
	for _, m := range all {
		id := fmt.Sprintf("%q %q %q", m.Name, m.Kind, m.Labels)
		b, ok := s.known[id]
		if !ok || m.Value < b.value && m.Kind == metrics.Counter || m.Count < b.count {
			b.at = s.next // it is new, or its fiber went and came back
		}
		b.value, b.count = m.Value, m.Count
		known[id] = b

		desc := [3]string{m.Name, string(m.Kind), m.Help}
		i, ok := at[desc]
		if !ok {
			i = len(ms)
			at[desc] = i
			out := &metricsv1.Metric{Name: m.Name, Description: text(m.Help)} // the name ends in the unit
			switch m.Kind {
			case metrics.Counter:
				out.Data = &metricsv1.Metric_Sum{Sum: &metricsv1.Sum{AggregationTemporality: cumulative, IsMonotonic: true}}
			case metrics.Gauge:
				out.Data = &metricsv1.Metric_Gauge{Gauge: &metricsv1.Gauge{}}
			case metrics.Histogram:
				out.Data = &metricsv1.Metric_Histogram{Histogram: &metricsv1.Histogram{AggregationTemporality: cumulative}}
			}
			ms = append(ms, out)
		}
		attrs := make([]*commonv1.KeyValue, len(m.Labels))
		for i, l := range m.Labels {
			attrs[i] = pair(l.Key, l.Value)
		}
		start, end := uint64(b.at.UnixNano()), uint64(now.UnixNano())
		point := &metricsv1.NumberDataPoint{Attributes: attrs, StartTimeUnixNano: start, TimeUnixNano: end, Value: &metricsv1.NumberDataPoint_AsDouble{AsDouble: m.Value}}
		switch data := ms[i].Data.(type) {
		case *metricsv1.Metric_Sum:
			data.Sum.DataPoints = append(data.Sum.DataPoints, point)
		case *metricsv1.Metric_Gauge:
			point.StartTimeUnixNano = 0
			data.Gauge.DataPoints = append(data.Gauge.DataPoints, point)
		case *metricsv1.Metric_Histogram:
			data.Histogram.DataPoints = append(data.Histogram.DataPoints, &metricsv1.HistogramDataPoint{Attributes: attrs, StartTimeUnixNano: start, TimeUnixNano: end,
				Count: m.Count, Sum: &m.Value, ExplicitBounds: m.Bounds, BucketCounts: m.Buckets})
		}
	}
	s.next, s.known = now, known
	res := &resourcev1.Resource{}
	for _, a := range from(instance).Attributes() {
		res.Attributes = append(res.Attributes, pair(string(a.Key), a.Value.AsString()))
	}
	return &metricsv1.MetricsData{ResourceMetrics: []*metricsv1.ResourceMetrics{{Resource: res,
		ScopeMetrics: []*metricsv1.ScopeMetrics{{Scope: &commonv1.InstrumentationScope{Name: ID}, Metrics: ms}}}}}
}

func pair(k, v string) *commonv1.KeyValue {
	return &commonv1.KeyValue{Key: k, Value: &commonv1.AnyValue{Value: &commonv1.AnyValue_StringValue{StringValue: text(v)}}}
}

// labels are the attributes that name whose work a span or a record is.
func labels(plugin, tenant string) (out []attribute.KeyValue) {
	if plugin != "" {
		out = append(out, attribute.String(metrics.LabelPlugin, text(plugin)))
	}
	if tenant != "" {
		out = append(out, attribute.String(metrics.LabelTenant, text(tenant)))
	}
	return out
}

func spansOf(instance string, all []tracer.SpanData) []trace.ReadOnlySpan {
	res := from(instance)
	stubs := make(tracetest.SpanStubs, len(all))
	for i, s := range all {
		context := func(id [8]byte) oteltrace.SpanContext {
			return oteltrace.NewSpanContext(oteltrace.SpanContextConfig{TraceID: s.Trace, SpanID: id, TraceFlags: oteltrace.FlagsSampled})
		}
		stubs[i] = tracetest.SpanStub{Name: text(s.Name), SpanContext: context(s.Span), SpanKind: oteltrace.SpanKindInternal, StartTime: s.Start, EndTime: s.End,
			Attributes: labels(s.Plugin, s.Tenant), Resource: res, InstrumentationScope: instrumentation.Scope{Name: ID}}
		if s.Parent != [8]byte{} {
			stubs[i].Parent = context(s.Parent)
		}
		for _, a := range s.Attrs {
			if a.Key != metrics.LabelPlugin && a.Key != metrics.LabelTenant { // the provider writes these two
				stubs[i].Attributes = append(stubs[i].Attributes, attribute.String(text(a.Key), text(a.Value)))
			}
		}
		if s.Error != "" {
			stubs[i].Status = trace.Status{Code: codes.Error, Description: text(s.Error)}
		}
	}
	return stubs.Snapshots()
}

// taken is the processor of a provider of loggers that keeps what it gets, since the SDK makes
// a record for an exporter in no other way. The provider adds the attributes of the variable
// OTEL_RESOURCE_ATTRIBUTES to the resource, which no option of it prevents.
type taken []sdklog.Record

func (*taken) Enabled(context.Context, sdklog.EnabledParameters) bool { return true }
func (t *taken) OnEmit(_ context.Context, r *sdklog.Record) error {
	*t = append(*t, r.Clone())
	return nil
}
func (*taken) Shutdown(context.Context) error   { return nil }
func (*taken) ForceFlush(context.Context) error { return nil }

func recordsOf(instance string, all []logs.Record) []sdklog.Record {
	out := make(taken, 0, len(all))
	log := sdklog.NewLoggerProvider(sdklog.WithResource(from(instance)), sdklog.WithProcessor(&out),
		sdklog.WithAttributeCountLimit(-1), sdklog.WithAttributeValueLengthLimit(-1)).Logger(ID) // the environment sets neither
	for _, r := range all {
		var o otellog.Record
		o.SetTimestamp(r.Time)
		o.SetSeverity(otellog.Severity(min(max(int(r.Level)+int(otellog.SeverityInfo), 1), 24)))
		o.SetSeverityText(r.Level.String())
		o.SetBody(attribute.StringValue(text(r.Message)))
		// The first attribute of a name counts. The logger of a plugin writes plugin before what
		// the plugin adds, so no line can name another one, nor a tenant.
		seen := map[string]bool{metrics.LabelTenant: true}
		if r.Tenant != "" {
			o.AddAttributes(attribute.String(metrics.LabelTenant, text(r.Tenant)))
		}
		for _, a := range r.Attrs {
			if k := text(a.Key); !seen[k] {
				seen[k] = true
				o.AddAttributes(attribute.String(k, text(a.Value)))
			}
		}
		log.Emit(context.Background(), o)
	}
	return out
}
