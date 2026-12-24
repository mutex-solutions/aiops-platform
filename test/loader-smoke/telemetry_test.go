// SPDX-License-Identifier: Apache-2.0

package loadersmoke

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	telemetryprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/telemetry-probe"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

// telemetryRows adds the provider and its consumer to the smoke profile. The consumer comes
// first, and needs no provider.
const telemetryRows = `- insert:
    - {id: telemetry-probe, plugin: aiops-test/telemetry-probe, roles: [api]}
    - {id: telemetry, plugin: aiops/telemetry, roles: [api]}
`

// probes polls the file of the probe until ok holds, within a bound.
func (p *process) probes(ok func(telemetryprobe.State) bool) telemetryprobe.State {
	p.t.Helper()
	var s telemetryprobe.State
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		data, err := os.ReadFile(filepath.Join(p.home, "run", telemetryprobe.File))
		if s = (telemetryprobe.State{}); err == nil && json.Unmarshal(data, &s) == nil && ok(s) {
			return s
		}
		if time.Now().After(end) {
			p.t.Fatalf("timed out; last state %+v; stderr:\n%s", s, p.stderr.String())
		}
	}
}

// fiber is the id of the one fiber of plugin.
func (p *process) fiber(plugin string) uint64 {
	p.t.Helper()
	var fibers []teststate.Fiber
	var ids []uint64
	if !p.read(teststate.KernelFile, &fibers) {
		p.t.Fatal("the kernel wrote no fibers")
	}
	for _, f := range fibers {
		if f.Plugin == plugin && f.State == "ACTIVE" {
			ids = append(ids, f.ID)
		}
	}
	if len(ids) != 1 {
		p.t.Fatalf("%s has the ACTIVE fibers %v; want one", plugin, ids)
	}
	return ids[0]
}

func telemetryPatch(t *testing.T) string {
	t.Helper()
	at := filepath.Join(t.TempDir(), "telemetry.yml")
	if err := os.WriteFile(at, []byte(telemetryRows), 0o644); err != nil {
		t.Fatal(err)
	}
	return at
}

// The provider of metrics and tracer restarts in place on the built binary, and its consumer
// runs on: the consumer is applied once, and what it records after the restart reaches the
// new activation (ADR-064 decisions 18 and 40).
func TestTelemetryRestartsInPlace(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the test binary")
	}
	bin := build(t)
	t.Run("a restart", func(t *testing.T) {
		p := start(t, bin, nil, telemetryPatch(t))
		p.waitState(func(s teststate.State) bool { return s.Ready && rowState(s, "telemetry") == "ACTIVE" })
		before := p.probes(func(s telemetryprobe.State) bool {
			return s.Bound == 1 && len(s.Series) == 1 && s.Series[0].Value >= 10 && s.Spans >= 10
		})
		fiber := p.fiber(telemetryprobe.ID)
		restart := filepath.Join(p.home, "run", telemetryprobe.Restart)
		if err := os.WriteFile(restart+".tmp", []byte("telemetry"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(restart+".tmp", restart); err != nil {
			t.Fatal(err)
		}
		after := p.probes(func(s telemetryprobe.State) bool {
			return s.Bound == 2 && len(s.Series) == 1 && s.Series[0].Value >= 10 && s.Spans >= 10
		})
		if after.Applied != 1 || after.Error != "" || p.fiber(telemetryprobe.ID) != fiber {
			t.Errorf("the consumer has the fiber %d, once %d, and the state %+v; want one fiber that was applied once",
				p.fiber(telemetryprobe.ID), fiber, after)
		}
		// The new activation started from nothing, so what it holds was written to it.
		if got := after.Series[0].Value; got > float64(after.Writes-before.Writes)+1 {
			t.Errorf("the provider holds %v of the %d observations, of which %d were made before its restart", got, after.Writes, before.Writes)
		}
		want := metrics.Series{Name: telemetryprobe.Writes, Help: "The rounds of the probe.", Kind: metrics.Counter,
			Labels: []metrics.Attr{{Key: metrics.LabelPlugin, Value: telemetryprobe.ID}}, Value: after.Series[0].Value}
		if !reflect.DeepEqual(after.Series[0], want) || after.Spanned != telemetryprobe.ID {
			t.Errorf("the series is %+v and the spans are of %q; want %+v", after.Series[0], after.Spanned, want)
		}
		p.stop()
	})
	t.Run("the kill switch", func(t *testing.T) {
		p := start(t, bin, []string{"AIOPS_TELEMETRY_DISABLED=1"}, telemetryPatch(t))
		s := p.probes(func(s telemetryprobe.State) bool { return s.Bound == 1 && s.Writes >= 25 })
		if len(s.Series) != 0 || s.Spans != 0 || s.Error != "" {
			t.Errorf("the provider serves %+v; want nothing", s)
		}
		p.waitState(func(s teststate.State) bool { return s.Ready && rowState(s, "telemetry") == "ACTIVE" })
		p.stop()
	})
}
