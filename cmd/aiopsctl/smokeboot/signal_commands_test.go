// SPDX-License-Identifier: Apache-2.0

package smokeboot_test

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// reports is the API server of a cluster with the reports of a policy engine in some namespaces.
type reports struct {
	mu sync.Mutex
	of map[string]string // the result of the one rule in each namespace
}

func (c *reports) set(of map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.of = of
}

func (c *reports) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	items := []any{}
	namespace, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/apis/openreports.io/v1alpha1/namespaces/"), "/")
	switch {
	case r.Header.Get("Authorization") != "Bearer the-account":
		w.WriteHeader(http.StatusUnauthorized)
		return
	case r.URL.Path == "/api/v1/namespaces":
		for name := range c.of {
			items = append(items, map[string]any{"metadata": map[string]any{"name": name}})
		}
	case c.of[namespace] != "":
		items = append(items, map[string]any{"metadata": map[string]any{"name": "r", "namespace": namespace, "annotations": map[string]string{"note": "of-the-customer"}}, "source": "kyverno",
			"scope":   map[string]string{"kind": "Deployment", "namespace": namespace, "name": "web"},
			"results": []any{map[string]string{"policy": "disallow-privilege-escalation", "rule": "privilege-escalation", "result": c.of[namespace], "severity": "high"}}})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]string{"resourceVersion": "7"}, "items": items})
}

// TestWhatComesInOnTheBinaryOnDSN: on the built binary, with signal-core, the row of the scanners and
// compliance, the commands of aiops-stack-cli do the whole way of a finding. An operator makes a
// token, which is printed once, at the internal listener that run/admin.json of the home names; the
// push sends the reports of a cluster with it, and compliance opens
// a finding, closes one that passes and one whose namespace is gone. The map of a tenant is read,
// written on its version and not on an old one. A token that is revoked sends nothing any more, and
// nobody without the permission makes one.
func TestWhatComesInOnTheBinaryOnDSN(t *testing.T) {
	s := newLifecycleSite(t)
	o := harness.NewOperators(t)
	ann, bob := o.Subject("default", "ann"), o.Subject("default", "bob")
	p := s.boot("[default]", "{}", "{}", o.Rows("[api, worker]", "default"), `    - {id: signal-ingest-policyreport, plugin: aiops/signal-ingest-policyreport, roles: [api, worker]}
    - {id: compliance, plugin: aiops/compliance, roles: [api, worker]}
`, fmt.Sprintf("- {id: tenant-directory, config: {admins: [{subject: %q, role: tenant-admin}, {subject: %q, role: viewer}], limits: {ingest: {perSecond: 50}}}}\n", ann, bob))
	s.until("the saga", time.Minute, s.saga, "default"+made+"1 ")
	if got, ok := p.Until(time.Minute, func(got harness.Snapshot) bool {
		return got.RowState("compliance") == "ACTIVE" && got.RowState("signal-ingest-policyreport") == "ACTIVE" && got.RowState("operators-default") == "ACTIVE"
	}); !ok {
		t.Fatalf("the rows are not ACTIVE: %+v", got.State.Rows)
	}
	at := regexp.MustCompile(`http listener open.*listener=public.*?(127\.0\.0\.1:\d+)`).FindStringSubmatch(p.Output())
	if at == nil {
		t.Fatal("the process has not opened its public listener")
	}
	route := "http://" + at[1] + "/v1/ingest/signal-ingest-policyreport"

	api := &reports{of: map[string]string{"shop": "fail", "pay": "fail", "idle": "pass"}}
	cluster := httptest.NewTLSServer(api)
	t.Cleanup(cluster.Close)
	dir := t.TempDir()
	if err := write(dir, map[string]string{"account/token": "the-account\n", "account/ca.crt": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cluster.Certificate().Raw})),
		"other.yaml": "kind: label\nrow: signal-ingest-policyreport\nversion: 0\nlabels:\n  - {to: service, from: [app]}\n"}); err != nil {
		t.Fatal(err)
	}
	if err := write(p.Home, map[string]string{"profiles/cli/profile.yaml": "bundles: [aiops-core, aiops-cli, aiops-stack-cli]\n",
		"profiles/cli/aiops.patch.yml": fmt.Sprintf("- {id: command-findings, config: {apiUrl: %q, account: %q}}\n", cluster.URL, dir+"/account")}); err != nil {
		t.Fatal(err)
	}
	d, err := testdist.Distribution()
	if err != nil {
		t.Fatal(err)
	}
	wants := func(token string, code int, stdout, stderr string, args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		got := aiopsctl.Run(t.Context(), args, aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &errOut, Dir: dir, Files: os.DirFS("/"),
			Environ: []string{"AIOPS_HOME=" + p.Home, "PWD=" + dir, "AIOPS_API_TOKEN=" + token}},
			aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Limits: boot.DefaultLimits(), Shipped: d.Shipped, Suites: packSuites})
		if got != code || !regexp.MustCompile("^(?:"+stdout+")$").MatchString(out.String()) || !strings.Contains(errOut.String(), stderr) {
			t.Fatalf("aiopsctl %q: exit %d, %q, %q; want %d, %s, %q", args, got, out.String(), errOut.String(), code, stdout, stderr)
		}
		return strings.TrimSpace(out.String())
	}
	admin, viewer := o.Token("default", "ann"), o.Token("default", "bob")

	token := wants(admin, 0, `aiops-in\.default\.[A-Za-z0-9_-]{43}\n`, "is shown this once", "ingest-token", "create", "--name", "the scanner of prod")
	wants(viewer, 1, "", "secrets.write", "ingest-token", "create", "--name", "x")
	wants("nobody", 1, "", "does not know the token", "ingest-token", "list")
	listed := wants(admin, 0, `ID .*\n([0-9a-f]{16}) +the scanner of prod +`+regexp.QuoteMeta(ann)+` .*\n`, "", "ingest-token", "list")
	id := regexp.MustCompile(`\n([0-9a-f]{16}) `).FindStringSubmatch(listed)[1]
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	push := []string{"findings", "push", "--url", route, "--cluster", "prod", "--scanner", "kyverno", "--format", "openreports", "--token-file", "token"}
	const findings = `SELECT concat_ws(' ', scope, resource, state, close_reason) FROM compliance.finding WHERE tenant_id = 'default' ORDER BY 1`
	wants("", 0, "prod: 4 scopes of kyverno are sent, and the index is complete\n", "", push...)
	s.until("the findings", time.Minute, findings, "pay pay/Deployment/web open ", "shop shop/Deployment/web open ")
	s.until("the scopes", time.Minute, `SELECT scope || CASE WHEN listed_at IS NULL THEN '' ELSE ' listed' END FROM compliance.listing ORDER BY scope COLLATE "C"`, "_cluster", "_index listed", "idle", "pay", "shop")
	api.set(map[string]string{"shop": "pass", "idle": "pass"})
	wants("", 0, "prod: 3 scopes .*\n", "", push...)
	s.until("the findings that closed", time.Minute, findings, "pay pay/Deployment/web closed gone", "shop shop/Deployment/web closed fixed")

	doc := wants(admin, 0, "(?s)kind: label\nrow: signal-ingest-policyreport\nversion: 0\n", "", "label-map", "show", "--row", "signal-ingest-policyreport")
	if err := os.WriteFile(filepath.Join(dir, "map.yaml"), []byte(doc+"\nlabels:\n  - {to: service, from: [app, team]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wants(viewer, 1, "", "secrets.write", "label-map", "apply", "-f", "map.yaml")
	wants(admin, 0, "the label map of the row signal-ingest-policyreport is at version 1, which holds for new signals\n", "", "label-map", "apply", "-f", "map.yaml")
	wants(admin, 1, "", "409", "label-map", "apply", "-f", "other.yaml")
	wants(admin, 0, "kind: label\nrow: signal-ingest-policyreport\nversion: 1\nlabels:\n  - to: service\n    from: \\[app, team\\]\n", "", "label-map", "show", "--row", "signal-ingest-policyreport")

	wants(admin, 0, "", "has ended", "ingest-token", "revoke", id)
	wants(admin, 1, "", "404", "ingest-token", "revoke", id)
	wants("", 1, "", "does not take the token", push...)

	s.is("the chain", `SELECT concat_ws(' ', action, actor) FROM audit_chain.audit_event WHERE tenant_id = 'default' AND action ~ '^(ingest_token|signal_map)' ORDER BY seq`,
		"ingest_token.created "+ann, "signal_map.written "+ann, "ingest_token.deleted "+ann)
	s.stop(p)
	if strings.Contains(p.Output(), token) || strings.Contains(p.Output(), admin) {
		t.Error("the output of the process holds a token")
	}
	for table, text := range map[string]string{"signal_core.ingest_token": token, "audit_chain.audit_event": token} {
		s.is(text[:8]+" in "+table, "SELECT count(*)::text FROM "+table+" t WHERE strpos(t::text, '"+text+"') > 0", "0")
	}
	s.is("what no finding needs", "SELECT count(*)::text FROM signal_core.raw_group WHERE strpos(convert_from(body, 'UTF8'), 'of-the-customer') > 0", "0")
}
