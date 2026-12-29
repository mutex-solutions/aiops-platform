// SPDX-License-Identifier: Apache-2.0

package agentrun

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

var update = flag.Bool("update", false, "write the cassette of the question again, with the requests that the loop makes now")

func TestMain(m *testing.M) {
	code := m.Run()
	down()
	harness.Cleanup()
	if released.dir != "" {
		_ = os.RemoveAll(released.dir)
	}
	os.Exit(code)
}

// The question of the exit, whose two readings are calls of the two corpora, and what a person has to
// find in its answer.
const (
	question = "What was the load of web-1 at 10:42 UTC on 22 December 2025 (the metric node_load1), and what changed on it from 07:24 to 07:25 UTC on 23 December 2026 (the log streams with the label evidence=\"change\")?"
	answer   = "The load of web-1 was 2 at 10:42 [r1]. On 23 December 2026 at 07:24 openssl and curl were upgraded on it, and nginx.service was restarted [r2]."
	cassette = "testdata/question.cassette.jsonl"
)

// script is what the model of the cassette answers, written by hand.
func script() []llmproviders.Message {
	return []llmproviders.Message{
		{ToolCalls: []llmproviders.ToolCall{
			{ID: "call-1", Name: "tool-metrics-query", Arguments: `{"operation":"instant","query":"node_load1","at":"2025-12-22T10:42:00Z","limit":10}`},
			{ID: "call-2", Name: "tool-logs-query", Arguments: `{"operation":"lines","query":"{evidence=\"change\"}","from":"2026-12-23T07:24:00Z","to":"2026-12-23T07:25:00Z","limit":10}`},
		}},
		{Text: answer},
	}
}

// replays has m answer with the script, whatever it is asked.
func replays(m *agentsite.Model) {
	says := script()
	m.Answer(func(_ *http.Request, _ *llmproviders.CompletionRequest) llmproviders.Message {
		return says[(len(m.Asked())-1)%len(says)]
	})
}

// readings holds a run to the two results of the question, which are what the stores hold.
func readings(t *testing.T, r *agentsite.Run) {
	t.Helper()
	got := r.Results()
	if len(got) != 2 {
		t.Fatalf("the run read %d results, want two:\n%s", len(got), r.Body)
	}
	for i, want := range [][]string{
		{"tool-metrics-query", "r1", `node_load1{`, `host_name="web-1"`, "2025-12-22 10:42:00 2", `host_name="web-2"`, "2025-12-22 10:42:00 4"},
		{"tool-logs-query", "r2", "Restarted nginx.service", "upgrade openssl:amd64 3.0.15-1 3.0.17-1", "upgrade curl:amd64 8.14.1-1 8.14.1-2"},
	} {
		is := got[i]
		if is.Tool != want[0] || is.Result != want[1] || is.Status != "ok" || is.Reference == nil || is.Reference.Tool != want[0] {
			t.Errorf("the result %d is %+v, want %s of %s with its reference", i+1, is, want[1], want[0])
		}
		for _, text := range want[2:] {
			if !strings.Contains(is.Body, text) {
				t.Errorf("the result %s lacks %q:\n%s", want[1], text, is.Body)
			}
		}
	}
}

// answers holds a run to the answer of the script by the harness of name.
func answers(t *testing.T, r *agentsite.Run, name string) {
	t.Helper()
	if r.Code != http.StatusOK || r.Result.StoppedBy != harnesses.Done || r.Result.Harness != name || r.Result.Instead != "" || r.Text() != answer {
		t.Fatalf("the question is answered with %d %+v, %q; want the answer of the script by %s", r.Code, r.Result, r.Text(), name)
	}
	readings(t, r)
	var kinds []string
	for i, w := range r.Steps {
		if w.Seq != int64(i+1) || w.Attempt != 1 {
			t.Errorf("the step %d has the number %d of the attempt %d", i+1, w.Seq, w.Attempt)
		}
		kinds = append(kinds, kind(w))
	}
	if first, last := kinds[0], kinds[len(kinds)-1]; first != "modelCall" || last != "answer" {
		t.Errorf("the steps are %q, want a request of the model first and the answer last", kinds)
	}
}

func kind(w harnesses.Written) string {
	for name, is := range map[string]bool{"modelCall": w.ModelCall != nil, "toolCall": w.ToolCall != nil, "toolResult": w.ToolResult != nil, "message": w.Message != nil, "note": w.Note != nil, "answer": w.Answer != nil} {
		if is {
			return name
		}
	}
	return ""
}

// TestTheQuestionOnAReplayedModel: a person asks the question of the exit on POST /v1/ask of the built
// binary. harness-native asks the replay, which answers the requests of the cassette and no other, and
// reads the two stores through the real tools. What the run did is in the transcript, in the meter of the
// gateway and in the audit chain, and nobody else may see it.
func TestTheQuestionOnAReplayedModel(t *testing.T) {
	st := newStores(t)
	o := agentsite.Options{Refs: st.refs()}
	var model *agentsite.Model
	if *update {
		model = agentsite.NewModel(t)
		replays(model)
		o.Model, o.Inserts = agentsite.Scripted(model)
	} else {
		tape, err := filepath.Abs(cassette)
		if err != nil {
			t.Fatal(err)
		}
		o.Model = "provider: replay, model: scripted"
		o.Inserts = fmt.Sprintf("    - {id: model, plugin: aiops/llm-provider-replay, roles: [api, worker], config: {cassettes: [%q]}}\n", tape)
	}
	s := agentsite.New(t, o)
	p := s.Start("", "")
	p.Ready("model", "ask-api", "harness-native", "loop-budget", "loop-repeat-guard", "loop-tool-failures", "loop-compaction")
	s.Bind("default", "ann", "operator")
	s.Bind("default", "bob", "operator")
	s.Bind("default", "vic", "viewer")

	r := p.Ask("default", "ann", question)
	answers(t, r, "harness-native")
	if *update {
		asked, says := model.Asked(), script()
		if len(asked) != len(says) {
			t.Fatalf("the loop made %d requests, and the script has %d answers", len(asked), len(says))
		}
		if err := record(cassette, "Written by hand: the answers to the question of test/agentrun", asked, func(i int, _ *llmproviders.CompletionRequest) llmproviders.Message { return says[i] }); err != nil {
			t.Fatal(err)
		}
	}
	st.asked(t, 2)
	if got := s.Column("SELECT concat_ws(' ', kind, state, stopped_by, attempt) FROM agent_runs.run"); !slices.Equal(got, []string{"ask ended done 1"}) {
		t.Errorf("the database has the runs %q", got)
	}
	if got := s.Column("SELECT count(*)::text FROM llm_gateway.llm_usage"); !slices.Equal(got, []string{"2"}) {
		t.Errorf("the meter has %q requests, want 2", got)
	}
	if got := s.Column("SELECT object FROM audit_chain.audit_event WHERE action LIKE 'tool%' ORDER BY object"); !slices.Equal(got, []string{"tool-logs-query", "tool-metrics-query"}) {
		t.Errorf("the chain has the calls %q", got)
	}
	if again := p.Again("default", "ann", r.ID); again.Text() != answer || len(again.Steps) != len(r.Steps) {
		t.Errorf("the run again = %d %q with %d steps", again.Code, again.Text(), len(again.Steps))
	}
	if other := p.Again("default", "bob", r.ID); other.Code != http.StatusNotFound {
		t.Errorf("the run of another person = %d %s", other.Code, other.Body)
	}
	if viewer := p.Ask("default", "vic", question); viewer.Code != http.StatusForbidden {
		t.Errorf("a question of a viewer, who may not ask = %d %s", viewer.Code, viewer.Body)
	}
	p.Stopped()
}

// record writes the cassette file: the requests that a run made, each with the answer that says gives it.
// tool-kubernetes-read says in its result when it read, so no run makes a request with such a result again:
// that one is left out, and its answer is for the next request that no other one is.
func record(file, note string, asked []*llmproviders.CompletionRequest, says func(int, *llmproviders.CompletionRequest) llmproviders.Message) error {
	return writeCassette(file, note+"; no output of a model is in it. go test -update writes the requests.", asked, says, func(q *llmproviders.CompletionRequest) bool {
		return slices.ContainsFunc(q.Messages, func(m llmproviders.Message) bool {
			return m.Role == llmproviders.Tool && strings.Contains(m.Text, ", read at ")
		})
	})
}

func writeCassette(file, note string, asked []*llmproviders.CompletionRequest, says func(int, *llmproviders.CompletionRequest) llmproviders.Message, varies func(*llmproviders.CompletionRequest) bool) error {
	c := llmproviders.Cassette{Header: llmproviders.CassetteHeader{Cassette: 1, Kind: llmproviders.CassetteKind, Note: note}}
	for i, q := range asked {
		m, model, finish := says(i, q), q.Model, llmproviders.FinishStop
		if m.Role = llmproviders.Assistant; len(m.ToolCalls) > 0 {
			finish = llmproviders.FinishToolCalls
		}
		if varies(q) {
			q = nil
		}
		c.Interactions = append(c.Interactions, llmproviders.Interaction{Completion: &llmproviders.CompletionTake{Request: q,
			Response: &llmproviders.CompletionResponse{Model: model, Message: m, Finish: finish, Usage: &llmproviders.Usage{InputTokens: 10, OutputTokens: 5}}}})
	}
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	return errors.Join(c.Write(f), f.Close())
}

// TestTheQuestionOnTheRemoteHarness: the pillar selects example/harness-remote, a process of its own
// that has no network. It reaches the model and both stores by its callbacks alone, through the same rows.
func TestTheQuestionOnTheRemoteHarness(t *testing.T) {
	st, model := newStores(t), agentsite.NewModel(t)
	replays(model)
	o := agentsite.Options{Refs: st.refs(), Pillar: agentsite.Pillar("        harness: harness-remote\n"), Artifacts: []string{"example/harness-remote"},
		Rows: "- {id: \"harness-remote:harness-remote\", enabled: true}\n"}
	o.Model, o.Inserts = agentsite.Scripted(model)
	o.Install = func(home string) error {
		return harness.RemoteExample(t, home, "agents", filepath.Join(agentsite.Repo(), "examples", "harness-remote"),
			`{"harnesses": {"version": "0.1", "suite": 1}, "llm": {"version": "0.1"}, "tools": {"version": "0.1"}}`)
	}
	s := agentsite.New(t, o)
	p := s.Start("", "")
	p.Ready("model", "ask-api", "harness-remote:harness-remote")
	s.Bind("default", "ann", "operator")
	answers(t, p.Ask("default", "ann", question), "harness-remote")
	st.asked(t, 2)
	if asked := model.Asked(); len(asked) != 2 || !strings.Contains(asked[1].Messages[len(asked[1].Messages)-1].Text, "Restarted nginx.service") {
		b, _ := json.Marshal(asked)
		t.Errorf("the model was asked %s, want the second reading in the second request", b)
	}
	p.Stopped()
}
