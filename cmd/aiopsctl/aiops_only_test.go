// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"go.yaml.in/yaml/v3"
)

// Every aiopsctl prints what a site of the profile aiops-only applies to its own ruler and alert router, and
// the patch that goes with them (06-c3-chatops-oncall.md sections 8.3 and 9.6; ADR-021 decision 17): the
// rules of the two watchers, the routes and their receivers, and the row paging, which the profile takes.
// The texts of the profile that send an operator there name the command.
func TestTheSnippetForAiopsOnly(t *testing.T) {
	r := do(t, fstest.MapFS{}, nil, "platform-health", "snippet", "--ingest", "https://aiops.example.com/v1/ingest/signal-ingest-alert-webhook", "--platform-health", "https://ops.example.com/hook",
		"--metrics", "https://metrics.example.com/api/v1/otlp/v1/metrics")
	if r.code != 0 {
		t.Fatalf("exit %d; stderr:\n%s", r.code, r.errOut)
	}
	parts := strings.Split(r.out, "\n---\n")
	if len(parts) != 3 {
		t.Fatalf("the snippet has %d parts, want the rules, the routes and the patch:\n%s", len(parts), r.out)
	}
	var rules struct {
		Groups []struct {
			Name  string
			Rules []struct{ Alert, Expr string }
		}
	}
	var router struct {
		Route struct {
			Receiver string
			Routes   []struct {
				Receiver string
				Matchers []string
			}
		}
		Receivers []struct{ Name string }
	}
	for i, to := range []any{&rules, &router} {
		if err := yaml.Unmarshal([]byte(parts[i]), to); err != nil {
			t.Fatalf("%v in\n%s", err, parts[i])
		}
	}
	if g := rules.Groups; len(g) != 2 || g[0].Name != "watchdog" || g[1].Name != "platform-page-path" || len(g[0].Rules) != 1 || g[0].Rules[0].Alert != "Watchdog" || len(g[1].Rules) == 0 {
		t.Errorf("the rules are %+v", rules)
	}
	if got := router.Route.Routes; router.Route.Receiver != "aiops" || len(got) != 2 || got[0].Receiver != "platform-health" || got[0].Matchers[0] != `rule_group="platform-page-path"` ||
		got[1].Receiver != "aiops" || got[1].Matchers[0] != `alertname="Watchdog"` || len(router.Receivers) != 3 {
		t.Errorf("the routes are %+v", router)
	}
	r = do(t, fstest.MapFS{"site.yml": {Data: []byte(parts[2])}}, map[string]string{"PWD": "/"}, "profile", "render", "--profile", "aiops-only", "--patch", "site.yml", "--dump")
	if r.code != 0 || !strings.Contains(r.out, "row paging plugin=aiops/paging enabled=true") || !strings.Contains(r.out, "row telemetry-otlp plugin=aiops/telemetry-otlp enabled=true") || !strings.Contains(r.out, `watchdog: "expected"`) || !strings.Contains(r.out, "watchdogTimeout: ") {
		t.Errorf("aiops-only takes the patch with exit %d:\n%s", r.code, r.errOut)
	}
	for _, file := range []string{"../../dist/profiles/aiops-only/profile.yaml", "../../deploy/helm/aiops/values-aiops-only.yaml", "../../deploy/helm/aiops/templates/NOTES.txt", "../../docs/architecture/06-c3-chatops-oncall.md"} {
		if b, err := os.ReadFile(file); err != nil || !strings.Contains(string(b), "aiopsctl platform-health snippet") {
			t.Errorf("%s does not name the command, %v", file, err)
		}
	}
}
