// SPDX-License-Identifier: Apache-2.0

package agentloop_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{agentloop.Key}, Signed: []string{"loop/pre-step", "loop/tool-result"},
		Hooks:   []deftest.Hook{deftest.Waterfall(agentloop.PreStep, agentloop.Stages()...), deftest.Waterfall(agentloop.ToolResult)},
		Provide: func(c *kernel.Context) error { return agentloop.Key.Provide(c, struct{}{}) }})
}

func TestSay(t *testing.T) {
	of := agentloop.Of{Loop: json.RawMessage(`{"notices": {"budget": "Of {cap} you have used {used}.", "empty": " "}}`)}
	for _, c := range []struct {
		name  string
		facts []string
		want  string
	}{
		{"budget", []string{"cap", "{used}", "used", "20"}, "Of {used} you have used 20."}, // a fact is no place
		{"empty", []string{"tool", "look", "why", ""}, "[empty: tool look]"}, {"other", nil, "[other]"},
	} {
		if got := of.Say(c.name, c.facts...); got != c.want {
			t.Errorf("Say(%s, %q) = %q, want %q", c.name, c.facts, got, c.want)
		}
	}
}

// The notice of the last request has the number of tokens that the answer may have: the least of the bound of the model, of the
// rest of the cap of the run, and of the half that the question leaves of the context.
func TestTheLengthOfTheLastAnswer(t *testing.T) {
	for want, c := range map[string]struct {
		limits llm.Limits
		spent  int64
		loop   string
	}{
		"IT HAS 4096.":                         {llm.Limits{ContextTokens: 32_768, OutputTokens: 4096}, 0, `{"notices": {"answer-now": "IT HAS {tokens}."}}`},
		"[answer-now: why steps, tokens 8192]": {llm.Limits{ContextTokens: 200_000, OutputTokens: 64_000}, 7000, ""},
		"[answer-now: why steps, tokens 1500]": {llm.Limits{ContextTokens: 200_000, OutputTokens: 64_000}, 14_500, ""},
		"[answer-now: why steps, tokens 1000]": {llm.Limits{ContextTokens: 3000, OutputTokens: 3000}, 0, ""},
		"[answer-now: why steps, tokens 1]":    {llm.Limits{ContextTokens: 32_768, OutputTokens: 4096}, 17_000, ""},
	} {
		p := agentloop.Plan{Of: agentloop.Of{Budget: harnesses.BudgetOf(tenants.Limits{}, "", harnesses.Ask), Limits: c.limits, Loop: json.RawMessage(c.loop)},
			Spent: agentloop.Spent{OutputTokens: c.spent}, History: agentloop.HistoryView{Bytes: 3000}}
		noted := ""
		course, err := agentloop.NewCourse("x", agentloop.Hooks{}, nil, p, func(s harnesses.Step) error { noted = s.Note.Text; return nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := course.Move("", agentloop.AnswerNow, harnesses.Steps); err != nil || noted != want || course.Plan.Notices[0].Text != want {
			t.Errorf("the notice is %+v and the note %q, %v; want %q", course.Plan.Notices, noted, err, want)
		}
	}
}

func TestSettings(t *testing.T) {
	type config struct {
		At    int `json:"at"`
		Until int `json:"until"`
	}
	for loop, want := range map[string]config{"": {80, 40}, `{}`: {80, 40}, `{"mine": {"at": 60}, "other": {"x": 1}}`: {60, 40}} {
		got := config{80, 40}
		if err := (&agentloop.Of{Loop: json.RawMessage(loop)}).Settings("mine", &got); err != nil || got != want {
			t.Errorf("Settings of %q = %+v, %v; want %+v", loop, got, err, want)
		}
	}
	for _, loop := range []string{`{"mine": {"att": 60}}`, `{"mine": {"at": "60"}}`, `[]`} {
		if err := (&agentloop.Of{Loop: json.RawMessage(loop)}).Settings("mine", &config{}); !errors.Is(err, agentloop.ErrPillar) {
			t.Errorf("Settings of %q = %v, want ErrPillar", loop, err)
		}
	}
	if _, err := agentloop.NewCourse("x", agentloop.Hooks{}, nil, agentloop.Plan{Of: agentloop.Of{Loop: json.RawMessage(`{"notices": {"budget": 1}}`)}}, nil); !errors.Is(err, agentloop.ErrPillar) {
		t.Errorf("words that are no text = %v, want ErrPillar", err)
	}
}

func TestSame(t *testing.T) {
	c := func(tool, args string) *agentloop.Call {
		return &agentloop.Call{Tool: tool, Args: json.RawMessage(args)}
	}
	a := c("look", `{"q": "up", "in": {"a": 1, "b": [1, 2]}}`)
	for _, x := range []struct {
		o    *agentloop.Call
		want bool
	}{
		{c("look", `{"in":{"b":[1,2],"a":1},"q":"up"}`), true}, {c("read", `{"in":{"b":[1,2],"a":1},"q":"up"}`), false},
		{c("look", `{"in":{"b":[2,1],"a":1},"q":"up"}`), false}, {c("look", `{"in":{"b":[1,2],"a":1.0},"q":"up"}`), false},
	} {
		if got := a.Same(x.o); got != x.want {
			t.Errorf("%s with %s is the same: %v, want %v", x.o.Tool, x.o.Args, got, x.want)
		}
	}
}

// The room of the last request is outside of what a run may use before it.
func TestUsable(t *testing.T) {
	p := agentloop.Plan{Of: agentloop.Of{Budget: harnesses.BudgetOf(tenants.Limits{}, "", harnesses.Ask), Limits: llm.Limits{OutputTokens: 100_000}},
		History: agentloop.HistoryView{Bytes: 3000, Steps: []agentloop.Past{{Text: strings.Repeat("a", 300), Calls: []agentloop.Call{{ID: "c", Tool: "t", Args: json.RawMessage(`{}`), Seen: strings.Repeat("a", 2990)}}}}},
		Notices: []agentloop.Notice{{Text: "abc"}}}
	if e, last := p.Estimate(), p.LastTokens(); e != 2100 || last != 8192 {
		t.Errorf("the estimate is %d and the last answer has %d tokens, want 2100 and 8192", e, last)
	}
	if in, out := p.Usable(); in != 400_000-4200 || out != 12_000 {
		t.Errorf("Usable = %d, %d; want 395800 and 12000", in, out)
	}
	p.Limits.OutputTokens = 1000
	if _, out := p.Usable(); out != 15_000 || p.LastTokens() != 1000 {
		t.Errorf("with a model of 1000 tokens the run may use %d and the last answer %d, want 15000 and 1000", out, p.LastTokens())
	}
}
