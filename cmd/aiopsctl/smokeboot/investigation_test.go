// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	changehub "github.com/mutex-solutions/aiops-platform/plugins/change-hub"
	contextpack "github.com/mutex-solutions/aiops-platform/plugins/context-pack"
	rcacontract "github.com/mutex-solutions/aiops-platform/plugins/rca-contract"
	alertwebhook "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-alert-webhook"
	gitopswebhook "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-gitops-webhook"
	toolchangelookup "github.com/mutex-solutions/aiops-platform/plugins/tool-change-lookup"
	approvalfake "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	harnessworld "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// logsTool is a read tool of a pack, as the footer of the first message lists it.
type logsTool struct{ readTool }

func (l logsTool) Describe(ctx context.Context) (*tools.ToolSpec, error) {
	s, err := l.readTool.Describe(ctx)
	s.Signal, s.Dialect, s.ScopeNote = tools.Logs, "LogQL", "every cluster"
	return s, err
}

// detective is a harness that reads once and answers as a model would: with the names as the alerts
// spell them, the id of what it read, and as its suspect the first change of any tenant.
type detective struct {
	mu    sync.Mutex
	first map[string]string // the first message, by the subject
	seen  []string          // the ids of the changes of every message
	found map[string]string // what tool-change-lookup says of the incident of the run, by the subject
}

func (*detective) Describe() *harnesses.Descriptor {
	return &harnesses.Descriptor{ID: "test/detective", Version: "1", Kinds: harnesses.Kinds()}
}

func (d *detective) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	text := harnesses.Text(req.FirstMessage)
	d.mu.Lock()
	d.first[req.Task.Subject] = text
	d.seen = append(d.seen, changes.CandidateIDs(text)...)
	suspect := d.seen[0]
	d.mu.Unlock()
	if len(req.Answer) == 0 {
		return fmt.Errorf("the run is asked for no form of an answer")
	}
	call := &tools.InvokeRequest{ID: "c1", Name: "logs", Args: json.RawMessage(`{"q":"{service=\"cart\"}"}`)}
	if err := out.Send(&harnesses.Step{Run: req.Run.ID, ToolCall: &harnesses.ToolCall{ID: call.ID, Name: call.Name, Args: call.Args}}); err != nil {
		return err
	}
	if _, err := req.Tools.Invoke(ctx, call); err != nil {
		return err
	}
	if err := out.Send(&harnesses.Step{Run: req.Run.ID, ToolResult: &harnesses.ToolResult{CallID: call.ID}}); err != nil {
		return err
	}
	call = &tools.InvokeRequest{ID: "c2", Name: toolchangelookup.Name, Args: json.RawMessage(`{"operation":"incident"}`)}
	if err := out.Send(&harnesses.Step{Run: req.Run.ID, ToolCall: &harnesses.ToolCall{ID: call.ID, Name: call.Name, Args: call.Args}}); err != nil {
		return err
	}
	looked, err := req.Tools.Invoke(ctx, call)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.found[req.Task.Subject] = looked.Body
	d.mu.Unlock()
	answer := fmt.Sprintf(`{"summary":"cart fails","cause":"a new image","rootCause":{"kind":"service","names":[{"label":"service","value":"cart"},{"label":"namespace","value":"shop"}]},"evidence":[{"result":"r1","shows":"an error"},{"result":"r9","shows":"nothing"}],"suspectChangeId":%q,"actionsTaken":["read the logs"],"confidence":0.8,"followUps":["roll back"]}`, suspect)
	return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: "This is what I found:\n```json\n" + answer + "\n```", StoppedBy: harnesses.Done}})
}

// TestAnInvestigationOnDSN: a pipeline tells of a change and an alert opens an incident, for two tenants
// that name the same service. The first message of each run has the alert, the change of its own tenant
// alone, the tools and what nobody looked at; and the answer is stored with the reference that code
// built, the query that code found for its evidence, and a suspect that is marked as listed only for the
// tenant whose change it is.
func TestAnInvestigationOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	hub := changehub.New()
	stateful := append(append([]kernel.Plugin{}, incidentRows...), hub)
	s := newSecretsSite(t, append(append([]kernel.Plugin{}, signalStateful...), stateful...)...)
	s.launcher.Flags = map[string]string{"role": "all"}
	harnessworld.Over(t, s.root, s.directory, s.rows)
	_, floor := approvalfake.New()
	kerneltest.Mount(s.root, floor)
	p := newSignalProcess(t, s, alertwebhook.Plugin, stateful...)
	rows := []composition.Row{{ID: harnesses.PillarRow("incident"), Plugin: "core:group", State: kernel.Active, Config: map[string]any{"tools": []any{"logs", toolchangelookup.Name},
		"kinds": map[string]any{"investigate": map[string]any{"firstMessage": "context-pack", "answer": "rca-contract"}}}}}
	d := &detective{first: map[string]string{}, found: map[string]string{}}
	var inc incidents.Incidents
	for _, row := range []struct {
		id     string
		plugin kernel.Plugin
	}{{"signal-ingest-gitops-webhook", gitopswebhook.Plugin}, {"context-pack", contextpack.Plugin}, {"rca-contract", rcacontract.Plugin}, {toolchangelookup.Name, toolchangelookup.Plugin},
		{"logs", kernel.Define(kernel.Plugin{ID: "aiops-test/logs", Inject: []kernel.Dep{kernel.Need(tools.Key)}, Apply: func(c *kernel.Context, _ any) error {
			return tools.Key.Of(c).Register(c, "logs", tools.Options{}, logsTool{readTool{"logs", func(q string) (*tools.InvokeResult, error) {
				return &tools.InvokeResult{Body: "an error", Reference: &tools.Reference{Query: q, Link: "https://logs.example.com/x"}}, nil
			}}})
		}})},
		{"harness-native", kernel.Define(kernel.Plugin{ID: "aiops-test/detective", Inject: []kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(incidents.Key)}, Apply: func(c *kernel.Context, _ any) error {
			inc = incidents.Key.Of(c)
			return harnesses.Key.Of(c).Register(c, "harness-native", d)
		}})}} {
		f := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: row.id}).Plugin(row.plugin, nil)
		if err := f.Await(t.Context()); err != nil {
			t.Fatalf("the row %s: %v", row.id, err)
		}
		rows = append(rows, composition.Row{ID: row.id, Plugin: row.plugin.ID, State: kernel.Active})
	}
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: rows})

	post := func(path, token string, body []byte) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		res := p.web.Do(httpdef.Public, r)
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s is answered %d", path, res.StatusCode)
		}
	}
	cart := map[string]string{"alertname": "HighErrorRate", "severity": "warning", "service": "cart", "namespace": "shop", "cluster": "prod"}
	// investigated posts the alert of the tenant and returns the incident once its run has ended.
	investigated := func(tenant, token string) (r incidents.Record) {
		t.Helper()
		post("/v1/ingest/alert-webhook", token, alertsPayload("cart", 0, cart))
		p.until("the run of "+tenant, func() bool {
			ctx := tenantsfake.As(t.Context(), tenant)
			all, err := inc.List(ctx, incidents.Filter{})
			if err != nil || len(all) != 1 {
				return false
			}
			r, err = inc.Get(ctx, all[0].ID)
			return err == nil && len(r.Runs) == 1 && r.Runs[0].Over()
		})
		return r
	}
	rca := func(r incidents.Record) (a incidents.RCA) {
		t.Helper()
		run := r.Runs[0]
		if run.State != incidents.RunComplete || run.Contract != incidents.RCAv1 || len(run.Flags) != 0 || !strings.HasPrefix(run.Text, "This is what I found:") {
			t.Fatalf("the run is %+v", run)
		}
		if err := json.Unmarshal(run.RCA, &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	acme, globex := p.token(t, "acme"), p.token(t, "globex")
	change := func(app, at string) []byte {
		return []byte(`{"schema":"change/1","source":"pipeline","app":"` + app + `","revision":"1.8.2","outcome":"synced","cluster":"prod","namespace":"shop","service":"cart","at":"` + at + `","message":"a new image"}`)
	}
	post("/v1/ingest/signal-ingest-gitops-webhook", acme, change("cart", "2026-01-02T03:00:00Z")) // four minutes before the alert
	post("/v1/ingest/signal-ingest-gitops-webhook", acme, change("older", "2025-12-30T03:00:00Z"))
	p.until("the changes of acme", func() bool {
		var n int
		return p.admin.QueryRow(t.Context(), "SELECT count(*) FROM change_hub.external_change WHERE tenant_id = 'acme'").Scan(&n) == nil && n == 2
	})

	one := investigated("acme", acme)
	first, a := d.first[incidents.Subject(one.ID)], rca(one)
	for _, want := range []string{"HighErrorRate firing since 2026-01-02T03:04:05Z\ncluster=prod namespace=shop service=cart\n", ": same key, by pipeline (automation) at 2026-01-02T03:00:00Z, synced, on ",
		"; cart at the revision 1.8.2: a new image\n[[end changes ", "\nsignal logs: logs, LogQL, every cluster\nno tool is offered for: metrics, traces, profiles\n"} {
		if !strings.Contains(first, want) {
			t.Errorf("the first message has no %q:\n%s", want, first)
		}
	}
	ids := changes.CandidateIDs(first)
	if len(ids) != 1 || a.SuspectChangeID != ids[0] || !a.SuspectListed {
		t.Errorf("the run was given the changes %v, and its suspect is %q, listed %v", ids, a.SuspectChangeID, a.SuspectListed)
	}
	// The tool answers for the incident of the run with the changes of the first message, line by line.
	_, block, _ := strings.Cut(first, "[[changes ")
	_, block, _ = strings.Cut(block, "]]\n")
	block, _, _ = strings.Cut(block, "[[end changes ")
	if found := d.found[incidents.Subject(one.ID)]; block == "" || !strings.HasSuffix(found, ": "+incidents.Subject(one.ID)+"\n"+block) {
		t.Errorf("tool-change-lookup says\n%s\nand the first message\n%s", found, block)
	}
	if a.Reference.String() != "service:prod/shop/cart" || a.Reference != one.Key {
		t.Errorf("the reference is %q, want the service of the alert", a.Reference)
	}
	want := []incidents.Evidence{{Result: "r1", Shows: "an error", Found: true, Tool: "logs", Query: `{service="cart"}`, Link: "https://logs.example.com/x"}, {Result: "r9", Shows: "nothing"}}
	if !slices.Equal(a.Evidence, want) {
		t.Errorf("the evidence is %+v, want %+v", a.Evidence, want)
	}

	two := investigated("globex", globex)
	first, a = d.first[incidents.Subject(two.ID)], rca(two)
	if changes.CandidateIDs(first) != nil || !strings.Contains(first, "\nthe ledger holds no change for this key, its hosts or its namespace since 2026-01-01T03:04:05Z\n") {
		t.Errorf("the first message of a tenant with no change is\n%s", first)
	}
	if found := d.found[incidents.Subject(two.ID)]; !strings.Contains(found, "Nothing matched") || changes.CandidateIDs(found) != nil {
		t.Errorf("a tenant with no change is told\n%s", found)
	}
	if a.SuspectListed || a.SuspectChangeID != ids[0] || a.Reference != two.Key {
		t.Errorf("a tenant whose answer names the change of another one has %+v", a)
	}
}
