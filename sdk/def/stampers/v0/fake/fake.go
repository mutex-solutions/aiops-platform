// SPDX-License-Identifier: Apache-2.0

// Package fake is the recording dispatcher of the stampers definition
// (07-c4-plugin-sdk.md:494; plugin-system-2026-11.md §5): it keeps the guard of the
// definition, records every call and keeps every registered stamper readable. Its guard
// has fixed limits, per row: a call may take one second, four calls may be in flight,
// and three failed calls in a row open the breaker, which lets a trial call through
// each 100 ms. A contribution that panics fails its call with an error. It imports the
// standard library, sdk/kernel and its definition only.
package fake

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	stampers "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Registry is a recording stampers.Registry. Its own methods act on the current
// activation of its plugin.
type Registry struct {
	mu    sync.Mutex
	cur   *activation // the current activation; nil before one
	calls []Call
}

// activation is what one activation of the plugin provides: the methods of
// stampers.Registry over its own registrations, which return kernel.ErrInactive
// once the activation is released, whatever activation follows it.
type activation struct {
	f     *Registry
	c     *kernel.Context
	table map[string]*registered // guarded by f.mu
}

type registered struct {
	c *kernel.Context
	e stampers.Stamper
	g *guard // of the row: the names that the activation of c registered share it
}

// The limits of the guard (07-c4-plugin-sdk.md:520, M2).
const (
	deadline   = time.Second
	inFlight   = 4
	breakAfter = 3
	rest       = 100 * time.Millisecond
)

// guard is the cap and the breaker of one row, guarded by the registry's mu.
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
			a := &activation{f: f, c: c, table: map[string]*registered{}}
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			return stampers.Key.Provide(c, a)
		}})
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

// Contribution returns the stamper registered under name with the current activation,
// so a test can call it after its fiber is released.
func (f *Registry) Contribution(name string) (stampers.Stamper, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cur == nil || f.cur.table[name] == nil {
		return nil, false
	}
	return f.cur.table[name].e, true
}

func (a *activation) Register(c *kernel.Context, name string, e stampers.Stamper) error {
	leave, ok := a.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if name == "" {
		return stampers.ErrName
	}
	r := &registered{c: c, e: e, g: &guard{}}
	return c.Effect(stampers.Label(name), func() (kernel.Disposer, error) {
		a.f.mu.Lock()
		defer a.f.mu.Unlock()
		if a.table[name] != nil {
			return nil, stampers.ErrName
		}
		for _, other := range a.table {
			if other.c.Std() == c.Std() { // one activation: c, Extend, Isolate and Intercept share it
				r.g = other.g
			}
		}
		a.table[name] = r
		return func(context.Context) error {
			a.f.mu.Lock()
			defer a.f.mu.Unlock()
			if a.table[name] == r {
				delete(a.table, name)
			}
			return nil
		}, nil
	})
}

func (a *activation) Stamp(ctx context.Context, name, body string) (string, error) {
	leave, ok := a.c.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	a.f.mu.Lock()
	a.f.calls = append(a.f.calls, Call{Name: name, Body: body})
	r := a.table[name]
	admitted := r != nil && r.g.admit()
	a.f.mu.Unlock()
	if r == nil {
		return "", stampers.ErrUnknown
	}
	if !admitted {
		return "unstamped", nil // the fallback
	}
	done, ok := r.c.Enter()
	if !ok {
		a.settle(r.g, false, false)
		return "", stampers.ErrUnknown
	}
	defer done()
	within, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	// A panic of the contribution ends here, as the error of the call: the place of the
	// call is given back and the row has failed.
	out, err := func() (out string, err error) {
		defer func() {
			if p := recover(); p != nil {
				out, err = "", fmt.Errorf("the contribution %q panicked: %v", name, p)
			}
		}()
		return r.e.Stamp(within, body)
	}()
	a.settle(r.g, err == nil, err != nil && ctx.Err() == nil)
	return out, err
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

// Inventory lists the registered names, sorted; nothing once the activation is
// released.
func (a *activation) Inventory() []string {
	leave, ok := a.c.Enter()
	if !ok {
		return nil
	}
	defer leave()
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	return slices.Sorted(maps.Keys(a.table))
}
