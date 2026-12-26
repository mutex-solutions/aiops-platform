// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
)

// Loop is the smallest harness that keeps the contract: it asks the model, makes the calls that the
// model asks for one after another, and ends with an answer. It has no judgement and no text of its
// own but one line.
type Loop struct{ Is harnesses.Descriptor }

// NewLoop returns a loop for both kinds.
func NewLoop() Loop {
	return Loop{harnesses.Descriptor{ID: "aiops/fake-loop", Version: "0.1.0", Kinds: harnesses.Kinds()}}
}

// Describe implements harnesses.Harness.
func (l Loop) Describe() *harnesses.Descriptor {
	is := l.Is
	is.Kinds, is.Departures = slices.Clone(is.Kinds), slices.Clone(is.Departures)
	return &is
}

// LastWords is what the loop adds to the last request, which offers no tools.
const LastWords = "Answer now with what is known."

// Run implements harnesses.Harness.
func (l Loop) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	messages := []llmproviders.Message{}
	if system := strings.TrimSpace(req.Persona + "\n\n" + req.Rules); system != "" {
		messages = append(messages, llmproviders.Message{Role: llmproviders.System, Text: system})
	}
	for _, t := range req.History.Turns {
		messages = append(messages, llmproviders.Message{Role: llmproviders.User, Text: harnesses.Text(t.FirstMessage)}, llmproviders.Message{Role: llmproviders.Assistant, Text: t.Answer})
	}
	messages = append(messages, llmproviders.Message{Role: llmproviders.User, Text: harnesses.Text(req.FirstMessage)})
	var offered []llmproviders.ToolSpec
	for _, t := range req.Tools.Specs() {
		offered = append(offered, llmproviders.ToolSpec{Name: t.Name, Description: t.Description, Params: t.Params})
	}
	send := func(s harnesses.Step) error { s.Run = req.Run.ID; return out.Send(&s) }
	started, asked := time.Now(), 0
	ask := func(ctx context.Context, r *llm.Request) (*llmproviders.CompletionResponse, error) {
		at, all := time.Now(), &llmproviders.Collector{}
		if err := req.Model.Stream(ctx, req.Tiers.Lowest, r, all); err != nil {
			return nil, err
		}
		got, err := all.Response()
		if err != nil {
			return nil, err
		}
		asked++
		return got, send(harnesses.Step{ModelCall: &harnesses.ModelCall{Request: asked, Tier: req.Tiers.Lowest, Usage: got.Usage, Took: time.Since(at)}})
	}
	last := func(by harnesses.StoppedBy) error {
		if err := send(harnesses.Step{Note: &harnesses.Note{Kind: harnesses.AnswerNow, By: l.Is.ID, Text: LastWords}}); err != nil {
			return err
		}
		got, err := ask(ctx, &llm.Request{Messages: append(slices.Clone(messages), llmproviders.Message{Role: llmproviders.User, Text: LastWords}), Answer: req.Answer})
		if err != nil {
			return err
		}
		return send(harnesses.Step{Answer: answer(got.Message.Text, req.Answer != nil, by)})
	}
	// At the wrap-up a request or read in flight is given up for the last request.
	end := started.Add(req.Budget.Deadline)
	if at, ok := ctx.Deadline(); ok && at.Before(end) {
		end = at
	}
	soon, cancel := context.WithDeadline(ctx, end.Add(-req.Budget.WrapUp))
	defer cancel()
	for made := 0; ; {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case soon.Err() != nil:
			return last(harnesses.Deadline)
		case made >= req.Budget.ToolCalls:
			return last(harnesses.ToolCalls)
		case len(offered) == 0 && req.Answer != nil || asked >= req.Budget.Steps-1:
			return last(map[bool]harnesses.StoppedBy{true: harnesses.Done, false: harnesses.Steps}[len(offered) == 0])
		}
		got, err := ask(soon, &llm.Request{Messages: messages, Tools: offered})
		var c *llm.Cap
		var b *llm.Budget
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case soon.Err() != nil:
			return last(harnesses.Deadline)
		case errors.As(err, &c):
			return last(harnesses.Done) // the view knows which cap it was
		case errors.As(err, &b):
			return last(harnesses.Budgeted)
		case err != nil:
			return err
		}
		if len(got.Message.ToolCalls) == 0 {
			if req.Answer != nil && !json.Valid([]byte(got.Message.Text)) {
				messages = append(messages, got.Message)
				return last(harnesses.Done)
			}
			return send(harnesses.Step{Answer: answer(got.Message.Text, req.Answer != nil, harnesses.Done)})
		}
		messages = append(messages, got.Message)
		for _, call := range got.Message.ToolCalls {
			made++
			args := json.RawMessage(cmp.Or(call.Arguments, "{}"))
			reply := llmproviders.Message{Role: llmproviders.Tool, ToolCallID: call.ID}
			switch {
			case ctx.Err() != nil:
				return ctx.Err()
			case soon.Err() != nil:
				reply.Text = tools.Answer(nil, context.DeadlineExceeded).Body
				messages = append(messages, reply)
				continue
			case made > req.Budget.ToolCalls:
				reply.Text = "Not called: the run has used all its calls."
			case !json.Valid(args) || !strings.HasPrefix(strings.TrimSpace(string(args)), "{"):
				reply.Text = "The arguments are no JSON object."
			}
			if reply.Text != "" {
				if err := send(harnesses.Step{Note: &harnesses.Note{Kind: harnesses.Notice, By: l.Is.ID, Tool: call.Name, Text: reply.Text}}); err != nil {
					return err
				}
				messages = append(messages, reply)
				continue
			}
			if err := send(harnesses.Step{ToolCall: &harnesses.ToolCall{ID: call.ID, Name: call.Name, Args: args}}); err != nil {
				return err
			}
			step := &harnesses.ToolResult{CallID: call.ID}
			var r *tools.InvokeResult
			err := soon.Err()
			if err == nil {
				r, err = req.Tools.Invoke(soon, &tools.InvokeRequest{ID: call.ID, Name: call.Name, Args: args})
			}
			if err != nil && ctx.Err() == nil && soon.Err() != nil {
				r = tools.Answer(nil, context.DeadlineExceeded)
				step.Status, step.Seen = r.Status, r.Body
			} else if err != nil {
				return fmt.Errorf("the call of %s: %w", call.Name, err)
			}
			if err := send(harnesses.Step{ToolResult: step}); err != nil {
				return err
			}
			reply.Text = r.Body
			messages = append(messages, reply)
		}
	}
}

func answer(text string, asked bool, by harnesses.StoppedBy) *harnesses.Answer {
	a := &harnesses.Answer{Text: text, StoppedBy: by}
	if asked && json.Valid([]byte(text)) && strings.HasPrefix(strings.TrimSpace(text), "{") {
		a.JSON = json.RawMessage(text)
	}
	return a
}
