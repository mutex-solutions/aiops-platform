// SPDX-License-Identifier: Apache-2.0

package looptoolfailures_test

import (
	"slices"
	"testing"

	looptoolfailures "github.com/mutex-solutions/aiops-platform/plugins/loop-tool-failures"
	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func play(t *testing.T, loop string, steps []*harnesses.Step) *fake.Played {
	t.Helper()
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	if err := root.Context().Intercept(composition.Key, composition.RowInfo{ID: looptoolfailures.Row}).Plugin(looptoolfailures.Plugin, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := f.Play(t.Context(), fake.Script{Of: agentloop.Of{Loop: []byte(loop)}, Tools: []string{"look", "read"}, Steps: steps})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestTwoFailuresOfOneClass(t *testing.T) {
	did := func(tool string, s tools.Status) fake.Did { return fake.Did{Tool: tool, Status: s, Body: "x"} }
	both := []string{"look", "read"}
	for name, c := range map[string]struct {
		loop    string
		turns   [][]fake.Did
		tools   []string
		notices []string
	}{
		"twice the same":       {"", [][]fake.Did{{did("look", tools.Timeout)}, {did("look", tools.OK)}, {did("look", tools.Timeout)}, {did("read", tools.OK)}}, []string{"read"}, []string{"[withdrawn: tool look, failure timeout]"}},
		"once each":            {"", [][]fake.Did{{did("look", tools.Timeout), did("look", tools.Failed), did("look", tools.Unavailable)}}, both, nil},
		"of two tools":         {"", [][]fake.Did{{did("look", tools.Timeout), did("read", tools.Timeout)}}, both, nil},
		"refused by the tool":  {"", [][]fake.Did{{did("look", tools.Refused), did("look", tools.Refused), did("look", tools.Refused)}}, both, nil},
		"two tools at once":    {"", [][]fake.Did{{did("look", tools.Failed), did("look", tools.Failed), did("read", tools.Unavailable), did("read", tools.Unavailable)}}, []string{}, []string{"[withdrawn: tool look read, failure failed unavailable]"}},
		"as the pillar has it": {`{"loop-tool-failures": {"after": 1}, "notices": {"withdrawn": "No {tool}: {failure}."}}`, [][]fake.Did{{did("look", tools.Failed)}}, []string{"read"}, []string{"No look: failed."}},
	} {
		t.Run(name, func(t *testing.T) {
			got := play(t, c.loop, fake.Turns(c.turns...))
			var notices []string
			for _, n := range got.Notes(harnesses.Notice) {
				if n.By == looptoolfailures.Row {
					notices = append(notices, n.Text)
				}
			}
			if last := got.Last(); !slices.Equal(last.Tools, c.tools) || !slices.Equal(notices, c.notices) || len(got.Notes(harnesses.ToolWithdrawn)) != 2-len(c.tools) {
				t.Errorf("the tools are %v with the notices %q, want %v and %q", last.Tools, notices, c.tools, c.notices)
			}
		})
	}
}

// A call that the loop refused is a fault of the call: it withdraws nothing, however often it comes.
func TestARefusedCallIsNoFailure(t *testing.T) {
	var steps []*harnesses.Step
	for range 5 {
		steps = append(append(steps, fake.Turns(nil)...), &harnesses.Step{Note: &harnesses.Note{Kind: harnesses.Notice, By: "x", Tool: "look", Text: "q is required and missing"}})
	}
	if got := play(t, "", steps); len(got.Last().Tools) != 2 || got.Last().Spent.ToolCalls != 5 || len(got.Notes(harnesses.ToolWithdrawn)) != 0 {
		t.Errorf("after five refused calls the plan is %+v, want both tools", got.Last())
	}
}
