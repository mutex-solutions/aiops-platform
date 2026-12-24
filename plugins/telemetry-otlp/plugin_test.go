// SPDX-License-Identifier: Apache-2.0

package telemetryotlp_test

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	logsv1 "go.opentelemetry.io/proto/otlp/logs/v1"
	metricsv1 "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcev1 "go.opentelemetry.io/proto/otlp/resource/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	telemetryotlp "github.com/mutex-solutions/aiops-platform/plugins/telemetry-otlp"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	logs "github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0"
	logsfake "github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0/fake"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	tracerfake "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const (
	tick = 15 * time.Second // the default interval of the series, past that of the others
	wait = 20 * time.Second // how long a case waits for what must come
)

// receiver is an OTLP receiver that decodes what it takes. Its answers are 200 but for the
// statuses that a test puts in answers, one for each request.
type receiver struct {
	*httptest.Server
	mu      sync.Mutex
	metrics []*metricsv1.ResourceMetrics
	spans   []*tracev1.ResourceSpans
	logs    []*logsv1.ResourceLogs
	seen    []http.Header
	paths   []string
	answers []int
	later   string // the Retry-After of an answer that is not 200
	reply   string // the body of a 200
	bad     []string
}

func newReceiver(t *testing.T, start func(*httptest.Server)) *receiver {
	r := &receiver{}
	r.Server = httptest.NewUnstartedServer(r)
	r.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	start(r.Server)
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen, r.paths = append(r.seen, q.Header.Clone()), append(r.paths, q.URL.Path)
	if len(r.answers) > 0 {
		code := r.answers[0]
		r.answers = r.answers[1:]
		if code != http.StatusOK {
			w.Header().Set("Location", "/elsewhere")
			w.Header().Set("Retry-After", r.later)
			w.WriteHeader(code)
			return
		}
	}
	body, err := gzip.NewReader(q.Body)
	var raw []byte
	if err == nil {
		raw, err = io.ReadAll(body)
	}
	switch m, s, l := (&metricsv1.MetricsData{}), (&tracev1.TracesData{}), (&logsv1.LogsData{}); {
	case err != nil:
	case q.URL.Path == "/otlp/v1/metrics":
		err = proto.Unmarshal(raw, m)
		r.metrics = append(r.metrics, m.ResourceMetrics...)
	case q.URL.Path == "/v1/traces":
		err = proto.Unmarshal(raw, s)
		r.spans = append(r.spans, s.ResourceSpans...)
	case q.URL.Path == "/otlp/v1/logs":
		err = proto.Unmarshal(raw, l)
		r.logs = append(r.logs, l.ResourceLogs...)
	default:
		err = fmt.Errorf("the path %s", q.URL.Path)
	}
	if err != nil {
		r.bad = append(r.bad, err.Error())
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
	_, _ = io.WriteString(w, r.reply)
}

func (r *receiver) answer(codes ...int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answers = codes
}

// requests returns the paths of the requests so far.
func (r *receiver) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.paths)
}

// names returns the names of the spans, or the texts of the records, in their order.
func (r *receiver) spanNames() (out []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range r.spans {
		for _, s := range x.ScopeSpans[0].Spans {
			out = append(out, s.Name)
		}
	}
	return out
}

func (r *receiver) lines() (out []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range r.logs {
		for _, l := range x.ScopeLogs[0].LogRecords {
			out = append(out, l.Body.GetStringValue())
		}
	}
	return out
}

// points returns the data points of the last export of the metric name by what they show.
func (r *receiver) points(name string) (out []point) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.metrics) == 0 {
		return nil
	}
	for _, m := range r.metrics[len(r.metrics)-1].ScopeMetrics[0].Metrics {
		if m.Name != name {
			continue
		}
		for _, p := range slices.Concat(m.GetSum().GetDataPoints(), m.GetGauge().GetDataPoints()) {
			out = append(out, point{attrs(p.Attributes), p.GetAsDouble(), p.StartTimeUnixNano})
		}
	}
	return out
}

type point struct {
	attrs string
	value float64
	start uint64
}

func attrs(all []*commonv1.KeyValue) string {
	var out []string
	for _, a := range all {
		out = append(out, a.Key+"="+a.Value.GetStringValue())
	}
	return strings.Join(out, " ")
}

// site is a root with the row and the fakes of what it uses.
type site struct {
	t       *testing.T
	root    *kernel.Root
	clk     *clockfake.Clock
	dialer  *dialerfake.Fake
	logs    *logsfake.Fake
	row     kernel.Plugin
	sources map[string]kernel.Plugin // the providers, by key
	fibers  map[string]*kernel.Fiber
	exports int // the signals with an endpoint and a provider

	mu   sync.Mutex
	said []string // what the row logged
}

func (s *site) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.said = append(s.said, string(p))
	return len(p), nil
}

func (s *site) warnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.said)
}

func newSite(t *testing.T, off bool) *site {
	s := &site{t: t, row: telemetryotlp.New(), sources: map[string]kernel.Plugin{}, fibers: map[string]*kernel.Fiber{}}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(cfg *kernel.Config) { cfg.LogHandler = slog.NewTextHandler(s, nil) }))
	lf, lp := launchfake.New()
	lf.Switches = map[string]bool{launch.TelemetryDisabled: off}
	var cp, dp kernel.Plugin
	s.clk, cp = clockfake.NewAt(time.Now())
	s.dialer, dp = dialerfake.New()
	kerneltest.Mount(s.root, lp, cp, dp)
	_, s.sources["metrics"] = metricsfake.New()
	_, s.sources["tracer"] = tracerfake.New()
	s.logs, s.sources["logs"] = logsfake.New()
	return s
}

// mount mounts p and waits until the tree is at rest.
func (s *site) mount(name string, p kernel.Plugin, cfg any) *kernel.Fiber {
	s.t.Helper()
	f := s.root.Plugin(p, cfg)
	if err := f.Await(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	s.settle()
	s.fibers[name] = f
	return f
}

func (s *site) settle() {
	s.t.Helper()
	if err := s.root.Settle(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
}

func (s *site) dispose(name string) {
	s.t.Helper()
	if err := s.fibers[name].Dispose(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	s.settle()
}

// start mounts the three providers and the row with cfg, which has an endpoint for each.
func (s *site) start(cfg map[string]any) {
	s.t.Helper()
	for _, k := range []string{"metrics", "tracer", "logs"} {
		s.mount(k, s.sources[k], nil)
	}
	s.mount("row", s.row, cfg)
	s.exports = 3
}

// round has each signal export once and waits until all did.
func (s *site) round() {
	s.t.Helper()
	s.idle()
	s.clk.Advance(tick)
	s.idle()
}

// idle waits until every export waits for its timer.
func (s *site) idle() {
	s.t.Helper()
	until(s.t, "every export waits for its next round", func() bool { return s.clk.Pending() == s.exports })
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(wait); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not in %v: %s", wait, what)
		}
	}
}

// config names url as the receiver of each signal.
func config(url string) map[string]any {
	return map[string]any{"metrics": map[string]any{"endpoint": url + "/otlp/v1/metrics"}, "traces": map[string]any{"endpoint": url + "/v1/traces"},
		"logs": map[string]any{"endpoint": url + "/otlp/v1/logs"}}
}

// user is a plugin that counts and traces.
type user struct {
	calls, open, took metrics.Instrument
	spans             *tracer.Handle
}

func (s *site) user(name string) *user {
	s.t.Helper()
	u := &user{}
	s.mount(name, kernel.Define(kernel.Plugin{ID: "test/" + name, Inject: []kernel.Dep{kernel.Want(metrics.Key), kernel.Want(tracer.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			h := metrics.For(c)
			u.calls = h.Counter("aiops_test_calls_total", "The calls.", "to")
			u.open = h.Gauge("aiops_test_open_files", "The open files.")
			u.took = h.Histogram("aiops_test_call_seconds", "The time of a call.", []float64{1, 2})
			u.spans = tracer.For(c)
			return nil
		}}), nil)
	return u
}

func (u *user) span(ctx context.Context, name string) {
	_, s := u.spans.Start(ctx, name)
	s.End(nil)
}

func (s *site) line(text string) {
	s.logs.Add(logs.Record{Time: time.Now(), Level: slog.LevelInfo, Message: text})
}

func TestTheThreeSignalsReachTheirReceivers(t *testing.T) {
	r, s := newReceiver(t, (*httptest.Server).Start), newSite(t, false)
	cfg := config(r.URL)
	cfg["metrics"].(map[string]any)["headers"] = map[string]any{"Authorization": "Bearer m", "X-Scope-OrgID": "platform"}
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "x-from=environment")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://192.0.2.1:1")
	t.Setenv("OTEL_EXPORTER_OTLP_COMPRESSION", "none")
	t.Setenv("OTEL_LOGRECORD_ATTRIBUTE_COUNT_LIMIT", "1")
	s.start(cfg)
	u := s.user("user")
	ctx := tenantsfake.As(t.Context(), "tenant-a")
	u.calls.Record(ctx, 2, "db")
	u.calls.Record(t.Context(), 3, "db\xff")
	u.open.Record(t.Context(), 7)
	u.took.Record(t.Context(), 1)
	u.took.Record(t.Context(), 5)
	outer, parent := u.spans.Start(ctx, "parent", tracer.Attr{Key: "k", Value: "v\xff"}, tracer.Attr{Key: "plugin", Value: "forged"})
	_, child := u.spans.Start(outer, "child")
	child.End(fmt.Errorf("no route"))
	parent.End(nil)
	at := time.Now()
	s.logs.Add(logs.Record{Time: at, Level: slog.LevelError, Message: "it failed\xff", Tenant: "tenant-a", Attrs: []logs.Attr{
		{Key: "plugin", Value: "test/user"}, {Key: "step", Value: "dial"}, {Key: "plugin", Value: "forged"}, {Key: "tenant", Value: "forged"}}})
	s.round()

	if len(r.bad) > 0 || len(r.metrics) != 1 || len(r.spans) != 1 || len(r.logs) != 1 {
		t.Fatalf("the receiver got %v: %d, %d and %d exports, and refused %q", r.paths, len(r.metrics), len(r.spans), len(r.logs), r.bad)
	}
	var ids []string
	for _, x := range []*resourcev1.Resource{r.metrics[0].Resource, r.spans[0].Resource, r.logs[0].Resource} {
		ids = append(ids, attrs(x.Attributes))
	}
	if !strings.HasPrefix(ids[0], "service.instance.id=") || !strings.HasSuffix(ids[0], " service.name=aiops") || ids[1] != ids[0] || ids[2] != ids[0] {
		t.Errorf("the resources are %q", ids)
	}
	for i, h := range r.seen {
		want := ""
		if r.paths[i] == "/otlp/v1/metrics" {
			want = "Bearer m"
		}
		if h.Get("Authorization") != want || h.Get("X-Scope-Orgid") != map[string]string{"Bearer m": "platform"}[want] || h.Get("X-From") != "" {
			t.Errorf("the headers of %s are %v", r.paths[i], h)
		}
	}

	ms := map[string]*metricsv1.Metric{}
	for _, m := range r.metrics[0].ScopeMetrics[0].Metrics {
		ms[m.Name] = m
	}
	sum := ms["aiops_test_calls_total"].GetSum()
	var got []string
	for _, p := range sum.GetDataPoints() {
		got = append(got, fmt.Sprintf("%s: %v", attrs(p.Attributes), p.GetAsDouble()))
		if p.StartTimeUnixNano == 0 || p.StartTimeUnixNano > uint64(at.UnixNano()) || p.TimeUnixNano <= p.StartTimeUnixNano {
			t.Errorf("a point counts from %d to %d", p.StartTimeUnixNano, p.TimeUnixNano)
		}
	}
	slices.Sort(got)
	plugin := "plugin=" + pluginOf(t, sum.GetDataPoints()[0].Attributes)
	if want := []string{plugin + " tenant=tenant-a to=db: 2", plugin + " to=db\uFFFD: 3"}; !slices.Equal(got, want) || !sum.IsMonotonic ||
		sum.AggregationTemporality != metricsv1.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE || ms["aiops_test_calls_total"].Description != "The calls." {
		t.Errorf("the counter is %v\n%q, want %q", ms["aiops_test_calls_total"], got, want)
	}
	if g := ms["aiops_test_open_files"].GetGauge().GetDataPoints(); len(g) != 1 || g[0].GetAsDouble() != 7 {
		t.Errorf("the gauge is %v", g)
	}
	if h := ms["aiops_test_call_seconds"].GetHistogram(); len(h.GetDataPoints()) != 1 || h.DataPoints[0].Count != 2 || h.DataPoints[0].GetSum() != 6 ||
		!slices.Equal(h.DataPoints[0].BucketCounts, []uint64{1, 0, 1}) || !slices.Equal(h.DataPoints[0].ExplicitBounds, []float64{1, 2}) {
		t.Errorf("the histogram is %v", h)
	}

	spans := r.spans[0].ScopeSpans[0].Spans
	if len(spans) != 2 || spans[0].Name != "child" || spans[1].Name != "parent" {
		t.Fatalf("the spans are %v", spans)
	}
	c, p := spans[0], spans[1]
	if string(c.TraceId) != string(p.TraceId) || string(c.ParentSpanId) != string(p.SpanId) || len(p.ParentSpanId) != 0 || len(p.TraceId) != 16 ||
		c.Status.GetCode() != tracev1.Status_STATUS_CODE_ERROR || c.Status.Message != "no route" || p.Status.GetCode() != tracev1.Status_STATUS_CODE_UNSET ||
		p.StartTimeUnixNano == 0 || p.EndTimeUnixNano < p.StartTimeUnixNano {
		t.Errorf("the spans are %v and %v", c, p)
	}
	if got := attrs(p.Attributes); !strings.HasPrefix(got, "plugin=") || strings.Contains(got, "forged") || !strings.HasSuffix(got, " tenant=tenant-a k=v\uFFFD") {
		t.Errorf("the attributes of the parent are %q", got)
	}

	l := r.logs[0].ScopeLogs[0].LogRecords
	if len(l) != 1 || l[0].Body.GetStringValue() != "it failed\uFFFD" || l[0].SeverityNumber != logsv1.SeverityNumber_SEVERITY_NUMBER_ERROR || l[0].SeverityText != "ERROR" ||
		l[0].TimeUnixNano != uint64(at.UnixNano()) || attrs(l[0].Attributes) != "tenant=tenant-a plugin=test/user step=dial" {
		t.Errorf("the records are %v", l)
	}
	if calls := s.dialer.Calls(); len(calls) == 0 {
		t.Error("the row reached the receiver past the dialer")
	}
	if w := s.warnings(); len(w) > 0 {
		t.Errorf("the row logged %q", w)
	}
}

func pluginOf(t *testing.T, all []*commonv1.KeyValue) string {
	for _, a := range all {
		if a.Key == "plugin" && a.Value.GetStringValue() != "" {
			return a.Value.GetStringValue()
		}
	}
	t.Fatalf("no plugin in %v", all)
	return ""
}

func TestKillSwitchExportsNothing(t *testing.T) {
	for off, want := range map[bool]int{false: 3, true: 0} {
		t.Run(fmt.Sprint(off), func(t *testing.T) {
			r, s := newReceiver(t, (*httptest.Server).Start), newSite(t, off)
			s.start(config(r.URL))
			s.exports = want
			u := s.user("user")
			u.calls.Record(t.Context(), 1, "db")
			u.span(t.Context(), "work")
			s.line("work")
			s.round()
			if st, err := s.fibers["row"].State(t.Context()); st != kernel.Active || err != nil {
				t.Errorf("the row is %s, %v; want ACTIVE", st, err)
			}
			s.dispose("row")
			if got := r.requests(); (len(got) == 0) != off || off && len(s.dialer.Calls()) > 0 {
				t.Errorf("the receiver got %q over %v", got, s.dialer.Calls())
			}
		})
	}
}

// The receiver takes each connection and never answers, and the row waits for it far longer
// than the case runs, so whatever waits for an export waits for good.
func TestAnUnreachableEndpointNeverBlocksACaller(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	for name, url := range map[string]string{"nobody answers": "http://" + silent.Addr().String(), "nobody listens": "http://127.0.0.1:1", "no address": "http://collector.example.com"} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, false)
			cfg := config(url)
			cfg["timeout"] = "1h"
			s.start(cfg)
			u := s.user("user")
			u.calls.Record(t.Context(), 1, "db")
			u.span(t.Context(), "first")
			s.line("first")
			s.idle()
			s.clk.Advance(tick)
			until(t, "each signal dials the endpoint", func() bool { return len(s.dialer.Calls()) >= 3 })

			done := make(chan struct{})
			go func() {
				defer close(done)
				for i := range 5000 {
					u.calls.Record(t.Context(), 1, "db")
					u.took.Record(t.Context(), 1)
					u.span(t.Context(), "work")
					s.line(fmt.Sprint(i))
				}
			}()
			select {
			case <-done:
			case <-time.After(wait):
				t.Fatal("a caller waits for the endpoint")
			}
			if st, err := s.fibers["row"].State(t.Context()); st != kernel.Active || err != nil {
				t.Errorf("the row is %s, %v; want ACTIVE", st, err)
			}
			start := time.Now()
			s.dispose("row") // the drain deadline of the root would mark a row that waits as leaked
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("the row unloaded after %v", d)
			}
		})
	}
}

func TestTheMetricsOfAnUnloadedFiberStop(t *testing.T) {
	r, s := newReceiver(t, (*httptest.Server).Start), newSite(t, false)
	s.start(config(r.URL))
	a, b := s.user("a"), s.user("b")
	a.calls.Record(t.Context(), 5, "db")
	b.calls.Record(t.Context(), 1, "db")
	s.round()
	first := r.points("aiops_test_calls_total")
	if len(first) != 2 || first[0].attrs == first[1].attrs {
		t.Fatalf("the points are %v; want one for each of two plugins", first)
	}
	s.dispose("a")
	b.calls.Record(t.Context(), 1, "db")
	s.round()
	left := r.points("aiops_test_calls_total")
	if len(left) != 1 || left[0].attrs != first[1].attrs || left[0].value != 2 || left[0].start != first[1].start {
		t.Errorf("after the unload the points are %v; want the one of the other plugin, from %v on", left, first[1])
	}
	s.dispose("b")
	n := len(r.requests())
	s.round()
	if got := r.points("aiops_test_calls_total"); len(r.requests()) > n && len(got) > 0 {
		t.Errorf("with no fiber left the points are %v", got)
	}
}

// A total that starts again counts from another time, or a reader takes the fall for a value.
func TestATotalThatStartsAgainNamesItsStart(t *testing.T) {
	r, s := newReceiver(t, (*httptest.Server).Start), newSite(t, false)
	s.start(config(r.URL))
	u := s.user("user")
	u.calls.Record(t.Context(), 5, "db")
	s.round()
	first := r.points("aiops_test_calls_total")
	s.dispose("metrics") // the provider starts from nothing
	s.exports = 2
	s.idle()
	s.mount("metrics", s.sources["metrics"], nil)
	s.exports = 3
	for i, n := range []float64{7, 1} {
		u.calls.Record(t.Context(), n, []string{"db", "new"}[i])
	}
	s.round()
	var again, fresh []point
	for _, p := range r.points("aiops_test_calls_total") {
		if strings.HasSuffix(p.attrs, "to=db") {
			again = append(again, p)
		} else {
			fresh = append(fresh, p)
		}
	}
	if len(first) != 1 || len(again) != 1 || len(fresh) != 1 {
		t.Fatalf("the points are %v, then %v and %v", first, again, fresh)
	}
	u.calls.Record(t.Context(), 1, "db")
	s.dispose("user") // and so does a fiber
	u = s.user("user")
	s.round()
	u.calls.Record(t.Context(), 3, "db")
	s.round()
	last := r.points("aiops_test_calls_total")
	if len(last) != 1 || last[0].value != 3 || last[0].start <= again[0].start {
		t.Errorf("the series of the new fiber is %v; want 3 from later than %v", last, again)
	}
}

func TestWhatIsNotTakenIsSentAgain(t *testing.T) {
	r, s := newReceiver(t, (*httptest.Server).Start), newSite(t, false)
	cfg := config(r.URL)
	delete(cfg, "metrics")
	s.start(cfg)
	s.exports = 2
	u := s.user("user")
	r.answer(http.StatusInternalServerError, http.StatusForbidden)
	u.span(t.Context(), "one")
	s.line("one")
	s.round()
	if a, b := r.spanNames(), r.lines(); len(a)+len(b) > 0 {
		t.Fatalf("the receiver took %q and %q", a, b)
	}
	u.span(t.Context(), "two")
	s.line("two")
	s.round()
	s.round() // with nothing new
	want := []string{"one", "two"}
	if a, b := r.spanNames(), r.lines(); !slices.Equal(a, want) || !slices.Equal(b, want) || len(r.requests()) != 4 {
		t.Errorf("the receiver took %q and %q in %q", a, b, r.requests())
	}
	// A restart in place sends nothing twice, and what is new.
	s.dispose("row")
	u.span(t.Context(), "three")
	s.line("three")
	s.mount("row", s.row, cfg)
	s.round()
	want = append(want, "three")
	if a, b := r.spanNames(), r.lines(); !slices.Equal(a, want) || !slices.Equal(b, want) {
		t.Errorf("after the restart the receiver took %q and %q", a, b)
	}
	if w := s.warnings(); len(w) != 2 || !strings.Contains(w[0], "the export of telemetry fails and is tried again") || !strings.Contains(w[0], "level=WARN") {
		t.Errorf("the row logged %q; want one warning for each signal", w)
	}
}

func TestAReceiverThatIsBusyIsAskedWhenItSays(t *testing.T) {
	for signal, path := range map[string]string{"logs": "/otlp/v1/logs", "traces": "/v1/traces"} {
		t.Run(signal, func(t *testing.T) {
			r, s := newReceiver(t, (*httptest.Server).Start), newSite(t, false)
			s.start(map[string]any{signal: map[string]any{"endpoint": r.URL + path}})
			s.exports = 1
			r.later = "7"
			r.answer(http.StatusServiceUnavailable)
			s.line("one")
			s.user("user").span(t.Context(), "one")
			var got []int
			for range 9 {
				s.idle()
				s.clk.Advance(time.Second)
				s.idle()
				got = append(got, len(r.requests()))
			}
			if want := []int{1, 1, 1, 1, 1, 1, 1, 2, 2}; !slices.Equal(got, want) {
				t.Errorf("the requests after each second are %v; want %v", got, want)
			}
			if got := append(r.lines(), r.spanNames()...); !slices.Equal(got, []string{"one"}) {
				t.Errorf("the receiver took %q", got)
			}
		})
	}
}

// The answer of a receiver that took a request and refused 3 of what it holds, for "too old":
// field 1 holds the number in field 1 and the reason in field 2.
func TestWhatAReceiverRefusesInPartIsCounted(t *testing.T) {
	r, s := newReceiver(t, (*httptest.Server).Start), newSite(t, false)
	r.reply = "\x0a\x0b\x08\x03\x12\x07too old"
	s.start(config(r.URL))
	u := s.user("user")
	u.calls.Record(t.Context(), 1, "db")
	u.span(t.Context(), "one")
	s.line("one")
	s.round()
	s.round() // nothing is sent again but the series
	if a, b := r.spanNames(), r.lines(); len(a) != 1 || len(b) != 1 {
		t.Errorf("the receiver got %q and %q", a, b)
	}
	if w := strings.Join(s.warnings(), ""); strings.Count(w, "did not take all of an export") != 3 || strings.Count(w, "too old") != 3 {
		t.Errorf("the row logged %q; want the reason once for each signal", w)
	}
	lost := map[string]float64{}
	for _, p := range r.points("aiops_telemetry_lost_total") {
		lost[p.attrs[strings.Index(p.attrs, "signal="):]] = p.value
	}
	// The last export of the series holds the count of the one before.
	if want := map[string]float64{"signal=traces": 3, "signal=logs": 3, "signal=metrics": 3}; !maps.Equal(lost, want) {
		t.Errorf("lost are %v; want %v", lost, want)
	}
}

// A receiver, or a proxy before it, may write the credential of a request into its answer. A
// warning of the row is a record that the row exports too, to a receiver that may be another's.
func TestNoWarningHoldsACredential(t *testing.T) {
	const token = `TOP"SECRET/1\YQ==`
	for form, write := range map[string]func(string) string{
		"plain": func(s string) string { return s },
		"JSON": func(s string) string {
			b, _ := json.Marshal(map[string]string{"message": s})
			return strings.NewReplacer("/", `\/`, "=", `\u003d`).Replace(string(b))
		},
	} {
		for _, status := range []int{http.StatusOK, http.StatusBadRequest, http.StatusUnauthorized, http.StatusServiceUnavailable} {
			for signal, path := range map[string]string{"metrics": "/otlp/v1/metrics", "traces": "/v1/traces", "logs": "/otlp/v1/logs"} {
				t.Run(fmt.Sprint(form, " ", status, " ", signal), func(t *testing.T) {
					s := newSite(t, false)
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
						why := write("bad credentials: " + q.Header.Get("Authorization") + ", or " + strings.TrimPrefix(q.Header.Get("Authorization"), "Bearer ") + " of " + q.Header.Get("X-Scope-OrgID"))
						if status == http.StatusOK { // refused in part
							w.Header().Set("Content-Type", "application/x-protobuf")
							why = "\x0a" + string(rune(len(why)+4)) + "\x08\x03\x12" + string(rune(len(why))) + why
						}
						w.WriteHeader(status)
						_, _ = io.WriteString(w, why)
					}))
					defer srv.Close()
					s.start(map[string]any{signal: map[string]any{"endpoint": srv.URL + path, "headers": map[string]any{"Authorization": "Bearer " + token, "X-Scope-OrgID": "1", "X-None": ""}}})
					s.exports = 1
					u := s.user("user")
					u.calls.Record(t.Context(), 1, "db")
					u.span(t.Context(), "one")
					s.line("one")
					s.round()
					w := strings.Join(s.warnings(), "")
					if !strings.Contains(w, "bad credentials: [header], or [header] of 1") || strings.Contains(w, "TOP") || strings.Contains(w, "SECRET") || strings.Contains(w, "YQ") {
						t.Errorf("the row logged %q; want the reason with no credential", w)
					}
				})
			}
		}
	}
}

// backlog holds the records that waited while a receiver was away, which are more than the fake
// keeps.
type backlog []logs.Record

func (b backlog) Since(_ context.Context, seq uint64) ([]logs.Record, error) {
	return b[min(seq, uint64(len(b))):], nil
}

// What waited goes in more than one request. Where one of them fails, the rest is sent again and
// what was taken is not.
func TestABacklogOfManyRequests(t *testing.T) {
	const n = 600
	var want []string
	var held backlog
	for i := range n {
		want = append(want, fmt.Sprint(i))
		held = append(held, logs.Record{Seq: uint64(i) + 1, Time: time.Now(), Message: want[i]})
	}
	for signal, path := range map[string]string{"logs": "/otlp/v1/logs", "traces": "/v1/traces"} {
		t.Run(signal, func(t *testing.T) {
			r, s := newReceiver(t, (*httptest.Server).Start), newSite(t, false)
			s.sources["logs"] = kernel.Define(kernel.Plugin{ID: "test/backlog", Provides: []kernel.AnyKey{logs.Key},
				Apply: func(c *kernel.Context, _ any) error { return logs.Key.Provide(c, held) }})
			s.start(map[string]any{signal: map[string]any{"endpoint": r.URL + path}})
			s.exports = 1
			if signal == "traces" {
				u := s.user("user")
				for _, name := range want {
					u.span(t.Context(), name)
				}
			}
			r.answer(http.StatusOK, http.StatusInternalServerError)
			s.round()
			if got := append(r.lines(), r.spanNames()...); len(got) == 0 || len(got) >= n || len(r.requests()) != 2 {
				t.Fatalf("%d of %d came in %d requests; want some in the first and no more after the second", len(got), n, len(r.requests()))
			}
			s.round()
			s.round() // with nothing new
			if got := append(r.lines(), r.spanNames()...); !slices.Equal(got, want) {
				t.Errorf("%d came, want each of %d once and in order", len(got), n)
			}
			if n := len(r.requests()); n > 6 {
				t.Errorf("%d requests", n)
			}
		})
	}
}

func TestAReceiverThatFailsIsAskedLessOften(t *testing.T) {
	r, s := newReceiver(t, (*httptest.Server).Start), newSite(t, false)
	s.start(map[string]any{"logs": map[string]any{"endpoint": r.URL + "/otlp/v1/logs"}})
	s.exports = 1
	r.answer(500, 500, 500)
	s.line("one")
	var got []int
	for range 9 { // seconds, of which the row asks in the first, the third and the seventh
		s.idle()
		s.clk.Advance(time.Second)
		s.idle()
		got = append(got, len(r.requests()))
	}
	if want := []int{1, 1, 2, 2, 2, 2, 3, 3, 3}; !slices.Equal(got, want) {
		t.Errorf("the requests after each second are %v; want %v", got, want)
	}
	s.clk.Advance(tick)
	s.idle()
	if got := r.lines(); !slices.Equal(got, []string{"one"}) {
		t.Errorf("the receiver took %q", got)
	}
}

func TestWhatIsLostIsCounted(t *testing.T) {
	r, s := newReceiver(t, (*httptest.Server).Start), newSite(t, false)
	s.start(config(r.URL))
	u := s.user("user")
	u.span(t.Context(), "taken")
	s.line("taken")
	s.round()
	r.answer(http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusBadRequest)
	u.span(t.Context(), "refused")
	s.line("refused")
	s.round() // each is refused for good
	for i := range logsfake.Kept + 5 {
		s.line(fmt.Sprint(i))
	}
	r.answer(http.StatusInternalServerError, http.StatusInternalServerError, http.StatusInternalServerError)
	s.round() // the gap in the records is counted with the first round that sees it
	s.round()
	s.round()
	if got := r.spanNames(); !slices.Equal(got, []string{"taken"}) {
		t.Errorf("the spans are %q", got)
	}
	if got := r.lines(); len(got) != 1+logsfake.Kept || got[1] != "5" {
		t.Errorf("%d records came, the second is %q", len(got), got[min(1, len(got)-1)])
	}
	lost := map[string]float64{}
	for _, p := range r.points("aiops_telemetry_lost_total") {
		lost[p.attrs[strings.Index(p.attrs, "signal="):]] = p.value
	}
	if lost["signal=traces"] != 1 || lost["signal=logs"] != 1+5 {
		t.Errorf("lost are %v; want 1 span and 6 records", lost)
	}
}

func TestTheLastExportFollowsTheUnload(t *testing.T) {
	r, s := newReceiver(t, (*httptest.Server).Start), newSite(t, false)
	s.start(config(r.URL))
	u := s.user("user")
	s.idle()
	u.calls.Record(t.Context(), 1, "db")
	u.span(t.Context(), "last")
	s.line("last")
	s.dispose("row")
	if a, b, c := r.spanNames(), r.lines(), r.points("aiops_test_calls_total"); len(a) != 1 || len(b) != 1 || len(c) != 1 {
		t.Errorf("the unload sent %q, %q and %v", a, b, c)
	}
	if n := s.dialer.Inventory(); len(n) > 0 {
		t.Errorf("the row left %q open", n)
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	r, s := newReceiver(t, (*httptest.Server).Start), newSite(t, false)
	s.start(map[string]any{"logs": map[string]any{"endpoint": r.URL + "/otlp/v1/logs", "headers": map[string]any{"X-Api-Key": "k"}}})
	s.exports = 1
	r.answer(http.StatusTemporaryRedirect)
	s.line("one")
	s.round()
	if got := r.requests(); len(got) != 1 {
		t.Errorf("the requests are %q", got)
	}
}

func TestTheCertificateOfTheReceiverIsChecked(t *testing.T) {
	r := newReceiver(t, func(s *httptest.Server) { s.StartTLS() })
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.Certificate().Raw}))
	for name, trust := range map[string]string{"unknown": "", "named": ca} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, false)
			target := map[string]any{"endpoint": r.URL + "/otlp/v1/logs"}
			if trust != "" {
				target["ca"] = trust
			}
			s.start(map[string]any{"logs": target})
			s.exports = 1
			s.line(name)
			s.round()
			if got := slices.Contains(r.lines(), name); got != (trust != "") {
				t.Errorf("the receiver took the record: %v", got)
			}
		})
	}
}

func TestConfigIsRefused(t *testing.T) {
	const secret = "s3cret"
	target := func(kv ...any) map[string]any {
		m := map[string]any{"endpoint": "https://collector.example.com/v1/logs"}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return map[string]any{"logs": m}
	}
	for name, cfg := range map[string]map[string]any{
		"no endpoint": {}, "a header for none": {"logs": map[string]any{"headers": map[string]any{"a": secret}}},
		"no scheme": target("endpoint", "collector.example.com/v1/logs"), "no path": target("endpoint", "https://collector.example.com/"),
		"a user": target("endpoint", "https://u:"+secret+"@collector.example.com/v1/logs"), "a query": target("endpoint", "https://collector.example.com/v1/logs?k="+secret),
		"a line end": target("headers", map[string]any{"a": secret + "\n"}), "a header name": target("headers", map[string]any{"a b": secret}),
		"no certificate": target("ca", secret), "a certificate over http": target("endpoint", "http://collector.example.com/v1/logs", "ca", secret),
		"no interval": {"interval": "0s", "logs": target()["logs"]}, "no flush": {"flush": "-1s", "logs": target()["logs"]}, "no timeout": {"timeout": "0s", "logs": target()["logs"]},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, false)
			err := s.root.Plugin(s.row, cfg).Await(t.Context())
			if err == nil || strings.Contains(err.Error(), secret) {
				t.Errorf("the row with it = %v; want an error that does not hold a value", err)
			}
		})
	}
	s := newSite(t, false)
	s.mount("row", s.row, target("headers", map[string]any{"Authorization": "Bearer " + secret}))
}
