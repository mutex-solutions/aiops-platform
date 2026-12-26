// SPDX-License-Identifier: Apache-2.0

// Package fake is the scripted driver of the agentloop definition (07-c4-plugin-sdk.md section 8.1):
// it takes a run over again from its steps, as a transcript has them, and asks the listeners of both
// hooks at each one as the loop does, by the same Course. It asks no model and calls no tool. The
// package imports the standard library, sdk/kernel and definitions only.
package fake

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// By is the name of the driver in the notes on what the loop does itself.
const By = "driver"

// Fake holds the hooks of the running activation of its plugin.
type Fake struct {
	mu    sync.Mutex
	act   *kernel.Context
	hooks agentloop.Hooks
}

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the driver and the plugin that provides agentLoop.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/agentloop-fake", Provides: []kernel.AnyKey{agentloop.Key},
		Apply: func(c *kernel.Context, _ any) error {
			f.mu.Lock()
			f.act, f.hooks = c, agentloop.Bind(c)
			f.mu.Unlock()
			return agentloop.Key.Provide(c, struct{}{})
		}})
}

// Script is a run to take over again. What it leaves empty has a value: a run of the pillar incident
// with the initial caps of its kind, and a model with a context of 100,000 tokens.
type Script struct {
	agentloop.Of
	Tools    []string // that the run is offered
	First    []harnesses.Block
	Bytes    int64 // HistoryView.Bytes
	Audience []kernel.Audience
	// Steps is the transcript. Turn makes the steps of one answer.
	Steps []*harnesses.Step
}

// Did is a call of a transcript and what came of it.
type Did struct {
	Tool, Args string
	Status     tools.Status // "" for ok
	Body       string
	Reference  *tools.Reference
}

// Turn returns the steps of one request to the model, whose answer asked for calls, and which used so
// many tokens. The ids of the results begin at from.
func Turn(from int, used llmproviders.Usage, calls ...Did) []*harnesses.Step {
	out := []*harnesses.Step{{ModelCall: &harnesses.ModelCall{Usage: &used}}}
	for i, c := range calls {
		id := fmt.Sprintf("r%d", from+i)
		out = append(out, &harnesses.Step{ToolCall: &harnesses.ToolCall{ID: "call-" + id, Name: c.Tool, Args: json.RawMessage(cmp.Or(c.Args, "{}")), Result: id}},
			&harnesses.Step{ToolResult: &harnesses.ToolResult{CallID: "call-" + id, Result: id, Tool: c.Tool, Status: cmp.Or(c.Status, tools.OK), Body: "[" + id + "]\n" + c.Body, Reference: c.Reference}})
	}
	return out
}

// Turns is Turn for one answer after another, each with ten tokens in and one out.
func Turns(answers ...[]Did) (out []*harnesses.Step) {
	from := 1
	for _, calls := range answers {
		out = append(out, Turn(from, llmproviders.Usage{InputTokens: 10, OutputTokens: 1}, calls...)...)
		from += len(calls)
	}
	return out
}

// Played is what the listeners made of a run.
type Played struct {
	// Plans are the plans of the requests, each as the listeners left it. The last one is that of the
	// request behind the transcript, or of the one that is the last of the run.
	Plans []*agentloop.Plan
	Steps []*harnesses.Step // the results as the loop writes them, and its notes
}

// Notes returns the notes of a kind.
func (p *Played) Notes(kind harnesses.NoteKind) (out []harnesses.Note) {
	for _, s := range p.Steps {
		if s.Note != nil && s.Note.Kind == kind {
			out = append(out, *s.Note)
		}
	}
	return out
}

// Last returns the last plan.
func (p *Played) Last() *agentloop.Plan { return p.Plans[len(p.Plans)-1] }

// Play takes a run over again, until its transcript ends or a listener has the loop end it. A call of
// a tool that a listener has withdrawn by then is one that the loop refuses. The error is that of a
// listener, or kernel.ErrInactive.
func (f *Fake) Play(ctx context.Context, s Script) (*Played, error) {
	f.mu.Lock()
	act, hooks := f.act, f.hooks
	f.mu.Unlock()
	if act == nil {
		return nil, kernel.ErrInactive
	}
	leave, ok := act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	s.Run, s.Pillar, s.Kind = cmp.Or(s.Run, "run-of-the-driver"), cmp.Or(s.Pillar, "incident"), cmp.Or(s.Kind, harnesses.Investigate)
	set := s.Budget.RunBudget
	s.Budget = harnesses.BudgetOf(tenants.Limits{RunBudgets: map[string]tenants.RunBudget{"": set}}, s.Pillar, s.Kind)
	if s.Limits == (llm.Limits{}) {
		s.Limits = llm.Limits{Alias: "driver", ContextTokens: 100_000, OutputTokens: 8192}
	}
	out := &Played{}
	run, err := agentloop.NewCourse(By, hooks, s.Audience, agentloop.Plan{Of: s.Of, Tools: slices.Sorted(slices.Values(s.Tools)),
		History: agentloop.HistoryView{Bytes: s.Bytes, First: s.First}, Tier: llm.Standard, Tiers: harnesses.TierRange{Lowest: llm.Fast, Highest: llm.Deep}},
		func(step harnesses.Step) error { out.Steps = append(out.Steps, step.Clone()); return nil })
	if err != nil {
		return nil, err
	}
	ask := func() (last bool, err error) {
		if err := run.PreStep(ctx); err != nil {
			return false, err
		}
		out.Plans = append(out.Plans, run.Plan.Clone())
		return run.Last(), nil
	}
	for at := 0; at < len(s.Steps); {
		if s.Steps[at].ModelCall == nil {
			return nil, errors.New("agentloop fake: a transcript begins with a request to the model")
		}
		if last, err := ask(); err != nil || last {
			return out, err
		}
		end := at + 1
		for end < len(s.Steps) && s.Steps[end].ModelCall == nil {
			end++
		}
		if err := again(ctx, run, s.Steps[at].ModelCall.Usage, s.Steps[at+1:end]); err != nil {
			return out, err
		}
		at = end
	}
	_, err = ask()
	return out, err
}

// again gives the course one answer of the model and the results of its calls.
func again(ctx context.Context, run *agentloop.Course, used *llmproviders.Usage, steps []*harnesses.Step) error {
	var text string
	var calls []agentloop.Call
	results := map[string]*harnesses.ToolResult{}
	for _, s := range steps {
		switch {
		case s.Message != nil:
			text = s.Message.Text
		case s.ToolCall != nil:
			c := agentloop.Call{ID: s.ToolCall.ID, Tool: s.ToolCall.Name, Args: s.ToolCall.Args}
			if c.Refused = !slices.Contains(run.Plan.Tools, c.Tool); c.Refused {
				c.Seen = "no such tool is offered"
			}
			calls = append(calls, c)
		case s.ToolResult != nil:
			results[s.ToolResult.CallID] = s.ToolResult
		case s.Note != nil && s.Note.Kind == harnesses.Notice && s.Note.Tool != "": // a call that the loop did not make
			calls = append(calls, agentloop.Call{ID: fmt.Sprintf("refused-%d", len(calls)), Tool: s.Note.Tool, Args: json.RawMessage(`{}`), Refused: true, Seen: s.Note.Text})
		}
	}
	if used == nil {
		used = &llmproviders.Usage{}
	}
	if err := run.Answered(text, calls, used.InputTokens, used.OutputTokens); err != nil {
		return err
	}
	for i, c := range calls {
		if c.Refused {
			continue
		}
		r := results[c.ID]
		if r == nil {
			return fmt.Errorf("agentloop fake: the call %s of the transcript has no result", c.ID)
		}
		if err := run.Returned(ctx, i, &tools.InvokeResult{Status: r.Status, Body: r.Body, Reference: r.Reference}); err != nil {
			return err
		}
	}
	return nil
}

// Inventory lists nothing: the driver keeps nothing of a run.
func (f *Fake) Inventory() []string { return nil }

// Drive has every listener hear one run of the tenant of ctx, for the generated two-tenant test.
func (f *Fake) Drive(ctx context.Context) error {
	in, end := calllog.Entry(ctx)
	defer end()
	said := calllog.Text(ctx)
	same := Did{Tool: "look", Args: said, Status: tools.Timeout, Body: said}
	got, err := f.Play(in, Script{Tools: []string{"look", "read"}, First: []harnesses.Block{{Name: "question", Text: said}},
		Steps: Turns([]Did{same}, []Did{{Tool: "read", Args: said, Body: said}}, []Did{same}, []Did{{Tool: "read", Body: said}})})
	if err != nil {
		return err
	}
	b, err := json.Marshal(got.Steps)
	if err != nil {
		return err
	}
	return calllog.Check(ctx, "the loop", string(b))
}
