// SPDX-License-Identifier: Apache-2.0

// Package telemetry is the provider of metrics and of tracer (03-c3-kernel.md:69; ADR-064
// decision 18). It holds the series of each fiber until that fiber unloads, and the most
// recent spans, in the memory of the process. It exports nothing and imports no upstream: an
// exporter is a row of its own, outside aiops-core, that reads Gather and Finished. While
// the kill switch telemetry-disabled is on, both are empty and the row stays ACTIVE.
package telemetry

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/telemetry"

// keptSpans is how many finished spans the row keeps. Once there are as many, the plugin with
// the most of them gives one up for each new one, so none pushes out those of the others.
const keptSpans = 1024

// Config is the row config, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(launch.KillSwitchesKey), kernel.Need(launch.ModuleTableKey), kernel.Need(kernel.LoggerKey)},
	Provides: []kernel.AnyKey{metrics.Key, tracer.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		r := &row{act: c, modules: launch.ModuleTableKey.Of(c), log: kernel.LoggerKey.Of(c).For(c),
			off: launch.KillSwitchesKey.Of(c).On(launch.TelemetryDisabled), held: map[string]int{}}
		if err := metrics.Key.ProvideFor(c, func(caller *kernel.Context) metrics.Metrics {
			return metricsView{r, r.pluginOf(caller)}
		}); err != nil {
			return err
		}
		return tracer.Key.ProvideFor(c, func(caller *kernel.Context) tracer.Tracer {
			return tracerView{r, r.pluginOf(caller)}
		})
	},
})

type row struct {
	act     *kernel.Context
	modules launch.ModuleTable
	log     *slog.Logger
	off     bool // the kill switch, which the process reads once

	mu      sync.Mutex
	metrics []*metric         // in the order they were registered
	spans   []tracer.SpanData // the oldest first
	held    map[string]int    // how many of them a plugin has
}

// pluginOf is the id of the plugin whose row caller is, that of the remote plugin for a row
// of the proxy, or "" for one that the module table does not hold.
func (r *row) pluginOf(caller *kernel.Context) string {
	entry, _ := kernel.EntryOf(caller)
	origin, _ := loader.OriginScope.From(caller)
	info, _ := r.modules.Lookup(entry, origin)
	return info.ID
}

func (r *row) enter(ctx context.Context) (func(), error) {
	leave, ok := r.act.Enter()
	if !ok {
		return nil, fmt.Errorf("telemetry after release: %w", kernel.ErrInactive)
	}
	if err := ctx.Err(); err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

type metricsView struct {
	r      *row
	plugin string
}

func (v metricsView) Register(c *kernel.Context, d metrics.Desc) (metrics.Instrument, error) {
	r, fiber := v.r, c.Std()
	leave, err := r.enter(context.Background())
	if err != nil {
		return nil, err
	}
	defer leave()
	if err := d.Check(); err != nil {
		return nil, err
	}
	if v.plugin == "" {
		return nil, fmt.Errorf("%w: %s", metrics.ErrCaller, d.Name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.metrics {
		if m.fiber == fiber && fiber.Err() == nil && // one that left is refused below
			m.plugin == v.plugin && m.d.Name == d.Name {
			if !m.d.Equal(d) {
				return nil, fmt.Errorf("%w: %q is registered, and differs", metrics.ErrDesc, d.Name)
			}
			return m, nil
		}
	}
	d.Keys, d.Bounds = slices.Clone(d.Keys), d.Buckets()
	m := &metric{r: r, plugin: v.plugin, fiber: fiber, d: d, series: map[string]*metrics.Series{}}
	if _, err := c.RequestEffectScope(metrics.Label(d.Name), func(es *kernel.EffectScope) error {
		return es.Defer(metrics.Label(d.Name), func(context.Context) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.metrics = slices.DeleteFunc(r.metrics, func(o *metric) bool { return o == m })
			return nil
		})
	}); err != nil {
		return nil, err
	}
	r.metrics = append(r.metrics, m)
	return m, nil
}

// live returns the metrics of the fibers that run. It drops those of a fiber that unloads,
// since one that quiesced before its effect was recorded runs no disposer.
func (r *row) live() []*metric {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.metrics = slices.DeleteFunc(r.metrics, func(m *metric) bool { return m.fiber.Err() != nil })
	return slices.Clone(r.metrics)
}

func (v metricsView) Gather(ctx context.Context) ([]metrics.Series, error) {
	leave, err := v.r.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	if v.r.off {
		return nil, nil
	}
	at := map[string]int{} // where the series of an identity is in out
	var out []metrics.Series
	for _, m := range v.r.live() {
		id := fmt.Sprintf("%q %q %q %q %v ", m.d.Name, m.plugin, m.d.Kind, m.d.Keys, m.d.Bounds)
		m.mu.Lock()
		for values, s := range m.series {
			i, ok := at[id+values]
			if !ok {
				at[id+values] = len(out)
				c := *s
				c.Labels, c.Bounds, c.Buckets = slices.Clone(s.Labels), slices.Clone(s.Bounds), slices.Clone(s.Buckets)
				out = append(out, c)
				continue
			}
			out[i].Value += s.Value
			out[i].Count += s.Count
			for b, n := range s.Buckets {
				out[i].Buckets[b] += n
			}
		}
		m.mu.Unlock()
	}
	slices.SortFunc(out, metrics.Compare)
	return out, nil
}

func (v metricsView) Inventory() []string {
	leave, ok := v.r.act.Enter()
	if !ok {
		return nil
	}
	defer leave()
	var out []string
	for _, m := range v.r.live() {
		out = append(out, m.d.Name)
	}
	slices.Sort(out)
	return out
}

// metric is one registered metric of one fiber.
type metric struct {
	r      *row
	plugin string
	fiber  context.Context // of the activation that registered it
	d      metrics.Desc

	mu     sync.Mutex
	series map[string]*metrics.Series // by the tenant and the values
	warned bool
}

// Record is metrics.Instrument.
// ponytail: one lock for each metric; shard its series if the load of ADR-064 decision 40
// shows callers that wait for each other.
func (m *metric) Record(ctx context.Context, v float64, values ...string) {
	if m.r.off {
		return
	}
	if err := m.d.Admits(v, values); err != nil {
		m.mu.Lock()
		first := !m.warned
		m.warned = true
		m.mu.Unlock()
		if first {
			m.r.log.Warn("an observation of a metric is dropped, and so is any later one like it", "of", m.plugin, "error", err)
		}
		return
	}
	h, _ := tenants.FromContext(ctx)
	parts := make([]string, 0, len(values)+1)
	parts = append(parts, h.Tenant())
	for _, v := range values {
		parts = append(parts, strings.ToValidUTF8(v, "\uFFFD"))
	}
	key := strings.Join(parts, "\xff") // a byte that no valid value holds
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.series[key]
	if s == nil {
		s = m.start(parts)
		m.series[key] = s
	}
	switch m.d.Kind {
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

// start returns the empty series of parts, the tenant and then the values.
func (m *metric) start(parts []string) *metrics.Series {
	s := &metrics.Series{Name: m.d.Name, Help: m.d.Help, Kind: m.d.Kind, Bounds: m.d.Bounds,
		Labels: []metrics.Attr{{Key: metrics.LabelPlugin, Value: m.plugin}}}
	if parts[0] != "" {
		s.Labels = append(s.Labels, metrics.Attr{Key: metrics.LabelTenant, Value: parts[0]})
	}
	for i, k := range m.d.Keys {
		s.Labels = append(s.Labels, metrics.Attr{Key: k, Value: parts[i+1]})
	}
	if m.d.Kind == metrics.Histogram {
		s.Buckets = make([]uint64, len(s.Bounds)+1)
	}
	return s
}

type tracerView struct {
	r      *row
	plugin string
}

func (v tracerView) Record(ctx context.Context, s tracer.SpanData) error {
	leave, err := v.r.enter(context.Background()) // a span of a call that was cancelled counts
	if err != nil {
		return err
	}
	defer leave()
	if err := s.Check(); err != nil {
		return err
	}
	if v.plugin == "" {
		return fmt.Errorf("%w: %q", tracer.ErrCaller, s.Name)
	}
	if v.r.off {
		return nil
	}
	h, _ := tenants.FromContext(ctx)
	s.Plugin, s.Tenant, s.Attrs = v.plugin, h.Tenant(), slices.Clone(s.Attrs)
	v.r.mu.Lock()
	defer v.r.mu.Unlock()
	v.r.keep(s)
	return nil
}

// keep adds s to the spans. The caller holds r.mu.
func (r *row) keep(s tracer.SpanData) {
	if len(r.spans) == keptSpans {
		most := s.Plugin
		for id, n := range r.held {
			if n > r.held[most] {
				most = id
			}
		}
		// The ones before its oldest move up by one, and there are few when it has the most.
		i := slices.IndexFunc(r.spans, func(o tracer.SpanData) bool { return o.Plugin == most })
		copy(r.spans[1:i+1], r.spans[:i])
		r.spans = r.spans[1:] // append moves the rest once the array is used up
		if r.held[most]--; r.held[most] == 0 {
			delete(r.held, most)
		}
	}
	r.spans = append(r.spans, s)
	r.held[s.Plugin]++
}

func (v tracerView) Finished(ctx context.Context) ([]tracer.SpanData, error) {
	leave, err := v.r.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	v.r.mu.Lock()
	out := slices.Clone(v.r.spans)
	v.r.mu.Unlock()
	for i := range out {
		out[i].Attrs = slices.Clone(out[i].Attrs)
	}
	return out, nil
}
