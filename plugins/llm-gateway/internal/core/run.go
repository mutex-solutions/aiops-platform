// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// view is what the row serves under llm.
type view struct{ g *gateway }

// run is one opening of a run. The counts of a run in process are in s; those of a run of an
// instance are in its row, since its calls come to any replica.
type run struct {
	g      *gateway
	c      *kernel.Context // whose fiber the leases are of
	tenant tenants.Handle
	tiers  []llm.Tier
	id     state     // as it was opened, whose counts nobody reads
	ends   time.Time // the deadline, on the clock of this process
	scope  *kernel.EffectHandle

	report sync.Mutex // one Report at a time

	mu     sync.Mutex
	s      state         // with the counts, of a run of an instance only those at its end
	freed  bool          // s has those
	last   limiter.Lease // held for the last request, nil without one
	cause  error         // of the end, nil while the run is open
	flying map[*context.CancelFunc]bool
	idle   chan struct{} // closed once the run has ended and nothing is flying, where Close waits
	clean  map[string]string
	seen   time.Time // when the row of the instance last said that the run is open
}

// begin files the run with the gateway.
func (r *run) begin(left time.Duration) {
	r.mu.Lock()
	r.ends, r.flying, r.clean, r.seen = time.Now().Add(left), map[*context.CancelFunc]bool{}, map[string]string{}, r.g.clk.Now()
	r.mu.Unlock()
	r.g.mu.Lock()
	r.g.open[r] = r.id.Instance != ""
	r.g.mu.Unlock()
	r.g.poke()
}

func (g *gateway) forget(r *run) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.open, r)
}

// end ends the run, and the calls of it that are in flight. The first cause stays.
func (r *run) end(cause error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cause == nil {
		r.cause = cause
	}
	for cancel := range r.flying {
		(*cancel)()
	}
}

// over is the refusal of a run that has ended, nil while it is open. r.mu is held. The fiber of c is
// asked, since the kernel drops the effect of a run that it had not set up when that began to leave.
func (r *run) over() error {
	if r.cause == nil && r.c.Std().Err() != nil {
		r.cause = llm.ErrNoRun
	}
	if r.cause == nil && !time.Now().Before(r.ends) {
		r.cause = &llm.Cap{Name: llm.CapDeadline, Limit: r.id.Ends.UTC().Format(time.RFC3339)}
	}
	return r.cause
}

// ended is over for a caller that holds nothing, and whether the run is at rest.
func (r *run) ended() (cause error, rests bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.over(), len(r.flying) == 0
}

// fly counts a call in, and returns the context that it runs under, which ends with the run, and
// what counts it out.
func (r *run) fly(ctx context.Context) (context.Context, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.over(); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithDeadline(tenants.With(ctx, r.tenant), r.ends)
	r.flying[&cancel] = true
	return ctx, func() {
		cancel()
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.flying, &cancel)
		if len(r.flying) == 0 && r.idle != nil {
			close(r.idle)
			r.idle = nil
		}
	}, nil
}

// rest waits until nothing of a run that has ended is in flight.
func (r *run) rest(ctx context.Context) error {
	r.mu.Lock()
	if len(r.flying) == 0 {
		r.mu.Unlock()
		return nil
	}
	if r.idle == nil {
		r.idle = make(chan struct{})
	}
	idle := r.idle
	r.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// money is a part of the budget of a day that a request holds.
type money struct {
	limiter.Lease
	n   int64
	day string
}

func leaseName(unit llm.Unit, day string) string { return "llm-gateway/" + string(unit) + "/" + day }

// take takes n of the budget of the day, for a run that opens or for one of its requests, or returns
// *llm.Budget. What is held for the life of a run goes back when nobody ends it, and the rest stays.
func (g *gateway) take(ctx context.Context, c *kernel.Context, n int64, opens bool) (*money, error) {
	l, err := g.tenants.Limits(ctx)
	if err != nil {
		return nil, err
	}
	amount, ok := l.ModelBudget[string(g.Unit)]
	if !ok {
		amount = g.Amount
	}
	amount = max(0, min(amount, limiter.MaxLimit))
	now := g.clk.Now().UTC()
	day := now.Format(time.DateOnly)
	lease, err := g.leases.Acquire(c, ctx, limiter.Request{Name: leaseName(g.Unit, day), Amount: n, Limit: amount, Keep: !opens || g.Unit == llm.Runs})
	b, refused := budgetRow{day, string(g.Unit), amount}, time.Time{}
	if errors.Is(err, limiter.ErrLimit) {
		refused, err = now, &llm.Budget{Unit: g.Unit, Amount: amount, Needed: n, Resets: now.Truncate(24 * time.Hour).Add(24 * time.Hour)}
	} else if err != nil {
		return nil, err
	}
	if opens || err != nil {
		if noted := g.note(ctx, b, refused); noted != nil {
			g.log.WarnContext(ctx, "the budget of the day is not written down; the lease alone holds it", "error", noted)
		}
	}
	if err != nil {
		return nil, err
	}
	return &money{lease, n, day}, nil
}

// spend charges n of the day past every limit: what a request cost above the price that was held
// for it, and the last request, for which at least n is held apart until this returns.
func (g *gateway) spend(ctx context.Context, c *kernel.Context, day string, n int64) (*money, error) {
	l, err := g.leases.Acquire(c, ctx, limiter.Request{Name: leaseName(g.Unit, day), Amount: n, Limit: limiter.MaxLimit, Keep: true})
	return &money{l, n, day}, err
}

// pay ends m with what was spent.
func (g *gateway) pay(ctx context.Context, c *kernel.Context, m *money, spent int64) {
	if m == nil {
		return
	}
	err := m.Release(ctx, min(spent, m.n))
	if more := spent - m.n; err == nil && more > 0 {
		if m, err = g.spend(ctx, c, m.day, more); err == nil {
			err = m.Release(ctx, more)
		}
	}
	if err != nil {
		g.log.WarnContext(ctx, "what a request did not use of the budget stays charged, or is given back later", "error", err)
	}
}

func (v view) Open(c *kernel.Context, ctx context.Context, r llm.Run) (llm.View, error) {
	g := v.g
	h, leave, err := g.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	if err := r.Check(); err != nil {
		return nil, err
	}
	if err := g.stopped(ctx); err != nil {
		return nil, err
	}
	o := &run{g: g, c: c, tenant: h, tiers: llm.Between(r.Lowest, r.Highest), s: state{Instance: r.Instance, Opening: rand.Text(), Run: r.ID,
		Pillar: r.Pillar, Kind: r.Kind, Lowest: string(r.Lowest), Highest: string(r.Highest), Ends: g.clk.Now().Add(r.Caps.Deadline),
		StepsCap: int64(r.Caps.Steps), InputCap: r.Caps.InputTokens, OutputCap: r.Caps.OutputTokens}}
	need := int64(1)
	if g.Unit == llm.USD {
		for _, t := range o.tiers {
			e := g.Serves[t]
			o.s.Reserve = max(o.s.Reserve, e.Price.most(e.ContextTokens, e.OutputTokens))
		}
		need = o.s.Reserve
	}
	m, err := g.take(ctx, c, need, true)
	if err != nil {
		return nil, err
	}
	o.s.Day = m.day
	if r.Instance != "" {
		now := g.clk.Now()
		err = g.changeKey(ctx, r.Instance, func(s *state) error {
			if s.open(now) {
				return llm.ErrInstance
			}
			o.s.Hash, o.s.Created, o.s.Until = s.Hash, s.Created, now.Add(term)
			*s = o.s
			return nil
		})
	}
	if err != nil {
		g.pay(ctx, c, m, 0)
		return nil, err
	}
	if g.Unit == llm.USD {
		o.last = m.Lease
	} else {
		g.pay(ctx, c, m, 1) // the run stays counted
	}
	o.id = o.s
	o.scope, err = c.RequestEffectScope("llm run", func(es *kernel.EffectScope) error {
		return es.Defer("llm run", func(context.Context) error { o.end(llm.ErrNoRun); return nil }) // and watch forgets it
	})
	if err != nil { // the fiber of c is leaving, and its leases with it
		if r.Instance != "" {
			err = errors.Join(err, g.free(ctx, o))
		}
		return nil, err
	}
	o.begin(r.Caps.Deadline)
	return opened{o}, nil
}

// change changes the counts of the run, and returns llm.ErrNoRun where the row of the instance is
// of another run by now.
func (r *run) change(ctx context.Context, change func(*state) error) error {
	if r.id.Instance == "" {
		r.mu.Lock()
		defer r.mu.Unlock()
		return change(&r.s)
	}
	err := r.g.changeKey(ctx, r.id.Instance, func(s *state) error {
		if s.Opening != r.id.Opening {
			return llm.ErrNoRun
		}
		return change(s)
	})
	if errors.Is(err, llm.ErrInstance) {
		return llm.ErrNoRun // the key was dropped
	}
	return err
}

// request is one request, with what it may use at most.
type request struct {
	e       *Entry
	tier    llm.Tier
	in, out int64
	price   int64
	paid    *money // nil in a budget of runs, and before a last request is sent
	last    bool   // it is paid with what the run holds for its last one
	reserve int64  // which was that much

	says    *llm.Request // as it leaves
	n       int64        // its number, 0 until it reached a model
	started time.Time    // then
	owes    bool         // the model may have counted tokens that nobody told
}

func capped(name string, limit int64) error { return &llm.Cap{Name: name, Limit: fmt.Sprint(limit)} }

// admit holds the caps and the budget for a request whose text has size bytes.
func (r *run) admit(ctx context.Context, t llm.Tier, req *llm.Request, size int64) (*request, error) {
	if !slices.Contains(r.tiers, t) {
		return nil, fmt.Errorf("%w: %q", llm.ErrTier, t)
	}
	e := r.g.Serves[t]
	q := &request{e: e, tier: t, in: llm.Estimate(size)}
	err := r.change(ctx, func(s *state) error {
		q.out = min(e.OutputTokens, s.OutputCap-s.Output)
		if req.MaxTokens > 0 {
			q.out = min(q.out, int64(req.MaxTokens))
		}
		switch {
		case s.Steps >= s.StepsCap, s.Steps == s.StepsCap-1 && len(req.Tools) > 0:
			return capped(llm.CapSteps, s.StepsCap)
		case q.in > s.InputCap-s.Input:
			return capped(llm.CapInputTokens, s.InputCap)
		case q.in > e.ContextTokens:
			return capped(llm.CapContext, e.ContextTokens)
		case q.out <= 0:
			return capped(llm.CapOutputTokens, s.OutputCap)
		}
		q.price = e.Price.most(min(tokensAtMost(req, size), e.ContextTokens), q.out)
		s.Steps, s.Input, s.Output, s.Cost = s.Steps+1, s.Input+q.in, s.Output+q.out, s.Cost+q.price
		return nil
	})
	if err != nil || r.g.Unit == llm.Runs {
		return q, err
	}
	q.paid, err = r.g.take(ctx, r.c, q.price, false)
	var spent *llm.Budget
	if errors.As(err, &spent) && len(req.Tools) == 0 {
		if held := r.change(ctx, func(s *state) error { q.reserve, s.Reserve = s.Reserve, 0; return nil }); held != nil {
			err = held
		} else if q.reserve > 0 {
			q.last, err = true, nil
		}
	}
	if err != nil {
		r.giveBack(ctx, q)
	}
	return q, err
}

// after is the context of what is still to do for a request whose own has ended.
func after(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
}

// giveBack undoes the admission of a request that reached no model.
func (r *run) giveBack(ctx context.Context, q *request) {
	ctx, cancel := after(ctx)
	defer cancel()
	err := r.change(ctx, func(s *state) error {
		s.Steps, s.Input, s.Output, s.Cost = s.Steps-1, s.Input-q.in, s.Output-q.out, s.Cost-q.price
		if q.last {
			s.Reserve = q.reserve
		}
		return nil
	})
	if err != nil && !errors.Is(err, llm.ErrNoRun) {
		r.g.log.WarnContext(ctx, "a request that reached no model stays counted in its run", "run", r.id.Run, "error", err)
	}
	r.g.pay(ctx, r.c, q.paid, 0)
	q.paid = nil
}

// reach writes down that the request goes to the model, before it does. A crash leaves the row in
// flight with the most that the request may cost, as the lease of its price stays charged.
func (r *run) reach(ctx context.Context, q *request) error {
	n := int64(0)
	if err := r.change(ctx, func(s *state) error {
		if s.Requests++; s.Requests == 1 {
			s.First = q.says.Digest()
		}
		n = s.Requests
		return nil
	}); err != nil {
		return err
	}
	q.started = r.g.clk.Now()
	if _, err := exec(ctx, r.g, addUsage, usageRow{Run: r.id.Run, Opening: r.id.Opening, Request: n, Alias: q.e.Alias, Model: q.e.Model, Tier: string(q.tier),
		Input: q.in, Output: q.out, CountedBy: "estimate", Cost: q.price, InputRate: q.e.Price.Input, CachedRate: q.e.Price.Cached, OutputRate: q.e.Price.Output,
		Started: q.started, Ended: "in flight"}); err != nil {
		return err // its number is not given again
	}
	if q.n = n; !q.last {
		return nil
	}
	// The price of the last request is charged first, so that a crash leaves it, and only then is
	// what the run held given back. In between the day holds both, and refuses a little early.
	paid, err := r.g.spend(ctx, r.c, r.id.Day, q.price)
	if err != nil {
		return err
	}
	q.paid = paid
	r.mu.Lock()
	held := r.last
	r.last = nil
	r.mu.Unlock()
	if held != nil { // on another replica than the opener's it goes back with Close
		r.g.pay(ctx, r.c, &money{Lease: held}, 0)
	}
	return nil
}

// settle puts what the request used in the place of what it might have.
func (r *run) settle(ctx context.Context, q *request, tap *tap, err error) {
	ctx, cancel := after(ctx)
	defer cancel()
	if q.n == 0 {
		r.giveBack(ctx, q)
		return
	}
	g, u, by, model := r.g, llmproviders.Usage{}, "none", cmp.Or(tap.model, q.e.Model)
	if tap.used.Counted() {
		u, by = *tap.used, "provider"
	} else if q.owes {
		u, by = llmproviders.Usage{InputTokens: q.in, OutputTokens: llm.Estimate(tap.bytes)}, "estimate"
	}
	cost, ended := q.e.Price.cost(u), string(tap.finish)
	if by == "estimate" {
		cost = q.price // the model may bill for all that it was allowed, as after a crash
	}
	over, _ := r.ended()
	cut := over != nil
	var full *llmproviders.Overloaded
	switch {
	case err == nil && ended != "":
	case cut || errors.Is(err, context.Canceled):
		ended = "cancelled"
	case errors.As(err, &full):
		ended = "overloaded"
	case errors.Is(err, llmproviders.ErrRequest):
		ended = "refused"
	default:
		ended = "failed"
	}
	failed := r.change(ctx, func(s *state) error {
		s.Input, s.Cached, s.Output, s.Cost = s.Input+u.InputTokens-q.in, s.Cached+u.CachedTokens, s.Output+u.OutputTokens-q.out, s.Cost+cost-q.price
		if q.last && q.paid == nil {
			s.Reserve = q.reserve
		}
		return nil
	})
	if errors.Is(failed, llm.ErrNoRun) {
		failed = nil // the run was closed on another replica, with this request at its most
	}
	_, written := exec(ctx, g, endUsage, usageRow{Run: r.id.Run, Opening: r.id.Opening, Request: q.n, Model: model, Input: u.InputTokens, Cached: u.CachedTokens,
		Output: u.OutputTokens, CountedBy: by, Cost: cost, Took: g.clk.Now().Sub(q.started).Milliseconds(), Ended: ended})
	if failed = errors.Join(failed, written); failed != nil {
		g.log.ErrorContext(ctx, "a model call is not written down whole: its row stays in flight, at the most that it may have cost", "run", r.id.Run, "request", q.n, "error", failed)
	}
	g.pay(ctx, r.c, q.paid, cost)
	g.requests.Record(ctx, 1, q.e.Alias, ended)
	g.tokens.Record(ctx, float64(u.InputTokens), q.e.Alias, "input")
	g.tokens.Record(ctx, float64(u.OutputTokens), q.e.Alias, "output")
}

// stream serves one request of the run.
func (r *run) stream(ctx context.Context, t llm.Tier, req *llm.Request, out llmproviders.ChunkSink) error {
	within, land, err := r.fly(ctx)
	if err != nil {
		return err
	}
	defer land()
	if err = r.answer(within, t, req, out); err == nil || within.Err() == nil && !errors.Is(err, guard.ErrLeaving) || ctx.Err() != nil {
		return err
	}
	if r.g.act.Std().Err() != nil { // it ends the fibers that opened the runs too
		return fmt.Errorf("llm-gateway unloads: %w", kernel.ErrInactive)
	}
	if over, _ := r.ended(); over != nil {
		return over
	}
	return err
}

func (r *run) answer(ctx context.Context, t llm.Tier, req *llm.Request, out llmproviders.ChunkSink) (err error) {
	if err := r.g.stopped(ctx); err != nil {
		return err
	}
	if err := req.Check(); err != nil {
		return err
	}
	size := req.Size()
	q, err := r.admit(ctx, t, req, size)
	if err != nil {
		return err
	}
	tap := &tap{to: out}
	defer func() {
		if q != nil {
			r.settle(ctx, q, tap, err)
		}
	}()
	again := func(t llm.Tier, size int64) error {
		r.giveBack(ctx, q)
		if q, err = r.admit(ctx, t, req, size); err != nil {
			q = nil
		}
		return err
	}
	to, err := r.g.asked(ctx, llm.Asked{Run: r.id.Run, Pillar: r.id.Pillar, Kind: r.id.Kind, Tier: t, Tools: len(req.Tools) > 0, InputTokens: q.in, OutputTokens: q.out})
	if err != nil {
		return err
	}
	if to != t {
		if err := again(to, size); err != nil {
			return err
		}
	}
	// The scrub is the last step before the model, so no listener can skip it.
	clean, err := req.Scrubbed(func(s string) (string, error) { return r.scrub(ctx, s) })
	if err != nil {
		return err
	}
	if grown := clean.Size(); grown > size {
		if err := again(to, grown); err != nil {
			return err
		}
	}
	q.says = clean
	return r.send(ctx, q, clean, tap)
}

// scrub scrubs a text once in the life of the run: each request holds the texts of the one before.
func (r *run) scrub(ctx context.Context, s string) (string, error) {
	r.mu.Lock()
	out, ok := r.clean[s]
	r.mu.Unlock()
	if ok {
		return out, nil
	}
	out, err := r.g.pii.Scrub(ctx, s)
	if err == nil {
		r.mu.Lock()
		r.clean[s] = out
		r.mu.Unlock()
	}
	return out, err
}

// The tries of an overloaded model (ADR-012 decision 4): so many after the first, and so long in
// all.
const (
	tries   = 3
	waitAll = 10 * time.Second
)

// errFailed stands for the error of a model in the log of the guard: what an upstream says of a
// request may repeat a part of it, and no log holds one (ADR-012 decision 10).
var errFailed = errors.New("the model failed; the rows of llm_usage say when")

// send makes the call. An overload before the first chunk is tried again, briefly; nothing else is.
func (r *run) send(ctx context.Context, q *request, req *llm.Request, tap *tap) error {
	g, body, waited := r.g, req.For(q.e.Model), time.Duration(0)
	body.MaxTokens = int(q.out)
	target, err := tenants.Entry[llmproviders.Provider]{}, g.trees(ctx)
	if err == nil {
		target, err = g.table.Lookup(ctx, q.e.Provider)
	}
	if err != nil {
		return fmt.Errorf("llm-gateway: the provider of the model %s: %w", q.e.Alias, err)
	}
	held, stop := guard.While(ctx, target.Std, g.act.Std(), r.c.Std())
	defer stop()
	for try := 0; ; try++ {
		ran, answered := false, error(nil)
		var full *llmproviders.Overloaded
		err := q.e.guard.Do(held, r.tenant.Tenant(), cmp.Or(target.Row, target.Name), target.Enter, func(ctx context.Context) error {
			if q.n == 0 {
				if answered = r.reach(ctx, q); answered != nil {
					return nil // the database's failure is not the model's
				}
			}
			ran, q.owes = true, true
			answered = target.Value.Stream(ctx, body, tap)
			refused := errors.As(answered, &full) || errors.Is(answered, llmproviders.ErrRequest) // by an upstream that works
			if refused || errors.Is(answered, llmproviders.ErrUntaken) {
				q.owes = tap.sent
			}
			if refused {
				return nil
			}
			if answered != nil && tap.deaf == nil { // a caller that takes no more says nothing of the model
				return errFailed
			}
			return nil
		}, "alias", q.e.Alias)
		if err == nil || err == errFailed {
			err = answered
		}
		if !ran && errors.Is(err, guard.ErrBusy) {
			full = &llmproviders.Overloaded{Reason: fmt.Sprintf("the calls of the model %s are at their limit, %d", q.e.Alias, q.e.Parallel)}
			err = full
		}
		if full == nil || tap.sent || try == tries {
			return err
		}
		wait := cmp.Or(full.RetryAfter, time.Second<<try)
		if waited += wait; waited > waitAll {
			return err
		}
		if t, failed := g.clk.After(g.act, wait); failed != nil {
			return err
		} else {
			select {
			case <-t.C():
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			}
		}
	}
}

// tap passes the chunks on and keeps what the meter needs of them.
type tap struct {
	to     llmproviders.ChunkSink
	sent   bool
	bytes  int64
	model  string
	finish llmproviders.Finish
	used   *llmproviders.Usage
	deaf   error // of to
}

func (t *tap) Send(k *llmproviders.Chunk) error {
	t.sent, t.bytes = true, t.bytes+int64(len(k.Text))
	for _, c := range k.ToolCalls {
		t.bytes += int64(len(c.Name) + len(c.Arguments))
	}
	if k.Finish != "" {
		t.finish, t.model = k.Finish, k.Model
	}
	if k.Usage != nil {
		u := *k.Usage
		t.used = &u
	}
	err := t.to.Send(k)
	if err != nil {
		t.deaf = err
	}
	return err
}

// opened is the llm.View of a run that was opened here.
type opened struct{ r *run }

func (o opened) Stream(ctx context.Context, t llm.Tier, req *llm.Request, out llmproviders.ChunkSink) error {
	_, leave, err := o.r.g.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	return o.r.stream(ctx, t, req, out)
}

func (o opened) Limits(t llm.Tier) (llm.Limits, error) {
	leave, ok := o.r.g.act.Enter()
	if !ok {
		return llm.Limits{}, kernel.ErrInactive
	}
	defer leave()
	if !slices.Contains(o.r.tiers, t) {
		return llm.Limits{}, fmt.Errorf("%w: %q", llm.ErrTier, t)
	}
	e := o.r.g.Serves[t]
	return llm.Limits{Alias: e.Alias, ContextTokens: e.ContextTokens, OutputTokens: e.OutputTokens}, nil
}

func (o opened) Report(ctx context.Context, n int, u llmproviders.Usage) error {
	r := o.r
	_, leave, err := r.g.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	ctx = tenants.With(ctx, r.tenant)
	r.report.Lock()
	defer r.report.Unlock()
	was, err := exec(ctx, r.g, getUsage, usageKey{r.id.Run, r.id.Opening, int64(n)})
	if errors.Is(err, sql.ErrNotFound) {
		return fmt.Errorf("%w: %d", llm.ErrNoRequest, n)
	}
	if err != nil || was.CountedBy != "estimate" && was.CountedBy != "harness" || was.Ended == "in flight" || !u.Counted() {
		return err // the figure of the provider stands, and so does what is still open
	}
	is := was
	is.Input, is.Output, is.CountedBy = max(was.Input, u.InputTokens), max(was.Output, u.OutputTokens), "harness"
	// What is charged is the highest price of the request, or what an earlier report passed it by.
	is.Cost = max(was.Cost, Price{was.InputRate, was.CachedRate, was.OutputRate}.cost(llmproviders.Usage{InputTokens: is.Input, OutputTokens: is.Output}))
	if is.Input == was.Input && is.Output == was.Output {
		return nil
	}
	if _, err := exec(ctx, r.g, endUsage, is); err != nil {
		return err
	}
	if more := is.Cost - was.Cost; more > 0 {
		m, err := r.g.spend(ctx, r.c, was.Started.UTC().Format(time.DateOnly), more)
		if err != nil {
			return err
		}
		r.g.pay(ctx, r.c, m, more)
	}
	err = r.change(ctx, func(s *state) error {
		s.Input, s.Output, s.Cost = s.Input+is.Input-was.Input, s.Output+is.Output-was.Output, s.Cost+is.Cost-was.Cost
		return nil
	})
	if errors.Is(err, llm.ErrNoRun) {
		return nil // the row has it, and the counts of the run are over
	}
	return err
}

func (o opened) Close(ctx context.Context) (llm.Totals, error) {
	r, g := o.r, o.r.g
	_, leave, err := g.enter(ctx)
	if err != nil {
		return llm.Totals{}, err
	}
	defer leave()
	ctx = tenants.With(ctx, r.tenant)
	r.end(llm.ErrNoRun)
	if err = r.rest(ctx); err == nil && r.id.Instance != "" {
		err = g.free(ctx, r)
	}
	r.mu.Lock()
	last, totals := r.last, r.s.totals()
	if err == nil {
		r.last = nil
	}
	r.mu.Unlock()
	if err != nil {
		return totals, err
	}
	if last != nil {
		g.pay(ctx, r.c, &money{Lease: last}, 0)
	}
	g.forget(r)
	_ = r.scope.RequestWithdraw()
	return totals, nil
}
