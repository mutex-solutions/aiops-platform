// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the metrics definition: the series of a plugin carry
// its id and the tenant of the call, they leave with its fiber, and the handle of For is a
// no-op while no provider is ACTIVE (ADR-064 decision 18; 07-c4-plugin-sdk.md §8.2). Each
// case mounts a provider of its own.
package conformance

import (
	"context"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount makes a root for the provider under test, with what that provider needs.
type Mount func(t *testing.T) *Env

// Env is one root.
type Env struct {
	Root *kernel.Root
	// Provide mounts the provider, which is ACTIVE when it returns. A case mounts it once
	// more after it disposed it.
	Provide func(t *testing.T) *kernel.Fiber
	// Plugin is the value that the provider gives the label plugin for the fibers of entry.
	Plugin func(entry kernel.Entry) string
}

// The metrics of the cases.
const (
	calls = "aiops_conformance_calls_total"
	depth = "aiops_conformance_queue_depth_items"
	took  = "aiops_conformance_work_seconds"
)

// Run runs the suite on the provider that mount gives.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "metrics", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, *Env)
		}{
			{"metrics.O1 a counter adds, a gauge is set and a histogram fills its buckets", kinds},
			{"metrics.O2 the labels plugin and tenant come from the caller and the handle", labels},
			{"metrics.O3 the series of a fiber leave with it", fiberLeaves},
			{"metrics.O4 a handle records while a provider is ACTIVE and is a no-op otherwise", handle},
			{"metrics.O5 a malformed metric and a malformed observation are refused", malformed},
			{"metrics.O6 the rows of one plugin share their series", rows},
			{"metrics.O7 no observation of concurrent callers is lost", concurrent},
		} {
			rec.Run(t, c.name, func(t *testing.T) { c.run(t, mount(t)) })
		}
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "metrics.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) { released(t, mount(t)) })
		rec.Run(t, "metrics.G2 no side door", func(t *testing.T) {
			env := mount(t)
			env.Provide(t)
			a := env.caller(t, plugin("conformance/a"))
			doors := append(deftest.SideDoors[metrics.Metrics](a.m), deftest.SideDoors[metrics.Instrument](a.register(t, counter()))...)
			if len(doors) > 0 {
				t.Fatalf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

func counter(keys ...string) metrics.Desc {
	return metrics.Desc{Name: calls, Help: "Calls.", Kind: metrics.Counter, Keys: keys}
}

// plugin is a plugin with an entry of its own: two mounts of the value are two rows of it.
func plugin(id string) kernel.Plugin { return kernel.Define(kernel.Plugin{ID: id}) }

// caller is one fiber that needs metrics.
type caller struct {
	fiber *kernel.Fiber
	c     *kernel.Context
	m     metrics.Metrics
	label string
}

func (env *Env) caller(t *testing.T, p kernel.Plugin) caller {
	t.Helper()
	var a caller
	p.Inject = []kernel.Dep{kernel.Need(metrics.Key)}
	p.Apply = func(c *kernel.Context, _ any) error { a.c, a.m = c, metrics.Key.Of(c); return nil }
	a.fiber = env.Root.Plugin(p, nil)
	deftest.Active(t, a.fiber)
	entry, _ := kernel.EntryOf(a.c)
	a.label = env.Plugin(entry)
	return a
}

func (a caller) register(t *testing.T, d metrics.Desc) metrics.Instrument {
	t.Helper()
	i, err := a.m.Register(a.c, d)
	if err != nil || i == nil {
		t.Fatalf("Register of %+v = %v, %v; want an instrument", d, i, err)
	}
	return i
}

func (a caller) refused(t *testing.T, c *kernel.Context, d metrics.Desc, want error) {
	t.Helper()
	if i, err := a.m.Register(c, d); !errors.Is(err, want) || i != nil {
		t.Errorf("Register of %+v = %v, %v; want %v", d, i, err, want)
	}
}

// wants fails unless Gather returns exactly the series want, in the order of Compare.
func (a caller) wants(t *testing.T, want ...metrics.Series) {
	t.Helper()
	got, err := a.m.Gather(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(want, metrics.Compare)
	if len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
		t.Errorf("Gather =\n%+v; want\n%+v", got, want)
	}
}

// series is one series of a counter; labels holds a key and then its value.
func series(value float64, labels ...string) metrics.Series {
	s := metrics.Series{Name: calls, Help: "Calls.", Kind: metrics.Counter, Value: value}
	for i := 0; i < len(labels); i += 2 {
		s.Labels = append(s.Labels, metrics.Attr{Key: labels[i], Value: labels[i+1]})
	}
	return s
}

func kinds(t *testing.T, env *Env) {
	env.Provide(t)
	a, ctx := env.caller(t, plugin("conformance/a")), t.Context()
	n := a.register(t, counter("result"))
	g := a.register(t, metrics.Desc{Name: depth, Kind: metrics.Gauge})
	h := a.register(t, metrics.Desc{Name: took, Kind: metrics.Histogram, Bounds: []float64{1, 2.5}})
	def := a.register(t, metrics.Desc{Name: "aiops_conformance_wait_seconds", Kind: metrics.Histogram})
	a.wants(t) // a metric with no observation has no series
	n.Record(ctx, 2, "ok")
	n.Record(ctx, .5, "ok")
	n.Record(ctx, 0, "error")
	for _, v := range []float64{7, -3} {
		g.Record(ctx, v)
	}
	for _, v := range []float64{-1, 1, 1.5, 2.5, 3, 4} { // a bound is part of its bucket
		h.Record(ctx, v)
	}
	def.Record(ctx, .3)
	us := []metrics.Attr{{Key: metrics.LabelPlugin, Value: a.label}}
	bounds := metrics.Desc{Kind: metrics.Histogram}.Buckets()
	buckets := make([]uint64, len(bounds)+1)
	i, _ := slices.BinarySearch(bounds, .3)
	buckets[i] = 1
	want := []metrics.Series{
		series(2.5, "plugin", a.label, "result", "ok"), series(0, "plugin", a.label, "result", "error"),
		{Name: depth, Kind: metrics.Gauge, Labels: us, Value: -3},
		{Name: took, Kind: metrics.Histogram, Labels: us, Value: 11, Count: 6, Bounds: []float64{1, 2.5}, Buckets: []uint64{2, 2, 2}},
		{Name: "aiops_conformance_wait_seconds", Kind: metrics.Histogram, Labels: us, Value: .3, Count: 1, Bounds: bounds, Buckets: buckets},
	}
	a.wants(t, want...)
	got, err := a.m.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range got { // a copy: what a reader does to it reaches nobody
		s.Labels[0].Value = "changed"
		for i := range s.Buckets {
			s.Bounds[0], s.Buckets[i] = 0, 99
		}
	}
	a.wants(t, want...)
}

func labels(t *testing.T, env *Env) {
	env.Provide(t)
	a, b := env.caller(t, plugin("conformance/a")), env.caller(t, plugin("conformance/b"))
	if a.label == "" || a.label == b.label {
		t.Fatalf("the plugins have the labels %q and %q", a.label, b.label)
	}
	n := a.register(t, counter())
	n.Record(t.Context(), 1)
	n.Record(tenantsfake.As(t.Context(), "tenant-a"), 2)
	n.Record(tenantsfake.As(t.Context(), "tenant-b"), 3)
	b.register(t, counter()).Record(t.Context(), 4)
	// The plugin is that of the view, and the fiber that of the argument.
	byA, err := a.m.Register(b.c, metrics.Desc{Name: "aiops_conformance_lent_total", Kind: metrics.Counter, Keys: []string{"key"}})
	if err != nil {
		t.Fatal(err)
	}
	byA.Record(t.Context(), 5, "a\xffz")
	// Values that read alike when they are joined are two series.
	two, err := a.m.Register(a.c, metrics.Desc{Name: "aiops_conformance_two_total", Kind: metrics.Counter, Keys: []string{"one", "two"}})
	if err != nil {
		t.Fatal(err)
	}
	two.Record(t.Context(), 6, "x", "yz")
	two.Record(t.Context(), 7, "xy", "z")
	pair := func(v float64, one, other string) metrics.Series {
		return metrics.Series{Name: "aiops_conformance_two_total", Kind: metrics.Counter, Value: v,
			Labels: []metrics.Attr{{Key: "plugin", Value: a.label}, {Key: "one", Value: one}, {Key: "two", Value: other}}}
	}
	want := []metrics.Series{series(1, "plugin", a.label), series(2, "plugin", a.label, "tenant", "tenant-a"),
		series(3, "plugin", a.label, "tenant", "tenant-b"), series(4, "plugin", b.label)}
	a.wants(t, append(slices.Clone(want), metrics.Series{Name: "aiops_conformance_lent_total", Kind: metrics.Counter, Value: 5,
		Labels: []metrics.Attr{{Key: "plugin", Value: a.label}, {Key: "key", Value: "a\uFFFDz"}}}, pair(6, "x", "yz"), pair(7, "xy", "z"))...)
	if got, want := a.m.Inventory(), []string{calls, calls, "aiops_conformance_lent_total", "aiops_conformance_two_total"}; !slices.Equal(got, want) {
		t.Errorf("Inventory = %q; want %q", got, want)
	}
	deftest.Dispose(t, env.Root, b.fiber)
	a.wants(t, append(want[:3:3], pair(6, "x", "yz"), pair(7, "xy", "z"))...)
}

func fiberLeaves(t *testing.T, env *Env) {
	env.Provide(t)
	a, b := env.caller(t, plugin("conformance/a")), env.caller(t, plugin("conformance/b"))
	kept := a.register(t, counter())
	kept.Record(t.Context(), 1)
	b.register(t, counter()).Record(t.Context(), 2)
	for _, a := range []caller{a, b} { // the ledger of the fiber names the metric
		if effects, err := a.fiber.Effects(t.Context()); err != nil || !slices.Contains(effects, metrics.Label(calls)) {
			t.Errorf("the ledger of the caller holds %q, %v; want %q", effects, err, metrics.Label(calls))
		}
	}
	deftest.Dispose(t, env.Root, a.fiber)
	kept.Record(t.Context(), 1)
	b.wants(t, series(2, "plugin", b.label))
	if got := b.m.Inventory(); !slices.Equal(got, []string{calls}) {
		t.Errorf("Inventory after the unload = %q", got)
	}
	b.refused(t, a.c, counter(), kernel.ErrInactiveEffect)
	// An Apply that fails ends its fiber before the kernel recorded the effect.
	var gone caller
	failed := env.Root.Plugin(deftest.Plugin("conformance/failed", []kernel.Dep{kernel.Need(metrics.Key)}, nil, nil, func(c *kernel.Context) error {
		gone.c, gone.m = c, metrics.Key.Of(c)
		n, err := gone.m.Register(c, counter())
		if err == nil {
			n.Record(t.Context(), 4)
			err = errors.New("the apply fails")
		}
		return err
	}), nil)
	_ = deftest.Failure(t, failed)
	gone.refused(t, gone.c, counter(), kernel.ErrInactiveEffect) // and before anybody read what is left of it
	b.wants(t, series(2, "plugin", b.label))
	if got := b.m.Inventory(); !slices.Equal(got, []string{calls}) {
		t.Errorf("Inventory after an Apply that failed = %q", got)
	}
}

func handle(t *testing.T, env *Env) {
	applied := 0
	var c *kernel.Context
	var n metrics.Instrument
	p := kernel.Define(kernel.Plugin{ID: "conformance/handle", Inject: []kernel.Dep{kernel.Want(metrics.Key)},
		Apply: func(cc *kernel.Context, _ any) error {
			applied++
			c, n = cc, metrics.For(cc).Counter(calls, "Calls.")
			return nil
		}})
	f := env.Root.Plugin(p, nil)
	deftest.Active(t, f) // with no provider
	entry, _ := kernel.EntryOf(c)
	n.Record(t.Context(), 1)
	for range 2 {
		provider := env.Provide(t)
		if err := env.Root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		n.Record(t.Context(), 2)
		reader := env.caller(t, plugin("conformance/reader"))
		reader.wants(t, series(2, "plugin", env.Plugin(entry)))
		deftest.Dispose(t, env.Root, provider)
		n.Record(t.Context(), 4)
	}
	if st, err := f.State(t.Context()); st != kernel.Active || err != nil || applied != 1 {
		t.Errorf("the plugin is %s, %v and applied %d times; want ACTIVE and once", st, err, applied)
	}
	env.Provide(t)
	if err := env.Root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	n.Record(t.Context(), 1)
	deftest.Dispose(t, env.Root, f)
	reader := env.caller(t, plugin("conformance/reader"))
	reader.wants(t)
	if got := reader.m.Inventory(); len(got) != 0 {
		t.Errorf("the fiber left %q", got)
	}
}

func malformed(t *testing.T, env *Env) {
	env.Provide(t)
	a := env.caller(t, plugin("conformance/a"))
	with := func(change func(*metrics.Desc)) metrics.Desc {
		d := metrics.Desc{Name: took, Kind: metrics.Histogram}
		change(&d)
		return d
	}
	for _, d := range []metrics.Desc{
		{Name: "", Kind: metrics.Gauge}, {Name: "conformance_queue_depth_items", Kind: metrics.Gauge},
		{Name: "aiops_queue_items", Kind: metrics.Gauge}, {Name: "aiops_Conformance_depth_items", Kind: metrics.Gauge},
		{Name: "aiops_conformance_2_items", Kind: metrics.Gauge}, {Name: "aiops_conformance_depth_", Kind: metrics.Gauge},
		{Name: "aiops_conformance_" + strings.Repeat("a", 200) + "_items", Kind: metrics.Gauge},
		{Name: calls, Kind: metrics.Gauge}, {Name: took, Kind: metrics.Counter}, {Name: took}, {Name: took, Kind: "summary"},
		{Name: depth, Kind: metrics.Gauge, Bounds: []float64{1}},
		counter("plugin"), counter("tenant"), counter(""), counter("a.b"), counter("A"), counter("a", "a"),
		with(func(d *metrics.Desc) { d.Bounds = []float64{1, 1} }), with(func(d *metrics.Desc) { d.Bounds = []float64{2, 1} }),
		with(func(d *metrics.Desc) { d.Bounds = []float64{math.Inf(1)} }), with(func(d *metrics.Desc) { d.Bounds = []float64{math.NaN()} }),
	} {
		a.refused(t, a.c, d, metrics.ErrDesc)
	}
	n := a.register(t, counter("result"))
	if again := a.register(t, counter("result")); again != n {
		t.Error("an equal Register of one fiber returned another instrument")
	}
	a.refused(t, a.c, counter("reason"), metrics.ErrDesc)
	n.Record(t.Context(), 1, "ok")
	n.Record(t.Context(), 1)
	n.Record(t.Context(), 1, "ok", "ok")
	n.Record(t.Context(), -1, "ok")
	n.Record(t.Context(), math.NaN(), "ok")
	n.Record(t.Context(), math.Inf(1), "ok")
	a.wants(t, series(1, "plugin", a.label, "result", "ok"))
	if got := a.m.Inventory(); !slices.Equal(got, []string{calls}) {
		t.Errorf("Inventory = %q; want the one that was not refused", got)
	}
}

func rows(t *testing.T, env *Env) {
	env.Provide(t)
	p := plugin("conformance/a")
	first, second := env.caller(t, p), env.caller(t, p)
	if first.label != second.label {
		t.Fatalf("two rows of one plugin have the labels %q and %q", first.label, second.label)
	}
	h := metrics.Desc{Name: took, Kind: metrics.Histogram, Bounds: []float64{1}}
	for i, a := range []caller{first, second} {
		a.register(t, counter()).Record(t.Context(), float64(i+1))
		a.register(t, h).Record(t.Context(), float64(i+1))
	}
	us := []metrics.Attr{{Key: metrics.LabelPlugin, Value: first.label}}
	one := metrics.Series{Name: took, Kind: metrics.Histogram, Labels: us, Value: 3, Count: 2, Bounds: []float64{1}, Buckets: []uint64{1, 1}}
	first.wants(t, series(3, "plugin", first.label), one)
	first.wants(t, series(3, "plugin", first.label), one) // the first read added nothing up in place
	deftest.Dispose(t, env.Root, first.fiber)
	one.Value, one.Count, one.Buckets = 2, 1, []uint64{0, 1}
	second.wants(t, series(2, "plugin", first.label), one)
}

func concurrent(t *testing.T, env *Env) {
	env.Provide(t)
	a := env.caller(t, plugin("conformance/a"))
	const callers, each = 16, 200
	tenant := tenantsfake.As(t.Context(), "tenant-a")
	var wg sync.WaitGroup
	for range callers {
		wg.Go(func() {
			n, err := a.m.Register(a.c, counter())
			if err != nil {
				t.Error(err)
				return
			}
			for i := range each {
				n.Record([]context.Context{t.Context(), tenant}[i%2], 1)
				if _, err := a.m.Gather(t.Context()); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	a.wants(t, series(callers*each/2, "plugin", a.label), series(callers*each/2, "plugin", a.label, "tenant", "tenant-a"))
}

func released(t *testing.T, env *Env) {
	provider := env.Provide(t)
	a := env.caller(t, plugin("conformance/a"))
	n := a.register(t, counter())
	n.Record(t.Context(), 1)
	deftest.Dispose(t, env.Root, provider)
	if err := deftest.ReadError(func() { metrics.Key.Of(a.c) }); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("the key = %v, want ErrInactive", err)
	}
	a.refused(t, a.c, counter("other"), kernel.ErrInactive)
	if got, err := a.m.Gather(t.Context()); !errors.Is(err, kernel.ErrInactive) || got != nil {
		t.Errorf("Gather = %v, %v; want ErrInactive", got, err)
	}
	if got := a.m.Inventory(); got != nil {
		t.Errorf("Inventory = %q, want nothing", got)
	}
	n.Record(t.Context(), 1) // it has no error to return, and does nothing
}
