// SPDX-License-Identifier: Apache-2.0

// Package fake is the recording dispatcher of the executors definition (07-c4-plugin-sdk.md
// section 8.1): it keeps the rules that a dispatcher owes and records each Apply and Rollback. It
// plans and reads back with no other provider on its root. Run is its job for an approved change,
// and needs the providers of changes and of credentials there. A call that a dispatcher makes for
// others may take one second, and an Apply the deadline of its action. For each tenant and row four
// calls may be in flight, and three failures in a row open the breaker, which lets a trial call
// through each 100 ms. It imports the standard library, sdk/kernel and definitions only.
package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/callguard"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// quick is how long a call other than an Apply or a Rollback may take.
const quick = time.Second

// Written is one recorded Apply, or Rollback where the plan is one: what the executor of
// Plan.Executor was given for Tenant, and what the ledger was told.
type Written struct {
	Tenant, ChangeID string
	Plan             changes.Plan
	Outcome          changes.Outcome
}

// Fake records what its plugin does, over every activation. Its methods act on the current one.
type Fake struct {
	calllog.Log
	rows   calllog.Rows
	ledger atomic.Pointer[changes.Changes]
	leases atomic.Pointer[credentials.Leases]

	mu        sync.Mutex
	cur       *activation
	executors map[string]executors.Executor // by name, those that have left included
	written   []Written
}

type activation struct {
	f     *Fake
	act   *kernel.Context
	table *tenants.Table[executors.Executor]
	guard callguard.Guard
}

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the fake and its plugin. A row is enabled for a tenant unless Disable or a provider
// of tenants on the same root says otherwise.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{executors: map[string]executors.Executor{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/executors-fake", Provides: []kernel.AnyKey{executors.Key},
		Apply: func(c *kernel.Context, _ any) error {
			f.rows.Follow(c)
			follow(c, changes.Key, &f.ledger)
			follow(c, credentials.Key, &f.leases)
			a := &activation{f: f, act: c, table: tenants.NewTable[executors.Executor](c, executors.Key, &f.rows, &f.rows)}
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			return executors.Key.Provide(c, registry{a})
		}})
}

// follow keeps the value of k in at while the root has a provider of it.
func follow[T any](c *kernel.Context, k kernel.Key[T], at *atomic.Pointer[T]) {
	c.When([]kernel.Dep{kernel.Need(k)}, func(w *kernel.Context) error {
		v := k.Of(w)
		at.Store(&v)
		w.Defer("fake:"+k.Name(), func(context.Context) error { at.CompareAndSwap(&v, nil); return nil })
		return nil
	})
}

// Disable makes row not enabled for the tenant. The row is its composed id, and "" is the row that
// a test mounts with no loader.
func (f *Fake) Disable(row, tenant string) { f.rows.Disable(row, tenant) }

func (f *Fake) current() *activation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cur
}

// Registrations is Registry.Inventory of the current activation.
func (f *Fake) Registrations() []executors.Registration {
	if a := f.current(); a != nil {
		return a.table.Inventory()
	}
	return nil
}

// Inventory lists the registered names, sorted.
func (f *Fake) Inventory() []string {
	var out []string
	for _, r := range f.Registrations() {
		out = append(out, r.Name)
	}
	return out
}

// Contribution returns the executor last registered under name, so a test can call it after its
// fiber is released.
func (f *Fake) Contribution(name string) (executors.Executor, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.executors[name]
	return e, ok
}

// Written returns every Apply and Rollback so far, in order, of every activation.
func (f *Fake) Written() []Written {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.written)
}

// Drive calls each method of each executor of the tenant of ctx once, for the generated two-tenant
// test. An answer that holds what another tenant sent fails, as does an executor that is not
// called. An executor may refuse what it is asked, which is no parameter of its own.
func (f *Fake) Drive(ctx context.Context) error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	var errs []error
	for _, e := range a.table.All(ctx) {
		leave, ok := e.Enter()
		if !ok {
			errs = append(errs, fmt.Errorf("the executor %q was not called: %w", e.Name, kernel.ErrInactive))
			continue
		}
		within, cancel := calllog.Entry(ctx)
		text := []byte(calllog.Text(ctx))
		p := changes.Plan{Executor: e.Name, Action: "driven", Params: text, Resolved: text, PreState: text, Rollback: changes.Noop}
		p.Target, _ = entity.New(entity.Cluster, "driven")
		req := &executors.ApplyRequest{Token: changes.ChangeToken(text), ChangeID: "driven", Plan: p, Lease: func(context.Context) (credentials.Lease, error) {
			return credentials.Bare(text, time.Now().Add(time.Second)), nil
		}}
		spec, e1 := e.Value.Describe(within)
		plan, e2 := e.Value.Plan(within, executors.Request(p))
		done, e3 := e.Value.Apply(within, req)
		undone, e4 := e.Value.Rollback(within, (*executors.RollbackRequest)(req))
		read, e5 := e.Value.Verify(within, &executors.ReadbackRequest{Plan: p})
		for _, answer := range []any{spec, plan, done, undone, read, e1, e2, e3, e4, e5} {
			errs = append(errs, calllog.Check(ctx, e.Name, show(answer)))
		}
		cancel()
		leave()
	}
	return errors.Join(errs...)
}

// show prints what an executor answered, the JSON in it as text.
func show(v any) string {
	if p, ok := v.(*executors.Plan); ok && p != nil {
		return fmt.Sprintf("%s %s %v", p.Resolved, p.PreState, p.Blast)
	}
	return fmt.Sprintf("%+v", v)
}

// answers are the errors of an executor that say nothing against its row.
var answers = []error{executors.ErrAction, executors.ErrTarget, executors.ErrParams, executors.ErrRefused}

// call calls the executor name under the guard, within limit.
func (a *activation) call(ctx context.Context, name string, limit time.Duration, do func(context.Context, executors.Executor) error) error {
	e, err := a.table.Lookup(ctx, name)
	if err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	var said error
	err = a.guard.Do(ctx, h.Tenant(), cmp.Or(e.Row, e.Name), limit, e.Std, e.Enter, func(ctx context.Context) error {
		err := do(ctx, e.Value)
		if slices.ContainsFunc(answers, func(a error) bool { return errors.Is(err, a) }) {
			said, err = err, nil
		}
		return err
	})
	return cmp.Or(err, said)
}

func (a *activation) describe(ctx context.Context, name string) (s *executors.Spec, err error) {
	err = a.call(ctx, name, quick, func(ctx context.Context, e executors.Executor) (err error) { s, err = describe(ctx, e); return err })
	return s, err
}

func describe(ctx context.Context, e executors.Executor) (*executors.Spec, error) {
	s, err := e.Describe(ctx)
	if err == nil {
		err = s.Check()
	}
	return s, err
}

// plan plans req in one call under the guard: a catalogue that is read well would else close the
// breaker of an executor that cannot plan.
func (a *activation) plan(ctx context.Context, req *executors.PlanRequest) (spec executors.ActionSpec, out changes.Plan, err error) {
	err = a.call(ctx, req.Executor, quick, func(ctx context.Context, e executors.Executor) error {
		s, err := describe(ctx, e)
		if err == nil {
			spec, err = s.Action(req.Action)
		}
		if err == nil {
			err = spec.Takes(req.Target)
		}
		if err != nil {
			return err
		}
		copied := *req
		copied.Params = slices.Clone(req.Params)
		p, err := e.Plan(ctx, &copied)
		if err == nil {
			out, err = spec.Plan(req, p)
		}
		return err
	})
	return spec, out, err
}

// Run does the job of the change id of the tenant of ctx: it plans again, has the ledger dispatch
// the change, applies it with the lease of the token, and reports. The error says why nothing was
// applied. A call that fails is in the ledger and is no error.
func (f *Fake) Run(ctx context.Context, id string) error {
	a, led, leases := f.current(), f.ledger.Load(), f.leases.Load()
	if a == nil || led == nil || leases == nil {
		return kernel.ErrInactive
	}
	leave, ok := a.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	c, err := (*led).Get(ctx, id)
	if err != nil {
		return err
	}
	var spec executors.ActionSpec
	p := c.Plan
	if p.RollbackOf == "" {
		spec, p, err = a.plan(ctx, executors.Request(p))
	} else { // what a rollback undoes is fixed
		var s *executors.Spec
		if s, err = a.describe(ctx, p.Executor); err == nil {
			spec, err = s.Action(p.Action)
		}
	}
	if err != nil {
		return err
	}
	t, err := (*led).Dispatch(ctx, id, p)
	if err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	ctx = context.WithoutCancel(ctx) // from here on the ledger has to hear how it ended
	claims, err := (*led).Check(ctx, t)
	if err == nil && (claims.ChangeID != id || claims.Digest != p.Digest() || claims.Action != p.Action || claims.Target != p.Target || claims.Rollback != (p.RollbackOf != "")) {
		err = fmt.Errorf("%w: it is for another change", changes.ErrToken)
	}
	if err != nil {
		return errors.Join(err, (*led).Report(ctx, t, changes.Outcome{Result: changes.ResultRefused, Reason: err.Error()}))
	}
	o := a.write(ctx, spec.Deadline, *leases, &executors.ApplyRequest{Token: t, ChangeID: id, Plan: p})
	ended := (*leases).End(ctx, t)
	f.mu.Lock()
	f.written = append(f.written, Written{h.Tenant(), id, p.Clone(), o})
	f.mu.Unlock()
	return errors.Join(ended, (*led).Report(ctx, t, o))
}

// write takes the lease and calls Apply, or Rollback, on a goroutine that it leaves at the deadline. An executor that
// goes on after it holds its place under the guard, and nobody waits for it.
func (a *activation) write(ctx context.Context, limit time.Duration, leases credentials.Leases, req *executors.ApplyRequest) changes.Outcome {
	lease, err := leases.Write(ctx, req.Token)
	if err != nil { // no lease, no call (ADR-066 decision 9)
		return changes.Outcome{Result: changes.ResultRefused, Reason: err.Error()}
	}
	var over atomic.Bool
	defer over.Store(true)
	req.Lease = func(context.Context) (credentials.Lease, error) {
		if over.Load() {
			return credentials.Lease{}, fmt.Errorf("%w: the call is over", executors.ErrRefused)
		}
		return lease, nil
	}
	done := make(chan changes.Outcome, 1)
	go func() {
		made, o := false, changes.Outcome{Result: changes.ResultLost}
		err := a.call(ctx, req.Plan.Executor, limit, func(ctx context.Context, e executors.Executor) error {
			made = true
			in := *req
			in.Plan = req.Plan.Clone()
			do := e.Apply
			if req.Plan.RollbackOf != "" {
				do = func(ctx context.Context, r *executors.ApplyRequest) (*changes.Receipt, error) {
					return e.Rollback(ctx, (*executors.RollbackRequest)(r))
				}
			}
			r, err := do(ctx, &in)
			if ctx.Err() == nil || err == nil || errors.Is(err, executors.ErrRefused) {
				o = executors.Outcome(r, err)
			}
			return err
		})
		if !made {
			o = changes.Outcome{Result: changes.ResultRefused, Reason: err.Error()}
		}
		done <- o
	}()
	select {
	case o := <-done:
		return o
	case <-time.After(limit + limit/2): // the executor does not heed the end of its context
		return changes.Outcome{Result: changes.ResultLost}
	}
}

// registry is what the plugin provides: the methods of executors.Registry and no other.
type registry struct{ a *activation }

func (r registry) Register(c *kernel.Context, name string, e executors.Executor) error {
	if e == nil {
		return executors.ErrExecutor
	}
	return c.Effect(executors.Label(name), func() (kernel.Disposer, error) {
		d, err := r.a.table.Add(c, name, e)
		if err == nil {
			r.a.f.mu.Lock()
			defer r.a.f.mu.Unlock()
			r.a.f.executors[name] = e
		}
		return d, err
	})
}

func (r registry) Inventory() []executors.Registration { return r.a.table.Inventory() }

// enter takes the lease of a call for the tenant of ctx.
func (r registry) enter(ctx context.Context) (func(), error) {
	leave, ok := r.a.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	if h, _ := tenants.FromContext(ctx); h.Tenant() == "" {
		leave()
		return nil, tenants.ErrNoTenant
	}
	return leave, nil
}

func (r registry) Catalogue(ctx context.Context) (out []executors.ActionSpec, err error) {
	r.a.f.AddTenant(ctx, "Catalogue")
	leave, err := r.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	var errs []error
	for _, e := range r.a.table.All(ctx) {
		s, err := r.a.describe(ctx, e.Name)
		if err != nil {
			errs = append(errs, fmt.Errorf("%q: %w", e.Name, err))
			continue
		}
		for _, a := range s.Actions {
			a.Executor, a.Params, a.Targets = e.Name, slices.Clone(a.Params), slices.Clone(a.Targets)
			out = append(out, a)
		}
	}
	return out, errors.Join(errs...)
}

func (r registry) Plan(ctx context.Context, req *executors.PlanRequest) (changes.Plan, error) {
	r.a.f.AddTenant(ctx, "Plan", req.Params)
	leave, err := r.enter(ctx)
	if err != nil {
		return changes.Plan{}, err
	}
	defer leave()
	_, p, err := r.a.plan(ctx, req)
	return p, err
}

func (r registry) Verify(ctx context.Context, c changes.Change) (out executors.Readback, err error) {
	r.a.f.AddTenant(ctx, "Verify", c.Plan.Params)
	leave, err := r.enter(ctx)
	if err != nil {
		return out, err
	}
	defer leave()
	err = r.a.call(ctx, c.Plan.Executor, quick, func(ctx context.Context, e executors.Executor) error {
		got, err := e.Verify(ctx, &executors.ReadbackRequest{Plan: c.Plan.Clone()})
		if err == nil {
			err = got.Check()
		}
		if err == nil {
			out = *got
		}
		return err
	})
	return out, err
}
