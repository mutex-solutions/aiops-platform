// SPDX-License-Identifier: Apache-2.0

// Package commanddeadman is the row command-dead-man of aiopsctl: the command platform-health snippet,
// for a site with a ruler and an alert router of its own (06-c3-chatops-oncall.md section 8.3; ADR-021
// decision 2). The platform never writes to those, so it prints the two rules, the two routes and the
// config of paging, whose timeout it computes from the intervals of the route.
package commanddeadman

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-dead-man"

// Config is the row config, which has no field.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		return commands.Key.Of(c).Register(c, spec(), command{})
	},
})

func spec() commands.Spec {
	text := func(name, value, preset, usage string) commands.Flag {
		return commands.Flag{Name: name, Kind: commands.String, Value: value, Default: preset, Usage: usage}
	}
	ingest := text("ingest", "<url>", "", "the route signal-ingest-alert-webhook of the platform, as the alert router reaches it")
	health := text("platform-health", "<url>", "", "the https address that hears that the kernel is dead, or none for nobody")
	ingest.Required, health.Required = true, true
	return commands.Spec{Path: []string{"platform-health", "snippet"}, Summary: "Print the rules and routes by which your own alert router and the platform watch each other.",
		Flags: []commands.Flag{ingest, health,
			text("metrics", "<url>", "", "the address at which your metrics store takes OTLP over HTTP, where the kernel then writes the series that the rules on the page path read"),
			text("token-file", "<path>", "/etc/alertmanager/aiops-token", "where the alert router reads the ingest token of the tenant"),
			text("heartbeat", "<url>", "", "the https address that a bound on-call provider takes the beat at itself"),
			text("group-interval", "<duration>", "1m", "how often the alert router looks at the beat"),
			text("repeat-interval", "<duration>", "30s", "after how long it sends the beat again; shorter than the group interval, or every second beat is left out"),
		}}
}

type command struct{}

func (command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	of := func(name string) (time.Duration, error) {
		d, err := time.ParseDuration(inv.Value(name))
		if err != nil || d <= 0 {
			return 0, fmt.Errorf("%w: --%s is a duration such as 1m", commands.ErrUsage, name)
		}
		return d, nil
	}
	group, err := of("group-interval")
	if err != nil {
		return err
	}
	repeat, err := of("repeat-interval")
	if err != nil {
		return err
	}
	router, err := oncallproviders.AlertRouter{Ingest: inv.Value("ingest"), TokenFile: inv.Value("token-file"), PlatformHealth: inv.Value("platform-health"), Target: inv.Value("heartbeat"), Group: group, Repeat: repeat}.Render()
	if err != nil {
		return fmt.Errorf("%w: %w", commands.ErrUsage, err)
	}
	least, _ := oncallproviders.Timeout(group, repeat)
	item := func(rule string) string {
		return "  - " + strings.TrimSuffix(strings.ReplaceAll(rule, "\n", "\n    "), "    ")
	}
	metrics, rules, row := inv.Value("metrics"), item(oncallproviders.BeatRule), ""
	if metrics == "" { // PagePathSilent fires for as long as nobody writes the series
		rules = "# The rules on the page path are left out: they read a series of the kernel, which --metrics has it write to\n# your store.\n" + rules
	} else {
		if u, err := url.Parse(metrics); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || strings.ContainsAny(metrics, "\"\\ \n") {
			return fmt.Errorf("%w: --metrics %q is no http or https address", commands.ErrUsage, metrics)
		}
		rules += item(oncallproviders.PagePathRule)
		row = "# The kernel writes its own series there. Where the store asks for a credential, put \"Bearer <token>\" as the key\n" +
			"# telemetry-authorization into the Secret of the kernel, and give metrics headers: {Authorization: \"${file:telemetry-authorization}\"}.\n" +
			"- {id: telemetry-otlp, enabled: true, config: {metrics: {endpoint: \"" + metrics + "\"}, traces: {endpoint: \"\"}, logs: {endpoint: \"\"}}}\n"
	}
	_, err = fmt.Fprint(inv.Out, "# The rules, for your ruler.\ngroups:\n", rules,
		"---\n# The routes and their receivers, for your alert router. Keep the routes above your own, in this\n# order. aiops gets every alert that no route takes; let it be the receiver of what the platform\n# should see.\n", router,
		"---\n# The patch of the profile of the platform, whose timeout goes with the intervals of the route.\n",
		fmt.Sprintf("- {id: paging, config: {watchdog: expected, watchdogRoute: {groupInterval: %s, repeatInterval: %s}, watchdogTimeout: %s}}\n", group, repeat, least), row)
	return err
}
