// SPDX-License-Identifier: Apache-2.0

// Package fake is the recording dispatcher of the verifiers definition (07-c4-plugin-sdk.md
// section 8.1): it keeps the rules that the ledger of changes owes to verifiers and records what
// each one answered. It has no ledger and no clock: a test asks for a round with Round. The guard
// has fixed limits, for each tenant and row: a call may take one second, four may be in flight, and
// three failures in a row open the breaker, which lets a trial call through each 100 ms. It
// imports the standard library, sdk/kernel and definitions only.
package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/callguard"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ErrAnswer is in Asked.Err of a finding that is no answer to the question of its verifier.
var ErrAnswer = errors.New("verifiers fake: no answer to the question")

// Asked is one recorded call: what the verifier Name said of a change of Tenant.
type Asked struct {
	Tenant, Name, ChangeID string
	Answer                 verifiers.Answer
	Err                    error
}

// Fake records what its plugin does, over every activation. Its methods act on the current one.
type Fake struct {
	calllog.Log
	rows calllog.Rows

	mu        sync.Mutex
	cur       *activation
	verifiers map[string]verifiers.Verifier // by name, those that have left included
	asked     []Asked
}

type entry struct {
	q verifiers.Question
	v verifiers.Verifier
}

type activation struct {
	f     *Fake
	act   *kernel.Context
	table *tenants.Table[entry]
	guard callguard.Guard
}

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the fake and its plugin. A row is enabled for a tenant unless Disable or a provider
// of tenants on the same root says otherwise.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{verifiers: map[string]verifiers.Verifier{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/verifiers-fake", Provides: []kernel.AnyKey{verifiers.Key},
		Apply: func(c *kernel.Context, _ any) error {
			f.rows.Follow(c)
			a := &activation{f: f, act: c, table: tenants.NewTable[entry](c, verifiers.Key, &f.rows, &f.rows)}
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			return verifiers.Key.Provide(c, registry{a})
		}})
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
func (f *Fake) Registrations() []verifiers.Registration {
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

// Contribution returns the verifier last registered under name, so a test can call it after its
// fiber is released.
func (f *Fake) Contribution(name string) (verifiers.Verifier, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.verifiers[name]
	return v, ok
}

// Asked returns every call so far, in order, of every activation.
func (f *Fake) Asked() []Asked {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

// Round asks the verifiers of the tenant of ctx about c and returns what Judge says of their
// answers: Condition in every round, and Write in the last one unless the condition is gone.
func (f *Fake) Round(ctx context.Context, c changes.Change, last bool) (v changes.Verdict, reason string, ok bool, err error) {
	a := f.current()
	if a == nil {
		return "", "", false, kernel.ErrInactive
	}
	leave, live := a.act.Enter()
	if !live {
		return "", "", false, kernel.ErrInactive
	}
	defer leave()
	var round []verifiers.Answer
	for _, q := range []verifiers.Question{verifiers.Condition, verifiers.Write} {
		if q == verifiers.Write && !last {
			break
		}
		for _, e := range a.table.All(ctx) {
			if e.Value.q == q {
				round = append(round, a.ask(ctx, e, c))
			}
		}
		if err := ctx.Err(); err != nil {
			return "", "", false, err
		}
		if v, reason, ok = verifiers.Judge(round, false); ok {
			return v, reason, ok, nil
		}
	}
	v, reason, ok = verifiers.Judge(round, last)
	return v, reason, ok, nil
}

func (a *activation) ask(ctx context.Context, e tenants.Entry[entry], c changes.Change) verifiers.Answer {
	h, _ := tenants.FromContext(ctx)
	finding := verifiers.Unreadable
	err := a.guard.Do(ctx, h.Tenant(), cmp.Or(e.Row, e.Name), time.Second, e.Std, e.Enter, func(ctx context.Context) error {
		got, err := e.Value.v.Verify(ctx, c.Clone())
		if err == nil && !e.Value.q.Admits(got) {
			err = fmt.Errorf("%w: %q to %s", ErrAnswer, got, e.Value.q)
		}
		if err == nil {
			finding = got
		}
		return err
	})
	said := verifiers.Answer{Question: e.Value.q, Finding: finding}
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	a.f.asked = append(a.f.asked, Asked{h.Tenant(), e.Name, c.ID, said, err})
	return said
}

// Drive asks each verifier of the tenant of ctx about one change, for the generated two-tenant
// test. An answer that holds what another tenant sent fails, as does a verifier that is not called.
func (f *Fake) Drive(ctx context.Context) error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	var errs []error
	for _, e := range a.table.All(ctx) {
		within, cancel := calllog.Entry(ctx)
		leave, ok := e.Enter()
		if !ok {
			errs = append(errs, fmt.Errorf("the verifier %q was not called: %w", e.Name, kernel.ErrInactive))
		} else {
			got, err := e.Value.v.Verify(within, changes.Change{ID: "driven", Reason: calllog.Text(ctx), Plan: changes.Plan{Params: []byte(calllog.Text(ctx))}})
			errs = append(errs, calllog.Check(ctx, e.Name, fmt.Sprint(got, err)))
			leave()
		}
		cancel()
	}
	return errors.Join(errs...)
}

// registry is what the plugin provides: the methods of verifiers.Registry and no other.
type registry struct{ a *activation }

func (r registry) Register(c *kernel.Context, name string, q verifiers.Question, v verifiers.Verifier) error {
	if err := verifiers.Check(q, v); err != nil {
		return err
	}
	return c.Effect(verifiers.Label(name), func() (kernel.Disposer, error) {
		d, err := r.a.table.Add(c, name, entry{q, v})
		if err == nil {
			r.a.f.mu.Lock()
			defer r.a.f.mu.Unlock()
			r.a.f.verifiers[name] = v
		}
		return d, err
	})
}

func (r registry) Inventory() []verifiers.Registration { return r.a.table.Inventory() }
