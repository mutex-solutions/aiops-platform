// SPDX-License-Identifier: Apache-2.0

package smokeboot_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// TestAskAndDecideWithAiopsctlOnDSN: on the built binary, with the real rows of the approvals, the changes
// and the incidents on PostgreSQL and the shipped profile of aiopsctl, a person asks for a change on what an
// incident is about, and the incident waits for its approval. Merging the incident takes the request back:
// the change and its ticket are denied, and nobody can vote on them. A second change is read and approved
// by another person, on the plan that the ticket shows, and is written. Who asked has no vote.
func TestAskAndDecideWithAiopsctlOnDSN(t *testing.T) {
	s := newLifecycleSite(t)
	s.bundles = "aiops-datasources, aiops-pillars-mvp, "
	o := harness.NewOperators(t)
	const both = "[api, worker]"
	p := s.boot("[default]", "{}", "{}", o.Rows(both, "default"),
		fmt.Sprintf("    - {id: lease-static, plugin: aiops-test/lease-static, roles: %[1]s}\n    - {id: executor-noop, plugin: aiops-test/executor-noop, roles: %[1]s}\n", both),
		"- {id: \"pillar-incident:remediation-executor-kubernetes\", enabled: false}\n- {id: \"pillar-incident:lease-kubernetes\", enabled: false}\n",
		"- {id: agent-runs, config: {cold: 1s}}\n- {id: harness-native, enabled: false}\n",
		"- {id: approval, required: true}\n- {id: sql-postgres, required: true}\n- {id: tenant-handle, required: true}\n- {id: kv-postgres, required: true}\n- {id: jobs-queue, required: true}\n- {id: events-outbox, required: true}\n",
		"- {id: audit-chain, required: true}\n- {id: tenant-directory, required: true}\n- {id: identity, required: true}\n- {id: secrets, required: true}\n- {id: kek-local-file, required: true}\n",
		fmt.Sprintf("- {id: tenant-directory, config: {admins: [{subject: %q, role: tenant-admin}, {subject: %q, role: operator}, {subject: %q, role: approver}, {subject: %q, role: approver}]}}\n",
			o.Subject("default", "amy"), o.Subject("default", "cat"), o.Subject("default", "cat"), o.Subject("default", "ann")))
	s.until("the saga", time.Minute, s.saga, "default"+made+"1 ")
	if got, ok := p.Until(time.Minute, func(got harness.Snapshot) bool {
		for _, row := range []string{"signal-ingest-alert-webhook", "correlate", "casefile", "change-hub", "approval", "approval-surface-api", "remediation", "executor-noop", "operators-default"} {
			if got.RowState(row) != "ACTIVE" {
				return false
			}
		}
		return true
	}); !ok {
		t.Fatalf("the rows are not ACTIVE: %+v", got.State.Rows)
	}
	amy, cat := o.At(p, "default", "amy"), o.At(p, "default", "cat")
	url, _ := amy.Site()
	ask := func(who harness.Operator, route, body string, to any) {
		t.Helper()
		if code, text := who.Ask(route, body); code/100 != 2 || json.Unmarshal([]byte(text), to) != nil {
			t.Fatalf("%s = %d %s", route, code, text)
		}
	}
	d, err := testdist.Distribution()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir() // which trusts the distribution and has nothing else: the profile is the shipped one
	trusted.Write(t, home, d.Signed)
	ctl := func(who string, argv ...string) (code int, stdout, stderr string) {
		var out, said bytes.Buffer
		code = aiopsctl.Run(t.Context(), argv, aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &said, Dir: home, Files: os.DirFS("/"),
			Environ: []string{"AIOPS_HOME=" + home, "PWD=" + home, "AIOPS_API_URL=" + url, "AIOPS_API_TOKEN=" + o.Token("default", who)}},
			aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Limits: boot.DefaultLimits(), Shipped: d.Shipped, Suites: packSuites})
		return code, out.String(), said.String()
	}
	// wants runs a command that has to end so, and returns what it prints.
	wants := func(who string, code int, part string, argv ...string) string {
		t.Helper()
		got, out, said := ctl(who, argv...)
		if got != code || !strings.Contains(out+said, part) {
			t.Fatalf("aiopsctl %q of %s: exit %d, %q, %q; want %d with %q", argv, who, got, out, said, code, part)
		}
		return out
	}
	until := func(what, who, part string, argv ...string) {
		t.Helper()
		last := ""
		for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			if _, last, _ = ctl(who, argv...); strings.Contains(last, part) {
				return
			}
		}
		t.Fatalf("not in a minute: %s: aiopsctl %q prints\n%s", what, argv, last)
	}

	// Two incidents, one on the workload and one that nothing places.
	var token struct{ Token string }
	ask(amy, "POST /v1/admin/signals/tokens", `{"name":"router"}`, &token)
	var alerts []map[string]any
	for _, labels := range []map[string]string{{"alertname": "WebDown", "severity": "warning", "cluster": "prod", "namespace": "shop", "workload_kind": "Deployment", "workload": "web"}, {"alertname": "Odd", "severity": "warning", "job": "node"}} {
		alerts = append(alerts, map[string]any{"status": "firing", "labels": labels, "startsAt": "2026-01-02T03:04:05Z", "endsAt": "0001-01-01T00:00:00Z", "fingerprint": labels["alertname"]})
	}
	body, err := json.Marshal(map[string]any{"version": "4", "status": "firing", "alerts": alerts, "groupKey": "g", "truncatedAlerts": 0})
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.NewRequestWithContext(t.Context(), "POST", url+"/v1/ingest/signal-ingest-alert-webhook", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+token.Token)
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	if said, _ := io.ReadAll(res.Body); res.Body.Close() != nil || res.StatusCode != 200 {
		t.Fatalf("the alerts are answered %d %s", res.StatusCode, said)
	}
	const web = "workload:prod/shop/Deployment/web"
	of := map[string]string{} // the incidents by their keys, the one that nothing places by ""
	for end := time.Now().Add(time.Minute); len(of) < 2; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the incidents are %v", of)
		}
		var page struct{ Incidents []incidents.Record }
		ask(cat, "GET /v1/incidents", "", &page)
		for _, r := range page.Incidents {
			if r.Key.String() == web {
				of[web] = r.ID
			} else {
				of[""] = r.ID
			}
		}
	}

	// asks has cat ask for a mark on the workload, and returns the change and its ticket.
	asks := func(mark string) (change, ticket string) {
		t.Helper()
		change = strings.TrimSpace(wants("cat", 0, "waits for its approval", "change", "request", "mark", "--executor", "noop", "--target", web, "--params", `{"mark":"`+mark+`"}`))
		m := regexp.MustCompile(`(?m)^([a-z0-9]+) +mark +` + web).FindStringSubmatch(wants("ann", 0, "mark", "approvals", "list"))
		if m == nil {
			t.Fatal("approvals list does not show the open ticket")
		}
		return change, m[1]
	}
	change, ticket := asks("blue")
	until("the incident waits", "cat", "awaiting_approval", "incident", "show", of[web])
	wants("cat", 0, "is merged into", "incident", "merge", of[web], "--into", of[""])
	until("the merge takes the change back", "cat", "denied", "change", "show", change)
	wants("cat", 0, "the incident "+of[web]+" is merged into "+of[""], "change", "show", change)
	until("and its ticket", "ann", "denied", "approvals", "show", ticket)
	s.is("the ticket and the change after the merge", "SELECT state || ' ' || reason FROM approval.approval_request UNION ALL SELECT state || ' ' || reason FROM change_hub.change_record",
		"denied approval: the request is taken back", "denied the incident "+of[web]+" is merged into "+of[""])
	if out := wants("ann", 0, "", "approvals", "list"); strings.Contains(out, ticket) {
		t.Errorf("a ticket that was taken back is still offered:\n%s", out)
	}

	change, ticket = asks("green")
	shown := wants("ann", 0, `{"mark":"green"}`, "approvals", "show", ticket)
	m := regexp.MustCompile(`--plan ([0-9a-f]{12})`).FindStringSubmatch(shown)
	if m == nil || !strings.Contains(shown, "put the mark back") || !strings.Contains(shown, o.Subject("default", "cat")) {
		t.Fatalf("approvals show prints\n%s", shown)
	}
	wants("cat", 1, "who asks has no vote", "approvals", "approve", ticket, "--plan", m[1])
	wants("ann", 1, "another plan", "approvals", "approve", ticket, "--plan", "000000000000")
	wants("ann", 0, "approved", "approvals", "approve", ticket, "--plan", m[1])
	until("the write", "cat", "write-1", "change", "show", change)
	wants("cat", 0, change, "change", "list")
	_, last := asks("red")
	wants("ann", 0, "denied", "approvals", "deny", last)
	wants("ann", 1, "no such ticket", "approvals", "show", "nothing")
	s.stop(p)
}
