// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the llm definition. It answers from cassettes, or with
// what a test says, and a request that it has no answer for fails (07-c4-plugin-sdk.md section
// 8.1). It keeps the contract of the gateway with fixed policies: one model for every tier, a scrub
// that knows one text, a budget of 100 runs or 20 USD, no wait between two tries of an overloaded
// model, and no listener of the hooks. It imports the standard library, sdk/kernel and definitions.
package fake

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Seed is the text that the fake scrubs, and Scrubbed what the model sees in its place.
const (
	Seed     = "alice@example.com"
	Scrubbed = "email-7q2k"
	// Word is another one, which has the form of a name.
	Word = "192.0.2.7"
)

var scrubbed = strings.NewReplacer(Seed, Scrubbed, Word, "ip-4m1x")

// The limits of the one model. In the unit USD a token in costs a millionth of a dollar, a cached
// one a tenth of that and a token out two.
const (
	Alias         = "default"
	ContextTokens = 1000
	OutputTokens  = 100
)

// Answer is what the model answers with.
type Answer = func(ctx context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error

// Fake holds what outlives an activation of its plugin.
type Fake struct {
	calllog.Log

	mu        sync.Mutex
	model     string
	unit      llm.Unit
	now       time.Time
	answer    Answer
	paused    bool
	suspended map[string]bool
	amount    map[string]int64
	held      map[string]int64    // by tenant and day
	keys      map[[2]string]*view // by tenant and instance: nil while no run is open
	open      map[*view]bool      // the runs
	asked     []*llmproviders.CompletionRequest
}

// New returns the fake, with a model whose price is zero, and the plugin that provides llm.Key.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{model: "fake-model", unit: llm.Runs, now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), suspended: map[string]bool{}, amount: map[string]int64{},
		held: map[string]int64{}, keys: map[[2]string]*view{}, open: map[*view]bool{},
		answer: func(context.Context, *llmproviders.CompletionRequest, llmproviders.ChunkSink) error {
			return errors.New("llm fake: the test gives no answer to this request; use Answer or Replay")
		}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/llm-fake", Provides: []kernel.AnyKey{llm.Key},
		Apply: func(c *kernel.Context, _ any) error { return llm.Key.Provide(c, gateway{f, c}) }})
}

// Answer sets what the model answers from now on.
func (f *Fake) Answer(a Answer) { f.set(func() { f.answer = a }) }

// Replay has the model answer from cassettes. A request that none holds fails.
func (f *Fake) Replay(tapes ...*llmproviders.Cassette) {
	f.Answer(llmproviders.NewReplay(tapes...).Stream)
}

// Model sets the id of the model, which a cassette holds, and the unit of the budget: USD gives it a
// price.
func (f *Fake) Model(id string, u llm.Unit) { f.set(func() { f.model, f.unit = id, u }) }

// Pause sets agents-paused, or ends it.
func (f *Fake) Pause(on bool) { f.set(func() { f.paused = on }) }

// Suspend makes a tenant suspended, or active.
func (f *Fake) Suspend(tenant string, on bool) { f.set(func() { f.suspended[tenant] = on }) }

// Budget sets the amount of a day for a tenant.
func (f *Fake) Budget(tenant string, amount int64) { f.set(func() { f.amount[tenant] = amount }) }

// Advance moves the clock, which says what day it is.
func (f *Fake) Advance(d time.Duration) { f.set(func() { f.now = f.now.Add(d) }) }

// Requests returns every request that the model got, in order.
func (f *Fake) Requests() []*llmproviders.CompletionRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

// Inventory lists the runs that are open, sorted.
func (f *Fake) Inventory() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for v := range f.open {
		if v.ctx.Err() == nil {
			out = append(out, "run "+v.run.ID+" of "+v.tenant)
		}
	}
	slices.Sort(out)
	return out
}

func (f *Fake) set(do func()) { f.mu.Lock(); defer f.mu.Unlock(); do() }

type gateway struct {
	f   *Fake
	act *kernel.Context
}

// enter takes the lease of a call and returns its tenant.
func (g gateway) enter(ctx context.Context, method string) (tenant string, leave func(), err error) {
	leave, ok := g.act.Enter()
	if !ok {
		return "", nil, kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	g.f.Add(ctx, method)
	if h.Tenant() == "" {
		leave()
		return "", nil, tenants.ErrNoTenant
	}
	return h.Tenant(), leave, nil
}

// stopped returns the refusal of a pause or a suspension. f.mu is held.
func (f *Fake) stopped(tenant string) error {
	switch {
	case f.paused:
		return llm.ErrPaused
	case f.suspended[tenant]:
		return llm.ErrSuspended
	}
	return nil
}

// take takes n of the budget of the day, or returns *llm.Budget. f.mu is held.
func (f *Fake) take(tenant string, n int64) (day string, err error) {
	day = tenant + " " + f.now.Format(time.DateOnly)
	amount, ok := f.amount[tenant]
	if !ok {
		amount = map[llm.Unit]int64{llm.Runs: 100, llm.USD: 20e6}[f.unit]
	}
	if f.held[day]+n > amount {
		return "", &llm.Budget{Unit: f.unit, Amount: amount, Needed: n, Resets: f.now.Truncate(24 * time.Hour).Add(24 * time.Hour)}
	}
	f.held[day] += n
	return day, nil
}

func price(in, cached, out int64) int64 { return (10*(in-cached) + cached + 20*out + 9) / 10 }

const lastRequest = ContextTokens + 2*OutputTokens

func (g gateway) Open(c *kernel.Context, ctx context.Context, r llm.Run) (llm.View, error) {
	tenant, leave, err := g.enter(ctx, "Open")
	if err != nil {
		return nil, err
	}
	defer leave()
	if err := r.Check(); err != nil {
		return nil, err
	}
	f := g.f
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.stopped(tenant); err != nil {
		return nil, err
	}
	at := [2]string{tenant, r.Instance}
	if now, ok := f.keys[at]; r.Instance != "" && (!ok || now != nil && now.ctx.Err() == nil) {
		return nil, llm.ErrInstance
	}
	v := &view{g: g, tenant: tenant, run: r}
	n := int64(1)
	if f.unit == llm.USD {
		n, v.reserve = lastRequest, lastRequest
	}
	if v.day, err = f.take(tenant, n); err != nil {
		return nil, err
	}
	end := &llm.Cap{Name: llm.CapDeadline, Limit: r.Caps.Deadline.String()}
	timed, cancel := context.WithTimeoutCause(g.act.Std(), r.Caps.Deadline, end)
	v.ctx, v.stop = context.WithCancelCause(timed)
	context.AfterFunc(c.Std(), func() { v.stop(llm.ErrNoRun) })
	context.AfterFunc(v.ctx, cancel)
	if f.open[v] = true; r.Instance != "" {
		f.keys[at] = v
	}
	return v, nil
}

func (g gateway) MakeKey(ctx context.Context, instance string) (string, error) {
	tenant, leave, err := g.enter(ctx, "MakeKey")
	if err != nil {
		return "", err
	}
	defer leave()
	if err := llm.CheckInstance(instance); err != nil {
		return "", err
	}
	g.f.set(func() { g.f.drop(tenant, instance); g.f.keys[[2]string{tenant, instance}] = nil })
	secret := make([]byte, 32)
	rand.Read(secret)
	return "aiops-vk." + tenant + "." + base64.RawURLEncoding.EncodeToString(secret), nil
}

func (g gateway) DropKey(ctx context.Context, instance string) error {
	tenant, leave, err := g.enter(ctx, "DropKey")
	if err != nil {
		return err
	}
	defer leave()
	g.f.set(func() { g.f.drop(tenant, instance) })
	return nil
}

func (f *Fake) drop(tenant, instance string) {
	at := [2]string{tenant, instance}
	if v := f.keys[at]; v != nil {
		v.stop(llm.ErrNoRun)
	}
	delete(f.keys, at)
}

// view is one run. What follows reserve is guarded by the lock of the fake.
type view struct {
	g      gateway
	tenant string
	run    llm.Run
	ctx    context.Context
	stop   context.CancelCauseFunc

	day     string
	reserve int64 // what is held for the last request
	flying  sync.WaitGroup
	closed  bool
	steps   int
	totals  llm.Totals // with the most that the requests in flight may use
	guessed map[int]guessed
}

// guessed is a request that the model did not count, with what is charged for it.
type guessed struct {
	llmproviders.Usage
	paid int64
}

func (v *view) Limits(t llm.Tier) (llm.Limits, error) {
	leave, ok := v.g.act.Enter()
	if !ok {
		return llm.Limits{}, kernel.ErrInactive
	}
	defer leave()
	if !slices.Contains(llm.Between(v.run.Lowest, v.run.Highest), t) {
		return llm.Limits{}, llm.ErrTier
	}
	return llm.Limits{Alias: Alias, ContextTokens: ContextTokens, OutputTokens: OutputTokens}, nil
}

// call is a request that was admitted.
type call struct {
	n             int
	in, out, held int64
	answer        Answer
	model         string
	paid          string // the day that held is charged to, "" for what was held for the last request
}

// admit takes what the request may use at most.
func (v *view) admit(t llm.Tier, r *llm.Request) (*call, error) {
	f, caps := v.g.f, v.run.Caps
	f.mu.Lock()
	defer f.mu.Unlock()
	if v.closed || v.ctx.Err() != nil {
		return nil, cmp.Or(context.Cause(v.ctx), llm.ErrNoRun)
	}
	if err := f.stopped(v.tenant); err != nil {
		return nil, err
	}
	if !slices.Contains(llm.Between(v.run.Lowest, v.run.Highest), t) {
		return nil, llm.ErrTier
	}
	c := &call{in: r.Estimate(), answer: f.answer, model: f.model, out: min(OutputTokens, caps.OutputTokens-v.totals.OutputTokens)}
	if r.MaxTokens > 0 {
		c.out = min(c.out, int64(r.MaxTokens))
	}
	for name, over := range map[string]bool{llm.CapSteps: v.steps >= caps.Steps || v.steps == caps.Steps-1 && len(r.Tools) > 0,
		llm.CapInputTokens: v.totals.InputTokens+c.in > caps.InputTokens, llm.CapContext: c.in > ContextTokens, llm.CapOutputTokens: c.out <= 0} {
		if over {
			return nil, &llm.Cap{Name: name, Limit: fmt.Sprint(caps)}
		}
	}
	if f.unit == llm.USD {
		c.held = price(min(r.Size()+16, ContextTokens), 0, c.out)
		day, err := f.take(v.tenant, c.held)
		if err != nil && (len(r.Tools) > 0 || v.reserve == 0) {
			return nil, err
		}
		if c.paid = day; err != nil {
			v.reserve = 0
		}
	}
	v.steps++
	v.totals.Requests++
	v.totals.InputTokens += c.in
	v.totals.OutputTokens += c.out
	c.n = v.totals.Requests
	v.flying.Add(1)
	return c, nil
}

// settle puts what was used in the place of what was taken.
func (v *view) settle(c *call, u *llmproviders.Usage, guess llmproviders.Usage) {
	f := v.g.f
	f.mu.Lock()
	defer f.mu.Unlock()
	defer v.flying.Done()
	none := !u.Counted()
	if none {
		u = &guess
	}
	v.totals.InputTokens += u.InputTokens - c.in
	v.totals.CachedTokens += u.CachedTokens
	v.totals.OutputTokens += u.OutputTokens - c.out
	spent := price(u.InputTokens, u.CachedTokens, u.OutputTokens)
	if none && *u != (llmproviders.Usage{}) { // nobody knows what the model bills for
		spent = c.held
	}
	if none {
		if v.guessed == nil {
			v.guessed = map[int]guessed{}
		}
		v.guessed[c.n] = guessed{*u, spent}
	}
	if f.unit != llm.USD {
		return
	}
	v.totals.MicroUSD += spent
	if c.paid != "" {
		f.held[c.paid] += spent - c.held
	} else {
		f.held[v.day] += spent - lastRequest
	}
}

func (v *view) Stream(ctx context.Context, t llm.Tier, r *llm.Request, out llmproviders.ChunkSink) error {
	_, leave, err := v.g.enter(ctx, "Stream")
	if err != nil {
		return err
	}
	defer leave()
	if err := r.Check(); err != nil {
		return err
	}
	clean, err := r.Scrubbed(func(s string) (string, error) { return scrubbed.Replace(s), nil })
	if err != nil {
		return err
	}
	c, err := v.admit(t, r)
	if err != nil {
		return err
	}
	if c.n == 1 {
		v.g.f.set(func() { v.totals.FirstRequest = clean.Digest() })
	}
	req := clean.For(c.model)
	req.MaxTokens = int(c.out)
	v.g.f.set(func() { v.g.f.asked = append(v.g.f.asked, req) })
	within, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(v.ctx, func() { cancel(context.Cause(v.ctx)) })()
	tap, full := &tap{to: out}, (*llmproviders.Overloaded)(nil)
	for range 4 {
		if err = c.answer(within, req, tap); !errors.As(err, &full) || tap.sent {
			break
		}
	}
	guess := llmproviders.Usage{InputTokens: c.in, OutputTokens: llm.Estimate(tap.bytes)}
	if !tap.sent && (full != nil || errors.Is(err, llmproviders.ErrRequest) || errors.Is(err, llmproviders.ErrUntaken)) {
		guess = llmproviders.Usage{}
	}
	v.settle(c, tap.used, guess)
	if err != nil && v.ctx.Err() != nil && ctx.Err() == nil {
		if v.g.act.Std().Err() != nil {
			return kernel.ErrInactive
		}
		return context.Cause(v.ctx)
	}
	return err
}

// tap passes chunks on and keeps the usage of the last.
type tap struct {
	to    llmproviders.ChunkSink
	sent  bool
	bytes int64
	used  *llmproviders.Usage
}

func (t *tap) Send(k *llmproviders.Chunk) error {
	t.sent, t.bytes = true, t.bytes+int64(len(k.Text))
	for _, c := range k.ToolCalls {
		t.bytes += int64(len(c.Name) + len(c.Arguments))
	}
	if k.Usage != nil {
		u := *k.Usage
		t.used = &u
	}
	return t.to.Send(k)
}

func (v *view) Report(ctx context.Context, n int, u llmproviders.Usage) error {
	_, leave, err := v.g.enter(ctx, "Report")
	if err != nil {
		return err
	}
	defer leave()
	f := v.g.f
	f.mu.Lock()
	defer f.mu.Unlock()
	was, unknown := v.guessed[n]
	switch {
	case n < 1 || n > v.totals.Requests:
		return llm.ErrNoRequest
	case !unknown:
		return nil
	}
	is := llmproviders.Usage{InputTokens: max(was.InputTokens, u.InputTokens), OutputTokens: max(was.OutputTokens, u.OutputTokens)}
	v.totals.InputTokens += is.InputTokens - was.InputTokens
	v.totals.OutputTokens += is.OutputTokens - was.OutputTokens
	if f.unit == llm.USD {
		more := max(0, price(is.InputTokens, 0, is.OutputTokens)-was.paid)
		v.totals.MicroUSD += more
		f.held[v.day] += more
		was.paid += more
	}
	v.guessed[n] = guessed{is, was.paid}
	return nil
}

func (v *view) Close(ctx context.Context) (llm.Totals, error) {
	_, leave, err := v.g.enter(ctx, "Close")
	if err != nil {
		return llm.Totals{}, err
	}
	defer leave()
	f := v.g.f
	f.set(func() { v.closed = true })
	v.stop(llm.ErrNoRun)
	v.flying.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held[v.day] -= v.reserve
	v.reserve = 0
	delete(f.open, v)
	if at := [2]string{v.tenant, v.run.Instance}; f.keys[at] == v {
		f.keys[at] = nil
	}
	return v.totals, nil
}
