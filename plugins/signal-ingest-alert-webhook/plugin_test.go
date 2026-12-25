// SPDX-License-Identifier: Apache-2.0

package signalingestalertwebhook_test

import (
	"os"
	"path/filepath"
	"testing"

	alertwebhook "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-alert-webhook"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestConformance(t *testing.T) { conformance.Run(t, MountSignals) }

// MountSignals is the mount that step 5 of plugin check looks up by its name.
func MountSignals(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	router, dashboard := fixture(t, "router-firing"), fixture(t, "dashboard-firing")
	return conformance.Contribution(root.Plugin(alertwebhook.Plugin, nil),
		conformance.Family{Firing: router, Resolved: fixture(t, "router-resolved"), Truncated: fixture(t, "router-truncated"), Omitted: 37, Foreign: [][]byte{dashboard, []byte(`{"version":"4","alerts":[{"status":"odd"}]}`)}},
		conformance.Family{Suffix: "dashboard", Firing: dashboard, Resolved: fixture(t, "dashboard-resolved"), Truncated: fixture(t, "dashboard-truncated"), Omitted: 9, Foreign: [][]byte{router}}), root
}

func deliver(t *testing.T, path, name string) signals.Group {
	t.Helper()
	root := kerneltest.New(t)
	f, p := fake.New()
	kerneltest.Mount(root, p, alertwebhook.Plugin)
	g, err := f.Deliver(tenantsfake.As(t.Context(), "acme"), path, fixture(t, name))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// The alert of a rule that ships with the platform gets its entity from the default map alone
// (ADR-026, its proof), and a foreign one its service; neither job nor instance names anything.
func TestTheLabelsOfAnAlert(t *testing.T) {
	g := deliver(t, "alert-webhook", "router-firing")
	ours, foreign := g.Signals[0], g.Signals[1]
	for name, want := range map[string]string{"cluster": "prod", "namespace": "shop", "workload_kind": "Deployment", "workload": "cart-web"} {
		if ours.Canonical[name] != want {
			t.Errorf("the label %s of a shipped rule is %q, want %q", name, ours.Canonical[name], want)
		}
	}
	if ours.SignalType != "down" || ours.RuleID != "workload-down" || ours.Severity != "critical" || ours.SourceID != "9f3c1a7be0d24c55" || ours.IdempotencyKey != "9f3c1a7be0d24c55@2026-01-02T03:04:05.678Z" {
		t.Errorf("the alert of a shipped rule is %+v", ours)
	}
	if foreign.Canonical["service"] != "checkout" || foreign.Canonical["env"] != "prod" || foreign.Canonical["resource"] != "192.0.2.7:9100" || len(foreign.Entities) != 0 || foreign.SignalType != "" {
		t.Errorf("a foreign alert is %+v", foreign)
	}
	for name, v := range foreign.Canonical {
		if v == "api" {
			t.Errorf("job is the label %s", name)
		}
	}
	d := deliver(t, "alert-webhook/dashboard", "dashboard-firing").Signals[0]
	if d.Canonical["service"] != "orders" || d.SourceID != "1/c6eadffa33fcdf37" || d.URL != "https://dash.example.com/d/orders?orgId=1&viewPanel=2" || d.Family != "dashboard-alerting" {
		t.Errorf("an alert of the dashboard server is %+v", d)
	}
}
