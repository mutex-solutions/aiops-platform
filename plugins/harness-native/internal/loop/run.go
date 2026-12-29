// SPDX-License-Identifier: Apache-2.0

// Package loop is the loop of harness-native (ADR-052; 05-c3-pillars.md section 5.4). This file has the
// steps of a run, and request.go what is sent to a model and how its answer is read.
package loop

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// atOnce is how many calls of one answer run at the same time (ADR-052 decision 6). The others wait.
const atOnce = 4

// toRead is how long the calls of an answer may take where the time of the last request has come, or is near,
// since a run that asked late has read nothing else. The wrap-up of the budget still ends them.
const toRead = 10 * time.Second

// Harness implements harnesses.Harness.
type Harness struct {
	C     *kernel.Context // of the row
	Hooks agentloop.Hooks
	Name  string // of the row, in the notes on what the loop does itself
	Is    harnesses.Descriptor
}

// Describe implements harnesses.Harness.
func (h Harness) Describe() *harnesses.Descriptor {
	is := h.Is
	is.Kinds = slices.Clone(is.Kinds)
	return &is
}

// run is one run while it goes on.
type run struct {
	Harness
	req     *harnesses.Request
	out     harnesses.Sink
	offered []tools.ToolSpec
	course  *agentloop.Course
	asked   int             // the requests that reached a model
	ids     map[string]bool // of the calls
	made    int             // the ids that the loop gave
	bare    int64           // the estimate of the last request with no step in it
	longest time.Duration   // that a request took
}

// Run implements harnesses.Harness.
func (h Harness) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	r := &run{Harness: h, req: req, out: out, offered: req.Tools.Specs(), ids: map[string]bool{}}
	tier := req.Tiers.Lowest
	if slices.Contains(llm.Between(req.Tiers.Lowest, req.Tiers.Highest), llm.Standard) {
		tier = llm.Standard
	}
	if err := r.track(func() { // the run ends with the row
		select {
		case <-h.C.Std().Done():
			cancel(kernel.ErrInactive)
		case <-ctx.Done():
		}
	}); err != nil {
		return err
	}
	p := agentloop.Plan{Of: agentloop.Of{Run: req.Run.ID, Pillar: req.Task.Agent, Kind: req.Task.Kind, Loop: req.Loop, Budget: req.Budget}, Tier: tier, Tiers: req.Tiers,
		History: agentloop.HistoryView{First: req.FirstMessage}}
	for _, t := range r.offered {
		p.Tools = append(p.Tools, t.Name)
	}
	var err error
	if r.course, err = agentloop.NewCourse(h.Name, h.Hooks, req.Audience, p, r.send); err != nil {
		return err
	}
	if err := r.recall(); err != nil {
		return err
	}
	if err = r.do(ctx); err != nil && ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

// recall leaves out the oldest turns of the conversation until the first request, with the schema of the
// answer, is half of what the model takes: the results of the run and the last answer need the rest. It
// is a quarter of the cap on input too, since each request of the run has these turns again. Those of the
// run itself stay, which a follow-up goes on from. The run and the model hear how many it left out.
func (r *run) recall() error {
	if err := r.limits(); err != nil {
		return err
	}
	first := func() *llm.Request {
		q := r.request(false)
		q.Answer = r.req.Answer
		return q
	}
	req, all, most := *r.req, r.req.History.Turns, min(r.course.Plan.Limits.ContextTokens/2, r.req.Budget.InputTokens/4)
	for r.req = &req; len(req.History.Turns) > req.History.Own && first().Estimate() > most; {
		req.History.Turns = req.History.Turns[1:]
	}
	if n := len(all) - len(req.History.Turns); n > 0 {
		if err := r.course.Forgot(n); err != nil {
			return err
		}
	}
	q := first()
	r.course.Plan.History.Bytes, q.Tools = q.Size(), nil
	r.bare = q.Estimate()
	return nil
}

func (r *run) send(s harnesses.Step) error {
	s.Run = r.req.Run.ID
	return r.out.Send(&s)
}

// do is the loop: the hook, the model, the tools, until the answer.
func (r *run) do(ctx context.Context) error {
	p := &r.course.Plan
	ends, ok := ctx.Deadline()
	if !ok {
		ends = time.Now().Add(r.req.Budget.Deadline)
	}
	// At the wrap-up whatever is in flight is given up for the last request.
	wrap := ends.Add(-r.req.Budget.WrapUp)
	for {
		var err error
		if ctx.Err() != nil || !time.Now().Before(wrap) {
			err = r.course.Move("", agentloop.AnswerNow, harnesses.Deadline)
		}
		for _, do := range []func() error{r.limits, func() error { return r.course.PreStep(ctx) }, r.limits} { // a listener may choose another tier
			if err == nil {
				err = do()
			}
		}
		last := *p // the least that the last request carries, had it to come after the next one
		last.History.Steps, last.Notices = nil, append(slices.Clip(p.Notices), agentloop.Notice{Text: p.Say("answer-now", "why", string(harnesses.InputTokens), "tokens", fmt.Sprint(p.LastTokens())) + p.Say("results", "left-out", "100")})
		switch {
		case err != nil:
		case p.Directive == agentloop.Stop:
			return fmt.Errorf("the loop was stopped by the row %s: %s", r.course.Mover, p.Why)
		case len(r.offered) == 0: // the first request is the last one, and nothing hurries it
		case len(p.Tools) == 0: // nor does a cap end a run whose last tool is withdrawn
			err = r.course.Move("", agentloop.AnswerNow, harnesses.Done)
		case r.asked >= r.req.Budget.Steps-1:
			err = r.course.Move("", agentloop.AnswerNow, harnesses.Steps)
		case p.Spent.ToolCalls >= r.req.Budget.ToolCalls: // the tool set would refuse any more, and not every pillar has loop-budget
			err = r.course.Move("", agentloop.AnswerNow, harnesses.ToolCalls)
		case p.Spent.InputTokens+p.Estimate()+last.Estimate() > r.req.Budget.InputTokens: // nor would it find room for the question and its notices
			err = r.course.Move("", agentloop.AnswerNow, harnesses.InputTokens)
		case r.request(false).Estimate() >= p.Limits.ContextTokens: // nor the next one for an answer
			err = r.course.Move("", agentloop.AnswerNow, harnesses.ContextTokens)
		}
		if err != nil {
			return err
		}
		if r.course.Last() {
			why, full, was := cmp.Or(p.Why, harnesses.Done), r.full(), p.History.Steps
			if err := r.course.Fit(func() bool { return r.full() == "" }); err != nil {
				return err
			}
			if why == harnesses.Done && !reflect.DeepEqual(was, p.History.Steps) { // the answer is from what is left of them
				why = full
			}
			got, _, err := r.ask(ctx, true)
			if err != nil {
				return err
			}
			return r.send(r.answer(got.Message.Text, cmp.Or(cut(got), why)))
		}
		soon, stop := context.WithDeadline(ctx, wrap)
		got, used, err := r.ask(soon, false)
		stop()
		if why := given(err); why != "" && ctx.Err() == nil {
			if err := r.course.Move("", agentloop.AnswerNow, why); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			if ctx.Err() == nil && !time.Now().Before(wrap) {
				p.Spent.InputTokens += used.InputTokens // which the model may have read, so it stays charged
				continue                                // which finds the wrap-up
			}
			return err
		}
		// A slower model than the budget has in mind gets its last request earlier.
		wrap = ends.Add(-r.req.Budget.Kept(r.longest))
		text, calls := got.Message.Text, r.read(&got.Message)
		if len(calls) == 0 && cut(got) == "" && r.satisfied(text) {
			return r.send(r.answer(text, harnesses.Done))
		}
		if strings.TrimSpace(text) != "" {
			if err := r.send(harnesses.Step{Message: &harnesses.Message{Text: text}}); err != nil {
				return err
			}
		}
		if err := r.course.Answered(text, calls, used.InputTokens, used.OutputTokens); err != nil {
			return err
		}
		if len(calls) == 0 { // the model has ended by itself, and what it said is no answer yet
			err = r.course.Move("", agentloop.AnswerNow, harnesses.Done)
		} else {
			reads, stop := context.WithDeadline(ctx, ends.Add(-max(r.req.Budget.WrapUp, min(r.req.Budget.Kept(r.longest), time.Until(ends)-toRead))))
			err = r.serve(ctx, reads, calls)
			stop()
		}
		if err != nil {
			return err
		}
	}
}

// limits reads those of the model that the next request goes to.
func (r *run) limits() (err error) {
	r.course.Plan.Limits, err = r.req.Model.Limits(r.course.Plan.Tier)
	return err
}

// full returns the cap that has no room for the last request, "" for none. The context has some where the
// answer finds its bound behind the request, or half of what the question leaves: an answer that may be
// longer does not push out what it is from.
func (r *run) full() harnesses.StoppedBy {
	in, p := r.request(true).Estimate(), &r.course.Plan
	switch whole := p.Limits.ContextTokens; {
	case in > p.Budget.InputTokens-p.Spent.InputTokens:
		return harnesses.InputTokens
	case in+min(p.LastTokens(), (whole-r.bare)/2) > whole:
		return harnesses.ContextTokens
	}
	return ""
}

// cut returns why an answer is only the beginning of one, "" for a whole one.
func cut(got *llmproviders.CompletionResponse) harnesses.StoppedBy {
	return map[llmproviders.Finish]harnesses.StoppedBy{llmproviders.FinishLength: harnesses.OutputTokens, llmproviders.FinishFiltered: harnesses.Filtered}[got.Finish]
}

// given returns the cap or the budget by which a request was refused, "" for any other error.
func given(err error) harnesses.StoppedBy {
	var c *llm.Cap
	var b *llm.Budget
	switch {
	case errors.As(err, &b):
		return harnesses.Budgeted
	case !errors.As(err, &c):
		return ""
	}
	return cmp.Or(map[string]harnesses.StoppedBy{llm.CapSteps: harnesses.Steps, llm.CapOutputTokens: harnesses.OutputTokens, llm.CapContext: harnesses.ContextTokens, llm.CapDeadline: harnesses.Deadline}[c.Name], harnesses.InputTokens)
}

// ask sends the next request and returns the answer with what it used. The step of a request says so
// once it has ended, also of one that was given up at the wrap-up.
func (r *run) ask(ctx context.Context, last bool) (*llmproviders.CompletionResponse, llmproviders.Usage, error) {
	q, tier, all, at := r.request(last), r.course.Plan.Tier, &llmproviders.Collector{}, time.Now()
	err := r.req.Model.Stream(ctx, tier, q, all)
	var got *llmproviders.CompletionResponse
	if err == nil {
		got, err = all.Response()
	}
	if err != nil && (given(err) != "" || ctx.Err() == nil) {
		return nil, llmproviders.Usage{}, err
	}
	r.asked++
	step := &harnesses.ModelCall{Request: r.asked, Tier: tier, Took: time.Since(at)}
	r.longest = max(r.longest, step.Took)
	used := llmproviders.Usage{InputTokens: q.Estimate()}
	if got != nil {
		written := len(got.Message.Text)
		for _, c := range got.Message.ToolCalls {
			written += len(c.Name) + len(c.Arguments)
		}
		used.OutputTokens = llm.Estimate(int64(written))
	}
	if got != nil && got.Usage.Counted() {
		step.Usage, used = got.Usage, *got.Usage
	}
	return got, used, errors.Join(err, r.send(harnesses.Step{ModelCall: step}))
}

// result is what came of one call.
type result struct {
	is  *tools.InvokeResult
	err error
}

// serve makes the calls of one answer, atOnce of them at a time, and gives the course their results in
// the order of the calls. The step of a call is written before it is made. At the end of soon a call
// is given up, and the model reads that it came too late.
func (r *run) serve(ctx, soon context.Context, calls []agentloop.Call) error {
	within, cancel := context.WithCancel(soon) // of the calls, which this does not leave behind
	defer cancel()
	results, places := make([]chan result, len(calls)), make(chan struct{}, atOnce)
	for i := range calls {
		results[i] = make(chan result, 1)
	}
	if err := r.track(func() {
		for i, c := range calls {
			if c.Refused {
				continue
			}
			places <- struct{}{}
			if within.Err() != nil && soon.Err() == nil { // another call has ended the run
				<-places
				continue
			}
			err := r.send(harnesses.Step{ToolCall: &harnesses.ToolCall{ID: c.ID, Name: c.Tool, Args: c.Args}})
			if err == nil {
				err = r.track(func() {
					got := r.invoke(ctx, within, c)
					<-places
					results[i] <- got
				})
			}
			if err != nil {
				<-places
				results[i] <- result{err: err}
			}
		}
	}); err != nil {
		return err
	}
	for i, c := range calls {
		if c.Refused {
			continue
		}
		got := <-results[i]
		if got.err != nil {
			return fmt.Errorf("the call of %s: %w", c.Tool, got.err)
		}
		if err := r.course.Returned(ctx, i, got.is); err != nil {
			return err
		}
	}
	return nil
}

func (r *run) invoke(ctx, within context.Context, c agentloop.Call) result {
	is, err := r.req.Tools.Invoke(within, &tools.InvokeRequest{ID: c.ID, Name: c.Tool, Args: c.Args})
	if err != nil && ctx.Err() == nil && within.Err() != nil { // the wrap-up
		return result{is: tools.Answer(nil, context.DeadlineExceeded)}
	}
	return result{is, err}
}

// track starts do as tracked work of the row. The error is that of a row that is leaving, for which
// the kernel starts nothing.
func (r *run) track(do func()) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%w: %v", kernel.ErrInactive, p)
		}
	}()
	r.C.Go("a run", func(context.Context) error { do(); return nil })
	return nil
}
