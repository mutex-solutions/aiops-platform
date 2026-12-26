// SPDX-License-Identifier: Apache-2.0

package oncallproviders_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
)

func router() oncallproviders.AlertRouter {
	return oncallproviders.AlertRouter{Ingest: "https://aiops.example.com/v1/ingest/signal-ingest-alert-webhook", Token: "t", PlatformHealth: "none", Group: time.Minute, Repeat: 30 * time.Second}
}

func TestTheAlertRouter(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*oncallproviders.AlertRouter)
		has    []string
		not    string
	}{
		"nobody":    {func(*oncallproviders.AlertRouter) {}, []string{"    - receiver: nobody\n      matchers: ['rule_group=\"platform-page-path\"']", "group_wait: 0s\n      group_interval: 1m\n      repeat_interval: 30s", `{type: Bearer, credentials: "t"}`}, "platform-health\n"},
		"a webhook": {func(a *oncallproviders.AlertRouter) { a.PlatformHealth = "https://ops.example.com/x?y=1" }, []string{"- receiver: platform-health", `webhook_configs: [{url: "https://ops.example.com/x?y=1", send_resolved: true, max_alerts: 50}]`}, "receiver: nobody"},
		"mail":      {func(a *oncallproviders.AlertRouter) { a.PlatformHealth = "email_configs:\n  - to: ops@example.com\n" }, []string{"  - name: platform-health\n    email_configs:\n      - to: ops@example.com\n"}, "receiver: nobody"},
		"a file":    {func(a *oncallproviders.AlertRouter) { a.Token, a.TokenFile, a.CA = "", "/etc/token", "PEM\nTEXT" }, []string{`credentials_file: "/etc/token"`, `tls_config: {ca: "PEM\nTEXT"}`}, "credentials:"},
	} {
		a := router()
		c.change(&a)
		got, err := a.Render()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		for _, part := range c.has {
			if !strings.Contains(got, part) {
				t.Errorf("%s: no %q in\n%s", name, part, got)
			}
		}
		if strings.Contains(got, c.not) {
			t.Errorf("%s: %q in\n%s", name, c.not, got)
		}
	}
	for name, change := range map[string]func(*oncallproviders.AlertRouter){
		"nobody named":        func(a *oncallproviders.AlertRouter) { a.PlatformHealth = " " },
		"a word":              func(a *oncallproviders.AlertRouter) { a.PlatformHealth = "ops" },
		"plain http":          func(a *oncallproviders.AlertRouter) { a.PlatformHealth = "http://ops.example.com" },
		"the platform itself": func(a *oncallproviders.AlertRouter) { a.PlatformHealth = "https://AIOPS.example.com:9/x" },
		"it in a receiver": func(a *oncallproviders.AlertRouter) {
			a.PlatformHealth = "webhook_configs:\n  - url: https://aiops.example.com/x"
		},
		"no token":               func(a *oncallproviders.AlertRouter) { a.Token = "" },
		"two tokens":             func(a *oncallproviders.AlertRouter) { a.TokenFile = "/x" },
		"an ingest with a user":  func(a *oncallproviders.AlertRouter) { a.Ingest = "https://me@aiops.example.com" },
		"a target in plain http": func(a *oncallproviders.AlertRouter) { a.Target = "http://monitor.example" },
		"no interval":            func(a *oncallproviders.AlertRouter) { a.Repeat = 0 },
	} {
		a := router()
		change(&a)
		if got, err := a.Render(); !errors.Is(err, oncallproviders.ErrRouter) || strings.Contains(err.Error(), a.PlatformHealth) && len(a.PlatformHealth) > 5 {
			t.Errorf("%s: Render = %q, %v; want ErrRouter that does not quote the address", name, got, err)
		}
	}
	if !correlator.Beat(signals.Signal{Labels: map[string]string{"alertname": oncallproviders.BeatName}}) || !strings.Contains(oncallproviders.BeatRule, "alert: "+oncallproviders.BeatName+"\n") {
		t.Error("the rule of the beat is not what the ingest takes for one")
	}
}

func TestTimeout(t *testing.T) {
	for _, c := range [][3]time.Duration{{time.Minute, 30 * time.Second, 10 * time.Minute}, {2 * time.Minute, 30 * time.Second, 13*time.Minute + 30*time.Second}, {5 * time.Minute, 4 * time.Hour, 12*time.Hour + 30*time.Minute}} {
		if least, floor := oncallproviders.Timeout(c[0], c[1]); least != c[2] || floor != 10*time.Minute {
			t.Errorf("Timeout(%s, %s) = %s, %s; want %s", c[0], c[1], least, floor, c[2])
		}
	}
}
