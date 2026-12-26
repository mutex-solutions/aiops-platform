// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	logsv1 "go.opentelemetry.io/proto/otlp/logs/v1"
	metricsv1 "go.opentelemetry.io/proto/otlp/metrics/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	remotemetrics "github.com/mutex-solutions/aiops-platform/sdk/remote/def/metrics/v0"
	remotetracer "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tracer/v0"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost/telemetry"
)

// The telemetry of a remote Go plugin (ADR-041, addition of 2026-12-23; ADR-064 decision
// 39): the plugin process is remotehost.Serve with the adapters of sdk/remotehost/telemetry,
// and the kernel side is the real one, whose caller reads the OTLP as the proxy does.

// collected is what the caller of the kernel side got.
type collected struct {
	mu      sync.Mutex
	metrics []*metricsv1.Metric
	points  []int // the data points of each export of metrics
	spans   []*tracev1.Span
	batches []int // the spans of each export of tracer
	lines   []*logsv1.LogRecord
	frames  []int         // the records of each Logs
	bad     []string      // what no plugin process may send
	hold    chan struct{} // where it is not nil, an export is answered once it is closed
	held    chan struct{} // gets each export that waits for hold
}

func (o *collected) wrong(format string, a ...any) { o.bad = append(o.bad, fmt.Sprintf(format, a...)) }

// peer is accepting with the hooks Callback and Logs of o.
func (o *collected) peer() Peer {
	p := accepting(make(chan registration, 16))
	p.Callback = func(ctx context.Context, cb *remotev0.Callback) ([]byte, error) {
		o.mu.Lock()
		hold := o.hold
		o.mu.Unlock()
		if hold != nil {
			o.held <- struct{}{}
			<-hold
		}
		o.mu.Lock()
		defer o.mu.Unlock()
		if cb.TimeoutMs == 0 || cb.TimeoutMs > 2000 || cb.Handle != nil || cb.Method != "Export" {
			o.wrong("the callback %s of %s with the handle %q in %d ms", cb.Method, cb.Definition, cb.Handle, cb.TimeoutMs)
		}
		switch cb.Definition {
		case remotemetrics.Definition:
			in, data, n := new(remotemetrics.ExportRequest), new(metricsv1.MetricsData), 0
			if err := errors.Join(proto.Unmarshal(cb.Payload, in), proto.Unmarshal(in.Data, data)); err != nil {
				o.wrong("an export of metrics: %v", err)
			}
			for _, r := range data.ResourceMetrics {
				for _, s := range r.ScopeMetrics {
					o.metrics = append(o.metrics, s.Metrics...)
					for _, m := range s.Metrics {
						n += len(m.GetSum().GetDataPoints()) + len(m.GetGauge().GetDataPoints()) + len(m.GetHistogram().GetDataPoints())
					}
				}
			}
			o.points = append(o.points, n)
			return proto.Marshal(&remotemetrics.ExportReply{})
		case remotetracer.Definition:
			in, data, n := new(remotetracer.ExportRequest), new(tracev1.TracesData), 0
			if err := errors.Join(proto.Unmarshal(cb.Payload, in), proto.Unmarshal(in.Data, data)); err != nil {
				o.wrong("an export of tracer: %v", err)
			}
			for _, r := range data.ResourceSpans {
				for _, s := range r.ScopeSpans {
					o.spans = append(o.spans, s.Spans...)
					n += len(s.Spans)
				}
			}
			o.batches = append(o.batches, n)
			return proto.Marshal(&remotetracer.ExportReply{})
		}
		o.wrong("a callback of %s", cb.Definition)
		return nil, errors.ErrUnsupported
	}
	p.Logs = func(_ context.Context, b []byte) {
		o.mu.Lock()
		defer o.mu.Unlock()
		data, n := new(logsv1.LogsData), 0
		if err := proto.Unmarshal(b, data); err != nil {
			o.wrong("a Logs: %v", err)
		}
		for _, r := range data.ResourceLogs {
			for _, s := range r.ScopeLogs {
				o.lines = append(o.lines, s.LogRecords...)
				n += len(s.LogRecords)
			}
		}
		o.frames = append(o.frames, n)
	}
	return p
}

// get reads o under its lock, and fails on what no plugin process may send.
func get[T any](t testing.TB, o *collected, f func() T) T {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.bad) > 0 {
		t.Fatalf("the plugin process sent %q", o.bad)
	}
	return f()
}

// until waits for cond, which it calls under the lock of o.
func until(t testing.TB, o *collected, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); !get(t, o, cond); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s did not come", what)
		}
	}
}

// process serves a plugin with apply, that injects needs, and activates it.
func process(t testing.TB, needs []kernel.Dep, apply func(c *kernel.Context) error) (*collected, *Conn) {
	t.Helper()
	o := &collected{held: make(chan struct{}, 16)}
	conn := served(t, kernel.Define(kernel.Plugin{ID: "acme/echo", Inject: needs, Apply: func(c *kernel.Context, _ any) error { return apply(c) }}),
		o.peer(), telemetry.Metrics, telemetry.Tracer)
	if err := conn.Activate(timeout(t, 10*time.Second), "g1", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	return o, conn
}

// attrs writes the attributes as key=value, and what is no string as itself.
func attrs(as []*commonv1.KeyValue) string {
	var out []string
	for _, a := range as {
		v := a.GetValue().GetStringValue()
		if _, ok := a.GetValue().GetValue().(*commonv1.AnyValue_StringValue); !ok {
			v = "(" + a.GetValue().String() + ")"
		}
		out = append(out, a.Key+"="+v)
	}
	return strings.Join(out, " ")
}

// now reports whether nanos is a time of this test.
func now(nanos uint64) bool {
	return time.Since(time.Unix(0, int64(nanos))).Abs() < time.Minute
}

// The metrics of a plugin that declares them through metrics.For cross once a second, in the
// form that the kernel reads: each observation is one point, a counter a monotonic sum and a
// histogram a histogram of one value, both of delta temporality, and each label an attribute
// with a string value.
func TestMetricsCross(t *testing.T) {
	var h *metrics.Handle
	o, conn := process(t, []kernel.Dep{kernel.Want(metrics.Key)}, func(c *kernel.Context) error { h = metrics.For(c); return nil })
	calls := h.Counter("aiops_cross_calls_total", "The calls.", "op", "result")
	depth := h.Gauge("aiops_cross_queue_depth", "The depth \xff.")
	took := h.Histogram("aiops_cross_call_seconds", "", []float64{.1, 1}, "op")
	ready := h.Gauge("aiops_cross_ready_state", "")
	of := func(name string) (out []*metricsv1.Metric) {
		for _, m := range o.metrics {
			if m.Name == name {
				out = append(out, m)
			}
		}
		return out
	}
	ctx := context.Background()
	until(t, o, "the handle", func() bool { ready.Record(ctx, 1); return len(of("aiops_cross_ready_state")) > 0 })

	calls.Record(ctx, 2, "get", "ok")
	calls.Record(ctx, 3, "put\xff", "")
	calls.Record(ctx, -1, "get", "ok") // what every provider drops
	calls.Record(ctx, 1, "get")
	calls.Record(ctx, math.Inf(1), "get", "ok")
	depth.Record(ctx, -1.5)
	took.Record(ctx, 1, "get")
	until(t, o, "the export", func() bool { return len(of("aiops_cross_call_seconds")) > 0 })
	calls.Record(ctx, 5, "get", "ok")
	until(t, o, "a later export", func() bool { return len(of("aiops_cross_calls_total")) > 1 })

	get(t, o, func() any {
		var got []string
		for _, m := range of("aiops_cross_calls_total") {
			s := m.GetSum()
			if !s.GetIsMonotonic() || s.GetAggregationTemporality() != metricsv1.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA || m.Description != "The calls." {
				t.Errorf("a counter crosses as %v", m)
			}
			for _, p := range s.GetDataPoints() {
				got = append(got, fmt.Sprint(p.GetAsDouble(), " ", attrs(p.Attributes), " ", now(p.TimeUnixNano)))
			}
		}
		if want := []string{"2 op=get result=ok true", "3 op=put\uFFFD result= true", "5 op=get result=ok true"}; !slices.Equal(got, want) {
			t.Errorf("the points of the counter are %q, want %q", got, want)
		}
		if m := of("aiops_cross_queue_depth"); len(m) != 1 || len(m[0].GetGauge().GetDataPoints()) != 1 || m[0].GetGauge().DataPoints[0].GetAsDouble() != -1.5 || m[0].Description != "The depth \uFFFD." {
			t.Errorf("the gauge crosses as %v", m)
		}
		m := of("aiops_cross_call_seconds")
		if len(m) != 1 || len(m[0].GetHistogram().GetDataPoints()) != 1 || m[0].GetHistogram().AggregationTemporality != metricsv1.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA {
			t.Fatalf("the histogram crosses as %v", m)
		}
		if p := m[0].GetHistogram().DataPoints[0]; p.Count != 1 || p.GetSum() != 1 || !slices.Equal(p.ExplicitBounds, []float64{.1, 1}) || !slices.Equal(p.BucketCounts, []uint64{0, 1, 0}) ||
			attrs(p.Attributes) != "op=get" || !now(p.TimeUnixNano) {
			t.Errorf("one value of the histogram crosses as %v", p)
		}
		return nil
	})
	if conn.Err() != nil {
		t.Error(conn.Err())
	}
}

// The spans of a plugin that starts them through tracer.For cross with their ids, their
// parent, their times, their attributes and the message of the one that failed.
func TestTracesCross(t *testing.T) {
	var h *tracer.Handle
	o, conn := process(t, []kernel.Dep{kernel.Want(tracer.Key)}, func(c *kernel.Context) error { h = tracer.For(c); return nil })
	span := func(name string) *tracev1.Span {
		for _, s := range o.spans {
			if s.Name == name {
				return s
			}
		}
		return nil
	}
	until(t, o, "the handle", func() bool {
		_, s := h.Start(context.Background(), "ready")
		s.End(nil)
		return span("ready") != nil
	})
	ctx, root := h.Start(context.Background(), "root \xff", tracer.Attr{Key: "op", Value: "g\xffet"}, tracer.Attr{Key: "n", Value: ""})
	_, child := h.Start(ctx, "child")
	child.End(errors.New("it failed: \xff%d"))
	root.End(nil)
	until(t, o, "the spans", func() bool { return span("root \uFFFD") != nil && span("child") != nil })
	get(t, o, func() any {
		r, c := span("root \uFFFD"), span("child")
		if len(r.TraceId) != 16 || len(r.SpanId) != 8 || len(r.ParentSpanId) != 0 || !slices.Equal(c.TraceId, r.TraceId) || !slices.Equal(c.ParentSpanId, r.SpanId) || slices.Equal(c.SpanId, r.SpanId) {
			t.Errorf("the ids of the two spans are %v and %v", r, c)
		}
		if !now(r.StartTimeUnixNano) || r.StartTimeUnixNano > c.StartTimeUnixNano || c.StartTimeUnixNano > c.EndTimeUnixNano || c.EndTimeUnixNano > r.EndTimeUnixNano {
			t.Errorf("the times of the two spans are %v and %v", r, c)
		}
		if attrs(r.Attributes) != "op=g\uFFFDet n=" || r.GetStatus().GetCode() == tracev1.Status_STATUS_CODE_ERROR {
			t.Errorf("the span that did not fail crosses as %v", r)
		}
		if c.GetStatus().GetCode() != tracev1.Status_STATUS_CODE_ERROR || c.GetStatus().GetMessage() != "it failed: \uFFFD%d" {
			t.Errorf("the span that failed crosses as %v", c)
		}
		return nil
	})
	if conn.Err() != nil {
		t.Error(conn.Err())
	}
}

// stderr has the standard error stream of the process, which remotehost.Serve reads once,
// go to a file until the test ends, and returns what it holds.
func stderr(t testing.TB) func() string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = f
	t.Cleanup(func() { os.Stderr = old; f.Close() })
	return func() string {
		b, err := io.ReadAll(io.NewSectionReader(f, 0, 1<<30))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

// loggerOf keeps the logger of the fiber of its plugin, which outlives the activation.
func loggerOf(l **slog.Logger) ([]kernel.Dep, func(*kernel.Context)) {
	return []kernel.Dep{kernel.Need(kernel.LoggerKey)}, func(c *kernel.Context) { *l = kernel.LoggerKey.Of(c).For(c) }
}

// line returns the record with the body, or nil.
func (o *collected) line(body string) *logsv1.LogRecord {
	for _, l := range o.lines {
		if l.GetBody().GetStringValue() == body {
			return l
		}
	}
	return nil
}

// The lines of a plugin process that holds an activation reach the kernel, with their level,
// their text and their attributes as strings, and the standard error stream gets none of
// them. The lines of the plugin's Apply come before its Activated.
func TestLogsCross(t *testing.T) {
	text := stderr(t)
	var log *slog.Logger
	needs, keep := loggerOf(&log)
	o, _ := process(t, needs, func(c *kernel.Context) error {
		keep(c)
		log.Info("applies")
		return nil
	})
	if l := get(t, o, func() *logsv1.LogRecord { return o.line("applies") }); l == nil || attrs(l.Attributes) != "plugin=acme/echo" {
		t.Errorf("the line of Apply is %v at Activated", l)
	}
	log.Debug("a detail") // under the level of the kernel process
	log.Warn("warns \xff", "n", 3, "took", 1500*time.Millisecond, "none", nil, "text", "a\xffb")
	log.WithGroup("g").With("a", true).Error("fails: %d", "err", errors.New("no room"), slog.Group("h", "k", "v"), slog.Group("", "flat", 1))
	until(t, o, "the lines", func() bool { return o.line("fails: %d") != nil })
	get(t, o, func() any {
		for body, want := range map[string]struct {
			level int32
			name  string
			attrs string
		}{
			"applies":      {9, "INFO", "plugin=acme/echo"},
			"warns \uFFFD": {13, "WARN", "plugin=acme/echo n=3 took=1.5s none=<nil> text=a\uFFFDb"},
			"fails: %d":    {17, "ERROR", "plugin=acme/echo g.a=true g.err=no room g.h.k=v g.flat=1"},
		} {
			l := o.line(body)
			if l == nil || int32(l.SeverityNumber) != want.level || l.SeverityText != want.name || attrs(l.Attributes) != want.attrs || !now(l.TimeUnixNano) {
				t.Errorf("the line %q crosses as %v, want %v", body, l, want)
			}
		}
		if l := o.line("a detail"); l != nil {
			t.Errorf("a line of debug crosses: %v", l)
		}
		return nil
	})
	if s := text(); !strings.Contains(s, "accepted a Hello") || strings.Contains(s, "applies") || strings.Contains(s, "warns") || strings.Contains(s, "fails") {
		t.Errorf("the standard error stream holds %q, want the lines before the activation alone", s)
	}
}

// With no activation the process writes to the standard error stream: before the first,
// after a Deactivate, and what a session that is lost left behind.
func TestLogsFallBackToStderr(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(map[bool]string{false: "deactivated", true: "lost"}[lost], func(t *testing.T) {
			text := stderr(t)
			var log *slog.Logger
			needs, keep := loggerOf(&log)
			gone := make(chan struct{})
			o, conn := process(t, needs, func(c *kernel.Context) error {
				keep(c)
				c.Defer("last", func(context.Context) error { log.Info("disposes", "n", 7); close(gone); return nil })
				return nil
			})
			if lost {
				conn.cc.Close()
			} else if err := conn.Deactivate(timeout(t, 5*time.Second)); err != nil {
				t.Fatal(err)
			}
			next(t, gone)
			for end := time.Now().Add(10 * time.Second); lost && !strings.Contains(text(), "disposes") && time.Now().Before(end); {
				time.Sleep(5 * time.Millisecond)
			}
			log.Error("after it", "error", "x y")
			crossed := get(t, o, func() bool { return o.line("disposes") != nil })
			s := text()
			if !strings.Contains(s, `level=ERROR msg="after it" plugin=acme/echo error="x y"`) || strings.Contains(s, "level=INFO msg=disposes plugin=acme/echo n=7") != lost || crossed == lost {
				t.Errorf("the line of the disposer crossed: %t, and the standard error stream holds\n%s", crossed, s)
			}
		})
	}
}

// Each of the three streams keeps the last 1,000 records that wait. An export that the
// kernel holds has the ones after it wait.
func TestAFullBufferDropsTheOldest(t *testing.T) {
	t.Run("metrics", func(t *testing.T) {
		var i metrics.Instrument
		o, _ := process(t, []kernel.Dep{kernel.Need(metrics.Key)}, func(c *kernel.Context) (err error) {
			i, err = metrics.Key.Of(c).Register(c, metrics.Desc{Name: "aiops_cross_number_state", Kind: metrics.Gauge})
			return err
		})
		full(t, o, func(n int) { i.Record(context.Background(), float64(n)) }, func() ([]int, []int) {
			var got []int
			for _, m := range o.metrics {
				for _, p := range m.GetGauge().GetDataPoints() {
					got = append(got, int(p.GetAsDouble()))
				}
			}
			return got, o.points
		})
	})
	t.Run("spans", func(t *testing.T) {
		var tr tracer.Tracer
		o, _ := process(t, []kernel.Dep{kernel.Need(tracer.Key)}, func(c *kernel.Context) error { tr = tracer.Key.Of(c); return nil })
		full(t, o, func(n int) {
			at := time.Now()
			if err := tr.Record(context.Background(), tracer.SpanData{Trace: [16]byte{1}, Span: [8]byte{1}, Name: strconv.Itoa(n), Start: at, End: at}); err != nil {
				t.Error(err)
			}
		}, func() ([]int, []int) {
			var got []int
			for _, s := range o.spans {
				n, _ := strconv.Atoi(s.Name)
				got = append(got, n)
			}
			return got, o.batches
		})
	})
	t.Run("logs", func(t *testing.T) {
		var log *slog.Logger
		needs, keep := loggerOf(&log)
		o, _ := process(t, needs, func(c *kernel.Context) error { keep(c); return nil })
		const sent = 2500 // a flush among them leaves more than a buffer before it or after it
		for n := range sent {
			log.Info("line " + strconv.Itoa(n))
		}
		until(t, o, "the last line", func() bool { return o.line("line 2499") != nil })
		get(t, o, func() any {
			crossed, lost, last := 0, 0, -1
			for _, l := range o.lines {
				if s, ok := strings.CutPrefix(l.GetBody().GetStringValue(), "line "); ok {
					n, _ := strconv.Atoi(s)
					if n <= last {
						t.Fatalf("the line %d comes after the line %d", n, last)
					}
					crossed, last = crossed+1, n
				} else if s, ok := strings.CutPrefix(attrs(l.Attributes), "lines="); ok && l.SeverityText == "WARN" {
					n, _ := strconv.Atoi(s)
					lost += n
				}
			}
			if crossed+lost != sent || lost == 0 || slices.Max(o.frames) > 1000 {
				t.Errorf("%d lines crossed in frames of %v and %d are said to be lost, of %d", crossed, o.frames, lost, sent)
			}
			return nil
		})
	})
}

// full has the kernel hold the first export, records 1,500 numbers behind it with record,
// and wants the last 1,000 of them in the next one. sent is every number that came and the
// size of each export.
func full(t *testing.T, o *collected, record func(n int), sent func() (numbers, sizes []int)) {
	t.Helper()
	get(t, o, func() any { o.hold = make(chan struct{}); return nil })
	record(-1)
	next(t, o.held)
	for n := range 1500 {
		record(n)
	}
	get(t, o, func() any { close(o.hold); o.hold = nil; return nil })
	until(t, o, "the export of what waited", func() bool { _, sizes := sent(); return len(sizes) >= 2 })
	get(t, o, func() any {
		got, sizes := sent()
		if len(got) != 1001 || got[0] != -1 || got[1] != 500 || got[1000] != 1499 || !slices.IsSorted(got) || !slices.Equal(sizes, []int{1, 1000}) {
			t.Errorf("%d records crossed in exports of %v, from %v; want the first and then the last 1,000 of 1,500", len(got), sizes, got[:min(len(got), 2)])
		}
		return nil
	})
}

// At a Deactivate the lines that are left cross before Deactivated, those of the plugin's
// disposers among them. The kernel takes no export from then on, so the spans that are left
// do not cross, and the last line says how many.
func TestFlushAtUnload(t *testing.T) {
	needs, keep := loggerOf(new(*slog.Logger))
	o, conn := process(t, append(needs, kernel.Need(tracer.Key)), func(c *kernel.Context) error {
		keep(c)
		log, tr := kernel.LoggerKey.Of(c).For(c), tracer.Key.Of(c)
		c.Defer("last", func(ctx context.Context) error {
			at := time.Now()
			for n := range 3 {
				_ = tr.Record(ctx, tracer.SpanData{Trace: [16]byte{1}, Span: [8]byte{1}, Name: strconv.Itoa(n), Start: at, End: at})
			}
			log.Info("disposes")
			return nil
		})
		return nil
	})
	start := time.Now()
	if err := conn.Deactivate(timeout(t, 5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("the unload took %v", d)
	}
	get(t, o, func() any {
		if o.line("disposes") == nil {
			t.Errorf("the line of the disposer did not cross: %v", o.lines)
		}
		if len(o.lines) == 0 || len(o.spans) != 0 || !strings.Contains(attrs(o.lines[len(o.lines)-1].Attributes), "spans=3") {
			t.Errorf("%d spans crossed, and the lines are %v; want none and a last line with spans=3", len(o.spans), o.lines)
		}
		return nil
	})
}
