// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	logsv1 "go.opentelemetry.io/proto/otlp/logs/v1"
	metricsv1 "go.opentelemetry.io/proto/otlp/metrics/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	blobfake "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteblob "github.com/mutex-solutions/aiops-platform/sdk/remote/def/blob/v0"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	remotekv "github.com/mutex-solutions/aiops-platform/sdk/remote/def/kv/v0"
	remotemetrics "github.com/mutex-solutions/aiops-platform/sdk/remote/def/metrics/v0"
	remotesecrets "github.com/mutex-solutions/aiops-platform/sdk/remote/def/secrets/v0"
	remotetenants "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tenants/v0"
	remotetracer "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tracer/v0"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// received is what the kernel side got of the telemetry of a plugin process, as the OTLP
// modules of the proxy decode it.
type received struct {
	mu      sync.Mutex
	metrics []*metricsv1.Metric
	spans   []*tracev1.Span
	logs    []*logsv1.LogRecord
	bad     []error
}

// decode reads data into out, and keeps the error of data that is no OTLP.
func (r *received) decode(data []byte, out proto.Message, read func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := proto.Unmarshal(data, out); err != nil {
		r.bad = append(r.bad, err)
		return
	}
	read()
}

func (r *received) line(_ context.Context, data []byte) {
	var in logsv1.LogsData
	r.decode(data, &in, func() { r.logs = append(r.logs, in.ResourceLogs[0].ScopeLogs[0].LogRecords...) })
}

// holds waits until ok holds of what was received, and fails the case after 10 s.
func (r *received) holds(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		r.mu.Lock()
		done, bad := ok(), errors.Join(r.bad...)
		if done || bad != nil || time.Now().After(deadline) {
			defer r.mu.Unlock()
			if !done || bad != nil {
				t.Fatalf("%s: %v; metrics %v, spans %v, logs %v", what, bad, r.metrics, r.spans, r.logs)
			}
			return
		}
		r.mu.Unlock()
	}
}

type metricsServer struct{ *received }

func (s metricsServer) Export(_ context.Context, in *remotemetrics.ExportRequest) (*remotemetrics.ExportReply, error) {
	var data metricsv1.MetricsData
	s.decode(in.Data, &data, func() { s.metrics = append(s.metrics, data.ResourceMetrics[0].ScopeMetrics[0].Metrics...) })
	return &remotemetrics.ExportReply{}, nil
}

type tracerServer struct{ *received }

func (s tracerServer) Export(_ context.Context, in *remotetracer.ExportRequest) (*remotetracer.ExportReply, error) {
	var data tracev1.TracesData
	s.decode(in.Data, &data, func() { s.spans = append(s.spans, data.ResourceSpans[0].ScopeSpans[0].Spans...) })
	return &remotetracer.ExportReply{}, nil
}

// pythonCallbacks serves the callbacks of a remote row as the proxy does, from the fakes of kv, blob,
// secrets and tenants, which the row resolves in a kernel under the tenant acme, and from r.
func pythonCallbacks(t testing.TB, r *received) func(context.Context, *remotev0.Callback) ([]byte, error) {
	t.Helper()
	kf, kp := kvfake.New()
	bf, bp := blobfake.New()
	sf, sp := secretsfake.New()
	scope := func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{Scope: "acme/clients"}, true
	}
	kf.Modules(scope)
	bf.Modules(scope)
	sf.Modules(scope)
	sf.Seed("acme", "acme/clients", "", "api-token", []byte("s3cret"))
	tf, tp := tenantsfake.New()
	tf.Put(tenants.Record{ID: "acme", Plan: "team", Status: tenants.StatusActive, Cohort: "early", Pool: "shared-2", Cell: "cell-7"}, tenants.Limits{Version: 1})
	served := make(chan map[string]remote.CallbackServer, 1)
	root := kerneltest.New(t)
	for _, p := range []kernel.Plugin{kp, bp, sp, tp, {ID: "aiops/remote", Inject: []kernel.Dep{kernel.Need(kv.Key), kernel.Need(blob.Key), kernel.Need(secrets.Key), kernel.Need(tenants.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			served <- map[string]remote.CallbackServer{
				remotekv.Definition:      remotekv.Serve(kv.Key.Of(c)),
				remoteblob.Definition:    remoteblob.Serve(blob.Key.Of(c)),
				remotesecrets.Definition: remotesecrets.Serve(secrets.Key.Of(c)),
				remotetenants.Definition: remotetenants.Serve(tenants.Key.Of(c)),
				remotemetrics.Definition: remotemetrics.Callbacks(metricsServer{r}),
				remotetracer.Definition:  remotetracer.Callbacks(tracerServer{r}),
			}
			return nil
		}}} {
		root.Context().Plugin(kernel.Define(p), nil)
	}
	select {
	case servers := <-served:
		return func(ctx context.Context, cb *remotev0.Callback) ([]byte, error) {
			return servers[cb.Definition].ServeCallback(tenantsfake.As(ctx, "acme"), cb.Method, cb.Payload, cb.Handle)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the row of the callbacks is not ACTIVE")
		return nil
	}
}

// attrs are the attributes of a record, and "" for a value that is no string.
func attrs(of []*commonv1.KeyValue) map[string]string {
	out := map[string]string{}
	for _, kv := range of {
		out[kv.Key] = kv.Value.GetStringValue()
	}
	return out
}

// TestPythonCallbackClients runs the callback clients of the Python SDK, each generated from
// the proto of its definition, and its metrics, spans and logs against the kernel side of the
// protocol (ADR-041 decision 13 and the addition of 2026-12-23 under decision 35; ADR-064
// decision 39): the data crosses to the definitions' own fakes, OTLP decodes with the Go
// messages, and the lines of the unload arrive before the Deactivate returns.
func TestPythonCallbackClients(t *testing.T) {
	python(t)
	var r received
	i, socket := unix(t, "clients_user")
	conn := over(t, socket)
	p := peer(t, i.dir, activation(1, 1), nil)
	p.Callback, p.Logs = pythonCallbacks(t, &r), r.line
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := conn.Handshake(ctx, p); err != nil {
		t.Fatalf("the handshake: %v", err)
	}
	if err := conn.Activate(ctx, "g", []byte(`{}`)); err != nil {
		t.Fatalf("the activation: %v", err)
	}
	run := func(part string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var reply echoers.EchoReply
		if err := conn.Invoke(ctx, 1, echoPath, &echoers.EchoRequest{Msg: part}, &reply); err != nil {
			t.Fatalf("the call %s: %v", part, err)
		}
		return reply.Result
	}

	// A value is hex, None is null: absent, set, there; empty and found; deleted; and the
	// secret of the scope of the row, and one that is not there.
	each := []any{nil, nil, "6100ff", nil, "", nil, nil}
	want, _ := json.Marshal(append(slices.Concat(each, each), "733363726574", nil))
	if got := strings.ReplaceAll(run("data"), " ", ""); got != string(want) {
		t.Errorf("kv, blob and secrets: %s, want %s", got, want)
	}
	// The record of the tenant of the connection, once more for a request that names another.
	const record = `["acme", "team", "active", "early"]`
	if got, want := run("tenant"), "["+record+", "+record+"]"; got != want {
		t.Errorf("tenants: %s, want %s", got, want)
	}
	if got, want := run("refused"), `["bound", "`+kv.ErrKeyRequired.Error()+`", "the field aiops.def.kv.v0.GetRequest.key is not valid UTF-8"]`; got != want {
		t.Errorf("the refusals: %s, want %s", got, want)
	}

	run("telemetry")
	r.holds(t, "the telemetry of a call", func() bool { return len(r.metrics) == 3 && len(r.spans) == 2 && len(r.logs) >= 2 })
	r.mu.Lock()
	sum, gauge, histogram := r.metrics[0], r.metrics[1], r.metrics[2]
	const delta = metricsv1.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA
	if s := sum.GetSum(); sum.Name != "aiops_clients_calls_total" || !s.GetIsMonotonic() || s.AggregationTemporality != delta || len(s.DataPoints) != 1 ||
		s.DataPoints[0].GetAsDouble() != 1 || attrs(s.DataPoints[0].Attributes)["zone"] != "b" || s.DataPoints[0].Attributes[0].Key != "area" {
		t.Errorf("the counter: %v", sum)
	}
	if g := gauge.GetGauge(); gauge.Name != "aiops_clients_depth_count" || g == nil || g.DataPoints[0].GetAsDouble() != 2.5 {
		t.Errorf("the gauge: %v", gauge)
	}
	// The bounds are the ones that a Desc with none takes, so a series of a Go plugin and
	// one of a Python plugin have the same buckets.
	if h := histogram.GetHistogram(); histogram.Name != "aiops_clients_call_seconds" || h.GetAggregationTemporality() != delta || h.DataPoints[0].Count != 1 ||
		h.DataPoints[0].GetSum() != 0.3 || !slices.Equal(h.DataPoints[0].ExplicitBounds, metrics.Desc{Kind: metrics.Histogram}.Buckets()) ||
		slices.Index(h.DataPoints[0].BucketCounts, 1) != 6 {
		t.Errorf("the histogram: %v", histogram)
	}
	for _, d := range []metrics.Desc{{Name: sum.Name, Kind: metrics.Counter}, {Name: gauge.Name, Kind: metrics.Gauge}, {Name: histogram.Name, Kind: metrics.Histogram}} {
		if err := d.Check(); err != nil {
			t.Error(err)
		}
	}
	inner, outer := r.spans[0], r.spans[1]
	if inner.Name != "inner" || outer.Name != "outer" || len(outer.TraceId) != 16 || len(outer.SpanId) != 8 || len(outer.ParentSpanId) != 0 ||
		string(inner.TraceId) != string(outer.TraceId) || string(inner.ParentSpanId) != string(outer.SpanId) || attrs(outer.Attributes)["step"] != "1" ||
		inner.Status.GetCode() != tracev1.Status_STATUS_CODE_ERROR || inner.Status.Message != "the inner work failed" || outer.Status.GetCode() != 0 ||
		inner.StartTimeUnixNano < outer.StartTimeUnixNano || inner.EndTimeUnixNano > outer.EndTimeUnixNano || inner.EndTimeUnixNano < inner.StartTimeUnixNano {
		t.Errorf("the spans: %v", r.spans)
	}
	first, failed := r.logs[0], r.logs[1]
	if first.Body.GetStringValue() != "registers" || first.SeverityNumber != logsv1.SeverityNumber_SEVERITY_NUMBER_INFO || attrs(first.Attributes)["logger"] != "clients_user" {
		t.Errorf("the line of the Apply: %v", first)
	}
	if body := failed.Body.GetStringValue(); failed.SeverityNumber != logsv1.SeverityNumber_SEVERITY_NUMBER_ERROR || !strings.HasPrefix(body, "the call 7 failed\nTraceback") ||
		!strings.HasSuffix(body, "ValueError: the inner work failed") {
		t.Errorf("the line of the call: %v", failed)
	}
	seen := len(r.logs)
	r.mu.Unlock()

	run("last")
	if err := conn.Deactivate(ctx); err != nil {
		t.Fatalf("the deactivation: %v", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var last []string
	for _, l := range r.logs[seen:] {
		last = append(last, l.Body.GetStringValue())
	}
	if len(last) == 0 || last[0] != "the last line" || len(r.spans) == 2 && !slices.Contains(last, "spans not sent at the end of the activation: 1") {
		t.Errorf("the lines of the unload: %q, with %d spans", last, len(r.spans))
	}
	stop(t, i)
	log := i.logs.String()
	if strings.Contains(log, "the last line") || strings.Contains(log, "the call 7 failed") || !strings.Contains(log, "accepted a Hello") {
		t.Errorf("stderr holds the lines of no activation alone:\n%s", log)
	}
}
