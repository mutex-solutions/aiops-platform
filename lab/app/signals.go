// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The levels of a line, as OTLP numbers them.
const (
	levelInfo  = 9
	levelWarn  = 13
	levelError = 17
)

var levels = map[int]string{levelInfo: "INFO", levelWarn: "WARN", levelError: "ERROR"}

// signals is what a process tells of itself: lines, spans, and sums that only grow, by OTLP over HTTP in
// its JSON form.
//
// ponytail: an answer of the collector that is no 2xx loses that round of lines and spans. A queue when a
// site misses them.
type signals struct {
	url      string // of the collector, "" for none
	resource map[string]any
	out      io.Writer
	started  time.Time

	mu    sync.Mutex
	lines []any
	spans []any
	sums  map[string]*sum
	lost  bool // the collector did not take the last round
}

type sum struct {
	name   string
	labels map[string]string
	value  float64
	gauge  bool
}

func newSignals(role string, env func(string) string, out io.Writer) *signals {
	id := make([]byte, 8)
	_, _ = rand.Read(id) // it never fails
	s := &signals{url: strings.TrimRight(env("OTEL_EXPORTER_OTLP_ENDPOINT"), "/"), out: out, started: time.Now(), sums: map[string]*sum{}}
	name := env("OTEL_SERVICE_NAME")
	if name == "" {
		name = role
	}
	of := map[string]string{"service.name": name, "service.instance.id": hex.EncodeToString(id)}
	for pair := range strings.SplitSeq(env("OTEL_RESOURCE_ATTRIBUTES"), ",") {
		if k, v, ok := strings.Cut(pair, "="); ok {
			of[k] = v
		}
	}
	s.resource = map[string]any{"attributes": attributes(of)}
	return s
}

func attributes(of map[string]string) []any {
	out := []any{}
	for _, k := range slices.Sorted(maps.Keys(of)) {
		out = append(out, map[string]any{"key": k, "value": map[string]any{"stringValue": of[k]}})
	}
	return out
}

func nanos(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }

// log writes a line, to standard output and to the collector.
func (s *signals) log(level int, text string) { s.logOf(span{}, level, text) }

func (s *signals) logOf(of span, level int, text string) {
	now := time.Now()
	line, _ := json.Marshal(map[string]any{"time": now.UTC().Format(time.RFC3339Nano), "level": levels[level], "msg": text})
	rec := map[string]any{"timeUnixNano": nanos(now), "severityNumber": level, "severityText": levels[level], "body": map[string]any{"stringValue": text}}
	if of.trace != "" {
		rec["traceId"], rec["spanId"] = of.trace, of.id
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "%s\n", line)
	s.lines = append(s.lines, rec)
}

// add counts, and set says how much there is of something now.
func (s *signals) add(name string, n float64, labels map[string]string) {
	s.count(name, n, labels, false)
}
func (s *signals) set(name string, n float64) { s.count(name, n, nil, true) }

func (s *signals) count(name string, n float64, labels map[string]string, gauge bool) {
	key := fmt.Sprint(name, labels) // a map prints in the order of its keys
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sums[key] == nil {
		s.sums[key] = &sum{name: name, labels: labels, gauge: gauge}
	}
	if s.sums[key].gauge = gauge; gauge {
		s.sums[key].value = n
	} else {
		s.sums[key].value += n
	}
}

// span is one step of a request, in the terms of the header traceparent.
type span struct {
	trace, id, parent, name string
	kind                    int // 2 of a server, 3 of a client
	from                    time.Time
}

func (s *signals) begin(name string, kind int, parent string) span {
	id := make([]byte, 24)
	_, _ = rand.Read(id)
	x := span{trace: hex.EncodeToString(id[:16]), id: hex.EncodeToString(id[16:]), name: name, kind: kind, from: time.Now()}
	if p := strings.Split(parent, "-"); len(p) == 4 && len(p[1]) == 32 && len(p[2]) == 16 {
		x.trace, x.parent = p[1], p[2]
	}
	return x
}

func (x span) header() string { return "00-" + x.trace + "-" + x.id + "-01" }

func (s *signals) end(x span, err error) {
	rec := map[string]any{"traceId": x.trace, "spanId": x.id, "parentSpanId": x.parent, "name": x.name, "kind": x.kind, "startTimeUnixNano": nanos(x.from), "endTimeUnixNano": nanos(time.Now())}
	if err != nil {
		rec["status"] = map[string]any{"code": 2, "message": err.Error()}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spans = append(s.spans, rec)
}

// tell sends what there is every ten seconds, and once more when ctx ends.
func (s *signals) tell(ctx context.Context) {
	every(ctx, 10*time.Second, func() { s.flush(ctx) })
	last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	s.flush(last)
}

func (s *signals) flush(ctx context.Context) {
	s.mu.Lock()
	lines, spans, now := s.lines, s.spans, nanos(time.Now())
	s.lines, s.spans = nil, nil
	var metrics []any
	for _, key := range slices.Sorted(maps.Keys(s.sums)) {
		m := s.sums[key]
		points := []any{map[string]any{"asDouble": m.value, "timeUnixNano": now, "startTimeUnixNano": nanos(s.started), "attributes": attributes(m.labels)}}
		if m.gauge {
			metrics = append(metrics, map[string]any{"name": m.name, "gauge": map[string]any{"dataPoints": points}})
		} else {
			metrics = append(metrics, map[string]any{"name": m.name, "sum": map[string]any{"aggregationTemporality": 2, "isMonotonic": true, "dataPoints": points}})
		}
	}
	s.mu.Unlock()
	if s.url == "" {
		return
	}
	scope := map[string]any{"name": "shop"}
	bad := error(nil)
	for _, x := range []struct {
		path, whole, part, list string
		of                      []any
	}{{"/v1/logs", "resourceLogs", "scopeLogs", "logRecords", lines}, {"/v1/traces", "resourceSpans", "scopeSpans", "spans", spans}, {"/v1/metrics", "resourceMetrics", "scopeMetrics", "metrics", metrics}} {
		if len(x.of) == 0 {
			continue
		}
		if err := s.post(ctx, x.path, map[string]any{x.whole: []any{map[string]any{"resource": s.resource, x.part: []any{map[string]any{"scope": scope, x.list: x.of}}}}}); err != nil {
			bad = err
		}
	}
	s.mu.Lock()
	was := s.lost
	s.lost = bad != nil
	s.mu.Unlock()
	if bad != nil && !was {
		s.log(levelWarn, "the collector does not take what the shop tells: "+bad.Error())
	}
}

func (s *signals) post(ctx context.Context, path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("it answers %s", res.Status)
	}
	return nil
}
