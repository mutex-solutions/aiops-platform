// SPDX-License-Identifier: Apache-2.0

package fleettemplateotlpreceiver_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	fleettemplateotlpreceiver "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-otlp-receiver"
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
	return conformance.Contribution(root.Plugin(fleettemplateotlpreceiver.Plugin, nil)), root
}

// registered returns what the row registers.
func registered(t *testing.T) (fleettemplates.Spec, fleettemplates.Template) {
	t.Helper()
	root := kerneltest.New(t)
	rec, p := fake.New()
	kerneltest.Mount(root, p, fleettemplateotlpreceiver.Plugin)
	s, x, ok := rec.Contribution("otlp-receiver")
	if !ok {
		t.Fatal("the row registers no otlp-receiver")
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

// golden is the file of the point at: the tier and the system change nothing.
func golden(point) string { return "all" }

// The Spec is the row of the table of 04-c3-agent-fleet-gateway.md section 2.4, and the body on
// each point is its golden file.
func TestGoldens(t *testing.T) {
	s, _ := registered(t)
	if s.Feature != "otlpReceiver" || s.Floor != fleettemplates.TierC || !s.Default || s.OptIn {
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

// Each statement that writes a stamp writes it only where the resource has none, for each signal,
// and what is received goes through them.
func TestStampIsAddOnly(t *testing.T) {
	for at, body := range bodies(t) {
		for attr, value := range map[string]string{"fleet_collector_id": `sys.env("AIOPS_AGENT_ID")`, "host.name": "constants.hostname"} {
			name := `attributes[\"` + attr + `\"]`
			add := `string.format("set(` + name + `, %q) where ` + name + ` == nil", ` + value + `),`
			if strings.Count(body, add) != 3 || strings.Count(body, attr) != 6 {
				t.Errorf("%v does not add %s alone to each signal:\n%s", at, attr, body)
			}
		}
		if n := strings.Count(body, "[otelcol.processor.transform.identity.input]"); n != 3 {
			t.Errorf("%v sends %d signals through the stamps, want 3:\n%s", at, n, body)
		}
	}
}

// The receiver listens on loopback alone: what it hears is about this host (A9).
func TestTheReceiverListensOnLoopback(t *testing.T) {
	for at, body := range bodies(t) {
		if n := strings.Count(body, "endpoint = "); n != 2 || strings.Count(body, `endpoint = "127.0.0.1:43`) != n {
			t.Errorf("%v listens beyond loopback:\n%s", at, body)
		}
	}
}
