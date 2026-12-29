// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/dist/contrib"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
)

// The driver takes -write and --write, as the Go flag syntax does, and refuses a
// call with no directory.
func TestFlags(t *testing.T) {
	for _, flag := range []string{"-write", "--write"} {
		var out strings.Builder
		if err := run([]string{flag, t.TempDir()}, &out); err != nil || !strings.HasPrefix(out.String(), "plugingen: 0 plugins") {
			t.Errorf("%s on a directory with no plugin: %v, %q", flag, err, out.String())
		}
	}
	if err := run([]string{"--write"}, io.Discard); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Errorf("no directory: %v", err)
	}
}

// dirs maps each plugin of the release table, of the test distribution and of the
// test release to its directory: one plugin per directory (ADR-048 decision 18).
var dirs = map[string]string{
	"aiops/loader":                          "loader",
	"aiops/clock":                           "plugins/clock",
	"aiops/config-refs":                     "plugins/config-refs",
	"aiops/readiness":                       "plugins/readiness",
	"aiops/reload":                          "plugins/reload",
	"aiops/reload-watch-files":              "plugins/reload-watch-files",
	"aiops/identity-site-operator":          "plugins/identity-site-operator",
	"aiops/restart-policy":                  "plugins/restart-policy",
	"aiops/remote":                          "plugins/remote",
	"aiops/sidecars-static":                 "plugins/sidecars-static",
	"aiops/cli":                             "plugins/cli",
	"aiops/command-profile":                 "plugins/command-profile",
	"aiops/command-plugin":                  "plugins/command-plugin",
	"aiops/command-trust":                   "plugins/command-trust",
	"aiops/command-agent":                   "plugins/command-agent",
	"aiops/command-index":                   "plugins/command-index",
	"aiops/command-audit":                   "plugins/command-audit",
	"aiops/command-dist":                    "plugins/command-dist",
	"aiops/command-key":                     "plugins/command-key",
	"aiops/operations":                      "plugins/operations",
	"aiops/sql-postgres":                    "plugins/sql-postgres",
	"aiops/sql-platform":                    "plugins/sql-platform",
	"aiops/durable":                         "plugins/durable",
	"aiops/kek-local-file":                  "plugins/kek-local-file",
	"aiops/kv-postgres":                     "plugins/kv-postgres",
	"aiops/secrets":                         "plugins/secrets",
	"aiops/limiter":                         "plugins/limiter",
	"aiops/telemetry":                       "plugins/telemetry",
	"aiops/plugin-index":                    "plugins/plugin-index",
	"aiops/plugin-inventory":                "plugins/plugin-inventory",
	"aiops/plugin-manager":                  "plugins/plugin-manager",
	"aiops/telemetry-otlp":                  "plugins/telemetry-otlp",
	"aiops/log-export":                      "plugins/log-export",
	"aiops/blob-s3":                         "plugins/blob-s3",
	"aiops/jobs-queue":                      "plugins/jobs-queue",
	"aiops/events-outbox":                   "plugins/events-outbox",
	"aiops/audit-chain":                     "plugins/audit-chain",
	"aiops/fleet":                           "plugins/fleet",
	"aiops/approval":                        "plugins/approval",
	"aiops/change-hub":                      "plugins/change-hub",
	"aiops/credential-lease":                "plugins/credential-lease",
	"aiops/approval-surface-api":            "plugins/approval-surface-api",
	"aiops/remediation":                     "plugins/remediation",
	"aiops/verify-readback":                 "plugins/verify-readback",
	"aiops/verify-alert-cleared":            "plugins/verify-alert-cleared",
	"aiops/lease-kubernetes":                "plugins/lease-kubernetes",
	"aiops/remediation-executor-kubernetes": "plugins/remediation-executor-kubernetes",
	"aiops/fleet-agentapi":                  "plugins/fleet-agentapi",
	"aiops/fleet-composer":                  "plugins/fleet-composer",
	"aiops/fleet-sweeper":                   "plugins/fleet-sweeper",
	"aiops/command-fleet":                   "plugins/command-fleet",
	"aiops/http-server":                     "plugins/http-server",
	"aiops/dialer-guarded":                  "plugins/dialer-guarded",
	"aiops/metrics-query-http":              "plugins/metrics-query-http",
	"aiops/logs-query-http":                 "plugins/logs-query-http",
	"aiops/pii-pseudonym":                   "plugins/pii-pseudonym",
	"aiops/notifications":                   "plugins/notifications",
	"aiops/notifier-webhook":                "plugins/notifier-webhook",
	"aiops/notifier-email":                  "plugins/notifier-email",
	"aiops/tenant-handle":                   "plugins/tenant-handle",
	"aiops/tenant-directory":                "plugins/tenant-directory",
	"aiops/admin-api":                       "plugins/admin-api",
	"aiops/tenant-lifecycle":                "plugins/tenant-lifecycle",
	"aiops/update-check":                    "plugins/update-check",
	"aiops/web":                             "plugins/web",
	"aiops/tenant-trees":                    "plugins/tenant-trees",
	"aiops/identity":                        "plugins/identity",
	"aiops/auth":                            "plugins/auth",
	"aiops/auth-endpoints":                  "plugins/auth-endpoints",
	"aiops/auth-keys":                       "plugins/auth-keys",
	"aiops/gateway-renderer":                "plugins/gateway-renderer",
	"aiops/stack-provisioning":              "plugins/stack-provisioning",
	"aiops/identity-oidc":                   "plugins/identity-oidc",
	"aiops/identity-service-token":          "plugins/identity-service-token",
	"aiops/example-create-listener":         "test/dist/plugins/create-listener",
	"aiops-test/tenants-test":               "test/dist/plugins/tenants-test",
	"aiops-test/tenant-toy":                 "test/dist/plugins/tenant-toy",
	"aiops-test/durable-toy":                "test/dist/plugins/durable-toy",
	"aiops-test/sql-probe":                  "test/dist/plugins/sql-probe",
	"aiops-test/tenant-probe":               "test/dist/plugins/tenant-probe",
	"aiops-test/tenant-rogue":               "test/dist/plugins/tenant-rogue",
	"aiops-test/kv-test":                    "test/dist/plugins/kv-test",
	"aiops-test/secrets-probe":              "test/dist/plugins/secrets-probe",
	"aiops-test/kv-probe":                   "test/dist/plugins/kv-probe",
	"aiops-test/fleet-probe":                "test/dist/plugins/fleet-probe",
	"aiops-test/freeze-toy":                 "test/dist/plugins/freeze-toy",
	"aiops-test/freeze-tree":                "test/dist/plugins/freeze-tree",
	"aiops-test/limiter-probe":              "test/dist/plugins/limiter-probe",
	"aiops-test/dialer-probe":               "test/dist/plugins/dialer-probe",
	"aiops-test/annotations-probe":          "test/dist/plugins/annotations-probe",
	"aiops-test/query-probe":                "test/dist/plugins/query-probe",
	"aiops-test/telemetry-probe":            "test/dist/plugins/telemetry-probe",
	"aiops-test/index-probe":                "test/dist/plugins/index-probe",
	"aiops-test/inventory-probe":            "test/dist/plugins/inventory-probe",
	"aiops-test/manager-probe":              "test/dist/plugins/manager-probe",
	"aiops-test/blob-probe":                 "test/dist/plugins/blob-probe",
	"aiops-test/jobs-test":                  "test/dist/plugins/jobs-test",
	"aiops-test/jobs-probe":                 "test/dist/plugins/jobs-probe",
	"aiops-test/events-test":                "test/dist/plugins/events-test",
	"aiops-test/events-poll":                "test/dist/plugins/events-poll",
	"aiops-test/events-subscriber":          "test/dist/plugins/events-subscriber",
	"aiops-test/llm-probe":                  "test/dist/plugins/llm-probe",
	"aiops-test/notifiers-probe":            "test/dist/plugins/notifiers-probe",
	"aiops-test/lease-static":               "test/dist/plugins/lease-static",
	"aiops-test/executor-noop":              "test/dist/plugins/executor-noop",
	"aiops-test/changes-probe":              "test/dist/plugins/changes-probe",
	"aiops-test/approval-probe":             "test/dist/plugins/approval-probe",
	"aiops-test/load":                       "test/dist/plugins/load",
	"aiops-test/load-driver":                "test/dist/plugins/load-driver",
	"aiops-test/ledger":                     "test/dist/plugins/ledger",
	"aiops-test/ledger-two":                 "test/dist/plugins/ledger-two",
	"aiops-test/events-probe":               "test/dist/plugins/events-probe",
	"aiops-test/audit-test":                 "test/dist/plugins/audit-test",
	"aiops-test/audit-probe":                "test/dist/plugins/audit-probe",
	"aiops-test/http-probe":                 "test/dist/plugins/http-probe",
	"aiops-test/gateway-probe":              "test/dist/plugins/gateway-probe",
	"aiops-test/tokens-probe":               "test/dist/plugins/tokens-probe",
	"aiops-test/toy-provider":               "test/dist/plugins/toy-provider",
	"aiops-test/toy-consumer":               "test/dist/plugins/toy-consumer",
	"aiops-test/toy-spine":                  "test/dist/plugins/toy-spine",
	"aiops-test/fail-apply":                 "test/dist/plugins/fail-apply",
	"aiops-test/panic-apply":                "test/dist/plugins/panic-apply",
	"aiops-test/slow-apply":                 "test/dist/plugins/slow-apply",
	"aiops-test/bad-config":                 "test/dist/plugins/bad-config",
	"aiops-test/rogue-approval":             "test/dist/plugins/rogue-approval",
	"aiops-test/rogue-consumer":             "test/dist/plugins/rogue-consumer",
	"aiops-test/rogue-provider":             "test/dist/plugins/rogue-provider",
	"aiops-test/leaky-goroutine":            "test/dist/plugins/leaky-goroutine",
	"aiops-test/slow-dispose":               "test/dist/plugins/slow-dispose",
	"aiops-test/unserved-version":           "test/dist/plugins/unserved-version",
	"aiops-test/unsigned-row":               "test/dist/plugins/unsigned-row",
	"aiops-test/foreign-attestation":        "test/dist/plugins/foreign-attestation",
	"aiops-test/test-state":                 "test/dist/plugins/teststate",
	"aiops-test/test-submit":                "test/dist/plugins/testsubmit",
	"aiops-test/probe-provider":             "test/dist/plugins/probe-provider",
	"aiops/example-dispatch":                "examples/dispatch",
	"aiops/example-echoer":                  "examples/echoer",
	"aiops/example-scoped":                  "examples/scoped",
	"aiops/example-stamper":                 "examples/stamper",
	"aiops/example-caller":                  "examples/caller",
	"aiops/command-cluster":                 "plugins/command-cluster",
	"aiops/command-findings":                "plugins/command-findings",
	"aiops/command-platform-health":         "plugins/command-platform-health",
	"aiops/command-signals":                 "plugins/command-signals",
	"aiops/signal-core":                     "plugins/signal-core",
	"aiops/signal-ingest-alert-webhook":     "plugins/signal-ingest-alert-webhook",
	"aiops/signal-ingest-generic-json":      "plugins/signal-ingest-generic-json",
	"aiops/signal-ingest-gitops-webhook":    "plugins/signal-ingest-gitops-webhook",
	"aiops/signal-ingest-policyreport":      "plugins/signal-ingest-policyreport",
	"aiops/correlate":                       "plugins/correlate",
	"aiops/storm-mode":                      "plugins/storm-mode",
	"aiops/compliance":                      "plugins/compliance",
	"aiops/chat":                            "plugins/chat",
	"aiops/chat-surface-slack":              "plugins/chat-surface-slack",
	"aiops/chat-commands-slack":             "plugins/chat-commands-slack",
	"aiops/identity-link-slack":             "plugins/identity-link-slack",
	"aiops/approval-surface-slack":          "plugins/approval-surface-slack",
	"aiops/notifier-slack":                  "plugins/notifier-slack",
	"aiops/command-slack":                   "plugins/command-slack",
	"aiops-test/pages-probe":                "test/dist/plugins/pages-probe",
	"aiops/casefile":                        "plugins/casefile",
	"aiops/router":                          "plugins/router",
	"aiops/command-incident":                "plugins/command-incident",
	"aiops-test/compliance-probe":           "test/dist/plugins/compliance-probe",
	"aiops/tools":                           "plugins/tools",
	"aiops/agent-runs":                      "plugins/agent-runs",
	"aiops/ask-api":                         "plugins/ask-api",
	"aiops/command-ask":                     "plugins/command-ask",
	"aiops/tool-kubernetes-read":            "plugins/tool-kubernetes-read",
	"aiops-test/tools-probe":                "test/dist/plugins/tools-probe",
	"aiops-test/chat-probe":                 "test/dist/plugins/chat-probe",

	"aiops/fleet-template-ebpf-profiles":   "plugins/fleet-template-ebpf-profiles",
	"aiops/fleet-template-ebpf-traces":     "plugins/fleet-template-ebpf-traces",
	"aiops/fleet-template-host-logs":       "plugins/fleet-template-host-logs",
	"aiops/fleet-template-host-metrics":    "plugins/fleet-template-host-metrics",
	"aiops/fleet-template-otlp-receiver":   "plugins/fleet-template-otlp-receiver",
	"aiops/fleet-template-self-monitoring": "plugins/fleet-template-self-monitoring",
	"aiops/llm-gateway":                    "plugins/llm-gateway",
	"aiops/llm-provider-openai-compatible": "plugins/llm-provider-openai-compatible",
	"aiops/llm-provider-replay":            "plugins/llm-provider-replay",
	"aiops/tool-metrics-query":             "plugins/tool-metrics-query",
	"aiops/tool-logs-query":                "plugins/tool-logs-query",
	"aiops/tool-traces-query":              "plugins/tool-traces-query",
	"aiops/tool-mcp":                       "plugins/tool-mcp",
	"aiops/command-eval":                   "plugins/command-eval",
	"aiops/harness-native":                 "plugins/harness-native",
	"aiops/loop-budget":                    "plugins/loop-budget",
	"aiops/loop-compaction":                "plugins/loop-compaction",
	"aiops/loop-repeat-guard":              "plugins/loop-repeat-guard",
	"aiops/loop-tool-failures":             "plugins/loop-tool-failures",
	"aiops-test/harness-toy":               "test/dist/plugins/harness-toy",
	"aiops/example-rogue-agent":            "test/dist/plugins/rogue-agent",
	"aiops/content":                        "plugins/content",
	"aiops/annotator":                      "plugins/annotator",
	"aiops/context-pack":                   "plugins/context-pack",
	"aiops/tool-change-lookup":             "plugins/tool-change-lookup",
	"aiops/tool-oncall-who":                "plugins/tool-oncall-who",
	"aiops/tool-runbook-fetch":             "plugins/tool-runbook-fetch",
	"aiops/rca-contract":                   "plugins/rca-contract",
	"aiops/paging":                         "plugins/paging",
	"aiops/on-call-provider-external":      "plugins/on-call-provider-external",
	"aiops/harness-external":               "plugins/harness-external",
	"aiops/tools-mcp-facade":               "plugins/tools-mcp-facade",
	"aiops/command-harness":                "plugins/command-harness",
	"aiops/command-dead-man":               "plugins/command-dead-man",
	"aiops/command-change":                 "plugins/command-change",
	"aiops/command-lease":                  "plugins/command-lease",
	"aiops/command-login":                  "plugins/command-login",
}

// Every plugin of the module tables, the release table of dist, the test plugins of
// test/dist and the toy plugins of the test release, has a plugin.yaml beside its
// package with its id, the seven generated fields and no S1 field, and the generated
// cycle test beside it (ADR-060 decisions 11, 13, 28 and 44). The parity step of make
// check and of CI, which this command runs, holds their content to what plugingen
// writes.
func TestEveryPluginOfTheModuleTablesHasAGeneratedManifest(t *testing.T) {
	root := filepath.Join("..", "..")
	var ids []string
	for _, m := range testdist.Modules() { // the release table, the test plugins and the toy plugins
		ids = append(ids, m.Plugin.ID)
	}
	var listed []string
	for id := range dirs {
		listed = append(listed, id)
	}
	slices.Sort(ids)
	slices.Sort(listed)
	if !slices.Equal(ids, listed) {
		t.Fatalf("the module tables hold %v, this test lists %v", ids, listed)
	}
	found, err := pluginDirs([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	for id, dir := range dirs {
		src, err := os.ReadFile(filepath.Join(root, dir, "plugin.yaml"))
		if err != nil {
			t.Errorf("%s: %v", id, err)
			continue
		}
		var m map[string]any
		if err := yaml.Unmarshal(src, &m); err != nil {
			t.Errorf("%s: %v", id, err)
			continue
		}
		if m["id"] != id {
			t.Errorf("%s/plugin.yaml: id %v", dir, m["id"])
		}
		for _, f := range []string{"uses", "provides", "registers", "hooks", "configSchema", "durable", "requires"} {
			if _, ok := m[f]; !ok {
				t.Errorf("%s/plugin.yaml: no %s", dir, f)
			}
		}
		if _, ok := m["needs"]; ok {
			t.Errorf("%s/plugin.yaml: the S1 field needs is left", dir)
		}
		if _, err := os.Stat(filepath.Join(root, dir, plugingen.CycleFile)); err != nil {
			t.Errorf("%s: %v", dir, err)
		}
		if !slices.Contains(found, filepath.Join(root, dir)) {
			t.Errorf("%s: the parity step does not find it", dir)
		}
	}
}

// A plugin that reads secrets declares its scope, or purge leaves them where they are and says
// that all is gone (07-c4-plugin-sdk.md section 3, runtime and durable effects).
func TestAReaderOfSecretsDeclaresItsScope(t *testing.T) {
	for id, dir := range dirs {
		src, err := os.ReadFile(filepath.Join("..", "..", dir, "plugin.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			Uses    []struct{ Key string }
			Durable []struct{ Kind string }
		}
		if err := yaml.Unmarshal(src, &m); err != nil {
			t.Fatal(err)
		}
		if id == "aiops-test/secrets-probe" { // it resolves the key and reads nothing
			continue
		}
		if slices.Contains(m.Uses, struct{ Key string }{"secrets"}) && !slices.Contains(m.Durable, struct{ Kind string }{"secretScope"}) {
			t.Errorf("%s uses the key secrets and declares no secretScope: its Spec needs Durable with Secrets", id)
		}
	}
}

// A release serves no definition outside sdk/def: the test definitions are fixtures of
// the launcher's tests at suite revision 0, so the check fails when a release's signed
// manifest links a package that holds a definition.yaml anywhere else (ADR-060
// decisions 28 and 55). The test distribution serves its two.
func TestAReleaseServesOnlyTheDefinitionsOfTheSDK(t *testing.T) {
	root := filepath.Join("..", "..")
	release, err := os.ReadFile(filepath.Join(root, "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := servesOnlySDK(root, release); err != nil {
		t.Fatalf("the release: %v", err)
	}
	if err := servesOnlySDK(root, testdist.Signed); err == nil ||
		!strings.Contains(err.Error(), "test/dist/def/spine/v0, github.com/mutex-solutions/aiops-platform/test/dist/def/toy/v0") {
		t.Fatalf("the test distribution as a release: %v", err)
	}
	if err := servesOnlySDK(root, []byte("x: [")); err == nil {
		t.Fatal("a malformed manifest passes")
	}
}

// The release module table is generated into dist/ from the modules of dist/dist.yaml
// and committed, and the parity step of make check and of CI, which this command runs,
// fails when it differs (ADR-060 decision 20). The release lists no package under
// examples/ or test/, so the shipped table gains nothing (ADR-060 decision 38). The input
// of the test release, test/release/dist.yaml, has the same form: the release table plus
// the dispatcher, the two instantiable echoers, the caller, teststate, the provider of the
// test definition probe, events-poll, the events subscriber and the rows of the test bundle
// infra-load, the two ledgers among them, with every binding, every listener of a sealed hook
// and the required set of the release; its table generates too, and a module that declares no
// plugin is refused.
func TestReleaseTableIsGenerated(t *testing.T) {
	root := filepath.Join("..", "..")
	read := func(p string) []byte {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	input := read("dist/dist.yaml")
	if got, err := table(root, input); err != nil || !bytes.Equal(got, read("dist/modules.go")) {
		t.Fatalf("dist/modules.go is not what plugingen writes from dist/dist.yaml: %v", err)
	}
	rel, err := boot.ParseDist("dist.yaml", input)
	if err != nil || slices.ContainsFunc(rel.Modules, func(m string) bool { return strings.Contains(m, "/examples/") || strings.Contains(m, "/test/") }) {
		t.Fatalf("the release lists %v (%v)", rel.Modules, err)
	}
	data := read("test/release/dist.yaml")
	tst, err := boot.ParseDist("test/release/dist.yaml", data)
	if err != nil {
		t.Fatal(err)
	}
	toys := []string{modPath + "/examples/caller", modPath + "/examples/dispatch", modPath + "/examples/echoer", modPath + "/examples/scoped", modPath + "/test/dist/plugins/events-poll",
		modPath + "/test/dist/plugins/events-subscriber", modPath + "/test/dist/plugins/kv-test", modPath + "/test/dist/plugins/ledger",
		modPath + "/test/dist/plugins/ledger-two", modPath + "/test/dist/plugins/load",
		modPath + "/test/dist/plugins/load-driver", modPath + "/test/dist/plugins/probe-provider", modPath + "/test/dist/plugins/teststate",
		modPath + "/test/dist/plugins/testsubmit"}
	if want := slices.Sorted(slices.Values(slices.Concat(rel.Modules, toys))); !slices.Equal(tst.Modules, want) {
		t.Errorf("the test release lists %v, want %v", tst.Modules, want)
	}
	listeners := func(d boot.DistManifest) (out []boot.Binding) {
		for _, h := range d.SealedHooks {
			out = append(out, boot.Binding{Key: h.Hook, Plugins: h.Plugins})
		}
		return out
	}
	for _, side := range []struct {
		name     string
		rel, tst []boot.Binding
	}{{"providers", rel.Providers, tst.Providers}, {"consumers", rel.Consumers, tst.Consumers}, {"listeners", listeners(rel), listeners(tst)}} {
		for _, b := range side.rel {
			i := slices.IndexFunc(side.tst, func(x boot.Binding) bool { return x.Key == b.Key })
			if i < 0 || slices.ContainsFunc(b.Plugins, func(id string) bool { return !slices.Contains(side.tst[i].Plugins, id) }) {
				t.Errorf("the test release binds %s %s to less than the release's %v", side.name, b.Key, b.Plugins)
			}
		}
	}
	if len(tst.SealedHooks) != len(rel.SealedHooks) || !slices.Equal(tst.RequiredKeys, rel.RequiredKeys) || !slices.Equal(tst.RequiredRows, rel.RequiredRows) {
		t.Errorf("the test release has other sealed hooks or another required set: %+v", tst)
	}
	if src, err := table(root, data); err != nil || !bytes.Contains(src, []byte(`"`+modPath+`/test/dist/plugins/teststate"`)) {
		t.Errorf("the table of the test release: %v", err)
	}
	if _, err := table(root, []byte("modules: ["+modPath+"/boot]\n")); err == nil || !strings.Contains(err.Error(), modPath+"/boot declares no plugin") {
		t.Errorf("a module that declares no plugin: %v", err)
	}
}

// The release module table hands on its factory, Proxy of the package that declares
// aiops/remote, in one function more beside Modules, and nil for a table that holds no
// aiops/remote. A function of that name in a package of any other id is not read, and a
// package of aiops/remote that declares none, here one of that form under another name,
// is refused (ADR-044 decision 39). The packages are written here, so no proxy code is
// needed.
func TestTheTableHandsOnItsFactory(t *testing.T) {
	clock, err := os.ReadFile(filepath.Join("..", "..", "plugins", "clock", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	const proxy = "\nfunc Proxy(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error) { return kernel.Plugin{}, nil }\n"
	for dir, p := range map[string][2]string{"remote": {"aiops/remote", proxy}, "other": {"aiops/other", proxy}, "bare": {"aiops/remote", strings.Replace(proxy, "Proxy", "Build", 1)}} {
		d := filepath.Join(root, "plugins", dir)
		man := strings.Replace(string(clock), "id: aiops/clock", "id: "+p[0], 1)
		code := "package " + dir + "\n\nimport (\n\tlaunch \"" + modPath + "/sdk/def/launch/v0\"\n\t\"" + modPath + "/sdk/kernel\"\n)\n\nvar Plugin kernel.Plugin\n" + p[1]
		if err := errors.Join(os.MkdirAll(d, 0o755), os.WriteFile(filepath.Join(d, "plugin.yaml"), []byte(man), 0o644),
			os.WriteFile(filepath.Join(d, "plugin.go"), []byte(code), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	input := func(dirs ...string) []byte {
		for i, d := range dirs {
			dirs[i] = modPath + "/plugins/" + d
		}
		return []byte("modules: [" + strings.Join(dirs, ", ") + "]\n")
	}
	const fn = "func Remote() func(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error) {\n\treturn "
	if got, err := table(root, input("other", "remote")); err != nil || !bytes.Contains(got, []byte(fn+"p1.Proxy\n}")) {
		t.Errorf("the table of aiops/remote and of another plugin that declares Proxy: %v\n%s", err, got)
	}
	if got, err := table(root, input("other")); err != nil || !bytes.Contains(got, []byte(fn+"nil\n}")) {
		t.Errorf("a table with no aiops/remote: %v\n%s", err, got)
	}
	if _, err := table(root, input("bare")); err == nil || !strings.Contains(err.Error(), modPath+"/plugins/bare declares aiops/remote and no func Proxy") {
		t.Errorf("aiops/remote with no factory: %v", err)
	}
}

// The module table of aiops-contrib is generated from the contrib input: the release's
// table, then an entry of each contrib module in the order of the input, its value by what
// its package declares and its manifest and its rows as text, since no package embeds a file of another
// module. A directory of contrib/ that holds no plugin, one whose id is not that of its
// directory, and one whose go.mod names another module are refused.
func TestTheContribTableIsGenerated(t *testing.T) {
	clock, err := os.ReadFile(filepath.Join("..", "..", "plugins", "clock", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	manifest, bundle := map[string]string{}, map[string]string{}
	for dir, p := range map[string][3]string{"alpha": {"contrib/alpha", "contrib/alpha", "var Plugin kernel.Plugin"}, "rowless": {"contrib/rowless", "contrib/rowless", "var Plugin kernel.Plugin"}, "beta-two": {"contrib/beta-two", "contrib/beta-two", "func New() kernel.Plugin { return kernel.Plugin{} }"},
		"other": {"contrib/alpha", "contrib/other", "var Plugin kernel.Plugin"}, "moved": {"contrib/moved", "contrib/away", "var Plugin kernel.Plugin"}, "bare": {"contrib/bare", "contrib/bare", ""}} {
		d := filepath.Join(root, "contrib", dir)
		manifest[dir] = strings.NewReplacer("id: aiops/clock", "id: "+p[0], "{id: aiops}", "{id: contrib}").Replace(string(clock))
		if bundle[dir] = "- insert:\n    - {id: " + dir + ", plugin: " + p[0] + ", roles: [api], enabled: false}\n"; dir == "rowless" {
			bundle[dir] = ""
		}
		if err := errors.Join(os.MkdirAll(d, 0o755), os.WriteFile(filepath.Join(d, "plugin.yaml"), []byte(manifest[dir]), 0o644), os.WriteFile(filepath.Join(d, "bundle.yaml"), []byte(bundle[dir]), 0o644),
			os.WriteFile(filepath.Join(d, "go.mod"), []byte("module "+modPath+"/"+p[1]+"\n"), 0o644),
			os.WriteFile(filepath.Join(d, "plugin.go"), []byte("package x\n\nimport \""+modPath+"/sdk/kernel\"\n\n"+p[2]+"\n"), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	input := func(names ...string) []byte {
		s := "extends: dist.yaml\ncontrib:\n"
		for _, n := range names {
			s += "  - " + modPath + "/contrib/" + n + "\n"
		}
		return []byte(s)
	}
	got, err := contribTable(root, input("alpha", "beta-two"))
	for _, want := range []string{"\tp0 \"" + modPath + "/contrib/alpha\"\n\tp1 \"" + modPath + "/contrib/beta-two\"\n",
		fmt.Sprintf("append(dist.Modules(),\n\t\tdist.Module{Plugin: p0.Plugin, Manifest: []byte(%q), Bundle: []byte(%q)},\n\t\tdist.Module{Plugin: p1.New(), Manifest: []byte(%q), Bundle: []byte(%q)},\n",
			manifest["alpha"], bundle["alpha"], manifest["beta-two"], bundle["beta-two"])} {
		if err != nil || !bytes.Contains(got, []byte(want)) {
			t.Fatalf("the contrib table: %v, want %q in\n%s", err, want, got)
		}
	}
	if got, err := contribTable(root, []byte("extends: dist.yaml\n")); err != nil || !bytes.Contains(got, []byte("return dist.Modules()\n")) {
		t.Errorf("the table of an input with no contrib module: %v\n%s", err, got)
	}
	for name, want := range map[string]string{"absent": "contrib/absent declares no plugin", "bare": "contrib/bare declares no plugin",
		"rowless": "bundle.yaml of contrib/rowless", "other": "contrib/other declares the id contrib/alpha", "moved": "contrib/moved/go.mod names no such module"} {
		if _, err := contribTable(root, input(name)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
}

// The module table of aiops-contrib in the repository is what plugingen writes from the
// contrib input, and holds the plugins of the release and one of each contrib module, each
// id contrib/<name>, as the signed manifest that the binary embeds does. The parity step
// holds that manifest to the builder's, as it holds that of aiops.
func TestTheContribTableIsThatOfTheInput(t *testing.T) {
	root := filepath.Join("..", "..")
	read := func(p string) []byte {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	input := read("dist/contrib.yaml")
	if got, err := contribTable(root, input); err != nil || !bytes.Equal(got, read("dist/contrib/modules.go")) {
		t.Errorf("dist/contrib/modules.go is not what plugingen writes from dist/contrib.yaml: %v", err)
	}
	mods, err := builder.ReadContrib(input)
	if err != nil {
		t.Fatal(err)
	}
	reg, signed, _, err := contrib.Load()
	if err != nil {
		t.Fatal(err)
	}
	var added []string
	for id := range reg.Modules {
		if !strings.HasPrefix(id, "aiops/") {
			added = append(added, modPath+"/"+id)
		}
	}
	d, err := boot.ReadDistribution("dist/contrib/distribution.yaml", signed)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(added)
	if want := slices.Sorted(slices.Values(mods)); !slices.Equal(added, want) || len(d.Plugins) != len(reg.Modules) || len(reg.Modules) != len(dist.Modules())+len(mods) {
		t.Errorf("aiops-contrib adds %v, want %v; its table holds %d plugins and its manifest %d", added, want, len(reg.Modules), len(d.Plugins))
	}
}

// In a repository that holds contrib/hello as a pull request adds it, plugingen writes the
// module table of aiops-contrib, which compiles, and its signed distribution manifest on
// that of aiops: the plugins of the release with the statements they have there, then
// contrib/hello with the suite that ran on it in its own module, every module of the
// repository with no version and no sum, and the bindings of the release. The parity step
// then passes on both files and fails on a manifest that differs (ADR-060 decision 20).
func TestTheContribDistributionInTheRepository(t *testing.T) {
	if testing.Short() {
		t.Skip("copies the repository and fills a module source; make builder runs it")
	}
	const version = "v0.2.0-contrib.tree"
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	if err := builder.Serve(repo, version, src); err != nil {
		t.Fatal(err)
	}
	modsrc.Fill(t, repo, src)
	root := modsrc.Tree(t, repo, src, "hello", version)
	read := func(p string) []byte {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	table, err := contribTable(root, read("dist/contrib.yaml"))
	if err == nil {
		err = os.WriteFile(filepath.Join(root, "dist", "contrib", "modules.go"), table, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	aiops := read("dist/distribution.yaml")
	out, err := distribution(builder.Go{Dir: root}, "./cmd/aiops-contrib", "dist/contrib", aiops, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := distribution(builder.Go{Dir: root}, "./cmd/aiops-contrib", "dist/contrib", aiops, false); err != nil {
		t.Errorf("the parity of the manifest just written: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "dist", "contrib", "distribution.yaml"), aiops, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := distribution(builder.Go{Dir: root}, "./cmd/aiops-contrib", "dist/contrib", aiops, false); err == nil || !strings.Contains(err.Error(), "differs from what plugingen writes") {
		t.Errorf("the parity of another manifest: %v", err)
	}
	have, err := boot.ReadDistribution("dist/contrib/distribution.yaml", out)
	if err != nil {
		t.Fatal(err)
	}
	want, err := boot.ReadDistribution("dist/distribution.yaml", aiops)
	if err != nil {
		t.Fatal(err)
	}
	p := have.Plugins["contrib/hello"]
	if p.Package != modPath+"/contrib/hello" || !bytes.Equal(p.Manifest, read("contrib/hello/plugin.yaml")) || !bytes.Contains(p.Attestation, []byte(`"halves":["obligations"]`)) {
		t.Errorf("the entry of the contrib plugin: %+v", p)
	}
	delete(have.Plugins, "contrib/hello")
	if !reflect.DeepEqual(have.Plugins, want.Plugins) || !reflect.DeepEqual(have.Release, want.Release) || !reflect.DeepEqual(have.Pins, want.Pins) || !reflect.DeepEqual(have.Serves, want.Serves) {
		t.Error("the contrib manifest differs from that of aiops in more than the contrib plugin")
	}
	i := slices.IndexFunc(have.Modules, func(m boot.DistModule) bool { return m.Path == modPath+"/contrib/hello" })
	if i < 0 || have.Modules[i].Version != "" || have.Modules[i].Replace == nil {
		t.Errorf("the module of the contrib plugin in the repository, index %d of %v", i, have.Modules)
	}
	cmd := exec.Command("go", "vet", "./dist/contrib", "./cmd/aiops-contrib")
	cmd.Dir = root
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("the generated table does not compile: %v\n%s", err, b)
	}
}

// A directory that holds a plugin.toml is the directory of a plugin of another language:
// its plugin.yaml is written by aiops-sdk manifest from plugin.toml and the decorators,
// not from a Go value, so plugingen neither reads it nor writes a generated half into it
// (ADR-048 decision 26; ADR-063 decision 17; G4-D46).
func TestADirectoryThatHoldsAPluginTomlIsSkipped(t *testing.T) {
	root := t.TempDir()
	goPlugin := filepath.Join(root, "go-plugin")
	otherPlugin := filepath.Join(root, "other-plugin")
	for _, dir := range []string{goPlugin, otherPlugin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte("manifestVersion: \"1.0\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(otherPlugin, "plugin.toml"), []byte("manifestVersion = \"1.0\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirs, err := pluginDirs([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{goPlugin}; !slices.Equal(dirs, want) {
		t.Fatalf("pluginDirs reads %v, want %v: the directory that holds plugin.toml is a plugin of another language and is skipped", dirs, want)
	}
}

// A connector pack has no code, and its manifest says so with runtimes: []. plugin check writes the generated
// half from its rows (07-c4-plugin-sdk.md section 8.4), so plugingen, which reads a Go value, leaves it.
func TestAPackWithNoCodeIsLeft(t *testing.T) {
	root := t.TempDir()
	for dir, manifest := range map[string]string{"pack": "runtimes: []\n", "plugin": "runtimes: [inproc]\n", "started": "manifestVersion: \"1.0\"\n"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, dir, "plugin.yaml"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dirs, err := pluginDirs([]string{root})
	if want := []string{filepath.Join(root, "plugin"), filepath.Join(root, "started")}; err != nil || !slices.Equal(dirs, want) {
		t.Fatalf("pluginDirs reads %v, %v, want %v", dirs, err, want)
	}
}
