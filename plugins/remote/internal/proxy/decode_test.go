// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"bytes"
	"runtime"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"

	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
)

// in wraps b in the fields of path, the innermost last.
func in(b []byte, path ...protowire.Number) []byte {
	for i := len(path) - 1; i >= 0; i-- {
		b = protowire.AppendBytes(protowire.AppendTag(nil, path[i], protowire.BytesType), b)
	}
	return b
}

// A frame of 4 MiB holds two million empty messages of OTLP, each of which has a hundred
// bytes or two once it is decoded. The proxy decodes the records in the bounds alone, and
// counts every other one, also a message without the record that belongs in it (ADR-041
// decision 35, its addition of 2026-12-23; ADR-064 decision 39).
func TestAnExportIsDecodedInItsBounds(t *testing.T) {
	const size, kept = 4<<20 - 4096, 1000
	empty := func(num protowire.Number) []byte { return bytes.Repeat(in(nil, num), size/2) }
	for _, c := range []struct {
		name    string
		data    []byte
		send    func(*peer, testing.TB, []byte) int
		records int    // of data, each of which is dropped
		reason  string // of the first ones
	}{
		{"points", in(empty(1), 1, 2, 2, 9), (*peer).metrics, size / 2, "form"},
		{"resources", empty(1), (*peer).metrics, size / 2, "form"},
		{"metrics with no point", in(bytes.Repeat(in(nil, 2, 5), size/4), 1, 2), (*peer).metrics, size / 4, "form"},
		{"resources of spans", empty(1), (*peer).spans, size / 2, "form"},
		{"spans", in(empty(2), 1, 2), (*peer).spans, size / 2, "form"},
		{"events of a span", in(empty(11), 1, 2, 2), (*peer).spans, 1, "form"},
		{"attributes of a span", in(empty(9), 1, 2, 2), (*peer).spans, 1, "keys"},
		{"attributes of a resource", in(empty(1), 1, 1), (*peer).metrics, 1, "form"},
		{"log records", in(empty(2), 1, 2), (*peer).logs, size / 2, "form"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newTelemetry(t)
			w.timings = kernelside.Timings{} // of the release: a frame takes its time
			first := min(c.records, kept)
			counted := func(reason string) int { return int(max(w.value("aiops_remote_dropped_total", "reason", reason), 0)) }
			var before, after runtime.MemStats
			w.run(metrics.Bounds{}, func(p *peer) {
				runtime.ReadMemStats(&before)
				if n := c.send(p, t, c.data); n >= 0 && n != c.records {
					t.Errorf("the export dropped %d records, want %d", n, c.records)
				}
			})
			until(t, "the drops are not counted under "+c.reason, func() bool { return counted(c.reason) == first && counted("records") == c.records-first })
			runtime.ReadMemStats(&after)
			// The frame itself is copied some times on its way, by the two sides of the case.
			got := (after.TotalAlloc - before.TotalAlloc) >> 20
			if t.Logf("the export allocated %d MiB", got); got > 48 {
				t.Errorf("one export of 4 MiB allocated %d MiB, want 48 at most", got)
			}
		})
	}
}

// The fields of a line are the kernel's: an attribute of the instance with the name of one
// stands beside it under another name.
func TestALineKeepsItsFields(t *testing.T) {
	w := newTelemetry(t)
	w.run(metrics.Bounds{}, func(p *peer) {
		p.logs(t, logsData(line(9, "from the instance", "time", "2020-01-01T00:00:00Z", "level", "ERROR", "msg", "another text", "source", "x.go:1", "op", "a")))
	})
	const want = ` level=INFO msg="from the instance" plugin=acme/echo remote.time=2020-01-01T00:00:00Z remote.level=ERROR remote.msg="another text" remote.source=x.go:1 op=a`
	until(t, "the line of the instance is not in the log", func() bool { return strings.Contains(w.logs.String(), "from the instance") })
	if !strings.Contains(w.logs.String(), want) {
		t.Errorf("the log has no line with%s:\n%s", want, w.logs)
	}
}
