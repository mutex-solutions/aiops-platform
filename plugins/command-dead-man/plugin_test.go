// SPDX-License-Identifier: Apache-2.0

package commanddeadman_test

import (
	"bytes"
	"flag"
	"strings"
	"testing"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-dead-man"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

// MountCommands mounts the row on a root of its own for the obligations of commands, as step 5 of plugin
// check does.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(row.Plugin, nil), "fixtures"), root
}

func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of each command is the CLI spec (ADR-061 decision 30).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }

// The snippet has the two rules, the two routes before those of the site, and the timeout of paging that
// goes with the intervals (ADR-021 decision 2).
func TestTheSnippet(t *testing.T) {
	rec, p := fake.New()
	kerneltest.Mount(kerneltest.New(t), p, row.Plugin)
	var out, said bytes.Buffer
	code, _ := rec.Dispatch(t.Context(), []string{"platform-health", "snippet", "--ingest", "https://aiops.example.com/v1/ingest/signal-ingest-alert-webhook", "--platform-health", "https://ops.example.com/hook",
		"--heartbeat", "https://monitor.example/beat", "--group-interval", "2m", "--metrics", "http://metrics-store:9090/api/v1/otlp/v1/metrics"}, commands.Streams{In: strings.NewReader(""), Out: &out, Err: &said})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, said.String())
	}
	at := 0
	for _, part := range []string{"groups:\n  - name: watchdog\n    interval: 30s\n    rules:\n      - alert: Watchdog\n", "  - name: platform-page-path\n", "\n---\n", "receiver: platform-health", "receiver: heartbeat", "continue: true",
		"receiver: aiops\n", `credentials_file: "/etc/alertmanager/aiops-token"`, "\n---\n", "watchdog: expected, watchdogRoute: {groupInterval: 2m0s, repeatInterval: 30s}, watchdogTimeout: 13m30s"} {
		i := strings.Index(out.String()[at:], part)
		if i < 0 {
			t.Fatalf("no %q after the parts before it in\n%s", part, out.String())
		}
		at += i
	}
}

// The rules read a series that the kernel exports where its row telemetry-otlp is on. With the address of the
// store the snippet has the patch of that row, and without it no rule that would fire for ever.
func TestTheSeriesOfTheRules(t *testing.T) {
	for _, metrics := range []string{"https://prometheus.example.internal/api/v1/otlp/v1/metrics", ""} {
		rec, p := fake.New()
		kerneltest.Mount(kerneltest.New(t), p, row.Plugin)
		var out, said bytes.Buffer
		argv := []string{"platform-health", "snippet", "--ingest", "https://aiops.example.com/v1/ingest/signal-ingest-alert-webhook", "--platform-health", "none"}
		if metrics != "" {
			argv = append(argv, "--metrics", metrics)
		}
		if code, _ := rec.Dispatch(t.Context(), argv, commands.Streams{In: strings.NewReader(""), Out: &out, Err: &said}); code != 0 {
			t.Fatalf("exit %d: %s", code, said.String())
		}
		patch := strings.Contains(out.String(), `- {id: telemetry-otlp, enabled: true, config: {metrics: {endpoint: "`+metrics+`"}, traces: {endpoint: ""}, logs: {endpoint: ""}}}`)
		if rule := strings.Contains(out.String(), "PagePathSilent\n"); rule != (metrics != "") || patch != rule || !rule && !strings.Contains(out.String(), "--metrics") {
			t.Errorf("with the store %q it prints\n%s", metrics, out.String())
		}
	}
}
