// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// commands returns the commands that the check target of a Makefile, or the job test of
// a workflow file (.yml), runs, one for each line, with make's $$ read as $, the prefixes
// of a recipe line and the key of a step that runs one removed. A line that is a
// comment, of make or of the shell, is no command, and neither is the text from an
// unquoted # that starts a word, which the shell reads as a comment. Nor is a line whose
// failure the check ignores: a recipe line with make's prefix -, among @, + and blanks,
// with the lines that continue it, and the lines of a step, or of the job, that carries
// continue-on-error, unless it is false, or an if, which may skip it.
func commands(t testing.TB, file string) []string {
	t.Helper()
	start := "check:"
	if strings.HasSuffix(file, ".yml") {
		start = "  test:"
	} else if b, err := os.ReadFile(file); err == nil && !strings.Contains(string(b), "\ncheck:\n") && strings.Contains(string(b), "\ncheck-steps:\n") {
		start = "check-steps:"
	}
	return commandsOf(t, file, start)
}

// commandsOf returns the commands that the target start of a Makefile, or the job start of
// a workflow file, runs, with the same reading as commands.
func commandsOf(t testing.TB, file, start string) []string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	in := func(l string) bool { return strings.HasPrefix(l, "\t") }
	if strings.HasSuffix(file, ".yml") {
		// A job ends at the next key at the indent of a job.
		in = func(l string) bool { return !regexp.MustCompile(`^  [^ #]`).MatchString(l) }
	}
	i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, start) })
	if i < 0 {
		t.Fatalf("%s holds no %q", file, start)
	}
	yml, key := strings.HasSuffix(file, ".yml"), regexp.MustCompile(`^      (- |  )([\w-]+):(.*)`) // a key of a step
	job := regexp.MustCompile(`^    ([\w-]+):(.*)`)                                                // a key of the job
	holds := func(k, v string) bool {
		return k != "if" && (k != "continue-on-error" || strings.TrimSpace(v) == "false")
	}
	var out, step []string
	held, ignored, cont := true, false, false
	flush := func() {
		if held {
			out = append(out, step...)
		}
		step, held = nil, true
	}
	for _, l := range lines[i+1:] {
		if !in(l) {
			break
		}
		if m := job.FindStringSubmatch(l); m != nil && yml && !holds(m[1], m[2]) && !(m[1] == "if" && tiered.MatchString(m[2])) {
			return nil
		}
		if m := key.FindStringSubmatch(l); m != nil && yml {
			if m[1] == "- " {
				flush()
			}
			held = held && holds(m[2], m[3])
		}
		p := strings.TrimSpace(l)
		if !cont && !yml {
			// make reads the prefixes @, - and + of a recipe line with any blanks among them.
			pre := p[:len(p)-len(strings.TrimLeft(p, "@-+ \t"))]
			ignored, p = strings.Contains(pre, "-"), p[len(pre):]
		}
		if cont = strings.HasSuffix(p, "\\"); ignored {
			continue
		}
		l = strings.TrimPrefix(strings.TrimPrefix(p, "- "), "run: ")
		if l = strings.TrimSpace(strings.ReplaceAll(uncomment(l), "$$", "$")); l != "" {
			step = append(step, l)
		}
	}
	flush()
	return out
}

// tiered is the one condition of a job that the reading takes: it leaves the job out by the tier of the run, which
// TestTheGate and scripts/ci/changes.py hold.
var tiered = regexp.MustCompile(`^ needs\.changes\.outputs\.tier (!= 'verified'|== 'full'( \|\| (startsWith|endsWith)\(needs\.changes\.outputs\.tier, '(quick|chart)'\))?)$`)

// uncomment returns l up to the # that starts a comment of the shell: one outside quotes,
// at the start of l or after a blank.
func uncomment(l string) string {
	var quote rune
	for i, r := range l {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == '#' && (i == 0 || l[i-1] == ' ' || l[i-1] == '\t'):
			return l[:i]
		}
	}
	return l
}

// capsOf returns the arguments of each `kernelcheck lines` call of cmds, sorted, with the
// shell's line ends removed. A call in the body of a loop `for <v> in <words>; do` gives
// one entry for each word, with $<v> read as the word, so that each package of a loop
// has its entry.
func capsOf(cmds []string, call string) []string {
	re := regexp.MustCompile(regexp.QuoteMeta(call) + ` lines (.+)`)
	loop := regexp.MustCompile(`^for (\w+) in ([^;]*); do`)
	var out []string
	var v string
	var words []string
	for _, c := range cmds {
		if m := loop.FindStringSubmatch(c); m != nil {
			v, words = m[1], strings.Fields(m[2])
			continue
		}
		if strings.HasPrefix(c, "done") {
			v, words = "", nil
			continue
		}
		m := re.FindStringSubmatch(c)
		if m == nil {
			continue
		}
		s := m[1]
		for _, end := range []string{`\`, "|| exit 1;", "&&"} {
			s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), end))
		}
		if v == "" || !strings.Contains(s, "$"+v) {
			out = append(out, s)
			continue
		}
		for _, w := range words {
			out = append(out, strings.ReplaceAll(s, "$"+v, w))
		}
	}
	slices.Sort(out)
	return out
}

// caps are the line caps that make check and the test job of CI run, each the arguments
// of its call. The caps fixed at the S2a exit are those of ADR-060 decision 35, and the
// exit caps of S2b are those of ADR-063 decision 36, settled at the S2b exit on
// 2026-12-15: each package that S2b grows or adds has the cap of its row of the table,
// the measured count plus ten per cent rounded up to the next hundred (at least 100),
// and every package that the table does not name keeps the cap fixed at the S2a exit.
// The mark of a test that is expected to fail is a package that S2b adds, with a cap
// that the note of 2026-11-29 adds to the table. The kernel side of the protocol and
// the adapter generator, in the directories that the addition of 2026-11-30 under
// ADR-041 decision 35 names, have 2,200 and 2,400 lines at the S2b exit; they were
// 2,000 and 1,600 while provisional (1,500 each until 2026-12-05, the kernel side 1,900
// until 2026-12-07, and the adapter generator 2,100 from the group 4 note of
// 2026-12-11). The proxy plugin with its internal package, which the note of 2026-12-05
// and ADR-044 decision 39 name, has 2,200 lines at the S3 exit (1,400 at the S2b exit, 1,500 while
// provisional, from its first commit). The module sdk/remote has the four rows of the note of
// 2026-11-30: the root package, with every package of its own skipped and any other
// refused; the handshake; the messages of aiops.remote.v0; and each
// sdk/remote/def/<name>/v<N>, which a loop over the tree caps, each generated file listed
// apart (ADR-063 decision 53). Each toy definition has its package, its fake and its
// suite. The operations library's internal package was capped at 6,200 until
// 2026-12-07, then 7,600 while provisional. The table below gives its exit cap
// after each review's measurement (G5-D30). The operations suite has 2,200 lines
// (was 1,600 while provisional, then 1,900, 2,000 at the first settlement and 2,100 after
// the third round) and the suite of launch 600 (was 500 while
// provisional), and two rows: the toolbox package that runs the container runtime,
// internal/container, and the renderer of the unit files,
// plugins/operations/internal/unit. internal/container has 2,100 lines at the S2b exit (2,000 at the first settlement)
// (was 1,600 while provisional, 1,700 from the note of 2026-12-10 and 1,800 from the
// note of 2026-12-11), the unit renderer 300 (was 700 while provisional), and the
// adapter generator 2,400 at the S2b exit (was 2,100 from the group 4 note of
// 2026-12-11). The same note gives the hand-written Python of the SDK its count, every
// .py under python/ except tests/ and the generated files; it was 2,500 while
// provisional (G4-D1).
// The cap of the hand-written Python now stands at 4,200 at the S3 exit (3,700 at the S2b exit)
// (3,500 at the first settlement, 3,600 after the third whole-step round)
// (2,900 for serve() and 3,000 for the fixture of the tests on the way from 2,500).
// The fake of the operations definition has 2,000 lines at the S2b exit (1,800 at the
// first settlement and 1,900 after round four), by the note
// of 2026-12-11 of lane D4 (was 1,600 while provisional, 1,500 until then).
// What S3 adds or grows was settled at its exit on 2026-12-24 by the same rule, in the table
// of ADR-064 decision 54 (TestS3CapsAreSettled), those of the earlier exits among it.
var caps = []string{
	// ADR-060 decision 35, fixed at the S2a exit.
	"cmd/aiopsctl/smokeboot 400 intrees", "cmd/aiopsctl/connector 1900", "cmd/aiopsctl:internal/aiopsctl 300 smokeboot connector", "plugins/operations 200 internal", "internal/vet 1900",
	"sdk/testkit/cycle 200",
	"sdk/testkit/ocitest 400", "sdk/testkit/kubetest 650", `. 100 $(find . -mindepth 1 -maxdepth 1 -type d | sed 's|^\./||')`, "sdk/kernel 8200",
	"loader 1300", "sdk/def/echoers/v0 100 fake conformance", "sdk/def/stampers/v0 100 fake conformance",
	"sdk/def/clock/v0/conformance 200", "sdk/def/composition/v0/conformance 400", "sdk/def/configrefs/v0/conformance 400",
	"sdk/def/reload/v0/conformance 300", "sdk/def/commands/v0 700 fake conformance signin", "sdk/def/commands/v0/signin 400",
	"sdk/def/commands/v0/fake 200", "sdk/def/commands/v0/conformance 800", "plugins/cli 200", "plugins/command-profile 300",
	"plugins/command-trust 100", "plugins/command-dist 200", "plugins/command-key 100", "plugins/command-agent 200 internal", "plugins/command-agent/internal/cluster 450", "plugins/command-cluster:plugins/command-cluster/internal/enrol 500 internal", "plugins/command-index 300", "plugins/command-audit 260 internal", "plugins/command-audit/internal/site 240", "plugins/command-fleet:plugins/command-fleet/internal/site 600 internal",
	"plugins/command-findings:plugins/command-findings/internal/push 1200 internal", "plugins/command-platform-health 200", "plugins/command-signals:plugins/command-signals/internal/site 500 internal",
	// ADR-063 decision 36, settled at the S2b exit on 2026-12-15.
	"boot 15100", "sdk/plugin 1800", "internal/plugingen 1400",
	"internal/builder 5500", "plugins/operations/internal/operations 9500", "plugins/operations/internal/index 900", "plugins/operations/internal/layers 250", "plugins/operations/internal/profile 250", "plugins/operations/internal/seed 200", "plugins/operations/internal/signing 300", "plugins/operations/internal/site 400", "plugins/operations/internal/submit 600", "plugins/operations/internal/trust 500", "plugins/operations/internal/served 200",
	"plugins/operations/internal/repos 500", "plugins/operations/internal/review 800", "plugins/operations/internal/settings 1800",
	"sdk/def/operations/v0 2500 fake conformance", "sdk/def/operations/v0/fake 4000",
	"sdk/def/operations/v0/conformance 3600", "plugins/command-plugin 700",
	"internal/authoring 2100", "internal/packsuite 400", "templates 300",
	"sdk/def/echoers/v0/fake 300", "sdk/def/echoers/v0/conformance 800",
	"sdk/def/stampers/v0/fake 300", "sdk/def/stampers/v0/conformance 800",
	"sdk/testkit/expectfail 200", "sdk/testkit/managertest 200", "sdk/def/launch/v0/conformance 800", "sdk/testkit/sqlfake 300 embedded", "sdk/testkit/sqlfake/embedded 400",
	// The packages that S2b adds, each under its exit cap from its first commit.
	"internal/remotesuite 500", "internal/sqlsite 200", "internal/container 2800", "internal/egress 200",
	"plugins/operations/internal/unit 300", "plugins/operations/internal/unitfile 100",
	"sdk/remotehost:sdk/remotehost/telemetry 2700 telemetry",
	"sdk/def/sidecars/v0 100 fake conformance", "sdk/def/sidecars/v0/fake 200",
	"sdk/def/sidecars/v0/conformance 300", "plugins/sidecars-static 700",
	// The packages that S3 adds or grows, settled at its exit (ADR-064 decision 54), with those
	// of the two exits before it, and those that a later step adds or grows.
	"sdk/def/tenants/v0:sdk/def/tenants/v0/internal 900 fake conformance internal",
	"sdk/def/tenants/v0/fake 600", "sdk/def/tenants/v0/conformance 1000",
	"plugins/tenant-handle 100", "sdk/gate 600", "sdk/guard 300",
	"sdk/def/tenantlifecycle/v0 250 fake conformance", "sdk/def/tenantlifecycle/v0/fake 200",
	"sdk/def/tenantlifecycle/v0/conformance 300", "plugins/tenant-lifecycle 500", "plugins/stack-provisioning:plugins/stack-provisioning/internal/stores 750 internal", "plugins/tenant-directory:plugins/tenant-directory/internal/directory 1600 internal", "plugins/admin-api 400 internal",
	"sdk/def/tenanttrees/v0 100 fake conformance", "sdk/def/tenanttrees/v0/fake 250", "sdk/def/tenanttrees/v0/conformance 300",
	"plugins/tenant-trees:plugins/tenant-trees/internal/trees 1100 internal", "cmd/aiopsctl/smokeboot/intrees 100",
	// The packages that S7 adds for the tokens.
	"sdk/def/tokens/v0 900 fake conformance", "sdk/def/tokens/v0/fake 750", "sdk/def/tokens/v0/conformance 1200",
	"plugins/auth:plugins/auth/internal/issuer 1800 internal", "plugins/auth-endpoints 450", "plugins/auth-keys 250",
	// The generated two-tenant case (ADR-065 decision 16).
	"sdk/testkit/twotenants 200", "sdk/def/internal/calllog 200",
	// The packages that S5 adds.
	"sdk/def/identities/v0:sdk/def/identities/v0/internal 600 fake conformance internal",
	"sdk/def/identities/v0/fake 300", "sdk/def/identities/v0/conformance 1000",
	"plugins/identity 100", "plugins/identity-service-token 150", "plugins/identity-site-operator 150", "plugins/update-check:plugins/update-check/internal/check 700 internal", "plugins/identity-oidc:plugins/identity-oidc/internal/keys 600 internal",
	"sdk/def/pii/v0 100 fake conformance", "sdk/def/pii/v0/fake 200", "sdk/def/pii/v0/conformance 400",
	"plugins/notifications:plugins/notifications/internal/core 1000 internal", "plugins/notifier-webhook:plugins/notifier-webhook/internal/shape 650 internal", "plugins/notifier-email:plugins/notifier-email/internal/relay 650 internal",
	"plugins/pii-pseudonym:plugins/pii-pseudonym/internal/scrub 700 internal",
	"sdk/def/signals/v0 1000 fake conformance", "sdk/def/signals/v0/fake 700", "sdk/def/signals/v0/conformance 1150",
	"sdk/def/correlator/v0 100 fake conformance", "sdk/def/correlator/v0/fake 200", "sdk/def/correlator/v0/conformance 200", "sdk/def/incidents/v0 800 fake conformance", "sdk/def/incidents/v0/fake 600", "sdk/def/incidents/v0/conformance 560", "sdk/def/annotations/v0 150 fake conformance", "sdk/def/annotations/v0/fake 120", "sdk/def/annotations/v0/conformance 200", "plugins/annotator:plugins/annotator/internal/core 600 internal", "sdk/def/routing/v0 120 fake conformance", "sdk/def/routing/v0/fake 120", "sdk/def/routing/v0/conformance 150", "plugins/casefile:plugins/casefile/internal/core 2800 internal", "sdk/def/content/v0 200 fake conformance", "sdk/def/content/v0/fake 200", "sdk/def/content/v0/conformance 250", "plugins/content:plugins/content/internal/core 850 internal", "plugins/tool-change-lookup 200", "plugins/tool-runbook-fetch 200", "plugins/tool-oncall-who 200", "plugins/context-pack:plugins/context-pack/internal/pack 500 internal", "plugins/rca-contract:plugins/rca-contract/internal/answer 400 internal", "plugins/router:plugins/router/internal/core 900 internal", "sdk/def/oncallproviders/v0 700 fake conformance", "sdk/def/oncallproviders/v0/fake 900", "sdk/def/oncallproviders/v0/conformance 1200", "plugins/paging:plugins/paging/internal/core 1700 internal", "plugins/on-call-provider-external:plugins/on-call-provider-external/internal/engine 750 internal", "internal/oncallreplay 950", "plugins/harness-external:plugins/harness-external/internal/process 850 internal", "internal/harnessreplay 850", "plugins/tools-mcp-facade 300", "plugins/command-harness:plugins/command-harness/internal/settings 450 internal", "plugins/command-dead-man 150", "plugins/command-change:plugins/command-change/internal/site 650 internal", "plugins/command-lease 200", "plugins/command-login 350", "plugins/command-incident:plugins/command-incident/internal/site 500 internal", "plugins/signal-core:plugins/signal-core/internal/core 1650 internal", "plugins/signal-ingest-alert-webhook 200",
	"plugins/signal-ingest-generic-json 200", "plugins/signal-ingest-gitops-webhook 270", "plugins/signal-ingest-policyreport 280", "plugins/correlate 300", "plugins/storm-mode 300",
	"sdk/def/compliance/v0 360 fake conformance", "sdk/def/compliance/v0/fake 360", "sdk/def/compliance/v0/conformance 360",
	"sdk/def/chatsurfaces/v0 550 fake conformance", "sdk/def/chatsurfaces/v0/fake 800", "sdk/def/chatsurfaces/v0/conformance 1500", "plugins/chat:plugins/chat/internal/core 1200 internal",
	"plugins/chat-surface-slack:plugins/chat-surface-slack/internal/slackapi:plugins/chat-surface-slack/internal/surface 2600 internal", "plugins/chat-commands-slack 200", "plugins/identity-link-slack:plugins/identity-link-slack/internal/core 700 internal", "plugins/approval-surface-slack:plugins/approval-surface-slack/internal/core 700 internal", "plugins/notifier-slack 300", "plugins/command-slack 150", "plugins/web:plugins/web/internal/core 8300 internal", "internal/slackreplay 600",
	"plugins/compliance:plugins/compliance/internal/core:plugins/compliance/internal/catalogue 1900 internal",
	"sdk/def/notifiers/v0 350 fake conformance", "sdk/def/notifiers/v0/fake 600", "sdk/def/notifiers/v0/conformance 1300",
	"sdk/def/internal/callguard 100",
	"sdk/def/approval/v0 600 fake conformance", "sdk/def/approval/v0/fake 650", "sdk/def/approval/v0/conformance 1100",
	"plugins/approval:plugins/approval/internal/floor 950 internal", "plugins/approval-surface-api 300",
	"plugins/change-hub:plugins/change-hub/internal/hub 2400 internal",
	"plugins/credential-lease:plugins/credential-lease/internal/vault 550 internal",
	"plugins/remediation:plugins/remediation/internal/dispatch 700 internal", "plugins/verify-readback 100", "plugins/lease-kubernetes:plugins/lease-kubernetes/internal/lease 900 internal", "plugins/remediation-executor-kubernetes:plugins/remediation-executor-kubernetes/internal/core 1300 internal", "plugins/verify-alert-cleared 150",
	"sdk/def/changes/v0 850 fake conformance", "sdk/def/changes/v0/fake 650", "sdk/def/changes/v0/conformance 1000",
	"sdk/def/verifiers/v0 200 fake conformance", "sdk/def/verifiers/v0/fake 300", "sdk/def/verifiers/v0/conformance 550",
	"sdk/def/credentials/v0 200 fake conformance", "sdk/def/credentials/v0/fake 450", "sdk/def/credentials/v0/conformance 800",
	"sdk/def/executors/v0 350 fake conformance", "sdk/def/executors/v0/fake 550", "sdk/def/executors/v0/conformance 1350",
	"plugins/remote:plugins/remote/internal/proxy 2200 internal",
	"sdk/remote 500 handshake v0 kernelside 'def/*/v*' 'api/*/v*'",
	"sdk/remote/handshake 100 generated=*.pb.go generated=zz_*.go",
	"sdk/remote/v0 100 generated=*.pb.go generated=zz_*.go", "sdk/remote/kernelside 2200", "sdk/remote/def/harnesses/v0/runs 550",
	"sdk/remote/def/*/v* 100 generated=*.pb.go generated=zz_*.go runs", "sdk/remote/api/*/v* 100 generated=*.pb.go generated=zz_*.go runs", "tools/adaptergen 3300",
	"python 4200 lang=python generated=*_pb2.py generated=zz_*.py generated=*_v[0-9]*.py tests",
	"sdk/def/sql/v0 800 fake conformance driver", "sdk/def/sql/v0/driver 3000",
	"sdk/def/sql/v0/fake 900", "sdk/def/sql/v0/conformance 1800",
	"plugins/sql-postgres 1200", "plugins/sql-platform 600",
	"sdk/def/durable/v0 600 fake conformance", "sdk/def/durable/v0/fake 500",
	"sdk/def/durable/v0/conformance 600", "plugins/durable:plugins/durable/internal/core 3100 internal", "plugins/durable/internal/ledger 600",
	"sdk/def/kv/v0 200 fake conformance", "sdk/def/kv/v0/fake 400", "sdk/def/kv/v0/conformance 800",
	"plugins/kv-postgres 500",
	"sdk/def/kek/v0 100 fake conformance", "sdk/def/kek/v0/fake 200",
	"sdk/def/kek/v0/conformance 300", "plugins/kek-local-file 300",
	"sdk/def/secrets/v0 200 fake conformance", "sdk/def/secrets/v0/fake 300",
	"sdk/def/secrets/v0/conformance 600", "plugins/secrets:plugins/secrets/internal/envelope 700 internal",
	"sdk/def/limiter/v0 200 fake conformance", "sdk/def/limiter/v0/fake 300",
	"sdk/def/limiter/v0/conformance 400", "plugins/limiter:plugins/limiter/internal/bucket 700 internal",
	"sdk/def/metrics/v0 400 fake conformance", "sdk/def/metrics/v0/fake 300", "sdk/def/metrics/v0/conformance 500",
	"sdk/def/tracer/v0 200 fake conformance", "sdk/def/tracer/v0/fake 200", "sdk/def/tracer/v0/conformance 400",
	"plugins/telemetry 400",
	"sdk/def/health/v0 350 fake conformance", "sdk/def/health/v0/fake 50", "sdk/def/health/v0/conformance 300",
	"sdk/def/plugininventory/v0 150 fake conformance", "sdk/def/plugininventory/v0/fake 150",
	"sdk/def/plugininventory/v0/conformance 300", "plugins/plugin-inventory 400",
	"sdk/def/pluginindex/v0 100 fake conformance", "sdk/def/pluginindex/v0/fake 150",
	"sdk/def/pluginindex/v0/conformance 250", "plugins/plugin-index 150",
	"sdk/def/pluginmanager/v0 500 fake conformance wire", "sdk/def/pluginmanager/v0/wire 550", "sdk/def/pluginmanager/v0/fake 1700", "sdk/def/pluginmanager/v0/conformance 900", "plugins/plugin-manager:plugins/plugin-manager/internal/core 3400 internal", "plugins/admin-api/internal/plugins 400",
	"sdk/def/logs/v0 150 fake conformance", "sdk/def/logs/v0/fake 150", "sdk/def/logs/v0/conformance 300",
	"plugins/log-export 300", "plugins/telemetry-otlp:plugins/telemetry-otlp/internal/otlp 800 internal",
	"sdk/def/blob/v0 200 fake conformance", "sdk/def/blob/v0/fake 200",
	"sdk/def/blob/v0/conformance 500", "plugins/blob-s3:plugins/blob-s3/internal/s3 700 internal",
	"plugins/jobs-queue:plugins/jobs-queue/internal/core 2000 internal",
	"sdk/def/http/v0 300 fake conformance", "sdk/def/http/v0/fake 300",
	"sdk/def/gateway/v0 100 fake conformance", "sdk/def/gateway/v0/fake 200",
	"sdk/def/gateway/v0/conformance 1100", "plugins/gateway-renderer/internal/render 900", "plugins/gateway-renderer:plugins/gateway-renderer/internal/readback 700 internal", "plugins/gateway-renderer/internal/files 200",
	"sdk/def/http/v0/conformance 700",
	"plugins/http-server:plugins/http-server/internal/core 1100 internal",
	"sdk/def/dialer/v0 200 fake conformance", "sdk/def/dialer/v0/fake 300", "sdk/def/dialer/v0/conformance 400",
	"plugins/dialer-guarded 300", "sdk/entity 200", "lab/eval:lab/eval/cmd/grade 1200 cmd accept", "lab/run/collect 250", "lab/run/replay 1100", "lab/eval/accept 200", "lab/run/live 1300", "lab/app 1000", "lab/estate/gitserver 100", "lab/estate/people 120", "lab/board 450",
	"sdk/def/internal/queryapi 450", "sdk/def/internal/queryreplay 250", "sdk/def/metricsquery/v0 500 fake conformance", "sdk/def/metricsquery/v0/fake 100",
	"sdk/def/metricsquery/v0/conformance 450", "plugins/metrics-query-http 100", "sdk/def/logsquery/v0 500 fake conformance", "sdk/def/logsquery/v0/fake 100",
	"sdk/def/logsquery/v0/conformance 450", "plugins/logs-query-http 100",
	"plugins/events-outbox:plugins/events-outbox/internal/core 1200 internal",
	"sdk/def/jobs/v0 400 fake conformance", "sdk/def/jobs/v0/fake 1100", "sdk/def/jobs/v0/conformance 1400",
	"sdk/def/events/v0 200 fake conformance", "sdk/def/events/v0/fake 500", "sdk/def/events/v0/conformance 900",
	"sdk/def/audit/v0 500 fake conformance", "sdk/def/audit/v0/fake 300", "sdk/def/audit/v0/conformance 800", "plugins/audit-chain:plugins/audit-chain/internal/core 600 internal",
	"sdk/def/fleettemplates/v0 500 fake conformance", "sdk/def/fleettemplates/v0/fake 500", "sdk/def/fleettemplates/v0/conformance 750",
	"plugins/fleet-composer:plugins/fleet-composer/internal/composer 900 internal",
	"sdk/def/fleet/v0 450 fake conformance", "sdk/def/fleet/v0/fake 550", "sdk/def/fleet/v0/conformance 950", "plugins/fleet:plugins/fleet/internal/core 1700 internal", "plugins/fleet-agentapi 250", "plugins/fleet/internal/mgmt 300", "plugins/fleet-sweeper 300",
	"plugins/fleet-template-ebpf-profiles 70", "plugins/fleet-template-ebpf-traces 70", "plugins/fleet-template-host-logs 100", "plugins/fleet-template-host-metrics 70", "plugins/fleet-template-otlp-receiver 70", "plugins/fleet-template-self-monitoring 70",
	"sdk/def/llm/v0 600 fake conformance", "sdk/def/llm/v0/fake 500", "sdk/def/llm/v0/conformance 800", "plugins/llm-gateway:plugins/llm-gateway/internal/core 2300 internal",
	"sdk/def/tools/v0 850 fake conformance", "sdk/def/tools/v0/fake 600", "sdk/def/tools/v0/conformance 1200", "plugins/tools:plugins/tools/internal/core 650 internal",
	"sdk/readtool 350", "plugins/tool-metrics-query 250", "plugins/tool-logs-query 200", "plugins/tool-traces-query:plugins/tool-traces-query/internal/traces 600 internal", "plugins/tool-kubernetes-read:plugins/tool-kubernetes-read/internal/core 1450 internal", "plugins/tool-mcp:plugins/tool-mcp/internal/core 1500 internal",
	"sdk/def/harnesses/v0 2100 fake conformance", "sdk/def/harnesses/v0/fake 800", "sdk/def/harnesses/v0/conformance 1900", "plugins/agent-runs:plugins/agent-runs/internal/core 1400 internal", "plugins/ask-api 400", "plugins/command-ask:plugins/command-ask/internal/site 450 internal", "plugins/command-eval 300",
	"sdk/def/agentloop/v0 800 fake conformance", "sdk/def/agentloop/v0/fake 300", "sdk/def/agentloop/v0/conformance 550", "plugins/harness-native:plugins/harness-native/internal/loop 600 internal", "plugins/loop-budget 200", "plugins/loop-compaction 200", "plugins/loop-repeat-guard 200", "plugins/loop-tool-failures 200",
	"sdk/def/llmproviders/v0 950 fake conformance", "sdk/def/llmproviders/v0/fake 400", "sdk/def/llmproviders/v0/conformance 900",
	"plugins/llm-provider-openai-compatible:plugins/llm-provider-openai-compatible/internal/wire 750 internal", "plugins/llm-provider-replay 100",
	"plugins/config-refs 200 internal", "plugins/config-refs/internal/refs 300",
	"sdk/def/configrefs/v0 300 fake conformance", "sdk/def/launch/v0 1600 fake conformance",
	"sdk/def/loader/v0 600 fake conformance", "sdk/def/composition/v0 200 fake conformance",
	"plugins/reload:plugins/reload/internal/engine 1300 internal", "plugins/reload/internal/committer 400", "plugins/reload/internal/records 200", "plugins/reload-watch-files 200", "sdk/def/reload/v0 700 fake conformance",
	"tools/teststores 200", "sdk/def/internal/scopetest 200",
}

// added are the packages that S2b adds and that are not in the tree yet. A cap whose
// directory is not in the tree holds nothing, so only these may have one, and each leaves
// the list in the commit that lands it: a package that moves does not leave its cap
// behind, and a package is under its cap from its first commit (ADR-063 decision 36).
var added []string

// make check and the test job of CI run the same line caps, those of caps (the Makefile:
// "Keep the two in step"), and the directory of each is in the tree unless it is a
// package of added.
func TestLineCapsInStep(t *testing.T) {
	mk := capsOf(commands(t, "../../Makefile"), "$(KC)")
	ci := capsOf(commands(t, "../../.github/workflows/ci.yml"), "go run ./tools/kernelcheck")
	if !slices.Equal(mk, ci) {
		t.Errorf("the line caps differ:\nMakefile: %q\nci.yml:   %q", mk, ci)
	}
	want := slices.Sorted(slices.Values(caps))
	if !slices.Equal(mk, want) {
		t.Errorf("the line caps are\n%q, want\n%q", mk, want)
	}
	// make python runs the same line of the hand-written Python as the check target, and
	// the python job of CI runs make python (ADR-063 decisions 36 and 37; G4-D1).
	py := capsOf(commandsOf(t, "../../Makefile", "python:"), "$(KC)")
	if pad := []string{"python 4200 lang=python generated=*_pb2.py generated=zz_*.py generated=*_v[0-9]*.py tests"}; !slices.Equal(py, pad) {
		t.Errorf("the line caps of the python target are %q, want %q", py, pad)
	}
	for _, c := range mk {
		for _, dir := range filepath.SplitList(strings.Fields(c)[0]) {
			p := filepath.Join("../..", dir)
			if strings.Contains(dir, "*") {
				if m, _ := filepath.Glob(p); len(m) == 0 {
					t.Errorf("the cap %q names a pattern that matches nothing in the tree", c)
				}
				continue
			}
			_, err := os.Stat(p)
			switch {
			case err != nil && !slices.Contains(added, dir):
				t.Errorf("the cap %q names a directory that is not in the tree: %v", c, err)
			case err == nil && slices.Contains(added, dir):
				t.Errorf("the cap %q names a package of added that is in the tree: it leaves the list", c)
			}
		}
	}
}

// The caps of S3 are settled at its exit (ADR-064 decision 54): the record has a row for each
// provisional one, whose cap is the measured count plus ten per cent, rounded up to the next
// hundred, and names each that S3 leaves alone. A package that a later step grows past its cap has
// a row by the same rule in ADR-065, and a higher cap by it until the exit of that step. One that
// a later step adds is in neither: its cap is that of the note that adds it.
func TestS3CapsAreSettled(t *testing.T) {
	number := func(s string) int {
		n, err := strconv.Atoi(strings.ReplaceAll(s, ",", ""))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	read := func(file, title string, atLeast int) (map[string]int, string) {
		b, err := os.ReadFile("../../docs/adr/" + file)
		if err != nil {
			t.Fatal(err)
		}
		_, text, ok := strings.Cut(string(b), "\n#### "+title+"\n")
		if !ok {
			t.Fatalf("%s has no section %q", file, title)
		}
		text, _, _ = strings.Cut(text, "\n#")
		record := map[string]int{}
		for _, m := range regexp.MustCompile("(?m)^\\| `([^`]+)` \\| ([\\d,]+) \\| ([\\d,]+) \\|$").FindAllStringSubmatch(text, -1) {
			record[m[1]] = number(m[3])
			if want := (number(m[2])*11 + 999) / 1000 * 100; record[m[1]] != want {
				t.Errorf("%s has %s lines, so its cap is %d and not %s", m[1], m[2], want, m[3])
			}
		}
		if len(record) < atLeast {
			t.Fatalf("the record of %s has %d caps: it is not read", file, len(record))
		}
		return record, text
	}
	record, text := read("ADR-064-s3-scope.md", "The caps at the S3 exit", 80)
	for _, m := range regexp.MustCompile("`([^`]+)`\\s+at\\s+([\\d,]*\\d)").FindAllStringSubmatch(text, -1) {
		record[m[1]] = number(m[2])
	}
	grown, _ := read("ADR-065-s4a-scope.md", "The caps of S3 that a later step grows", 1)
	for dir, n := range grown {
		if n <= record[dir] || record[dir] == 0 {
			t.Errorf("%s has the cap %d after S3, and %d at its exit: it grows none", dir, n, record[dir])
		}
	}
	for _, c := range caps {
		f := strings.Fields(c)
		want, ofS3 := record[f[0]]
		if n, ok := grown[f[0]]; ok {
			want = n
		}
		if ofS3 && want != number(f[1]) {
			t.Errorf("the cap of %s is %s, and the record has %d", f[0], f[1], want)
		}
		delete(record, f[0])
	}
	for _, dir := range []string{"plugins/reload-socket", "plugins/reload-socket/internal/socket"} { // left at S6a (ADR-067 decision 11)
		if _, err := os.Stat(filepath.Join("../..", dir)); err == nil {
			t.Errorf("%s is in the tree, and make check has no cap for it", dir)
		}
		delete(record, dir)
	}
	for dir := range record {
		t.Errorf("the record has a cap for %s, and make check none", dir)
	}
}

// The race-built tests of plugins/operations/internal/operations take 465 to 590 s
// beside two other copies (report §4 (as), its closing paragraph), and nine runs of
// the line passed go test's default bound of ten minutes under load. make check and the
// job race of CI each run the package with an explicit bound of its own, and the rest
// of the root module still runs under the same short race sweep.
func TestOperationsRaceTestsHaveABound(t *testing.T) {
	const (
		pkg  = "./plugins/operations/internal/operations"
		want = "go test -race -short -count=1 -timeout 30m " + pkg
	)
	for file, all := range map[string][]string{"make check": commands(t, "../../Makefile"), "the job race": commandsOf(t, "../../.github/workflows/ci.yml", "  race:")} {
		var found bool
		for _, c := range all {
			if !strings.Contains(c, pkg) {
				continue
			}
			found = true
			if c != want {
				t.Errorf("%s runs the operations tests as %q, want %q", file, c, want)
			}
		}
		if !found {
			t.Errorf("%s gives %s no command of its own with the bound of its race tests", file, pkg)
		}
	}
}

// capAt matches the phrase of the commentary above caps that states the current cap of
// the hand-written Python, with the figure that follows it, commas optional.
var capAt = regexp.MustCompile(`The cap of the hand-written Python now stands at ([\d,]+)`)

// TestCapsCommentStatesThePythonCap holds the commentary above caps to the cap that the
// table enforces for the hand-written Python (ADR-063 decision 36): the commentary
// states the figure of the entry python after that phrase, so a raise or a settlement
// that moves the cap in the table, the Makefile and ci.yml without the commentary fails
// here, and the history that the commentary keeps stands.
func TestCapsCommentStatesThePythonCap(t *testing.T) {
	b, err := os.ReadFile("caps_test.go")
	if err != nil {
		t.Fatal(err)
	}
	end := strings.Index(string(b), "var caps = []string{")
	if end < 0 {
		t.Fatal("the file holds no caps table")
	}
	m := capAt.FindStringSubmatch(string(b)[:end])
	var want string
	for _, c := range caps {
		if e := strings.Fields(c); e[0] == "python" {
			want = e[1]
		}
	}
	if m == nil || want == "" {
		t.Fatal("the commentary above caps states the cap of the hand-written Python in no phrase with a figure, or the table holds no entry for python")
	}
	if n := strings.ReplaceAll(m[1], ",", ""); n != strings.ReplaceAll(want, ",", "") {
		t.Errorf("the commentary above caps caps the hand-written Python at %s, but the caps table enforces %s", n, strings.ReplaceAll(want, ",", ""))
	}
}

// The historical provisional cap is distinct from the current cap shared
// by the proxy plugin and its internal package (ADR-063 decision 36).
func TestProxyCapCommentsMatchTheTable(t *testing.T) {
	const proxy = "plugins/remote:plugins/remote/internal/proxy"
	var want string
	for _, c := range caps {
		if f := strings.Fields(c); f[0] == proxy {
			want = f[1]
		}
	}
	if want == "" {
		t.Fatal("no combined proxy cap")
	}
	current := regexp.MustCompile(`ADR-044 decision 39 name, has ([\d,]+) lines at the S3 exit`)
	for _, path := range []string{"../../Makefile", "../../.github/workflows/ci.yml", "caps_test.go"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		matches := current.FindAllStringSubmatch(string(data), -1)
		if len(matches) != 1 || strings.ReplaceAll(matches[0][1], ",", "") != want {
			t.Errorf("%s: proxy cap comment %v; want %s", path, matches, want)
		}
	}
}

// The in-step tests read the commands that the check target of the Makefile and the test
// job of CI run, and no line that is a comment: a cap or a fence that is commented out,
// or that another target or job runs, runs in neither. Nor does one whose failure the
// check ignores: a recipe line with make's prefix -, among @, + and blanks, with the lines
// that continue it, and the lines of a step of the job, or of the job, that carries
// continue-on-error, unless it is false, or an if, which may skip it.
func TestInStepReadsCommandsAlone(t *testing.T) {
	d := t.TempDir()
	write(t, d, "Makefile", "other:\n\t$(KC) seam .\n\ncheck:\n\t@# $(KC) lines sdk/remotehost 2900 provisional\n\t# $(KC) seam .\n\t$(KC) lines loader 1300 # the cap of loader\n"+
		"\t-$(KC) seam .\n\t@-$(KC) lines boot 11800 provisional\n\t-for d in echoers; do \\\n\t\t$(KC) lines sdk/def/$$d/v0 100 || exit 1; \\\n\tdone\n"+
		"\t@ - $(KC) seam .\n\t+\t-$(KC) lines internal/vet 1500\n")
	write(t, d, "ci.yml", "jobs:\n  test:\n    steps:\n      - run: true # go run ./tools/kernelcheck seam .\n      - run: |\n"+
		"          # go run ./tools/kernelcheck lines sdk/remotehost 2900 provisional\n          go run ./tools/kernelcheck lines loader 1300\n"+
		"      - name: Seam fence\n        continue-on-error: true\n        run: go run ./tools/kernelcheck seam .\n"+
		"      - run: |\n          go run ./tools/kernelcheck lines boot 11800 provisional\n        continue-on-error: ${{ true }}\n"+
		"      - if: false\n        run: go run ./tools/kernelcheck seam .\n"+
		"  other:\n    steps:\n      - run: go run ./tools/kernelcheck seam .\n")
	write(t, d, "if.yml", "jobs:\n  test:\n    runs-on: ubuntu-24.04\n    if: false\n    steps:\n      - run: go run ./tools/kernelcheck seam .\n")
	write(t, d, "continue.yml", "jobs:\n  test:\n    steps:\n      - run: go run ./tools/kernelcheck lines loader 1300\n    continue-on-error: true\n")
	mk, ci := commands(t, filepath.Join(d, "Makefile")), commands(t, filepath.Join(d, "ci.yml"))
	if got := capsOf(mk, "$(KC)"); !slices.Equal(got, []string{"loader 1300"}) {
		t.Errorf("the caps of the Makefile are %q", got)
	}
	if got := capsOf(ci, "go run ./tools/kernelcheck"); !slices.Equal(got, []string{"loader 1300"}) {
		t.Errorf("the caps of ci.yml are %q", got)
	}
	for _, c := range slices.Concat(mk, ci) {
		if strings.HasSuffix(c, " seam .") {
			t.Errorf("a fence that no step of the check runs: %q", c)
		}
	}
	for _, f := range []string{"if.yml", "continue.yml"} {
		if got := commands(t, filepath.Join(d, f)); len(got) != 0 {
			t.Errorf("the job test of %s, which carries an if or continue-on-error, runs %q", f, got)
		}
	}
}

// make check and the test job of CI build sdk/remotehost for windows and for darwin (the
// owner answers of 2026-12-04 on group 1, answer 7, under ADR-041 decision 35), and each
// of those builds fails when the build constraints exclude every file of the package, as
// an importer's build does: a pattern alone matches no package then, and the go command
// warns and exits 0. Each build is run as the two files write it in a module of one
// package whose one file is excluded on its platform.
func TestCrossBuildsFailOnAnExcludedPackage(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.test/x\n\ngo 1.21\n")
	build := regexp.MustCompile(`GOOS=(\w+) go build ([^&;|]+)`)
	for _, file := range []string{"../../Makefile", "../../.github/workflows/ci.yml"} {
		var platforms []string
		for _, c := range commands(t, file) {
			for _, m := range build.FindAllStringSubmatch(c, -1) {
				platforms = append(platforms, m[1])
				write(t, dir, "x.go", "//go:build !"+m[1]+"\n\npackage x\n")
				cmd := exec.Command("go", append([]string{"build"}, strings.Fields(m[2])...)...)
				cmd.Dir, cmd.Env = dir, append(os.Environ(), "GOOS="+m[1], "GOWORK=off")
				if out, err := cmd.CombinedOutput(); err == nil {
					t.Errorf("%s: GOOS=%s go build %s passes on a package whose files the constraints exclude:\n%s", file, m[1], strings.TrimSpace(m[2]), out)
				}
			}
		}
		slices.Sort(platforms)
		if !slices.Equal(platforms, []string{"darwin", "windows"}) {
			t.Errorf("%s cross-builds for %q, want darwin and windows", file, platforms)
		}
	}
}
