// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the logs definition: it holds the records that a
// test adds (07-c4-plugin-sdk.md:1454; ADR-064 decision 18, its note on the exporter). It
// imports the standard library, sdk/kernel and sdk/def only.
package fake

import (
	"context"
	"fmt"
	"slices"
	"sync"

	logs "github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Kept is how many records the fake holds.
const Kept = 64

// Fake holds the records.
type Fake struct {
	mu   sync.Mutex
	last uint64
	kept []logs.Record
}

// New returns the fake and the plugin that provides logs.Key. It takes no argument, so the
// generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/logs-fake",
		Provides: []kernel.AnyKey{logs.Key},
		Apply:    func(c *kernel.Context, _ any) error { return logs.Key.Provide(c, view{f, c}) },
	})
}

// Add adds r as the next record, whose number it writes.
func (f *Fake) Add(r logs.Record) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last++
	r.Seq, r.Attrs = f.last, slices.Clone(r.Attrs)
	if len(f.kept) == Kept {
		f.kept = f.kept[1:]
	}
	f.kept = append(f.kept, r)
}

// Inventory returns nothing: a reader leaves nothing behind.
func (*Fake) Inventory() []string { return nil }

type view struct {
	f   *Fake
	act *kernel.Context
}

func (v view) Since(ctx context.Context, seq uint64) ([]logs.Record, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("logs fake after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	var out []logs.Record
	for _, r := range v.f.kept {
		if r.Seq > seq {
			r.Attrs = slices.Clone(r.Attrs)
			out = append(out, r)
		}
	}
	return out, nil
}
