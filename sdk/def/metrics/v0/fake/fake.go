// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the metrics definition: a registry that a test
// reads with Series (07-c4-plugin-sdk.md:1454; ADR-064 decision 18). It imports the standard
// library, sdk/kernel and sdk/def only.
package fake

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake holds the metrics of the callers.
type Fake struct {
	calllog.Log

	mu      sync.Mutex
	callers []kernel.Entry
	live    []*metric
}

// New returns the fake and the plugin that provides metrics.Key. It takes no argument, so
// the generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/metrics-fake",
		Provides: []kernel.AnyKey{metrics.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return metrics.Key.ProvideFor(c, func(caller *kernel.Context) metrics.Metrics {
				entry, _ := kernel.EntryOf(caller)
				return view{f: f, act: c, plugin: f.Plugin(entry)}
			})
		},
	})
}

// Plugin is the value of the label plugin for the fibers of entry: with no module table the
// fake numbers the plugins, plugin-1 for the first one it saw.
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

// Series returns what Gather returns.
func (f *Fake) Series() []metrics.Series {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prune()
	var out []metrics.Series
	for _, m := range f.live {
		for _, s := range m.series {
			i := slices.IndexFunc(out, func(o metrics.Series) bool {
				return metrics.Compare(o, s) == 0 && o.Kind == s.Kind && slices.Equal(o.Bounds, s.Bounds)
			})
			if i < 0 {
				s.Labels, s.Bounds, s.Buckets = slices.Clone(s.Labels), slices.Clone(s.Bounds), slices.Clone(s.Buckets)
				out = append(out, s)
				continue
			}
			out[i].Value += s.Value
			out[i].Count += s.Count
			for b, n := range s.Buckets {
				out[i].Buckets[b] += n
			}
		}
	}
	slices.SortStableFunc(out, metrics.Compare)
	return out
}

// Inventory lists the registered metrics, sorted.
func (f *Fake) Inventory() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prune()
	var out []string
	for _, m := range f.live {
		out = append(out, m.d.Name)
	}
	slices.Sort(out)
	return out
}

type view struct {
	f      *Fake
	act    *kernel.Context
	plugin string
}

func (v view) Register(c *kernel.Context, d metrics.Desc) (metrics.Instrument, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("metrics fake after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := d.Check(); err != nil {
		return nil, err
	}
	f := v.f
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.live {
		if m.fiber == c.Std() && m.fiber.Err() == nil && m.plugin == v.plugin && m.d.Name == d.Name {
			if !m.d.Equal(d) {
				return nil, fmt.Errorf("%w: %q is registered, and differs", metrics.ErrDesc, d.Name)
			}
			return m, nil
		}
	}
	d.Keys = slices.Clone(d.Keys)
	m := &metric{f: f, act: v.act, plugin: v.plugin, fiber: c.Std(), d: d}
	if _, err := c.RequestEffectScope(metrics.Label(d.Name), func(es *kernel.EffectScope) error {
		return es.Defer(metrics.Label(d.Name), func(context.Context) error { f.drop(m); return nil })
	}); err != nil {
		return nil, err
	}
	f.live = append(f.live, m)
	return m, nil
}

func (f *Fake) drop(m *metric) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.live = slices.DeleteFunc(f.live, func(o *metric) bool { return o == m })
}

// prune drops the metrics of the fibers that unload: one that quiesced before its scope was
// set up runs no disposer. f.mu is held.
func (f *Fake) prune() {
	f.live = slices.DeleteFunc(f.live, func(m *metric) bool { return m.fiber.Err() != nil })
}

func (v view) Gather(ctx context.Context) ([]metrics.Series, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("metrics fake after release: %w", kernel.ErrInactive)
	}
	defer leave()
	return v.f.Series(), ctx.Err()
}

func (v view) Inventory() []string {
	leave, ok := v.act.Enter()
	if !ok {
		return nil
	}
	defer leave()
	return v.f.Inventory()
}

// metric is one registration, whose series a search finds.
type metric struct {
	f      *Fake
	act    *kernel.Context
	plugin string
	fiber  context.Context // of the activation that registered it
	d      metrics.Desc
	series []metrics.Series // under f.mu
}

func (m *metric) Record(ctx context.Context, v float64, values ...string) {
	if m.d.Admits(v, values) != nil || m.act.Std().Err() != nil {
		return
	}
	m.f.AddTenant(ctx, "Record")
	want := metrics.Series{Name: m.d.Name, Help: m.d.Help, Kind: m.d.Kind, Labels: []metrics.Attr{{Key: metrics.LabelPlugin, Value: m.plugin}}}
	if h, _ := tenants.FromContext(ctx); h.Tenant() != "" {
		want.Labels = append(want.Labels, metrics.Attr{Key: metrics.LabelTenant, Value: h.Tenant()})
	}
	for i, k := range m.d.Keys {
		want.Labels = append(want.Labels, metrics.Attr{Key: k, Value: strings.ToValidUTF8(values[i], "\uFFFD")})
	}
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	i := slices.IndexFunc(m.series, func(s metrics.Series) bool { return metrics.Compare(s, want) == 0 })
	if i < 0 {
		if want.Kind == metrics.Histogram {
			want.Bounds = m.d.Buckets()
			want.Buckets = make([]uint64, len(want.Bounds)+1)
		}
		i, m.series = len(m.series), append(m.series, want)
	}
	switch s := &m.series[i]; s.Kind {
	case metrics.Gauge:
		s.Value = v
	case metrics.Histogram:
		s.Count++
		s.Buckets[sort.SearchFloat64s(s.Bounds, v)]++
		fallthrough
	default:
		s.Value += v
	}
}
