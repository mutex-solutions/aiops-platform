// SPDX-License-Identifier: Apache-2.0

// Package fake is the recording dispatcher of the stampers definition
// (07-c4-plugin-sdk.md:494; plugin-system-2026-11.md §5): it keeps the guard of the
// definition, records every call and keeps every registered stamper readable. Its guard
// has fixed limits, per tenant and row: a call may take one second, four calls may be in
// flight, and three failed calls in a row open the breaker, which lets a trial call through
// each 100 ms. A contribution that panics fails its call with an error. Its contributions
// are in tenants.Table, as those of every registry; a row is enabled for a tenant unless
// Disable or a provider of tenants on the same root says otherwise. It imports the standard
// library, sdk/kernel and definitions only.
package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	stampers "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Registry is a recording stampers.Registry. Its own methods act on the current
// activation of its plugin.
type Registry struct {
	calllog.Log

	mu    sync.Mutex
	cur   *activation // the current activation; nil before one
	calls []Call
	rows  calllog.Rows
}

// key is a row for one tenant, "" for a call that has none.
type key struct{ tenant, row string }

// activation is what one activation of the plugin provides: the methods of
// stampers.Registry over its own registrations, which return kernel.ErrInactive
// once the activation is released, whatever activation follows it.
type activation struct {
	f      *Registry
	c      *kernel.Context
	table  *tenants.Table[registered]
	guards map[key]*guard // guarded by f.mu
}

type registered struct {
	s   stampers.Stamper
	act string // the activation that registered it: its row where no loader mounted it
}

// The limits of the guard (07-c4-plugin-sdk.md:520, M2).
const (
	deadline   = time.Second
	inFlight   = 4
	breakAfter = 3
	rest       = 100 * time.Millisecond
)

// guard is the cap and the breaker of one row for one tenant, guarded by the registry's mu.
type guard struct {
	flying, failed int       // the calls in flight; the calls that failed in a row
	until          time.Time // with the breaker open: when it lets the next trial through
}

// admit takes a place for one call, unless the row is at the cap or its breaker is
// open: an open breaker admits one call as a trial each rest.
func (g *guard) admit() bool {
	now := time.Now()
	if g.flying == inFlight || g.failed >= breakAfter && now.Before(g.until) {
		return false
	}
	g.flying++
	g.until = now.Add(rest)
	return true
}

// Call is one recorded call of Stamp.
type Call struct{ Name, Body string }

var (
	_ stampers.Registry = (*Registry)(nil)
	_ stampers.Registry = (*activation)(nil)
)

// New returns an empty registry and the plugin that provides it under stampers.Key.
// Each call returns a new plugin value, a new entry of its own. Every activation of
// the plugin starts with no registration and provides a value of its own with the
// methods of stampers.Registry only: Calls and Contribution are the test's (no side
// door, 07-c4-plugin-sdk.md §4.3).
func New() (*Registry, kernel.Plugin) {
	f := &Registry{}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/stampers-fake", Provides: []kernel.AnyKey{stampers.Key},
		Apply: func(c *kernel.Context, _ any) error {
			f.rows.Follow(c)
			a := &activation{f: f, c: c, table: tenants.NewTable[registered](c, stampers.Key, &f.rows, &f.rows), guards: map[key]*guard{}}
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			return stampers.Key.Provide(c, a)
		}})
}

// Disable makes row not enabled for the tenant: no call for it reaches a contribution of the
// row. The row is its composed id, and "" is each row that a test mounts with no loader.
func (f *Registry) Disable(row, tenant string) { f.rows.Disable(row, tenant) }

// Row returns the composed id of the row that registered name with the current activation, ""
// for one that a test mounts with no loader.
func (f *Registry) Row(name string) string {
	if a := f.current(); a != nil {
		for _, r := range a.table.Inventory() {
			if r.Name == name {
				return r.Row
			}
		}
	}
	return ""
}

func (f *Registry) current() *activation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cur
}

// Register adds e under name as an effect of c's fiber, with the current activation.
func (f *Registry) Register(c *kernel.Context, name string, e stampers.Stamper) error {
	if a := f.current(); a != nil {
		return a.Register(c, name, e)
	}
	return kernel.ErrInactive
}

// Stamp records the call and calls the stamper registered under name with the current
// activation, under the guard of its row.
func (f *Registry) Stamp(ctx context.Context, name, body string) (string, error) {
	if a := f.current(); a != nil {
		return a.Stamp(ctx, name, body)
	}
	return "", kernel.ErrInactive
}

// Inventory lists the names registered with the current activation, sorted.
func (f *Registry) Inventory() []string {
	if a := f.current(); a != nil {
		return a.Inventory()
	}
	return nil
}

// Calls returns every call of Stamp so far, in order, of every activation.
func (f *Registry) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Contribution returns the stamper of process scope registered under name with the current
// activation, so a test can call it after its fiber is released.
func (f *Registry) Contribution(name string) (stampers.Stamper, bool) {
	a := f.current()
	if a == nil {
		return nil, false
	}
	e, err := a.table.LookupProcess(name)
	return e.Value.s, err == nil
}

// Drive calls each stamper that a call for the tenant of ctx reaches once under ctx, outside the
// guard, so that no row that failed before is left out, and fails when an answer holds what
// another tenant sent.
func (f *Registry) Drive(ctx context.Context) error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	var errs []error
	for _, e := range a.table.All(ctx) {
		within, cancel := calllog.Entry(ctx)
		out, called, _ := call(within, e, calllog.Text(ctx))
		cancel()
		if !called {
			errs = append(errs, fmt.Errorf("%q was not called: %w", e.Name, kernel.ErrInactive))
		}
		errs = append(errs, calllog.Check(ctx, e.Name, out))
	}
	return errors.Join(errs...)
}

func (a *activation) Register(c *kernel.Context, name string, s stampers.Stamper) error {
	leave, ok := a.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	return c.Effect(stampers.Label(name), func() (kernel.Disposer, error) {
		d, err := a.table.Add(c, name, registered{s: s, act: fmt.Sprintf("%p", c.Std())})
		if errors.Is(err, tenants.ErrName) {
			err = fmt.Errorf("%w: %w", stampers.ErrName, err)
		}
		return d, err
	})
}

func (a *activation) Stamp(ctx context.Context, name, body string) (string, error) {
	a.f.AddTenant(ctx, "Stamp", []byte(body))
	leave, ok := a.c.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	a.f.mu.Lock()
	a.f.calls = append(a.f.calls, Call{Name: name, Body: body})
	a.f.mu.Unlock()
	h, _ := tenants.FromContext(ctx)
	var e tenants.Entry[registered]
	var err error
	if h.Tenant() == "" {
		e, err = a.table.LookupProcess(name)
	} else {
		e, err = a.table.Lookup(ctx, name)
	}
	if err != nil {
		return "", fmt.Errorf("%w: %w", stampers.ErrUnknown, err)
	}
	k := key{h.Tenant(), cmp.Or(e.Row, e.Value.act)}
	a.f.mu.Lock()
	if a.guards[k] == nil {
		a.guards[k] = &guard{}
	}
	g := a.guards[k]
	admitted := g.admit()
	a.f.mu.Unlock()
	if !admitted {
		return "unstamped", nil // the fallback
	}
	out, called, err := call(ctx, e, body)
	a.settle(g, called && err == nil, called && err != nil && ctx.Err() == nil)
	return out, err
}

// call calls the contribution once, with the deadline of the guard and a lease on its fiber.
// called is false when the fiber is gone. A panic of the contribution ends here, as the
// error of the call: the place of the call is given back and the row has failed.
func call(ctx context.Context, r tenants.Entry[registered], body string) (out string, called bool, err error) {
	done, ok := r.Enter()
	if !ok {
		return "", false, stampers.ErrUnknown
	}
	defer done()
	called = true
	within, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			out, err = "", fmt.Errorf("the contribution %q panicked: %v", r.Name, p)
		}
	}()
	out, err = r.Value.s.Stamp(within, body)
	return out, called, err
}

// settle gives back the place of a call and counts its outcome: ok closes the
// breaker and failed counts towards it. A call that ends with the caller's own
// context is neither, since it says nothing of the row.
func (a *activation) settle(g *guard, ok, failed bool) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	g.flying--
	if ok {
		g.failed = 0
	} else if failed {
		g.failed++
		g.until = time.Now().Add(rest)
	}
}

// Inventory lists the registered names, of the process and of every tenant, sorted; nothing
// once the activation is released.
func (a *activation) Inventory() []string {
	var out []string
	for _, r := range a.table.Inventory() { // sorted by name
		out = append(out, r.Name)
	}
	return slices.Compact(out)
}
