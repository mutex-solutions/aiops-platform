// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory dispatcher of the harnesses definition (07-c4-plugin-sdk.md section
// 8.1): it keeps the rules that a dispatcher owes, by the same Live, Play and Choice, and keeps every
// run readable. What it fixes is two slots for each tenant, a cold budget of 200 ms and the breaker of
// the guard of the fakes. Loop is a harness that keeps the contract. The package imports the standard
// library, sdk/kernel and definitions only.
package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/callguard"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Default is the name of the default harness. New has a script under it, and NewOnSite nothing.
const Default = "default"

const slots, cold = 2, 200 * time.Millisecond

// Fake holds what outlives an activation of its plugin.
type Fake struct {
	calllog.Log

	mu            sync.Mutex
	cur           *activation
	runs          map[[2]string]*run // by tenant and id
	live          map[*harnesses.Live]string
	held          map[string]int // slots, by tenant, and the runs of an instance, by both
	chosen        map[[2]string]string
	paused, hands bool
	waits         error
	script        []*harnesses.Step
	dropped       []string
}

type run struct {
	rec    harnesses.Record
	going  bool
	steps  []*harnesses.Written
	change chan struct{} // closed at each change
}

// changed wakes whoever follows the run. f.mu is held.
func (r *run) changed() { close(r.change); r.change = make(chan struct{}) }

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the fake and its plugin, which needs no other definition. Every pillar is there, with
// both kinds and no tool. Its default harness plays the steps of Script.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{runs: map[[2]string]*run{}, live: map[*harnesses.Live]string{}, held: map[string]int{}, chosen: map[[2]string]string{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/harnesses-fake", Provides: []kernel.AnyKey{harnesses.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return f.provide(&activation{act: c, tenants: anyTenant{}, comp: anyGeneration{}, models: noModel{}})
		}})
}

// NewOnSite is New for a root with providers of tenants, composition, llm, tools and content. Default is
// then the name that a test registers its default harness under.
func NewOnSite() (*Fake, kernel.Plugin) {
	f, _ := New()
	return f, kernel.Define(kernel.Plugin{ID: "aiops/harnesses-fake", Provides: []kernel.AnyKey{harnesses.Key},
		Inject: []kernel.Dep{kernel.Need(tenants.Key), kernel.Need(composition.Key), kernel.Need(llm.Key), kernel.Need(tools.Key), kernel.Need(content.Key), kernel.Need(tenants.AuthzKey)},
		Apply: func(c *kernel.Context, _ any) error {
			return f.provide(&activation{act: c, tenants: tenants.Key.Of(c), comp: composition.Key.Of(c), models: llm.Key.Of(c), tools: tools.Key.Of(c), texts: content.Key.Of(c), authz: tenants.AuthzKey.Of(c)})
		}})
}

type activation struct {
	f       *Fake
	act     *kernel.Context
	tenants tenants.Tenants
	comp    composition.Reader
	models  llm.Gateway
	tools   tools.Registry // nil in New
	texts   content.Content
	authz   tenants.Authz // nil in New
	table   *harnesses.Table
	first   kernel.WaterfallDispatcher[*harnesses.First, []harnesses.Block]
	judge   kernel.WaterfallDispatcher[*harnesses.Check, *harnesses.Checked]
	guard   callguard.Guard
}

func (f *Fake) provide(a *activation) error {
	a.f, a.table = f, harnesses.NewTable(a.act, a.tenants, a.comp)
	a.first, a.judge = harnesses.FirstMessage.Bind(a.act), harnesses.RunAnswer.Bind(a.act)
	f.set(func() { f.cur = a })
	return harnesses.Key.Provide(a.act, registry{a})
}

// The world of New.
type (
	anyTenant     struct{ tenants.Tenants }
	anyGeneration struct{ composition.Reader }
	noModel       struct{ llm.Gateway }
	noView        struct{ llm.View }
)

func (anyTenant) Enabled(context.Context, string) bool         { return true }
func (anyTenant) Switch(context.Context, string) (bool, error) { return true, nil }
func (anyTenant) Audience(context.Context) ([]kernel.Audience, error) {
	return []kernel.Audience{kernel.Unscoped}, nil
}
func (anyTenant) Limits(context.Context) (tenants.Limits, error) { return tenants.Limits{}, nil }

func (anyGeneration) Committed(composition.Scope) (composition.Generation, bool) {
	return composition.Generation{Scope: composition.ScopeProcess}, true
}

func (noModel) Open(*kernel.Context, context.Context, llm.Run) (llm.View, error) {
	return noView{}, nil
}
func (noView) Stream(context.Context, llm.Tier, *llm.Request, llmproviders.ChunkSink) error {
	return errors.New("harnesses fake: New has no model; use NewOnSite")
}
func (noView) Limits(llm.Tier) (llm.Limits, error) {
	return llm.Limits{Alias: "fake", ContextTokens: 1000, OutputTokens: 100}, nil
}
func (noView) Report(context.Context, int, llmproviders.Usage) error { return nil }
func (noView) Close(context.Context) (llm.Totals, error)             { return llm.Totals{}, nil }

func (f *Fake) set(do func()) { f.mu.Lock(); defer f.mu.Unlock(); do() }

// Script sets the steps of each run of New. With none it answers "done".
func (f *Fake) Script(steps ...*harnesses.Step) { f.set(func() { f.script = steps }) }

// Pause sets agents-paused, or ends it.
func (f *Fake) Pause(on bool) { f.set(func() { f.paused = on }) }

// Refuse has each Dispatch return err, or none again with nil.
func (f *Fake) Refuse(err error) { f.set(func() { f.waits = err }) }

// HandOver has each Dispatch record its run and return, as in a process with no worker role. Work then
// runs it.
func (f *Fake) HandOver(on bool) { f.set(func() { f.hands = on }) }

// Choose has the tenant select a harness for a pillar.
func (f *Fake) Choose(tenant, agent, name string) {
	f.set(func() { f.chosen[[2]string{tenant, agent}] = name })
}

// Dropped returns why steps were not kept, in order.
func (f *Fake) Dropped() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.dropped)
}

// Inventory lists the harnesses that are registered and the runs that go on, sorted.
func (f *Fake) Inventory() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	if f.cur != nil {
		for _, r := range f.cur.table.Inventory() {
			out = append(out, harnesses.Label(r.Name))
		}
	}
	for at, r := range f.runs {
		if r.going {
			out = append(out, "run "+at[1]+" of "+at[0])
		}
	}
	slices.Sort(out)
	return out
}

type registry struct{ a *activation }

func (r registry) Register(c *kernel.Context, name string, h harnesses.Harness) error {
	_, err := r.a.table.Register(c, name, h, harnesses.MadeGood()...)
	return err
}

func (r registry) Inventory() []harnesses.Entry { return r.a.table.Entries() }

// enter takes the lease of a call and returns its tenant.
func (a *activation) enter(ctx context.Context, method string) (tenants.Handle, func(), error) {
	leave, ok := a.act.Enter()
	if !ok {
		return tenants.Handle{}, nil, kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	a.f.Add(ctx, method)
	if h.Tenant() == "" {
		leave()
		return h, nil, tenants.ErrNoTenant
	}
	return h, leave, nil
}

func (r registry) Get(ctx context.Context, id string) (*harnesses.Record, error) {
	h, leave, err := r.a.enter(ctx, "Get")
	if err != nil {
		return nil, err
	}
	defer leave()
	rec, err := r.a.f.record(h.Tenant(), id)
	if err == nil {
		rec.Opaque, rec.ReadSoFar = nil, ""
	}
	return rec, err
}

func (f *Fake) record(tenant, id string) (*harnesses.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	at := f.runs[[2]string{tenant, id}]
	if at == nil {
		return nil, harnesses.ErrNotFound
	}
	rec := at.rec
	if rec.Result.StoppedBy != "" && rec.Result.Answer == nil {
		var steps []*harnesses.Step
		for _, w := range at.steps {
			if w.Attempt == rec.Attempt {
				steps = append(steps, &w.Step)
			}
		}
		rec.ReadSoFar = harnesses.ReadSoFar(steps)
	}
	return &rec, nil
}

func (r registry) Follow(ctx context.Context, id string, after int64, out func(*harnesses.Written) error) (*harnesses.Record, error) {
	h, leave, err := r.a.enter(ctx, "Follow")
	if err != nil {
		return nil, err
	}
	defer leave()
	f := r.a.f
	for {
		var fresh []*harnesses.Written
		var rec harnesses.Record
		change := make(<-chan struct{})
		f.mu.Lock()
		at := f.runs[[2]string{h.Tenant(), id}]
		if at != nil {
			for _, w := range at.steps {
				if w.Seq > after {
					fresh = append(fresh, w)
				}
			}
			rec, change = at.rec, at.change
		}
		f.mu.Unlock()
		for _, w := range fresh {
			if err := out(w); err != nil {
				return nil, err
			}
			after = w.Seq
		}
		if rec.Result.StoppedBy != "" {
			return &rec, nil
		}
		late := make(<-chan time.Time)
		if at == nil {
			late = time.After(10 * time.Millisecond)
		}
		select {
		case <-change:
		case <-late:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-r.a.act.Std().Done():
			return nil, kernel.ErrInactive
		}
	}
}

func (r registry) Leased(ctx context.Context, instance, run string) (*harnesses.Views, error) {
	h, leave, err := r.a.enter(ctx, "Leased")
	if err != nil {
		return nil, err
	}
	defer leave()
	r.a.f.mu.Lock()
	defer r.a.f.mu.Unlock()
	return harnesses.Leased(slices.Collect(maps.Keys(r.a.f.live)), h, instance, run)
}

func (r registry) Views(_ context.Context, secret []byte) (*harnesses.Views, error) {
	leave, ok := r.a.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	r.a.f.mu.Lock()
	defer r.a.f.mu.Unlock()
	for l := range r.a.f.live {
		if l.Handle.Opens(secret) {
			return l.Views(), nil
		}
	}
	return nil, harnesses.ErrEnded
}

// Work runs the runs that were handed over, one after another, as the job of a dispatcher does.
func (f *Fake) Work(ctx context.Context, r harnesses.Registry) error {
	f.mu.Lock()
	hands := f.hands
	f.hands = false
	var todo []harnesses.Record
	for at, v := range f.runs {
		if h, _ := tenants.FromContext(ctx); v.rec.Result.StoppedBy == "" && !v.going && at[0] == h.Tenant() {
			todo = append(todo, v.rec)
		}
	}
	f.mu.Unlock()
	defer f.HandOver(hands)
	for _, rec := range todo {
		if _, err := r.Dispatch(ctx, &rec.Task); err != nil {
			return err
		}
	}
	return nil
}

func (r registry) Dispatch(ctx context.Context, t *harnesses.Task) (*harnesses.Result, error) {
	h, leave, err := r.a.enter(ctx, "Dispatch")
	if err != nil {
		return nil, err
	}
	defer leave()
	if err := t.Check(); err != nil {
		return nil, err
	}
	task := *t
	task.Run, task.Actor = cmp.Or(task.Run, harnesses.NewRunID()), cmp.Or(task.Actor, tools.PlatformActor)
	a, f := r.a, r.a.f
	at, stop, err := f.begin(h.Tenant(), task)
	if err != nil || stop != nil {
		return stop, err
	}
	defer f.set(func() { at.going = false; at.changed() })
	res, err := a.run(ctx, h, at)
	if w := harnesses.Waits(err, time.Now()); w != nil {
		f.set(func() { at.rec.Waits = w.Error() })
		return nil, w
	}
	return res, err
}

// begin records the run of a task, or returns the end of a Dispatch that starts nothing.
func (f *Fake) begin(tenant string, task harnesses.Task) (*run, *harnesses.Result, error) {
	task.Priority = 0 // which is no part of the run
	f.mu.Lock()
	defer f.mu.Unlock()
	key := [2]string{tenant, task.Run}
	at := f.runs[key]
	switch {
	case at == nil:
	case at.rec.Task != task:
		return nil, nil, fmt.Errorf("%w: the run %s is of another task", harnesses.ErrTask, task.Run)
	case at.going:
		return nil, nil, &harnesses.Wait{Why: harnesses.Going, What: task.Run, After: time.Second}
	case at.rec.Result.StoppedBy != "" && !at.rec.Result.StoppedBy.Again():
		res := at.rec.Result
		return nil, &res, nil
	}
	if f.waits != nil {
		return nil, nil, f.waits
	}
	if at == nil {
		at = &run{rec: harnesses.Record{Task: task, Asked: time.Now()}, change: make(chan struct{})}
		f.runs[key] = at
	}
	if f.hands {
		return nil, &harnesses.Result{Run: task.Run}, nil
	}
	at.rec.Result, at.going = harnesses.Result{}, true
	return at, nil, nil
}

// run plays a run that is recorded.
func (a *activation) run(ctx context.Context, h tenants.Handle, at *run) (*harnesses.Result, error) {
	f, t := a.f, at.rec.Task
	f.mu.Lock()
	paused, script, chosen := f.paused, f.script, f.chosen[[2]string{h.Tenant(), t.Agent}]
	f.mu.Unlock()
	if paused {
		return nil, llm.ErrPaused
	}
	pillar, rows, err := &harnesses.Pillar{}, harnesses.KindRows{}, error(nil)
	if a.tools != nil {
		g, _ := a.comp.Committed(composition.ScopeProcess)
		if pillar, rows, err = harnesses.PillarOf(g, t.Agent, t.Kind); err == nil {
			err = rows.On(ctx, a.tenants, t.Agent)
		}
		if err == nil {
			err = pillar.Load(ctx, a.texts)
		}
		if err != nil {
			return nil, err
		}
	}
	history, stays, err := harnesses.HistoryOf(&t, func(id string) (*harnesses.Record, error) { return f.record(h.Tenant(), id) })
	if err != nil {
		return nil, err
	}
	name, e, is, instead, err := harnesses.Choice[tenants.Entry[harnesses.Registered]]{Names: []string{chosen, pillar.Harness}, Default: Default, Kind: t.Kind, Cold: cold, Stays: stays,
		May: func(ctx context.Context, is *harnesses.Descriptor) (bool, error) { return is.Asks(ctx, &t, a.authz) },
		Look: func(ctx context.Context, name string) (tenants.Entry[harnesses.Registered], *harnesses.Descriptor, error) {
			e, err := a.table.Lookup(ctx, name)
			if errors.Is(err, tenants.ErrUnknown) && a.tools == nil && name == Default {
				s := scripted(script)
				e, err = tenants.Entry[harnesses.Registered]{Row: Default, Enter: a.act.Enter, Std: a.act.Std(), Value: harnesses.Registered{Harness: s, Is: s.Describe()}}, nil
			}
			if err != nil {
				return e, nil, err
			}
			return e, e.Value.Is, nil
		}}.Choose(ctx)
	if err != nil {
		return nil, err
	}
	limits, err := a.tenants.Limits(ctx)
	if err != nil {
		return nil, err
	}
	budget := harnesses.BudgetOf(limits, t.Agent, t.Kind)
	take := func(what string, most int) (full bool) {
		f.set(func() {
			if full = f.held[what] >= most; !full {
				f.held[what]++
			}
		})
		return full
	}
	if one := h.Tenant() + " " + is.Instance; is.Instance != "" {
		if take(one, 1) {
			return nil, &harnesses.Wait{Why: harnesses.Busy, What: name, After: time.Second}
		}
		defer f.set(func() { f.held[one]-- })
	}
	if take(h.Tenant(), slots) {
		return nil, &harnesses.Wait{Why: harnesses.NoSlot, After: time.Minute}
	}
	defer f.set(func() { f.held[h.Tenant()]-- })
	// The tools are asked before the models open: the clock of the run starts at Open, and the wrap-up
	// of the harness needs time of its own.
	as := tools.Run{ID: t.Run, Pillar: t.Agent, Kind: string(t.Kind), Actor: t.Actor, Tools: pillar.Tools, Subject: t.Subject}
	var offered []tools.ToolSpec
	if a.tools != nil {
		if offered, err = a.tools.Specs(ctx, as); err != nil {
			return nil, err
		}
	}
	tiers := harnesses.TierRange{Lowest: llm.Standard, Highest: llm.Deep}
	view, err := a.models.Open(a.act, ctx, llm.Run{ID: t.Run, Pillar: t.Agent, Kind: string(t.Kind), Instance: is.Instance, Lowest: tiers.Lowest, Highest: tiers.Highest,
		Caps: llm.Caps{Steps: budget.Steps, InputTokens: budget.InputTokens, OutputTokens: budget.OutputTokens, Deadline: budget.Deadline}})
	if errors.Is(err, llm.ErrInstance) {
		return nil, &harnesses.Wait{Why: harnesses.NoKey, What: name, After: time.Minute}
	}
	if err != nil {
		return nil, err
	}
	defer func() { _, _ = view.Close(context.WithoutCancel(ctx)) }()
	f.set(func() {
		at.rec.Attempt++
		at.rec.Started, at.rec.Waits = time.Now(), ""
		at.rec.Result = harnesses.Result{Run: t.Run, Harness: name, Version: is.Version, Upstream: is.Upstream, Instead: instead}
		at.changed()
	})
	live := harnesses.Start(ctx, harnesses.LiveRun{Leaves: a.act.Std(), Handle: harnesses.NewRunHandle(t.Run), Tenant: h, Instance: is.Instance, Rows: a.tenants, Budget: budget, Model: view, Tools: a.tools, As: as, Offered: offered,
		Keep: func(_ context.Context, s *harnesses.Step, whole string) error {
			f.set(func() {
				if s.Answer != nil {
					at.rec.Opaque = []byte(whole)
				}
				at.steps = append(at.steps, &harnesses.Written{Seq: int64(len(at.steps) + 1), Attempt: at.rec.Attempt, At: time.Now(), Step: *s.Clone()})
				at.changed()
			})
			return nil
		},
		Dropped: func(why string) { f.set(func() { f.dropped = append(f.dropped, why) }) }})
	f.set(func() { f.live[live] = t.Run })
	defer f.set(func() { delete(f.live, live) })
	aud, err := a.tenants.Audience(ctx)
	if err != nil {
		return nil, err
	}
	res, err := live.Play(harnesses.Play{Task: t, Name: name, Is: is, Instead: instead, Pillar: pillar, Rows: rows, History: history, Tiers: tiers, Audience: aud,
		First: func(ctx context.Context, x *harnesses.First) ([]harnesses.Block, error) {
			return harnesses.Build(x, aud, func(to kernel.Audience, x *harnesses.First) ([]harnesses.Block, error) {
				return a.first.Run(ctx, to, x)
			})
		},
		Judge: func(ctx context.Context, x *harnesses.Check) (*harnesses.Checked, error) {
			return harnesses.Judge(x, aud, func(to kernel.Audience, x *harnesses.Check) (*harnesses.Checked, error) {
				return a.judge.RunWith(ctx, to, x, func(context.Context, *harnesses.Check) (*harnesses.Checked, error) { return &harnesses.Checked{}, nil })
			})
		},
		Told: func(_ context.Context, blocks []harnesses.Block) error {
			f.set(func() { at.rec.First = blocks })
			return nil
		},
		Call: func(ctx context.Context, req *harnesses.Request, sink harnesses.Sink) error {
			var said error
			err := a.guard.Do(ctx, h.Tenant(), cmp.Or(e.Row, name), budget.Deadline+harnesses.Grace, e.Std, e.Enter, func(ctx context.Context) error {
				if said = e.Value.Run(ctx, req, sink); harnesses.NoFault(said, time.Now()) {
					return nil
				}
				return said
			})
			err = cmp.Or(err, said)
			if err != nil && ctx.Err() == nil && e.Std.Err() != nil {
				return fmt.Errorf("the harness is leaving: %w: %w", kernel.ErrInactive, err)
			}
			return err
		}})
	if a.act.Std().Err() != nil {
		return nil, kernel.ErrInactive
	}
	if err != nil {
		return nil, err
	}
	used, _ := view.Close(context.WithoutCancel(ctx))
	live.Settle(res, is, used)
	f.set(func() { at.rec.Result, at.rec.Closed, at.going = *res, time.Now(), false; at.changed() })
	return res, nil
}

// scripted is the default harness of New.
type scripted []*harnesses.Step

func (scripted) Describe() *harnesses.Descriptor {
	return &harnesses.Descriptor{ID: "aiops/fake-script", Version: "0.1.0", Kinds: harnesses.Kinds()}
}

func (s scripted) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	if len(s) == 0 {
		s = scripted{{Answer: &harnesses.Answer{Text: "done", StoppedBy: harnesses.Done}}}
	}
	for _, step := range s {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		step := *step
		step.Run = req.Run.ID
		if err := out.Send(&step); err != nil {
			return err
		}
	}
	return nil
}
