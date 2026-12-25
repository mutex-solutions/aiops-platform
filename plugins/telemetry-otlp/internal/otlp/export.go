// SPDX-License-Identifier: Apache-2.0

// Package otlp sends what the providers of metrics, tracer and logs hold to OTLP receivers. The
// spans and the records go through the OpenTelemetry Go SDK (ADR-064 decision 18, its note on
// the exporter).
package otlp

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	logs "github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	// batch is how many spans or records one request holds. With the bound of log-export on
	// the text of a record it stays under the 4 MiB that a gateway lets through.
	batch = 256
	// lastRound bounds the export at the unload of the row, which is under the drain deadline
	// of dist/limits.yaml with room to spare.
	lastRound = 2 * time.Second
	// quiet is the time between two warnings of one signal: a warning is a record that is
	// exported too.
	quiet = time.Minute
	// longest is the most that a round waits after failures, where its own time is not more,
	// and patience the most that it waits on the word of a receiver.
	longest, patience = 30 * time.Second, 5 * time.Minute
	// maxAnswer is how much of an answer is read.
	maxAnswer = 64 << 10
	// shortest is the length of the shortest header value that a warning leaves out. A tenant id
	// such as 1 is shorter, and without its digit no status or address reads.
	shortest = 8
)

// ID is the plugin id, which is the instrumentation scope too.
const ID = "aiops/telemetry-otlp"

// Process is what outlives an activation of the row.
type Process struct {
	instance string    // the service.instance.id
	start    time.Time // before which no series began
	taken    sync.Map  // by out.key, the last span or the number of the last record that is done with
}

// New returns the state of a process that has sent nothing.
func New() *Process { return &Process{instance: instance(), start: time.Now()} }

type row struct {
	p       *Process
	clk     clock.Clock
	dial    dialer.Dialer
	log     *slog.Logger
	timeout time.Duration
	lost    metrics.Instrument
}

// Export starts the export of each signal that cfg has an endpoint for, as work of the fiber
// of c.
func (p *Process) Export(c *kernel.Context, cfg *Config) {
	r := &row{p: p, clk: clock.Key.Of(c), dial: dialer.Key.Of(c), log: kernel.LoggerKey.Of(c).For(c), timeout: cfg.Timeout,
		lost: metrics.For(c).Counter("aiops_telemetry_lost_total", "The spans, the log records and the points of series that a receiver refused, and what gave way unread.", "signal")}
	r.metrics(c, cfg)
	r.traces(c, cfg)
	r.logs(c, cfg)
}

// out is the way of one signal to its receiver. The one goroutine of its signal uses it.
type out struct {
	*row
	Target
	signal string
	client *http.Client
	hide   []*regexp.Regexp // of hider
	status int              // of the last answer to the export that runs, 0 for none
	part   partial          // what that answer took no more than in part, if it did
	after  time.Duration    // how long that answer asked to wait
	said   time.Time        // when the last warning was
}

// watch keeps what the errors of an exporter do not hold: the status of each answer, what it
// refused in part and its Retry-After.
type watch struct {
	http.RoundTripper // of dialer.Client
	o                 *out
}

func (w watch) RoundTrip(r *http.Request) (*http.Response, error) {
	w.o.status, w.o.part, w.o.after = 0, partial{}, 0
	resp, err := w.RoundTripper.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	w.o.status = resp.StatusCode
	if s, err := strconv.ParseUint(resp.Header.Get("Retry-After"), 10, 16); err == nil {
		w.o.after = min(time.Duration(s)*time.Second, patience)
	}
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 == 2 && resp.Header.Get("Content-Type") == "application/x-protobuf" {
		w.o.part = readPartial(answer)
	}
	resp.Body = io.NopCloser(bytes.NewReader(answer))
	return resp, nil
}

func (w watch) CloseIdleConnections() {
	if c, ok := w.RoundTripper.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// out returns the way of signal to t, whose connections close when the fiber of w unloads.
func (r *row) out(w *kernel.Context, signal string, t Target) *out {
	o := &out{row: r, Target: t, signal: signal, client: dialer.Client(r.dial, r.timeout), hide: hider(t.Headers)}
	if t.CA != "" {
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM([]byte(t.CA)) // Validate read it
		dialer.Trust(o.client, roots)
	}
	o.client.Transport = watch{o.client.Transport, o}
	// A redirect would take the headers, a credential among them, to another receiver.
	o.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if o.Headers == nil {
		o.Headers = map[string]string{} // nil would let the environment name some
	}
	w.Defer("connections of "+signal, func(context.Context) error { o.client.CloseIdleConnections(); return nil })
	return o
}

// hider returns what finds the values of headers in a text, for warn to take them out: some
// receivers write the credential that they refuse into the answer. Each character counts as it
// is and as a quoted text or JSON escapes it. The part after the scheme of a value is one too. A
// value of fewer than shortest characters is no credential and stays. The longest comes first,
// or a value within it would leave the rest.
func hider(headers map[string]string) (all []*regexp.Regexp) {
	var values []string
	for _, v := range headers {
		_, bare, _ := strings.Cut(strings.TrimSpace(v), " ")
		values = append(values, strings.TrimSpace(v), strings.TrimSpace(bare))
	}
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	for _, v := range values {
		if len(v) < shortest {
			break
		}
		var p strings.Builder
		for _, c := range v { // printable ASCII: check read it
			fmt.Fprintf(&p, `(?:\\*%s|\\+u00(?i:%02x))`, regexp.QuoteMeta(string(c)), c)
		}
		all = append(all, regexp.MustCompile(p.String()))
	}
	return all
}

// key names the receiver in Process.taken.
func (o *out) key() string { return o.signal + " " + o.Endpoint }

// every runs round each d, one at a time, and after each failure in a row twice as late, or as
// late as the receiver asked. It
// runs it once more when the fiber of w unloads, unless the round before that failed: a
// receiver that is away holds no unload up.
func (o *out) every(w *kernel.Context, d time.Duration, round func(context.Context) error) {
	w.Go("export of "+o.signal, func(ctx context.Context) error {
		for well, wait := true, d; ; {
			t, err := o.clk.After(w, wait)
			if err == nil {
				select {
				case <-t.C():
					err = round(ctx)
					if ctx.Err() == nil { // an export that the unload cut short says nothing of the receiver
						well = err == nil || errors.Is(err, kernel.ErrInactive)
						if well {
							wait = d
						} else {
							wait = max(d, min(2*wait, longest), o.after)
						}
					}
					continue
				case <-ctx.Done():
				}
			}
			if well {
				last, cancel := context.WithTimeout(context.WithoutCancel(ctx), lastRound)
				defer cancel()
				_ = round(last)
			}
			return nil
		}
	})
}

// send runs export, which sends n spans or records, and returns nil when they are done with:
// the receiver took them, or refused them for what they are, so that they are lost. With any
// error they are for the next round.
func (o *out) send(ctx context.Context, n int, export func(context.Context) error) error {
	o.status, o.part = 0, partial{}
	err := export(ctx)
	switch {
	case o.part != partial{}: // the exporter of the records says it in words alone
		err = o.part
	case err == nil && o.status == 0:
		err = errors.New("nothing was sent") // an exporter that was shut down says nothing of it
	}
	switch {
	case err == nil:
		return nil
	case o.status/100 == 2:
		o.lose(ctx, o.part.refused, "a receiver of telemetry did not take all of an export", err)
		return nil
	case o.status == http.StatusBadRequest, o.status == http.StatusRequestEntityTooLarge, o.status == http.StatusUnsupportedMediaType, o.status == http.StatusUnprocessableEntity:
		o.lose(ctx, uint64(n), "a receiver of telemetry refused an export for good", err)
		return nil
	}
	if ctx.Err() == nil {
		o.warn("the export of telemetry fails and is tried again", err)
	}
	return err
}

func (o *out) lose(ctx context.Context, n uint64, why string, err error) {
	o.lost.Record(ctx, float64(n), o.signal)
	o.warn(why, err)
}

// warn logs why, at most once in quiet. The text of err may hold what the receiver answered, and
// so a credential of the row, while the record goes to the receiver of the logs too.
func (o *out) warn(why string, err error) {
	now := o.clk.Now()
	if !o.said.IsZero() && now.Sub(o.said) < quiet {
		return
	}
	o.said = now
	text := err.Error()
	for _, value := range o.hide {
		text = value.ReplaceAllLiteralString(text, "[header]")
	}
	o.log.Warn(why, "signal", o.signal, "error", fmt.Sprintf("%.512s", strings.ToValidUTF8(text, "?")))
}

// partial is the answer of a receiver that took a request and refused some of what it holds.
type partial struct {
	refused uint64
	why     string
}

func (p partial) Error() string { return fmt.Sprintf("%d were refused: %s", p.refused, p.why) }

// readPartial reads the answer to an export, whose field 1 is what was refused: the number,
// field 1, and why, field 2. The Go type of the answer is in a package that this module does
// not import (tools/upstream-components.yaml, opentelemetry-proto-collector).
func readPartial(answer []byte) (p partial) {
	field := func(b []byte, want protowire.Number) (text []byte, n uint64) {
		for len(b) > 0 {
			num, typ, size := protowire.ConsumeTag(b)
			if size < 0 {
				return nil, 0
			}
			end := protowire.ConsumeFieldValue(num, typ, b[size:])
			switch {
			case end < 0:
				return nil, 0
			case num == want && typ == protowire.BytesType:
				text, _ = protowire.ConsumeBytes(b[size:])
			case num == want && typ == protowire.VarintType:
				n, _ = protowire.ConsumeVarint(b[size:])
			}
			b = b[size+end:]
		}
		return text, n
	}
	in, _ := field(answer, 1)
	_, p.refused = field(in, 1)
	why, _ := field(in, 2)
	p.why = string(why)
	return p
}

// post sends m, whose bytes are those of an export request of its signal. It stands in for the
// HTTP client of the SDK, which registers a compressor with gRPC for the whole process
// (ADR-064 decision 18, its note on the exporter).
func (o *out) post(ctx context.Context, m proto.Message) error {
	raw, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	var body bytes.Buffer // to which no write fails
	z := gzip.NewWriter(&body)
	_, _ = z.Write(raw)
	_ = z.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.Endpoint, &body)
	if err != nil {
		return err
	}
	for k, v := range o.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set("Content-Encoding", "gzip")
	resp, err := o.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		answer, _ := io.ReadAll(resp.Body) // watch has read it
		return fmt.Errorf("%s: %q", resp.Status, answer)
	}
	return nil
}

// upload is the client of the exporter of spans.
type upload struct{ o *out }

func (upload) Start(context.Context) error { return nil }
func (upload) Stop(context.Context) error  { return nil }
func (u upload) UploadTraces(ctx context.Context, all []*tracev1.ResourceSpans) error {
	return u.o.post(ctx, &tracev1.TracesData{ResourceSpans: all})
}

func (r *row) metrics(c *kernel.Context, cfg *Config) {
	if cfg.Metrics.Endpoint == "" {
		return
	}
	c.When([]kernel.Dep{kernel.Need(metrics.Key)}, func(w *kernel.Context) error {
		o := r.out(w, "metrics", cfg.Metrics)
		src, s := metrics.Key.Of(w), &series{next: r.p.start}
		o.every(w, cfg.Interval, func(ctx context.Context) error {
			all, err := src.Gather(ctx)
			if err != nil || len(all) == 0 {
				return err
			}
			data := s.data(r.p.instance, all, r.clk.Now())
			return o.send(ctx, 0, func(ctx context.Context) error { return o.post(ctx, data) })
		})
		return nil
	})
}

// spanID names a span.
type spanID struct {
	trace [16]byte
	span  [8]byte
}

var errTurn = errors.New("more of them came between two exports than the provider keeps")

func (r *row) traces(c *kernel.Context, cfg *Config) {
	if cfg.Traces.Endpoint == "" {
		return
	}
	c.When([]kernel.Dep{kernel.Need(tracer.Key)}, func(w *kernel.Context) error {
		o := r.out(w, "traces", cfg.Traces)
		exp, err := otlptrace.New(w.Std(), upload{o})
		if err != nil {
			return err
		}
		w.Defer("exporter of traces", exp.Shutdown)
		src, first := tracer.Key.Of(w), true
		o.every(w, cfg.Flush, func(ctx context.Context) error {
			all, err := src.Finished(ctx)
			if err != nil {
				return err
			}
			// Where the last span is gone, all are new: they made a full turn of what the
			// provider keeps, or it started again, which is the first round of this fiber.
			last, known := r.p.taken.Load(o.key())
			i := slices.IndexFunc(all, func(s tracer.SpanData) bool { return known && last == any(spanID{s.Trace, s.Span}) })
			if i < 0 && known && !first {
				o.warn("spans are lost", errTurn) // how many, nobody knows
			}
			first = false
			for part := range slices.Chunk(all[i+1:], batch) {
				if err := o.send(ctx, len(part), func(ctx context.Context) error { return exp.ExportSpans(ctx, spansOf(r.p.instance, part)) }); err != nil {
					return err
				}
				end := part[len(part)-1]
				r.p.taken.Store(o.key(), spanID{end.Trace, end.Span})
			}
			return nil
		})
		return nil
	})
}

func (r *row) logs(c *kernel.Context, cfg *Config) {
	if cfg.Logs.Endpoint == "" {
		return
	}
	c.When([]kernel.Dep{kernel.Need(logs.Key)}, func(w *kernel.Context) error {
		o := r.out(w, "logs", cfg.Logs)
		exp, err := otlploghttp.New(w.Std(), otlploghttp.WithEndpointURL(o.Endpoint), otlploghttp.WithHeaders(o.Headers), otlploghttp.WithHTTPClient(o.client),
			otlploghttp.WithCompression(otlploghttp.GzipCompression), otlploghttp.WithRetry(otlploghttp.RetryConfig{})) // every asks again
		if err != nil {
			return err
		}
		w.Defer("exporter of logs", exp.Shutdown)
		src := logs.Key.Of(w)
		o.every(w, cfg.Flush, func(ctx context.Context) error {
			v, _ := r.p.taken.Load(o.key())
			last, _ := v.(uint64)
			all, err := src.Since(ctx, last)
			if err != nil || len(all) == 0 {
				return err
			}
			if n := all[0].Seq - last - 1; n > 0 {
				o.lose(ctx, n, "log records are lost", errTurn)
				r.p.taken.Store(o.key(), all[0].Seq-1) // they are counted once, whatever comes of the rest
			}
			for part := range slices.Chunk(all, batch) {
				if err := o.send(ctx, len(part), func(ctx context.Context) error { return exp.Export(ctx, recordsOf(r.p.instance, part)) }); err != nil {
					return err
				}
				r.p.taken.Store(o.key(), part[len(part)-1].Seq)
			}
			return nil
		})
		return nil
	})
}
