// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the sidecars definition: a static table of
// lines, each with an attempt value, that a test sets and removes, and the reports that
// it was given, which the test reads (07-c4-plugin-sdk.md:1456; ADR-047 decision 61). It
// holds a report against the attempt value that the report names, as a provider does,
// so an instance is ready while the table holds its line and no report holds against
// the line's attempt value. It runs no timer and reads no file: a test moves it by
// calls, and through Recheck asks the kernel for the check again with Root.Notify of
// sidecars.Key on the root of kerneltest, as the factory of the suite does (ADR-047
// decision 67, its note of 2026-12-05). A call through sidecars.Bound is recorded under the
// tenant of the tree, and one through sidecars.Key, which names no tenant, is not. It
// imports the standard library, sdk/kernel and definitions only.
package fake

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Sidecars is the fake. Set Recheck before the plugin is mounted.
type Sidecars struct {
	calllog.Log

	// Recheck is how the fake asks the kernel to run the availability check of sidecars
	// again: after a report it holds, and at a lookup that finds the name not ready. A
	// nil Recheck asks nothing.
	Recheck func()

	mu      sync.Mutex
	lines   map[string]sidecars.Endpoint
	held    map[string]string // the attempt value of the report that holds against each name
	reports []Report
}

// Report is a report that the fake was given.
type Report struct{ Name, Attempt string }

// New returns an empty fake and the plugin that provides sidecars.Key. Each activation
// provides a view per consumer, with the methods of sidecars.Sidecars only, which
// answers kernel.ErrInactive once that activation is released (no side door,
// 07-c4-plugin-sdk.md §4.3).
func New() (*Sidecars, kernel.Plugin) {
	f := &Sidecars{lines: map[string]sidecars.Endpoint{}, held: map[string]string{}}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/sidecars-fake",
		Provides: []kernel.AnyKey{sidecars.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return sidecars.Key.ProvideFor(c, func(caller *kernel.Context) sidecars.Sidecars {
				h, _ := tenants.Scope.From(caller)
				return view{f: f, act: c, names: names(caller), h: h}
			}, kernel.Available(func(caller *kernel.Context) bool { return f.ready(names(caller)...) }))
		},
	})
}

// names returns the instances that the consumer caller names in its need, of the key or of its
// bound form (ADR-065, the addition on T10).
func names(caller *kernel.Context) []string {
	var out []string
	for _, k := range []kernel.AnyKey{sidecars.Key, sidecars.Bound} {
		for _, in := range kernel.Intercepts[sidecars.Instances](caller, k) {
			out = append(out, in...)
		}
	}
	return out
}

// Set writes the line of name, with its address and attempt value.
func (f *Sidecars) Set(name, address, attempt string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lines[name] = sidecars.Endpoint{Address: address, Attempt: attempt}
}

// Remove deletes the line of name.
func (f *Sidecars) Remove(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.lines, name)
}

// Reports returns the reports that the fake was given, in their order.
func (f *Sidecars) Reports() []Report {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reports)
}

// Inventory returns nothing: a report holds no registration of the caller.
func (*Sidecars) Inventory() []string { return nil }

// ready reports whether each name has a line against whose attempt value no report
// holds.
func (f *Sidecars) ready(names ...string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range names {
		if _, ok := f.line(n); !ok {
			return false
		}
	}
	return true
}

// line returns the line of name while it is ready; f.mu is held.
func (f *Sidecars) line(name string) (sidecars.Endpoint, bool) {
	e, ok := f.lines[name]
	if attempt, held := f.held[name]; !ok || held && attempt == e.Attempt {
		return sidecars.Endpoint{}, false
	}
	return e, true
}

func (f *Sidecars) recheck() {
	if f.Recheck != nil {
		f.Recheck()
	}
}

// view is what an activation provides to one consumer.
type view struct {
	f     *Sidecars
	act   *kernel.Context
	names []string
	h     tenants.Handle // of the tree of the consumer, the zero handle outside one
}

func (v view) record(method string) { v.f.AddTenant(tenants.With(context.Background(), v.h), method) }

func (v view) Endpoint(name string) (sidecars.Endpoint, error) {
	v.record("Endpoint")
	e, ready, err := v.lookup(name)
	if err == nil && !ready {
		v.f.recheck()
		err = fmt.Errorf("sidecars fake: %q: %w", name, sidecars.ErrNotReady)
	}
	return e, err
}

// lookup returns the line of a declared name and whether it is ready.
func (v view) lookup(name string) (sidecars.Endpoint, bool, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return sidecars.Endpoint{}, false, kernel.ErrInactive
	}
	defer leave()
	if !slices.Contains(v.names, name) {
		return sidecars.Endpoint{}, false, fmt.Errorf("sidecars fake: the consumer did not declare the instance %q in its need", name)
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	e, ok := v.f.line(name)
	return e, ok, nil
}

// Report keeps the report, holds it against the attempt value of the line when it
// names that value, and then asks for the check.
func (v view) Report(name, attempt string) {
	v.record("Report")
	if v.hold(name, attempt) {
		v.f.recheck()
	}
}

func (v view) hold(name, attempt string) bool {
	leave, ok := v.act.Enter()
	if !ok {
		return false
	}
	defer leave()
	if !slices.Contains(v.names, name) {
		return false
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	v.f.reports = append(v.f.reports, Report{Name: name, Attempt: attempt})
	if e, ok := v.f.lines[name]; ok && e.Attempt == attempt {
		v.f.held[name] = attempt
	}
	return true
}
