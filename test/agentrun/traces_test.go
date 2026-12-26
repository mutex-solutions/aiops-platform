// SPDX-License-Identifier: Apache-2.0

package agentrun

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	logscorpus "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0/conformance"
	logsfake "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0/fake"
	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
)

// between passes every call on to a live store and writes down what it answers, in the form of a corpus.
type between struct {
	mu sync.Mutex
	c  logscorpus.Corpus
}

func (b *between) serve(t *testing.T, store string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := http.Get(store + r.URL.RequestURI())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		b.mu.Lock()
		b.c.Exchanges = append(b.c.Exchanges, logsfake.Exchange{Call: logsquery.Call{Path: strings.TrimPrefix(r.URL.EscapedPath(), "/api/"), Params: r.URL.Query()}, Status: res.StatusCode, Body: string(body)})
		b.mu.Unlock()
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// checkout is the id of the trace of the case.
const checkout = "2f3e0cee77ae5dc9c17ade3689eb2e54"

// spans is a request that failed two services down, a minute before now, as an application sends it.
func spans(at time.Time) []byte {
	span := func(id, parent, name string, after, took time.Duration, code int) map[string]any {
		return map[string]any{"traceId": checkout, "spanId": id, "parentSpanId": parent, "name": name, "kind": 2,
			"startTimeUnixNano": fmt.Sprint(at.Add(after).UnixNano()), "endTimeUnixNano": fmt.Sprint(at.Add(after + took).UnixNano()), "status": map[string]any{"code": code}}
	}
	of := func(service string, spans ...any) map[string]any {
		return map[string]any{"resource": map[string]any{"attributes": []any{map[string]any{"key": "service.name", "value": map[string]any{"stringValue": service}}}},
			"scopeSpans": []any{map[string]any{"spans": spans}}}
	}
	b, _ := json.Marshal(map[string]any{"resourceSpans": []any{
		of("shop", span("00000000000000a1", "", "POST /checkout", 0, 900*time.Millisecond, 0)),
		of("payments", span("00000000000000b1", "00000000000000a1", "charge", 100*time.Millisecond, 700*time.Millisecond, 0), span("00000000000000b2", "00000000000000b1", "INSERT payment", 200*time.Millisecond, 500*time.Millisecond, 2)),
	}})
	return b
}

// TestTheTracesToolOnItsStore: a run reads the traces store that the default stack pins, with each of the
// four operations, and what the store answered is written down as the corpus that ADR-053 decision 32 asks
// for. No stand-in answers here, so without a live store the case skips.
func TestTheTracesToolOnItsStore(t *testing.T) {
	at := composed(t)
	if at == nil {
		t.Skipf("%s and %s are unset: the traces tool has no corpus, and needs its store", composeVar, storesVar)
	}
	began := time.Now().Add(-time.Minute).Truncate(time.Second)
	if err := send(at["traces-store/write"]+"/v1/traces", "application/json", spans(began)); err != nil {
		t.Fatal(err)
	}
	from, to := began.Add(-time.Minute).UTC().Format(time.RFC3339), began.Add(2*time.Minute).UTC().Format(time.RFC3339)
	if err := answered(fmt.Sprintf("%s/api/search?q=%%7B%%7D&start=%d&end=%d&limit=5", at["traces-store"], began.Add(-time.Minute).Unix(), began.Add(2*time.Minute).Unix()), func(b []byte) error {
		if !bytes.Contains(b, []byte(checkout)) {
			return fmt.Errorf("the trace is not there: %s", b)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Each reading with what has to be in its result.
	readings := [][]string{
		{`"operation":"search","query":"{ status = error }","limit":5`, checkout, "shop POST /checkout"}, // whether a span has its name there is the store's to say
		{`"operation":"trace","id":"` + checkout + `"`, "POST /checkout", "charge", "INSERT payment", "shop", "payments", "500ms"},
		{`"operation":"tags","limit":100`, "resource.service.name"},
		{`"operation":"values","tag":"resource.service.name","limit":10`, "shop", "payments"},
		{`"operation":"trace","id":"00000000000000000000000000000001"`},
	}
	model, tape := agentsite.NewModel(t), &between{}
	model.Answer(func(_ *http.Request, q *llmproviders.CompletionRequest) llmproviders.Message {
		if n := len(model.Asked()); n <= len(readings) {
			return agentsite.Call("tool-traces-query", fmt.Sprintf(`{%s,"from":%q,"to":%q}`, readings[n-1][0], from, to))
		}
		return llmproviders.Message{Text: "read"}
	})
	o := agentsite.Options{Refs: map[string]string{"traces-query-url": tape.serve(t, at["traces-store"])}}
	o.Model, o.Inserts = agentsite.Scripted(model)
	s := agentsite.New(t, o)
	p := s.Start("", "")
	p.Ready("model", "ask-api", "harness-native", "tool-traces-query")
	s.Bind("default", "ann", "operator")
	r := p.Ask("default", "ann", "What failed in the checkout?")
	got := r.Results()
	if r.Text() != "read" || len(got) != len(readings) {
		t.Fatalf("the run read %d results of %d: %s", len(got), len(readings), r.Body)
	}
	for i, want := range readings {
		if got[i].Status != "ok" {
			t.Errorf("{%s} is %s: %s", want[0], got[i].Status, got[i].Body)
		}
		for _, text := range want[1:] {
			if !strings.Contains(got[i].Body, text) {
				t.Errorf("{%s} lacks %q:\n%s", want[0], text, got[i].Body)
			}
		}
	}
	p.Stopped()
	tape.c.Source = []string{"Recorded on " + time.Now().UTC().Format(time.DateOnly) + " from the traces store of deploy/compose/ask-exit.yaml, which held the trace of test/agentrun/traces_test.go and nothing else.",
		"The trace is synthetic: it was written for this corpus and comes from no system."}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(tape.c); err != nil {
		t.Fatal(err)
	}
	t.Logf("the store was asked %d times", len(tape.c.Exchanges))
	if dir := os.Getenv("AIOPS_EXIT_LOGS"); dir != "" { // what a maintainer puts beside the tool
		if err := os.WriteFile(filepath.Join(dir, "traces-corpus.json"), b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
