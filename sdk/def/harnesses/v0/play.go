// SPDX-License-Identifier: Apache-2.0

package harnesses

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Play is a run from its first message to its verdict, as every dispatcher does it once the leases
// are taken and the run is recorded.
type Play struct {
	Task    Task
	Name    string // of the harness, and Is what it says of itself
	Is      *Descriptor
	Instead string
	Pillar  *Pillar
	Rows    KindRows
	History History
	Tiers   TierRange
	// Audience is whom the hooks of the run reach.
	Audience []kernel.Audience
	// First and Judge call the two hooks for the tenant, in one round each (gate.For).
	First func(context.Context, *First) ([]Block, error)
	Judge func(context.Context, *Check) (*Checked, error)
	// Told hears of the first message before the harness does.
	Told func(context.Context, []Block) error
	// Call calls the harness, inside the guard of its row.
	Call func(context.Context, *Request, Sink) error
}

// hookTime bounds one call of a hook.
const hookTime = 30 * time.Second

// Play plays the run. The result is that of a run that ended, badly or well, and the error that of a
// store that is away, or of a refusal that ends by itself (Waits), after which the run starts again.
func (l *Live) Play(p Play) (*Result, error) {
	defer l.End()
	out := &Result{Run: l.Handle.ID, Harness: p.Name, Version: p.Is.Version, Upstream: p.Is.Upstream, Instead: p.Instead, Departures: p.Is.Departures}
	hook := func(ctx context.Context, call func(context.Context) error) error {
		within, cancel := context.WithTimeout(gate.For(ctx, l.Rows), hookTime)
		defer cancel()
		return call(within)
	}
	failed := func(what string, err error) (*Result, error) {
		if l.caller.Err() != nil {
			out.StoppedBy = Cancelled
		} else {
			out.StoppedBy, out.Failure = Failed, fmt.Sprintf("%s: %v", what, err)
		}
		out.Answer, out.Digest = nil, Digest(l.Steps())
		return out, nil
	}
	check := &Check{Task: p.Task, By: p.Rows.Answer, Harness: p.Name}
	req := &Request{Run: l.Handle, Task: p.Task, Persona: p.Pillar.Persona, Rules: p.Pillar.OperatingRules, History: p.History,
		Tools: l.Views().Tools, Model: l.Views().Model, Budget: l.Budget, Tiers: p.Tiers,
		Loop: p.Pillar.Loop, Audience: p.Audience}
	err := hook(l.ctx, func(ctx context.Context) (err error) {
		req.FirstMessage, err = p.First(ctx, &First{Task: p.Task, By: p.Rows.FirstMessage, Tools: slices.Clone(l.Offered)})
		return err
	})
	if err != nil {
		return failed("the first message could not be built", err)
	}
	if p.Rows.Answer != "" { // the checker that the group names says what the answer is to be
		var spec *Checked
		if err = hook(l.ctx, func(ctx context.Context) (err error) { spec, err = p.Judge(ctx, check); return err }); err == nil && spec.Spec != nil && !object(spec.Spec) {
			err = errors.New("it is no JSON Schema")
		}
		if err != nil {
			return failed("the form of the answer could not be asked", err)
		}
		req.Answer = spec.Spec
	}
	if req.Answer != nil && p.Is.Departs(NoAnswerSchema) { // a checker that finds no answer in the text asks once more
		req.FirstMessage, req.Answer = append(slices.Clone(req.FirstMessage), schemaBlock(req.Answer)), nil
		l.mu.Lock()
		l.asText = true
		l.mu.Unlock()
	}
	check.Blocks = req.FirstMessage
	if err := p.Told(context.WithoutCancel(l.ctx), req.FirstMessage); err != nil {
		return nil, err
	}
	var first *Result // of a run that is asked once more
	for {
		answer, by, why, broken := l.Do(func(ctx context.Context, sink Sink) error { return p.Call(ctx, req, sink) })
		if broken != nil {
			return nil, broken
		}
		if first != nil && answer == nil && by != Cancelled { // the first answer stands
			return first, nil
		}
		if w := Waits(why, time.Now()); by == Failed && w != nil && w.Why != NoBudget {
			return nil, w
		}
		if out.StoppedBy = by; answer == nil {
			if out.Digest = Digest(l.Steps()); why != nil {
				out.Failure = why.Error()
			}
		}
		out.Answer = answer
		check.Answer, check.StoppedBy, check.Results = answer, by, l.Results()
		if by == Cancelled {
			return out, nil
		}
		// The deadline of the run is behind some of the answers, and does not bound their check.
		if err := hook(context.WithoutCancel(l.ctx), func(ctx context.Context) (err error) { out.Checked, err = p.Judge(ctx, check); return err }); err != nil {
			return failed("the answer could not be checked", err)
		}
		more := out.Checked.FollowUp
		if more == "" || answer == nil {
			return out, nil
		}
		if first != nil {
			l.Dropped("second-follow-up")
			return out, nil
		}
		left, ok := l.next()
		if !ok {
			l.Dropped("no-step-for-the-follow-up")
			return out, nil
		}
		was := *out
		first = &was
		req = again(req, answer, more)
		req.Budget = left
	}
}

// again is the request of a second turn, which goes on from the first with what is left of the run.
func again(req *Request, said *Answer, more string) *Request {
	next := *req
	next.History = History{Turns: append(slices.Clone(req.History.Turns), Turn{req.FirstMessage, said.Text}), Own: req.History.Own + 1, Opaque: said.Opaque}
	next.FirstMessage = []Block{{Name: "follow-up", Text: more}}
	return &next
}

// maxTurns is how many earlier turns a run gets of its conversation.
const maxTurns = 20

// HistoryOf returns the conversation that t continues, from the records that get returns. It is
// ErrNotFound for a run of another agent, kind or actor, as for one that is not there. What a run without an
// answer had read stands in the place of its answer, and the error is ErrTask for one that has not ended or
// never got its first message. get gives the Opaque and the ReadSoFar of a run, and where the run that t follows
// has the first, the conversation stays with the harness that is returned.
func HistoryOf(t *Task, get func(run string) (*Record, error)) (History, *Stays, error) {
	out, stays := History{}, (*Stays)(nil)
	for id := t.Follows; id != "" && len(out.Turns) < maxTurns; {
		r, err := get(id)
		if err != nil {
			return History{}, nil, err
		}
		if r.Task.Agent != t.Agent || r.Task.Kind != t.Kind || r.Task.Actor != t.Actor {
			return History{}, nil, ErrNotFound
		}
		said := r.ReadSoFar
		switch {
		case r.Result.Answer != nil:
			said = r.Result.Answer.Text
			if id == t.Follows && len(r.Opaque) > 0 {
				out.Opaque, stays = r.Opaque, &Stays{r.Result.Harness, r.Result.Version, r.Result.Upstream}
			}
		case said == "" || len(r.First) == 0:
			return History{}, nil, fmt.Errorf("%w: the run %s has nothing to go on from: it has not ended, or it never began", ErrTask, id)
		}
		out.Turns = append(out.Turns, Turn{r.First, said})
		id = r.Task.Follows
	}
	slices.Reverse(out.Turns)
	return out, stays, nil
}

// Choice is how a dispatcher finds the harness of a run.
type Choice[T any] struct {
	// Names are those that the tenant and the pillar select, in this order, "" for one that selects
	// none, and Default is the one of the dispatcher.
	Names   []string
	Default string
	Kind    Kind
	// Look returns the harness of a name with what it says of itself. An error that matches
	// tenants.ErrNotMounted or tenants.ErrUnknown is of one that is not ACTIVE now.
	Look func(ctx context.Context, name string) (T, *Descriptor, error)
	// Cold is how long a selected harness that is not ACTIVE is waited for.
	Cold time.Duration
	// Stays is the harness that the conversation of the run is bound to, nil for none, which then
	// decides over Names and Default.
	Stays *Stays
	// May reports whether a harness that has the kind may do the run (Descriptor.Asks), nil for always.
	// One that may not leaves it to the default one.
	May func(ctx context.Context, is *Descriptor) (bool, error)
}

// lookEvery is how often a harness that is not ACTIVE is looked for.
const lookEvery = 50 * time.Millisecond

// Choose returns the harness of a run by its name, and in instead the one that was selected and did not
// come. A harness that does not have the kind leaves the run to the default one. No other harness
// stands in for the default one: where that is not ACTIVE the error is a *Wait.
func (c Choice[T]) Choose(ctx context.Context) (name string, h T, is *Descriptor, instead string, err error) {
	var none T
	if c.Stays != nil {
		name, h, is, err = c.stay(ctx)
		return name, h, is, "", err
	}
	if want := cmp.Or(c.Names...); want != "" && want != c.Default {
		cold, cancel := context.WithTimeout(ctx, c.Cold)
		defer cancel()
		for {
			h, is, err = c.Look(ctx, want)
			may := err == nil && slices.Contains(is.Kinds, c.Kind)
			if may && c.May != nil {
				if may, err = c.May(ctx, is); err != nil {
					return "", none, nil, "", err
				}
			}
			if may {
				return want, h, is, "", nil
			}
			if err == nil || errors.Is(err, tenants.ErrDisabled) {
				break
			}
			if !errors.Is(err, tenants.ErrNotMounted) && !errors.Is(err, tenants.ErrUnknown) {
				return "", none, nil, "", err
			}
			select {
			case <-time.After(lookEvery):
				continue
			case <-cold.Done():
			}
			if ctx.Err() != nil {
				return "", none, nil, "", ctx.Err()
			}
			break
		}
		instead = want
	}
	h, is, err = c.Look(ctx, c.Default)
	switch {
	case errors.Is(err, tenants.ErrNotMounted) || errors.Is(err, tenants.ErrUnknown) || errors.Is(err, tenants.ErrDisabled):
		return "", none, nil, "", &Wait{Why: NoHarness, What: c.Default, After: time.Minute}
	case err != nil:
		return "", none, nil, "", err
	case !slices.Contains(is.Kinds, c.Kind):
		return "", none, nil, "", fmt.Errorf("%w: the default harness %s has no runs of the kind %s", ErrTask, c.Default, c.Kind)
	}
	if c.May != nil {
		if may, err := c.May(ctx, is); err != nil {
			return "", none, nil, "", err
		} else if !may {
			return "", none, nil, "", fmt.Errorf("%w: the default harness %s reads with a credential of its own, and the person who asks may not read all that this reads", ErrTask, c.Default)
		}
	}
	return c.Default, h, is, instead, nil
}

// Clone returns a copy of a step, for whoever keeps it.
func (s *Step) Clone() *Step {
	b, err := json.Marshal(s)
	out := &Step{}
	if err == nil {
		err = json.Unmarshal(b, out)
	}
	if err != nil {
		panic(fmt.Errorf("harnesses: a step does not survive its JSON: %w", err)) // each field has a form
	}
	out.Run = s.Run
	return out
}
