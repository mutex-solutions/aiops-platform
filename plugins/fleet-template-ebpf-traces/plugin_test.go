// SPDX-License-Identifier: Apache-2.0

package fleettemplateebpftraces_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	fleettemplateebpftraces "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-ebpf-traces"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "write the golden files")

// The row passes the obligations half.
func TestConformance(t *testing.T) { conformance.Run(t, MountFleettemplates) }

// MountFleettemplates is the mount that step 5 of plugin check looks up by its name.
func MountFleettemplates(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(fleettemplateebpftraces.Plugin, nil)), root
}

// registered returns what the row registers.
func registered(t *testing.T) (fleettemplates.Spec, fleettemplates.Template) {
	t.Helper()
	root := kerneltest.New(t)
	rec, p := fake.New()
	kerneltest.Mount(root, p, fleettemplateebpftraces.Plugin)
	s, x, ok := rec.Contribution("ebpf-traces")
	if !ok {
		t.Fatal("the row registers no ebpf-traces")
	}
	return s, x
}

type point struct {
	tier fleettemplates.Tier
	os   string
}

// bodies returns the body of the template on each tier it runs on and each system.
func bodies(t *testing.T) map[point]string {
	t.Helper()
	_, x := registered(t)
	out := map[point]string{}
	for _, tier := range []fleettemplates.Tier{fleettemplates.TierA, fleettemplates.TierB} {
		for _, os := range []string{"linux", "windows"} {
			b, err := x.Body(t.Context(), fleettemplates.Values{OS: os, Arch: "amd64", Tier: tier})
			if err != nil {
				t.Fatal(err)
			}
			out[point{tier, os}] = b
		}
	}
	return out
}

// golden is the file of the point at: the tier and the system change nothing.
func golden(point) string { return "all" }

// The Spec is the row of the table of 04-c3-agent-fleet-gateway.md section 2.4, and the body on
// each point is its golden file.
func TestGoldens(t *testing.T) {
	s, _ := registered(t)
	if s.Feature != "ebpfTraces" || s.Floor != fleettemplates.TierB || !s.Default || s.OptIn {
		t.Errorf("the Spec is %+v", s)
	}
	for at, got := range bodies(t) {
		file := filepath.Join("testdata", golden(at)+".alloy")
		if *update {
			if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if want, err := os.ReadFile(file); err != nil || string(want) != got {
			t.Errorf("%v is not %s (%v):\n%s", at, file, err, got)
		}
	}
}

// The identity of a host that a sender set passes through: no template names it
// (04-c3-agent-fleet-gateway.md section 2.8).
func TestNoTemplateNamesHostID(t *testing.T) {
	for at, body := range bodies(t) {
		if strings.Contains(body, "host_id") || strings.Contains(body, "host.id") {
			t.Errorf("%v names host_id:\n%s", at, body)
		}
	}
}

// Each stamp is added only where the instrumentation left it out, on a series and on a resource,
// and nothing reaches a writer beside the stamps.
func TestStampIsAddOnly(t *testing.T) {
	for at, body := range bodies(t) {
		for label, value := range map[string]string{"fleet_collector_id": `sys.env("AIOPS_AGENT_ID")`, "host_name": "constants.hostname"} {
			rule := "\t\tsource_labels = [\"" + label + "\"]\n\t\tregex         = \"^$\"\n\t\ttarget_label  = \"" + label + "\"\n\t\treplacement   = " + value + "\n"
			name := `attributes[\"` + map[string]string{"host_name": "host.name", "fleet_collector_id": "fleet_collector_id"}[label] + `\"]`
			add := `string.format("set(` + name + `, %q) where ` + name + ` == nil", ` + value + `),`
			if strings.Count(body, rule) != 1 || strings.Count(body, `"`+label+`"`) != 2 || strings.Count(body, add) != 1 || strings.Count(body, name) != 2 {
				t.Errorf("%v does not add %s alone:\n%s", at, label, body)
			}
		}
		for _, path := range []string{"prometheus.relabel \"identity\" {\n\tforward_to = [argument.metrics.value]\n", "[prometheus.relabel.identity.receiver]", "traces = [otelcol.processor.transform.identity.input]"} {
			if strings.Count(body, path) != 1 || strings.Count(body, "argument.") != 2 {
				t.Errorf("%v goes around the stamps:\n%s", at, body)
			}
		}
	}
}
