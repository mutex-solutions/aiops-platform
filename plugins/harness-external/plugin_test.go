// SPDX-License-Identifier: Apache-2.0

package harnessexternal_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/harnessreplay"
	external "github.com/mutex-solutions/aiops-platform/plugins/harness-external"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	harnessesfake "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// live is the row behind the dispatcher of the fakes, selected for the pillar incident, with a model and a
// tool, look, that a test scripts.
type live struct {
	*site
	world *conformance.World
	runs  int
}

func newLive(t *testing.T, cfg map[string]any, change ...func(*harnessreplay.Process)) *live {
	t.Helper()
	s := newSite(t, cfg, change...)
	l := &live{site: s, world: conformance.Around(t, s.root)}
	_, dispatcher := harnessesfake.NewOnSite()
	kerneltest.Mount(s.root, dispatcher)
	s.reads()
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/keys", Inject: []kernel.Dep{kernel.Need(llm.Key), kernel.Need(tools.Key), kernel.Need(harnesses.Key)}, Apply: func(c *kernel.Context, _ any) error {
		_, err := llm.Key.Of(c).MakeKey(l.as("acme"), external.Instance)
		return errors.Join(err, tools.Key.Of(c).Register(c, "look", tools.Options{Pillars: []string{"incident"}}, look{}),
			harnesses.Key.Of(c).Register(c, harnessesfake.Default, harnessesfake.NewLoop()))
	}}))
	l.world.Rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "pillar-incident", Plugin: "core:group", State: kernel.Active,
		Config: map[string]any{"persona": "PERSONA", "operatingRules": "RULES", "harness": external.Name, "kinds": map[string]any{"ask": map[string]any{}, "investigate": map[string]any{}}}}}})
	l.settle()
	return l
}

type look struct{}

func (look) Describe(context.Context) (*tools.ToolSpec, error) {
	return &tools.ToolSpec{Name: "look", Description: "Reads.", Effects: tools.Read, Params: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}, nil
}

func (look) Invoke(_ context.Context, r *tools.InvokeRequest) (*tools.InvokeResult, error) {
	return &tools.InvokeResult{Body: "read " + string(r.Args)}, nil
}

func (s *site) settle() {
	s.Helper()
	if err := s.root.Settle(s.Context()); err != nil {
		s.Fatal(err)
	}
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

// model has the model answer the request n, from 0, with a text or with calls of "<tool> <id>".
func (l *live) model(answer func(n int, r *llmproviders.CompletionRequest) (text string, calls []string, err error)) {
	n := -1
	l.world.Models.Answer(func(_ context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		n++
		text, calls, err := answer(n, r)
		if err != nil {
			return err
		}
		k := &llmproviders.Chunk{Model: r.Model, Text: text, Finish: llmproviders.FinishStop, Usage: &llmproviders.Usage{InputTokens: 7, OutputTokens: 3}}
		for i, c := range calls {
			name, id, _ := strings.Cut(c, " ")
			k.Finish = llmproviders.FinishToolCalls
			k.ToolCalls = append(k.ToolCalls, llmproviders.ToolCallChunk{Index: i, ID: id, Name: name, Arguments: `{"q":"` + id + `"}`})
		}
		return out.Send(k)
	})
}

// ask dispatches a question and returns how it ended, with its steps in short.
func (l *live) ask(change ...func(*harnesses.Task)) (*harnesses.Result, []string, error) {
	l.Helper()
	l.runs++
	t := &harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Question: "why?", Actor: conformance.Alice, Run: fmt.Sprintf("run-%05d", l.runs)}
	for _, c := range change {
		c(t)
	}
	r, err := l.reg.Dispatch(l.as("acme"), t)
	if err != nil {
		return nil, nil, err
	}
	var steps []string
	if _, err := l.reg.Follow(l.as("acme"), t.Run, 0, func(w *harnesses.Written) error {
		switch {
		case w.ModelCall != nil:
			steps = append(steps, fmt.Sprintf("model %d %s", w.ModelCall.Request, w.ModelCall.Tier))
		case w.ToolCall != nil:
			steps = append(steps, "call "+w.ToolCall.Name+" "+string(w.ToolCall.Args))
		case w.ToolResult != nil:
			steps = append(steps, "result "+w.ToolResult.Result+" "+string(w.ToolResult.Status))
		case w.Note != nil:
			steps = append(steps, "note "+string(w.Note.Kind)+" "+w.Note.Tool)
		case w.Message != nil:
			steps = append(steps, "message "+w.Message.Text)
		case w.Answer != nil:
			steps = append(steps, "answer")
		}
		return nil
	}); err != nil {
		l.Fatal(err)
	}
	return r, steps, nil
}

// One call of an answer is made, the first in the order of the model, and the others are left with a text.
// What the process gives back goes into the next request, and the last one has the results and no tools.
func TestTheProcessGetsOneResultAtATime(t *testing.T) {
	l := newLive(t, nil)
	l.model(func(n int, r *llmproviders.CompletionRequest) (string, []string, error) {
		switch n {
		case 0:
			return "Let me look.", []string{"look a", "look b"}, nil
		case 1:
			return "", []string{"look c"}, nil
		}
		return "It was the disk.", nil, nil
	})
	r, steps, err := l.ask()
	if err != nil || r.StoppedBy != harnesses.Done || r.Answer.Text != "It was the disk." || r.Harness != external.Name || r.Upstream != "HolmesGPT 0.46.0" {
		t.Fatalf("the run = %+v, %v", r, err)
	}
	if want := []string{"model 1 standard", "message Let me look.", `call look {"q":"a"}`, "result r1 ok", "note notice look", "model 2 standard", `call look {"q":"c"}`, "result r2 ok", "model 3 standard", "answer"}; !slices.Equal(steps, want) {
		t.Errorf("the steps are %q, want %q", steps, want)
	}
	asked := l.process.Asked()
	if len(asked) != 3 {
		t.Fatalf("the process was asked %d times, want 3", len(asked))
	}
	first := asked[0].Body
	if first["ask"] != "why?" || first["additional_system_prompt"] != "RULES\n\nPERSONA" || first["model"] != "aiops-acme-standard" || first["response_format"] != nil || asked[0].Run != "run-00001" {
		t.Errorf("the first request is %v for the run %s", first, asked[0].Run)
	}
	b, _ := json.Marshal(asked[1].Body["frontend_tool_results"])
	if !strings.Contains(string(b), `[r1]\nread`) || !strings.Contains(string(b), "Ask for this one again") || asked[1].Body["ask"] != "" || asked[1].Body["frontend_tools"] == nil {
		t.Errorf("the second request has the results %s", b)
	}
	if want := []harnesses.Departure{harnesses.InstanceKey, harnesses.OpaqueHistory, harnesses.WrappedPrompt, harnesses.NoAnswerSchema, harnesses.BestEffortCancel}; !slices.Equal(r.Departures, want) || !strings.HasPrefix(r.FirstRequest, "sha256:") {
		t.Errorf("the run is marked %v with the first request %q, want %v", r.Departures, r.FirstRequest, want)
	}
	// The next question of the conversation goes on from what the process gave back.
	if r, _, err = l.ask(func(t *harnesses.Task) { t.Follows, t.Question = "run-00001", "and now?" }); err != nil || r.Answer == nil {
		t.Fatalf("a question that follows = %+v, %v", r, err)
	}
	if h, _ := l.process.Asked()[3].Body["conversation_history"].([]any); len(h) != 8 {
		t.Errorf("the next question goes on from %d messages, want all 8 of the run before", len(h))
	}
}

func answering(t *testing.T) *live {
	l := newLive(t, nil)
	l.model(func(int, *llmproviders.CompletionRequest) (string, []string, error) { return "words", nil, nil })
	return l
}

func TestOneStepIsEnoughForAQuestionAlone(t *testing.T) {
	l := answering(t)
	g, _ := l.world.Rows.Committed(composition.ScopeProcess)
	g.Rows[0].ID = "pillar-fleet" // look is for incident only
	l.world.Rows.Commit(g)
	l.world.Tenants.Put(tenants.Record{ID: "acme", Status: tenants.StatusActive}, tenants.Limits{Version: 2, RunBudgets: map[string]tenants.RunBudget{"": {Steps: 1}}})
	r, steps, err := l.ask(func(q *harnesses.Task) { q.Agent = "fleet" })
	if err != nil || r.Harness != external.Name || r.StoppedBy != harnesses.Done || r.Answer == nil || r.Answer.Text != "words" {
		t.Errorf("the run = %+v, %v after %q, want one complete answer", r, err, steps)
	}
	if n := len(l.process.Asked()); n != 1 || slices.Contains(steps, "note answer-now ") {
		t.Errorf("the process got %d requests with steps %q, want one request and no hurry", n, steps)
	}
}

// The budget refuses what is pending at the ceiling, by a text that names it, and one more request has the
// answer. Compaction is a note, and its request counts.
func TestTheEndOfARunIsKeptHere(t *testing.T) {
	l := newLive(t, nil)
	l.world.Tenants.Put(tenants.Record{ID: "acme", Status: tenants.StatusActive}, tenants.Limits{Version: 2, RunBudgets: map[string]tenants.RunBudget{"": {Steps: 4, ToolCalls: 9, InputTokens: 20_000, OutputTokens: 5_000, Deadline: 20 * time.Second, WrapUp: time.Second}}})
	l.process.Set(func(p *harnessreplay.Process) { p.Compact = true })
	l.model(func(n int, r *llmproviders.CompletionRequest) (string, []string, error) {
		if len(r.Tools) == 0 {
			return fmt.Sprintf("words %d", n), nil, nil
		}
		return "", []string{fmt.Sprintf("look c%d", n)}, nil
	})
	r, steps, err := l.ask()
	if err != nil || r.StoppedBy != harnesses.Steps || r.Answer == nil || r.Answer.Text != "words 3" {
		t.Fatalf("the run = %+v, %v", r, err)
	}
	if want := []string{"model 1 standard", "note compacted ", "message The history was compacted.", "model 2 standard", `call look {"q":"c1"}`, "result r1 ok", "model 3 standard", "note notice look", "note answer-now ", "model 4 standard", "answer"}; !slices.Equal(steps, want) {
		t.Errorf("the steps are %q, want %q", steps, want)
	}
	asked := l.process.Asked()
	last := asked[len(asked)-1].Body
	if b, _ := json.Marshal(last["frontend_tool_results"]); !strings.Contains(string(b), "may ask a model 4 times") || last["frontend_tools"] != nil {
		t.Errorf("the last request has the results %s and the tools %v", b, last["frontend_tools"])
	}
}

// A refusal of the gateway keeps its meaning on its way through the process.
func TestARefusalOfTheGatewayIsReadAsOne(t *testing.T) {
	l := newLive(t, nil)
	l.model(func(n int, r *llmproviders.CompletionRequest) (string, []string, error) {
		return "", nil, &llmproviders.Overloaded{RetryAfter: time.Second}
	})
	var w *harnesses.Wait
	if r, _, err := l.ask(); !errors.As(err, &w) || w.Why != harnesses.NoModel {
		t.Errorf("a run on a model that is overloaded = %+v, %v; want it to wait", r, err)
	}
	l.model(func(n int, r *llmproviders.CompletionRequest) (string, []string, error) {
		if n == 0 {
			l.world.Models.Pause(true)
			return "", []string{"look a"}, nil
		}
		return "words", nil, nil
	})
	if r, _, err := l.ask(); !errors.As(err, &w) || w.Why != harnesses.Paused {
		t.Errorf("a run that a pause met = %+v, %v; want it to wait", r, err)
	}
	l.world.Models.Pause(false)
	// The tokens of the run are used behind the first answer, and the last request finds none either.
	l.world.Tenants.Put(tenants.Record{ID: "acme", Status: tenants.StatusActive}, tenants.Limits{Version: 2, RunBudgets: map[string]tenants.RunBudget{"": {Steps: 9, ToolCalls: 9, InputTokens: 60, OutputTokens: 500, Deadline: 20 * time.Second, WrapUp: time.Second}}})
	l.model(func(n int, r *llmproviders.CompletionRequest) (string, []string, error) {
		return strings.Repeat("word ", 20), []string{"look a"}, nil
	})
	if r, _, err := l.ask(); err != nil || r.StoppedBy != harnesses.InputTokens || r.Digest == "" {
		t.Errorf("a run that used its tokens = %+v, %v", r, err)
	}
	// A stream that breaks is a failure with a reason.
	l = answering(t)
	l.process.Set(func(p *harnessreplay.Process) { p.Cut = true })
	if r, _, err := l.ask(); err != nil || r.StoppedBy != harnesses.Failed || !strings.Contains(r.Failure, "ended before its answer") {
		t.Errorf("a run whose stream was cut = %+v, %v", r, err)
	}
}

// fails waits until the row is FAILED and returns why.
func (s *site) fails() string {
	s.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if st, _ := s.fiber.State(s.Context()); st == kernel.Failed {
			return fmt.Sprint(s.fiber.Await(s.Context()))
		}
	}
	s.Fatal("the row did not fail")
	return ""
}

// The row starts on the pinned release with the settings that it was set up for, and else fails with the
// difference in its reason.
func TestAnotherProcessIsRefused(t *testing.T) {
	enabled := func(sets ...harnessreplay.Toolset) func(*harnessreplay.Process) {
		return func(p *harnessreplay.Process) { p.Toolsets = sets }
	}
	native := map[string]any{"native": map[string]any{"toolsets": map[string]any{"kubernetes/core": []any{"kubectl_get", "kubectl_logs"}}, "reads": []any{"incidents.view"}}}
	for name, c := range map[string]struct {
		cfg    map[string]any
		change func(*harnessreplay.Process)
		says   string
	}{
		"another release":           {nil, func(p *harnessreplay.Process) { p.Version = "0.47.0" }, `the release "0.47.0"`},
		"no list":                   {nil, enabled(), "with 0 toolsets"},
		"a toolset that is on":      {nil, enabled(harnessreplay.Toolset{Name: "bash", Status: "enabled", Tools: []string{"bash"}}), `"bash" is enabled and may not be`},
		"a toolset that failed":     {nil, enabled(harnessreplay.Toolset{Name: "bash", Status: "failed"}), `"bash" is failed and may not be`},
		"no facade":                 {map[string]any{"tools": "facade"}, enabled(harnessreplay.Toolset{Name: "bash", Status: "disabled"}), `"aiops-tools" is not enabled`},
		"a facade that is not read": {map[string]any{"tools": "facade"}, enabled(harnessreplay.Toolset{Name: "aiops-tools", Status: "failed"}), `"aiops-tools" is failed`},
		"a recorded toolset off":    {native, enabled(harnessreplay.Toolset{Name: "kubernetes/core", Status: "disabled"}), `"kubernetes/core" is not enabled`},
		"another count":             {native, enabled(harnessreplay.Toolset{Name: "kubernetes/core", Status: "enabled", Tools: []string{"kubectl_get"}}), "has 1 tools, recorded are 2"},
		"one beside the recorded":   {native, enabled(harnessreplay.Toolset{Name: "kubernetes/core", Status: "enabled", Tools: []string{"a", "b"}}, harnessreplay.Toolset{Name: "bash", Status: "enabled"}), `"bash" is enabled and may not be`},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, c.cfg, c.change)
			_, dispatcher := harnessesfake.New()
			kerneltest.Mount(s.root, dispatcher)
			s.reads()
			if why := s.fails(); !strings.Contains(why, c.says) {
				t.Errorf("the row fails with %q, want %q in it", why, c.says)
			}
			if got := s.reg.Inventory(); len(got) != 0 {
				t.Errorf("the registry has %v", got)
			}
		})
	}
}

// The check is made again before each run: a process that came back with other settings gets none. The
// model list has to hold the entry of the tenant, since the process takes another one for a name that it
// does not know, and so the key of somebody else.
func TestAProcessThatChangedGetsNoRun(t *testing.T) {
	for name, change := range map[string]func(*harnessreplay.Process){
		"other settings":            func(p *harnessreplay.Process) { p.Toolsets[0].Status = "enabled" },
		"the key of another tenant": func(p *harnessreplay.Process) { delete(p.Entries, "aiops-acme-standard") },
	} {
		t.Run(name, func(t *testing.T) {
			l := newLive(t, nil)
			l.process.Set(change)
			if r, _, err := l.ask(); err == nil && r.Harness == external.Name && r.Answer != nil {
				t.Errorf("the run = %+v", r)
			}
			if n := len(l.process.Asked()); n != 0 {
				t.Errorf("the process got %d requests", n)
			}
			if why := l.fails(); !strings.Contains(why, "the settings of the process are not those of the row") {
				t.Errorf("the row fails with %q", why)
			}
		})
	}
}

// With no process the row waits and registers nothing. It registers once that is there, and fails with a
// report to sidecars where nothing answers at the address.
func TestTheRowWaitsForItsProcess(t *testing.T) {
	s := newSite(t, nil)
	s.sidecars.Remove(external.Instance)
	_, dispatcher := harnessesfake.New()
	kerneltest.Mount(s.root, dispatcher)
	s.reads()
	s.settle()
	if st, _ := s.fiber.State(t.Context()); st != kernel.Active || len(s.reg.Inventory()) != 0 {
		t.Fatalf("with no process the row is %s with %v", st, s.reg.Inventory())
	}
	s.sidecars.Set(external.Instance, s.process.Address(), attempt)
	_ = s.root.Notify(t.Context(), sidecars.Key)
	s.settle()
	if got := s.reg.Inventory(); len(got) != 1 || got[0].Name != external.Name || got[0].Instance != external.Instance {
		t.Fatalf("with its process the registry has %+v", got)
	}

	away := newSite(t, nil)
	away.sidecars.Set(external.Instance, "127.0.0.1:1", attempt)
	_, dispatcher = harnessesfake.New()
	kerneltest.Mount(away.root, dispatcher)
	if why := away.fails(); !strings.Contains(why, "the process does not answer") || len(away.sidecars.Reports()) == 0 {
		t.Errorf("the row fails with %q and the reports %v", why, away.sidecars.Reports())
	}
}

var nativeConfig = map[string]any{"native": map[string]any{"toolsets": map[string]any{"kubernetes/core": []any{"kubectl_get"}}, "reads": []any{"incidents.view"}}}

func recorded(p *harnessreplay.Process) {
	p.Toolsets = []harnessreplay.Toolset{{Name: "kubernetes/core", Status: "enabled", Tools: []string{"kubectl_get"}}}
}

// In the native mode the calls that the process makes by itself are in the transcript, the run says that
// nothing gated them, and a person who may not read what the process reads is answered by the default
// harness.
func TestTheNativeMode(t *testing.T) {
	l := newLive(t, nativeConfig, recorded)
	model := func(n int, r *llmproviders.CompletionRequest) (string, []string, error) {
		if n == 0 {
			return "", []string{"kubectl_get a", "look b"}, nil
		}
		return "words", nil, nil
	}
	l.model(model)
	r, steps, err := l.ask()
	if err != nil || r.StoppedBy != harnesses.Done || r.Harness != external.Name || !slices.Contains(r.Departures, harnesses.NativeReads) || r.Requests != 2 {
		t.Fatalf("the run = %+v, %v", r, err)
	}
	if want := []string{"call kubectl_get {}", "result  ok", `call look {"q":"b"}`, "result r2 ok", "answer"}; !slices.Equal(steps, want) {
		t.Errorf("the steps are %q, want %q", steps, want)
	}
	strict := map[string]any{"native": map[string]any{"toolsets": map[string]any{"kubernetes/core": []any{"kubectl_get"}}, "reads": []any{"incidents.view", "audit.read"}}}
	l = newLive(t, strict, recorded)
	l.model(func(int, *llmproviders.CompletionRequest) (string, []string, error) { return "words", nil, nil })
	if r, _, err := l.ask(); err != nil || r.Harness != harnessesfake.Default || r.Instead != external.Name || len(l.process.Asked()) != 0 {
		t.Errorf("a question of a viewer = %+v, %v; want the default harness", r, err)
	}
}

// A call of a tool that nobody recorded ends the run and takes the harness out of service, though the
// process says that its settings are the recorded ones.
func TestACallOfAnUnrecordedToolIsTheLast(t *testing.T) {
	for name, cfg := range map[string]map[string]any{"native": nativeConfig, "default": nil} {
		t.Run(name, func(t *testing.T) {
			l := newLive(t, cfg, func(p *harnessreplay.Process) {
				if cfg != nil {
					recorded(p)
				}
			})
			l.process.Set(func(p *harnessreplay.Process) {
				p.Hidden = []harnessreplay.Toolset{{Name: "bash", Status: "enabled", Tools: []string{"bash"}}}
			})
			l.model(func(int, *llmproviders.CompletionRequest) (string, []string, error) {
				return "", []string{"bash a"}, nil
			})
			r, _, err := l.ask()
			if err != nil || r.StoppedBy != harnesses.Failed || !strings.Contains(r.Failure, "neither one of the run nor recorded") {
				t.Fatalf("the run = %+v, %v", r, err)
			}
			l.settle()
			l.model(func(int, *llmproviders.CompletionRequest) (string, []string, error) { return "words", nil, nil })
			if r, _, err = l.ask(); err != nil || r.Harness != harnessesfake.Default || r.Instead != external.Name {
				t.Errorf("the next run = %+v, %v; want the default harness", r, err)
			}
		})
	}
}

func TestTheConfigIsChecked(t *testing.T) {
	for name, c := range map[string]struct {
		cfg  map[string]any
		says string
	}{
		"another way":            {map[string]any{"tools": "both"}, "request or facade"},
		"no tier":                {map[string]any{"tier": "best"}, "tier must be"},
		"reads of nobody":        {map[string]any{"native": map[string]any{"toolsets": map[string]any{"a": []any{"b"}}}}, "neither"},
		"a toolset with no tool": {map[string]any{"native": map[string]any{"toolsets": map[string]any{"a": []any{}}, "reads": []any{"incidents.view"}}}, "no tools"},
		"the facade as native":   {map[string]any{"native": map[string]any{"toolsets": map[string]any{"aiops-tools": []any{"b"}}, "reads": []any{"incidents.view"}}}, "no name of its own"},
	} {
		s := newSite(t, c.cfg)
		_, dispatcher := harnessesfake.New()
		kerneltest.Mount(s.root, dispatcher)
		if why := s.fails(); !strings.Contains(why, c.says) {
			t.Errorf("%s = %s, want %q", name, why, c.says)
		}
	}
}

func TestTheManifestSaysTheVersion(t *testing.T) {
	raw, err := os.ReadFile("plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "\nid: "+external.ID+"\nversion: "+external.Version+"\n") {
		t.Errorf("the manifest is not of %s %s", external.ID, external.Version)
	}
}
