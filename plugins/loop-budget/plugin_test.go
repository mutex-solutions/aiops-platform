// SPDX-License-Identifier: Apache-2.0

package loopbudget_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	loopbudget "github.com/mutex-solutions/aiops-platform/plugins/loop-budget"
	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func driver(t *testing.T, cfg map[string]any) *fake.Fake {
	t.Helper()
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	if err := root.Context().Intercept(composition.Key, composition.RowInfo{ID: loopbudget.Row}).Plugin(loopbudget.Plugin, cfg).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f
}

// turns are n answers with a call each, which used so many tokens.
func turns(n int, used llmproviders.Usage) (out []*harnesses.Step) {
	for i := range n {
		out = append(out, fake.Turn(i+1, used, fake.Did{Tool: "look"})...)
	}
	return out
}

func texts(notes []harnesses.Note) (out []string) {
	for _, n := range notes {
		out = append(out, n.By+" "+n.Text)
	}
	return out
}

func TestTheCaps(t *testing.T) {
	for name, c := range map[string]struct {
		budget   tenants.RunBudget
		used     llmproviders.Usage
		requests int // the last one included
		notices  []string
		why      harnesses.StoppedBy
	}{
		"calls": {tenants.RunBudget{ToolCalls: 10}, llmproviders.Usage{}, 11, []string{"loop-budget [budget: cap tool-calls, used 8, limit 10]"}, harnesses.ToolCalls},
		// The cap on output is less the room of the last answer, a quarter of a small cap.
		"output": {tenants.RunBudget{OutputTokens: 4_000}, llmproviders.Usage{OutputTokens: 300}, 11, []string{"loop-budget [budget: cap output-tokens, used 2400, limit 3000]"}, harnesses.OutputTokens},
		"both": {tenants.RunBudget{ToolCalls: 10, OutputTokens: 4_000}, llmproviders.Usage{OutputTokens: 300}, 11,
			[]string{"loop-budget [budget: cap tool-calls, used 8, limit 10]", "loop-budget [budget: cap output-tokens, used 2700, limit 3000]"}, harnesses.ToolCalls},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := driver(t, nil).Play(t.Context(), fake.Script{Of: agentloop.Of{Budget: harnesses.Budget{RunBudget: c.budget}}, Bytes: 300, Tools: []string{"look"}, Steps: turns(20, c.used)})
			if err != nil {
				t.Fatal(err)
			}
			if notices := texts(got.Notes(harnesses.Notice)); !slices.Equal(notices, c.notices) {
				t.Errorf("the notices are %q, want %q", notices, c.notices)
			}
			if last := got.Last(); last.Directive != agentloop.AnswerNow || last.Why != c.why || len(got.Plans) != c.requests {
				t.Errorf("after %d requests the directive is %s, %s; want answer-now by %s after %d", len(got.Plans), last.Directive, last.Why, c.why, c.requests)
			}
		})
	}
}

// The cap on input is less what the next request and the last one need, so that both find room.
func TestTheRoomOfTheLastRequest(t *testing.T) {
	limit := tenants.RunBudget{InputTokens: 6_000}
	got, err := driver(t, nil).Play(t.Context(), fake.Script{Of: agentloop.Of{Budget: harnesses.Budget{RunBudget: limit}}, Bytes: 1500, Tools: []string{"look"}, Steps: turns(20, llmproviders.Usage{InputTokens: 550})})
	if err != nil {
		t.Fatal(err)
	}
	last, before := got.Last(), got.Plans[len(got.Plans)-2]
	if last.Directive != agentloop.AnswerNow || last.Why != harnesses.InputTokens || last.Spent.InputTokens+last.Estimate() > limit.InputTokens || before.Spent.InputTokens+2*before.Estimate() >= limit.InputTokens {
		t.Errorf("the run ends by %s with %d of %d tokens used and %d for the last request", last.Why, last.Spent.InputTokens, limit.InputTokens, last.Estimate())
	}
	if notices := texts(got.Notes(harnesses.Notice)); len(notices) != 1 || !strings.HasPrefix(notices[0], "loop-budget [budget: cap input-tokens, used ") {
		t.Errorf("the notices are %q, want one on input", notices)
	}
}

// A run that has no tool left has its last request next, which no cap has cut short.
func TestARunWithNoToolIsNotHurried(t *testing.T) {
	got, err := driver(t, nil).Play(t.Context(), fake.Script{Of: agentloop.Of{Budget: harnesses.Budget{RunBudget: tenants.RunBudget{InputTokens: 700}}}, Bytes: 1200})
	if err != nil {
		t.Fatal(err)
	}
	if last := got.Last(); last.Directive != agentloop.Continue || last.Why != "" || len(last.Notices) != 0 {
		t.Errorf("the directive is %s, %s with the notices %+v; want none of them", last.Directive, last.Why, last.Notices)
	}
}

// The words and the numbers are those of the pillar where it has some, and those of the row else.
func TestWhatThePillarOverrides(t *testing.T) {
	play := func(cfg map[string]any, loop string) (*fake.Played, error) {
		return driver(t, cfg).Play(t.Context(), fake.Script{Of: agentloop.Of{Loop: []byte(loop), Budget: harnesses.Budget{RunBudget: tenants.RunBudget{ToolCalls: 10}}}, Tools: []string{"look"}, Steps: turns(6, llmproviders.Usage{})})
	}
	for _, c := range []struct {
		cfg        map[string]any
		loop, want string
	}{{nil, "", ""}, {map[string]any{"noticeAt": int64(60)}, "", "loop-budget [budget: cap tool-calls, used 6, limit 10]"}, {map[string]any{"noticeAt": int64(60)}, `{"loop-budget": {"noticeAt": 90}}`, ""},
		{nil, `{"loop-budget": {"noticeAt": 50}, "notices": {"budget": "{used} of {limit} {cap}!"}}`, "loop-budget 5 of 10 tool-calls!"}} {
		got, err := play(c.cfg, c.loop)
		if err != nil {
			t.Fatal(err)
		}
		if notices := strings.Join(texts(got.Notes(harnesses.Notice)), "\n"); notices != c.want {
			t.Errorf("with %v and the pillar %q the notices are %q, want %q", c.cfg, c.loop, notices, c.want)
		}
	}
	for _, loop := range []string{`{"loop-budget": {"noticeAt": 100}}`, `{"loop-budget": {"notice": 50}}`} {
		var by *kernel.ListenerError
		if _, err := play(nil, loop); !errors.As(err, &by) || by.PluginID != loopbudget.Row {
			t.Errorf("a pillar that says %s = %v, want an error of the row", loop, err)
		}
	}
	_, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	f := root.Plugin(loopbudget.Plugin, map[string]any{"noticeAt": int64(0)})
	if err := f.Await(t.Context()); err == nil {
		t.Error("the row takes noticeAt 0")
	}
}
