// SPDX-License-Identifier: Apache-2.0

package loop

import (
	"strings"
	"testing"

	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// A model whose answer may be as long as its context leaves the results half of it: with the room of such
// an answer nothing would fit, and the last request would go out with no result at all. They have half of what
// the question leaves, so one that is longer than that half has results too.
func TestTheRoomOfTheLastAnswer(t *testing.T) {
	for _, c := range []struct {
		output, bare int64 // bare are the tokens of the question
		bytes        int
		want         bool
	}{{100, 0, 2600, true}, {100, 0, 2800, false}, {1000, 0, 1400, true}, {1000, 0, 1600, false}, {1000, 600, 2300, true}, {1000, 600, 2500, false}} {
		budget := harnesses.BudgetOf(tenants.Limits{}, "", harnesses.Ask)
		course, err := agentloop.NewCourse("x", agentloop.Hooks{}, nil, agentloop.Plan{Of: agentloop.Of{Budget: budget, Limits: llm.Limits{ContextTokens: 1000, OutputTokens: c.output}},
			History: agentloop.HistoryView{First: []harnesses.Block{{Text: strings.Repeat("a", c.bytes)}}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := (&run{req: &harnesses.Request{Budget: budget}, course: course, bare: c.bare}).full() == ""; got != c.want {
			t.Errorf("a request of %d bytes, a question of %d tokens in it, with an answer of %d tokens fits: %v, want %v", c.bytes, c.bare, c.output, got, c.want)
		}
	}
}

// An answer that may be longer than half of the context gets what the text of its request leaves.
func TestTheBoundOfTheLastAnswer(t *testing.T) {
	budget := harnesses.BudgetOf(tenants.Limits{}, "", harnesses.Ask)
	course, err := agentloop.NewCourse("x", agentloop.Hooks{}, nil, agentloop.Plan{Of: agentloop.Of{Budget: budget, Limits: llm.Limits{ContextTokens: 1000, OutputTokens: 750}},
		History: agentloop.HistoryView{First: []harnesses.Block{{Text: strings.Repeat("a", 1200)}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := (&run{req: &harnesses.Request{Budget: budget}, course: course}).request(true); got.MaxTokens != 600 {
		t.Errorf("a request of %d tokens asks for an answer of %d, want the 600 that the context leaves", got.Estimate(), got.MaxTokens)
	}
}
