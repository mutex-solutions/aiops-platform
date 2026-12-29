// SPDX-License-Identifier: Apache-2.0

package harnessnative_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	harnessnative "github.com/mutex-solutions/aiops-platform/plugins/harness-native"
	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	loopsuite "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0/conformance"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmfake "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0/fake"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const (
	summary = `{"type":"object","additionalProperties":false,"required":["summary"],"properties":{"summary":{"type":"string"}}}`
	params  = `{"type":"object","additionalProperties":false,"required":["q"],"properties":{"q":{"type":"string"},"limit":{"type":"integer","maximum":10}}}`
	words   = `{"notices": {"answer-now": "WORDS({why})({unavailable})"}}`
)

func reads(body string) func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) {
	return func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) {
		return &tools.InvokeResult{Body: body}, nil
	}
}

func (s *site) caps(b tenants.RunBudget) {
	s.Tenants.Put(tenants.Record{ID: "acme", Status: tenants.StatusActive}, tenants.Limits{Version: 2, RunBudgets: map[string]tenants.RunBudget{"": b}})
}

func kinds(steps []*harnesses.Step) (out []string) {
	for _, x := range steps {
		switch {
		case x.ModelCall != nil:
			out = append(out, "model")
		case x.ToolCall != nil:
			out = append(out, "call "+x.ToolCall.Name)
		case x.ToolResult != nil:
			out = append(out, "result "+string(x.ToolResult.Status))
		case x.Message != nil:
			out = append(out, "message "+x.Message.Text)
		case x.Note != nil:
			out = append(out, string(x.Note.Kind)+" "+x.Note.By+" "+x.Note.Text)
		case x.Answer != nil:
			out = append(out, "answer "+string(x.Answer.StoppedBy))
		}
	}
	return out
}

// Whatever a model reads is a text of its request, of a tool, of itself or of the pillar. What the loop
// adds is the refusal of a call, which names a field and a rule.
func TestTheLoopHoldsNoProse(t *testing.T) {
	s := newSite(t)
	s.schema(summary)
	s.tool("look", params, reads("BODY"))
	s.pillar(words)
	s.script(func(_ context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		switch turn {
		case 0:
			m := calls(`look {"q":"up"}`, `look {"limit":11}`, `another {}`, `look nothing`)
			m.Text = "INTERIM"
			return m, nil
		case 1:
			return said("PROSE"), nil
		}
		return said(`{"summary":"S"}`), nil
	})
	s.ran(incident())
	known := []string{rules + "\n\n" + persona, loopsuite.AnswerKeys, "Subject: incident:1", "[r1]\nBODY", "INTERIM", "PROSE", "WORDS()()", `{"summary":"S"}`,
		"the arguments do not fit the tool look: q is required and missing; limit is above the maximum of 10", "name: is none of the tools look",
		"the arguments do not fit the tool look: they are not one JSON object"}
	slices.SortFunc(known, func(a, b string) int { return len(b) - len(a) })
	last := ""
	for i, q := range s.requests() {
		for _, m := range q.Messages {
			rest := m.Text
			for _, k := range known {
				rest = strings.ReplaceAll(rest, k, "")
			}
			if strings.TrimSpace(rest) != "" {
				t.Errorf("the request %d has the text %q, which nobody gave the loop: %q", i+1, rest, m.Text)
			}
		}
		for _, o := range q.Tools {
			if o.Description != "DESCRIBED look" || string(o.Params) != params {
				t.Errorf("the request %d describes the tool as %+v", i+1, o)
			}
		}
		last = fmt.Sprintf("%+v", q.Messages)
	}
	for _, k := range known[1:] { // the last answer is the model's
		if !strings.Contains(last, k) && k != `{"summary":"S"}` {
			t.Errorf("the last request lacks %q: %s", k, last)
		}
	}
}

// A run ends in one of three ways (ADR-052 decision 5), and the schema goes with the last request alone
// (decision 4).
func TestTheEndsOfARun(t *testing.T) {
	const good = `{"summary":"the disk"}`
	for name, c := range map[string]struct {
		answers  []string // "" calls the tool
		requests int
		by       harnesses.StoppedBy
		text     string
		json     bool
	}{
		"an answer that fits":             {[]string{"", " " + good + "\n"}, 2, harnesses.Done, " " + good + "\n", true},
		"a text":                          {[]string{"", "It was the disk.", good}, 3, harnesses.Done, good, true},
		"an object that does not fit":     {[]string{`{"cause":"the disk"}`, good}, 2, harnesses.Done, good, true},
		"a fenced object":                 {[]string{"```json\n" + good + "\n```", good}, 2, harnesses.Done, good, true},
		"nothing":                         {[]string{"\n", good}, 2, harnesses.Done, good, true},
		"the ceiling":                     {[]string{"", "", "", good}, 4, harnesses.Steps, good, true},
		"a last answer that does not fit": {[]string{"text", "text again"}, 2, harnesses.Done, "text again", false},
		"a last answer that is an object": {[]string{"text", `{"cause":"x"}`}, 2, harnesses.Done, `{"cause":"x"}`, true},
		"a call in a last answer":         {[]string{"", "", "", "+"}, 4, harnesses.Steps, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.schema(summary)
			s.tool("look", params, reads("BODY"))
			s.pillar(words)
			s.caps(tenants.RunBudget{Steps: 4, Deadline: 10 * time.Second})
			s.script(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
				if a := c.answers[turn]; a != "" && a != "+" {
					return said(a), nil
				}
				return calls(fmt.Sprintf(`look {"q":"%d"}`, turn)), nil
			})
			r, steps := s.ran(incident())
			got := s.requests()
			if r.StoppedBy != c.by || r.Answer.Text != c.text || (r.Answer.JSON != nil) != c.json || len(got) != c.requests {
				t.Fatalf("the run ends as %+v with %+v after %d requests, want %q by %s after %d", r, r.Answer, len(got), c.text, c.by, c.requests)
			}
			for i, q := range got {
				last := i == len(got)-1 && (len(got) > 2 || name != "an answer that fits")
				if (string(q.Answer) == summary) != last || (len(q.Tools) == 0) != last || strings.Contains(fmt.Sprint(q.Messages), "WORDS(") != last {
					t.Errorf("the request %d of %d has %d tools, the schema %s and the messages %+v", i+1, len(got), len(q.Tools), q.Answer, q.Messages)
				}
				if last && q.MaxTokens != llmfake.OutputTokens {
					t.Errorf("the last answer may have %d tokens, want those of the model", q.MaxTokens)
				}
			}
			// What the model said is on the timeline, also when it is not the answer.
			if name == "a text" && !slices.Equal(kinds(steps), []string{"model", "call look", "result ok", "model", "message It was the disk.", "answer-now harness-native WORDS()()", "model", "answer done"}) {
				t.Errorf("the steps are %q", kinds(steps))
			}
			if name == "the ceiling" && !strings.Contains(strings.Join(kinds(steps), "\n"), "answer-now harness-native WORDS(steps)()") {
				t.Errorf("the steps are %q", kinds(steps))
			}
		})
	}
}

// A run of the kind ask has no schema: the text is the answer, and nothing more is asked.
func TestAnAnswerInText(t *testing.T) {
	s := newSite(t)
	s.tool("look", params, reads("BODY"))
	s.script(func(context.Context, int, *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		return said("because"), nil
	})
	r, steps := s.ran(question("why?"))
	if r.Answer.Text != "because" || r.Answer.JSON != nil || !slices.Equal(kinds(steps), []string{"model", "answer done"}) {
		t.Errorf("the run ends with %+v after %q", r.Answer, kinds(steps))
	}
	if q := s.requests()[0]; q.Answer != nil || len(q.Tools) != 1 {
		t.Errorf("the request is %+v", q)
	}
	// With no tool to offer the first request is the last one, and nobody hurries the model.
	if err := errors.Join(s.tools["look"].Dispose(t.Context()), s.tools["look"].Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	s.schema(summary)
	s.script(func(context.Context, int, *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		return said("no object"), nil
	})
	_, steps = s.ran(incident())
	if q := s.requests(); len(q) != 1 || string(q[0].Answer) != summary || !slices.Equal(kinds(steps), []string{"model", "answer done"}) {
		t.Errorf("a run with no tool makes %d requests and the steps %q, want one with the schema", len(q), kinds(steps))
	}
}

// An answer that the server cut is none: the model is asked for the last one, and a last one that is cut
// says so.
func TestAnAnswerThatWasCut(t *testing.T) {
	const length, filtered = llmproviders.FinishLength, llmproviders.FinishFiltered
	for name, c := range map[string]struct {
		cut  map[int]llmproviders.Finish
		by   harnesses.StoppedBy
		text string
	}{
		"none":                        {nil, harnesses.Done, "text 0"},
		"the first at its bound":      {map[int]llmproviders.Finish{0: length}, harnesses.Done, "text 1"},
		"the first by a filter":       {map[int]llmproviders.Finish{0: filtered}, harnesses.Done, "text 1"},
		"both at their bound":         {map[int]llmproviders.Finish{0: length, 1: length}, harnesses.OutputTokens, "text 1"},
		"the last one alone filtered": {map[int]llmproviders.Finish{0: length, 1: filtered}, harnesses.Filtered, "text 1"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.tool("look", params, reads("BODY"))
			s.script(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
				return said(fmt.Sprint("text ", turn)), nil
			})
			s.cut = c.cut
			if r, steps := s.ran(question("why?")); r.StoppedBy != c.by || r.Answer.Text != c.text || r.StoppedBy.Partial() != (c.by != harnesses.Done) {
				t.Errorf("the run ends as %s with %+v after %q, want %q by %s", r.StoppedBy, r.Answer, kinds(steps), c.text, c.by)
			}
		})
	}
}

// The model reads how long its last answer may be, and the request asks for no fewer tokens than that: with the bound of the model,
// and with results that fill the context, which are shortened first.
func TestTheLastRequestSaysHowLongTheAnswerMayBe(t *testing.T) {
	for _, bytes := range []int{10, 2700} {
		s := newSite(t)
		s.pillar(`{"notices": {"answer-now": "AT MOST {tokens} TOKENS"}}`)
		s.caps(tenants.RunBudget{Steps: 2, Deadline: 10 * time.Second})
		s.tool("look", `{"type":"object"}`, reads(strings.Repeat("a", bytes)))
		s.script(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			if turn == 0 {
				return calls(`look {}`), nil
			}
			return said("because"), nil
		})
		_, steps := s.ran(question("why?"))
		all := s.requests()
		last := all[len(all)-1]
		if want := fmt.Sprintf("AT MOST %d TOKENS", llmfake.OutputTokens); len(all) != 2 || last.MaxTokens != llmfake.OutputTokens || !strings.Contains(last.Messages[len(last.Messages)-1].Text, want) {
			t.Errorf("behind %d bytes the last request of %d asks for %d tokens and says %+v after %q, want %q", bytes, len(all), last.MaxTokens, last.Messages, kinds(steps), want)
		}
	}
}

// Results of one step that are together more than the model takes at once do not end the run with no
// answer: for the last request the loop shortens them itself, the oldest first and as few as it can, and
// one that a row pinned after the others.
func TestResultsPastTheContextOfTheModel(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		s := newSite(t)
		s.pillar(words)
		s.tool("look", params, reads("the first line\n"+strings.Repeat("a", 1200))) // the model of the fakes takes some three thousand bytes
		if pinned {
			kerneltest.Mount(s.root, listener("pins", func(c *kernel.Context) {
				agentloop.OnPreStep(c, agentloop.StageBudget, func(_ context.Context, p *agentloop.Plan) error {
					for _, c := range p.Calls() {
						c.Pinned = c.Result == "r1"
					}
					return nil
				})
			}, agentloop.PreStep.Use(agentloop.StageBudget)))
		}
		s.script(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			if turn == 0 {
				return calls(`look {"q":"1"}`, `look {"q":"2"}`, `look {"q":"3"}`), nil
			}
			return said("because"), nil
		})
		r, steps := s.ran(question("why?"))
		short := map[bool]string{false: "[r1]", true: "[r2]"}[pinned]
		if r.StoppedBy != harnesses.ContextTokens || !r.StoppedBy.Partial() || r.Answer.Text != "because" || len(s.requests()) != 2 {
			t.Fatalf("the run ends as %+v after %q", r, kinds(steps))
		}
		var noted []string
		for _, x := range steps {
			if x.Note != nil && x.Note.Kind == harnesses.Compacted {
				noted = append(noted, x.Note.By+" "+x.Note.Text[:4])
			}
		}
		if !slices.Equal(noted, []string{harnessnative.Name + " " + short}) {
			t.Errorf("with a pin %v the notes of what was shortened are %q, want %s alone", pinned, noted, short)
		}
		for _, m := range s.requests()[1].Messages {
			if m.Role == llmproviders.Tool && (len(m.Text) < 1200) != strings.HasPrefix(m.Text, short) || m.Role == llmproviders.Tool && !strings.Contains(m.Text, "the first line") {
				t.Errorf("the last request has the result %.60q of %d bytes", m.Text, len(m.Text))
			}
		}
	}
}

// The answer names itself incomplete also where the model had ended by itself, with a text that is not of
// the schema, and the last request alone had no room for the results.
func TestResultsPastTheContextOfTheLastRequest(t *testing.T) {
	s := newSite(t)
	s.schema(`{"type":"object","description":"` + strings.Repeat("d", 300) + `","additionalProperties":false,"required":["summary"],"properties":{"summary":{"type":"string"}}}`)
	s.tool("look", params, reads("the first line\n"+strings.Repeat("a", 1280))) // the schema is what makes it too much
	s.script(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		switch turn {
		case 0:
			return calls(`look {"q":"1"}`, `look {"q":"2"}`), nil
		case 1:
			return said("no object"), nil
		}
		return said(`{"summary":"S"}`), nil
	})
	r, steps := s.ran(incident())
	cut := slices.ContainsFunc(steps, func(x *harnesses.Step) bool { return x.Note != nil && x.Note.Kind == harnesses.Compacted })
	if len(s.requests()) != 3 || !cut { // else the numbers above are not those of the model of the fakes any more
		t.Fatalf("%d requests with a shortened result %v: no test of what is shortened for the last request", len(s.requests()), cut)
	}
	if r.StoppedBy != harnesses.ContextTokens || !r.StoppedBy.Partial() || r.Answer.Text != `{"summary":"S"}` {
		t.Errorf("the run ends as %s with %+v after %q, want an answer that says that it is incomplete", r.StoppedBy, r.Answer, kinds(steps))
	}
}

// A call that does not fit never reaches the tools and is no ToolCall step. The model reads why, and
// the call counts against the cap on calls (ADR-052 decisions 2 and 11).
func TestAFaultyCall(t *testing.T) {
	s := newSite(t)
	var made atomic.Int64
	s.tool("look", params, func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) {
		made.Add(1)
		return &tools.InvokeResult{Body: "BODY"}, nil
	})
	s.pillar(words)
	s.caps(tenants.RunBudget{Steps: 6, ToolCalls: 5, Deadline: 10 * time.Second})
	s.script(func(_ context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		switch {
		case len(r.Tools) == 0:
			return said("because"), nil
		case turn == 0:
			m := calls(`look {"limit":3}`, `look [1]`, `look {"q":"up"`, `a.b/ü {"q":"up"}`)
			m.ToolCalls[1].ID, m.ToolCalls[2].ID = m.ToolCalls[0].ID, "not an id"
			return m, nil
		}
		return calls(`look {"q":"up"}`), nil
	})
	r, steps := s.ran(question("why?"))
	want := []string{"model", "notice harness-native the arguments do not fit the tool look: q is required and missing", "notice harness-native the arguments do not fit the tool look: they are not one JSON object",
		"notice harness-native the arguments do not fit the tool look: they are not one JSON object", "notice harness-native name: is none of the tools look",
		"model", "call look", "result ok", "answer-now harness-native WORDS(tool-calls)()", "model", "answer tool-calls"}
	if got := kinds(steps); !slices.Equal(got, want) || made.Load() != 1 || r.StoppedBy != harnesses.ToolCalls {
		t.Fatalf("the steps are %q with %d calls of the tool, want %q", got, made.Load(), want)
	}
	m := s.requests()[1].Messages
	asked, answered := m[len(m)-5], m[len(m)-4:]
	ids := map[string]bool{}
	for i, c := range asked.ToolCalls {
		if ids[c.ID] = true; answered[i].ToolCallID != c.ID || answered[i].Role != llmproviders.Tool || answered[i].Text == "" {
			t.Errorf("the call %+v is answered by %+v", c, answered[i])
		}
	}
	if got := []string{asked.ToolCalls[0].Arguments, asked.ToolCalls[1].Arguments, asked.ToolCalls[2].Arguments, asked.ToolCalls[3].Name}; len(ids) != 4 || !slices.Equal(got, []string{`{"limit":3}`, `{}`, `{}`, "a_b__"}) {
		t.Errorf("the model reads its calls as %+v, want four ids, objects as arguments and a name of a tool", asked.ToolCalls)
	}
}

func TestAFaultyCallTakesItsPlaceInTheAnswer(t *testing.T) {
	s := newSite(t)
	s.caps(tenants.RunBudget{ToolCalls: 3})
	s.tool("look", params, reads("BODY"))
	s.script(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		switch turn {
		case 0:
			return calls(`look {"q":"first"}`), nil
		case 1:
			return calls(`look []`, `look {"q":"last"}`, `look {"q":"past"}`), nil
		}
		return said("because"), nil
	})
	r, steps := s.ran(question("why?"))
	if got := s.Tools.Calls(); len(got) != 2 || string(got[1].Request.Args) != `{"q":"last"}` || r.StoppedBy != harnesses.ToolCalls {
		t.Fatalf("the reads are %+v after %q, want first and last alone", got, kinds(steps))
	}
	var replies []string
	for _, m := range s.requests()[2].Messages {
		if m.Role == llmproviders.Tool {
			replies = append(replies, m.Text)
		}
	}
	if len(replies) != 4 || !strings.Contains(replies[1], "JSON object") || replies[2] != "[r2]\nBODY" || !strings.Contains(replies[3], "limit") {
		t.Errorf("the last request has %q, want a refusal on either side of the last read", replies)
	}
}

// Up to four calls of an answer run at the same time and none is dropped (ADR-052 decision 6). Their
// results stand in the order of the calls, whichever ends first.
func TestFourCallsAtOnce(t *testing.T) {
	s := newSite(t)
	var now, most atomic.Int64
	four := make(chan struct{})
	reached := sync.OnceFunc(func() { close(four) }) // four run again once one has ended and the fifth begins
	s.tool("look", params, func(ctx context.Context, r *tools.InvokeRequest) (*tools.InvokeResult, error) {
		n := now.Add(1)
		defer now.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		if n == 4 {
			reached()
		}
		select {
		case <-four:
		case <-ctx.Done():
		}
		if strings.Contains(string(r.Args), "0") {
			time.Sleep(50 * time.Millisecond)
		}
		return &tools.InvokeResult{Body: string(r.Args)}, nil
	})
	s.script(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		if turn == 0 {
			return calls(`look {"q":"0"}`, `look {"q":"1"}`, `look {"q":"2"}`, `look {"q":"3"}`, `look {"q":"4"}`, `look {"q":"5"}`), nil
		}
		return said("because"), nil
	})
	_, steps := s.ran(question("why?"))
	if most.Load() != 4 {
		t.Errorf("%d calls ran at the same time, want 4", most.Load())
	}
	var results, announced []string
	for _, x := range steps {
		if x.ToolResult != nil {
			results = append(results, x.ToolResult.Body)
		}
		if x.ToolCall != nil {
			announced = append(announced, x.ToolCall.Result)
		}
	}
	var want, ids []string
	for i := range 6 {
		ids = append(ids, fmt.Sprint("r", i+1))
		want = append(want, fmt.Sprintf("[r%d]\n{\"q\":\"%d\"}", i+1, i))
	}
	if !slices.Equal(results, want) || !slices.Equal(announced, ids) {
		t.Errorf("the results are %q of the calls %q, want %q", results, announced, want)
	}
}

// What stands before the steps has the same bytes in each request, whatever the model does.
func TestThePrefixStays(t *testing.T) {
	s := newSite(t)
	for _, name := range []string{"zeta", "alpha"} {
		s.tool(name, params, reads("BODY of "+name))
	}
	s.script(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		if turn < 3 {
			return calls(`zeta {"q":"`+fmt.Sprint(turn)+`"}`, `alpha {}`), nil // both ids come again and again
		}
		return said("because"), nil
	})
	s.ran(question("why?"))
	all := s.requests()
	if first := all[0]; len(all) != 4 || len(first.Messages) != 2 || first.Messages[0].Text != rules+"\n\n"+persona || first.Tools[0].Name != "alpha" || first.Messages[1].Text != loopsuite.AnswerKeys+"\n\nwhy?" {
		t.Fatalf("the first of %d requests is %+v", len(all), all[0])
	}
	for i := 1; i < len(all); i++ {
		if n := len(all[i-1].Messages); !reflect.DeepEqual(all[i].Messages[:n], all[i-1].Messages) || !reflect.DeepEqual(all[i].Tools, all[0].Tools) {
			t.Errorf("the request %d does not begin with the one before it: %+v", i+1, all[i])
		}
	}
	ids := map[string]bool{}
	for _, m := range all[3].Messages {
		for _, c := range m.ToolCalls {
			ids[c.ID] = true
		}
	}
	if len(ids) != 6 {
		t.Errorf("six calls have the ids %v", ids)
	}
}

// At the wrap-up a call that is in flight is given up, and so is a request. The model still answers.
func TestTheWrapUp(t *testing.T) {
	for _, slow := range []string{"tool", "model"} {
		t.Run(slow, func(t *testing.T) {
			s := newSite(t)
			s.pillar(words)
			s.caps(tenants.RunBudget{Deadline: 1600 * time.Millisecond, WrapUp: 800 * time.Millisecond})
			s.tool("look", params, func(ctx context.Context, _ *tools.InvokeRequest) (*tools.InvokeResult, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			})
			s.script(func(ctx context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
				if len(r.Tools) == 0 {
					return said("as far as it is known"), nil
				}
				if slow == "model" {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return calls(`look {"q":"up"}`), nil
			})
			r, steps := s.ran(question("why?"))
			want := []string{"model", "answer-now harness-native WORDS(deadline)()", "model", "answer deadline"}
			if slow == "tool" {
				want = slices.Insert(want, 1, "call look", "result timeout")
			}
			if got := kinds(steps); !slices.Equal(got, want) || r.Answer.Text != "as far as it is known" {
				t.Errorf("the run ends as %+v with the steps %q, want %q", r, got, want)
			}
			if slow == "tool" {
				if m := s.requests()[1].Messages; m[len(m)-2].Role != llmproviders.Tool || m[len(m)-2].Text == "" {
					t.Errorf("the call that was given up is answered by %+v", m[len(m)-2])
				}
			}
		})
	}
}

// takes is a model that works for d.
func takes(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// A model that is slower than the wrap-up has in mind still answers: the time of the last request follows
// that of the ones before it, and leaves half of the run to read. The caps are the initial ones of a question.
func TestTheLastRequestOfASlowModel(t *testing.T) {
	for name, c := range map[string]struct {
		each, last time.Duration
		reads      int
		by         harnesses.StoppedBy
	}{
		"as the budget has it": {20 * time.Second, 50 * time.Second, 11, harnesses.Steps},
		"slower":               {31 * time.Second, 70 * time.Second, 6, harnesses.Deadline},
		"slower still":         {70 * time.Second, 100 * time.Second, 2, harnesses.Deadline},
		"over half of the run": {160 * time.Second, 120 * time.Second, 1, harnesses.Deadline},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newSite(t)
				s.caps(tenants.RunBudget{})
				s.tool("look", params, reads("BODY"))
				s.script(func(ctx context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
					if len(r.Tools) == 0 {
						return said("because"), takes(ctx, c.last)
					}
					return calls(fmt.Sprintf(`look {"q":"%d"}`, turn)), takes(ctx, c.each)
				})
				r, steps := s.ran(question("why?"))
				n := 0
				for _, k := range kinds(steps) {
					if k == "result ok" {
						n++
					}
				}
				if r.Answer.Text != "because" || r.StoppedBy != c.by || n != c.reads {
					t.Errorf("the run ends as %+v after %d reads, want the answer after %d, by %s", r, n, c.reads, c.by)
				}
			})
		})
	}
}

// A run whose last request does not end either has no answer. It says what it read, and the question that
// follows it goes on from that.
func TestAQuestionBehindARunWithNoAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSite(t)
		s.caps(tenants.RunBudget{})
		s.tool("look", params, reads("BODY"))
		s.script(func(ctx context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			if turn == 0 {
				return calls(`look {"q":"up"}`), nil
			}
			<-ctx.Done()
			return nil, ctx.Err()
		})
		before, _, err := s.dispatch(acme(t), question("EARLIER"))
		if err != nil || before.Answer != nil || before.StoppedBy != harnesses.Deadline || !strings.Contains(before.Digest, "[r1] look: ok") {
			t.Fatalf("the run = %+v, %v; want none but a digest at the deadline", before, err)
		}
		s.script(func(context.Context, int, *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			return said("because"), nil
		})
		q := question("and now?")
		q.Follows = before.Run
		s.ran(q)
		m := s.requests()[0].Messages
		if len(m) != 4 || !strings.Contains(m[1].Text, "EARLIER") || m[2].Role != llmproviders.Assistant || !strings.Contains(m[2].Text, "look: ok\nBODY") || !strings.Contains(m[3].Text, "and now?") {
			t.Errorf("the next question goes out as %+v, want it behind what the run before it read", m)
		}
	})
}

// A cap or a budget by which the view of the models refuses a request with tools leaves the last one.
func TestARefusedRequest(t *testing.T) {
	s := newSite(t)
	s.pillar(words)
	s.tool("look", params, reads(strings.Repeat("a", 2500))) // the model of the fakes takes a thousand tokens, those of its answer among them
	s.script(func(_ context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		if turn == 0 {
			return calls(`look {"q":"up"}`), nil
		}
		return said("because"), nil
	})
	s.caps(tenants.RunBudget{InputTokens: 900, Deadline: 10 * time.Second})
	r, steps, err := s.ask(acme(t), "why?")
	if err != nil || r.StoppedBy != harnesses.InputTokens {
		t.Fatalf("the run ends as %+v, %v after %q; want it at the cap on input", r, err, kinds(steps))
	}
	want := []string{"model", "call look", "result ok", "answer-now harness-native WORDS(input-tokens)()", "model", "answer input-tokens"}
	if got := kinds(steps); !slices.Equal(got, want) || len(s.requests()) != 2 {
		t.Errorf("%d requests reach the model and the steps are %q, want 2 and %q", len(s.requests()), got, want)
	}
}

// Results of one step that are more than what is left of the cap on input do not end the run with no
// answer either: the last request is made to fit what is left, and the reason stays that cap.
func TestResultsPastTheCapOnInput(t *testing.T) {
	s := newSite(t)
	s.pillar(words)
	s.caps(tenants.RunBudget{InputTokens: 700, Deadline: 10 * time.Second})
	s.tool("look", params, reads("the first line\n"+strings.Repeat("a", 700)))
	s.script(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		if turn == 0 {
			return calls(`look {"q":"1"}`, `look {"q":"2"}`, `look {"q":"3"}`), nil
		}
		return said("because"), nil
	})
	r, steps := s.ran(question("why?"))
	if r.StoppedBy != harnesses.InputTokens || r.Answer.Text != "because" || len(s.requests()) != 2 {
		t.Errorf("the run ends as %+v after %q, want an answer that names the cap on input", r, kinds(steps))
	}
}

// Where the results are too much for the last request even as one line each, whole ones are left out, the
// oldest first and a pinned one after the others, and the model and the run hear of it: a run whose
// question has room for two requests has an answer.
func TestShortResultsPastTheLastRequest(t *testing.T) {
	for name, c := range map[string]struct {
		most     int64
		question int // bytes
		calls    int // of each answer
		by       harnesses.StoppedBy
		pinned   bool
	}{
		"the cap on input":         {1000, 500, 8, harnesses.InputTokens, false},
		"a pinned result":          {1000, 500, 8, harnesses.InputTokens, true},
		"the context of the model": {4000, 1000, 8, harnesses.ContextTokens, false},
		"calls one by one":         {1000, 1000, 1, harnesses.InputTokens, false}, // which end while the question still has room once more
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.counts = nil
			s.caps(tenants.RunBudget{InputTokens: c.most, Deadline: 10 * time.Second})
			s.tool("look", params, reads(strings.Repeat("a", 400)))
			if c.pinned {
				kerneltest.Mount(s.root, listener("pins", func(c *kernel.Context) {
					agentloop.OnToolResult(c, func(context.Context, *agentloop.Outcome) error { return nil })
					agentloop.OnPreStep(c, agentloop.StageBudget, func(_ context.Context, p *agentloop.Plan) error {
						for _, c := range p.Calls() {
							c.Pinned = c.Result == "r1"
						}
						return nil
					})
				}, agentloop.PreStep.Use(agentloop.StageBudget), agentloop.ToolResult.Use(kernel.DefaultStage)))
			}
			s.script(func(_ context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
				if len(r.Tools) == 0 {
					return said("because"), nil
				}
				m := &llmproviders.Message{Text: "INTERIM"}
				for i := range c.calls {
					m.ToolCalls = append(m.ToolCalls, calls(fmt.Sprintf(`look {"q":"%d-%d"}`, turn, i)).ToolCalls...)
				}
				return m, nil
			})
			r, steps := s.ran(question(strings.Repeat("q", c.question)))
			if r.StoppedBy != c.by || r.Answer.Text != "because" {
				t.Fatalf("the run ends as %+v after %q, want an answer that names %s", r, kinds(steps), c.by)
			}
			if c.calls == 1 {
				return
			}
			all := s.requests()
			var asked, answered, has []string
			said := ""
			for _, m := range all[len(all)-1].Messages {
				for _, c := range m.ToolCalls {
					asked = append(asked, c.ID)
				}
				if m.Role == llmproviders.Tool {
					answered = append(answered, m.ToolCallID)
					id, _, _ := strings.Cut(m.Text, "\n")
					has = append(has, strings.Trim(id, "[]"))
				}
				said += m.Text
			}
			var gone []string // of the ids r1, r2 and so on
			for i := range c.calls {
				if id := fmt.Sprint("r", i+1); !slices.Contains(has, id) {
					gone = append(gone, id)
				}
			}
			oldest := []string{"r1", "r2", "r3", "r4", "r5", "r6", "r7", "r8"}
			if c.pinned {
				oldest = append(oldest[1:], "r1")
			}
			if len(gone) == 0 || len(has) == 0 || !slices.Equal(gone, oldest[:len(gone)]) || !slices.Equal(asked, answered) {
				t.Errorf("the last request has the results %q of the calls %q, answered %q; want the oldest left out alone, each with its call", has, asked, answered)
			}
			notice := fmt.Sprintf("[results: left-out %d]", len(gone))
			if !strings.Contains(said, notice) || strings.Count(said, "[results: ") != 1 || !slices.Contains(kinds(steps), "compacted harness-native "+notice+" "+strings.Join(gone, " ")) {
				t.Errorf("the model reads %q and the steps are %q, want %s in both, with the results %q in the steps", said, kinds(steps), notice, gone)
			}
		})
	}
}

// A request has a token at least, so a model that reports none has not counted: the loop goes by its
// estimate, as the gateway does.
func TestACountOfZeroIsNone(t *testing.T) {
	s := newSite(t)
	s.counts = &llmproviders.Usage{}
	s.caps(tenants.RunBudget{InputTokens: 1000, Deadline: 10 * time.Second})
	s.tool("look", params, reads(strings.Repeat("a", 400)))
	s.script(func(_ context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		if len(r.Tools) == 0 {
			return said("because"), nil
		}
		return calls(fmt.Sprintf(`look {"q":"%d"}`, turn)), nil
	})
	r, steps := s.ran(question("why?"))
	sent := int64(0)
	for _, q := range s.requests() {
		sent += (&llm.Request{Messages: q.Messages, Tools: q.Tools}).Estimate()
	}
	if r.StoppedBy != harnesses.InputTokens || sent > 1000 {
		t.Errorf("the run ends as %s after %q with %d tokens in by their estimate, want it at the cap on input of 1000", r.StoppedBy, kinds(steps), sent)
	}
}

// What a request may have cost that was given up at the wrap-up stays charged, and the last request is
// made to fit what is left behind it.
func TestAGivenUpRequestCountsAgainstTheCapOnInput(t *testing.T) {
	s := newSite(t)
	s.caps(tenants.RunBudget{InputTokens: 700, Deadline: 1600 * time.Millisecond, WrapUp: 800 * time.Millisecond})
	s.tool("look", params, reads("the first line\n"+strings.Repeat("a", 1000)))
	s.script(func(ctx context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		switch turn {
		case 0:
			return calls(`look {"q":"1"}`), nil
		case 1:
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return said("because"), nil
	})
	r, steps := s.ran(question("why?"))
	if r.StoppedBy != harnesses.Deadline || r.Answer.Text != "because" || len(s.requests()) != 3 {
		t.Errorf("the run ends as %+v after %q, want an answer that names the deadline", r, kinds(steps))
	}
}

// A conversation has no end by its length: the oldest turns are left out of what the model gets until
// the rest, with the schema of the answer, is half of what it takes, the run says how many, and the model
// reads it too.
func TestALongConversation(t *testing.T) {
	const half = llmfake.ContextTokens / 2
	t.Run("text", func(t *testing.T) { converse(newSite(t), harnesses.Ask, half) })
	t.Run("schema", func(t *testing.T) {
		s := newSite(t)
		s.schema(`{"type":"object","description":"` + strings.Repeat("d", 200) + `","required":["summary"],"properties":{"summary":{"type":"string"}}}`)
		converse(s, harnesses.Investigate, half)
	})
}

// converse has 16 runs that go on from one another, and holds the first request of each to most tokens,
// with as many of the turns before it as these have room for.
func converse(s *site, kind harnesses.Kind, most int64) {
	s.Helper()
	answer := func(i int) string {
		return fmt.Sprintf(`{"summary":"ANSWER%d%s"}`, i, strings.Repeat("a", 60))
	}
	s.script(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		return said(answer(turn)), nil
	})
	last := ""
	for i := range 16 {
		text := fmt.Sprint("QUESTION", i, strings.Repeat("q", 60))
		r, steps := s.ran(&harnesses.Task{Kind: kind, Agent: "incident", Subject: text, Question: text, Follows: last})
		last = r.Run
		sent, first := s.requests()[i], 0
		for ; first < i && !slices.ContainsFunc(sent.Messages, func(m llmproviders.Message) bool { return m.Text == answer(first) }); first++ {
		}
		noted := slices.ContainsFunc(steps, func(x *harnesses.Step) bool {
			return x.Note != nil && x.Note.Kind == harnesses.Compacted && x.Note.By == harnessnative.Name && strings.Contains(x.Note.Text, fmt.Sprint("left-out ", first))
		})
		q := &sent.Messages[len(sent.Messages)-1]
		asks, notice, told := strings.Cut(q.Text, "\n\n[history: ")
		told = told && notice == fmt.Sprint("left-out ", first, "]")
		q.Text = asks // the notice stands behind what was left out
		size := (&llm.Request{Messages: sent.Messages, Answer: sent.Answer}).Size()
		if first < i && llm.Estimate(size) > most || first > 0 && llm.Estimate(size+int64(len(asks)+len(answer(first-1)))) <= most {
			s.Errorf("the question %d goes out with %d tokens behind the turns from %d on, want as many turns as %d tokens hold", i, llm.Estimate(size), first, most)
		}
		if first > 0 != noted || first > 0 != told || i == 15 && first == 0 {
			s.Errorf("the question %d goes out behind the turns from %d on, noted %v and told %v", i, first, noted, told)
		}
	}
}

// A cap on input that is far below the context bounds a conversation too: each question is answered.
func TestAConversationUnderALowCap(t *testing.T) {
	for _, most := range []int64{300, 1200} { // the first one has room for no turn at all
		t.Run(fmt.Sprint(most), func(t *testing.T) {
			s := newSite(t)
			s.caps(tenants.RunBudget{InputTokens: most, Deadline: 10 * time.Second})
			converse(s, harnesses.Ask, most/4)
		})
	}
}

// asksMore mounts a checker that goes on after the answer to a question that follows another one.
func (s *site) asksMore() {
	kerneltest.Mount(s.root, listener("asks-more", func(c *kernel.Context) {
		harnesses.RunAnswer.On(c, kernel.DefaultStage, func(_ context.Context, x *harnesses.Check, next kernel.Next[*harnesses.Checked]) (*harnesses.Checked, error) {
			got, err := next()
			if err == nil && x.Answer != nil && x.Task.Follows != "" {
				got.FollowUp = "MORE"
			}
			return got, err
		})
	}, harnesses.RunAnswer.Use(kernel.DefaultStage)))
}

func TestAFollowUpDoesNotGetAFaultyCallBack(t *testing.T) {
	s := newSite(t)
	s.asksMore()
	s.caps(tenants.RunBudget{ToolCalls: 1})
	s.tool("look", params, reads("BODY"))
	s.script(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		if turn == 1 {
			return calls(`look []`), nil
		}
		return said(fmt.Sprint("ANSWER", turn)), nil
	})
	before, _ := s.ran(question("EARLIER"))
	q := question("why?")
	q.Follows = before.Run
	r, steps := s.ran(q)
	if got := s.requests(); len(got) != 4 || len(got[3].Tools) != 0 || r.Answer.Text != "ANSWER3" || r.StoppedBy != harnesses.ToolCalls {
		t.Errorf("the follow-up ends as %+v after %q, want the last request alone", r, kinds(steps))
	}
}

// The message by which a checker goes on is asked behind the question of its own run and the answer to
// it, whatever that leaves of the conversation before the run.
func TestAFollowUpHasItsQuestion(t *testing.T) {
	s := newSite(t)
	s.asksMore()
	s.script(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		return said(fmt.Sprint("ANSWER", turn)), nil
	})
	before, _ := s.ran(question("EARLIER"))
	q := question("LONG" + strings.Repeat("q", 1700)) // more than half of what the model takes
	q.Follows = before.Run
	r, _ := s.ran(q)
	all := s.requests()
	if len(all) != 3 || r.Answer.Text != "ANSWER2" {
		t.Fatalf("the run ends with %+v after %d requests, want the answer to the follow-up", r.Answer, len(all))
	}
	m := all[2].Messages
	if len(m) != 4 || !strings.Contains(m[1].Text, "LONG") || m[2].Text != "ANSWER1" || m[3].Text != "MORE\n\n[history: left-out 1]" {
		t.Errorf("the follow-up goes out as %+v, want it behind the question of its run and the first answer alone", m)
	}
}

// A follow-up gets what the first turn left of the cap on input, also behind requests that the model did
// not count: the gateway keeps their estimate charged. So an older turn makes room for it.
func TestAFollowUpBehindRequestsThatNobodyCounted(t *testing.T) {
	s := newSite(t)
	s.asksMore()
	s.counts = nil
	s.caps(tenants.RunBudget{InputTokens: 1950, Deadline: 10 * time.Second})
	s.tool("look", params, reads(strings.Repeat("a", 500)))
	s.script(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		if turn >= 1 && turn <= 3 {
			return calls(fmt.Sprintf(`look {"q":"%d"}`, turn)), nil
		}
		return said(fmt.Sprint("ANSWER", turn)), nil
	})
	before, _ := s.ran(question("EARLIER" + strings.Repeat("e", 350)))
	q := question("why?")
	q.Follows = before.Run
	r, steps := s.ran(q)
	all := s.requests()
	last := fmt.Sprint(all[len(all)-1].Messages)
	if len(all) != 6 || r.Answer.Text != "ANSWER5" || !strings.Contains(last, "MORE") || !strings.Contains(last, "[history: left-out 1]") || strings.Contains(last, "EARLIER") {
		t.Errorf("the run ends with %+v after %d requests and %q, want the answer to a follow-up that has no older turn", r.Answer, len(all), kinds(steps))
	}
}

// The row that leaves ends its runs, and none of their calls stays behind.
func TestTheRowLeaves(t *testing.T) {
	s := newSite(t)
	entered := make(chan struct{})
	s.tool("look", params, func(ctx context.Context, _ *tools.InvokeRequest) (*tools.InvokeResult, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	s.script(func(context.Context, int, *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		return calls(`look {"q":"up"}`), nil
	})
	type end struct {
		r   *harnesses.Result
		err error
	}
	ended := make(chan end, 1)
	go func() { r, _, err := s.ask(acme(t), "why?"); ended <- end{r, err} }()
	select {
	case <-entered:
	case got := <-ended:
		t.Fatalf("the run ends as %+v, %v before it calls the tool", got.r, got.err)
	}
	if err := s.fiber.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = s.fiber.Await(t.Context())
	if got := <-ended; got.err != nil || got.r.StoppedBy != harnesses.Failed || !strings.Contains(got.r.Failure, kernel.ErrInactive.Error()) {
		t.Errorf("the run of a row that leaves ends as %+v, %v; want it failed, since the row is gone", got.r, got.err)
	}
}

// The hooks of the loop leave out a row that is off for the tenant of the run.
func TestARowThatIsOffForTheTenantIsNotAsked(t *testing.T) {
	s := newSite(t)
	s.Tenants.Disable("off", "acme")
	if err := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "off"}).Plugin(listener("off", func(c *kernel.Context) {
		agentloop.OnPreStep(c, agentloop.StageBudget, func(_ context.Context, p *agentloop.Plan) error {
			p.Directive, p.Why = agentloop.Stop, harnesses.Budgeted
			return nil
		})
	}, agentloop.PreStep.Use(agentloop.StageBudget)), nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.script(func(context.Context, int, *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		return said("because"), nil
	})
	s.ran(question("why?"))
	if r, _, err := s.ask(tenantsfake.As(t.Context(), "globex"), "why?"); err != nil || !strings.Contains(r.Failure, "off") {
		t.Errorf("a run of another tenant = %+v, %v; want it stopped by the row", r, err)
	}
}

// What the pillar says of the loop is read before the first request.
func TestAPillarThatNobodyCanRead(t *testing.T) {
	s := newSite(t)
	s.pillar(`{"notices": {"answer-now": 1}}`)
	r, steps, err := s.ask(acme(t), "why?")
	if err != nil || r.StoppedBy != harnesses.Failed || !strings.Contains(r.Failure, "what the pillar says of the loop") || len(steps) != 0 || len(s.requests()) != 0 {
		t.Errorf("the run ends as %+v, %v after %q", r, err, kinds(steps))
	}
}

func TestTheVersionIsThatOfTheManifest(t *testing.T) {
	b, err := os.ReadFile("plugin.yaml")
	if err != nil || !strings.Contains(string(b), "\nversion: "+harnessnative.Version+"\n") {
		t.Errorf("the manifest has not the version %s: %v", harnessnative.Version, err)
	}
}

func acme(t *testing.T) context.Context { return tenantsfake.As(t.Context(), "acme") }
