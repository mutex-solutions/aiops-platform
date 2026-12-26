// SPDX-License-Identifier: Apache-2.0

package harnessnative_test

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	harnessnative "github.com/mutex-solutions/aiops-platform/plugins/harness-native"
	loopsuite "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0/conformance"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	harnessesfake "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The obligations half of the suite of harnesses.
func TestConformance(t *testing.T) { conformance.Run(t, MountHarnesses) }

// MountHarnesses is the mount that step 5 of plugin check looks up by its name.
func MountHarnesses(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(harnessnative.Plugin, nil)), root
}

// The suite of agentLoop on the loop itself, in runs that the dispatcher of the fakes plays.
func TestLoopConformance(t *testing.T) { loopsuite.Run(t, MountAgentloop) }

// MountAgentloop is as MountHarnesses.
func MountAgentloop(t *testing.T) (loopsuite.Subject, *kernel.Root) {
	s := newSite(t)
	return loopsuite.Subject{Fiber: s.fiber, Play: func(ctx context.Context, scene loopsuite.Scene) (*loopsuite.Ran, error) {
		s.pillar(scene.Loop)
		bodies := map[string]string{}
		for _, turn := range scene.Turns {
			for _, d := range turn {
				bodies[d.Tool+d.Args] = d.Body
			}
		}
		for _, name := range scene.Tools {
			s.tool(name, `{"type":"object","properties":{"q":{"type":"string"}}}`, func(_ context.Context, r *tools.InvokeRequest) (*tools.InvokeResult, error) {
				return &tools.InvokeResult{Body: bodies[r.Name+string(r.Args)]}, nil
			})
		}
		answer := func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			if turn >= len(scene.Turns) {
				return &llmproviders.Message{Text: "because"}, nil
			}
			m := &llmproviders.Message{}
			for i, d := range scene.Turns[turn] {
				m.ToolCalls = append(m.ToolCalls, llmproviders.ToolCall{ID: fmt.Sprintf("c-%d-%d", turn, i), Name: d.Tool, Arguments: d.Args})
			}
			return m, nil
		}
		s.script(answer)
		res, steps, err := s.ask(ctx, "why?")
		for err == nil && strings.Contains(res.Failure, "the guard makes no call") { // the breaker of the fakes, after three runs that failed
			time.Sleep(50 * time.Millisecond)
			s.script(answer)
			res, steps, err = s.ask(ctx, "why?")
		}
		if err != nil {
			return nil, err
		}
		out := &loopsuite.Ran{Failure: res.Failure, Steps: steps}
		for _, q := range s.requests() {
			offered := []string{}
			for _, o := range q.Tools {
				offered = append(offered, o.Name)
			}
			out.Offered = append(out.Offered, offered)
			out.Results, out.Said = nil, ""
			for _, m := range q.Messages {
				if m.Role == llmproviders.Tool {
					out.Results = append(out.Results, m.Text)
				} else {
					out.Said += m.Text + "\n"
				}
			}
		}
		return out, nil
	}}, s.root
}

// site is the harness behind the dispatcher of the fakes, with a model and tools that a test scripts.
type site struct {
	*testing.T
	*conformance.World
	root  *kernel.Root
	fiber *kernel.Fiber
	reg   harnesses.Registry
	tools map[string]*kernel.Fiber

	mu   sync.Mutex
	got  []*llmproviders.CompletionRequest
	cut  map[int]llmproviders.Finish // why the answer of a turn ended, where it is no usual reason
	runs int

	counts *llmproviders.Usage // what the model reports of each answer, nil for nothing
}

func newSite(t *testing.T) *site {
	t.Helper()
	root := kerneltest.New(t)
	s := &site{T: t, World: conformance.Around(t, root), root: root, tools: map[string]*kernel.Fiber{}, counts: &llmproviders.Usage{InputTokens: 10, OutputTokens: 5}}
	_, p := harnessesfake.NewOnSite()
	kerneltest.Mount(root, p)
	s.fiber = root.Context().Intercept(composition.Key, composition.RowInfo{ID: "harness-native"}).Plugin(harnessnative.Plugin, nil)
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.reg = harnesses.Key.Of(c); return nil }}))
	s.pillar("")
	kerneltest.Mount(root, listener("answer-keys", func(c *kernel.Context) {
		harnesses.FirstMessage.On(c, "answer", func(_ context.Context, _ *harnesses.First, next kernel.Next[[]harnesses.Block]) ([]harnesses.Block, error) {
			rest, err := next()
			return append([]harnesses.Block{{Stage: "answer", Name: "answer", Text: loopsuite.AnswerKeys}}, rest...), err
		})
	}, harnesses.FirstMessage.Use("answer")))
	return s
}

func listener(id string, on func(*kernel.Context), uses ...kernel.HookUse) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/" + id, Hooks: uses, Apply: func(c *kernel.Context, _ any) error { on(c); return nil }})
}

const (
	persona = "PERSONA"
	rules   = "RULES"
	checker = "test-checker"
)

// pillar commits the pillar incident with what it says of the loop, and with the checker of a test
// that has one.
func (s *site) pillar(loop string) {
	s.Helper()
	cfg := map[string]any{"persona": persona, "operatingRules": rules, "harness": harnessnative.Name, "kinds": map[string]any{"ask": map[string]any{}, "investigate": map[string]any{"answer": checker}}}
	if loop != "" {
		var v map[string]any
		if err := json.Unmarshal([]byte(loop), &v); err != nil {
			s.Fatal(err)
		}
		cfg["loop"] = v
	}
	s.Rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: harnesses.PillarRow("incident"), Plugin: "core:group", State: kernel.Active, Config: cfg},
		{ID: checker, Plugin: "test/checker", State: kernel.Active}}})
}

// schema has the runs of the kind investigate want an answer of it.
func (s *site) schema(schema string) {
	s.Helper()
	p := listener("checker", func(c *kernel.Context) {
		harnesses.RunAnswer.On(c, kernel.DefaultStage, func(_ context.Context, x *harnesses.Check, next kernel.Next[*harnesses.Checked]) (*harnesses.Checked, error) {
			got, err := next()
			if err == nil && harnesses.Names(c, x.By) {
				got.Spec = json.RawMessage(schema)
			}
			return got, err
		})
	}, harnesses.RunAnswer.Use(kernel.DefaultStage))
	if err := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: checker}).Plugin(p, nil).Await(s.Context()); err != nil {
		s.Fatal(err)
	}
}

type tool struct {
	spec tools.ToolSpec
	do   func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error)
}

func (t tool) Describe(context.Context) (*tools.ToolSpec, error) { return &t.spec, nil }
func (t tool) Invoke(ctx context.Context, r *tools.InvokeRequest) (*tools.InvokeResult, error) {
	return t.do(ctx, r)
}

// tool registers a tool of the pillar, in the place of the one that had its name.
func (s *site) tool(name, params string, do func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error)) {
	s.Helper()
	p := kernel.Define(kernel.Plugin{ID: "test/" + name, Inject: []kernel.Dep{kernel.Need(tools.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return tools.Key.Of(c).Register(c, name, tools.Options{Pillars: []string{"incident"}}, tool{tools.ToolSpec{Name: name, Description: "DESCRIBED " + name, Effects: tools.Read, Params: json.RawMessage(params)}, do})
	}})
	if was := s.tools[name]; was != nil {
		if err := was.Dispose(s.Context()); err != nil {
			s.Fatal(err)
		}
		_ = was.Await(s.Context())
	}
	s.tools[name] = s.root.Plugin(p, nil)
	if err := s.tools[name].Await(s.Context()); err != nil {
		s.Fatal(err)
	}
}

// script has the model answer by turn, from 0, and forgets the requests until now.
func (s *site) script(answer func(ctx context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error)) {
	s.mu.Lock()
	s.got, s.cut = nil, nil
	s.mu.Unlock()
	s.Models.Answer(func(ctx context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		s.mu.Lock()
		turn := len(s.got)
		s.got = append(s.got, r)
		cut := s.cut[turn]
		s.mu.Unlock()
		m, err := answer(ctx, turn, r)
		if err != nil {
			return err
		}
		k := &llmproviders.Chunk{Model: r.Model, Text: m.Text, Finish: llmproviders.FinishStop, Usage: s.counts}
		for i, c := range m.ToolCalls {
			k.Finish = llmproviders.FinishToolCalls
			k.ToolCalls = append(k.ToolCalls, llmproviders.ToolCallChunk{Index: i, ID: c.ID, Name: c.Name, Arguments: c.Arguments})
		}
		k.Finish = cmp.Or(cut, k.Finish)
		return out.Send(k)
	})
}

func (s *site) requests() []*llmproviders.CompletionRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.got)
}

// ask dispatches a question and returns its end with its steps.
func (s *site) ask(ctx context.Context, question string) (*harnesses.Result, []*harnesses.Step, error) {
	return s.dispatch(ctx, &harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Question: question})
}

func (s *site) dispatch(ctx context.Context, t *harnesses.Task) (*harnesses.Result, []*harnesses.Step, error) {
	s.runs++
	t.Run, t.Actor = fmt.Sprintf("test-run-%d", s.runs), conformance.Alice
	r, err := s.reg.Dispatch(ctx, t)
	if err != nil {
		return nil, nil, err
	}
	var steps []*harnesses.Step
	_, err = s.reg.Follow(ctx, t.Run, 0, func(w *harnesses.Written) error { steps = append(steps, &w.Step); return nil })
	return r, steps, err
}

// ran is ask as the tenant acme for a run that has to answer.
func (s *site) ran(t *harnesses.Task) (*harnesses.Result, []*harnesses.Step) {
	s.Helper()
	r, steps, err := s.dispatch(tenantsfake.As(s.Context(), "acme"), t)
	if err != nil || r.Answer == nil {
		s.Fatalf("the run = %+v, %v; want an answer", r, err)
	}
	return r, steps
}

func question(text string) *harnesses.Task {
	return &harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Question: text}
}

func incident() *harnesses.Task {
	return &harnesses.Task{Kind: harnesses.Investigate, Agent: "incident", Subject: "incident:1"}
}

func said(m string) *llmproviders.Message { return &llmproviders.Message{Text: m} }

func calls(names ...string) *llmproviders.Message {
	m := &llmproviders.Message{}
	for i, n := range names {
		name, args, _ := strings.Cut(n, " ")
		m.ToolCalls = append(m.ToolCalls, llmproviders.ToolCall{ID: fmt.Sprint("c", i), Name: name, Arguments: args})
	}
	return m
}
