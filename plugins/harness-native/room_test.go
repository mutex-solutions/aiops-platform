// SPDX-License-Identifier: Apache-2.0

package harnessnative_test

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmfake "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0/fake"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// spoken has words as long as those of the shipped pillars for what a last request may say.
const spoken = `{"notices": {"answer-now": "This is the last answer ({why}). It may have {tokens} tokens, with what you think before it, and what is longer is cut off. Give the cause and the next steps first, then what supports them. Answer with what you have, and say what is missing. Tools that were withdrawn: [{unavailable}].",
	"budget": "The run has used {used} of {limit} of its {cap}.",
	"results": "Of what you said and read in this run, {left-out} are left out, the oldest first, since the last request has no room for them. Name what you cannot support any more."}}`

// A run has an answer where the cap on input has room for its question and the notice of the last request:
// with a tool of few bytes, with words that are longer than it, and with what a row says meanwhile.
func TestAnAnswerUnderEachCapOnInput(t *testing.T) {
	for _, tells := range []bool{false, true} {
		t.Run(fmt.Sprint("a row tells ", tells), func(t *testing.T) {
			s := newSite(t)
			s.counts = nil
			s.pillar(spoken)
			if tells { // of the cap, as loop-budget does, and at more length
				kerneltest.Mount(s.root, listener("tells", func(c *kernel.Context) {
					agentloop.OnPreStep(c, agentloop.StageBudget, func(_ context.Context, p *agentloop.Plan) error {
						if in, _ := p.Usable(); p.Spent.InputTokens*100 >= in*80 && !p.Told("cap") {
							p.Tell("cap", p.Say("budget", "cap", "input-tokens", "used", strconv.FormatInt(p.Spent.InputTokens, 10), "limit", strconv.FormatInt(in, 10))+strings.Repeat(" more", 80))
						}
						return nil
					})
				}, agentloop.PreStep.Use(agentloop.StageBudget)))
			}
			for _, most := range []int64{600, 1000, 1600, 4000} {
				s.caps(tenants.RunBudget{InputTokens: most, Deadline: 10 * time.Second})
				for _, asks := range []int{10, 300, 700, 1300} {
					for _, bytes := range []int{50, 400} {
						s.tool("look", `{"type":"object"}`, reads(strings.Repeat("a", bytes)))
						for _, n := range []int{1, 3, 8} {
							s.script(func(_ context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
								if len(r.Tools) == 0 {
									return said("because"), nil
								}
								var all []string
								for i := range n {
									all = append(all, fmt.Sprintf(`look {"q":"%d-%d"}`, turn, i))
								}
								return calls(all...), nil
							})
							if r, steps, err := s.dispatch(acme(t), question(strings.Repeat("q", asks))); err != nil || r.Answer == nil || r.Answer.Text != "because" {
								t.Errorf("a cap of %d with a question of %d bytes and %d calls of %d bytes each: %+v, %v after %q", most, asks, n, bytes, r, err, kinds(steps))
							}
						}
					}
				}
			}
		})
	}
}

// Where the next request is the last one anyway, no cap has cut the answer short, and nobody tells the
// model so.
func TestALastRequestThatNothingHurries(t *testing.T) {
	for name, c := range map[string]struct {
		budget    tenants.RunBudget
		withdrawn bool // the one tool, after a step
		want      []string
	}{
		"more than half of the cap on input": {tenants.RunBudget{InputTokens: 700}, false, []string{"model", "answer done"}},
		"one step":                           {tenants.RunBudget{Steps: 1}, false, []string{"model", "answer done"}},
		"the last tool is withdrawn": {tenants.RunBudget{InputTokens: 1200}, true,
			[]string{"model", "call look", "result ok", "tool-withdrawn withdraws ", "answer-now harness-native WORDS()(look)", "model", "answer done"}},
		"the last tool is withdrawn at the cap on calls": {tenants.RunBudget{ToolCalls: 1}, true,
			[]string{"model", "call look", "result ok", "tool-withdrawn withdraws ", "answer-now harness-native WORDS()(look)", "model", "answer done"}},
		"the last tool is withdrawn at the ceiling": {tenants.RunBudget{Steps: 2}, true,
			[]string{"model", "call look", "result ok", "tool-withdrawn withdraws ", "answer-now harness-native WORDS()(look)", "model", "answer done"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.counts = nil
			s.pillar(words)
			c.budget.Deadline = 10 * time.Second
			s.caps(c.budget)
			if c.withdrawn {
				s.tool("look", `{"type":"object"}`, reads("BODY"))
				kerneltest.Mount(s.root, listener("withdraws", func(c *kernel.Context) {
					agentloop.OnPreStep(c, agentloop.StageFailures, func(_ context.Context, p *agentloop.Plan) error {
						if p.Spent.Steps > 0 {
							p.Withdraw("look")
						}
						return nil
					})
				}, agentloop.PreStep.Use(agentloop.StageFailures)))
			}
			s.script(func(_ context.Context, _ int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
				if len(r.Tools) > 0 {
					return calls(`look {}`), nil
				}
				return said("because"), nil
			})
			r, steps := s.ran(question(strings.Repeat("q", 1200)))
			got := kinds(steps)
			for i := range got { // the listener is no row, which would have a name
				if strings.HasPrefix(got[i], "tool-withdrawn ") {
					got[i] = "tool-withdrawn withdraws "
				}
			}
			if !slices.Equal(got, c.want) || r.Answer.Text != "because" {
				t.Errorf("the steps are %q with the answer %+v, want %q", got, r.Answer, c.want)
			}
		})
	}
}

// adds has the model ask for the tool once and then answer. Its server adds the bound of the answer to the
// prompt, and refuses what is more than the context.
func (s *site) adds() {
	s.script(func(_ context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		if in := (&llm.Request{Messages: r.Messages, Tools: r.Tools, Answer: r.Answer}).Estimate(); in+int64(r.MaxTokens) > llmfake.ContextTokens {
			return nil, fmt.Errorf("%w: %d tokens of the prompt and max_tokens %d are more than %d", llmproviders.ErrRequest, in, r.MaxTokens, llmfake.ContextTokens)
		}
		if turn == 0 {
			return calls(`look {}`), nil
		}
		return said("because"), nil
	})
}

// No request asks for more than its text leaves of the context: a server that adds both refuses it. The
// last one makes room for a whole answer first.
func TestARequestAndItsAnswerWithinTheContext(t *testing.T) {
	for name, c := range map[string]struct {
		most  int64
		by    harnesses.StoppedBy
		whole bool // the last answer has the bound of the model
	}{
		"the next request": {400_000, harnesses.Done, false},
		"the last request": {970, harnesses.InputTokens, true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.pillar(words)
			s.caps(tenants.RunBudget{InputTokens: c.most, Deadline: 10 * time.Second})
			s.tool("look", `{"type":"object"}`, reads("the first line\n"+strings.Repeat("a", 2750)))
			s.adds()
			r, steps := s.ran(question("why?"))
			all := s.requests()
			if got := all[len(all)-1].MaxTokens; r.StoppedBy != c.by || r.Answer.Text != "because" || len(all) != 2 || got < 1 || (got == llmfake.OutputTokens) != c.whole {
				t.Errorf("the run ends as %+v after %q with %d tokens for the last answer, want it by %s", r, kinds(steps), got, c.by)
			}
		})
	}
}

// A request may fill the context to its last token, which leaves none for an answer.
func TestARequestThatFillsTheContext(t *testing.T) {
	s := newSite(t)
	for bytes := 2750; bytes < 2990; bytes += 3 { // a token more each time
		s.tool("look", `{"type":"object"}`, reads(strings.Repeat("a", bytes)))
		s.adds()
		if r, steps, err := s.dispatch(acme(t), question("why?")); err != nil || r.Answer == nil {
			t.Errorf("behind a result of %d bytes the run ends as %+v, %v after %q", bytes, r, err, kinds(steps))
		}
	}
}
