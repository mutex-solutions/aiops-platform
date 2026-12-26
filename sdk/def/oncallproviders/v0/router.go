// SPDX-License-Identifier: Apache-2.0

package oncallproviders

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// ErrRouter refuses a configuration of the alert router that would lose a watcher.
var ErrRouter = errors.New("oncallproviders: the alert router cannot be configured so")

// AlertRouter is the configuration of the alert router of one tenant: each alert goes to the ingest of
// the platform, and the two exceptions of the dead-man contract go where that contract says
// (06-c3-chatops-oncall.md section 8.3; ADR-021 decisions 1, 7 and 8). It is written for the alert router
// and the ruler of the default stack, and printed for a site with its own.
type AlertRouter struct {
	// Ingest is the address of the route that takes the payloads of an alert router.
	Ingest string
	// Token is the bearer token of the tenant, or TokenFile the file that the alert router reads it from.
	Token, TokenFile string
	// CA is the PEM text of the authority of Ingest, "" for those of the system.
	CA string
	// PlatformHealth is who hears that the kernel is dead: an https address, the fields of a receiver of
	// the alert router in YAML, or NoReceiver.
	PlatformHealth string
	// Target is Watch.Target.
	Target string
	// Group and Repeat are the intervals of the route of the beat.
	Group, Repeat time.Duration
}

const (
	// NoReceiver is the word of an operator who wants nobody to hear that the kernel is dead.
	NoReceiver = "none"
	// BeatName is the alert that always fires, which correlator.Beat knows.
	BeatName = "Watchdog"
	// RuleNamespace is where the ruler has the rule of the beat.
	RuleNamespace = "watchdog"
	// maxAlerts is what one delivery holds. It keeps a payload under the bound of the ingest, and the
	// count of what is left out still reaches the storm counter.
	maxAlerts = 200
)

// BeatRule is the rule group of the beat, as the ruler takes one.
const BeatRule = `name: ` + RuleNamespace + `
interval: 30s
rules:
  - alert: ` + BeatName + `
    expr: vector(1)
    labels: {severity: info}
    annotations:
      summary: This alert always fires. While it arrives, the ruler, the alert router and the ingest work.
`

// PagePathRule is the rule group that watches the page path of the kernel from outside of it (ADR-021
// decision 5).
const PagePathRule = `name: platform-page-path
interval: 30s
rules:
  - alert: PagePathSilent
    expr: absent_over_time(aiops_inventory_key_up[3m])
    for: 2m
    labels: {rule_group: platform-page-path, severity: critical}
    annotations:
      summary: The kernel says nothing of itself. It is down, or what lies on the way of its series is, the gateway, the metrics store or the export of the kernel. No page and no incident can be relied on.
  - alert: PagePathBroken
    expr: min by (key) (aiops_inventory_key_up) == 0
    for: 5m
    labels: {rule_group: platform-page-path, severity: critical}
    annotations:
      summary: "The kernel runs without {{ $labels.key }}, which lies on the way of a page. Look at aiopsctl plugin inventory."
`

// Render returns the configuration as the alert router reads it. The order of the routes counts: an alert
// takes the first that fits, but for a target of the provider, after which the beat goes on to the ingest.
func (a AlertRouter) Render() (string, error) {
	bad := func(what string) (string, error) { return "", fmt.Errorf("%w: %s", ErrRouter, what) }
	in, err := url.Parse(a.Ingest)
	switch {
	case err != nil || in.Scheme != "https" && in.Scheme != "http" || in.Hostname() == "" || in.User != nil:
		return bad("the ingest is no http or https address")
	case (a.Token == "") == (a.TokenFile == ""):
		return bad("it needs the token of the tenant or the file that holds it")
	case a.Group <= 0 || a.Repeat <= 0:
		return bad("the intervals of the beat must be positive")
	case (&HeartbeatTarget{URL: a.Target}).Check() != nil:
		return bad("the heartbeat target is no https address")
	}
	health := "nobody"
	receivers := "  - name: nobody\n"
	if h := strings.TrimSpace(a.PlatformHealth); h != NoReceiver {
		health = "platform-health"
		u, err := url.Parse(h)
		switch {
		case h == "":
			return bad("it does not say who hears that the kernel is dead; " + NoReceiver + " is the word for nobody")
		case err == nil && u.Scheme == "https" && u.Hostname() != "" && !strings.ContainsAny(h, " \n"):
			if strings.EqualFold(u.Hostname(), in.Hostname()) {
				return bad("who hears that the kernel is dead cannot be the kernel itself")
			}
			receivers += "  - name: platform-health\n    webhook_configs: [{url: " + quote(h) + ", send_resolved: true, max_alerts: 50}]\n"
		case strings.Contains(h, "_configs:"):
			if strings.Contains(h, "//"+in.Host) {
				return bad("who hears that the kernel is dead cannot be the kernel itself")
			}
			receivers += "  - name: platform-health\n    " + strings.ReplaceAll(h, "\n", "\n    ") + "\n"
		default:
			return bad("who hears that the kernel is dead is an https address, the fields of a receiver, or " + NoReceiver)
		}
	}
	auth := "credentials: " + quote(a.Token)
	if a.TokenFile != "" {
		auth = "credentials_file: " + quote(a.TokenFile)
	}
	receivers += "  - name: aiops\n    webhook_configs:\n      - url: " + quote(a.Ingest) + "\n        send_resolved: true\n        max_alerts: " + fmt.Sprint(maxAlerts) +
		"\n        http_config:\n          authorization: {type: Bearer, " + auth + "}\n"
	if a.CA != "" {
		receivers += "          tls_config: {ca: " + quote(a.CA) + "}\n"
	}
	beat := "      matchers: ['alertname=\"" + BeatName + "\"']\n      group_wait: 0s\n      group_interval: " + short(a.Group) + "\n      repeat_interval: " + short(a.Repeat) + "\n"
	routes := "    - receiver: " + health + "\n      matchers: ['rule_group=\"platform-page-path\"']\n      group_by: [alertname, key]\n      group_wait: 30s\n      group_interval: 5m\n      repeat_interval: 1h\n"
	if a.Target != "" {
		receivers += "  - name: heartbeat\n    webhook_configs: [{url: " + quote(a.Target) + ", send_resolved: false, max_alerts: 1}]\n"
		routes += "    - receiver: heartbeat\n" + beat + "      continue: true\n"
	}
	routes += "    - receiver: aiops\n" + beat
	return "route:\n  receiver: aiops\n  group_by: [cluster, namespace]\n  group_wait: 30s\n  group_interval: 5m\n  repeat_interval: 4h\n  routes:\n" + routes + "receivers:\n" + receivers, nil
}

// quote is s as YAML and JSON both quote it.
func quote(s string) string {
	b, _ := json.Marshal(s) // of a string
	return string(b)
}

// short is d as the alert router writes it, which knows no fraction.
func short(d time.Duration) string {
	switch {
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d%time.Second == 0:
		return fmt.Sprintf("%ds", d/time.Second)
	}
	return fmt.Sprintf("%dms", d.Milliseconds())
}
