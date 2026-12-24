// SPDX-License-Identifier: Apache-2.0

package fleettemplateselfmonitoring_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	fleettemplateselfmonitoring "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-self-monitoring"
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
	return conformance.Contribution(root.Plugin(fleettemplateselfmonitoring.Plugin, nil)), root
}

// registered returns what the row registers.
func registered(t *testing.T) (fleettemplates.Spec, fleettemplates.Template) {
	t.Helper()
	root := kerneltest.New(t)
	rec, p := fake.New()
	kerneltest.Mount(root, p, fleettemplateselfmonitoring.Plugin)
	s, x, ok := rec.Contribution("self-monitoring")
	if !ok {
		t.Fatal("the row registers no self-monitoring")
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
	for _, tier := range []fleettemplates.Tier{fleettemplates.TierA, fleettemplates.TierB, fleettemplates.TierC} {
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

// golden is the file of the point at: the tier changes nothing.
func golden(at point) string { return at.os }

// The Spec is the row of the table of 04-c3-agent-fleet-gateway.md section 2.4, and the body on
// each point is its golden file.
func TestGoldens(t *testing.T) {
	s, _ := registered(t)
	if s.Feature != "" || s.Floor != fleettemplates.TierC || s.Default || s.OptIn {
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

// Each rule that writes a stamp reads the label that it writes and matches only where it is absent,
// and nothing reaches the writer beside those rules.
func TestStampIsAddOnly(t *testing.T) {
	for at, body := range bodies(t) {
		for label, value := range map[string]string{"fleet_collector_id": `sys.env("AIOPS_AGENT_ID")`, "host_name": "constants.hostname"} {
			rule := "\t\tsource_labels = [\"" + label + "\"]\n\t\tregex         = \"^$\"\n\t\ttarget_label  = \"" + label + "\"\n\t\treplacement   = " + value + "\n"
			if strings.Count(body, rule) != 3 || strings.Count(body, `"`+label+`"`) != 6 {
				t.Errorf("%v has a rule that does more with %s than to add it:\n%s", at, label, body)
			}
		}
		for _, signal := range []string{"metrics", "logs", "profiles"} {
			stamped := `.relabel "identity" {` + "\n\tforward_to = [argument." + signal + ".value]\n"
			if !strings.Contains(body, stamped) || strings.Count(body, "argument."+signal+".value") != 1 {
				t.Errorf("%v sends the writer %s more than what was stamped:\n%s", at, signal, body)
			}
		}
	}
}

// The state of the served configuration and the drop counters are series of the agent, so no rule
// takes a series away (04-c3-agent-fleet-gateway.md sections 2.3 and 2.5).
func TestNoSeriesOfTheAgentIsDropped(t *testing.T) {
	for at, body := range bodies(t) {
		if strings.Contains(body, "action") || !strings.Contains(body, "targets    = prometheus.exporter.self.agent.targets\n") {
			t.Errorf("%v does not ship every series of the agent:\n%s", at, body)
		}
	}
}
