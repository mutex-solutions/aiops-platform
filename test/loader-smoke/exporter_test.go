// SPDX-License-Identifier: Apache-2.0

package loadersmoke

import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	telemetryprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/telemetry-probe"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

// exporterRows adds what the exporter reads and reaches its receivers through. %s is the
// address of the receiver.
const exporterRows = telemetryRows + `    - {id: log-export, plugin: aiops/log-export, roles: [api]}
    - {id: dialer-guarded, plugin: aiops/dialer-guarded, roles: [api]}
    - id: telemetry-otlp
      plugin: aiops/telemetry-otlp
      roles: [api]
      config:
        interval: 50ms
        flush: 50ms
        metrics: {endpoint: "%[1]s/v1/metrics"}
        traces: {endpoint: "%[1]s/v1/traces"}
        logs: {endpoint: "%[1]s/v1/logs"}
`

// The rows of the exporter on the built binary: the series and the spans of a plugin, and a
// record of the kernel's logger, reach a receiver. A string stands in a protobuf message as it
// is, so the test reads no OTLP. With the receiver gone the row stays ACTIVE and the plugins
// run on, and with the kill switch nothing arrives (ADR-064 decision 18).
func TestTelemetryReachesAReceiver(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the test binary")
	}
	bin := build(t)
	run := func(t *testing.T, env []string) (p *process, got func(path string) string, gone func()) {
		var mu sync.Mutex
		bodies := map[string]string{}
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body []byte
			z, err := gzip.NewReader(r.Body)
			if err == nil {
				body, err = io.ReadAll(z)
			}
			mu.Lock()
			defer mu.Unlock()
			if first := bodies[r.URL.Path] == ""; err != nil {
				w.WriteHeader(http.StatusBadRequest)
			} else if bodies[r.URL.Path] += string(body); first && r.URL.Path == "/v1/traces" {
				w.WriteHeader(http.StatusForbidden) // so the row logs a warning, which is the record
			}
		}))
		t.Cleanup(s.Close)
		at := filepath.Join(t.TempDir(), "exporter.yml")
		if err := os.WriteFile(at, fmt.Appendf(nil, exporterRows, s.URL), 0o644); err != nil {
			t.Fatal(err)
		}
		return start(t, bin, env, at), func(path string) string { mu.Lock(); defer mu.Unlock(); return bodies[path] }, s.Close
	}
	active := func(s teststate.State) bool {
		return s.Ready && rowState(s, "telemetry-otlp") == "ACTIVE" && rowState(s, "log-export") == "ACTIVE" && rowState(s, "telemetry") == "ACTIVE"
	}
	t.Run("a receiver", func(t *testing.T) {
		p, got, gone := run(t, nil)
		p.waitState(active)
		for path, want := range map[string][]string{"/v1/metrics": {telemetryprobe.Writes, telemetryprobe.ID}, "/v1/traces": {"round", telemetryprobe.ID},
			"/v1/logs": {"the export of telemetry fails and is tried again", "aiops/telemetry-otlp"}} {
			for _, text := range want {
				for end := time.Now().Add(30 * time.Second); !strings.Contains(got(path), text); time.Sleep(5 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatalf("%s got no %q; stderr:\n%s", path, text, p.stderr.String())
					}
				}
			}
		}
		if !strings.Contains(p.stderr.String(), "the export of telemetry fails and is tried again") {
			t.Error("the record is not on the standard error stream of the process")
		}
		gone()
		before := p.probes(func(s telemetryprobe.State) bool { return s.Writes > 0 }).Writes
		p.probes(func(s telemetryprobe.State) bool { return s.Writes > before+25 && s.Error == "" })
		p.waitState(active)
		p.stop()
	})
	t.Run("the kill switch", func(t *testing.T) {
		p, got, _ := run(t, []string{"AIOPS_TELEMETRY_DISABLED=1"})
		p.waitState(active)
		p.probes(func(s telemetryprobe.State) bool { return s.Writes >= 25 })
		p.stop()
		for _, path := range []string{"/v1/metrics", "/v1/traces", "/v1/logs"} {
			if body := got(path); body != "" {
				t.Errorf("%s got %d bytes", path, len(body))
			}
		}
	})
}
