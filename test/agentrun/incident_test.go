// SPDX-License-Identifier: Apache-2.0

package agentrun

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kubetest"
	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

const (
	// workload is what the alert is about, and web where the cluster has it.
	workload = "workload:prod/shop/Deployment/web"
	web      = "/apis/apps/v1/namespaces/shop/deployments/web"

	incidentCassette = "testdata/incident.cassette.jsonl"
)

// alert is what the alert router of a tenant posts: one alert, on a workload that both tenants name so.
func alert(tenant, status string) map[string]any {
	name, summary := "workload-replicas-short", "One of two replicas of web is ready"
	if tenant != "default" {
		name, summary = "workload-crash-loop", "The other shop restarts"
	}
	// With the fraction of its second: an alert that was over before the write counts after five quiet minutes.
	ends := map[string]string{"firing": "0001-01-01T00:00:00Z", "resolved": time.Now().UTC().Format(time.RFC3339Nano)}[status]
	return map[string]any{"version": "4", "status": status, "groupKey": tenant, "truncatedAlerts": 0, "alerts": []any{map[string]any{
		"status": status, "startsAt": "2026-12-23T07:25:00Z", "endsAt": ends, "fingerprint": name, "annotations": map[string]string{"summary": summary},
		"labels": map[string]string{"alertname": name, "severity": "warning", "cluster": "prod", "namespace": "shop", "workload_kind": "Deployment", "workload": "web",
			"rule_id": name, "rule_pack": "kubernetes-workload", "signal_type": "degraded"}}}}
}

// investigator is what the model of the cassette answers, written by hand: for the tenant default it reads
// the metrics, the logs and the cluster and names its three results, and the other tenant has nothing to
// read.
func investigator(_ *http.Request, q *llmproviders.CompletionRequest) llmproviders.Message {
	said, read := "", 0
	for _, m := range q.Messages {
		said += m.Text
		if m.Role == llmproviders.Tool {
			read++
		}
	}
	answer := func(summary, cause, evidence string) llmproviders.Message {
		return llmproviders.Message{Text: `{"summary":"` + summary + `","cause":"` + cause + `","rootCause":{"kind":"workload","names":[{"label":"cluster","value":"prod"},{"label":"namespace","value":"shop"},{"label":"workload_kind","value":"Deployment"},{"label":"workload","value":"web"}]},` +
			`"evidence":[` + evidence + `],"suspectChangeId":"","actionsTaken":["read what the site recorded"],"confidence":0.6,"followUps":["Restart the workload web, so that its pods load the new library"]}`}
	}
	switch {
	case strings.Contains(said, "The other shop restarts"):
		return answer("The workload web restarts.", "Not known: nothing was read.", "")
	case read > 0:
		return answer("One replica of web is short since openssl was upgraded on web-1.", "The library was upgraded on the host and the pods still run with the old one [r2].",
			`{"result":"r1","shows":"The load of the host was low."},{"result":"r2","shows":"openssl was upgraded a minute before the alert."},{"result":"r3","shows":"The workload runs the image shop:1."}`)
	}
	return llmproviders.Message{ToolCalls: []llmproviders.ToolCall{
		{ID: "call-1", Name: "tool-metrics-query", Arguments: `{"operation":"instant","query":"node_load1","at":"2025-12-22T10:42:00Z","limit":10}`},
		{ID: "call-2", Name: "tool-logs-query", Arguments: `{"operation":"lines","query":"{evidence=\"change\"}","from":"2026-12-23T07:24:00Z","to":"2026-12-23T07:25:00Z","limit":10}`},
		{ID: "call-3", Name: "tool-kubernetes-read", Arguments: `{"operation":"get","kind":"Deployment","namespace":"shop","name":"web"}`},
	}}
}

// mailbox is a web server of the site to which notifier-webhook posts.
type mailbox struct {
	*httptest.Server
	mu  sync.Mutex
	got string
}

func newMailbox(t testing.TB) *mailbox {
	m := &mailbox{}
	m.Server = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		defer m.mu.Unlock()
		m.got += string(b) + "\n"
	}))
	t.Cleanup(m.Close)
	return m
}

func (m *mailbox) has(text string) bool { return m.count(text) > 0 }

func (m *mailbox) count(text string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Count(m.got, text)
}

// first is the first message that holds text.
func (m *mailbox) first(text string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for l := range strings.Lines(m.got) {
		if strings.Contains(l, text) {
			return l
		}
	}
	return ""
}

// person is one who calls the site.
type person struct {
	*shipped
	harness.Operator
}

// asks makes a request that has to be answered with code, and reads the answer into to.
func (p person) asks(route, body string, code int, to any) {
	p.Helper()
	got, text := p.Ask(route, body)
	if got != code {
		p.Fatalf("%s = %d %s, want %d", route, got, text, code)
	}
	if to != nil {
		if err := json.Unmarshal([]byte(text), to); err != nil {
			p.Fatalf("%s answers %s: %v", route, text, err)
		}
	}
}

// sender makes a token of the tenant for its alert router, and returns what posts with it.
func (p person) sender(admin person) func(any) {
	p.Helper()
	var made struct{ Token string }
	admin.asks("POST /v1/admin/signals/tokens", `{"name":"router"}`, http.StatusCreated, &made)
	url, _ := p.Site()
	return func(payload any) {
		p.Helper()
		b, err := json.Marshal(payload)
		if err != nil {
			p.Fatal(err)
		}
		r, err := http.NewRequestWithContext(p.Context(), http.MethodPost, url+"/v1/ingest/signal-ingest-alert-webhook", bytes.NewReader(b))
		if err != nil {
			p.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+made.Token)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			p.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			said, _ := io.ReadAll(res.Body)
			p.Fatalf("the payload is answered %d %s", res.StatusCode, said)
		}
	}
}

// incident is the one incident of the tenant, whole.
func (p person) incident() (r incidents.Record) {
	p.Helper()
	var page struct{ Incidents []incidents.Record }
	p.asks("GET /v1/incidents", "", http.StatusOK, &page)
	if len(page.Incidents) == 1 {
		p.asks("GET /v1/incidents/"+page.Incidents[0].ID, "", http.StatusOK, &r)
	} else if len(page.Incidents) > 1 {
		p.Fatalf("the tenant has %d incidents", len(page.Incidents))
	}
	return r
}

// change is what a test reads of an answer of change-hub.
type change struct {
	ID, State, Reason, Verdict, Digest, Requester string
	Receipt                                       *struct{ Ref string }
}

func (p person) await(what string, ok func() bool) {
	p.Helper()
	for end := time.Now().Add(time.Minute); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			p.Fatalf("%s did not come; the incident is %+v", what, p.incident())
		}
	}
}

// TestAnIncidentIsRepaired: the way of an incident from its alert to its end on the release binary, on the
// shipped profile self-host-full with the config that an operator writes and on the real stores. The alert
// comes in on the route of its sender, the incident opens, and the investigation reads the metrics, the logs
// and the cluster with the shipped persona; its answer passes the contract. A person asks for the restart that
// it advises, may not approve that alone, and another one approves. The executor writes it once with a lease, the
// check on the alert finds it cleared, and the incident ends with it. The other check, which reads the write back, is
// asked only while the alert goes on: TestTheVerdictsOnAClusterOnDSN of cmd/aiopsctl/smokeboot has it. The other tenant has an incident on a workload of
// the same name, and sees nothing of all that. The model is a replay of what is written down here; the
// stores answer from their corpora, which hold no query of fleet-sweeper, so that row is off, and the
// cluster is sdk/testkit/kubetest.
func TestAnIncidentIsRepaired(t *testing.T) {
	st, cluster, mail := newStores(t), kubetest.New(t), newMailbox(t)
	cluster.Add(web, `{"kind":"Deployment","apiVersion":"apps/v1","spec":{"replicas":2,"selector":{"matchLabels":{"app":"web"}},"template":{"metadata":{"labels":{"app":"web"}},"spec":{"containers":[{"name":"app","image":"shop:1"}]}}}}`)
	provider, model := "", (*agentsite.Model)(nil)
	if *update {
		model = agentsite.NewModel(t)
		model.Answer(investigator)
		provider = fmt.Sprintf("    - {id: model, plugin: aiops/llm-provider-openai-compatible, roles: [api, worker], config: {name: scripted, baseURL: %q}}\n", model.URL)
	} else {
		tape, err := filepath.Abs(incidentCassette)
		if err != nil {
			t.Fatal(err)
		}
		provider = fmt.Sprintf("    - {id: model, plugin: aiops/llm-provider-replay, roles: [api, worker], config: {name: scripted, cassettes: [%q]}}\n", tape)
	}
	tenants := []string{"default", "acme"}
	s := ship(t, "self-host-full", tenants, st.refs(), func(s *shipped) string {
		at := func(secret string) string {
			b, err := json.Marshal(map[string]any{"clusters": map[string]any{"prod": map[string]string{"address": cluster.URL, "authority": cluster.Authority(), secret: "token"}}})
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		sub := s.people.Subject
		return fmt.Sprintf(`- id: llm-gateway
  config:
    models: [{alias: default, provider: scripted, model: scripted, price: {inputPerMillion: "0", cachedInputPerMillion: "0", outputPerMillion: "0"}, contextTokens: 32768, outputTokens: 4096}]
- {id: "pillar-incident:tool-kubernetes-read", config: {kubeconfig: cluster}}
- {id: "pillar-incident:remediation-executor-kubernetes", config: %s}
- {id: "pillar-incident:lease-kubernetes", config: %s}
- {id: notifications, config: {digest: 1s}}
- {id: fleet-sweeper, enabled: false}
- {id: notifier-webhook, config: {receives: [incidents, approvals, digests, pages], url: %q}}
- {id: tenant-directory, config: {admins: [{subject: %q, role: tenant-admin}, {subject: %q, role: operator}, {subject: %[5]q, role: approver}, {subject: %[6]q, role: approver}, {subject: %[7]q, role: viewer}]}}
- insert:
`, at("credential"), at("issuer"), mail.URL, sub("default", "amy"), sub("default", "ann"), sub("default", "bob"), sub("default", "vic")) + s.people.Rows("[edge, api, worker]", tenants...) + provider
	})
	s.whole()
	who := func(tenant, name string) person { return person{s, s.people.At(s.Proc, tenant, name)} }
	amy, ann, bob, eve := who("default", "amy"), who("default", "ann"), who("default", "bob"), who("acme", "eve")
	vic := who("default", "vic")
	s.holds("the tenants", "SELECT tenant_id FROM tenant_directory.tenant WHERE status = 'active' ORDER BY tenant_id", "acme", "default")
	if err := smokeboot.Exec(t.Context(), s.db, "INSERT INTO tenant_directory.tenant_binding SELECT 'acme', '"+s.people.Subject("acme", "eve")+"', role, now() FROM unnest(ARRAY['tenant-admin', 'operator', 'approver']) role"); err != nil {
		t.Fatal(err)
	}
	kubeconfig := fmt.Sprintf("apiVersion: v1\nkind: Config\ncurrent-context: prod\ncontexts: [{name: prod, context: {cluster: prod, user: reader}}]\nclusters: [{name: prod, cluster: {server: %q, certificate-authority-data: %s}}]\nusers: [{name: reader, user: {token: %s}}]\n",
		cluster.URL, base64.StdEncoding.EncodeToString([]byte(cluster.Authority())), cluster.Token(kubetest.Reader))
	for _, x := range [][3]string{{"metrics-query-http", "service-token", "metrics-token"}, {"logs-query-http", "service-token", "logs-token"}, {"tool-kubernetes-read", "cluster", kubeconfig},
		{"remediation-executor-kubernetes", "token", cluster.Token(kubetest.Reader)}, {"lease-kubernetes", "token", cluster.Token(kubetest.Issuer)}} {
		amy.asks("PUT /v1/admin/secrets/aiops%2F"+x[0]+"/"+x[1], x[2], http.StatusNoContent, nil)
	}

	// The alert opens the incident, and the run answers.
	mine, theirs := ann.sender(amy), eve.sender(eve)
	mine(alert("default", "firing"))
	theirs(alert("acme", "firing"))
	for _, p := range []person{ann, eve} {
		p.await("the end of the investigation", func() bool { r := p.incident(); return len(r.Runs) == 1 && r.Runs[0].Over() })
	}
	if *update {
		if err := record(incidentCassette, "Written by hand: the answers to the incidents of test/agentrun", model.Asked(), func(_ int, q *llmproviders.CompletionRequest) llmproviders.Message {
			return investigator(nil, q)
		}); err != nil {
			t.Fatal(err)
		}
	}
	one, two := ann.incident(), eve.incident()
	run := one.Runs[0]
	if one.Key.String() != workload || one.Policy != "automatic" || run.State != incidents.RunComplete || run.Contract != incidents.RCAv1 || len(run.Flags) != 0 || run.Harness != "harness-native" || run.StoppedBy != string(harnesses.Done) {
		t.Fatalf("the incident is %+v", one)
	}
	var rca incidents.RCA
	if err := json.Unmarshal(run.RCA, &rca); err != nil || rca.Reference.String() != workload {
		t.Fatalf("the answer names %q, %v: %s", rca.Reference, err, run.RCA)
	}
	var read []string
	for _, e := range rca.Evidence {
		if !e.Found {
			t.Errorf("the run has no result for the evidence %+v", e)
		}
		read = append(read, e.Tool)
	}
	if want := []string{"tool-metrics-query", "tool-logs-query", "tool-kubernetes-read"}; !slices.Equal(read, want) {
		t.Errorf("the evidence is of the tools %q, want %q", read, want)
	}
	// The answer is written down here whatever the tools say, so what they said is held to the facts that it names.
	steps, err := smokeboot.Column(t.Context(), s.db, "SELECT step FROM agent_runs.run_step WHERE tenant_id = 'default' AND kind = 'tool-result' ORDER BY seq")
	facts := []string{"2025-12-22 10:42:00 2", "openssl", "shop:1"}
	if err != nil || len(steps) != len(facts) {
		t.Fatalf("the run has %d results, %v; want %d", len(steps), err, len(facts))
	}
	for i, fact := range facts {
		var w harnesses.Step
		if err := json.Unmarshal([]byte(steps[i]), &w); err != nil || w.ToolResult == nil || w.ToolResult.Status != tools.OK || !strings.Contains(w.ToolResult.Body, fact) {
			t.Errorf("the result of %s is %s, %v; want one that is ok and says %q", read[i], steps[i], err, fact)
		}
	}
	if two.ID == one.ID || two.Key != one.Key || two.Runs[0].State != incidents.RunComplete {
		t.Fatalf("the incident of the other tenant is %+v", two)
	}

	// The notices begin with the opening, and that of the analysis has what can be asked for: the restart, for the
	// tenant that has a credential of the cluster.
	const offer = "aiopsctl change request rollout-restart --target " + workload
	ann.await("the notice of the analysis", func() bool { return mail.has(offer) })
	eve.await("the notice of the other analysis", func() bool { return mail.count("The analysis of ") >= 2 })
	if n := mail.count(offer); n != 1 {
		t.Errorf("the restart is offered %d times, want once and to one tenant", n)
	}
	for _, id := range []string{one.ID, two.ID} {
		if l := mail.first(id); !strings.Contains(l, incidents.TopicOpened) {
			t.Errorf("the first notice of the incident %s is %s", id, l)
		}
	}

	// Ann asks for the restart. She may not approve it, and nothing is written until Bob does.
	var c change
	const restart = `{"executor":"kubernetes","action":"rollout-restart","target":"` + workload + `"}`
	ann.asks("POST /v1/changes", restart, http.StatusCreated, &c)
	var tickets struct {
		Approvals []struct{ ID, Digest, Requester string }
	}
	bob.asks("GET /v1/approvals?state=open", "", http.StatusOK, &tickets)
	if c.State != "pending_approval" || len(tickets.Approvals) != 1 || tickets.Approvals[0].Digest != c.Digest {
		t.Fatalf("the change is %+v, and what is to be approved %+v", c, tickets)
	}
	decide, vote := "POST /v1/approvals/"+tickets.Approvals[0].ID+":decide", `{"vote":"approve","digest":"`+c.Digest+`"}`
	ann.asks(decide, vote, http.StatusForbidden, nil)
	for _, route := range []string{"GET /v1/incidents", "GET /v1/incidents/" + one.ID, "GET /v1/incidents/" + one.ID + "/timeline", "GET /v1/changes/" + c.ID} {
		vic.asks(route, "", http.StatusOK, nil)
	}
	// Reading approvals needs a separate permission from reading an incident or change.
	vic.asks("GET /v1/approvals?state=open", "", http.StatusForbidden, nil)
	vic.asks("GET /v1/approvals/"+tickets.Approvals[0].ID, "", http.StatusForbidden, nil)
	vic.asks("POST /v1/changes", restart, http.StatusForbidden, nil)
	vic.asks(decide, vote, http.StatusForbidden, nil)
	bob.await("the notice of the approval", func() bool { return mail.has(tickets.Approvals[0].ID) })
	// The other tenant has the same names, every role and the ids.
	for route, code := range map[string]int{"GET /v1/incidents/" + one.ID: 404, "GET /v1/incidents/" + one.ID + "/timeline": 404, "GET /v1/changes/" + c.ID: 404, "GET /v1/approvals/" + tickets.Approvals[0].ID: 404, decide: 404} {
		body := ""
		if route == decide {
			body = vote
		}
		eve.asks(route, body, code, nil)
	}
	if code, text := eve.Ask("GET /v1/changes", ""); code != 200 || strings.Contains(text, c.ID) {
		t.Errorf("the changes of the other tenant are %d %s", code, text)
	}
	if code, text := eve.Ask("POST /v1/changes", restart); code == http.StatusCreated {
		t.Errorf("a tenant with no credential of the cluster has the change %s", text)
	}
	if _, writes := cluster.Traffic(); writes != 0 {
		t.Fatalf("%d writes reached the cluster before the approval", writes)
	}
	bob.asks(decide, vote, http.StatusOK, nil)
	now := func() change { ann.asks("GET /v1/changes/"+c.ID, "", http.StatusOK, &c); return c }
	ann.await("the write", func() bool { return now().Receipt != nil })
	if _, writes := cluster.Traffic(); writes != 1 || !strings.Contains(fmt.Sprint(cluster.Get(web)), "aiops/restarted-from") || len(cluster.Secrets()) != 0 {
		t.Errorf("one approval made %d writes and left the leases %q: %v", writes, cluster.Secrets(), cluster.Get(web))
	}

	// The alert is over, and with it the change and the incident.
	mine(alert("default", "resolved"))
	ann.await("the end of the change", func() bool { return slices.Contains([]string{"completed", "failed", "uncertain"}, now().State) })
	if c.State != "completed" || c.Verdict != "cleared" {
		t.Errorf("the change ends as %+v", c)
	}
	ann.await("the end of the incident", func() bool { return !ann.incident().Closed.IsZero() })
	if r := ann.incident(); r.State != incidents.Resolved || r.Firing != 0 {
		t.Errorf("the incident ends as %+v", r)
	}
	ann.await("the notice of the end", func() bool { return mail.has("Resolved: workload-replicas-short on " + workload) })
	if r := eve.incident(); !r.Closed.IsZero() || r.Firing != 1 || r.Change != "" {
		t.Errorf("the incident of the other tenant has become %+v", r)
	}
	st.asked(t, 2, "Bearer metrics-token", "Bearer logs-token")
	s.pagePath()
	if code := s.Stop(30 * time.Second); code != 0 {
		t.Errorf("the process ends with %d", code)
	}
}

// TestTheGraverIncidentGoesFirst: more incidents wait than the site has slots, on the release binary with its own
// queue. A graver one that comes last is the next that is investigated, and a slot that is free goes to a run that
// waits within two seconds on average (05-c3-pillars.md section 5.4; BM-1d).
func TestTheGraverIncidentGoesFirst(t *testing.T) {
	model := agentsite.NewModel(t)
	const thinks = 3 * time.Second
	model.Answer(func(r *http.Request, _ *llmproviders.CompletionRequest) llmproviders.Message {
		select {
		case <-time.After(thinks):
		case <-r.Context().Done():
		}
		return llmproviders.Message{Text: "{}"}
	})
	s := ship(t, "self-host-full", []string{"default"}, nil, func(s *shipped) string {
		return fmt.Sprintf(`- id: llm-gateway
  config:
    models: [{alias: default, provider: scripted, model: scripted, price: {inputPerMillion: "0", cachedInputPerMillion: "0", outputPerMillion: "0"}, contextTokens: 32768, outputTokens: 4096}]
- {id: tenant-directory, config: {admins: [{subject: %q, role: tenant-admin}]}}
- insert:
`, s.people.Subject("default", "amy")) + s.people.Rows("[edge, api, worker]", "default") +
			fmt.Sprintf("    - {id: model, plugin: aiops/llm-provider-openai-compatible, roles: [api, worker], config: {name: scripted, baseURL: %q}}\n", model.URL)
	})
	s.whole()
	s.holds("the tenant", "SELECT tenant_id FROM tenant_directory.tenant WHERE status = 'active'", "default")
	amy := person{s, s.people.At(s.Proc, "default", "amy")}
	posts := amy.sender(amy)
	fires := func(name, kind string) {
		a := alert("default", "firing")
		one := a["alerts"].([]any)[0].(map[string]any)
		one["fingerprint"], a["groupKey"] = name, name
		labels := one["labels"].(map[string]string)
		labels["workload"], labels["signal_type"] = name, kind
		posts(a)
	}
	const many = 12
	for i := range many {
		fires(fmt.Sprintf("web-%02d", i), "degraded")
	}
	s.holds("the runs that wait", fmt.Sprintf("SELECT 'some' FROM casefile.investigation HAVING count(*) = %d AND count(*) FILTER (WHERE state = 'running') >= 1", many), "some")
	fires("graver", "down")
	const runs = "SELECT split_part(i.correlation_key, '/', 4) FROM agent_runs.run r JOIN casefile.investigation v ON v.tenant_id = r.tenant_id AND v.run_id = r.id JOIN casefile.incident i ON i.tenant_id = v.tenant_id AND i.id = v.incident_id "
	var before []string
	for end := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		order, err := smokeboot.Column(t.Context(), s.db, runs+"WHERE r.attempt > 0 ORDER BY r.started_at")
		if at := slices.Index(order, "graver"); err == nil && at >= 0 {
			before = order[:at]
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the graver incident is not investigated; the runs are %q, %v", order, err)
		}
	}
	filed, err := smokeboot.Column(t.Context(), s.db, "SELECT count(*)::text FROM agent_runs.run r, (SELECT min(asked) AS asked FROM (SELECT (doc::json ->> 'asked')::timestamptz AS asked, incident_id FROM casefile.investigation) x WHERE incident_id = (SELECT id FROM casefile.incident WHERE correlation_key LIKE '%graver%')) g WHERE r.started_at > g.asked AND r.started_at < (SELECT started_at FROM agent_runs.run WHERE id = (SELECT run_id FROM casefile.investigation WHERE incident_id = (SELECT id FROM casefile.incident WHERE correlation_key LIKE '%graver%')))")
	if err != nil || len(filed) != 1 || filed[0] != "0" && filed[0] != "1" { // one may have begun as it was filed
		t.Errorf("after the graver incident came %q others were investigated before it, %v; %q went before", filed, err, before)
	}
	s.holds("the end of all runs", fmt.Sprintf("SELECT 'all' FROM agent_runs.run HAVING count(*) FILTER (WHERE state = 'ended') = %d", many+1), "all")
	// Two slots are busy for twice the span less what they stand idle: at the end of the last run but one, for
	// no longer than a run, and before each run but the first two, for two seconds on average at the most.
	const idle = "SELECT extract(epoch FROM 2 * (max(closed_at) - min(started_at)) - sum(closed_at - started_at) - max(closed_at - started_at))::numeric(9, 2)::text FROM agent_runs.run"
	stood, err := smokeboot.Column(t.Context(), s.db, idle)
	if err != nil || len(stood) != 1 {
		t.Fatal(stood, err)
	}
	t.Logf("while %d runs waited the slots stood idle for %s s in all", many-1, stood[0])
	if got, err := strconv.ParseFloat(stood[0], 64); err != nil || got > 2*(many-1) {
		t.Errorf("a slot stands idle for more than two seconds for each of the %d runs that wait: %s s in all, %v", many-1, stood[0], err)
	}
}
