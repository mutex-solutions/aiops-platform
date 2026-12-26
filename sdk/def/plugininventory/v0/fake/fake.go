// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the plugininventory definition: it serves the
// rows that a test sets (07-c4-plugin-sdk.md §8.2). It imports the standard library,
// sdk/kernel and sdk/def only.
package fake

import (
	"context"
	"fmt"
	"slices"
	"sync"

	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake holds the rows.
type Fake struct {
	mu   sync.Mutex
	rows []plugininventory.Row
}

// New returns the fake, with no row, and the plugin that provides plugininventory.Key.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/plugin-inventory-fake",
		Provides: []kernel.AnyKey{plugininventory.Key},
		Apply:    func(c *kernel.Context, _ any) error { return plugininventory.Key.Provide(c, view{f, c}) },
	})
}

// Set makes a copy of rows what List returns.
func (f *Fake) Set(rows ...plugininventory.Row) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = clone(rows)
}

// Inventory is empty: a caller of pluginInventory only reads, so it leaves nothing behind
// (ADR-060 decision 12).
func (*Fake) Inventory() []string { return nil }

func clone(rows []plugininventory.Row) []plugininventory.Row {
	out := slices.Clone(rows)
	for i := range out {
		out[i] = out[i].Clone()
	}
	return out
}

type view struct {
	f   *Fake
	act *kernel.Context
}

func (v view) List(ctx context.Context) ([]plugininventory.Row, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("plugininventory fake after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	return clone(v.f.rows), nil
}

func (v view) Inspect(ctx context.Context, row string) (plugininventory.Row, error) {
	rows, err := v.List(ctx)
	if err != nil {
		return plugininventory.Row{}, err
	}
	i := slices.IndexFunc(rows, func(r plugininventory.Row) bool { return r.ID == row })
	if i < 0 {
		return plugininventory.Row{}, fmt.Errorf("%w: %q", plugininventory.ErrNotFound, row)
	}
	return rows[i], nil
}
