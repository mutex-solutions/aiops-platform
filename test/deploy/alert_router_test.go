// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
)

// The configuration of a tenant's alert router: the only routes that go past the platform are the two of
// the closed list, the page path and a target of the on-call provider, after which the beat goes on; the
// route of the beat has the intervals of ADR-021; and each webhook bounds what one delivery holds
// (06-c3-chatops-oncall.md section 8.3).
func TestTheAlertRouterOfATenant(t *testing.T) {
	type route struct {
		Receiver string
		Matchers []string
		Continue bool
		Wait     string `yaml:"group_wait"`
		Group    string `yaml:"group_interval"`
		Repeat   string `yaml:"repeat_interval"`
		Routes   []route
	}
	type receiver struct {
		Name     string
		Webhooks []map[string]any `yaml:"webhook_configs"`
		Mails    []map[string]any `yaml:"email_configs"`
	}
	const ingest = "http://alert-path:8080/v1/ingest/signal-ingest-alert-webhook"
	beat := []string{`alertname="Watchdog"`}
	for name, c := range map[string]struct {
		health, target string
		want           []route
	}{
		"nobody": {"none", "", []route{{Receiver: "nobody", Matchers: []string{`rule_group="platform-page-path"`}, Wait: "30s", Group: "5m", Repeat: "1h"},
			{Receiver: "aiops", Matchers: beat, Wait: "0s", Group: "1m", Repeat: "30s"}}},
		"mail, and a provider with a monitor": {"email_configs:\n  - to: ops@example.com\n    from: aiops@example.com\n", "https://monitor.example/beat", []route{{Receiver: "platform-health", Matchers: []string{`rule_group="platform-page-path"`}, Wait: "30s", Group: "5m", Repeat: "1h"},
			{Receiver: "heartbeat", Matchers: beat, Continue: true, Wait: "0s", Group: "1m", Repeat: "30s"}, {Receiver: "aiops", Matchers: beat, Wait: "0s", Group: "1m", Repeat: "30s"}}},
	} {
		text, err := oncallproviders.AlertRouter{Ingest: ingest, Token: "a.token", PlatformHealth: c.health, Target: c.target, Group: time.Minute, Repeat: 30 * time.Second}.Render()
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Route     route
			Receivers []receiver
		}
		if err := yaml.Unmarshal([]byte(text), &got); err != nil {
			t.Fatalf("%s: %v in\n%s", name, err, text)
		}
		if got.Route.Receiver != "aiops" || !reflect.DeepEqual(got.Route.Routes, c.want) {
			t.Errorf("%s: the routes are %+v, want %+v", name, got.Route, c.want)
		}
		var names []string
		for _, r := range got.Receivers {
			names = append(names, r.Name)
			for _, w := range r.Webhooks {
				if n, _ := w["max_alerts"].(int); n < 1 {
					t.Errorf("%s: the receiver %s has no max_alerts: %v", name, r.Name, w)
				}
				if past := w["url"] != ingest; past != (r.Name != "aiops") {
					t.Errorf("%s: the receiver %s posts to %v", name, r.Name, w["url"])
				}
			}
		}
		for _, r := range append(got.Route.Routes, got.Route) {
			if !slices.Contains(names, r.Receiver) {
				t.Errorf("%s: there is no receiver %s", name, r.Receiver)
			}
		}
	}
}

// The group that watches the kernel is one text in the chart and in the snippet for a site with its own
// ruler, and the rule of the beat is one that a ruler takes.
func TestTheTwoDeadManRules(t *testing.T) {
	group := func(text string) (g map[string]any) {
		if err := yaml.Unmarshal([]byte(text), &g); err != nil {
			t.Fatal(err)
		}
		return g
	}
	want := group(read(t, serverChart+"/files/platform-page-path.yaml"))["groups"].([]any)[0]
	if got := group(oncallproviders.PagePathRule); !reflect.DeepEqual(got, want) {
		t.Errorf("the snippet has the group %v, and the chart %v", got, want)
	}
	if got := fmt.Sprint(group(oncallproviders.BeatRule)); !strings.Contains(got, "alert:Watchdog") || !strings.Contains(got, "expr:vector(1)") {
		t.Errorf("the rule of the beat is %s", got)
	}
}
