// SPDX-License-Identifier: Apache-2.0

// Package loop is the loop of example/harness-remote: it asks the model, makes the calls that the model
// asks for one after another, and ends with an answer. Before a cap or the deadline is reached it asks a
// last time, with no tools and with the schema of the answer.
package loop

import (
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

// LastWords stand at the end of the last request, the one text of this harness that a model sees.
const LastWords = "Answer now with what is known."

type harness struct{ is harnesses.Descriptor }

// New returns the harness, under the id and the version of its plugin.
func New(id, version string) harnesses.Harness {
	return harness{harnesses.Descriptor{ID: id, Version: version, Kinds: harnesses.Kinds()}}
}

func (h harness) Describe() *harnesses.Descriptor {
	is := h.is
	is.Kinds = slices.Clone(is.Kinds)
	return &is
}

// turn is one call of Run.
type turn struct {
	*harnesses.Request
	by       string
	out      harnesses.Sink
	messages []llmproviders.Message
	tools    []llmproviders.ToolSpec
	asked    int
}

func (h harness) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	t := &turn{Request: req, by: h.is.ID, out: out}
	if system := strings.TrimSpace(req.Persona + "\n\n" + req.Rules); system != "" {
		t.say(llmproviders.System, system)
	}
	for _, before := range req.History.Turns {
		t.say(llmproviders.User, harnesses.Text(before.FirstMessage))
		t.say(llmproviders.Assistant, before.Answer)
	}
	t.say(llmproviders.User, harnesses.Text(req.FirstMessage))
	for _, s := range req.Tools.Specs() {
		t.tools = append(t.tools, llmproviders.ToolSpec{Name: s.Name, Description: s.Description, Params: s.Params})
	}
	// Give up work in flight for the last request, even if the run began earlier.
	end := time.Now().Add(req.Budget.Deadline)
	if at, ok := ctx.Deadline(); ok && at.Before(end) {
		end = at
	}
	soon, cancel := context.WithDeadline(ctx, end.Add(-req.Budget.WrapUp))
	defer cancel()
	for made := 0; ; {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case workErr(soon, nil) != nil:
			return t.last(ctx, harnesses.Deadline)
		case made >= req.Budget.ToolCalls:
			return t.last(ctx, harnesses.ToolCalls)
		case t.asked >= req.Budget.Steps-1:
			return t.last(ctx, harnesses.Steps)
		case len(t.tools) == 0 && req.Answer != nil: // the schema goes with the last request, and this is that
			return t.last(ctx, harnesses.Done)
		}
		m, err := t.ask(soon, &llm.Request{Messages: t.messages, Tools: t.tools})
		_, capped := errors.AsType[*llm.Cap](err)
		_, spent := errors.AsType[*llm.Budget](err)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case workErr(soon, err) != nil:
			return t.last(ctx, harnesses.Deadline)
		case capped: // which of them the dispatcher knows
			return t.last(ctx, harnesses.Done)
		case spent:
			return t.last(ctx, harnesses.Budgeted)
		case err != nil:
			return fmt.Errorf("the model: %w", err)
		}
		t.messages = append(t.messages, *m)
		if len(m.ToolCalls) == 0 {
			if req.Answer != nil {
				return t.last(ctx, harnesses.Done)
			}
			return t.answer(m.Text, harnesses.Done)
		}
		for _, call := range m.ToolCalls {
			made++
			if err := t.call(ctx, soon, call, made); err != nil {
				return err
			}
		}
	}
}

// A callback can report the deadline before the local timer delivers cancellation.
func workErr(ctx context.Context, returned error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if returned != nil && !errors.Is(returned, context.DeadlineExceeded) {
		return nil
	}
	if at, ok := ctx.Deadline(); ok && !time.Now().Before(at) {
		return context.DeadlineExceeded
	}
	return nil
}

func (t *turn) say(who llmproviders.Role, text string) {
	t.messages = append(t.messages, llmproviders.Message{Role: who, Text: text})
}

func (t *turn) send(s harnesses.Step) error {
	s.Run = t.Request.Run.ID
	return t.out.Send(&s)
}

// ask makes one request and tells of it.
func (t *turn) ask(ctx context.Context, r *llm.Request) (*llmproviders.Message, error) {
	at, all := time.Now(), new(llmproviders.Collector)
	if err := t.Model.Stream(ctx, t.Tiers.Lowest, r, all); err != nil {
		return nil, err
	}
	got, err := all.Response()
	if err != nil {
		return nil, err
	}
	t.asked++
	return &got.Message, t.send(harnesses.Step{ModelCall: &harnesses.ModelCall{Request: t.asked, Tier: t.Tiers.Lowest, Usage: got.Usage, Took: time.Since(at)}})
}

func (t *turn) reply(id, text string) {
	t.messages = append(t.messages, llmproviders.Message{Role: llmproviders.Tool, ToolCallID: id, Text: text})
}

func (t *turn) refuse(c llmproviders.ToolCall, why string) error {
	t.reply(c.ID, why)
	return t.send(harnesses.Step{Note: &harnesses.Note{Kind: harnesses.Notice, By: t.by, Tool: c.Name, Text: why}})
}

// Every id needs a reply, even when the run cannot start another read.
// A refusal is a reply. Only a call with no answer ends the run.
func (t *turn) call(ctx, soon context.Context, c llmproviders.ToolCall, made int) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case workErr(soon, nil) != nil:
		t.reply(c.ID, tools.Answer(nil, context.DeadlineExceeded).Body)
		return nil
	case made > t.Budget.ToolCalls:
		return t.refuse(c, "Not called: the run has used all its calls.")
	}
	args := json.RawMessage(c.Arguments)
	if c.Arguments == "" {
		args = json.RawMessage("{}")
	}
	if !object(args) {
		return t.refuse(c, "The arguments are no JSON object.")
	}
	if err := t.send(harnesses.Step{ToolCall: &harnesses.ToolCall{ID: c.ID, Name: c.Name, Args: args}}); err != nil {
		return err
	}
	step := &harnesses.ToolResult{CallID: c.ID}
	var r *tools.InvokeResult
	err := workErr(soon, nil) // The announcement may have taken the time that was left.
	if err == nil {
		r, err = t.Tools.Invoke(soon, &tools.InvokeRequest{ID: c.ID, Name: c.Name, Args: args})
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil && workErr(soon, err) != nil:
		r = tools.Answer(nil, context.DeadlineExceeded)
		step.Status, step.Seen = r.Status, r.Body
	case err != nil:
		return fmt.Errorf("the tool %s: %w", c.Name, err)
	}
	t.reply(c.ID, r.Body)
	return t.send(harnesses.Step{ToolResult: step})
}

// last asks once more, with no tools, and ends the run with what comes.
func (t *turn) last(ctx context.Context, by harnesses.StoppedBy) error {
	if err := t.send(harnesses.Step{Note: &harnesses.Note{Kind: harnesses.AnswerNow, By: t.by, Text: LastWords}}); err != nil {
		return err
	}
	t.say(llmproviders.User, LastWords)
	m, err := t.ask(ctx, &llm.Request{Messages: t.messages, Answer: t.Answer})
	if err != nil {
		return fmt.Errorf("the last request: %w", err)
	}
	return t.answer(m.Text, by)
}

func (t *turn) answer(text string, by harnesses.StoppedBy) error {
	a := &harnesses.Answer{Text: text, StoppedBy: by}
	if t.Answer != nil && object([]byte(text)) {
		a.JSON = json.RawMessage(text)
	}
	return t.send(harnesses.Step{Answer: a})
}

func object(b []byte) bool {
	return json.Valid(b) && strings.HasPrefix(strings.TrimSpace(string(b)), "{")
}
