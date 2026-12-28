// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// The server binary embeds the release's shipped bundles and profiles as
// serve.Distribution.Shipped (ADR-060 decision 27). On a home that trusts its signed
// manifest and holds no profile, --profile dev boots the shipped dev: each row of
// aiops-core is ACTIVE, and http-server names its internal listener in run/admin.json of the home
// (ADR-067 decision 10), and so is sidecars-static of aiops-selfhost, on a home with no
// endpoint table (ADR-063 decision 39; ADR-047 decision 29). A file of the home wins over the shipped one: a dev of the home
// that lists a bundle nothing ships is refused, naming it.
func TestBootsTheShippedDevProfile(t *testing.T) {
	// The S6a exit runs this case on the server of an image that it built, with its manifest.
	bin, built := os.Getenv("AIOPS_T3_SERVER"), filepath.Join(t.TempDir(), "aiops")
	_, signed, _, err := dist.Load()
	if bin != "" {
		signed, err = os.ReadFile(os.Getenv("AIOPS_T3_MANIFEST"))
	} else if out, berr := exec.Command("go", "build", "-o", built, ".").CombinedOutput(); berr != nil {
		t.Fatalf("go build of cmd/aiops: %v\n%s", berr, out)
	} else {
		bin = built
	}
	if err != nil {
		t.Fatal(err)
	}
	// The same binary shows the request of the update check, on a machine with no site (ADR-069 decision 6).
	show := exec.Command(bin, "update-check")
	show.Env = []string{}
	if out, err := show.CombinedOutput(); err != nil || !strings.Contains(string(out), "\nrequest: GET https://updates.mutex.solutions/v1/aiops-platform/check?method=unknown\n") {
		t.Errorf("aiops update-check: %v\n%s", err, out)
	}
	home := func(files map[string][]byte) string {
		h := t.TempDir()
		for name, data := range trusted.Files(t, signed) {
			files[name] = data
		}
		for name, data := range files {
			p := filepath.Join(h, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return h
	}

	s3 := os.Getenv("AIOPS_TEST_S3")
	if strings.TrimSpace(s3) == "" {
		t.Fatal("AIOPS_TEST_S3 is unset; it names the object test store of the row blob-s3 of the shipped dev, and no embedded engine of one exists (ADR-064 decision 55)")
	}
	ctx, db := t.Context(), sqlfake.New(t)
	if err := smokeboot.ApplyBootstrap(ctx, db.DSN, db.RolePrefix); err != nil {
		t.Fatalf("bootstrap the throwaway database roles: %v", err)
	}
	patch := fmt.Sprintf("- {id: sql-postgres, config: {dsn: \"${file:sql-runtime-dsn}\", rolePrefix: %q}}\n"+
		"- {id: sql-platform, config: {platformDsn: \"${file:sql-platform-dsn}\", migrationDsn: \"${file:sql-migration-dsn}\", roleAdminDsn: \"${file:sql-role-admin-dsn}\", rolePrefix: %q}}\n"+
		"- {id: durable, config: {rolePrefix: %q}}\n", db.RolePrefix, db.RolePrefix, db.RolePrefix) + smokeboot.AnyPorts
	refs, err := smokeboot.Refs(db.DSN, db.RolePrefix, s3)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"test.patch.yml": []byte(patch)}
	for name, data := range refs {
		files["refs/"+name] = data
	}
	h := home(files)
	log, err := os.Create(filepath.Join(t.TempDir(), "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command(bin, "--profile", "dev", "--home", h, "--patch", filepath.Join(h, "test.patch.yml"), "--refs-dir", filepath.Join(h, "refs"))
	cmd.Env, cmd.Stdout, cmd.Stderr = []string{"HOME=" + h}, log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	output := func() string { b, _ := os.ReadFile(log.Name()); return string(b) }
	var st serve.Status
	active := func() bool {
		return len(st.Rows) > 0 && !slices.ContainsFunc(st.Rows, func(r serve.StatusRow) bool { return r.State != "ACTIVE" })
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for deadline := time.After(time.Minute); st.Phase != "stopped" && !(st.Phase == "running" && active()); {
		select {
		case <-deadline:
			t.Fatalf("dev did not settle within a minute: %+v\n%s", st, output())
		case <-tick.C:
		}
		if b, err := os.ReadFile(filepath.Join(runfile.Dir(h), serve.StatusFile)); err == nil {
			_ = json.Unmarshal(b, &st)
		}
	}
	_, serr := os.Stat(filepath.Join(runfile.Dir(h), httpdef.AdminFile))
	_ = cmd.Process.Signal(syscall.SIGTERM)
	werr := cmd.Wait()
	var ids []string
	for _, r := range st.Rows {
		ids = append(ids, r.ID)
	}
	slices.Sort(ids)
	if want := []string{"admin-api", "agent-runs", "annotator", "approval", "approval-surface-api", "ask-api", "audit-chain", "auth", "auth-endpoints", "auth-keys", "blob-s3", "casefile", "change-hub", "chat", "clock", "config-refs", "content", "context-pack", "correlate", "credential-lease", "dialer-guarded", "durable", "events-outbox", "fleet", "fleet-agentapi", "fleet-composer", "fleet-sweeper", "fleet-template-ebpf-profiles", "fleet-template-ebpf-traces", "fleet-template-host-logs", "fleet-template-host-metrics", "fleet-template-otlp-receiver", "fleet-template-self-monitoring", "gateway-renderer", "harness-native", "http-server", "identity", "identity-oidc", "identity-service-token", "identity-site-operator", "jobs-queue", "kek-local-file", "kv-postgres", "limiter", "llm-gateway", "llm-provider-openai-compatible", "loader", "log-export", "logs-query-http", "loop-budget", "loop-compaction", "loop-repeat-guard", "loop-tool-failures", "metrics-query-http", "notifications", "notifier-webhook", "operations", "paging", "pii-pseudonym", "pillar-change", "pillar-change:signal-ingest-gitops-webhook", "pillar-compliance", "pillar-compliance:compliance", "pillar-compliance:signal-ingest-policyreport", "pillar-incident", "pillar-incident:lease-kubernetes", "pillar-incident:remediation-executor-kubernetes", "pillar-incident:tool-change-lookup", "pillar-incident:tool-kubernetes-read", "pillar-incident:tool-runbook-fetch", "plugin-index", "plugin-inventory", "plugin-manager", "rca-contract", "readiness", "reload", "reload-watch-files", "remediation", "restart-policy", "router", "secrets", "sidecars-static", "signal-core", "signal-ingest-alert-webhook", "signal-ingest-generic-json", "sql-platform", "sql-postgres", "stack-provisioning", "storm-mode", "telemetry", "tenant-directory", "tenant-handle", "tenant-lifecycle", "tenant-trees", "tool-logs-query", "tool-metrics-query", "tool-oncall-who", "tool-traces-query", "tools", "verify-alert-cleared", "verify-readback"}; st.Phase != "running" || !active() || !slices.Equal(ids, want) {
		t.Fatalf("dev on a home with no profile: %+v; want each of %v ACTIVE\n%s", st, want, output())
	}
	if serr != nil || werr != nil {
		t.Errorf("run/admin.json: %v; the stop: %v\n%s", serr, werr, output())
	}

	h = home(map[string][]byte{"profiles/dev/profile.yaml": []byte("bundles: [aiops-core, unshipped]\n")})
	out, err := exec.Command(bin, "--profile", "dev", "--home", h).CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != boot.ExitRefused || !strings.Contains(string(out), "unshipped") {
		t.Errorf("dev of the home that lists a bundle nothing ships: %v; want exit %d naming it\n%s", err, boot.ExitRefused, out)
	}
}
