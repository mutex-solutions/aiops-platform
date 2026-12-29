// SPDX-License-Identifier: Apache-2.0

package agentrun

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

const (
	changeCassette = "testdata/change.cassette.jsonl"
	changeLookup   = "tool-change-lookup"
	syncAt         = "2026-01-02T03:04:05Z"
	syncApp        = "storefront"
	syncRevision   = "4f2c1d9a"
)

func syncAnswer(_ *http.Request, q *llmproviders.CompletionRequest) llmproviders.Message {
	text, found := "", ""
	for _, m := range q.Messages {
		if m.Role == llmproviders.User {
			text += m.Text + "\n"
		}
		if m.Role == llmproviders.Tool {
			found = m.Text
		}
	}
	if found == "" {
		return agentsite.Call(changeLookup, `{"operation":"incident"}`)
	}
	var id, cited, evidence, cause string
	if ids := changes.CandidateIDs(text); len(ids) == 1 && slices.Equal(changes.CandidateIDs(found), ids) {
		id = ids[0]
		cited, _, _ = strings.Cut(strings.TrimPrefix(found, "["), "]\n")
		for line := range strings.Lines(found) {
			if strings.HasPrefix(line, id+": ") {
				evidence = strings.TrimSpace(line)
				break
			}
		}
		cause = "The sync preceded the alert [" + cited + "]; its effect on web is not known."
	} else {
		cause = "No matching change was found; the cause is not known."
	}
	items := ""
	if evidence != "" {
		items = fmt.Sprintf(`{"result":%q,"shows":%q}`, cited, evidence)
	}
	namespace := "shop"
	if strings.Contains(text, "namespace=backoffice") {
		namespace = "backoffice"
	}
	return llmproviders.Message{Text: fmt.Sprintf(`{"summary":"The workload web is degraded.","cause":%q,"rootCause":{"kind":"workload","names":[{"label":"cluster","value":"prod"},{"label":"namespace","value":%q},{"label":"workload_kind","value":"Deployment"},{"label":"workload","value":"web"}]},"evidence":[%s],"suspectChangeId":%q,"actionsTaken":["Read the change ledger"],"confidence":0.5,"followUps":["Check whether the sync affected web"]}`, cause, namespace, items, id)}
}

// TestASyncIsCitedInTheAnswer follows a sync and an alert through the shipped profile. The sync has
// no target called web, so only its destination namespace ties it to the alert. Replay can name the
// ledger row because its ID comes from the sender row and event identity, not the investigation ID.
func TestASyncIsCitedInTheAnswer(t *testing.T) {
	// The shipped group qualifies the sender's route with its row ID.
	const parser = "pillar-change:signal-ingest-gitops-webhook"
	fixture := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "signal-ingest-gitops-webhook", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var scripted *agentsite.Model
	var provider string
	if *update {
		scripted = agentsite.NewModel(t)
		scripted.Answer(syncAnswer)
		provider = fmt.Sprintf("    - {id: model, plugin: aiops/llm-provider-openai-compatible, roles: [api, worker], config: {name: scripted, baseURL: %q}}\n", scripted.URL)
	} else {
		tape, err := filepath.Abs(changeCassette)
		if err != nil {
			t.Fatal(err)
		}
		provider = fmt.Sprintf("    - {id: model, plugin: aiops/llm-provider-replay, roles: [api, worker], config: {name: scripted, cassettes: [%q]}}\n", tape)
	}
	tenants := []string{"default", "acme"}
	s := ship(t, "self-host-full", tenants, nil, func(s *shipped) string {
		return fmt.Sprintf(`- id: llm-gateway
  config:
    models: [{alias: default, provider: scripted, model: scripted, price: {inputPerMillion: "0", cachedInputPerMillion: "0", outputPerMillion: "0"}, contextTokens: 32768, outputTokens: 4096}]
- {id: fleet-sweeper, enabled: false}
- {id: tenant-directory, config: {admins: [{subject: %q, role: tenant-admin}, {subject: %q, role: operator}]}}
- insert:
`, s.people.Subject("default", "amy"), s.people.Subject("default", "ann")) + s.people.Rows("[edge, api, worker]", tenants...) + provider
	})
	s.whole()
	s.holds("the tenants", "SELECT tenant_id FROM tenant_directory.tenant WHERE status = 'active' ORDER BY tenant_id", "acme", "default")
	if err := smokeboot.Exec(t.Context(), s.db, "INSERT INTO tenant_directory.tenant_binding SELECT 'acme', '"+s.people.Subject("acme", "eve")+"', role, now() FROM unnest(ARRAY['tenant-admin', 'operator']) role"); err != nil {
		t.Fatal(err)
	}
	amy := person{s, s.people.At(s.Proc, "default", "amy")}
	ann := person{s, s.people.At(s.Proc, "default", "ann")}
	eve := person{s, s.people.At(s.Proc, "acme", "eve")}
	mine, theirs := ann.sender(amy), eve.sender(eve)
	var made struct{ Token string }
	if code, body := amy.Ask("POST /v1/admin/signals/tokens", `{"name":"gitops"}`); code != http.StatusCreated || json.Unmarshal([]byte(body), &made) != nil || made.Token == "" {
		t.Fatalf("the sender credential was not issued (HTTP %d)", code)
	}
	url, _ := ann.Site()
	post := func(body string) {
		t.Helper()
		q, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/v1/ingest/"+parser, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		q.Header.Set("Authorization", "Bearer "+made.Token)
		q.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		if r.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(r.Body)
			t.Fatalf("the sync webhook returns %d: %s", r.StatusCode, strings.ReplaceAll(string(b), made.Token, "[redacted]"))
		}
	}
	post(fixture("template-synced.json"))
	post(strings.ReplaceAll(fixture("event-applied.json"), "shop", "backoffice"))
	s.holds("both syncs reach the ledger", "SELECT app FROM change_hub.external_change WHERE tenant_id = 'default' ORDER BY app", "flux-system/apps", syncApp)
	only := func(db *sqlfake.Bundle, query string) string {
		t.Helper()
		rows, err := smokeboot.Column(t.Context(), db, query)
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s returns %q, %v; want one row", query, rows, err)
		}
		return rows[0]
	}
	column := func(query string) string { t.Helper(); return only(s.db, query) }
	// view reads a view as the dashboards do, by their login.
	view := func(query string) string {
		t.Helper()
		dsn, err := smokeboot.BootstrapDSN(s.db.DSN, s.db.RolePrefix, driver.PrincipalReaderLogin)
		if err != nil {
			t.Fatal(err)
		}
		return only(&sqlfake.Bundle{DSN: dsn}, query)
	}
	id := column("SELECT id FROM change_hub.external_change WHERE tenant_id = 'default' AND app = 'storefront'")
	other := column("SELECT id FROM change_hub.external_change WHERE tenant_id = 'default' AND app = 'flux-system/apps'")

	investigate := func(p person, send func(any), tenant, namespace string) (incidents.Record, incidents.RCA, string, *harnesses.ToolResult) {
		t.Helper()
		a := alert(tenant, "firing")
		item := a["alerts"].([]any)[0].(map[string]any)
		item["startsAt"] = "2026-01-02T03:08:05Z"
		item["labels"].(map[string]string)["namespace"] = namespace
		item["fingerprint"], a["groupKey"] = namespace+"-web", namespace
		send(a)
		key := "workload:prod/" + namespace + "/Deployment/web"
		var r incidents.Record
		for end := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
			var page struct{ Incidents []incidents.Record }
			p.asks("GET /v1/incidents", "", http.StatusOK, &page)
			for _, listed := range page.Incidents {
				if listed.Key.String() == key {
					p.asks("GET /v1/incidents/"+listed.ID, "", http.StatusOK, &r)
					break
				}
			}
			if len(r.Runs) == 1 && r.Runs[0].Over() {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("the investigation of %s in %s did not end: %+v", key, tenant, r)
			}
		}
		run := r.Runs[0]
		if r.Key.String() != key || r.Policy != "automatic" || run.State != incidents.RunComplete || run.Contract != incidents.RCAv1 || len(run.Flags) != 0 || run.Harness != "harness-native" || run.StoppedBy != string(harnesses.Done) {
			t.Fatalf("the incident of %s is %+v", tenant, r)
		}
		var rca incidents.RCA
		if err := json.Unmarshal(run.RCA, &rca); err != nil || rca.Reference != r.Key {
			t.Fatalf("the answer of %s is %s, %v", tenant, run.RCA, err)
		}
		var blocks []harnesses.Block
		var step harnesses.Step
		if err := json.Unmarshal([]byte(column(fmt.Sprintf("SELECT first_message FROM agent_runs.run WHERE tenant_id = '%s' AND id = '%s'", tenant, run.ID))), &blocks); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(column(fmt.Sprintf("SELECT step FROM agent_runs.run_step WHERE tenant_id = '%s' AND run_id = '%s' AND kind = 'tool-result'", tenant, run.ID))), &step); err != nil {
			t.Fatal(err)
		}
		if step.ToolResult == nil || step.ToolResult.Status != tools.OK || step.ToolResult.Tool != changeLookup {
			t.Fatalf("the lookup of %s is %+v", tenant, step.ToolResult)
		}
		return r, rca, harnesses.Text(blocks), step.ToolResult
	}
	cites := func(facts []string, rca incidents.RCA, first string, result *harnesses.ToolResult) string {
		t.Helper()
		id := facts[0]
		if rca.SuspectChangeID != id || !rca.SuspectListed || len(rca.Evidence) != 1 || !rca.Evidence[0].Found || rca.Evidence[0].Result != result.Result || rca.Evidence[0].Tool != changeLookup || rca.Evidence[0].Operation != "incident" {
			t.Fatalf("the answer does not cite the sync %s: %+v", id, rca)
		}
		seen := result.Seen
		if seen == "" {
			seen = result.Body
		}
		for _, text := range []string{first, seen} {
			if ids := changes.CandidateIDs(text); !slices.Equal(ids, []string{id}) {
				t.Errorf("the candidates are %q, want only %q", ids, id)
			}
		}
		evidence := rca.Evidence[0].Shows
		if evidence == "" || !strings.Contains(seen, evidence) || !strings.Contains(first, evidence) {
			t.Errorf("the cited evidence is not in the first message and the lookup: %q", evidence)
		}
		for _, fact := range append(facts, "same namespace") {
			if !strings.Contains(evidence, fact) {
				t.Errorf("the cited evidence lacks %q: %s", fact, evidence)
			}
		}
		return evidence
	}
	facts := []string{id, "argo-cd", "synced", syncApp, syncRevision, "namespace:prod/shop", "cluster:prod", syncAt}
	one, rca, first, result := investigate(ann, mine, "default", "shop")
	evidence := cites(facts, rca, first, result)
	if strings.Contains(first, other) || strings.Contains(result.Body, other) {
		t.Errorf("the sync in backoffice is shown for the incident in shop")
	}
	two, otherRCA, otherFirst, otherResult := investigate(eve, theirs, "acme", "shop")
	if two.ID == one.ID || otherRCA.SuspectChangeID != "" || otherRCA.SuspectListed || len(otherRCA.Evidence) != 0 {
		t.Errorf("the incident of the other tenant is %+v, with answer %+v", two, otherRCA)
	}
	otherText := otherFirst + "\n" + otherResult.Body
	if changes.CandidateIDs(otherText) != nil || strings.Contains(otherText, id) || strings.Contains(otherText, other) || !strings.Contains(otherResult.Body, "Nothing matched") {
		t.Errorf("the other tenant sees %s\nand %s", otherFirst, otherResult.Body)
	}
	eve.asks("GET /v1/incidents/"+one.ID, "", http.StatusNotFound, nil)
	eve.asks("GET /v1/changes/"+id, "", http.StatusNotFound, nil)

	_, flux, fluxFirst, fluxResult := investigate(ann, mine, "default", "backoffice")
	cites([]string{other, "kustomize-controller", "synced", "flux-system/apps", "main@sha1:4f2c1d9a", "namespace:prod/backoffice", "cluster:prod", syncAt}, flux, fluxFirst, fluxResult)
	if *update {
		asked := scripted.Asked()
		if len(asked) != 6 {
			t.Fatalf("the three investigations made %d requests, want six", len(asked))
		}
		// The lookup includes the incident ID, which is different on every run.
		if err := writeCassette(changeCassette, "The sync and the alert; go test -update rewrites the ordered answers.", asked, func(_ int, q *llmproviders.CompletionRequest) llmproviders.Message {
			return syncAnswer(nil, q)
		}, func(*llmproviders.CompletionRequest) bool { return true }); err != nil {
			t.Fatal(err)
		}
	}

	ctl := changeCommands(t, ann)
	show := ctl("incident", "show", one.ID)
	if !strings.Contains(show, "suspect     "+id+"\n") || !strings.Contains(show, "["+result.Result+"] "+evidence) {
		t.Errorf("incident show lacks the suspect or its citation:\n%s", show)
	}
	reported := ctl("change", "show", id)
	for _, field := range [][2]string{{"source", "argo-cd"}, {"outcome", "synced"}, {"app", syncApp}, {"revision", syncRevision}, {"at", syncAt}, {"target", "namespace:prod/shop"}, {"target", "cluster:prod"}} {
		if !strings.Contains(show, fmt.Sprintf("\n  %-9s %s\n", field[0], field[1])) || !strings.Contains(reported, fmt.Sprintf("\n%-11s %s\n", field[0], field[1])) {
			t.Errorf("the commands do not both show %s %s:\n%s\n%s", field[0], field[1], show, reported)
		}
	}
	if !strings.HasPrefix(reported, "change      "+id+"\n") {
		t.Errorf("change show does not name the ledger ID:\n%s", reported)
	}
	// The Analysis and Ledger panels read the same reported change.
	const ledger = `concat_ws('|', c.id, c.source, c.state, c.summary, c.targets, to_char(c.at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'))`
	want := strings.Join([]string{id, "argo-cd", "synced", "storefront 4f2c1d9a successfully synced (all tasks run)", "workload:prod/shop/Deployment/cart-web namespace:prod/shop cluster:prod", syncAt}, "|")
	if got := view("SELECT " + ledger + " FROM change_hub.change_view c WHERE c.id = '" + id + "'"); got != want {
		t.Errorf("the ledger shows %q, want %q", got, want)
	}
	if got := view(fmt.Sprintf("SELECT %s || '|' || (i.evidence::jsonb->0->>'shows') FROM casefile.investigation_view i JOIN change_hub.change_view c ON c.id = i.suspect_change_id WHERE i.incident_id = '%s' AND i.run_id = '%s'", ledger, one.ID, one.Runs[0].ID)); got != want+"|"+evidence {
		t.Errorf("the investigation view shows %q, want the sync and its citation", got)
	}
	if code := s.Stop(30 * time.Second); code != 0 {
		t.Errorf("the process ends with %d", code)
	}
}

func changeCommands(t *testing.T, p person) func(...string) string {
	t.Helper()
	d, err := testdist.Distribution()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	trusted.Write(t, home, d.Signed)
	files := commandFiles{path: strings.TrimPrefix(filepath.ToSlash(home), "/"), FS: os.DirFS(home)}
	url, token := p.Site()
	return func(args ...string) string {
		t.Helper()
		var out, said bytes.Buffer
		code := aiopsctl.Run(t.Context(), args, aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &said, Dir: home, Files: files,
			Environ: []string{"AIOPS_HOME=" + home, "PWD=" + home, "AIOPS_API_URL=" + url, "AIOPS_API_TOKEN=" + token}},
			aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Limits: d.Limits, Shipped: d.Shipped})
		if code != 0 {
			t.Fatalf("%q exits with %d: %s", args, code, strings.ReplaceAll(said.String(), token, "[redacted]"))
		}
		return out.String()
	}
}

// commandFiles gives the command's home its absolute name without opening other paths.
type commandFiles struct {
	path string
	fs.FS
}

func (f commandFiles) Open(name string) (fs.File, error) {
	if name == f.path {
		return f.FS.Open(".")
	}
	if rel, ok := strings.CutPrefix(name, f.path+"/"); ok && fs.ValidPath(rel) {
		return f.FS.Open(rel)
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}
