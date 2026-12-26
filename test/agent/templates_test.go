// SPDX-License-Identifier: Apache-2.0

// Package agent_test holds the templates of agent-base together, on the dispatcher that serves
// them: a plugin imports no other plugin, so no package of one can.
package agent_test

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	fleetcomposer "github.com/mutex-solutions/aiops-platform/plugins/fleet-composer"
	ebpfprofiles "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-ebpf-profiles"
	ebpftraces "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-ebpf-traces"
	hostlogs "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-host-logs"
	hostmetrics "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-host-metrics"
	otlpreceiver "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-otlp-receiver"
	selfmonitoring "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-self-monitoring"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// registry returns the registry of the composer with the six rows.
func registry(t testing.TB) (reg fleettemplates.Registry) {
	t.Helper()
	root := kerneltest.New(t)
	kerneltest.Mount(root, fleetcomposer.Plugin, hostmetrics.Plugin, hostlogs.Plugin, selfmonitoring.Plugin, otlpreceiver.Plugin, ebpftraces.Plugin, ebpfprofiles.Plugin,
		kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(fleettemplates.Key)},
			Apply: func(c *kernel.Context, _ any) error { reg = fleettemplates.Key.Of(c); return nil }}))
	if n := len(reg.Inventory()); n != 6 {
		t.Fatalf("the composer has %d templates: %v", n, reg.Inventory())
	}
	return reg
}

func document(t testing.TB, features map[string]map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"apiVersion": "aiops/v1", "kind": "AgentFeatures", "metadata": map[string]any{"name": "test"}, "features": features})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func compose(t testing.TB, reg fleettemplates.Registry, tier fleettemplates.Tier, os string, features map[string]map[string]any) string {
	t.Helper()
	d, err := reg.Validate(t.Context(), document(t, features))
	if err != nil {
		t.Fatal(err)
	}
	out, err := reg.Compose(t.Context(), fleettemplates.Input{Pipelines: []fleettemplates.Selected{{Revision: "1", Document: d}}, Tier: tier, OS: os, Arch: "amd64",
		AgentMinor: "1.21", Composer: reg.Version(t.Context())})
	if err != nil {
		t.Fatalf("tier %s, %s, %v: %v", tier, os, features, err)
	}
	return out.Content
}

var declared = regexp.MustCompile(`(?m)^declare "fleet_(\w+)" \{$`)

func blocks(content string) (names []string) {
	for _, m := range declared.FindAllStringSubmatch(content, -1) {
		names = append(names, m[1])
	}
	return names
}

// Every point of the input space of S7, five feature keys, three tiers and two systems, composes to
// what the parser of the agent reads, with the block of each template that is on and no other
// (04-c3-agent-fleet-gateway.md sections 2.4 and 8).
func TestTheTemplatesComposeOnEveryPoint(t *testing.T) {
	reg := registry(t)
	features := []struct{ key, block, tiers string }{{"ebpfProfiles", "ebpf_profiles", "AB"}, {"ebpfTraces", "ebpf_traces", "AB"},
		{"hostLogs", "host_logs", "ABC"}, {"hostMetrics", "host_metrics", "ABC"}, {"otlpReceiver", "otlp_receiver", "ABC"}}
	for on := range 1 << len(features) {
		for _, tier := range []fleettemplates.Tier{"A", "B", "C"} {
			for _, os := range []string{"linux", "windows"} {
				asked, want := map[string]map[string]any{}, []string{"self_monitoring"}
				for i, f := range features {
					asked[f.key] = map[string]any{"enabled": on&(1<<i) != 0}
					if f.key == "ebpfProfiles" {
						asked[f.key]["optIn"] = true
					}
					if on&(1<<i) != 0 && strings.Contains(f.tiers, string(tier)) {
						want = append(want, f.block)
					}
				}
				slices.Sort(want)
				if got := blocks(compose(t, reg, tier, os, asked)); !slices.Equal(got, want) {
					t.Errorf("tier %s, %s, %v: the blocks are %v, want %v", tier, os, asked, got, want)
				}
			}
		}
	}
}

// With no document a host of tier A has every template but the profiler, and still ships the four
// signals: the profiles are those of the agent itself.
func TestTheDefaultsShipFourSignals(t *testing.T) {
	content := compose(t, registry(t), "A", "linux", nil)
	if got := blocks(content); !slices.Equal(got, []string{"ebpf_traces", "host_logs", "host_metrics", "otlp_receiver", "self_monitoring"}) {
		t.Errorf("the blocks are %v", got)
	}
	for _, sent := range []string{"metrics = prometheus.remote_write.fleet.receiver", "logs = loki.write.fleet.receiver", "otlp = otelcol.exporter.otlphttp.fleet.input", "profiles = pyroscope.write.fleet.receiver"} {
		if !strings.Contains(content, "\t"+sent+"\n") {
			t.Errorf("nothing sends %s", sent)
		}
	}
}

// Each glob of a document is one literal of the object of its file, whatever it holds, and one
// that is no absolute path is refused with its document.
func TestAHostileGlobOfHostLogsStaysALiteral(t *testing.T) {
	reg := registry(t)
	literal := regexp.MustCompile(`(?m)^\t\t\{ "__path__" = ("(?:[^"\\]|\\.)*"), "__path_exclude__" = "[^"]+" \},$`)
	for _, glob := range []string{"/var/log/app/*.log", `/x" }, { "__path__" = "/etc/shadow`, "/a\"]\n}\n}\nevil \"x\" {\n", `/a\`, "/${sys.env(\"HOME\")}", "/a, b]", "/\x00\u2028`//*"} {
		content := compose(t, reg, "C", "linux", map[string]map[string]any{"hostLogs": {"files": []any{glob, "/last"}}})
		var got []string
		for _, m := range literal.FindAllStringSubmatch(content, -1) {
			s, err := strconv.Unquote(m[1])
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, s)
		}
		if !slices.Equal(got, []string{glob, "/last"}) {
			t.Errorf("the glob %q gives the paths %q:\n%s", glob, got, content)
		}
		if n := blocks(content); !slices.Equal(n, []string{"host_logs", "host_metrics", "otlp_receiver", "self_monitoring"}) {
			t.Errorf("the glob %q gives the blocks %v", glob, n)
		}
	}
	for _, glob := range []string{"", "var/log/*.log", "**", `C:\logs\*.log`, "/proc/1/root/etc/aiops-agent/client_secret"} {
		if _, err := reg.Validate(t.Context(), document(t, map[string]map[string]any{"hostLogs": {"files": []any{glob}}})); !errors.Is(err, fleettemplates.ErrDocument) {
			t.Errorf("the glob %q = %v, want ErrDocument", glob, err)
		}
	}
}

// The features document of 04-c3-agent-fleet-gateway.md section 2.4 is valid as it stands there.
func TestTheDocumentOfTheArchitectureIsValid(t *testing.T) {
	d, err := registry(t).Validate(t.Context(), document(t, map[string]map[string]any{"hostMetrics": {"enabled": true}, "otlpReceiver": {"enabled": true}, "ebpfTraces": {"enabled": true},
		"hostLogs": {"enabled": true, "journal": true, "files": []any{"/var/log/app/*.log"}}, "ebpfProfiles": {"enabled": false}}))
	if err != nil || len(d.Features) != 5 {
		t.Errorf("Validate = %+v, %v", d, err)
	}
}
