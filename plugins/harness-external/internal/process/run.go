// SPDX-License-Identifier: Apache-2.0

package process

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
)

// Harness implements harnesses.Harness on one process.
type Harness struct {
	Is     harnesses.Descriptor
	Tier   llm.Tier
	Tenant string // whose tree the row is in, "" in none
	Facade bool
	Native map[string][]string // the recorded tools of each toolset
	HTTP   *http.Client
	// Fails ends the row, and Quarantine takes the harness out of service.
	Fails, Quarantine func(error)
}

// Describe implements harnesses.Harness.
func (h *Harness) Describe() *harnesses.Descriptor {
	is := h.Is
	is.Kinds, is.Departures, is.Reads = slices.Clone(is.Kinds), slices.Clone(is.Departures), slices.Clone(is.Reads)
	return &is
}

// errOutside is of a call of a tool that nobody recorded, which was made.
var errOutside = errors.New("the process called a tool that is neither one of the run nor recorded")

// run is one turn of a run.
type run struct {
	*Harness
	req   *harnesses.Request
	out   harnesses.Sink
	entry string
	names []string // of the offered tools

	asked int // the requests to a model, over all requests to the process
	made  int // the calls of tools
	// What the process gave last.
	history json.RawMessage
	results []toolResult
}

// Run implements harnesses.Harness. The process counts its steps for one request at a time, so the ceiling
// of the run and its end are kept here (ADR-003 decision 5).
func (h *Harness) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	if !slices.Contains(llm.Between(req.Tiers.Lowest, req.Tiers.Highest), h.Tier) {
		return fmt.Errorf("the run may not use the tier %s, which the process is set up for", h.Tier)
	}
	of, _ := tenants.FromContext(ctx)
	// A process that came back may be another one, with other settings.
	if err := Ready(ctx, h, of.Tenant()); err != nil {
		if ctx.Err() == nil {
			h.Fails(err)
		}
		return err
	}
	r := &run{Harness: h, req: req, out: out, entry: EntryOf(of.Tenant(), h.Tier)}
	for _, t := range req.Tools.Specs() {
		r.names = append(r.names, t.Name)
	}
	err := r.do(ctx)
	if errors.Is(err, errOutside) {
		h.Quarantine(err) // which ends ctx as well
		return err
	}
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (r *run) send(s harnesses.Step) error {
	s.Run = r.req.Run.ID
	return r.out.Send(&s)
}

func (r *run) note(kind harnesses.NoteKind, tool, text string) error {
	return r.send(harnesses.Step{Note: &harnesses.Note{Kind: kind, By: r.Is.ID, Tool: tool, Text: text}})
}

// alone reports whether the loop of the process runs on between the requests of this side: its end is then
// the ceiling of the gateway and the deadline, with no last request, since the history of a run is known
// here only where the process stops.
func (r *run) alone() bool { return r.Facade || len(r.Native) > 0 }

// first is the request that starts the turn.
func (r *run) first() (*request, error) {
	system := strings.TrimSpace(r.req.Rules + "\n\n" + r.req.Persona)
	q := &request{Ask: harnesses.Text(r.req.FirstMessage), System: system}
	switch h := r.req.History; {
	case h.Opaque != nil:
		q.History = h.Opaque
	case len(h.Turns) > 0: // of another harness, and so in the neutral form
		type message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		}
		all := []message{{"system", system}}
		for _, t := range h.Turns {
			all = append(all, message{"user", harnesses.Text(t.FirstMessage)}, message{"assistant", t.Answer})
		}
		b, err := json.Marshal(all)
		if err != nil {
			return nil, err
		}
		q.History = b
	}
	return q, nil
}

func (r *run) do(ctx context.Context) error {
	begin, err := r.first()
	if err != nil {
		return err
	}
	var offered []tool
	if !r.Facade {
		for _, t := range r.req.Tools.Specs() {
			offered = append(offered, tool{t.Name, t.Description, t.Params, "pause"})
		}
	}
	ends, ok := ctx.Deadline()
	if !ok {
		ends = time.Now().Add(r.req.Budget.Deadline)
	}
	// At the wrap-up what is in flight is given up for the last request.
	soon := ctx
	if !r.alone() {
		var cancel context.CancelFunc
		soon, cancel = context.WithDeadline(ctx, ends.Add(-r.req.Budget.WrapUp))
		defer cancel()
	}
	why := harnesses.StoppedBy("") // of the last request, "" before it
	if r.req.Budget.Steps <= 1 && len(offered) > 0 && !r.alone() {
		why = harnesses.Steps
	}
	for {
		q := *begin
		if r.history != nil {
			q = request{History: r.history, Results: r.results}
		}
		q.Stream, q.Model, q.Tools = true, r.entry, offered
		within := soon
		if why != "" {
			q.Tools, within = nil, ctx
			if err := r.note(harnesses.AnswerNow, "", "The last request, with no tools: "+string(why)); err != nil {
				return err
			}
		}
		got, err := r.turn(within, &q)
		if by := given(err); by != "" && why == "" && !r.alone() {
			why = by
			continue
		}
		switch {
		case err != nil && ctx.Err() != nil:
			return ctx.Err()
		case err != nil && why == "" && within.Err() != nil:
			why = harnesses.Deadline
			continue
		case err != nil:
			return err
		case got.name == "ai_answer_end":
			return r.answer(got, why)
		case why != "" || len(got.data.Approvals) > 0 || len(got.data.Pending) == 0 || got.data.History == nil:
			return errors.New("the process waits for something that nobody offered it")
		}
		if why, err = r.serve(ctx, soon, got); err != nil {
			return err
		}
	}
}

// turn makes one request and returns its last event. It tells of what the process does meanwhile.
func (r *run) turn(ctx context.Context, q *request) (*event, error) {
	var last *event
	at, told, answered := time.Now(), r.asked, false // answered: the model gave the calls that are made now
	step := func(u *llmproviders.Usage) error {
		r.asked++
		took := time.Since(at)
		at = time.Now()
		if r.alone() { // no-model-steps: the counts of the gateway stand for them
			return nil
		}
		return r.send(harnesses.Step{ModelCall: &harnesses.ModelCall{Request: r.asked, Tier: r.Tier, Usage: u, Took: took}})
	}
	err := r.chat(ctx, r.req.Run.ID, q, func(e *event) error {
		switch e.name {
		case "token_count": // once behind each answer of the model, and once more behind its calls
			u := e.data.Metadata.Usage
			if again := answered; u == nil || again {
				answered = false
				at = time.Now()
				return nil
			}
			return step(&llmproviders.Usage{InputTokens: u.Prompt, OutputTokens: u.Completion, CachedTokens: u.Cached})
		case "start_tool_calling":
			answered = true
		case "tool_calling_result":
			return r.native(e)
		case "ai_message":
			if text := e.data.Content; text != nil && strings.TrimSpace(*text) != "" {
				return r.send(harnesses.Step{Message: &harnesses.Message{Text: *text}})
			}
		case "conversation_history_compacted": // which asked the model for a summary
			var said string
			if e.data.Content != nil {
				said = *e.data.Content
			}
			return errors.Join(step(nil), r.note(harnesses.Compacted, "", said))
		case "ai_answer_end", "approval_required":
			last = e
		}
		return nil
	})
	if err != nil && ctx.Err() != nil && r.asked == told { // the model may have been asked, and is given up
		return nil, errors.Join(err, step(nil))
	}
	if err == nil && last == nil {
		err = errors.New("the stream of the process ended before its answer")
	}
	return last, err
}

// native reads the result of a call that the process made by itself: of a recorded tool, of
// tools-mcp-facade, which has told of it, or of none.
func (r *run) native(e *event) error {
	d := &e.data
	switch {
	case slices.Contains(r.names, d.Tool) && (d.Toolset == "" || d.Toolset == FacadeToolset && r.Facade): // the result that this side gave
		return nil
	case d.Toolset == "" && d.Result.Status == "error": // there is no such tool, which the model reads
		return r.note(harnesses.Notice, d.Tool, "The model asked for a tool that the run does not have.")
	case !slices.Contains(r.Native[d.Toolset], d.Tool):
		return fmt.Errorf("%w: %.60q of the toolset %.60q", errOutside, d.Tool, d.Toolset)
	}
	args := d.Result.Params
	if !strings.HasPrefix(strings.TrimSpace(string(args)), "{") {
		args = json.RawMessage(`{}`)
	}
	status := tools.OK
	if d.Result.Status != "success" {
		status = tools.Failed
	}
	return errors.Join(r.send(harnesses.Step{ToolCall: &harnesses.ToolCall{ID: d.ID, Name: d.Tool, Args: args}}),
		r.send(harnesses.Step{ToolResult: &harnesses.ToolResult{CallID: d.ID, Tool: d.Tool, Status: status, Seen: cmp.Or(d.Result.Data, d.Result.Error)}}))
}

// left is the result of a call that is not made because another one of the same answer is: that the process
// takes several results in the order of the calls is not recorded (ADR-003 decision 4, point 1).
const left = "Not called: one call is made at a time, and it was another one. Ask for this one again if you still need it."

// serve answers what the process waits for: the first call in the order of the model, or none where the run
// has used what it may. It returns why the next request is the last, "" where it is not.
func (r *run) serve(ctx, soon context.Context, got *event) (harnesses.StoppedBy, error) {
	calls, order := got.data.Pending, orderOf(got.data.History)
	slices.SortStableFunc(calls, func(a, b pending) int { return cmp.Compare(slices.Index(order, a.ID), slices.Index(order, b.ID)) })
	r.history, r.results = got.data.History, nil
	b := r.req.Budget
	if r.asked >= b.Steps-1 {
		for _, c := range calls {
			r.results = append(r.results, toolResult{c.ID, c.Name, fmt.Sprintf("Not called: the run may ask a model %d times, and this was the last request but one. Answer now with what is known.", b.Steps)})
			if err := r.note(harnesses.Notice, c.Name, "A call was left: the steps of the run are used."); err != nil {
				return "", err
			}
		}
		return harnesses.Steps, nil
	}
	why := harnesses.StoppedBy("")
	for i, c := range calls {
		if i > 0 {
			r.results = append(r.results, toolResult{c.ID, c.Name, left})
			if err := r.note(harnesses.Notice, c.Name, left); err != nil {
				return "", err
			}
			continue
		}
		args := c.Args
		if !strings.HasPrefix(strings.TrimSpace(string(args)), "{") {
			args = json.RawMessage(`{}`)
		}
		if err := r.send(harnesses.Step{ToolCall: &harnesses.ToolCall{ID: c.ID, Name: c.Name, Args: args}}); err != nil {
			return "", err
		}
		is, err := r.req.Tools.Invoke(soon, &tools.InvokeRequest{ID: c.ID, Name: c.Name, Args: args})
		if err != nil && ctx.Err() == nil && soon.Err() != nil { // the wrap-up
			is, err, why = tools.Answer(nil, context.DeadlineExceeded), nil, harnesses.Deadline
		}
		if err != nil {
			return "", fmt.Errorf("the call of %s: %w", c.Name, err)
		}
		if err := r.send(harnesses.Step{ToolResult: &harnesses.ToolResult{CallID: c.ID, Seen: is.Body}}); err != nil {
			return "", err
		}
		r.results = append(r.results, toolResult{c.ID, c.Name, is.Body})
		if r.made++; r.made >= b.ToolCalls && why == "" {
			why = harnesses.ToolCalls
		}
	}
	return why, nil
}

// orderOf returns the ids of the calls of the last message with calls, in the order of the model: the event
// lists them as the process got to them.
func orderOf(history json.RawMessage) (ids []string) {
	var all []struct {
		Calls []struct {
			ID string `json:"id"`
		} `json:"tool_calls"`
	}
	_ = json.Unmarshal(history, &all)
	for _, m := range slices.Backward(all) {
		if len(m.Calls) > 0 {
			for _, c := range m.Calls {
				ids = append(ids, c.ID)
			}
			return ids
		}
	}
	return nil
}

// given is the cap or the budget by which the gateway refused, "" for any other error.
func given(err error) harnesses.StoppedBy {
	var c *llm.Cap
	var b *llm.Budget
	switch {
	case errors.As(err, &b):
		return harnesses.Budgeted
	case !errors.As(err, &c):
		return ""
	}
	return map[string]harnesses.StoppedBy{llm.CapSteps: harnesses.Steps, llm.CapInputTokens: harnesses.InputTokens, llm.CapOutputTokens: harnesses.OutputTokens,
		llm.CapDeadline: harnesses.Deadline, llm.CapContext: harnesses.ContextTokens}[c.Name]
}

// answer is the last step.
func (r *run) answer(e *event, why harnesses.StoppedBy) error {
	a := &harnesses.Answer{Opaque: e.data.History}
	if e.data.Analysis != nil {
		a.Text = *e.data.Analysis
	}
	cut := map[string]harnesses.StoppedBy{"length": harnesses.OutputTokens, "content_filter": harnesses.Filtered}[e.data.Metadata.Finish]
	a.StoppedBy = cmp.Or(cut, why, harnesses.Done)
	if len(a.Opaque) > harnesses.MaxOpaque { // the next turn goes on from the texts
		a.Opaque = nil
	}
	return r.send(harnesses.Step{Answer: a})
}
