// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	logsv1 "go.opentelemetry.io/proto/otlp/logs/v1"
	metricsv1 "go.opentelemetry.io/proto/otlp/metrics/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	aiopsremote "github.com/mutex-solutions/aiops-platform/plugins/remote"
	blobfake "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/fake"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	tracerfake "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	remoteblob "github.com/mutex-solutions/aiops-platform/sdk/remote/def/blob/v0"
	remotekv "github.com/mutex-solutions/aiops-platform/sdk/remote/def/kv/v0"
	remotemetrics "github.com/mutex-solutions/aiops-platform/sdk/remote/def/metrics/v0"
	remotesecrets "github.com/mutex-solutions/aiops-platform/sdk/remote/def/secrets/v0"
	remotetracer "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tracer/v0"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// using is the value of the factory of plugins/remote on the manifest of acme/echo with
// uses, each entry a key and need or want.
func (w *world) using(uses ...string) kernel.Plugin {
	w.t.Helper()
	list := "uses:\n"
	for _, u := range uses {
		key, as, _ := strings.Cut(u, " ")
		list += fmt.Sprintf("  - {key: %s, major: 0, as: %s}\n", key, as)
	}
	v, err := aiopsremote.Factory(w.timings, nil)([]byte(strings.Replace(kept, "uses: []\n", list, 1)), w.limits(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return v
}

// call sends the callback method of definition with in, decodes its answer into out and
// returns its status, or nil where the session ended.
func (p *peer) call(definition, method string, in, out proto.Message) *remotev0.Status {
	b, err := proto.Marshal(in)
	if err != nil {
		return nil
	}
	n, err := p.send(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Callback{Callback: &remotev0.Callback{Activation: p.open.Activation,
		Definition: definition, Method: method, Payload: b, TimeoutMs: 5000}}})
	if err != nil {
		return nil
	}
	f := p.await(func(f *remotev0.KernelFrame) bool { return f.GetResult() != nil && f.Re == n })
	if f == nil || out != nil && proto.Unmarshal(f.GetResult().GetPayload(), out) != nil {
		return nil
	}
	return cmp.Or(f.GetResult().GetStatus(), &remotev0.Status{})
}

func encode(in proto.Message) []byte {
	b, err := proto.Marshal(in)
	if err != nil {
		panic(err)
	}
	return b
}

// metrics, spans and logs send one export and say how many records it dropped: the answer
// of the callback, and nothing for logs, which have none.
func (p *peer) metrics(t testing.TB, data []byte) int {
	return p.export(t, remotemetrics.Definition, data)
}
func (p *peer) spans(t testing.TB, data []byte) int {
	return p.export(t, remotetracer.Definition, data)
}

func (p *peer) export(t testing.TB, definition string, data []byte) int {
	out := &remotemetrics.ExportReply{} // the messages of the two definitions have one form
	if st := p.call(definition, "Export", &remotemetrics.ExportRequest{Data: data}, out); st == nil || st.Code != 0 {
		t.Errorf("an export of %s is answered %v, want OK", definition, st)
	}
	return int(out.Dropped)
}

func (p *peer) logs(t testing.TB, data []byte) int {
	if _, err := p.send(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Logs{Logs: &remotev0.Logs{Activation: p.open.Activation, Data: data}}}); err != nil {
		t.Errorf("a Logs is not sent: %v", err)
	}
	return -1
}

// The OTLP of the cases. attrs takes keys and values in turn.
func attrs(kvs ...string) (out []*commonv1.KeyValue) {
	for i := 0; i < len(kvs); i += 2 {
		out = append(out, &commonv1.KeyValue{Key: kvs[i], Value: text(kvs[i+1])})
	}
	return out
}

func text(s string) *commonv1.AnyValue {
	return &commonv1.AnyValue{Value: &commonv1.AnyValue_StringValue{StringValue: s}}
}

func number(v float64, kvs ...string) *metricsv1.NumberDataPoint {
	return &metricsv1.NumberDataPoint{Attributes: attrs(kvs...), Value: &metricsv1.NumberDataPoint_AsDouble{AsDouble: v}}
}

const delta = metricsv1.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA

func counter(name string, ps ...*metricsv1.NumberDataPoint) *metricsv1.Metric {
	return &metricsv1.Metric{Name: name, Data: &metricsv1.Metric_Sum{Sum: &metricsv1.Sum{IsMonotonic: true, AggregationTemporality: delta, DataPoints: ps}}}
}

func histogram(name string, count uint64, v float64, bounds ...float64) *metricsv1.Metric {
	return &metricsv1.Metric{Name: name, Data: &metricsv1.Metric_Histogram{Histogram: &metricsv1.Histogram{AggregationTemporality: delta,
		DataPoints: []*metricsv1.HistogramDataPoint{{Count: count, Sum: &v, ExplicitBounds: bounds}}}}}
}

// ascending is n bounds of buckets.
func ascending(n int) (out []float64) {
	for i := range n {
		out = append(out, float64(i))
	}
	return out
}

func metricsData(ms ...*metricsv1.Metric) []byte {
	return encode(&metricsv1.MetricsData{ResourceMetrics: []*metricsv1.ResourceMetrics{{ScopeMetrics: []*metricsv1.ScopeMetrics{{Metrics: ms}}}}})
}

func span(n int, name string, kvs ...string) *tracev1.Span {
	id := binary.BigEndian.AppendUint64(nil, uint64(n))
	return &tracev1.Span{TraceId: append(slices.Clone(id), id...), SpanId: id, Name: name, StartTimeUnixNano: 1000, EndTimeUnixNano: 3000, Attributes: attrs(kvs...)}
}

func spansData(ss ...*tracev1.Span) []byte {
	return encode(&tracev1.TracesData{ResourceSpans: []*tracev1.ResourceSpans{{ScopeSpans: []*tracev1.ScopeSpans{{Spans: ss}}}}})
}

func line(n logsv1.SeverityNumber, body string, kvs ...string) *logsv1.LogRecord {
	return &logsv1.LogRecord{SeverityNumber: n, Body: text(body), Attributes: attrs(kvs...)}
}

func logsData(ls ...*logsv1.LogRecord) []byte {
	return encode(&logsv1.LogsData{ResourceLogs: []*logsv1.ResourceLogs{{ScopeLogs: []*logsv1.ScopeLogs{{LogRecords: ls}}}}})
}

// telemetry is a world with the fakes of metrics and of tracer, where acme/echo wants both.
type telemetry struct {
	*world
	metrics *metricsfake.Fake
	tracer  *tracerfake.Fake
}

func newTelemetry(t testing.TB) telemetry {
	w := telemetry{world: newWorld(t)}
	var mp, tp kernel.Plugin
	w.metrics, mp = metricsfake.New()
	w.tracer, tp = tracerfake.New()
	kerneltest.Mount(w.root, mp, tp)
	return w
}

// counting waits until the row counts what it drops: its series binds to metrics beside its
// activation, and a drop before that is in the answer alone.
func (w telemetry) counting() {
	w.t.Helper()
	until(w.t, "the row has no series of its drops", func() bool { return slices.Contains(w.metrics.Inventory(), "aiops_remote_dropped_total") })
}

// run mounts the proxy, with the intercept bounds of metrics, and plays the activation of
// its instance, which holds the session after it.
func (w telemetry) run(bounds metrics.Bounds, play func(p *peer)) *kernel.Fiber {
	w.t.Helper()
	played := make(chan struct{})
	w.serve(&instance{play: func(_ int, p *peer) error {
		p.activate(nil)
		w.counting()
		play(p)
		close(played)
		return p.hold()
	}}, &w.instance, "a1")
	f := w.root.Context().Intercept(metrics.Key, bounds).Plugin(w.using("metrics want", "tracer want"), nil)
	select {
	case <-played:
	case <-time.After(20 * time.Second):
		w.t.Fatalf("the instance did not play its exports: %s", w.snapshot(f).Error)
	}
	w.want(f, kernel.Active)
	return f
}

// value is the value of the one series of name whose labels hold kvs, or -1.
func (w telemetry) value(name string, kvs ...string) float64 {
	for _, s := range w.metrics.Series() {
		ok := s.Name == name
		for i := 0; i < len(kvs); i += 2 {
			ok = ok && slices.Contains(s.Labels, metrics.Attr{Key: kvs[i], Value: kvs[i+1]})
		}
		if ok {
			return s.Value
		}
	}
	return -1
}

// Each callback of the release runs under the tenant default, which no frame of the
// instance names, in the view that the proxy row has of the key, and each write is its own
// commit (ADR-064 decision 39; ADR-041 decision 13 and its addition of 2026-12-23). A key
// that uses lists as want is served as one that it needs, and answered inactive while no
// provider is ACTIVE.
func TestCallbackRunsUnderDefault(t *testing.T) {
	for _, as := range []string{"need", "want"} {
		t.Run(as, func(t *testing.T) {
			w := newWorld(t)
			kvs, kp := kvfake.New()
			_, bp := blobfake.New()
			_, sp := secretsfake.New()
			kerneltest.Mount(w.root, kp, bp, sp)
			done := make(chan error, 1)
			w.serve(&instance{play: func(_ int, p *peer) error {
				p.activate(nil)
				done <- func() error {
					if st := p.call(remotekv.Definition, "Set", &remotekv.SetRequest{Key: "k", Value: []byte("v")}, nil); st == nil || st.Code != 0 {
						return fmt.Errorf("kv Set: %v", st)
					}
					var got remotekv.GetReply
					if st := p.call(remotekv.Definition, "Get", &remotekv.GetRequest{Key: "k"}, &got); st == nil || st.Code != 0 || string(got.Value) != "v" {
						return fmt.Errorf("kv Get: %v, %v", st, &got)
					}
					if st := p.call(remoteblob.Definition, "Put", &remoteblob.PutRequest{Key: "b", Value: []byte("v")}, nil); st == nil || st.Code != 0 {
						return fmt.Errorf("blob Put: %v", st)
					}
					var none remotesecrets.GetReply
					if st := p.call(remotesecrets.Definition, "Get", &remotesecrets.GetRequest{Name: "s"}, &none); st == nil || st.Code != 0 || none.Found {
						return fmt.Errorf("secrets Get: %v, %v", st, &none)
					}
					return nil
				}()
				return p.hold()
			}}, &w.instance, "a1")
			f := w.root.Plugin(w.using("kv "+as, "blob "+as, "secrets need"), nil)
			w.want(f, kernel.Active)
			if err := next(t, done); err != nil {
				t.Fatal(err)
			}
			if kvs.Rows("default") != 1 || kvs.Rows("") != 0 {
				t.Errorf("kv holds %d entries of default and %d of no tenant, want 1 and 0", kvs.Rows("default"), kvs.Rows(""))
			}
			// Another plugin of the same tenant has a view of its own.
			kerneltest.Mount(w.root, kernel.Define(kernel.Plugin{ID: "test/other", Inject: []kernel.Dep{kernel.Need(kv.Key)}, Apply: func(c *kernel.Context, _ any) error {
				if _, found, err := kv.Key.Of(c).Get(tenantsfake.As(c.Std(), "default"), "k"); found || err != nil {
					t.Errorf("another plugin reads the entry of acme/echo: %v, %v", found, err)
				}
				return nil
			}}))
		})
	}
	t.Run("no provider", func(t *testing.T) {
		w := newWorld(t)
		got := make(chan string, 1)
		w.serve(&instance{play: func(_ int, p *peer) error {
			p.activate(nil)
			got <- reason(p.call(remotekv.Definition, "Get", &remotekv.GetRequest{Key: "k"}, nil))
			return p.hold()
		}}, &w.instance, "a1")
		w.want(w.root.Plugin(w.using("kv want"), nil), kernel.Active)
		if g := next(t, got); g != "9/inactive" {
			t.Errorf("a callback of kv with no provider is answered %s, want inactive", g)
		}
	})
}

// What passes a bound is dropped and counted under its reason, in the answer and in the
// series of the proxy row, the rest of the export is taken, and the session and the row
// stay (ADR-041 decision 35, its addition of 2026-12-23; ADR-064 decision 39).
func TestTelemetryBounds(t *testing.T) {
	const m = "aiops_echo_calls_total"
	long, wide := strings.Repeat("v", 129), strings.Repeat("v", 32*128+1)
	nine := []string{}
	for i := range 9 {
		nine = append(nine, fmt.Sprintf("k%d", i), "v")
	}
	failed := span(3, "work")
	failed.Status = &tracev1.Status{Code: tracev1.Status_STATUS_CODE_ERROR, Message: wide}
	open := span(3, "work")
	open.EndTimeUnixNano = 0
	flag := attrs("k", "v")
	flag[0].Value = &commonv1.AnyValue{Value: &commonv1.AnyValue_BoolValue{BoolValue: true}}
	total := counter(m, number(1), number(1))
	total.GetSum().AggregationTemporality = metricsv1.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE
	helped := counter(m, number(1))
	helped.Description = wide
	first := func(dropped ...*metricsv1.Metric) []byte {
		return metricsData(append([]*metricsv1.Metric{counter("aiops_echo_kept_total", number(1))}, dropped...)...)
	}
	for _, c := range []struct {
		reason              string
		bounds              metrics.Bounds
		metrics, spans, log []byte // each keeps one record
		dropped             [3]int // by the three exports
	}{
		{"records", metrics.Bounds{RecordsPerExport: 1}, first(counter(m, number(1), number(1))), spansData(span(1, "kept"), span(2, "over"), span(3, "over")),
			logsData(line(9, "kept"), line(9, "over")), [3]int{2, 2, 1}},
		{"series", metrics.Bounds{Series: 2}, first(counter(m, number(1, "op", "a"), number(1, "op", "b"), number(1, "op", "a"), number(1, "op", "c"))), nil, nil, [3]int{2, 0, 0}},
		{"keys", metrics.Bounds{}, first(counter(m, number(1, nine...))), spansData(span(1, "kept"), span(2, "over", nine...)),
			logsData(line(9, "kept"), line(9, "over", nine...), line(9, "over", long, "v")), [3]int{1, 1, 2}},
		{"value", metrics.Bounds{}, first(counter(m, number(1, "op", long)), helped), spansData(span(1, "kept"), span(2, long), span(3, "over", "op", long), failed),
			logsData(line(9, "kept"), line(9, "over", "op", long), line(9, wide)), [3]int{2, 3, 2}},
		{"name", metrics.Bounds{}, first(counter("calls_total", number(1)), counter("aiops_echo_calls_ms", number(1)), histogram("aiops_echo_calls_total", 1, 1),
			counter("aiops_remote_dropped_total", number(9, "reason", "rate"))), nil, nil, [3]int{4, 0, 0}},
		{"form", metrics.Bounds{}, first(total, histogram("aiops_echo_time_seconds", 2, 1), histogram("aiops_echo_time_seconds", 1, 1, ascending(257)...), histogram("aiops_echo_time_seconds", 1, 1, 2, 1),
			counter(m, number(-1)), counter(m, &metricsv1.NumberDataPoint{}), counter(m, &metricsv1.NumberDataPoint{Attributes: flag, Value: number(1).Value}), counter(m, number(1, "Op", "a")), &metricsv1.Metric{Name: m},
			&metricsv1.Metric{Name: m, Data: &metricsv1.Metric_Summary{Summary: &metricsv1.Summary{DataPoints: []*metricsv1.SummaryDataPoint{{}, {}}}}},
			counter("aiops_echo_kept_total", number(1, "op", "a"))), // another key than the metric has
			spansData(span(1, "kept"), open, span(2, ""), &tracev1.Span{Name: "no ids", StartTimeUnixNano: 1, EndTimeUnixNano: 2}, &tracev1.Span{Name: "flag", TraceId: open.TraceId, SpanId: open.SpanId, Attributes: flag, StartTimeUnixNano: 1, EndTimeUnixNano: 2}),
			logsData(line(9, "kept"), &logsv1.LogRecord{}, &logsv1.LogRecord{Body: flag[0].Value}, &logsv1.LogRecord{Body: text("over"), Attributes: flag}), [3]int{13, 4, 3}},
		{"form", metrics.Bounds{}, []byte{0xff}, []byte{0xff}, []byte{0xff}, [3]int{1, 1, 1}},
	} {
		t.Run(c.reason, func(t *testing.T) {
			w := newTelemetry(t)
			w.run(c.bounds, func(p *peer) {
				if n := p.metrics(t, c.metrics); n != c.dropped[0] {
					t.Errorf("the export of metrics dropped %d points, want %d", n, c.dropped[0])
				}
				if c.spans != nil {
					if n := p.spans(t, c.spans); n != c.dropped[1] {
						t.Errorf("the export of spans dropped %d, want %d", n, c.dropped[1])
					}
				}
				if c.log != nil {
					p.logs(t, c.log)
				}
			})
			want := float64(c.dropped[0] + c.dropped[1] + c.dropped[2])
			until(t, fmt.Sprintf("the row counts %v of the reason %s, want %v", w.value("aiops_remote_dropped_total"), c.reason, want), func() bool {
				return w.value("aiops_remote_dropped_total", "reason", c.reason) == want
			})
			for _, s := range w.metrics.Series() {
				if s.Name == "aiops_remote_dropped_total" && (len(s.Labels) != 2 || s.Labels[1] != metrics.Attr{Key: "reason", Value: c.reason}) {
					t.Errorf("the series of the drops has the labels %v, want plugin and the reason %s", s.Labels, c.reason)
				}
			}
			if len(c.metrics) == 1 {
				return // nothing of it decodes
			}
			if got := w.value("aiops_echo_kept_total", "tenant", "default"); got != 1 {
				t.Errorf("the point in the bounds has the value %v, want 1", got)
			}
			if spans := w.tracer.Spans(); c.spans != nil && (len(spans) != 1 || spans[0].Name != "kept") {
				t.Errorf("the spans %v were taken, want the one in the bounds", spans)
			}
			if c.log != nil && (!strings.Contains(w.logs.String(), "msg=kept") || strings.Contains(w.logs.String(), "msg=over")) {
				t.Errorf("want the line in the bounds and no other:\n%s", w.logs)
			}
		})
	}
	// One bucket covers the three streams: with one export a second and a burst of two, a
	// third within the second is dropped whole, before anything of it is decoded.
	t.Run("rate", func(t *testing.T) {
		w := newTelemetry(t)
		w.run(metrics.Bounds{ExportsPerSecond: 1}, func(p *peer) {
			p.logs(t, logsData(line(9, "kept")))
			if n := p.metrics(t, metricsData(counter(m, number(1)))); n != 0 {
				t.Errorf("the second export of the burst dropped %d", n)
			}
			for i := 0; i < 100 && w.value("aiops_remote_dropped_total", "reason", "rate") <= 0; i++ {
				if n := p.spans(t, []byte{0xff}); n != 1 {
					t.Errorf("an export over the rate dropped %d, want it to count as one", n)
				}
			}
		})
		until(t, "no export over the rate is counted", func() bool { return w.value("aiops_remote_dropped_total", "reason", "rate") > 0 })
	})
	// Logs has no answer, so the series of the row alone tells of a frame that was dropped.
	t.Run("rate of logs", func(t *testing.T) {
		w := newTelemetry(t)
		w.run(metrics.Bounds{ExportsPerSecond: 1}, func(p *peer) {
			for range 10 {
				p.logs(t, []byte{0xff})
			}
		})
		until(t, "no Logs over the rate is counted", func() bool { return w.value("aiops_remote_dropped_total", "reason", "rate") > 0 })
	})
}

// tracing is a tracer that says whether two calls of Record ever ran at once.
type tracing struct {
	tracer.Tracer
	running, beside atomic.Int32
}

func (s *tracing) Record(context.Context, tracer.SpanData) error {
	if s.running.Add(1) > 1 {
		s.beside.Add(1)
	}
	time.Sleep(200 * time.Millisecond)
	s.running.Add(-1)
	return nil
}

// One export of a row is read at a time, so a burst of them costs the memory of one (ADR-041
// decision 35, its addition of 2026-12-23).
func TestExportsAreReadOneAtATime(t *testing.T) {
	w := telemetry{world: newWorld(t)}
	var mp kernel.Plugin
	w.metrics, mp = metricsfake.New()
	sink := &tracing{}
	kerneltest.Mount(w.root, mp, kernel.Define(kernel.Plugin{ID: "test/tracer", Provides: []kernel.AnyKey{tracer.Key},
		Apply: func(c *kernel.Context, _ any) error { return tracer.Key.Provide(c, sink) }}))
	const exports = 4
	w.run(metrics.Bounds{ExportsPerSecond: exports}, func(p *peer) {
		sent := map[uint64]bool{}
		for range exports {
			n, err := p.send(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Callback{Callback: &remotev0.Callback{Activation: p.open.Activation,
				Definition: remotetracer.Definition, Method: "Export", Payload: encode(&remotetracer.ExportRequest{Data: spansData(span(1, "work"))}), TimeoutMs: 10000}}})
			if err != nil {
				t.Error(err)
			}
			sent[n] = true
		}
		for len(sent) > 0 {
			f := p.await(func(f *remotev0.KernelFrame) bool { return f.GetResult() != nil && sent[f.Re] })
			if f == nil || f.GetResult().GetStatus().GetCode() != 0 {
				t.Errorf("an export is answered %v", f)
				return
			}
			delete(sent, f.Re)
		}
	})
	if n := sink.beside.Load(); n != 0 {
		t.Errorf("%d exports were read beside another one", n)
	}
}

// awayStore is a kv whose database does not answer.
type awayStore struct{ kv.KV }

func (awayStore) Get(context.Context, string) ([]byte, bool, error) {
	return nil, false, errors.New("failed to connect to `user=runtime`: db.internal:5432")
}

// The instance is told that a store failed and not why, which the log of the row has.
func TestTheLogHasTheErrorOfACallback(t *testing.T) {
	w := newWorld(t)
	kerneltest.Mount(w.root, kernel.Define(kernel.Plugin{ID: "test/kv", Provides: []kernel.AnyKey{kv.Key},
		Apply: func(c *kernel.Context, _ any) error { return kv.Key.Provide(c, awayStore{}) }}))
	got := make(chan *remotev0.Status, 1)
	w.serve(&instance{play: func(_ int, p *peer) error {
		p.activate(nil)
		got <- p.call(remotekv.Definition, "Get", &remotekv.GetRequest{Key: "k"}, nil)
		return p.hold()
	}}, &w.instance, "a1")
	w.want(w.root.Plugin(w.using("kv need"), nil), kernel.Active)
	if st := next(t, got); st.GetMessage() != "the provider of kv failed" {
		t.Errorf("the instance is told %v", st)
	}
	if log := w.logs.String(); !strings.Contains(log, "db.internal:5432") || !strings.Contains(log, "method=Get") {
		t.Errorf("the log has no error of the store:\n%s", log)
	}
}

// The points, the spans and their fields that are in the bounds reach the providers.
func TestTelemetryReachesItsProviders(t *testing.T) {
	w := newTelemetry(t)
	child := span(2, "work", "op", "read")
	child.ParentSpanId = span(1, "").SpanId
	child.Status = &tracev1.Status{Code: tracev1.Status_STATUS_CODE_ERROR, Message: "it broke"}
	w.run(metrics.Bounds{}, func(p *peer) {
		whole := &metricsv1.NumberDataPoint{Attributes: attrs("b", "2", "a", "1"), Value: &metricsv1.NumberDataPoint_AsInt{AsInt: 3}}
		ms := metricsData(counter("aiops_echo_calls_total", number(2, "a", "1", "b", "2"), whole), histogram("aiops_echo_time_seconds", 1, 3, 1, 5), histogram("aiops_echo_wide_seconds", 1, 3, ascending(256)...),
			&metricsv1.Metric{Name: "aiops_echo_queue_items", Data: &metricsv1.Metric_Gauge{Gauge: &metricsv1.Gauge{DataPoints: []*metricsv1.NumberDataPoint{number(4), number(6)}}}})
		if n := p.metrics(t, ms) + p.spans(t, spansData(child)); n != 0 {
			t.Errorf("%d records in the bounds were dropped", n)
		}
	})
	if c, g := w.value("aiops_echo_calls_total", "a", "1", "b", "2"), w.value("aiops_echo_queue_items"); c != 5 || g != 6 {
		t.Errorf("the counter is %v and the gauge %v, want 5 and 6", c, g)
	}
	i := slices.IndexFunc(w.metrics.Series(), func(s metrics.Series) bool { return s.Name == "aiops_echo_time_seconds" })
	if i < 0 || w.metrics.Series()[i].Value != 3 || !slices.Equal(w.metrics.Series()[i].Buckets, []uint64{0, 1, 0}) {
		t.Errorf("the histogram is not one value of 3 in the second bucket: %+v", w.metrics.Series())
	}
	got := w.tracer.Spans()
	if len(got) != 1 || got[0].Error != "it broke" || got[0].End.Sub(got[0].Start) != 2*time.Microsecond || got[0].Tenant != "default" ||
		!slices.Equal(got[0].Attrs, []tracer.Attr{{Key: "op", Value: "read"}}) || string(got[0].Parent[:]) != string(child.ParentSpanId) {
		t.Errorf("the span is %+v", got)
	}
}

// The operator raises a bound of one row with the intercept of metrics, a field that is
// zero keeps the default, and a negative one is refused (ADR-041 decision 35, its addition
// of 2026-12-23).
func TestInterceptRaisesABound(t *testing.T) {
	points := func(n int) (ps []*metricsv1.NumberDataPoint) {
		for i := range n {
			ps = append(ps, number(1, "op", fmt.Sprint(i)))
		}
		return ps
	}
	for bounds, dropped := range map[metrics.Bounds]int{{}: 10, {Series: 210}: 0, {ValueBytes: 1000}: 10} {
		w := newTelemetry(t)
		w.run(bounds, func(p *peer) {
			if n := p.metrics(t, metricsData(counter("aiops_echo_calls_total", points(210)...))); n != dropped {
				t.Errorf("with %+v on the row 210 series dropped %d, want %d", bounds, n, dropped)
			}
		})
	}
	w := newTelemetry(t)
	w.serve(&instance{}, &w.instance, "a1")
	f := w.root.Context().Intercept(metrics.Key, metrics.Bounds{Series: -1}).Plugin(w.using("metrics want"), nil)
	if said := w.failed(f); !strings.Contains(said, "each is positive") {
		t.Errorf("a negative bound fails the row with %q", said)
	}
}

// An instance cannot speak for another plugin or another tenant: its attributes plugin and
// tenant are removed, before their form is read and before they count, from each record
// (ADR-041 decision 35, its addition of 2026-12-23).
func TestAnInstanceCannotNameItsPlugin(t *testing.T) {
	w := newTelemetry(t)
	mine := []string{"plugin", "acme/other", "tenant", "other", "op", "a"}
	w.run(metrics.Bounds{AttributeKeys: 1}, func(p *peer) {
		pt := number(1, mine...)
		pt.Attributes[0].Value = nil
		if n := p.metrics(t, metricsData(counter("aiops_echo_calls_total", pt))) + p.spans(t, spansData(span(1, "work", mine...))); n != 0 {
			t.Errorf("%d records that name another plugin were dropped, want the attributes alone", n)
		}
		p.logs(t, logsData(line(9, "from the instance", mine...)))
	})
	until(t, "the line of the instance is not in the log", func() bool { return strings.Contains(w.logs.String(), "from the instance") })
	if s := w.metrics.Series(); len(s) != 1 || strings.Contains(fmt.Sprint(s), "other") || !strings.HasSuffix(fmt.Sprint(s[0].Labels), " {tenant default} {op a}]") {
		t.Errorf("the series are %+v", s)
	}
	if s := w.tracer.Spans(); len(s) != 1 || strings.Contains(fmt.Sprint(s), "other") || len(s[0].Attrs) != 1 {
		t.Errorf("the span is %+v", s)
	}
	for l := range strings.Lines(w.logs.String()) {
		if strings.Contains(l, "from the instance") && (strings.Contains(l, "other") || !strings.Contains(l, "plugin=acme/echo op=a")) {
			t.Errorf("the line is %s", l)
		}
	}
}

// The lines of the instance go to the logger of the row, with its plugin id, at the level
// of their severity and with their text as data, from its Activate to its Deactivated
// (ADR-041 decision 35, its addition of 2026-12-23).
func TestLogsReachTheRowsLogger(t *testing.T) {
	w := newTelemetry(t)
	w.serve(&instance{play: func(_ int, p *peer) error {
		p.deaf.Store(true)
		p.activate(nil, func() bool { p.logs(t, logsData(line(5, "in apply"))); return true })
		p.logs(t, logsData(line(0, "no severity"), line(1, "trace"), line(12, "info"), line(13, "warn"), line(17, "100%d and %s", "op", "a b"), line(24, "fatal")))
		if f := p.await(func(f *remotev0.KernelFrame) bool { return f.GetDeactivate() != nil }); f != nil {
			p.logs(t, logsData(line(9, "in dispose")))
			p.send(&remotev0.PluginFrame{Re: f.Id, Message: &remotev0.PluginFrame_Deactivated{Deactivated: &remotev0.Deactivated{Activation: p.open.Activation}}})
		}
		return p.hold()
	}}, &w.instance, "a1")
	f := w.root.Plugin(w.using(), nil) // logs need no entry in uses
	w.want(f, kernel.Active)
	until(t, "the lines of the instance are not in the log", func() bool { return strings.Contains(w.logs.String(), "fatal") })
	f.Dispose(t.Context())
	w.want(f, kernel.Disposed)
	for _, want := range []string{`level=DEBUG msg="in apply" plugin=acme/echo`, `level=INFO msg="no severity" plugin=acme/echo`, "level=DEBUG msg=trace", "level=INFO msg=info",
		"level=WARN msg=warn", `level=ERROR msg="100%d and %s" plugin=acme/echo op="a b"`, "level=ERROR msg=fatal", `level=INFO msg="in dispose"`} {
		if !strings.Contains(w.logs.String(), want) {
			t.Errorf("the log has no %s:\n%s", want, w.logs)
		}
	}
}

// The series of an instance leave with the activation that sent them: a session that is
// lost takes them along, the next activation starts from nothing, and the row takes its
// own (ADR-041 decision 35, its addition of 2026-12-23).
func TestSeriesLeaveWithTheProxyRow(t *testing.T) {
	w := newTelemetry(t)
	sent, end := make(chan int, 2), make(chan struct{})
	w.serve(&instance{play: func(n int, p *peer) error {
		p.activate(nil)
		w.counting()
		p.metrics(t, metricsData(counter(fmt.Sprintf("aiops_echo_session%d_total", n), number(1)), counter("bad", number(1))))
		sent <- n
		if n == 1 {
			<-end
			return nil
		}
		return p.hold()
	}}, &w.instance, "a1")
	f := w.root.Plugin(w.using("metrics want"), nil)
	next(t, sent)
	if w.value("aiops_echo_session1_total") != 1 {
		t.Fatalf("the first activation has no series: %v", w.metrics.Series())
	}
	close(end)
	next(t, sent)
	until(t, "the series of the first activation outlive it", func() bool { return w.value("aiops_echo_session1_total") == -1 })
	if w.value("aiops_echo_session2_total") != 1 || w.value("aiops_remote_dropped_total", "reason", "name") != 2 {
		t.Errorf("want the series of the second activation and the drops of both: %v", w.metrics.Series())
	}
	f.Dispose(context.Background())
	w.want(f, kernel.Disposed)
	if left := w.metrics.Series(); len(left) != 0 {
		t.Errorf("the series %v outlive the row", left)
	}
}

// A provider of metrics that comes, and one that comes back, takes the series of the
// instance from there on, and the row and its session stay.
func TestTelemetryFollowsItsProvider(t *testing.T) {
	w := newWorld(t)
	sent, more := make(chan string), make(chan struct{})
	w.serve(&instance{play: func(_ int, p *peer) error {
		p.activate(nil)
		for range 3 {
			sent <- reason(p.call(remotemetrics.Definition, "Export", &remotemetrics.ExportRequest{Data: metricsData(counter("aiops_echo_calls_total", number(1)))}, nil))
			<-more
		}
		return p.hold()
	}}, &w.instance, "a1")
	f := w.root.Plugin(w.using("metrics want"), nil)
	w.want(f, kernel.Active)
	if got := next(t, sent); got != "9/inactive" {
		t.Errorf("an export with no provider is answered %s, want inactive, which the instance sends again", got)
	}
	m, mp := metricsfake.New()
	provider := w.root.Plugin(mp, nil)
	w.want(provider, kernel.Active)
	settled := func() {
		if err := w.root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		more <- struct{}{}
		if got := next(t, sent); got != "0/" {
			t.Errorf("an export with a provider is answered %s", got)
		}
	}
	settled()
	if s := m.Series(); len(s) != 1 || s[0].Value != 1 {
		t.Errorf("the provider that came has %v, want one series of 1", s)
	}
	provider.Dispose(t.Context())
	w.want(provider, kernel.Disposed)
	w.want(w.root.Plugin(mp, nil), kernel.Active)
	settled()
	if s := m.Series(); len(s) != 1 || s[0].Value != 1 || w.state(f) != kernel.Active {
		t.Errorf("the provider that came back has %v and the row is %s, want one series of 1 and ACTIVE", s, w.state(f))
	}
	close(more)
}
