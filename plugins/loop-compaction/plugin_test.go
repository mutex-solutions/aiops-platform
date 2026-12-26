// SPDX-License-Identifier: Apache-2.0

package loopcompaction_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	loopcompaction "github.com/mutex-solutions/aiops-platform/plugins/loop-compaction"
	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func play(t *testing.T, s fake.Script, beside ...kernel.Plugin) *fake.Played {
	t.Helper()
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, append([]kernel.Plugin{p}, beside...)...)
	if err := root.Context().Intercept(composition.Key, composition.RowInfo{ID: loopcompaction.Row}).Plugin(loopcompaction.Plugin, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := f.Play(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

var at = time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC)

// script is a run of n steps with a result of 3000 bytes each, a thousand tokens, for a model that
// takes ten thousand.
func script(n int) fake.Script {
	var turns [][]fake.Did
	for i := range n {
		turns = append(turns, []fake.Did{{Tool: "look", Body: fmt.Sprintf("line %d of it\n%s", i+1, strings.Repeat("a", 2986)),
			Reference: &tools.Reference{Tool: "look", Operation: "range", Query: "up\n== 0", From: at, To: at.Add(time.Hour), Link: "https://example.com/r"}}})
	}
	return fake.Script{Of: agentloop.Of{Limits: llm.Limits{ContextTokens: 10_000}}, Tools: []string{"look"}, First: []harnesses.Block{{Stage: "answer", Text: "KEYS"}}, Steps: fake.Turns(turns...)}
}

// old counts the results that were shortened, all of them at the beginning, and holds the others whole.
func old(t *testing.T, p *agentloop.Plan) (n int) {
	t.Helper()
	for i, c := range p.Calls() {
		if len(c.Seen) > 3000 {
			continue
		}
		if n++; n != i+1 {
			t.Errorf("the result %d is short, and one before it is not", i+1)
		}
		if want := fmt.Sprintf("[r%d]\nlook: ok, range, up, 2026-12-24T07:00:00Z/2026-12-24T08:00:00Z, https://example.com/r, %d bytes: line %d of it", i+1, c.Bytes, i+1); c.Seen != want {
			t.Errorf("the result %d is %q, want %q", i+1, c.Seen, want)
		}
	}
	return n
}

// It starts at three fifths of the context, and shortens the oldest results until two fifths are
// taken. The next requests show them as they are, until it starts again.
func TestCompaction(t *testing.T) {
	got := play(t, script(9))
	var short []int
	for _, p := range got.Plans {
		short = append(short, old(t, p))
		if p.History.First[0].Text != "KEYS" {
			t.Error("the first message is touched")
		}
	}
	if want := []int{0, 0, 0, 0, 0, 0, 3, 3, 3, 6}; !slices.Equal(short, want) {
		t.Errorf("before each request %v results are short, want %v", short, want)
	}
	notes := got.Notes(harnesses.Compacted)
	if len(notes) != 6 || notes[0].By != loopcompaction.Row || notes[0].Tool != "look" || notes[0].Text != got.Last().Calls()[0].Seen {
		t.Errorf("the notes are %+v, want one for each result, with its text", notes)
	}
}

// The last two steps stay whole, also where that is not enough, and so does a pinned result.
func TestWhatStays(t *testing.T) {
	s := script(4)
	s.Limits.ContextTokens = 3000
	if got := play(t, s).Last(); old(t, got) != 2 {
		t.Errorf("%d results of 4 are short, want all but the last two", old(t, got))
	}
	pins := kernel.Define(kernel.Plugin{ID: "test/pins", Hooks: []kernel.HookUse{agentloop.PreStep.Use(agentloop.StageFailures)}, Apply: func(c *kernel.Context, _ any) error {
		agentloop.OnPreStep(c, agentloop.StageFailures, func(_ context.Context, p *agentloop.Plan) error {
			if len(p.History.Steps) > 0 {
				p.History.Steps[0].Calls[0].Pinned = true
			}
			return nil
		})
		return nil
	}})
	if got := play(t, s, pins).Last().Calls(); len(got[0].Seen) < 3000 || len(got[1].Seen) > 3000 {
		t.Errorf("the pinned result has %d bytes and the next one %d, want the first one whole", len(got[0].Seen), len(got[1].Seen))
	}
	s.Limits.ContextTokens = 0
	if got := play(t, s).Last(); old(t, got) != 0 {
		t.Error("results are shortened for a model whose context nobody states")
	}
}

// The numbers are those of the pillar, a long query is cut, and a result that is short already stays.
func TestTheRest(t *testing.T) {
	s := script(5)
	s.Loop = []byte(`{"loop-compaction": {"startAt": 20, "until": 1}}`)
	s.Steps = append(fake.Turns([]fake.Did{{Tool: "look", Body: "few"}, {Tool: "look", Body: strings.Repeat("b", 500), Status: tools.Refused}, {Tool: "look", Body: strings.Repeat("b", 900), Reference: &tools.Reference{Query: strings.Repeat("é", 150)}}}), s.Steps...)
	calls := play(t, s).Last().Calls()
	if calls[0].Seen != "[r1]\nfew" || calls[1].Seen != "[r2]\nlook: refused, 505 bytes: "+strings.Repeat("b", 200)+"..." || !strings.Contains(calls[2].Seen, "ok, "+strings.Repeat("é", 100)+"..., 905 bytes") {
		t.Errorf("the results are %q, %q and %q", calls[0].Seen, calls[1].Seen, calls[2].Seen)
	}
}
