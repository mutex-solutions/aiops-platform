// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// recorder stands in for the four stores behind the gateway where there is no container runtime:
// it answers what the kernel and the writers of the agent ask, and writes down what reaches it
// (ADR-068, "Exit, made checkable", X3). It keeps no body.
type recorder struct {
	testing.TB
	srv map[string]*httptest.Server // a store to its server

	mu       sync.Mutex
	requests []request
	outputs  map[output]int         // what each pipeline wrote, by its labels
	numbered map[string][]arrival   // a signal to the numbers that came, in order
	samples  map[string][]time.Time // the times of the samples of one series of each scrape
	refuse   map[string]bool        // the paths whose next write is answered 503
	owed     map[string][32]byte    // a path to the SHA-256 of the write that was
}

// request is what a store saw of one call.
type request struct {
	at          time.Time
	store, path string
	tenant      []string // each value of the tenant header
	token       bool     // an Authorization header arrived
}

// output is one stream of an agent: a signal with the labels that name where it is from.
type output struct{ signal, name, collector, host, hostID string }

// arrival is one numbered write of a test.
type arrival struct {
	at time.Time
	n  int
}

// newRecorder starts the stores: traces has the two addresses that its container has.
func newRecorder(t testing.TB) *recorder {
	r := &recorder{TB: t, srv: map[string]*httptest.Server{}, outputs: map[output]int{}, numbered: map[string][]arrival{}, samples: map[string][]time.Time{}, refuse: map[string]bool{}, owed: map[string][32]byte{}}
	for _, store := range []string{"metrics-store", "logs-store", "traces-store", "traces-store.distributor", "profiles-store"} {
		r.srv[store] = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { r.serve(store, w, q) }))
		t.Cleanup(r.srv[store].Close)
	}
	return r
}

func (r *recorder) serve(store string, w http.ResponseWriter, q *http.Request) {
	body, err := io.ReadAll(q.Body)
	if err != nil {
		return // the gateway left
	}
	seen, sum := request{time.Now(), store, q.URL.Path, q.Header.Values("X-Scope-OrgID"), q.Header.Get("Authorization") != ""}, sha256.Sum256(body)
	r.mu.Lock()
	r.requests = append(r.requests, seen)
	no := r.refuse[seen.path] && !strings.HasPrefix(q.Header.Get("Content-Type"), "text/plain")
	if no {
		r.refuse[seen.path], r.owed[seen.path] = false, sum
	} else if r.owed[seen.path] == sum {
		delete(r.owed, seen.path)
	}
	r.mu.Unlock()
	if no {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if q.Header.Get("Content-Encoding") == "gzip" {
		z, err := gzip.NewReader(bytes.NewReader(body))
		if err == nil {
			body, err = io.ReadAll(z)
		}
		if err != nil {
			r.Errorf("%s %s: a body that is no gzip: %v", store, q.URL.Path, err)
			return
		}
	}
	read := map[string]func([]byte) error{
		"/api/v1/push": r.remoteWrite, "/loki/api/v1/push": r.lines, "/push.v1.PusherService/Push": r.profiles,
		"/v1/traces": r.otlp("spans"), "/otlp/v1/metrics": r.otlp("app metrics"), "/otlp/v1/logs": r.otlp("app logs"),
	}[q.URL.Path]
	switch {
	case read == nil: // what stack-provisioning asks (04 section 4.1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "[]")
	case strings.HasPrefix(q.Header.Get("Content-Type"), "text/plain"): // a write of the test itself
		if n, err := strconv.Atoi(string(body)); err == nil {
			r.count("direct", n)
		}
	default:
		if err := read(body); err != nil {
			r.Errorf("%s %s: a write that cannot be read: %v", store, q.URL.Path, err)
		}
		if strings.Contains(q.Header.Get("Content-Type"), "proto") {
			w.Header().Set("Content-Type", q.Header.Get("Content-Type"))
		}
	}
}

func (r *recorder) count(signal string, n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.numbered[signal] = append(r.numbered[signal], arrival{time.Now(), n})
}

func (r *recorder) saw(signal, name string, labels map[string]string) {
	o := output{signal, name, labels["fleet_collector_id"], labels["host_name"] + labels["host.name"], labels["host_id"] + labels["host.id"]}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.outputs[o]++
}

// message reads the fields of a protocol buffer: a field of bytes, or a number of a varint or of
// eight bytes. The walk is written out here since the modules that hold these messages are linked
// for the exporter and the agent API alone (tools/upstream-components.yaml).
func message(b []byte, field func(n int, text []byte, number uint64) error) error {
	for len(b) > 0 {
		tag, k := binary.Uvarint(b)
		if k <= 0 {
			return errors.New("no tag")
		}
		b = b[k:]
		var text []byte
		var number uint64
		switch tag & 7 {
		case 0:
			if number, k = binary.Uvarint(b); k <= 0 {
				return errors.New("no varint")
			}
			b = b[k:]
		case 1:
			if len(b) < 8 {
				return errors.New("no fixed64")
			}
			number, b = binary.LittleEndian.Uint64(b), b[8:]
		case 2:
			n, k := binary.Uvarint(b)
			if k <= 0 || n > uint64(len(b)-k) {
				return errors.New("no bytes")
			}
			text, b = b[k:k+int(n)], b[k+int(n):]
		case 5:
			if len(b) < 4 {
				return errors.New("no fixed32")
			}
			number, b = uint64(binary.LittleEndian.Uint32(b)), b[4:]
		default:
			return fmt.Errorf("the wire type %d", tag&7)
		}
		if err := field(int(tag>>3), text, number); err != nil {
			return err
		}
	}
	return nil
}

// pair reads the two strings of a label, a key and a value.
func pair(b []byte) (k, v string, err error) {
	err = message(b, func(n int, text []byte, _ uint64) error {
		if n == 1 {
			k = string(text)
		} else {
			v = string(text)
		}
		return nil
	})
	return k, v, err
}

// unsnap undoes the block form of snappy, in which the writers of metrics and logs send.
func unsnap(b []byte) ([]byte, error) {
	size, k := binary.Uvarint(b)
	if k <= 0 || size > 64<<20 {
		return nil, errors.New("no snappy block")
	}
	out := make([]byte, 0, size)
	for b = b[k:]; len(b) > 0; {
		tag := b[0]
		b = b[1:]
		length, extra := int(tag>>2)+1, 0
		switch tag & 3 {
		case 0:
			if length > 60 {
				extra = length - 60
			}
		case 1:
			length, extra = int(tag>>2)&7+4, 1
		case 2:
			extra = 2
		case 3:
			extra = 4
		}
		if len(b) < extra {
			return nil, errors.New("a snappy block that is cut")
		}
		var rest [8]byte
		copy(rest[:], b[:extra])
		number := int(binary.LittleEndian.Uint64(rest[:]))
		b = b[extra:]
		if tag&3 == 0 {
			if extra > 0 {
				length = number + 1
			}
			if length > len(b) {
				return nil, errors.New("a snappy literal that is cut")
			}
			out, b = append(out, b[:length]...), b[length:]
			continue
		}
		if tag&3 == 1 {
			number |= int(tag>>5) << 8
		}
		if number == 0 || number > len(out) {
			return nil, errors.New("a snappy copy of nothing")
		}
		for range length { // one byte after another: a copy may reach into itself
			out = append(out, out[len(out)-number])
		}
	}
	return out, nil
}

// remoteWrite reads a push of the metrics writer.
func (r *recorder) remoteWrite(b []byte) error {
	b, err := unsnap(b)
	if err != nil {
		return err
	}
	return message(b, func(n int, series []byte, _ uint64) error {
		if n != 1 {
			return nil
		}
		labels, times := map[string]string{}, []time.Time(nil)
		err := message(series, func(n int, text []byte, _ uint64) error {
			switch n {
			case 1:
				k, v, err := pair(text)
				labels[k] = v
				return err
			case 2:
				return message(text, func(n int, _ []byte, number uint64) error {
					if n == 2 {
						times = append(times, time.UnixMilli(int64(number)))
					}
					return nil
				})
			}
			return nil
		})
		r.saw("metrics", labels["__name__"], labels)
		if name := labels["__name__"]; name == "up" || strings.HasSuffix(name, "_build_info") {
			r.mu.Lock()
			r.samples[name+" "+labels["job"]] = append(r.samples[name+" "+labels["job"]], times...)
			r.mu.Unlock()
		}
		return err
	})
}

// lines reads a push of the logs writer.
func (r *recorder) lines(b []byte) error {
	b, err := unsnap(b)
	if err != nil {
		return err
	}
	return message(b, func(n int, stream []byte, _ uint64) error {
		if n != 1 {
			return nil
		}
		var labels map[string]string
		return message(stream, func(n int, text []byte, _ uint64) (err error) {
			if n == 1 {
				if labels, err = selector(string(text)); err == nil {
					r.saw("logs", labels["filename"]+labels["job"], labels)
				}
				return err
			}
			return message(text, func(n int, line []byte, _ uint64) error {
				if n == 2 {
					r.number("lines", string(line))
				}
				return nil
			})
		})
	})
}

// selector reads the labels of a stream, {a="b", c="d"}.
func selector(s string) (map[string]string, error) {
	out := map[string]string{}
	s = strings.TrimSuffix(strings.TrimPrefix(s, "{"), "}")
	for s != "" {
		k, rest, ok := strings.Cut(s, "=")
		quoted, err := strconv.QuotedPrefix(rest)
		if !ok || err != nil {
			return nil, fmt.Errorf("the labels %q", s)
		}
		out[strings.TrimSpace(k)], _ = strconv.Unquote(quoted)
		s = strings.TrimPrefix(rest[len(quoted):], ",")
	}
	return out, nil
}

// number counts what ends in the number of a write of the test, as "w17 41".
func (r *recorder) number(signal, text string) {
	if rest, ok := strings.CutPrefix(text, mark); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(rest)); err == nil {
			r.count(signal, n)
		}
	}
}

// mark begins each numbered write of the tests.
const mark = "aiops-exit "

// profiles reads a push of the profiles writer.
func (r *recorder) profiles(b []byte) error {
	return message(b, func(n int, series []byte, _ uint64) error {
		labels := map[string]string{}
		err := message(series, func(n int, text []byte, _ uint64) error {
			if n != 1 {
				return nil
			}
			k, v, err := pair(text)
			labels[k] = v
			return err
		})
		r.saw("profiles", labels["service_name"], labels)
		return err
	})
}

// otlp reads an export of one signal: resources, each with its attributes and its scopes, whose
// items have what is numbered at another place for each signal.
func (r *recorder) otlp(signal string) func([]byte) error {
	return func(b []byte) error {
		return message(b, func(_ int, resource []byte, _ uint64) error {
			attributes := map[string]string{}
			return message(resource, func(n int, part []byte, _ uint64) error {
				if n == 1 {
					err := message(part, func(n int, kv []byte, _ uint64) error {
						if n != 1 {
							return nil
						}
						k, v, err := pair(kv)
						attributes[k] = text([]byte(v))
						return err
					})
					r.saw(signal, attributes["service.name"], attributes)
					return err
				}
				return message(part, func(n int, item []byte, _ uint64) error {
					if n != 2 {
						return nil
					}
					return r.item(signal, item)
				})
			})
		})
	}
}

// text is the string of an AnyValue, empty for another kind of value.
func text(b []byte) (out string) {
	_ = message(b, func(n int, s []byte, _ uint64) error {
		if n == 1 {
			out = string(s)
		}
		return nil
	})
	return out
}

func (r *recorder) item(signal string, item []byte) error {
	return message(item, func(n int, part []byte, _ uint64) error {
		switch {
		case signal == "spans" && n == 5: // Span.name
			r.number(signal, string(part))
		case signal == "app logs" && n == 5: // LogRecord.body
			r.number(signal, text(part))
		case signal == "app metrics" && n == 5: // Metric.gauge
			return message(part, func(_ int, point []byte, _ uint64) error {
				return message(point, func(n int, _ []byte, number uint64) error {
					if n == 4 { // NumberDataPoint.as_double
						r.count(signal, int(math.Float64frombits(number)))
					}
					return nil
				})
			})
		}
		return nil
	})
}

// got returns the numbers of a signal that arrived, each once.
func (r *recorder) got(signal string) map[int]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[int]bool{}
	for _, a := range r.numbered[signal] {
		out[a.n] = true
	}
	return out
}

// missing returns the numbers from first to last that did not arrive.
func (r *recorder) missing(signal string, first, last int) (out []int) {
	got := r.got(signal)
	for n := first; n <= last; n++ {
		if !got[n] {
			out = append(out, n)
		}
	}
	return out
}

// written returns the outputs of the agents so far.
func (r *recorder) written() map[output]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.outputs)
}

// waits returns the paths whose next write is still to come, or whose refused write is.
func (r *recorder) waits() (out []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for path := range writes {
		if _, owed := r.owed[path]; owed || r.refuse[path] {
			out = append(out, path)
		}
	}
	return out
}

func (r *recorder) calls() []request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.requests)
}

// gaps returns the longest time between two samples of each series that is kept.
func (r *recorder) gaps() map[string]time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]time.Duration{}
	for name, times := range r.samples {
		sorted := slices.SortedFunc(slices.Values(times), time.Time.Compare)
		for i := 1; i < len(sorted); i++ {
			out[name] = max(out[name], sorted[i].Sub(sorted[i-1]))
		}
	}
	return out
}

// send has an application on the host send one span, one line and one number over OTLP, as an SDK
// with the resource attributes does.
func send(base string, n int, resource map[string]string) error {
	var attributes []any
	for _, k := range slices.Sorted(maps.Keys(resource)) {
		attributes = append(attributes, map[string]any{"key": k, "value": map[string]any{"stringValue": resource[k]}})
	}
	at, name := strconv.FormatInt(time.Now().UnixNano(), 10), mark+strconv.Itoa(n)
	of := map[string]any{"attributes": attributes}
	id := fmt.Sprintf("%032x", n+1)
	var errs []error
	for path, body := range map[string]any{
		"traces": map[string]any{"resourceSpans": []any{map[string]any{"resource": of, "scopeSpans": []any{map[string]any{"spans": []any{
			map[string]any{"traceId": id, "spanId": id[16:], "name": name, "kind": 1, "startTimeUnixNano": at, "endTimeUnixNano": at}}}}}}},
		"logs": map[string]any{"resourceLogs": []any{map[string]any{"resource": of, "scopeLogs": []any{map[string]any{"logRecords": []any{
			map[string]any{"timeUnixNano": at, "body": map[string]any{"stringValue": name}}}}}}}},
		"metrics": map[string]any{"resourceMetrics": []any{map[string]any{"resource": of, "scopeMetrics": []any{map[string]any{"metrics": []any{
			map[string]any{"name": "aiops_exit_number", "gauge": map[string]any{"dataPoints": []any{map[string]any{"timeUnixNano": at, "asDouble": n}}}}}}}}}},
	} {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		res, err := http.Post(base+"/v1/"+path, "application/json", bytes.NewReader(b))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			errs = append(errs, fmt.Errorf("the receiver answers %d to %s", res.StatusCode, path))
		}
	}
	return errors.Join(errs...)
}
