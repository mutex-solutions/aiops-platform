// SPDX-License-Identifier: Apache-2.0

package agentrun

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
)

// The model of the case that a maintainer starts by hand (make s8a-exit-model): the base of its
// OpenAI-compatible API, its id there, its key where it has one, and the repository, the full revision and
// the licence tag of its weights, which the record of the run names (ADR-027 decision 12).
const (
	modelURL  = "AIOPS_ASK_MODEL_URL"
	modelName = "AIOPS_ASK_MODEL"
	modelKey  = "AIOPS_ASK_MODEL_KEY"
	modelFrom = "AIOPS_ASK_MODEL_FROM"
)

// weights is the form of modelFrom: "<repository>@<revision> <licence>".
var weights = regexp.MustCompile(`^[^@\s]+/[^@\s]+@[0-9a-f]{40} (Apache-2\.0|MIT)$`)

// TestTheQuestionOnALocalModel: a model that is served locally answers the question of the exit from the
// live stores. It writes its own queries, so the stores of the corpora cannot stand in. The case asks for
// the facts and for a citation of each store, and not for any words.
func TestTheQuestionOnALocalModel(t *testing.T) {
	url, name, from := os.Getenv(modelURL), os.Getenv(modelName), os.Getenv(modelFrom)
	if url == "" {
		t.Skipf("%s is unset: a maintainer runs this case by hand, and CI has no model", modelURL)
	}
	if name == "" || !weights.MatchString(from) {
		t.Fatalf("%s names the model at its server, and %s its weights as <repository>@<revision of 40 digits> <Apache-2.0 or MIT>", modelName, modelFrom)
	}
	st := newStores(t)
	if st.m != nil {
		t.Fatalf("the case needs live stores: set %s, or %s", composeVar, storesVar)
	}
	s := agentsite.New(t, agentsite.Options{Refs: st.refs(), Model: fmt.Sprintf("provider: openai-compatible, model: %q", name),
		Inserts: fmt.Sprintf("    - {id: model, plugin: aiops/llm-provider-openai-compatible, roles: [api, worker], config: {baseURL: %q}}\n", url)})
	p := s.Start("", "")
	p.Ready("model", "ask-api", "admin-api", "harness-native")
	s.Bind("default", "ann", "operator")
	if key := os.Getenv(modelKey); key != "" {
		s.Bind("default", "amy", "tenant-admin")
		if code, _ := s.People.At(p.Proc, "default", "amy").Ask("PUT /v1/admin/secrets/aiops%2Fllm-provider-openai-compatible/api-key", key); code >= 300 {
			t.Fatalf("the key of the model is not kept: %d", code)
		}
	}
	began := time.Now()
	r := p.Ask("default", "ann", question)
	took := time.Since(began)
	record, err := json.MarshalIndent(map[string]any{"model": name, "weights": from, "question": question, "took": took.String(), "result": r.Result, "steps": r.Steps}, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("AIOPS_EXIT_LOGS"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "model-run.json"), append(record, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("the run took %s:\n%s", took, record)
	text := r.Text()
	if r.Code != http.StatusOK || text == "" {
		t.Fatalf("the question has no answer: %d %+v", r.Code, r.Result)
	}
	cited := map[string]bool{}
	for _, is := range r.Results() {
		if is.Status == "ok" && regexp.MustCompile(`\b`+is.Result+`\b`).MatchString(text) {
			cited[is.Tool] = true
		}
	}
	for _, tool := range []string{"tool-metrics-query", "tool-logs-query"} {
		if !cited[tool] {
			t.Errorf("the answer cites no result of %s: %s", tool, text)
		}
	}
	if !regexp.MustCompile(`\b2(\.0+)?\b`).MatchString(regexp.MustCompile(`\br2\b|\b2[0-9]`).ReplaceAllString(text, "")) {
		t.Errorf("the answer does not say that the load was 2: %s", text)
	}
	for _, fact := range []string{"openssl", "curl", "nginx"} {
		if !strings.Contains(strings.ToLower(text), fact) {
			t.Errorf("the answer does not name %s: %s", fact, text)
		}
	}
}
