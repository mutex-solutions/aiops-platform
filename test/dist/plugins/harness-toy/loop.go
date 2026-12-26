// SPDX-License-Identifier: Apache-2.0

package harnesstoy

import (
	"context"
	"encoding/json"
	"errors"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
)

// loop asks the model, makes the calls that it asks for and ends with an answer. Whatever cuts it short
// ends in one more request with no tools.
type loop struct{}

func (loop) Describe() *harnesses.Descriptor {
	return &harnesses.Descriptor{ID: ID, Version: "0.1.0", Kinds: harnesses.Kinds()}
}

func (loop) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	messages := []llmproviders.Message{{Role: llmproviders.System, Text: req.Persona + "\n\n" + req.Rules}}
	for _, t := range req.History.Turns {
		messages = append(messages, llmproviders.Message{Role: llmproviders.User, Text: harnesses.Text(t.FirstMessage)}, llmproviders.Message{Role: llmproviders.Assistant, Text: t.Answer})
	}
	messages = append(messages, llmproviders.Message{Role: llmproviders.User, Text: harnesses.Text(req.FirstMessage)})
	var offered []llmproviders.ToolSpec
	for _, t := range req.Tools.Specs() {
		offered = append(offered, llmproviders.ToolSpec{Name: t.Name, Description: t.Description, Params: t.Params})
	}
	send := func(s harnesses.Step) error { s.Run = req.Run.ID; return out.Send(&s) }
	asked := 0
	ask := func(ctx context.Context, r *llm.Request) (*llmproviders.Message, error) {
		all := &llmproviders.Collector{}
		if err := req.Model.Stream(ctx, req.Tiers.Lowest, r, all); err != nil {
			return nil, err
		}
		got, err := all.Response()
		if err != nil {
			return nil, err
		}
		asked++
		return &got.Message, send(harnesses.Step{ModelCall: &harnesses.ModelCall{Request: asked, Tier: req.Tiers.Lowest, Usage: got.Usage}})
	}
	last := func(by harnesses.StoppedBy) error {
		m, err := ask(ctx, &llm.Request{Messages: messages, Answer: req.Answer})
		if err != nil {
			return err
		}
		a := &harnesses.Answer{Text: m.Text, StoppedBy: by}
		if req.Answer != nil && json.Valid([]byte(m.Text)) {
			a.JSON = json.RawMessage(m.Text)
		}
		return send(harnesses.Step{Answer: a})
	}
	soon, cancel := context.WithTimeout(ctx, req.Budget.Deadline-req.Budget.WrapUp)
	defer cancel()
	for made := 0; ; {
		if made >= req.Budget.ToolCalls {
			return last(harnesses.ToolCalls)
		}
		if asked >= req.Budget.Steps-1 {
			return last(harnesses.Steps)
		}
		m, err := ask(soon, &llm.Request{Messages: messages, Tools: offered})
		_, capped := errors.AsType[*llm.Cap](err)
		switch {
		case err != nil && ctx.Err() == nil && soon.Err() != nil:
			return last(harnesses.Deadline)
		case capped:
			return last(harnesses.Done) // the view knows which cap it was
		case err != nil:
			return err
		case len(m.ToolCalls) == 0 && req.Answer == nil:
			return send(harnesses.Step{Answer: &harnesses.Answer{Text: m.Text, StoppedBy: harnesses.Done}})
		}
		messages = append(messages, *m)
		if len(m.ToolCalls) == 0 {
			return last(harnesses.Done)
		}
		for _, c := range m.ToolCalls {
			if err := send(harnesses.Step{ToolCall: &harnesses.ToolCall{ID: c.ID, Name: c.Name, Args: json.RawMessage(c.Arguments)}}); err != nil {
				return err
			}
			r, err := req.Tools.Invoke(ctx, &tools.InvokeRequest{ID: c.ID, Name: c.Name, Args: json.RawMessage(c.Arguments)})
			if err != nil {
				return err
			}
			if err := send(harnesses.Step{ToolResult: &harnesses.ToolResult{CallID: c.ID}}); err != nil {
				return err
			}
			messages, made = append(messages, llmproviders.Message{Role: llmproviders.Tool, ToolCallID: c.ID, Text: r.Body}), made+1
		}
	}
}
