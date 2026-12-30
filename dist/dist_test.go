// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// bindings returns the bindings and the required set of the signed manifest.
func bindings(t *testing.T, signed []byte) boot.DistManifest {
	t.Helper()
	d, err := boot.ReadDistribution("distribution.yaml", signed)
	if err != nil {
		t.Fatal(err)
	}
	return d.Bindings()
}

// A raw transaction and the mint of tenant handles have exactly these consumers in the release,
// and migrationSql has durable alone in the test release too, whose rows are more. An addition
// is a decision of its own, and no golden file says that one happened (ADR-064 decisions 7, 8
// and 43; ADR-065 decision 10; ADR-066 to 068 for the rows of S5 to S7;
// 03-c3-kernel.md section 4 for signal-core).
// TestThePrivilegedKeysHaveOneConsumer holds the keys that carry a privilege.
func TestTheKeysOfTheDatabaseHaveTheirConsumersAlone(t *testing.T) {
	_, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	of := func(man boot.DistManifest, key string) []string {
		i := slices.IndexFunc(man.Consumers, func(b boot.Binding) bool { return b.Key == key })
		if i < 0 {
			return nil
		}
		return slices.Sorted(slices.Values(man.Consumers[i].Plugins))
	}
	for key, want := range map[string][]string{
		"sqlDriver": {"aiops/audit-chain", "aiops/events-outbox", "aiops/jobs-queue", "aiops/kv-postgres"},
		"tenantMint": {"aiops/auth", "aiops/chat", "aiops/chat-surface-slack", "aiops/durable", "aiops/events-outbox", "aiops/fleet-agentapi", "aiops/fleet-sweeper", "aiops/http-server", "aiops/identity-link-slack", "aiops/jobs-queue", "aiops/llm-gateway", "aiops/paging",
			"aiops/remote", "aiops/secrets", "aiops/signal-core", "aiops/stack-provisioning", "aiops/tenant-directory", "aiops/tenant-lifecycle", "aiops/tenant-trees", "aiops/tool-mcp", "aiops/web"},
	} {
		if got := of(bindings(t, signed), key); !slices.Equal(got, want) {
			t.Errorf("the consumers of %s are %v, want %v", key, got, want)
		}
	}
	for _, file := range []string{"../test/release/dist.yaml", "../test/dist/dist.yaml"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		man, err := boot.ParseDist("dist.yaml", data)
		if err != nil {
			t.Fatal(err)
		}
		if got := of(man, "migrationSql"); !slices.Equal(got, []string{"aiops/durable"}) {
			t.Errorf("%s: the consumers of migrationSql are %v, want aiops/durable alone", file, got)
		}
	}
}

func TestLoadHoldsTheCoreRowsAndTheirBindings(t *testing.T) {
	reg, signed, lim, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	man := bindings(t, signed)
	for _, id := range []string{"aiops/loader", "aiops/clock", "aiops/config-refs", "aiops/readiness", "aiops/reload", "aiops/reload-watch-files", "aiops/restart-policy",
		"aiops/cli", "aiops/command-profile", "aiops/command-plugin", "aiops/command-trust", "aiops/command-dist", "aiops/command-key", "aiops/command-agent", "aiops/command-index", "aiops/command-audit", "aiops/command-ask", "aiops/command-eval", "aiops/command-incident", "aiops/command-dead-man", "aiops/command-change", "aiops/command-lease", "aiops/command-login", "aiops/command-fleet", "aiops/command-findings", "aiops/command-platform-health", "aiops/command-signals", "aiops/command-cluster",
		"aiops/operations", "aiops/remote", "aiops/sidecars-static",
		"aiops/chat-surface-slack", "aiops/chat-commands-slack", "aiops/identity-link-slack", "aiops/approval-surface-slack", "aiops/notifier-slack", "aiops/command-slack", "aiops/on-call-provider-external",
		"aiops/sql-postgres", "aiops/sql-platform", "aiops/durable", "aiops/tenant-handle", "aiops/kek-local-file", "aiops/secrets", "aiops/kv-postgres", "aiops/jobs-queue", "aiops/http-server", "aiops/identity", "aiops/identity-oidc", "aiops/identity-service-token", "aiops/identity-site-operator", "aiops/dialer-guarded", "aiops/events-outbox", "aiops/fleet", "aiops/fleet-agentapi", "aiops/fleet-sweeper", "aiops/fleet-composer", "aiops/log-export", "aiops/telemetry-otlp", "aiops/metrics-query-http", "aiops/logs-query-http",
		"aiops/llm-gateway", "aiops/llm-provider-openai-compatible", "aiops/llm-provider-replay", "aiops/plugin-index", "aiops/plugin-inventory", "aiops/plugin-manager", "aiops/pii-pseudonym", "aiops/audit-chain", "aiops/auth", "aiops/auth-endpoints", "aiops/auth-keys", "aiops/approval", "aiops/change-hub", "aiops/credential-lease", "aiops/approval-surface-api", "aiops/remediation", "aiops/verify-readback", "aiops/gateway-renderer", "aiops/stack-provisioning", "aiops/tenant-lifecycle", "aiops/tenant-directory", "aiops/tenant-trees", "aiops/admin-api", "aiops/notifications", "aiops/notifier-webhook", "aiops/notifier-email", "aiops/signal-core", "aiops/signal-ingest-alert-webhook", "aiops/signal-ingest-generic-json", "aiops/signal-ingest-gitops-webhook", "aiops/signal-ingest-policyreport", "aiops/correlate", "aiops/storm-mode", "aiops/compliance", "aiops/tools", "aiops/agent-runs", "aiops/ask-api", "aiops/casefile", "aiops/router", "aiops/chat", "aiops/tool-kubernetes-read", "aiops/lease-kubernetes", "aiops/remediation-executor-kubernetes", "aiops/verify-alert-cleared", "aiops/paging", "aiops/tool-metrics-query", "aiops/tool-logs-query", "aiops/tool-traces-query", "aiops/tool-mcp", "aiops/harness-native", "aiops/loop-budget", "aiops/loop-compaction", "aiops/loop-repeat-guard", "aiops/loop-tool-failures", "aiops/context-pack", "aiops/rca-contract", "aiops/content", "aiops/tool-change-lookup", "aiops/tool-oncall-who", "aiops/tool-runbook-fetch", "aiops/update-check"} {
		if _, ok := reg.Modules[id]; !ok {
			t.Errorf("%s is missing from the module table", id)
		}
	}
	if len(reg.Modules) != 133 || reg.LoaderConfig == nil || len(reg.Hooks) != 3 {
		t.Fatalf("%d modules, %d hooks", len(reg.Modules), len(reg.Hooks))
	}
	if !slices.Equal(man.RequiredRows, []string{"loader", "readiness", "reload", "restart-policy"}) ||
		!slices.Equal(man.RequiredKeys, []string{"approval", "audit", "clock", "configRefsResolvers", "durable", "events", "http", "identities", "jobs", "kek", "kv", "migrationSql", "pii", "platformSql", "secrets", "sql", "tenantMint", "tenants"}) {
		t.Fatalf("required set %+v", man)
	}
	if lim.LoadDeadline == 0 || lim.ShutdownBound == 0 {
		t.Fatalf("limits %+v", lim)
	}
	// plugin-manager alone submits to reload (ADR-067 decisions 2 and 11), beside the follower of the layer files that dev
	// has (ADR-062 decision 32), and tenant-trees takes part
	// in its verdicts (ADR-065 decision 6).
	if i := slices.IndexFunc(man.Consumers, func(b boot.Binding) bool { return b.Key == "reload" }); i < 0 || !slices.Equal(man.Consumers[i].Plugins, []string{"aiops/plugin-manager", "aiops/reload-watch-files", "aiops/tenant-trees"}) {
		t.Fatalf("consumers %+v", man.Consumers)
	}
	listeners := map[string][]string{}
	for _, h := range man.SealedHooks {
		listeners[h.Hook] = h.Plugins
	}
	if !slices.Equal(listeners["internal/config"], []string{"aiops/config-refs"}) || !slices.Contains(listeners["internal/status"], "aiops/readiness") {
		t.Fatalf("sealed hooks %v", listeners)
	}
	// appExit is consumer-bound, and the cli row requests the exit of aiopsctl with the
	// code of its command (ADR-061 decision 7).
	if i := slices.IndexFunc(man.Consumers, func(b boot.Binding) bool { return b.Key == "appExit" }); i < 0 || !slices.Contains(man.Consumers[i].Plugins, "aiops/cli") {
		t.Fatalf("consumers %+v", man.Consumers)
	}
	// operations is consumer-bound: the release lists the command rows that call the
	// operations library (ADR-061 decisions 15 and 20), and the two rows of the manager (ADR-067
	// decisions 2 and 14), of which admin-api and the administration of web alone reach plugin-manager (ADR-073 decision 23).
	if i := slices.IndexFunc(man.Consumers, func(b boot.Binding) bool { return b.Key == "operations" }); i < 0 ||
		!slices.Equal(man.Consumers[i].Plugins, []string{"aiops/command-agent", "aiops/command-dist", "aiops/command-index", "aiops/command-key", "aiops/command-plugin", "aiops/command-profile", "aiops/command-trust", "aiops/plugin-index", "aiops/plugin-manager"}) {
		t.Fatalf("consumers %+v", man.Consumers)
	}
	if i := slices.IndexFunc(man.Consumers, func(b boot.Binding) bool { return b.Key == "pluginManager" }); i < 0 || !slices.Equal(man.Consumers[i].Plugins, []string{"aiops/admin-api", "aiops/web"}) {
		t.Fatalf("consumers %+v", man.Consumers)
	}
	if i := slices.IndexFunc(man.Consumers, func(b boot.Binding) bool { return b.Key == "secretsAdmin" }); i < 0 ||
		!slices.Equal(man.Consumers[i].Plugins, []string{"aiops/admin-api", "aiops/plugin-manager", "aiops/web"}) {
		t.Fatalf("consumers %+v", man.Consumers)
	}
	// The operations library reaches the toolbox of the launcher through profileContext,
	// and no command row does (ADR-061 decisions 20 and 33); plugin-inventory reads the
	// committed composition through it (ADR-059 decision 55).
	if i := slices.IndexFunc(man.Consumers, func(b boot.Binding) bool { return b.Key == "profileContext" }); i < 0 ||
		!slices.Equal(man.Consumers[i].Plugins, []string{"aiops/loader", "aiops/operations", "aiops/plugin-inventory", "aiops/readiness", "aiops/reload", "aiops/reload-watch-files"}) {
		t.Fatalf("consumers %+v", man.Consumers)
	}
}

// The release ships aiops-core, aiops-cli and the cli profile, which lists the two in that
// order (ADR-061 decision 29; ADR-060 decision 27). aiops-cli inserts cli, operations
// and the six command rows. The cli profile composes from them alone with every row a
// plugin of the module table and cli required, and it is no server profile: its rows of
// aiops-cli state no roles.
func TestShipsTheCLIProfile(t *testing.T) {
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s := Shipped()
	src := boot.Sources{Profile: "cli", Home: s, Bundles: s}
	c, _, err := boot.Compose(src, boot.Options{Modules: reg.Modules})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range c.Rows {
		ids = append(ids, r.ID)
		if _, ok := reg.Modules[r.Plugin]; !ok || r.ID == "cli" && !r.Required {
			t.Errorf("row %s: plugin %s in the table %v, required %v", r.ID, r.Plugin, ok, r.Required)
		}
	}
	want := []string{"clock", "config-refs", "restart-policy", "reload", "readiness", "telemetry", "plugin-inventory", "plugin-index", "plugin-manager", "log-export",
		"cli", "operations", "command-profile", "command-plugin", "command-trust", "command-dist", "command-key", "command-agent", "command-index", "command-audit", "command-ask", "command-eval", "command-incident", "command-dead-man", "command-change", "command-lease", "command-login", "dialer-guarded"}
	if !slices.Equal(ids, want) {
		t.Fatalf("rows %v, want %v", ids, want)
	}
	if _, _, err := boot.Compose(src, boot.Options{Server: true, Modules: reg.Modules}); err == nil || !strings.Contains(err.Error(), "roles") {
		t.Fatalf("the server rule on the cli profile: %v", err)
	}
}

// The release ships the profile dev, which lists aiops-core first (ADR-060 decision 27), and from
// S2b the bundle aiops-selfhost after it (TestDevListsAiopsSelfhost). plugin-manager is a row of
// aiops-core with no config and no required mark, so every server profile that lists aiops-core runs
// it, dev included; the aiops-cli bundle disables it with a bundle-layer patch, so aiopsctl makes no
// operation on a process of its own (ADR-062 decision 2; ADR-067 decisions 1 and 11).
func TestAiopsCoreHoldsTheManagerAndAiopsCLIDisablesIt(t *testing.T) {
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s := Shipped()
	row := func(c boot.Composition, id string) boot.Row {
		t.Helper()
		for _, r := range c.Rows {
			if r.ID == id {
				return r.Row
			}
		}
		t.Fatalf("no row %s", id)
		return boot.Row{}
	}
	core, _, err := boot.Compose(boot.Sources{Profile: "dev", Home: s, Bundles: s}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range core.Rows {
		if ids = append(ids, r.ID); r.Enabled == slices.Contains([]string{"telemetry-otlp", "notifier-email", "llm-provider-replay", "update-check", "web"}, r.ID) { // its receivers, its relay and its recordings are the site's, and it is no installation to count
			t.Errorf("row %s of dev is enabled: %v", r.ID, r.Enabled)
		}
	}
	if want := []string{"clock", "config-refs", "restart-policy", "reload", "readiness", "telemetry", "plugin-inventory", "plugin-index", "plugin-manager", "log-export"}; len(ids) < len(want) || !slices.Equal(ids[:len(want)], want) {
		t.Fatalf("dev composes %v, want %v first", ids, want)
	}
	if m := row(core, "plugin-manager"); m.Plugin != "aiops/plugin-manager" || !m.Enabled || m.Required || !slices.Equal(m.Roles, []boot.Role{"worker"}) || len(m.Config.Map) != 0 {
		t.Fatalf("plugin-manager in aiops-core: %+v", m)
	}
	cli, _, err := boot.Compose(boot.Sources{Profile: "cli", Home: s, Bundles: s}, boot.Options{Modules: reg.Modules})
	if err != nil {
		t.Fatal(err)
	}
	if r := row(cli, "plugin-manager"); r.Enabled {
		t.Fatalf("plugin-manager is enabled in the cli profile: %+v", r)
	}
}

// The release ships the bundle aiops-selfhost, which holds the rows sidecars-static,
// the provider of sidecars on a self-host, and operations, the library that writes its files
// (ADR-067 decision 1), and identity-site-operator, by which aiopsctl on the host is known (ADR-067
// decision 9), enabled with no config, operations in worker and the others in every role, and
// update-check in worker, which dev disables (ADR-069 decision 1). The
// profile dev lists aiops-core then aiops-selfhost (ADR-063 decisions 22 and 39;
// 00-decisions.md:292). The cli profile composes no row of it, and aiops-core holds no
// row of the proxy plugin aiops/remote (ADR-063 decision 41).
func TestDevListsAiopsSelfhost(t *testing.T) {
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s := Shipped()
	ids := func(profile string, home fs.FS) []string {
		c, _, err := boot.Compose(boot.Sources{Profile: profile, Home: home, Bundles: s}, boot.Options{Modules: reg.Modules})
		if err != nil {
			t.Fatalf("profile %s: %v", profile, err)
		}
		var out []string
		for _, r := range c.Rows {
			out = append(out, r.ID)
			if r.Plugin == "aiops/remote" {
				t.Errorf("profile %s composes the row %s of the proxy plugin", profile, r.ID)
			}
			want := map[string][]boot.Role{"sidecars-static": {"api", "edge", "worker"}, "identity-site-operator": {"api", "edge", "worker"}, "operations": {"worker"}, "plugin-index": {"worker"}, "plugin-manager": {"worker"}}[r.ID]
			if profile != "cli" && want != nil && (r.Plugin != "aiops/"+r.ID || !r.Enabled || r.Required || !slices.Equal(r.Roles, want) || len(r.Config.Map) != 0) {
				t.Errorf("profile %s: the row %s is %+v", profile, r.ID, r.Row)
			}
			// The machine of a developer is no installation (ADR-069 decision 1).
			if r.ID == "update-check" && (r.Plugin != "aiops/update-check" || r.Enabled == (profile == "dev") || r.Required || !slices.Equal(r.Roles, []boot.Role{"worker"})) {
				t.Errorf("profile %s: the row update-check is %+v", profile, r.Row)
			}
		}
		return out
	}
	alone := fstest.MapFS{"profiles/selfhost/profile.yaml": {Data: []byte("bundles: [aiops-selfhost]\n")}}
	if got := ids("selfhost", alone); !slices.Equal(got, []string{"sidecars-static", "operations", "identity-site-operator", "update-check", "web"}) {
		t.Errorf("aiops-selfhost holds the rows %v, want sidecars-static, operations, identity-site-operator, update-check and web", got)
	}
	want := []string{"clock", "config-refs", "restart-policy", "reload", "readiness", "telemetry", "plugin-inventory", "plugin-index", "plugin-manager", "log-export",
		"sql-postgres", "sql-platform", "durable", "tenant-handle", "kek-local-file", "secrets", "kv-postgres", "jobs-queue", "identity", "identity-oidc", "identity-service-token", "http-server", "events-outbox", "audit-chain", "tenant-directory", "tenant-lifecycle", "tenant-trees", "admin-api",
		"pii-pseudonym", "approval", "approval-surface-api", "change-hub", "credential-lease", "remediation", "verify-readback", "verify-alert-cleared", "notifications", "notifier-webhook", "notifier-email", "storm-mode", "signal-core", "signal-ingest-generic-json", "correlate", "casefile", "router", "chat", "paging", "content", "limiter", "dialer-guarded", "blob-s3", "telemetry-otlp",
		"llm-gateway", "llm-provider-openai-compatible", "tools", "tool-oncall-who", "agent-runs", "ask-api", "harness-native", "loop-budget", "loop-repeat-guard", "loop-tool-failures", "loop-compaction", "context-pack", "rca-contract",
		"metrics-query-http", "logs-query-http", "tool-metrics-query", "tool-logs-query", "tool-traces-query", "signal-ingest-alert-webhook",
		"auth", "auth-endpoints", "auth-keys", "gateway-renderer", "fleet", "fleet-agentapi", "fleet-sweeper", "stack-provisioning", "annotator",
		"fleet-composer", "fleet-template-host-metrics", "fleet-template-host-logs", "fleet-template-otlp-receiver", "fleet-template-self-monitoring", "fleet-template-ebpf-traces", "fleet-template-ebpf-profiles",
		"pillar-incident", "pillar-incident:tool-change-lookup", "pillar-incident:tool-runbook-fetch", "pillar-incident:tool-kubernetes-read", "pillar-incident:remediation-executor-kubernetes", "pillar-incident:lease-kubernetes", "pillar-change", "pillar-change:signal-ingest-gitops-webhook", "pillar-compliance", "pillar-compliance:signal-ingest-policyreport", "pillar-compliance:compliance",
		"sidecars-static", "operations", "identity-site-operator", "update-check", "web", "llm-provider-replay", "reload-watch-files"} // the last two are of aiops-dev
	if got := ids("dev", s); !slices.Equal(got, want) {
		t.Errorf("dev composes %v, want %v", got, want)
	}
	for _, profile := range []string{"cli", "self-host-full", "aiops-only"} { // there a change goes through aiopsctl
		if got := ids(profile, s); slices.Contains(got, "reload-watch-files") {
			t.Errorf("%s follows its layer files", profile)
		}
	}
	if got := ids("cli", s); slices.Contains(got, "sidecars-static") {
		t.Errorf("the cli profile composes %v, with the row of aiops-selfhost", got)
	}
}

// The shipped dev profile carries aiops-base after aiops-core and admits under the server
// rule: each required key of the release has its provider among the rows, and the need
// closure of the set holds no provider outside it, which would be a required-closure error
// (ADR-064 decision 35). Its executor makes the keys of a write required too. limiter and blob are in no
// required set.
func TestDevPassesTheRequiredSetUnderTheServerRule(t *testing.T) {
	reg, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	man := bindings(t, signed)
	s := Shipped()
	c, _, err := boot.Compose(boot.Sources{Profile: "dev", Home: s, Bundles: s}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil {
		t.Fatal(err)
	}
	a := boot.AdmitWith(boot.WithLoader(c), boot.GateInput{Entry: boot.EntryBoot, Mods: reg.Modules, Bindings: man}, nil)
	if a.Refused() {
		t.Fatalf("dev refused:\n%s", strings.Join(a.Diagnostics(), "\n"))
	}
	keys := slices.Sorted(slices.Values(a.Required.Keys))
	if want := []string{"approval", "audit", "changes", "clock", "configRefsReady", "configRefsResolvers", "credentials", "durable", "events", "executors", "http", "identities", "jobs", "kek", "kv", "migrationSql", "pii", "platformSql", "secrets", "sql", "tenantMint", "tenants"}; !slices.Equal(keys, want) {
		t.Errorf("required keys %v, want %v", keys, want)
	}
}

// Gate check 7 on the release manifest detaches an optional row that the kernel would
// refuse with ErrBinding or ErrSealed, instead of letting it fail and be given up on:
// x/needreload is not a listed consumer of reload, and the loader's hooks are sealed by
// their definition.
func TestGateDetachesARowOutsideTheReleaseBindings(t *testing.T) {
	reg, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	man := bindings(t, signed)
	reg.Modules["x/needreload"] = boot.ModuleEntry{ID: "x/needreload", Needs: []string{"reload"}}
	reg.Modules["x/entryinit"] = boot.ModuleEntry{ID: "x/entryinit", Hooks: []boot.HookDecl{{Hook: "loader/entry-init"}}}
	c := boot.Composition{Rows: []boot.ComposedRow{
		{Row: boot.Row{ID: "needreload", Plugin: "x/needreload", Enabled: true}},
		{Row: boot.Row{ID: "entryinit", Plugin: "x/entryinit", Enabled: true}},
	}}
	g := boot.GateWith(c, boot.GateInput{Entry: boot.EntryBoot, Mods: reg.Modules, Bindings: man})
	if !slices.Equal(g.Detached, []string{"entryinit", "needreload"}) || g.Refused {
		t.Fatalf("detached %v, refused %v: %+v", g.Detached, g.Refused, g.Slots[boot.CheckKeyHookClass-1].Fails)
	}
}

// releaseBundle is a profile of the release distribution: the five core rows, with
// restart-policy, a required row of the release manifest, holding a reference.
const releaseBundle = `- insert:
    - {id: clock, plugin: aiops/clock, roles: [api]}
    - {id: refs, plugin: aiops/config-refs, roles: [api], config: {maxFileBytes: 65536}%s}
    - {id: readiness, plugin: aiops/readiness, roles: [api]}
    - {id: restart-policy, plugin: aiops/restart-policy, roles: [api], config: {maxFailures: 3, window: "%s", backoffMin: 20ms, backoffMax: 100ms, factor: 2, infrastructure: [clock]}}
    - {id: reload, plugin: aiops/reload, roles: [api], config: {queue: 4, history: 16}}
`

func releaseHome(refs, window string) fstest.MapFS {
	return fstest.MapFS{
		"profiles/p/profile.yaml": {Data: []byte("bundles: [b]")},
		"bundles/b/bundle.yaml":   {Data: fmt.Appendf(nil, releaseBundle, refs, window)},
	}
}

func coreReleaseSigned(t *testing.T) []byte {
	t.Helper()
	_, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(signed), "    keys: [approval, audit, clock, configRefsResolvers, durable, events, http, identities, jobs, kek, kv, migrationSql, pii, platformSql, secrets, sql, tenantMint, tenants]\n", "    keys: [clock]\n", 1)
	if s == string(signed) {
		t.Fatal("the signed manifest has no required keys of groups 1 to 3 and 5")
	}
	return []byte(s)
}

func admitRelease(t *testing.T, home fstest.MapFS) boot.Admission {
	t.Helper()
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	signed := coreReleaseSigned(t)
	man := bindings(t, signed)
	c, _, err := boot.Compose(boot.Sources{Profile: "p", Home: home, Bundles: home}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil {
		t.Fatal(err)
	}
	return boot.AdmitWith(boot.WithLoader(c), boot.GateInput{Entry: boot.EntryBoot, Mods: reg.Modules, Bindings: man}, nil)
}

// A required row of the release set that holds a reference pulls config-refs into the
// required set (ADR-059 decision 18), so the profile is admitted, and it boots: the
// required audit and the readiness latch see config-refs ACTIVE.
func TestReleaseProfileWithAReferenceInARequiredRowBoots(t *testing.T) {
	a := admitRelease(t, releaseHome("", "${env:AIOPS_REF_WINDOW}"))
	if a.Refused() {
		t.Fatalf("refused:\n%s", strings.Join(a.Diagnostics(), "\n"))
	}
	if !slices.Contains(a.Required.Keys, "configRefsReady") || !slices.Contains(a.Required.Rows, "refs") {
		t.Fatalf("required set %+v", a.Required)
	}
	reg, _, lim, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	signed := coreReleaseSigned(t)
	home := releaseHome("", "${env:AIOPS_REF_WINDOW}")
	files := trusted.Files(t, signed)
	for name, data := range files {
		home[name] = &fstest.MapFile{Data: data}
	}
	bi, _ := debug.ReadBuildInfo()
	sig, ready := make(chan os.Signal, 1), make(chan struct{})
	var once sync.Once
	var stderr strings.Builder
	var mu sync.Mutex
	done := make(chan int, 1)
	go func() {
		done <- boot.Run(t.Context(), boot.RunOptions{Profile: "p", Home: home, Bundles: home, Signals: sig,
			Env: func(n string) string {
				if n == "AIOPS_REF_WINDOW" {
					return "1m"
				}
				return ""
			},
			Stdout: io.Discard, Stderr: writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return stderr.Write(p) }),
			Registry: reg, Signed: signed, BuildInfo: bi, Limits: lim, Clock: boot.SystemClock(),
			Publish: func(s boot.ProcessStatus) {
				if s.Ready {
					once.Do(func() { close(ready) })
				}
			}})
	}()
	select {
	case <-ready:
	case code := <-done:
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("exit %d before ready; stderr:\n%s", code, stderr.String())
	}
	sig <- syscall.SIGTERM
	if code := <-done; code != boot.ExitOK {
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("exit %d; stderr:\n%s", code, stderr.String())
	}
}

// The test distribution runs the release manifest plus the bindings of its own plugins:
// every binding, listener list and required key or row of the release is in it as it
// is, so no suite runs with a release entry changed or dropped (ADR-059 decision 18).
func TestTestManifestHoldsTheReleaseManifest(t *testing.T) {
	_, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	rel := bindings(t, signed)
	data, err := os.ReadFile("../test/dist/dist.yaml")
	if err != nil {
		t.Fatal(err)
	}
	tst, err := boot.ParseDist("dist.yaml", data)
	if err != nil {
		t.Fatal(err)
	}
	listeners := func(hs []boot.HookListeners) []boot.Binding {
		var out []boot.Binding
		for _, h := range hs {
			out = append(out, boot.Binding{Key: h.Hook, Plugins: h.Plugins})
		}
		return out
	}
	for _, side := range []struct {
		name     string
		rel, tst []boot.Binding
	}{{"providers", rel.Providers, tst.Providers}, {"consumers", rel.Consumers, tst.Consumers},
		{"sealedHooks", listeners(rel.SealedHooks), listeners(tst.SealedHooks)}} {
		for _, b := range side.rel {
			i := slices.IndexFunc(side.tst, func(x boot.Binding) bool { return x.Key == b.Key })
			if i < 0 || !includes(side.tst[i].Plugins, b.Plugins) {
				t.Errorf("%s %s: release %v, test %v", side.name, b.Key, b.Plugins, side.tst)
			}
		}
	}
	if !slices.Equal(tst.RequiredRows, rel.RequiredRows) {
		t.Errorf("required rows: release %v, test %v", rel.RequiredRows, tst.RequiredRows)
	}
	if slices.Contains(tst.RequiredKeys, "configRefsReady") {
		t.Error("the test manifest requires configRefsReady, which hides what the release requires")
	}
	if slices.Contains(tst.RequiredKeys, "configRefsReady") {
		t.Error("the test manifest requires configRefsReady, which hides what the release requires")
	}
}

func includes(set, sub []string) bool {
	return !slices.ContainsFunc(sub, func(s string) bool { return !slices.Contains(set, s) })
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// Disabling the one config-refs row is an optional choice while no row required by row
// or by key holds a reference: the rows that hold one stay PENDING. Its keys are the
// launcher's to require (ADR-059 decision 18), so the last-provider rule of gate check 8
// does not refuse the profile; the required set does where such a row holds one (the
// next test). A row required by key counts as a required row (ADR-059 decision 24).
func TestReleaseProfileWithConfigRefsDisabledIsAdmitted(t *testing.T) {
	if a := admitRelease(t, releaseHome(", enabled: false", "1m")); a.Refused() {
		t.Fatalf("refused:\n%s", strings.Join(a.Diagnostics(), "\n"))
	}
}

// The clock row provides clock, a required key of the release set, so it is inside the
// required set as a required row is: when it holds a reference and config-refs is
// disabled, the static admission refuses the profile, where boot would stop later on a
// clock left PENDING (ADR-059 decision 24).
func TestReleaseProfileWithAReferenceInAProviderOfARequiredKeyNeedsConfigRefs(t *testing.T) {
	home := releaseHome(", enabled: false", "1m")
	f := home["bundles/b/bundle.yaml"]
	f.Data = []byte(strings.Replace(string(f.Data), "plugin: aiops/clock, roles: [api]", `plugin: aiops/clock, roles: [api], config: {x: "${env:AIOPS_REF_X}"}`, 1))
	a := admitRelease(t, home)
	if !a.Refused() || !slices.Contains(a.Required.Keys, "configRefsReady") || !slices.Contains(a.Required.Rows, "refs") {
		t.Fatalf("refused %v, required set %+v:\n%s", a.Refused(), a.Required, strings.Join(a.Diagnostics(), "\n"))
	}
}

// An entry of the module table is boot's lenient reading of the plugin's manifest,
// the gate's (ADR-048 decisions 15 and 18): what it provides, uses and listens on, and
// the volatile paths of its configSchema, so no list of it is written by hand (ADR-060
// decision 4). The loader is written with kernel.Define, so its schema is {} and it
// has no volatile path.
func TestEntryReadsTheManifest(t *testing.T) {
	m := Modules()[0]
	e, err := m.Entry()
	if err != nil {
		t.Fatal(err)
	}
	if e.Module != "" || e.ID != "aiops/loader" || e.Volatile != nil || e.Plugin == nil {
		t.Fatalf("entry %+v", e)
	}
	if !slices.Equal(e.Needs, []string{"catalog", "profileContext"}) || !slices.Equal(e.Provides, []string{"composition", "loader"}) {
		t.Fatalf("needs %v, provides %v", e.Needs, e.Provides)
	}
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if h := reg.Modules["aiops/readiness"].Hooks; len(h) != 4 || h[1].Hook != "internal/status" || h[1].StageName != "default" {
		t.Fatalf("hooks %+v", h)
	}
	// A manifest that the reader refuses fails the entry and the table, naming the plugin.
	m.Manifest = []byte("id: aiops/loader\n")
	if _, err := m.Entry(); err == nil || !strings.Contains(err.Error(), "aiops/loader") {
		t.Fatalf("Entry of a broken manifest: %v", err)
	}
	if _, err := Table(nil, m); err == nil {
		t.Fatal("Table took a broken manifest")
	}
}

// The readiness row of the module table keeps the latch dropped across a restart of the
// row once reload said that the state of the tree is unknown (ADR-059 decision 23): its
// activations share that knowledge.
func TestReadinessRowKeepsAnUnknownStateAcrossARestart(t *testing.T) {
	var p kernel.Plugin
	for _, m := range Modules() {
		if m.Plugin.ID == "aiops/readiness" {
			p = m.Plugin
		}
	}
	root := kerneltest.New(t)
	l, lp := launchfake.New()
	tree, cp := compfake.New()
	r, rp := reloadfake.New()
	l.Needed = launch.RequiredSet{Rows: []string{"db"}}
	kerneltest.Mount(root, lp, cp, rp)
	tree.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "db", State: kernel.Active}}})
	f := root.Plugin(p, nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	applied := func(g uint64) bool {
		t.Helper()
		if err := r.Publish(t.Context(), composition.Applied{Generation: g, Report: composition.Report{Pass: true}}); err != nil {
			t.Fatal(err)
		}
		return l.IsReady()
	}
	if !applied(1) {
		t.Fatal("not ready with the required set ACTIVE")
	}
	if err := r.Progress(t.Context(), reload.Result{ID: 1, Status: reload.RollbackFailed, Err: reload.ErrStateUnknown}); err != nil {
		t.Fatal(err)
	}
	if err := f.Update(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if applied(2) {
		t.Fatal("ready after a restart of the row, with the state of the tree unknown")
	}
}

// Table hands on the factory that it is given as Registry.Remote, the function by which
// the loader builds the value of a locked remote plugin, and Load gives it the factory of
// the release's table, Remote, and no other function (ADR-044 decision 39).
func TestTableHandsOnTheFactoryOfTheTable(t *testing.T) {
	errFactory := errors.New("the factory of this test")
	reg, err := Table(func(_ []byte, limits launch.RemoteLimits, _ func(string)) (kernel.Plugin, error) {
		if limits.Load != time.Second {
			t.Errorf("the factory got a load deadline of %v, want 1 s", limits.Load)
		}
		return kernel.Plugin{}, errFactory
	}, Modules()...)
	if err != nil || reg.Remote == nil {
		t.Fatalf("Table gives a registry with no factory (%v)", err)
	}
	if _, err := reg.Remote(nil, launch.RemoteLimits{Load: time.Second}, nil); !errors.Is(err, errFactory) {
		t.Errorf("Registry.Remote is not the factory that Table was given: %v", err)
	}
	reg, _, _, err = Load()
	if err != nil || reg.Remote == nil || Remote() == nil || reflect.ValueOf(reg.Remote).Pointer() != reflect.ValueOf(Remote()).Pointer() {
		t.Errorf("Load hands on another factory than the table's Remote (%v)", err)
	}
}

func TestEachModuleTableHasItsOwnTenantTreesEntry(t *testing.T) {
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if reg.NewModules == nil {
		t.Fatal("the release does not carry the module constructor")
	}
	const id = "aiops/tenant-trees"
	root := kerneltest.New(t)
	host, _ := kernel.EntryOf(root.Context())
	entry := func(m boot.ModuleEntry) kernel.Entry {
		t.Helper()
		p, ok := m.Plugin.(kernel.Plugin)
		if !ok || p.ID != id {
			t.Fatalf("the table has no plugin %s", id)
		}
		// Read the entry without starting tenant trees.
		p.Inject, p.Provides, p.Hooks, p.Decode = nil, nil, nil, nil
		read := make(chan kernel.Entry, 1)
		p.Apply = func(c *kernel.Context, _ any) error {
			e, _ := kernel.EntryOf(c)
			read <- e
			return nil
		}
		if err := root.Plugin(p, nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		var e kernel.Entry
		select {
		case e = <-read:
		default:
			t.Fatalf("the entry of %s was not read", id)
		}
		if e == host || e == (kernel.Entry{}) {
			t.Fatalf("%s has no kernel entry of its own", id)
		}
		return e
	}
	seen := map[kernel.Entry]bool{entry(reg.Modules[id]): true}
	for range 2 {
		fresh, err := reg.NewModules()
		if err != nil {
			t.Fatal(err)
		}
		if fresh[id].ID != id || len(fresh) != len(reg.Modules) {
			t.Fatal("a fresh table does not carry the same modules")
		}
		e := entry(fresh[id])
		if seen[e] {
			t.Fatalf("a fresh table shares the kernel entry for %s", id)
		}
		seen[e] = true
		delete(fresh, id)
		if reg.Modules[id].ID != id {
			t.Fatal("a fresh table changed the original table")
		}
	}
}

// The generated module table sets only Plugin and Manifest; Module.Entry derives
// Durable from the plugin's Spec so moduleTable and moduleSchemas see the
// declarations, Catalog and Migrations of the built-in durable row.
func TestEntryDerivesDurableFromThePlugin(t *testing.T) {
	var durableMod *Module
	for i := range Modules() {
		if Modules()[i].Plugin.ID == "aiops/durable" {
			durableMod = &Modules()[i]
		}
	}
	if durableMod == nil {
		t.Fatal("aiops/durable is missing from Modules")
	}
	e, err := durableMod.Entry()
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Durable.Entries) != 1 || e.Durable.Catalog == nil || e.Durable.Migrations == nil {
		t.Fatalf("aiops/durable Durable = %#v", e.Durable)
	}
	schema, ok := e.Durable.Entries[0].(map[string]any)
	if !ok || schema["kind"] != "schema" || schema["version"] != int64(2) {
		t.Fatalf("durable entry = %#v", e.Durable.Entries)
	}
	for _, id := range []string{"aiops/sql-postgres", "aiops/sql-platform"} {
		var m *Module
		for i := range Modules() {
			if Modules()[i].Plugin.ID == id {
				m = &Modules()[i]
			}
		}
		if m == nil {
			t.Fatalf("%s is missing from Modules", id)
		}
		if _, err := m.Entry(); err != nil {
			t.Fatalf("%s Entry: %v", id, err)
		}
	}
}

// An explicit non-zero Module.Durable wins over the plugin's Spec, so tests and
// callers can still override the derived value.
func TestEntryKeepsExplicitDurable(t *testing.T) {
	m := Modules()[0]
	m.Durable = launch.Durable{Entries: []any{map[string]any{"kind": "kv"}}, Catalog: "explicit"}
	e, err := m.Entry()
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Durable.Entries) != 1 || e.Durable.Catalog != "explicit" {
		t.Fatalf("explicit Durable = %#v", e.Durable)
	}
}

// The keys that carry a privilege reach one row each, or those that a later decision names, whose
// binding check 7 of the gate and the kernel hold every other row to: the statements on roles and
// schemas, the transactions of the platform, the migrations of every module, the purge, the keys of
// the tenants' data and the registry of secret references (ADR-064 decisions 3, 8, 9, 14, 32, 38
// and 43; ADR-065 decisions 9 to 11; ADR-066, the addition on the Slack bundle; ADR-067 decisions 6
// and 8; ADR-068 decisions 3 and 36).
func TestThePrivilegedKeysHaveOneConsumer(t *testing.T) {
	_, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	bound := map[string][]string{}
	for _, b := range bindings(t, signed).Consumers {
		bound[b.Key] = slices.Sorted(slices.Values(b.Plugins))
	}
	for key, want := range map[string][]string{
		"migrationSql": {"aiops/durable"}, "moduleSchemas": {"aiops/durable"}, "configRefsResolvers": {"aiops/secrets"},
		"platformSql":  {"aiops/auth", "aiops/auth-keys", "aiops/chat-surface-slack", "aiops/durable", "aiops/fleet-sweeper", "aiops/gateway-renderer", "aiops/plugin-manager", "aiops/reload", "aiops/tenant-lifecycle", "aiops/update-check"},
		"durablePurge": {"aiops/plugin-manager"}, "kek": {"aiops/auth", "aiops/chat-surface-slack", "aiops/secrets"},
	} {
		if !slices.Equal(bound[key], want) {
			t.Errorf("%s has the consumers %q, want %s alone", key, bound[key], want)
		}
	}
}

// The keys on the way of a page are those of ADR-021 decision 5, in each server profile. A bundle may
// add one and removes none, and a config replaces the whole one before it.
func TestTheKeysOnThePagePathAreWatched(t *testing.T) {
	s := Shipped()
	for _, profile := range []string{"aiops-only", "dev", "self-host-full"} {
		c, _, err := boot.Compose(boot.Sources{Profile: profile, Home: s, Bundles: s}, boot.Options{Server: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range c.Rows {
			if r.ID != "plugin-inventory" {
				continue
			}
			var keys []string
			for _, f := range r.Config.Map {
				for _, k := range f.Value.List {
					keys = append(keys, k.Str)
				}
			}
			for _, k := range []string{"http", "sql", "jobs", "events", "signals", "notifiers", "pii", "audit", "oncallProviders"} {
				if !slices.Contains(keys, k) {
					t.Errorf("%s: plugin-inventory watches %q, without %s", profile, keys, k)
				}
			}
		}
	}
}
