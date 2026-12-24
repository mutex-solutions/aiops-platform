// SPDX-License-Identifier: Apache-2.0

package health

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Table holds probes and asks them. A provider serves one, so each keeps the Deadline and
// contains a panic alike; the zero value is empty.
type Table struct {
	mu     sync.Mutex
	probes []*probe
}

// Serve returns the registry that the provider of act provides: its calls return
// kernel.ErrInactive once act is released.
func (t *Table) Serve(act *kernel.Context) Registry { return view{t, act} }

type view struct {
	t   *Table
	act *kernel.Context
}

func (v view) Register(c *kernel.Context, name string, p Probe) error {
	leave, ok := v.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if p == nil || !nameRule.MatchString(name) {
		return fmt.Errorf("%w: %q is malformed, or has no probe", ErrProbe, name)
	}
	row, _ := composition.RowOf(c)
	own := &probe{c: c, p: p, row: row, name: name}
	t := v.t
	return c.Effect(Label(name), func() (kernel.Disposer, error) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if slices.ContainsFunc(t.probes, func(o *probe) bool { return o.name == name && o.c.Std() == c.Std() }) {
			return nil, fmt.Errorf("%w: %q is registered", ErrProbe, name)
		}
		t.probes = append(t.probes, own)
		return func(context.Context) error {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.probes = slices.DeleteFunc(t.probes, func(o *probe) bool { return o == own })
			return nil
		}, nil
	})
}

func (v view) Read(ctx context.Context) ([]Reading, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	return v.t.Read(ctx)
}

func (v view) Inventory() []string {
	leave, ok := v.act.Enter()
	if !ok {
		return nil
	}
	defer leave()
	return v.t.Inventory()
}

// live returns the probes of the fibers that run.
func (t *Table) live() []*probe {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(t.probes), func(p *probe) bool { return p.c.Std().Err() != nil })
}

// Inventory is Registry.Inventory.
func (t *Table) Inventory() []string {
	var out []string
	for _, p := range t.live() {
		out = append(out, p.name)
	}
	slices.Sort(out)
	return out
}

// Read is Registry.Read. A probe runs as tracked work of its own fiber, so one that ignores
// its context holds, past the Deadline, neither the reader nor the provider but the fiber
// that registered it. While its call runs no other one starts: each reader shares it.
func (t *Table) Read(ctx context.Context) ([]Reading, error) {
	bounded, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	probes := t.live()
	calls := make([]*call, len(probes))
	for i, p := range probes {
		calls[i] = p.ask()
	}
	var out []Reading
	for i, p := range probes {
		at := calls[i]
		if at == nil {
			continue
		}
		select {
		case <-at.done:
		case <-bounded.Done():
		case <-p.c.Std().Done():
		}
		r := Reading{Row: p.row, Name: p.name, Status: Failed, Detail: fmt.Sprintf("no answer within %s", Deadline)}
		select {
		case <-at.done: // also where the Deadline passed while an earlier one was read
			r.Status, r.Detail = at.status, at.detail
		default:
		}
		if p.c.Std().Err() == nil {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b Reading) int { return cmp.Or(cmp.Compare(a.Row, b.Row), cmp.Compare(a.Name, b.Name)) })
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// probe is one registration, and call one call of it.
type probe struct {
	c         *kernel.Context
	p         Probe
	row, name string

	mu sync.Mutex
	at *call // the one that runs
}

type call struct {
	done   chan struct{}
	status Status
	detail string
}

// ask returns the call that runs, or a new one, or nil for a fiber that unloads, which
// refuses the work by a panic (kernel.Context.Go).
func (p *probe) ask() *call {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.at == nil {
		at := &call{done: make(chan struct{})}
		func() {
			defer func() { _ = recover() }()
			p.c.Go("health probe", func(ctx context.Context) error { p.run(ctx, at); return nil })
			p.at = at
		}()
	}
	return p.at
}

func (p *probe) run(ctx context.Context, at *call) {
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	defer func() {
		if v := recover(); v != nil {
			at.status, at.detail = Failed, fmt.Sprintf("the probe panicked: %v", v)
		} else if severity[at.status] == 0 {
			at.status, at.detail = Failed, fmt.Sprintf("the probe answered the unknown status %q", at.status)
		}
		p.mu.Lock()
		p.at = nil
		p.mu.Unlock()
		close(at.done)
	}()
	at.status, at.detail = p.p(ctx)
}
