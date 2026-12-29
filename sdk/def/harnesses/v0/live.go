// SPDX-License-Identifier: Apache-2.0

package harnesses

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
)

// LiveRun is what a dispatcher gives for a run that starts.
type LiveRun struct {
	// Leaves is the context of the activation of the dispatcher, with which each run ends.
	Leaves context.Context
	Handle RunHandle
	Tenant tenants.Handle
	// Instance is that of the harness, "" for one with none.
	Instance string
	Rows     gate.Tenants // which rows are off for the tenant, for the hooks of the run
	Budget   Budget
	Model    llm.View       // which the dispatcher closes
	Tools    tools.Registry // nil for a run with no tool
	As       tools.Run      // the run as the registry of the tools knows it
	Offered  []tools.ToolSpec
	// Keep writes a step, with the whole text of a result that is cut, and returns once it is
	// written. Its ctx has the tenant of the run and does not end with the run. Of an answer whole is
	// its Opaque.
	Keep func(ctx context.Context, s *Step, whole string) error
	// Dropped hears of a step that is not kept, and why.
	Dropped func(why string)
}

// Live is a run while it goes on: the two views, with the caps that they hold, and the order of the
// steps. Every dispatcher holds its runs by one.
type Live struct {
	LiveRun
	caller context.Context
	ctx    context.Context // of the run: it ends at the deadline, and with that of the caller
	stop   context.CancelCauseFunc

	mu      sync.Mutex
	made    int                // the calls of tools that the cap counts
	numbers int                // the results that have an id
	calls   map[string]*served // the last call of each id that the harness gave
	results []*ToolResult      // that have a step
	steps   []*Step            // as they were written
	capped  StoppedBy          // the cap by which a view refused first
	aliases map[string]bool
	broken  error              // of Keep: nothing of the run is worth more than its transcript
	before  int                // the requests of the turns before this one
	turn    *turn              // that goes on, nil between two
	outside int                // the calls that came past the harness (Leased)
	charged llmproviders.Usage // by the gateway for the requests that came through the view
	asText  bool               // the harness was given the schema of the answer as a text

	sending sync.Mutex // one step at a time, in the order in which they are written
}

// served is one call of a tool, which a step announced.
type served struct {
	id    string // r1 for the first
	name  string
	args  json.RawMessage
	made  bool // it was invoked
	told  bool // its result has a step
	is    *ToolResult
	whole string
}

var errDeadline = errors.New("harnesses: the deadline of the run is over")

// Start starts the clock of a run under ctx, that of the caller.
func Start(ctx context.Context, r LiveRun) *Live {
	ctx, leave := context.WithCancel(ctx)
	off := context.AfterFunc(r.Leaves, leave)
	l := &Live{LiveRun: r, caller: ctx, calls: map[string]*served{}, aliases: map[string]bool{}}
	timed, cancel := context.WithTimeoutCause(gate.For(tenants.With(ctx, r.Tenant), r.Rows), r.Budget.Deadline, errDeadline)
	l.ctx, l.stop = context.WithCancelCause(timed)
	context.AfterFunc(l.ctx, func() { cancel(); off() })
	return l
}

// End ends the views. What a harness still does with them, or with its sink, is ErrEnded.
func (l *Live) End() { l.stop(ErrEnded) }

// Views returns the views of the run.
func (l *Live) Views() *Views {
	return &Views{Run: l.Handle.ID, Tenant: l.Tenant, Tools: toolSet{l}, Model: model{l}}
}

// Results returns what the run has read by its transcript, r1 first.
func (l *Live) Results() []*ToolResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.results)
}

// Steps returns the steps that are written.
func (l *Live) Steps() []*Step {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.steps)
}

// Aliases returns the names of the models that the run has asked, sorted.
func (l *Live) Aliases() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Sorted(maps.Keys(l.aliases))
}

// next returns the budget of another turn, what those before it left of the run, and has its requests
// counted behind theirs. ok is false where no request is left.
func (l *Live) next() (b Budget, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var told llmproviders.Usage // by the harness, whose requests need not have come through the view
	longest := time.Duration(0)
	b, l.before = l.Budget, 0
	for _, s := range l.steps {
		if s.ModelCall != nil {
			l.before++
			longest = max(longest, s.ModelCall.Took)
			if u := s.ModelCall.Usage; u != nil {
				told.InputTokens, told.OutputTokens = told.InputTokens+u.InputTokens, told.OutputTokens+u.OutputTokens
			}
		} else if n := s.Note; l.Instance == "" && n != nil && n.Kind == Notice && n.Tool != "" {
			b.ToolCalls-- // a local refusal, not a deferred call of an instance (ADR-003 decision 12)
		}
	}
	b.InputTokens, b.OutputTokens = b.InputTokens-max(told.InputTokens, l.charged.InputTokens), b.OutputTokens-max(told.OutputTokens, l.charged.OutputTokens)
	b.Steps, b.ToolCalls = b.Steps-l.before, max(b.ToolCalls-l.made, 0)
	if ends, ok := l.ctx.Deadline(); ok {
		b.Deadline = max(time.Until(ends), 0)
		b.WrapUp = min(b.WrapUp, b.Deadline/2)
		b.WrapUp = b.Kept(longest) // the requests of the turns before are those of this run too
	}
	return b, b.Steps > 0 && b.InputTokens > 0 && b.OutputTokens > 0 && l.ctx.Err() == nil
}

// Do has a harness do one turn: call runs it with the context of the run and the sink of the turn,
// inside the guard of the dispatcher. Do returns the answer, or none with the reason, and with Failed
// what went wrong. It leaves a harness that has not returned Grace after the end of its context:
// what that one does later comes to nothing. Its goroutine is none of the kernel's, whose release of the
// dispatcher would wait for it: the lease that call holds on the fiber of the harness keeps that one
// from being released, and so names whose fault it is. The error is of Keep.
func (l *Live) Do(call func(ctx context.Context, out Sink) error) (*Answer, StoppedBy, error, error) {
	t := &turn{l: l}
	l.mu.Lock()
	l.turn = t
	l.mu.Unlock()
	ended := make(chan error, 1)
	go func() { ended <- call(l.ctx, t) }()
	var err error
	select {
	case err = <-ended:
	case <-l.ctx.Done():
		late := time.NewTimer(Grace)
		defer late.Stop()
		select {
		case err = <-ended:
		case <-late.C:
			err = fmt.Errorf("the harness did not return within %s after the end of its run", Grace)
		}
	}
	a := t.close()
	l.mu.Lock()
	capped, broken := l.capped, l.broken
	l.turn = nil
	l.mu.Unlock()
	if err != nil {
		capped = cmp.Or(capped, capOf(err))
	}
	switch {
	case broken != nil:
		return nil, Failed, nil, broken
	case a != nil:
		return a, a.StoppedBy, nil, nil
	case l.caller.Err() != nil:
		return nil, Cancelled, nil, nil
	case errors.Is(context.Cause(l.ctx), errDeadline):
		return nil, Deadline, err, nil
	case capped != "" && err != nil:
		return nil, capped, err, nil
	}
	return nil, Failed, cmp.Or(err, errors.New("the harness returned with no answer")), nil
}

// enter returns the context of a call of a view: that of the harness, under the tenant of the run and no longer than the run.
func (l *Live) enter(ctx context.Context) (context.Context, func(), error) {
	if l.ctx.Err() != nil {
		return nil, nil, l.over()
	}
	within, cancel := context.WithCancelCause(tenants.With(ctx, l.Tenant))
	off := context.AfterFunc(l.ctx, func() { cancel(context.Cause(l.ctx)) })
	return within, func() { off(); cancel(nil) }, nil
}

func (l *Live) over() error { return fmt.Errorf("%w: %w", ErrEnded, context.Cause(l.ctx)) }

// caps notes the cap by which a view refuses. l.mu is held.
func (l *Live) caps(by StoppedBy) { l.capped = cmp.Or(l.capped, by) }

type model struct{ l *Live }

// ofCap are the reasons by the caps of a run. That on the context of a model is none: a shorter request passes it.
var ofCap = map[string]StoppedBy{llm.CapSteps: Steps, llm.CapInputTokens: InputTokens, llm.CapOutputTokens: OutputTokens, llm.CapDeadline: Deadline}

func (m model) Stream(ctx context.Context, t Tier, r *llm.Request, out llmproviders.ChunkSink) error {
	within, leave, err := m.l.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	sent, wrote, used := false, int64(0), (*llmproviders.Usage)(nil) // as the gateway charges it
	err = m.l.Model.Stream(within, t, r, tap(func(k *llmproviders.Chunk) error {
		sent, wrote, used = true, wrote+int64(len(k.Text)), cmp.Or(k.Usage, used)
		for _, c := range k.ToolCalls {
			wrote += int64(len(c.Name) + len(c.Arguments))
		}
		return out.Send(k)
	}))
	if !used.Counted() {
		used = &llmproviders.Usage{InputTokens: r.Estimate(), OutputTokens: llm.Estimate(wrote)}
	}
	var c *llm.Cap
	m.l.mu.Lock()
	defer m.l.mu.Unlock()
	if sent || !errors.As(err, &c) && !errors.As(err, new(*llm.Budget)) && !errors.As(err, new(*llmproviders.Overloaded)) && !errors.Is(err, llmproviders.ErrRequest) && !errors.Is(err, llmproviders.ErrUntaken) {
		m.l.charged.InputTokens, m.l.charged.OutputTokens = m.l.charged.InputTokens+used.InputTokens, m.l.charged.OutputTokens+used.OutputTokens
	}
	m.l.caps(capOf(err))
	return err
}

// tap is a ChunkSink.
type tap func(*llmproviders.Chunk) error

func (t tap) Send(k *llmproviders.Chunk) error { return t(k) }

func (m model) Limits(t Tier) (llm.Limits, error) { return m.l.Model.Limits(t) }

type toolSet struct{ l *Live }

func (s toolSet) Specs() []tools.ToolSpec { return slices.Clone(s.l.Offered) }

func (s toolSet) Invoke(ctx context.Context, call *tools.InvokeRequest) (*tools.InvokeResult, error) {
	l := s.l
	within, leave, err := l.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	if call == nil {
		return nil, fmt.Errorf("%w: there is no call", ErrStep)
	}
	l.mu.Lock()
	at := l.calls[call.ID]
	if at == nil || at.made || at.name != call.Name || !same(at.args, call.Args) { // the transcript has every call before it is made
		l.mu.Unlock()
		return nil, fmt.Errorf("%w: no ToolCall step announced this call of %q", ErrStep, call.Name)
	}
	at.made = true
	over := l.made >= l.Budget.ToolCalls
	if l.made++; over {
		l.caps(ToolCalls)
	}
	l.mu.Unlock()
	var r *tools.InvokeResult
	switch {
	case over:
		r = &tools.InvokeResult{Status: tools.Refused, Body: fmt.Sprintf("The run has made the %d calls that it may make. Answer with what is known.", l.Budget.ToolCalls)}
	case !slices.ContainsFunc(l.Offered, func(o tools.ToolSpec) bool { return o.Name == call.Name }):
		r = &tools.InvokeResult{Status: tools.Refused, Body: "The run has no such tool."}
	default:
		if r, err = l.Tools.Invoke(within, l.As, call); err != nil {
			return nil, err
		}
	}
	is := &ToolResult{CallID: call.ID, Result: at.id, Tool: call.Name, Status: r.Status, Body: "[" + at.id + "]\n" + r.Body, Reference: r.Reference, Cut: r.Whole != ""}
	l.mu.Lock()
	at.is, at.whole = is, r.Whole
	l.mu.Unlock()
	return &tools.InvokeResult{Status: r.Status, Body: is.Body, Reference: r.Reference}, nil
}

// same reports whether two arguments are one JSON value.
func same(a, b json.RawMessage) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// turn is the sink of one turn.
type turn struct {
	l      *Live
	closed bool // under l.sending
	answer *Answer
}

// close ends the turn and returns its answer.
func (t *turn) close() *Answer {
	t.l.sending.Lock()
	defer t.l.sending.Unlock()
	t.closed = true
	return t.answer
}

func (t *turn) Send(s *Step) error {
	l := t.l
	l.sending.Lock()
	defer l.sending.Unlock()
	refuse := func(why string, err error) error {
		l.Dropped(why)
		return err
	}
	if err := s.check(l.Handle.ID); err != nil {
		return refuse("malformed", err)
	}
	switch {
	case t.answer != nil:
		return refuse("after-the-answer", ErrEnded)
	case t.closed:
		return refuse("after-the-run", ErrEnded)
	case s.Answer != nil && l.caller.Err() != nil:
		return refuse("answer-of-a-cancelled-run", ErrEnded)
	}
	is, whole := l.completed(s)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(l.ctx), 2*Grace)
	defer cancel()
	if err := l.Keep(ctx, is, whole); err != nil {
		l.mu.Lock()
		l.broken = err
		l.mu.Unlock()
		l.stop(err)
		return err
	}
	if m := is.ModelCall; m != nil && m.Usage != nil {
		_ = l.Model.Report(ctx, m.Request, *m.Usage) // of a request that the run did not make there is nothing to count
	}
	l.mu.Lock()
	l.steps = append(l.steps, is)
	if c := is.ToolCall; c != nil {
		l.calls[c.ID] = &served{id: c.Result, name: c.Name, args: slices.Clone(c.Args)}
	}
	if r := is.ToolResult; r != nil && r.Result != "" { // a step with no result of its own counts for nobody
		if at := l.calls[r.CallID]; at != nil && at.is != nil && !at.told {
			at.told = true
			l.results = append(l.results, at.is)
			slices.SortFunc(l.results, func(a, b *ToolResult) int {
				return cmp.Or(cmp.Compare(len(a.Result), len(b.Result)), strings.Compare(a.Result, b.Result))
			})
		}
	}
	l.mu.Unlock()
	t.answer = is.Answer
	return nil
}

// completed returns a copy of s with what the dispatcher knows of it, and the whole text of a result
// that is cut.
func (l *Live) completed(s *Step) (*Step, string) {
	is, whole := *s, ""
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case s.ModelCall != nil:
		c := *s.ModelCall
		c.Alias, c.Request = "", c.Request+l.before // the harness counts those of its turn
		if of, err := l.Model.Limits(c.Tier); err == nil {
			c.Alias = of.Alias
			l.aliases[of.Alias] = true
		}
		is.ModelCall = &c
	case s.ToolCall != nil:
		c := *s.ToolCall
		l.numbers++
		c.Result = fmt.Sprintf("r%d", l.numbers)
		is.ToolCall = &c
	case s.ToolResult != nil:
		r := ToolResult{CallID: s.ToolResult.CallID, Tool: s.ToolResult.Tool, Status: s.ToolResult.Status, Seen: s.ToolResult.Seen}
		if at := l.calls[r.CallID]; at != nil && at.is != nil {
			r, whole = *at.is, at.whole
			if s.ToolResult.Seen != r.Body {
				r.Seen = s.ToolResult.Seen
			}
		}
		is.ToolResult = &r
	case s.Answer != nil:
		a := *s.Answer
		if a.StoppedBy == Done && l.capped != "" {
			a.StoppedBy = l.capped // the views know better
		}
		if l.asText && a.JSON == nil && object(json.RawMessage(a.Text)) {
			a.JSON = json.RawMessage(a.Text)
		}
		whole = string(a.Opaque)
		is.Answer = &a
	}
	return &is, whole
}

// Waits returns the Wait that err stands for: a refusal of the models or of a lease that ends by
// itself. It returns nil for any other error.
func Waits(err error, now time.Time) *Wait {
	var w *Wait
	var b *llm.Budget
	var full *llmproviders.Overloaded
	switch {
	case errors.As(err, &w):
		return w
	case errors.Is(err, llm.ErrPaused):
		return &Wait{Why: Paused, After: time.Minute}
	case errors.Is(err, llm.ErrSuspended):
		return &Wait{Why: Suspended, After: time.Minute}
	case errors.As(err, &b):
		return &Wait{Why: NoBudget, What: b.Unit.Text(b.Amount), After: max(b.Resets.Sub(now), time.Minute)}
	case errors.As(err, &full):
		return &Wait{Why: NoModel, After: max(full.RetryAfter, time.Minute)}
	}
	return nil
}

// Build runs FirstMessage over the audiences of a tenant and returns the blocks in the order of the
// message, with the question at its end. run calls the hook for one audience, the first of which is
// that of the rows of the process, whose blocks alone keep their stage.
func Build[A any](f *First, audiences []A, run func(A, *First) ([]Block, error)) ([]Block, error) {
	var all []Block
	extras := 0
	for i, aud := range audiences {
		blocks, err := run(aud, f)
		if err != nil {
			return nil, err
		}
		for _, b := range blocks {
			if i > 0 || !slices.Contains(Stages(), b.Stage) {
				b.Stage = StageExtra
			}
			if b.Stage == StageExtra {
				if extras++; extras > MostExtra {
					continue
				}
				b.Text = clip(b.Text, MaxExtra)
			}
			all = append(all, b)
		}
	}
	slices.SortStableFunc(all, func(a, b Block) int {
		return cmp.Compare(slices.Index(Stages(), a.Stage), slices.Index(Stages(), b.Stage))
	})
	if f.Subject != "" && f.By == "" {
		all = append([]Block{{Name: "subject", Text: "Subject: " + f.Subject}}, all...)
	}
	if f.Question != "" {
		all = append(all, Block{Name: "question", Text: f.Question})
	}
	return all, nil
}

// Judge runs RunAnswer over the audiences of a tenant and joins what they return: the first Spec, the
// first Parsed with its contract, every flag, and the first FollowUp.
func Judge[A any](c *Check, audiences []A, run func(A, *Check) (*Checked, error)) (*Checked, error) {
	out := &Checked{}
	for _, aud := range audiences {
		got, err := run(aud, c)
		if err != nil {
			return nil, err
		}
		if got == nil {
			continue
		}
		if out.Spec == nil {
			out.Spec = got.Spec
		}
		if out.Parsed == nil {
			out.Parsed, out.Contract = got.Parsed, got.Contract
		}
		for _, f := range got.Flags {
			if !slices.Contains(out.Flags, f) {
				out.Flags = append(out.Flags, f)
			}
		}
		out.FollowUp = cmp.Or(out.FollowUp, got.FollowUp)
	}
	return out, nil
}
