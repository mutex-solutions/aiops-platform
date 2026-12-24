// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the tracer definition, which keeps every span
// for a test to read with Spans (07-c4-plugin-sdk.md:1454; ADR-064 decision 18). It imports
// the standard library, sdk/kernel and sdk/def only.
package fake

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake holds the finished spans of the callers.
type Fake struct {
	calllog.Log

	mu      sync.Mutex
	callers []kernel.Entry
	spans   []tracer.SpanData
}

// New returns the fake and the plugin that provides tracer.Key. It takes no argument, so
// the generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/tracer-fake",
		Provides: []kernel.AnyKey{tracer.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return tracer.Key.ProvideFor(c, func(caller *kernel.Context) tracer.Tracer {
				entry, _ := kernel.EntryOf(caller)
				return view{f: f, act: c, plugin: f.Plugin(entry)}
			})
		},
	})
}

// Plugin is the Plugin of the spans of the fibers of entry: with no module table the fake
// numbers the plugins, plugin-1 for the first one it saw.
func (f *Fake) Plugin(entry kernel.Entry) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.Index(f.callers, entry)
	if i < 0 {
		i = len(f.callers)
		f.callers = append(f.callers, entry)
	}
	return fmt.Sprintf("plugin-%d", i+1)
}

// Spans returns what Finished returns: every span that was recorded.
func (f *Fake) Spans() []tracer.SpanData {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.spans)
	for i := range out {
		out[i].Attrs = slices.Clone(out[i].Attrs)
	}
	return out
}

// Inventory returns nothing: a span is a record and no registration.
func (*Fake) Inventory() []string { return nil }

type view struct {
	f      *Fake
	act    *kernel.Context
	plugin string
}

func (v view) enter() (func(), error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("tracer fake after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}

func (v view) Record(ctx context.Context, s tracer.SpanData) error {
	v.f.AddTenant(ctx, "Record")
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	if err := s.Check(); err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	s.Plugin, s.Tenant, s.Attrs = v.plugin, h.Tenant(), slices.Clone(s.Attrs)
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	v.f.spans = append(v.f.spans, s)
	return nil
}

func (v view) Finished(ctx context.Context) ([]tracer.SpanData, error) {
	leave, err := v.enter()
	if err != nil {
		return nil, err
	}
	defer leave()
	return v.f.Spans(), ctx.Err()
}
