// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	logsv1 "go.opentelemetry.io/proto/otlp/logs/v1"
	metricsv1 "go.opentelemetry.io/proto/otlp/metrics/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotemetrics "github.com/mutex-solutions/aiops-platform/sdk/remote/def/metrics/v0"
	remotetracer "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tracer/v0"
)

// What an instance sends as telemetry (the addition of 2026-12-23 under ADR-041 decision
// 35; ADR-064 decision 39): the metrics and the spans that it exports as callbacks, and its
// log lines, each as OTLP. It is the text of third-party code. The proxy takes what is in
// the bounds of the row, drops and counts the rest, and answers OK either way, so telemetry
// never fails the work that it is about.

// droppedTotal is the series of the proxy row that counts what it dropped. An instance has
// no metric of that name.
const droppedTotal = "aiops_remote_dropped_total"

// The reasons of a drop, the values of the one label of droppedTotal.
const (
	overRate    = "rate"    // the exports a second
	overRecords = "records" // the records of one export
	overSeries  = "series"  // the series of the activation
	overKeys    = "keys"    // the attributes of a record
	overValue   = "value"   // the bytes of a value or a text
	badName     = "name"    // the rule of the name of a metric
	badForm     = "form"    // anything that the proxy does not read
)

const (
	// textValues is how many times the bytes of an attribute value a longer text has: the
	// body of a log record, the message of a span and the help of a metric.
	textValues = 32
	// maxBuckets bounds the buckets of a histogram, which each of its series holds.
	maxBuckets = 256
)

// boundsOf is the bounds of the row: those of the process, and in their place each one that
// the operator set in the intercept of metrics of the row (metrics.Bounds).
func (r *row) boundsOf(c *kernel.Context) (metrics.Bounds, error) {
	l := r.o.Limits
	b := metrics.Bounds{Series: l.Series, AttributeKeys: l.AttributeKeys, ValueBytes: l.ValueBytes, ExportsPerSecond: l.ExportsPerSecond, RecordsPerExport: l.RecordsPerExport}
	for _, o := range kernel.Intercepts[metrics.Bounds](c, metrics.Key) {
		b = metrics.Bounds{Series: cmp.Or(o.Series, b.Series), AttributeKeys: cmp.Or(o.AttributeKeys, b.AttributeKeys), ValueBytes: cmp.Or(o.ValueBytes, b.ValueBytes),
			ExportsPerSecond: cmp.Or(o.ExportsPerSecond, b.ExportsPerSecond), RecordsPerExport: cmp.Or(o.RecordsPerExport, b.RecordsPerExport)}
	}
	if min(b.Series, b.AttributeKeys, b.ValueBytes, b.ExportsPerSecond, b.RecordsPerExport) <= 0 {
		return b, fmt.Errorf("%s: the bounds of its telemetry are %+v, and each is positive (limits.yaml, or the intercept of metrics of the row)", r.m.ID, b)
	}
	return b, nil
}

// bucket is a token bucket, full at first, that holds twice its rate a second.
type bucket struct {
	mu   sync.Mutex
	left float64
	at   time.Time
}

func (b *bucket) take(perSecond int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now, full := time.Now(), 2*float64(perSecond)
	if b.left += now.Sub(b.at).Seconds() * float64(perSecond); b.at.IsZero() || b.left > full {
		b.left = full
	}
	b.at = now
	if b.left < 1 {
		return false
	}
	b.left--
	return true
}

// drops counts the records of one export that were dropped, by their reason.
type drops map[string]int

// count adds d to the series of the row, and returns how many records it holds.
func (r *row) count(d drops) (n uint64) {
	for reason, k := range d {
		if k > 0 {
			r.dropped.Record(context.Background(), float64(k), reason)
			n += uint64(k)
		}
	}
	return n
}

// take is how many of the next n records of an export are read, of which left are.
func (d drops) take(n int, left *int) int {
	read := min(n, *left)
	*left -= read
	d[overRecords] += n - read
	return read
}

// telemetry is what one activation of the instance sent. Its series are effects of a child
// of the proxy, which goes with the activation, and a span outlives it.
type telemetry struct {
	r      *row
	fibers []*kernel.Fiber

	mu      sync.Mutex
	at      *kernel.Context // the child that registers with sink, nil while metrics has no ACTIVE provider
	sink    metrics.Metrics
	metrics map[string]*metric // by name
	series  map[string]bool    // by name and values
	tracer  tracer.Tracer      // nil while tracer has no ACTIVE provider
}

// metric is one metric of the activation, with its instrument or none.
type metric struct {
	d  metrics.Desc
	in metrics.Instrument
}

// collect starts the telemetry of an activation. The fibers of the keys that uses lists
// follow their providers, whose series start from nothing again.
func (r *row) collect(ctx context.Context) *telemetry {
	t := &telemetry{r: r, metrics: map[string]*metric{}, series: map[string]bool{}}
	if r.uses(metrics.Key) {
		t.fibers = append(t.fibers, r.when(ctx, metrics.Key, func(w *kernel.Context) error {
			w.Defer("metrics of the instance", func(context.Context) error {
				t.mu.Lock()
				defer t.mu.Unlock()
				t.at, t.sink = nil, nil
				for _, m := range t.metrics {
					m.in = nil
				}
				return nil
			})
			t.mu.Lock()
			defer t.mu.Unlock()
			t.at, t.sink = w, metrics.Key.Of(w)
			return nil
		}))
	}
	if r.uses(tracer.Key) {
		t.fibers = append(t.fibers, r.when(ctx, tracer.Key, func(w *kernel.Context) error {
			w.Defer("spans of the instance", func(context.Context) error {
				t.mu.Lock()
				defer t.mu.Unlock()
				t.tracer = nil
				return nil
			})
			t.mu.Lock()
			defer t.mu.Unlock()
			t.tracer = tracer.Key.Of(w)
			return nil
		}))
	}
	return t
}

func (r *row) uses(k kernel.AnyKey) bool {
	return slices.ContainsFunc(r.m.Uses, func(u plugin.Use) bool { return u.Key == k.Name() })
}

// end lets the series of the activation go. t is nil where no Activate was sent.
func (t *telemetry) end() {
	if t == nil {
		return
	}
	for _, f := range t.fibers {
		if f != nil {
			f.Dispose(context.Background())
		}
	}
}

// server is the wire form of the callbacks of the definition metrics or tracer, or nil
// while the key has no ACTIVE provider.
func (t *telemetry) server(definition string) remote.CallbackServer {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case definition == metrics.Key.Name() && t.sink != nil:
		return exports{t.r, remotemetrics.Callbacks(metricsServer{t})}
	case definition == tracer.Key.Name() && t.tracer != nil:
		return exports{t.r, remotetracer.Callbacks(tracerServer{t})}
	}
	return nil
}

// exports answers the callback Export of metrics or of tracer, whose rate it reads before
// anything is decoded: an export over it counts as one record.
type exports struct {
	r *row
	remote.CallbackServer
}

func (e exports) ServeCallback(ctx context.Context, method string, payload, handle []byte) ([]byte, error) {
	if method == "Export" && !e.r.rate.take(e.r.bounds.ExportsPerSecond) {
		// The replies of the two definitions have one form.
		return proto.Marshal(&remotemetrics.ExportReply{Dropped: e.r.count(drops{overRate: 1})})
	}
	return e.CallbackServer.ServeCallback(ctx, method, payload, handle)
}

type metricsServer struct{ t *telemetry }

func (s metricsServer) Export(ctx context.Context, in *remotemetrics.ExportRequest) (*remotemetrics.ExportReply, error) {
	return &remotemetrics.ExportReply{Dropped: s.t.r.count(s.t.readMetrics(ctx, in.Data))}, nil
}

type tracerServer struct{ t *telemetry }

func (s tracerServer) Export(ctx context.Context, in *remotetracer.ExportRequest) (*remotetracer.ExportReply, error) {
	return &remotetracer.ExportReply{Dropped: s.t.r.count(s.t.readSpans(ctx, in.Data))}, nil
}

// attributes is what the proxy reads of kvs, and the reason of a drop or "". The labels of
// the provider are removed first, so an instance cannot speak for another plugin or tenant.
func (r *row) attributes(kvs []*commonv1.KeyValue) (out []tracer.Attr, reason string) {
	for _, kv := range kvs {
		if kv.GetKey() == metrics.LabelPlugin || kv.GetKey() == metrics.LabelTenant {
			continue
		}
		v, ok := kv.GetValue().GetValue().(*commonv1.AnyValue_StringValue)
		switch {
		case !ok || kv.Key == "":
			return nil, badForm
		case len(out) == r.bounds.AttributeKeys || len(kv.Key) > r.bounds.ValueBytes:
			return nil, overKeys
		case len(v.StringValue) > r.bounds.ValueBytes:
			return nil, overValue
		}
		out = append(out, tracer.Attr{Key: kv.Key, Value: v.StringValue})
	}
	return out, ""
}

// readMetrics records the points of one MetricsData.
func (t *telemetry) readMetrics(ctx context.Context, data []byte) drops {
	var in metricsv1.MetricsData
	if proto.Unmarshal(data, &in) != nil {
		return drops{badForm: 1}
	}
	d, left := drops{}, t.r.bounds.RecordsPerExport
	for _, rm := range in.ResourceMetrics {
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				t.readMetric(ctx, m, d, &left)
			}
		}
	}
	return d
}

// point is one observation: of a counter what it adds, of a gauge its value and of a
// histogram the one value that it holds.
type point struct {
	attrs  []*commonv1.KeyValue
	bounds []float64
	v      float64
	ok     bool
}

func numbers(ps []*metricsv1.NumberDataPoint) func(int) point {
	return func(i int) point {
		switch v := ps[i].GetValue().(type) {
		case *metricsv1.NumberDataPoint_AsDouble:
			return point{attrs: ps[i].Attributes, v: v.AsDouble, ok: true}
		case *metricsv1.NumberDataPoint_AsInt:
			return point{attrs: ps[i].Attributes, v: float64(v.AsInt), ok: true}
		}
		return point{}
	}
}

func (t *telemetry) readMetric(ctx context.Context, m *metricsv1.Metric, d drops, left *int) {
	const delta = metricsv1.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA
	desc := metrics.Desc{Name: m.GetName(), Help: m.GetDescription()}
	n, ok, at := 1, false, (func(int) point)(nil) // a metric with no data that is known counts as one
	switch x := m.GetData().(type) {
	case *metricsv1.Metric_Sum:
		ps := x.Sum.GetDataPoints()
		desc.Kind, n, at = metrics.Counter, len(ps), numbers(ps)
		ok = x.Sum.GetIsMonotonic() && x.Sum.GetAggregationTemporality() == delta
	case *metricsv1.Metric_Gauge:
		ps := x.Gauge.GetDataPoints()
		desc.Kind, n, at, ok = metrics.Gauge, len(ps), numbers(ps), true
	case *metricsv1.Metric_Histogram:
		ps := x.Histogram.GetDataPoints()
		desc.Kind, n, ok = metrics.Histogram, len(ps), x.Histogram.GetAggregationTemporality() == delta
		at = func(i int) point {
			return point{ps[i].GetAttributes(), ps[i].GetExplicitBounds(), ps[i].GetSum(), ps[i].GetCount() == 1 && ps[i].Sum != nil}
		}
	case *metricsv1.Metric_ExponentialHistogram:
		n = len(x.ExponentialHistogram.GetDataPoints())
	case *metricsv1.Metric_Summary:
		n = len(x.Summary.GetDataPoints())
	}
	n = d.take(n, left)
	switch {
	case !ok:
		d[badForm] += n
		return
	case desc.Name == droppedTotal || metrics.Desc{Name: desc.Name, Kind: desc.Kind}.Check() != nil:
		d[badName] += n
		return
	case len(desc.Help) > textValues*t.r.bounds.ValueBytes:
		d[overValue] += n
		return
	}
	for i := range n {
		if reason := t.observe(ctx, desc, at(i)); reason != "" {
			d[reason]++
		}
	}
}

// observe records p in its series, and returns the reason of a drop or "". An observation
// for a provider that leaves as it comes is no drop, as with a handle of metrics.
func (t *telemetry) observe(ctx context.Context, d metrics.Desc, p point) (reason string) {
	if !p.ok || len(p.bounds) > maxBuckets {
		return badForm
	}
	attrs, reason := t.r.attributes(p.attrs)
	if reason != "" {
		return reason
	}
	// The attributes of OTLP have no order, and the keys of a Desc have one.
	slices.SortFunc(attrs, func(a, b tracer.Attr) int { return strings.Compare(a.Key, b.Key) })
	values := make([]string, len(attrs))
	for i, a := range attrs {
		d.Keys, values[i] = append(d.Keys, a.Key), a.Value
	}
	d.Bounds = p.bounds
	if d.Check() != nil || d.Admits(p.v, values) != nil {
		return badForm
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	m := t.metrics[d.Name]
	if m != nil && !m.d.Equal(d) {
		return badForm
	}
	if id := strings.Join(append([]string{d.Name}, values...), "\xff"); !t.series[id] { // a byte that no text holds
		if len(t.series) >= t.r.bounds.Series {
			return overSeries
		}
		t.series[id] = true
	}
	if m == nil {
		m = &metric{d: d}
		t.metrics[d.Name] = m
	}
	if m.in == nil && t.sink != nil {
		in, err := t.sink.Register(t.at, d)
		switch {
		case err == nil:
			m.in = in
		case !errors.Is(err, kernel.ErrInactive) && !errors.Is(err, kernel.ErrInactiveEffect): // no provider that leaves
			return badForm
		}
	}
	if m.in != nil {
		m.in.Record(ctx, p.v, values...)
	}
	return ""
}

// readSpans records the finished spans of one TracesData.
func (t *telemetry) readSpans(ctx context.Context, data []byte) drops {
	var in tracev1.TracesData
	if proto.Unmarshal(data, &in) != nil {
		return drops{badForm: 1}
	}
	d, left := drops{}, t.r.bounds.RecordsPerExport
	for _, rs := range in.ResourceSpans {
		for _, ss := range rs.ScopeSpans {
			for _, s := range ss.Spans[:d.take(len(ss.Spans), &left)] {
				if reason := t.span(ctx, s); reason != "" {
					d[reason]++
				}
			}
		}
	}
	return d
}

func (t *telemetry) span(ctx context.Context, s *tracev1.Span) (reason string) {
	attrs, reason := t.r.attributes(s.GetAttributes())
	out := tracer.SpanData{Name: s.GetName(), Attrs: attrs}
	if st := s.GetStatus(); st.GetCode() == tracev1.Status_STATUS_CODE_ERROR {
		out.Error = cmp.Or(st.Message, "error") // the definition knows a failure by its text
	}
	start, end := s.GetStartTimeUnixNano(), s.GetEndTimeUnixNano()
	switch {
	case reason != "":
		return reason
	case len(out.Name) > t.r.bounds.ValueBytes || len(out.Error) > textValues*t.r.bounds.ValueBytes:
		return overValue
	case len(s.TraceId) != len(out.Trace) || len(s.SpanId) != len(out.Span) || len(s.ParentSpanId) != 0 && len(s.ParentSpanId) != len(out.Parent),
		start == 0 || start > end || end > math.MaxInt64:
		return badForm
	}
	copy(out.Trace[:], s.TraceId)
	copy(out.Span[:], s.SpanId)
	copy(out.Parent[:], s.ParentSpanId)
	out.Start, out.End = time.Unix(0, int64(start)), time.Unix(0, int64(end))
	if out.Check() != nil {
		return badForm
	}
	t.mu.Lock()
	sink := t.tracer
	t.mu.Unlock()
	if sink != nil {
		_ = sink.Record(ctx, out) // a provider that leaves holds it no more than none does
	}
	return ""
}

// logs writes the log records of one LogsData as lines of the row. It runs on the reader
// of the session. A text of the instance is data and never a format.
func (r *row) logs(ctx context.Context, data []byte) {
	if !r.rate.take(r.bounds.ExportsPerSecond) {
		r.count(drops{overRate: 1})
		return
	}
	var in logsv1.LogsData
	if proto.Unmarshal(data, &in) != nil {
		r.count(drops{badForm: 1})
		return
	}
	d, left := drops{}, r.bounds.RecordsPerExport
	for _, rl := range in.ResourceLogs {
		for _, sl := range rl.ScopeLogs {
			for _, l := range sl.LogRecords[:d.take(len(sl.LogRecords), &left)] {
				if reason := r.line(ctx, l); reason != "" {
					d[reason]++
				}
			}
		}
	}
	r.count(d)
}

func (r *row) line(ctx context.Context, l *logsv1.LogRecord) (reason string) {
	body, ok := l.GetBody().GetValue().(*commonv1.AnyValue_StringValue)
	attrs, reason := r.attributes(l.GetAttributes())
	switch {
	case !ok:
		return badForm
	case reason != "":
		return reason
	case len(body.StringValue) > textValues*r.bounds.ValueBytes:
		return overValue
	}
	level := slog.LevelInfo // also of a record that names no severity
	switch n := l.SeverityNumber; {
	case n >= logsv1.SeverityNumber_SEVERITY_NUMBER_ERROR:
		level = slog.LevelError
	case n >= logsv1.SeverityNumber_SEVERITY_NUMBER_WARN:
		level = slog.LevelWarn
	case n > 0 && n < logsv1.SeverityNumber_SEVERITY_NUMBER_INFO:
		level = slog.LevelDebug
	}
	out := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		out[i] = slog.String(a.Key, a.Value)
	}
	r.log.LogAttrs(ctx, level, body.StringValue, out...)
	return ""
}
