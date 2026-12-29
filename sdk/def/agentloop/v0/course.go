// SPDX-License-Identifier: Apache-2.0

package agentloop

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Round is the payload of a hook: it takes the listeners that a dispatch reaches.
type Round[T any] struct{ seats []*seat[T] }

type seat[T any] struct {
	c     *kernel.Context
	row   string // "" for a listener that no row holds
	stage int
	fn    func(context.Context, *T) error
}

func join[T any](w *kernel.Waterfall[*Round[T], struct{}], c *kernel.Context, stage string, at int, fn func(context.Context, *T) error) {
	if c == nil || fn == nil {
		w.On(c, stage, nil) // which refuses both
	}
	s := &seat[T]{c: c, stage: at, fn: fn}
	s.row, _ = composition.RowOf(c)
	w.On(c, stage, func(ctx context.Context, r *Round[T], next kernel.Next[struct{}]) (struct{}, error) {
		// The copy of the row of an artifact is reached twice, and in the tree of every tenant (ADR-065
		// decision 7).
		if !slices.Contains(r.seats, s) && gate.Concerns(ctx, c) {
			r.seats = append(r.seats, s)
		}
		return next()
	})
}

// gather returns the listeners that one of aud reaches, in the order of the stages.
func gather[T any](ctx context.Context, d kernel.WaterfallDispatcher[*Round[T], struct{}], aud []kernel.Audience) ([]*seat[T], error) {
	r := &Round[T]{}
	for _, to := range aud {
		if _, err := d.Run(ctx, to, r); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(r.seats, func(a, b *seat[T]) int { return cmp.Compare(a.stage, b.stage) })
	return r.seats, nil
}

// ask calls the listener under a lease of its fiber. One whose fiber is leaving is not called.
func (s *seat[T]) ask(ctx context.Context, v *T) (heard bool, err error) {
	leave, ok := s.c.Enter()
	if !ok {
		return false, nil
	}
	defer leave()
	defer func() {
		if p := recover(); p != nil {
			err = &kernel.PanicError{Value: p}
		}
	}()
	return true, s.fn(ctx, v)
}

// Hooks dispatches both hooks for the activation that provides Key.
type Hooks struct {
	pre    kernel.WaterfallDispatcher[*Round[Plan], struct{}]
	result kernel.WaterfallDispatcher[*Round[Outcome], struct{}]
}

// Bind returns the Hooks of c's fiber, which provides Key.
func Bind(c *kernel.Context) Hooks { return Hooks{PreStep.Bind(c), ToolResult.Bind(c)} }

// Course is a run of a loop as far as it has gone. Its loop alone uses it, one call at a time.
type Course struct {
	Plan  Plan
	Mover string // who moved the directive last: a row, or the loop
	by    string // the loop, in the notes on what it does itself
	hooks Hooks
	aud   []kernel.Audience
	send  func(harnesses.Step) error
}

// NewCourse begins a run. p holds what is known before the first request, and send writes a step.
// aud is whom the hooks reach, with none the rows of process scope. The error matches ErrPillar.
func NewCourse(by string, h Hooks, aud []kernel.Audience, p Plan, send func(harnesses.Step) error) (*Course, error) {
	var says struct {
		Notices map[string]string `json:"notices"`
	}
	if len(p.Loop) > 0 {
		if err := json.Unmarshal(p.Loop, &says); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrPillar, err)
		}
	}
	if len(aud) == 0 {
		aud = []kernel.Audience{kernel.Unscoped}
	}
	p.Offered = slices.Clone(p.Tools)
	return &Course{Plan: p, by: by, hooks: h, aud: aud, send: send}, nil
}

func (r *Course) note(n harnesses.Note) error { return r.send(harnesses.Step{Note: &n}) }

// PreStep asks every listener of the hook and takes over what each one tightened.
func (r *Course) PreStep(ctx context.Context) error {
	seats, err := gather(ctx, r.hooks.pre, r.aud)
	if err != nil {
		return err
	}
	for _, s := range seats {
		p := r.Plan.Clone()
		heard, err := s.ask(ctx, p)
		if err == nil && heard {
			err = tighter(&r.Plan, p)
		}
		if err != nil {
			return &kernel.ListenerError{PluginID: s.row, Cause: err}
		}
		if heard {
			if err := r.take(s.row, p); err != nil {
				return err
			}
		}
	}
	return nil
}

// Clone returns a plan that shares nothing with p that a listener may write to.
func (p *Plan) Clone() *Plan {
	out := *p
	out.Loop, out.Offered, out.Tools, out.Notices = slices.Clone(p.Loop), slices.Clone(p.Offered), slices.Clone(p.Tools), slices.Clone(p.Notices)
	out.History.First, out.History.Steps = slices.Clone(p.History.First), cloned(p.History.Steps)
	return &out
}

func cloned(steps []Past) []Past {
	steps = slices.Clone(steps)
	for i := range steps {
		steps[i].Calls = slices.Clone(steps[i].Calls)
		for j := range steps[i].Calls {
			c := &steps[i].Calls[j]
			c.Args = slices.Clone(c.Args)
			if c.Reference != nil {
				ref := *c.Reference
				c.Reference = &ref
			}
		}
	}
	return steps
}

const (
	untouched    = 2 // the last steps that no listener shortens
	maxNotice    = 4 << 10
	sayAnswerNow = "answer-now" // the notice that goes with the last request
)

// tighter returns an error that matches ErrLoosened unless to, what a listener made of from, is no
// looser.
func tighter(from, to *Plan) error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{ErrLoosened}, a...)...)
	}
	for i, t := range to.Tools {
		if !slices.Contains(from.Tools, t) || slices.Contains(to.Tools[:i], t) {
			return bad("it adds the tool %q", t)
		}
	}
	n := len(from.Notices)
	switch {
	case len(to.Notices) < n || !slices.Equal(to.Notices[:n], from.Notices):
		return bad("it removes or changes a notice of another one")
	case len(to.Notices) > n+1:
		return bad("it adds more than one notice")
	case len(to.Notices) == n+1 && (strings.TrimSpace(to.Notices[n].Text) == "" || len(to.Notices[n].Text) > maxNotice):
		return bad("its notice has no text or more than %d bytes", maxNotice)
	case to.Directive < from.Directive || to.Directive > Stop:
		return bad("it moves the directive from %s to %s", from.Directive, to.Directive)
	case to.Directive == from.Directive && to.Why != from.Why:
		return bad("it changes the reason of a directive that stands")
	case to.Directive == AnswerNow && from.Directive != AnswerNow && !reason(to.Why):
		return bad("%q is no reason to answer now", to.Why)
	case !slices.Contains(llm.Between(to.Tiers.Lowest, to.Tiers.Highest), to.Tier) || to.Tiers != from.Tiers:
		return bad("the tier %q is outside the range of the run", to.Tier)
	case !slices.Equal(to.History.First, from.History.First):
		return bad("it touches the first message")
	case len(to.History.Steps) != len(from.History.Steps):
		return bad("it takes a step out of the history")
	}
	for i := range from.History.Steps {
		a, b := &from.History.Steps[i], &to.History.Steps[i]
		if a.Text != b.Text || len(a.Calls) != len(b.Calls) {
			return bad("it changes what the model said in step %d", i+1)
		}
		for j := range a.Calls {
			was, is := a.Calls[j], b.Calls[j]
			switch {
			case was.Pinned && !is.Pinned:
				return bad("it takes the pin off the result %s", was.Result)
			case was.Seen != is.Seen && was.Pinned:
				return bad("it shortens the result %s, which is pinned", was.Result)
			case was.Seen != is.Seen && i >= len(from.History.Steps)-untouched:
				return bad("it shortens the result %s of the last %d steps", was.Result, untouched)
			case was.Seen != is.Seen && len(is.Seen) >= len(was.Seen):
				return bad("it makes the result %s longer", was.Result)
			}
			is.Seen, is.Pinned = was.Seen, was.Pinned
			if !reflect.DeepEqual(was, is) {
				return bad("it changes the call %d of step %d", j+1, i+1)
			}
		}
	}
	return nil
}

// reason reports whether an answer may be stopped by why.
func reason(why harnesses.StoppedBy) bool {
	return slices.Contains(harnesses.Reasons(), why) && why != harnesses.Done && why != harnesses.Cancelled && why != harnesses.Failed
}

// take makes the plan of a listener that of the run, with a note on each change.
func (r *Course) take(row string, p *Plan) error {
	var notes []harnesses.Note
	was := r.Plan
	for _, t := range was.Tools {
		if !slices.Contains(p.Tools, t) {
			notes = append(notes, harnesses.Note{Kind: harnesses.ToolWithdrawn, By: row, Tool: t})
		}
	}
	r.Plan.Tools = slices.DeleteFunc(slices.Clone(was.Tools), func(t string) bool { return !slices.Contains(p.Tools, t) })
	r.Plan.History.Steps, r.Plan.Tier = p.History.Steps, p.Tier
	for i := range was.History.Steps {
		for j, c := range was.History.Steps[i].Calls {
			if seen := p.History.Steps[i].Calls[j].Seen; seen != c.Seen {
				notes = append(notes, harnesses.Note{Kind: harnesses.Compacted, By: row, Tool: c.Tool, Text: seen})
			}
		}
	}
	if n := len(was.Notices); len(p.Notices) > n {
		r.tell(Notice{By: row, About: p.Notices[n].About, Text: p.Notices[n].Text})
		notes = append(notes, harnesses.Note{Kind: harnesses.Notice, By: row, Text: p.Notices[n].Text})
	}
	for _, n := range notes {
		if err := r.note(n); err != nil {
			return err
		}
	}
	return r.Move(row, p.Directive, p.Why)
}

func (r *Course) tell(n Notice) {
	n.After = len(r.Plan.History.Steps)
	r.Plan.Notices = append(slices.Clip(r.Plan.Notices), n)
}

// Move moves the directive on, for the row by or, with "", for the loop itself. To AnswerNow it adds
// the notice that says so, and how many tokens the answer may have. A directive that stands already stays.
func (r *Course) Move(by string, to Directive, why harnesses.StoppedBy) error {
	if to <= r.Plan.Directive {
		return nil
	}
	by = cmp.Or(by, r.by)
	r.Plan.Directive, r.Plan.Why, r.Mover = to, why, by
	if to == Stop {
		return r.note(harnesses.Note{Kind: harnesses.Stopped, By: by, Text: string(why)})
	}
	told := string(why)
	if why == harnesses.Done {
		told = "" // the model ended by itself
	}
	gone := slices.DeleteFunc(slices.Clone(r.Plan.Offered), func(t string) bool { return slices.Contains(r.Plan.Tools, t) })
	p := &r.Plan // Fit leaves the answer half of what the question leaves of the context, and the gateway the rest of the cap
	room := min(p.LastTokens(), p.Budget.OutputTokens-p.Spent.OutputTokens, (p.Limits.ContextTokens-llm.Estimate(p.History.Bytes))/2)
	text := p.Say(sayAnswerNow, "why", told, "unavailable", strings.Join(gone, " "), "tokens", strconv.FormatInt(max(room, 1), 10))
	r.tell(Notice{By: by, About: sayAnswerNow, Text: text})
	return r.note(harnesses.Note{Kind: harnesses.AnswerNow, By: by, Text: text})
}

// Forgot says to the model and in the steps of the run that the oldest n turns of its conversation are
// left out of what the model gets. It is for the loop, before the first request.
func (r *Course) Forgot(n int) error {
	text := r.Plan.Say("history", "left-out", strconv.Itoa(n))
	r.tell(Notice{By: r.by, About: "history", Text: text})
	return r.note(harnesses.Note{Kind: harnesses.Compacted, By: r.by, Text: text})
}

// Fit makes the last request small enough, as fits says. It shortens the results that the model sees, the
// oldest first and the pinned ones after the others, with a note on each. Where all of them are too much
// even so, it leaves out calls with their results, and what the model said, in the same order: the model
// hears how many, and the run which. After them go the notices, the oldest first, but that of the last answer.
// Only the loop does that, and only where the last request would find no room: no listener touches the last
// two steps, and their results alone may be more than the model takes.
func (r *Course) Fit(fits func() bool) error {
	p := &r.Plan
	p.History.Steps = cloned(p.History.Steps)
	for _, pinned := range []bool{false, true} {
		for _, c := range p.Calls() {
			if is := c.Short(); c.Pinned == pinned && len(is) < len(c.Seen) && !fits() {
				c.Seen = is
				if err := r.note(harnesses.Note{Kind: harnesses.Compacted, By: r.by, Tool: c.Tool, Text: is}); err != nil {
					return err
				}
			}
		}
	}
	told, gone, says := p.Notices, []string{}, ""
	for _, pinned := range []bool{false, true} {
		for i := range p.History.Steps {
			for s := &p.History.Steps[i]; !fits(); { // a step with nothing left in it stays, for the places of the notices
				at := slices.IndexFunc(s.Calls, func(c Call) bool { return c.Pinned == pinned })
				if at >= 0 {
					gone = append(gone, cmp.Or(s.Calls[at].Result, s.Calls[at].Tool))
					s.Calls = slices.Delete(s.Calls, at, at+1)
				}
				if len(s.Calls) == 0 && s.Text != "" {
					gone, s.Text = append(gone, "message"), ""
				} else if at < 0 {
					break
				}
				p.Notices, says = told, p.Say("results", "left-out", strconv.Itoa(len(gone)))
				r.tell(Notice{By: r.by, About: "results", Text: says})
			}
		}
	}
	for other := func(n Notice) bool { return n.About != sayAnswerNow }; !fits() && slices.ContainsFunc(p.Notices, other); {
		at := slices.IndexFunc(p.Notices, other)
		p.Notices = slices.Delete(slices.Clone(p.Notices), at, at+1)
	}
	if len(gone) == 0 {
		return nil
	}
	return r.note(harnesses.Note{Kind: harnesses.Compacted, By: r.by, Text: says + " " + strings.Join(gone, " ")})
}

// Last reports whether the next request is the last one: the directive says so, or no tool is left.
func (r *Course) Last() bool { return r.Plan.Directive >= AnswerNow || len(r.Plan.Tools) == 0 }

// Answered adds an answer of the model, with the calls that it asks for and what it used. A call that
// the loop does not make is Refused, and Seen says why. A note tells of each such call, which is no
// step of its own.
func (r *Course) Answered(text string, calls []Call, in, out int64) error {
	p := &r.Plan
	p.Spent.Steps, p.Spent.ToolCalls = p.Spent.Steps+1, p.Spent.ToolCalls+len(calls)
	p.Spent.InputTokens, p.Spent.OutputTokens = p.Spent.InputTokens+in, p.Spent.OutputTokens+out
	if strings.TrimSpace(text) != "" || len(calls) > 0 {
		p.History.Steps = append(slices.Clip(p.History.Steps), Past{Text: text, Calls: slices.Clone(calls)})
	}
	for _, c := range calls {
		if c.Refused {
			if err := r.note(harnesses.Note{Kind: harnesses.Notice, By: r.by, Tool: c.Tool, Text: c.Seen}); err != nil {
				return err
			}
		}
	}
	return nil
}

// Returned gives the call i of the last answer its result, asks every listener of ToolResult what the
// model sees of it, and writes the step of the result. The results come in the order of the calls.
func (r *Course) Returned(ctx context.Context, i int, got *tools.InvokeResult) error {
	if got == nil {
		return errors.New("agentloop: a call returned nothing")
	}
	steps := r.Plan.History.Steps
	c := &steps[len(steps)-1].Calls[i]
	id, text := split(got.Body)
	c.Result, c.Status, c.Reference = strings.Trim(id, "[]\n"), got.Status, got.Reference
	c.Bytes, c.Hash, c.Seen = len(got.Body), fmt.Sprintf("%x", sha256.Sum256([]byte(text))), got.Body
	seats, err := gather(ctx, r.hooks.result, r.aud)
	if err != nil {
		return err
	}
	var notes []harnesses.Note
	for _, s := range seats {
		p := r.Plan.Clone()
		o := &Outcome{Of: p.Of, Steps: p.History.Steps, Call: *c, Stored: copied(got), Seen: copied(got)}
		o.Seen.Body = c.Seen
		heard, err := s.ask(ctx, o)
		if err == nil && heard {
			err = replaced(got, o, id)
		}
		if err != nil {
			return &kernel.ListenerError{PluginID: s.row, Cause: err}
		}
		if heard && o.Seen.Body != c.Seen {
			c.Seen = o.Seen.Body
			notes = append(notes, harnesses.Note{Kind: harnesses.Compacted, By: s.row, Tool: c.Tool, Text: c.Seen})
		}
	}
	step := harnesses.ToolResult{CallID: c.ID, Tool: c.Tool, Status: c.Status}
	if c.Seen != got.Body || c.Result == "" { // a result that the tool set did not number is none that it knows
		step.Seen = c.Seen
	}
	if err := r.send(harnesses.Step{ToolResult: &step}); err != nil {
		return err
	}
	for _, n := range notes {
		if err := r.note(n); err != nil {
			return err
		}
	}
	return nil
}

func copied(r *tools.InvokeResult) *tools.InvokeResult {
	out := *r
	out.Notes = slices.Clone(r.Notes)
	if r.Reference != nil {
		ref := *r.Reference
		out.Reference = &ref
	}
	return &out
}

// replaced holds a listener of ToolResult to what it may change: the text behind the id.
func replaced(got *tools.InvokeResult, o *Outcome, id string) error {
	switch {
	case !reflect.DeepEqual(o.Stored, copied(got)):
		return fmt.Errorf("%w: it changes the result that is stored", ErrLoosened)
	case o.Seen == nil || !strings.HasPrefix(o.Seen.Body, id) || len(o.Seen.Body) > max(tools.MaxOutput, len(got.Body)):
		return fmt.Errorf("%w: what the model is to see of a result has not its id on the first line, or is longer than %d bytes", ErrLoosened, tools.MaxOutput)
	}
	return nil
}
