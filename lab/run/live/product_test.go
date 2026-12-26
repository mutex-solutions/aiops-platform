// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
	"github.com/mutex-solutions/aiops-platform/lab/eval/accept"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

func TestMain(m *testing.M) {
	if os.Getenv(standIn) != "" {
		os.Exit(standsIn(os.Args[1:], os.Stdout, os.Stderr))
	}
	code := m.Run()
	harness.Cleanup()
	os.Exit(code)
}

// fault is what the alert router of the test tells of a case while the file of the case is there.
type fault struct{ rule, kind, name string }

// router stands for the rules and the alert router: it looks at the estate, which is a directory, and
// posts what fires and what is over to the route of the product.
type router struct {
	t      testing.TB
	dir    string
	faults map[string][]fault // by the name of the file
	post   func(any)
	firing map[string]bool
}

func (r *router) look() {
	for file, all := range r.faults {
		_, err := os.Stat(filepath.Join(r.dir, file))
		if on := err == nil; on != r.firing[file] {
			r.firing[file] = on
			// One fault, one payload, as the alert router groups what fires together.
			status, ends := "firing", "0001-01-01T00:00:00Z"
			if !on {
				status, ends = "resolved", time.Now().UTC().Format(time.RFC3339Nano)
			}
			var alerts []any
			for _, f := range all {
				alerts = append(alerts, map[string]any{
					"status": status, "startsAt": time.Now().UTC().Add(-time.Minute).Format(time.RFC3339), "endsAt": ends, "fingerprint": f.rule + f.name, "annotations": map[string]string{"summary": f.name + " is not well"},
					"labels": map[string]string{"alertname": f.rule, "severity": "warning", "cluster": "shop-east", "namespace": "shop", "workload_kind": f.kind, "workload": f.name, "rule_id": f.rule, "rule_pack": "kubernetes-workload", "signal_type": "failing"}})
			}
			r.post(map[string]any{"version": "4", "status": status, "groupKey": file, "truncatedAlerts": 0, "alerts": alerts})
		}
	}
}

// shopCase writes a case whose fault is a file of the estate.
func shopCase(t testing.TB, lab, estate, id, target, tag, cause, rule string) {
	t.Helper()
	file := filepath.Join(estate, "fault-"+strings.Split(id, "-")[0])
	for name, text := range map[string]string{
		"eval/cases/" + id + "/case.yaml":    fmt.Sprintf("version: 1\nid: %s\ntarget: %s\ntags: [%s]\nneeds: [cluster]\npath: app\ninject: {run: inject.sh, timeout: 9s}\ntookHold: {run: took-hold.sh, timeout: 9s}\nheal: {run: heal.sh, timeout: 9s}\nhealed: {run: healed.sh, timeout: 9s}\n", id, target, tag),
		"eval/cases/" + id + "/inject.sh":    "touch " + file + "\n",
		"eval/cases/" + id + "/took-hold.sh": "test -e " + file + "\n",
		"eval/cases/" + id + "/heal.sh":      "rm -f " + file + "\n",
		"eval/cases/" + id + "/healed.sh":    "test ! -e " + file + "\n",
		"eval/truth/" + id + ".yaml":         fmt.Sprintf("version: 1\ncase: %s\nrootCause: %s\nrule: %s\nfirstAlert: {from: 0s, to: 1m}\n", id, cause, rule),
	} {
		put(t, filepath.Join(lab, name), text, 0o644)
	}
}

func put(t testing.TB, name, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

const pillar = `
        persona: You investigate incidents of one shop.
        operatingRules: Read before you answer, and cite the id of each result that you rely on.
        kinds:
          investigate: {firstMessage: context-pack, answer: rca-contract}
          ask: {}
`

// leaked is what a run reads once of the injector.
const leaked = "the unit aiops-lab-login has started"

// answers is the model of both arms: it reads the lines once, and then names the workload of the alert. Of
// the rest of the worker it says that nothing is known.
func answers(_ *http.Request, q *llmproviders.CompletionRequest) llmproviders.Message {
	var said strings.Builder
	read := false
	for _, m := range q.Messages {
		read = read || m.Role == llmproviders.Tool
		said.WriteString(m.Text)
	}
	if !read {
		return agentsite.Call("tool-logs-query", `{"operation":"lines","query":"{app=\"shop\"}","from":"2026-12-23T07:24:00Z","to":"2026-12-23T07:25:00Z","limit":10}`)
	}
	kind, name := "", ""
	for _, x := range [][2]string{{"Deployment", "checkout"}, {"StatefulSet", "shop-db"}, {"CronJob", "daily-report"}} {
		if strings.Contains(said.String(), x[1]+" is not well") {
			kind, name = x[0], x[1]
		}
	}
	cause := `{"kind":"unknown","names":[]}`
	if name != "" {
		cause = fmt.Sprintf(`{"kind":"workload","names":[{"label":"cluster","value":"shop-east"},{"label":"namespace","value":"shop"},{"label":"workload_kind","value":%q},{"label":"workload","value":%q}]}`, kind, name)
	}
	return llmproviders.Message{Text: `{"summary":"The shop is slow.","cause":"The lines say why [r1].","rootCause":` + cause + `,"evidence":[{"result":"r1","shows":"What it did."}],"suspectChangeId":"","actionsTaken":["read the lines"],"confidence":0.7,"followUps":[]}`}
}

// TestALiveReadingOnDSN: the runner makes a whole reading of two arms on the product itself, a process with
// its database, over an estate of files. The alerts come in on the route of the alert router, the
// investigations are those of the loop as it ships, and what the runner reads back of each is graded. One
// fault has two incidents, and one run reads a line of the injector and is made again. The product never
// hears the name of a case.
func TestALiveReadingOnDSN(t *testing.T) {
	stores := newStores(t)
	stores.write("the shop is open")
	stores.old = leaked // which voids the first run, by its transcript alone
	model := agentsite.NewModel(t)
	model.Answer(answers)
	as, insert := agentsite.Scripted(model)
	s := agentsite.New(t, agentsite.Options{Pillar: pillar, Model: as, Inserts: insert,
		Rows: "- {id: logs-query-http, config: {endpoint: \"${file:logs-query-url}\", auth: {secret: service-token}}}\n",
		Refs: map[string]string{"metrics-query-url": stores.URL + "/prometheus", "logs-query-url": stores.URL, "traces-query-url": stores.URL}})
	p := s.Start("", "")
	p.Ready("casefile", "correlate", "signal-core", "signal-ingest-alert-webhook", "context-pack", "rca-contract", "harness-native", "model")
	for name, role := range map[string]string{"amy": "tenant-admin", "vic": "viewer"} {
		s.Bind("default", name, role)
	}
	amy, vic := s.People.At(p.Proc, "default", "amy"), s.People.At(p.Proc, "default", "vic")
	if code, said := amy.Ask("PUT /v1/admin/secrets/aiops%2Flogs-query-http/service-token", storesToken); code != http.StatusNoContent {
		t.Fatalf("the token of the logs: %d %s", code, said)
	}
	code, said := amy.Ask("POST /v1/admin/signals/tokens", `{"name":"router"}`)
	var made struct{ Token string }
	if err := json.Unmarshal([]byte(said), &made); err != nil || code != http.StatusCreated {
		t.Fatalf("the token of the router: %d %s, %v", code, said, err)
	}
	site, token := vic.Site()

	dir := t.TempDir()
	lab, estate := filepath.Join(dir, "lab"), filepath.Join(dir, "estate")
	if err := os.Mkdir(estate, 0o755); err != nil {
		t.Fatal(err)
	}
	shopCase(t, lab, estate, "front-is-away", "workload", "leg-a", "workload:shop-east/shop/Deployment/checkout", "workload-down")
	shopCase(t, lab, estate, "volume-is-full", "workload", "", "workload:shop-east/shop/StatefulSet/shop-db", "workload-down")
	shopCase(t, lab, estate, "worker-has-rest", "none", "", "none", "workload-crash-loop")
	r := &router{t: t, dir: estate, firing: map[string]bool{}, faults: map[string][]fault{
		"fault-front":  {{"workload-down", "Deployment", "checkout"}},
		"fault-volume": {{"workload-job-failed", "CronJob", "daily-report"}, {"workload-down", "StatefulSet", "shop-db"}},
		"fault-worker": {{"workload-crash-loop", "Deployment", "worker"}},
	}, post: func(payload any) {
		b, _ := json.Marshal(payload)
		q, _ := http.NewRequest(http.MethodPost, site+"/v1/ingest/signal-ingest-alert-webhook", bytes.NewReader(b))
		q.Header.Set("Authorization", "Bearer "+made.Token)
		res, err := http.DefaultClient.Do(q)
		if err != nil || res.StatusCode != http.StatusOK {
			t.Errorf("an alert is not taken: %v %v", res, err)
			return
		}
		res.Body.Close()
	}}
	stop, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				r.look()
			}
		}
	}()
	defer func() { close(stop); <-ended }()

	set := newSettings(t, dir, stores)
	set["api"] = map[string]any{"url": site, "token": put1(t, dir, "viewer", token)}
	set["database"] = put1(t, dir, "database", s.DB.DSN)
	set["waits"].(map[string]string)["settle"] = "1s" // the two incidents of one payload open in jobs of their own
	file := set.write(t, dir)
	var out, log buffer
	if err := run(t.Context(), lab, []string{"run", file, "r1"}, &out, &log); err != nil {
		t.Fatalf("live: %v\n%s\n%s", err, &log, p.Output())
	}
	records, err := eval.Read[eval.Record](strings.NewReader(out.String()))
	if err != nil {
		t.Fatal(err)
	}
	cases, err := eval.Load(os.DirFS(lab))
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 19 {
		t.Fatalf("%d records, want 18 and a void one:\n%s", len(records), &log)
	}
	if v := records[0].Void; !strings.HasPrefix(v, "leak: step 3 of the transcript holds") {
		t.Errorf("the run that read the injector is void by %q", v)
	}
	if row, err := cases.Row(records[0]); err != nil || row.Outcome != eval.Void {
		t.Errorf("its row is %+v, %v", row, err)
	}
	records = records[1:]
	var rows []eval.Result
	for _, rec := range records {
		row, err := cases.Row(rec)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
		if row.Outcome != eval.Right || row.StoppedBy != "done" || row.Usage.Steps != 2 || row.Usage.ToolCalls != 1 || row.Harness.ID != "aiops/harness-native" || row.FirstAlert == nil || row.NoEgress != (rec.Arm == "open") {
			t.Errorf("%s, run %d, arm %s: %+v", rec.Case, rec.Run.Run, rec.Arm, row)
		}
		if want := map[string]int{"volume-is-full": 1}[rec.Case]; len(rec.More) != want || len(row.Others) != want {
			t.Errorf("%s has %d more incidents and the row %q", rec.Case, len(rec.More), row.Others)
		}
		if rec.Elapsed <= 0 {
			t.Errorf("the case-run took %v s", rec.Elapsed)
		}
		if !slices.Equal(rec.Signals, []string{"metrics", "logs", "traces", "platform"}) {
			t.Errorf("the signals are %q", rec.Signals)
		}
		var kinds []string
		for _, p := range rec.Transcript {
			kinds = append(kinds, p.Kind)
			if p.Kind == "tool-result" && (p.Read != "ok" || p.Signal != "logs" || !strings.Contains(p.Text, "the shop is open")) {
				t.Errorf("the read is %+v", p)
			}
		}
		if !slices.Equal(kinds, []string{"first-message", "model", "tool-result", "model"}) {
			t.Errorf("the transcript is %q", kinds)
		}
	}
	if text, err := eval.Table(cases, rows); err != nil || !strings.Contains(text, "| default | 9 of 9 (100 %) |") {
		t.Errorf("the table: %v\n%s", err, text)
	}
	if text, err := accept.LegE(cases, rows); err == nil || !strings.Contains(text, "- met: a baseline of two arms") || !strings.Contains(text, "(3)") {
		t.Errorf("leg E: %v\n%s", err, text)
	}
	// What the product was given holds no name of the lab but the one that the test put there.
	m := eval.Forbidden(cases.Cases, "")
	for _, q := range model.Asked() {
		b, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		if hit := m.Find(strings.ReplaceAll(string(b), leaked, "")); hit != "" {
			t.Fatalf("a model was told %s", hit)
		}
	}
	if code := p.Stop(30 * time.Second); code != 0 {
		t.Errorf("the process ends with %d", code)
	}
}

// buffer is written by the runner and its programs.
type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) { b.mu.Lock(); defer b.mu.Unlock(); return b.b.Write(p) }
func (b *buffer) String() string              { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }
