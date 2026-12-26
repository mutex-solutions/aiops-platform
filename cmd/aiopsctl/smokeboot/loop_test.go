// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	harnessnative "github.com/mutex-solutions/aiops-platform/plugins/harness-native"
	loopbudget "github.com/mutex-solutions/aiops-platform/plugins/loop-budget"
	loopcompaction "github.com/mutex-solutions/aiops-platform/plugins/loop-compaction"
	looprepeatguard "github.com/mutex-solutions/aiops-platform/plugins/loop-repeat-guard"
	looptoolfailures "github.com/mutex-solutions/aiops-platform/plugins/loop-tool-failures"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// readTool answers with do.
type readTool struct {
	name string
	do   func(q string) (*tools.InvokeResult, error)
}

func (r readTool) Describe(context.Context) (*tools.ToolSpec, error) {
	return &tools.ToolSpec{Name: r.name, Description: "Reads.", Effects: tools.Read, Params: json.RawMessage(`{"type":"object","required":["q"],"properties":{"q":{"type":"string"}}}`)}, nil
}

func (r readTool) Invoke(_ context.Context, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	var a struct{ Q string }
	if err := json.Unmarshal(req.Args, &a); err != nil {
		return nil, err
	}
	return r.do(a.Q)
}

// TestTheLoopAndItsRowsOnDSN: the first-party harness with its four rows, as rows beside the real
// dispatcher. One run meets every row: a tool that fails twice is withdrawn, a call that repeats itself
// is reminded and then withheld, old results give way, and near the cap on calls the model is told and
// then answers. The words are those of the pillar, and the rows of the transcript hold each change.
func TestTheLoopAndItsRowsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	p := newRunProcess(t, newSecretsSite(t, runStateful...), "all")
	for _, row := range []struct {
		id     string
		plugin kernel.Plugin
	}{{harnessnative.Name, harnessnative.Plugin}, {loopbudget.Row, loopbudget.Plugin}, {looprepeatguard.Row, looprepeatguard.Plugin}, {looptoolfailures.Row, looptoolfailures.Plugin}, {loopcompaction.Row, loopcompaction.Plugin}} {
		f := p.root.Context().Intercept(composition.Key, composition.RowInfo{ID: row.id}).Plugin(row.plugin, nil)
		if err := f.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		if st, _ := f.State(t.Context()); st != kernel.Active {
			t.Fatalf("the row %s is %s", row.id, st)
		}
	}
	p.world.Rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: harnesses.PillarRow("incident"), Plugin: "core:group", State: kernel.Active, Config: map[string]any{
		"persona": "You are the test.", "operatingRules": "Read, then answer.", "harness": harnessnative.Name, "kinds": map[string]any{"ask": map[string]any{}},
		"loop": map[string]any{"notices": map[string]any{"answer-now": "NOW: {why}. MISSING: {unavailable}.", "budget": "NEAR {cap}: {used} of {limit}.", "repeat": "AGAIN {tool}, {times} times.",
			"withheld": "WITHHELD {tool}, {times} times.", "withdrawn": "GONE {tool}: {failure}."}}}}}})
	p.world.Tenants.Put(tenants.Record{ID: "acme", Status: tenants.StatusActive}, tenants.Limits{Version: 2, RunBudgets: map[string]tenants.RunBudget{"": {Steps: 20, ToolCalls: 13, Deadline: time.Minute}}})
	for _, r := range []readTool{
		{"flaky", func(string) (*tools.InvokeResult, error) { return nil, fmt.Errorf("%w: refused", tools.ErrUnavailable) }},
		{"look", func(q string) (*tools.InvokeResult, error) {
			return &tools.InvokeResult{Body: q + "\n" + strings.Repeat("a", 260), Reference: &tools.Reference{Query: "up"}}, nil
		}},
	} {
		kerneltest.Mount(p.root, kernel.Define(kernel.Plugin{ID: "aiops-test/" + r.name, Inject: []kernel.Dep{kernel.Need(tools.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				return tools.Key.Of(c).Register(c, r.name, tools.Options{Pillars: []string{"incident"}}, r)
			}}))
	}
	var turn atomic.Int64
	p.world.Models.Answer(func(_ context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		n := turn.Add(1)
		k := &llmproviders.Chunk{Model: r.Model, Finish: llmproviders.FinishStop, Usage: &llmproviders.Usage{InputTokens: 10, OutputTokens: 5}}
		call := func(name, args string) {
			k.Finish = llmproviders.FinishToolCalls
			k.ToolCalls = append(k.ToolCalls, llmproviders.ToolCallChunk{Index: len(k.ToolCalls), ID: fmt.Sprint("c", len(k.ToolCalls)), Name: name, Arguments: args})
		}
		switch {
		case len(r.Tools) == 0:
			k.Text = "because"
		case n == 1:
			call("flaky", `{"q":"1"}`)
			call("look", `{}`) // refused by the loop, and one of the thirteen
		case n == 2:
			call("flaky", `{"q":"2"}`)
		default:
			call("look", fmt.Sprintf(`{"q":"new %d"}`, n))
			if n <= 7 {
				call("look", `{"q":"same"}`)
			}
		}
		return out.Send(k)
	})
	res, err := p.reg.Dispatch(runAs(t), question("run-of-the-loop"))
	if err != nil || res.StoppedBy != harnesses.ToolCalls || res.Harness != harnessnative.Name || res.Instead != "" || res.Answer == nil || res.Answer.Text != "because" {
		t.Fatalf("the run ends as %+v, %v; want the answer of the model at the cap on calls", res, err)
	}
	var notes []string
	compacted, withheld := 0, 0
	if _, err := p.reg.Follow(runAs(t), res.Run, 0, func(w *harnesses.Written) error {
		if x := w.Note; x != nil && x.Kind == harnesses.Compacted {
			if x.By == loopcompaction.Row {
				compacted++
			} else {
				withheld++
			}
		} else if x != nil {
			notes = append(notes, fmt.Sprint(x.Kind, " ", x.By, " ", x.Tool, x.Text))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{"notice harness-native lookthe arguments do not fit the tool look: q is required and missing", "tool-withdrawn loop-tool-failures flaky", "notice loop-tool-failures GONE flaky: unavailable.",
		"notice loop-repeat-guard AGAIN look, 3 times.", "notice loop-budget NEAR tool-calls: 11 of 13.", "answer-now loop-budget NOW: tool-calls. MISSING: flaky."}
	if !slices.Equal(notes, want) || compacted == 0 || withheld != 1 {
		t.Errorf("the notes are %q with %d results compacted and %d withheld, want %q, some and one", notes, compacted, withheld, want)
	}
	var kept, seen int
	if err := p.admin.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE kind = 'note'), count(*) FILTER (WHERE step::text LIKE '%WITHHELD look, 5 times.%') FROM agent_runs.run_step`).Scan(&kept, &seen); err != nil || kept != len(notes)+compacted+withheld || seen != 2 {
		t.Errorf("agent_runs holds %d notes and %d rows of the result that was withheld, %v; want %d and 2", kept, seen, err, len(notes)+compacted+withheld)
	}
}
