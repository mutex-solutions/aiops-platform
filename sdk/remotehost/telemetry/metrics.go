// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	metricsv1 "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/protobuf/proto"

	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotemetrics "github.com/mutex-solutions/aiops-platform/sdk/remote/def/metrics/v0"
)

// Metrics provides metrics.Key in a plugin process. Register and Record collect, and Gather
// and Inventory hold nothing there.
var Metrics remote.Adapter = remote.CallbackAdapter(remotemetrics.Definition, metrics.Key, func(c *kernel.Context, s remote.Session) error {
	calls := remotemetrics.Client{S: s}
	m := &meter{client: client[point]{what: "metrics", encode: points, export: func(ctx context.Context, data []byte) error {
		_, err := calls.Export(ctx, &remotemetrics.ExportRequest{Data: data}) // the kernel counts what it drops
		return err
	}}}
	m.start(c)
	return metrics.Key.Provide(c, metrics.Metrics(m))
})

type meter struct {
	client[point]
	regs   sync.Mutex
	metric []*metric
}

// metric is one registered metric of one fiber.
type metric struct {
	of    *meter
	fiber context.Context
	d     metrics.Desc
	warn  sync.Once
}

// point is one observation.
type point struct {
	m      *metric
	at     time.Time
	v      float64
	values []string
}

func (m *meter) Register(c *kernel.Context, d metrics.Desc) (metrics.Instrument, error) {
	leave, err := m.enter()
	if err != nil {
		return nil, err
	}
	defer leave()
	if err := d.Check(); err != nil {
		return nil, err
	}
	m.regs.Lock()
	defer m.regs.Unlock()
	// A fiber that quiesced before its effect was recorded runs no disposer.
	m.metric = slices.DeleteFunc(m.metric, func(o *metric) bool { return o.fiber.Err() != nil })
	for _, r := range m.metric {
		if r.fiber == c.Std() && r.d.Name == d.Name {
			if !r.d.Equal(d) {
				return nil, fmt.Errorf("%w: %q is registered, and differs", metrics.ErrDesc, d.Name)
			}
			return r, nil
		}
	}
	d.Keys, d.Bounds = slices.Clone(d.Keys), d.Buckets()
	r := &metric{of: m, fiber: c.Std(), d: d}
	if _, err := c.RequestEffectScope(metrics.Label(d.Name), func(es *kernel.EffectScope) error {
		return es.Defer(metrics.Label(d.Name), func(context.Context) error {
			m.regs.Lock()
			defer m.regs.Unlock()
			m.metric = slices.DeleteFunc(m.metric, func(o *metric) bool { return o == r })
			return nil
		})
	}); err != nil {
		return nil, err
	}
	m.metric = append(m.metric, r)
	return r, nil
}

func (m *meter) Gather(ctx context.Context) ([]metrics.Series, error) {
	leave, err := m.enter()
	if err != nil {
		return nil, err
	}
	leave()
	return nil, ctx.Err()
}

func (m *meter) Inventory() []string { return nil }

// Record is metrics.Instrument. The tenant of the series is that of the connection, which
// the kernel knows, so ctx is not read.
func (m *metric) Record(_ context.Context, v float64, values ...string) {
	if err := m.d.Admits(v, values); err != nil {
		m.warn.Do(func() {
			m.of.log.Warn("an observation of a metric is dropped, and so is any later one like it", "error", err)
		})
		return
	}
	if m.fiber.Err() == nil && m.of.act.Std().Err() == nil {
		m.of.add(point{m, time.Now(), v, slices.Clone(values)})
	}
}

// points is one OTLP MetricsData that holds each point in the order of its metric: a counter
// is a monotonic sum and a histogram a histogram of one value, both of delta temporality.
func points(ps []point) proto.Message {
	const delta = metricsv1.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA
	at, out := map[*metric]*metricsv1.Metric{}, &metricsv1.ScopeMetrics{}
	for _, p := range ps {
		d := p.m.d
		m := at[p.m]
		if m == nil {
			m = &metricsv1.Metric{Name: d.Name, Description: text(d.Help)}
			switch d.Kind {
			case metrics.Counter:
				m.Data = &metricsv1.Metric_Sum{Sum: &metricsv1.Sum{IsMonotonic: true, AggregationTemporality: delta}}
			case metrics.Gauge:
				m.Data = &metricsv1.Metric_Gauge{Gauge: &metricsv1.Gauge{}}
			case metrics.Histogram:
				m.Data = &metricsv1.Metric_Histogram{Histogram: &metricsv1.Histogram{AggregationTemporality: delta}}
			}
			at[p.m], out.Metrics = m, append(out.Metrics, m)
		}
		var labels []*commonv1.KeyValue
		for i, k := range d.Keys {
			labels = append(labels, attribute(k, p.values[i]))
		}
		nanos := uint64(p.at.UnixNano())
		n := &metricsv1.NumberDataPoint{Attributes: labels, TimeUnixNano: nanos, Value: &metricsv1.NumberDataPoint_AsDouble{AsDouble: p.v}}
		switch data := m.Data.(type) {
		case *metricsv1.Metric_Sum:
			data.Sum.DataPoints = append(data.Sum.DataPoints, n)
		case *metricsv1.Metric_Gauge:
			data.Gauge.DataPoints = append(data.Gauge.DataPoints, n)
		case *metricsv1.Metric_Histogram:
			buckets := make([]uint64, len(d.Bounds)+1)
			buckets[sort.SearchFloat64s(d.Bounds, p.v)] = 1
			data.Histogram.DataPoints = append(data.Histogram.DataPoints, &metricsv1.HistogramDataPoint{Attributes: labels, TimeUnixNano: nanos,
				Count: 1, Sum: &p.v, ExplicitBounds: d.Bounds, BucketCounts: buckets})
		}
	}
	return &metricsv1.MetricsData{ResourceMetrics: []*metricsv1.ResourceMetrics{{ScopeMetrics: []*metricsv1.ScopeMetrics{out}}}}
}
