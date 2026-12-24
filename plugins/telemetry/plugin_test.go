// SPDX-License-Identifier: Apache-2.0

package telemetry_test

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const calls = "aiops_test_calls_total"

// user is a mounted row that uses both keys, as a plugin does and directly.
type user struct {
	c *kernel.Context
	m metrics.Metrics
	t tracer.Tracer
	n metrics.Instrument
	h *tracer.Handle
}

func (u *user) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/user", Inject: []kernel.Dep{kernel.Need(metrics.Key), kernel.Need(tracer.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			u.c, u.m, u.t = c, metrics.Key.Of(c), tracer.Key.Of(c)
			u.n, u.h = metrics.For(c).Counter(calls, "", "key"), tracer.For(c)
			return nil
		}})
}

// mount mounts p on parent and waits until the handles of its row are bound.
func (s *site) mount(t *testing.T, parent *kernel.Context, p kernel.Plugin) {
	t.Helper()
	if err := parent.Plugin(p, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (u *user) use(t *testing.T) {
	u.n.Record(t.Context(), 1, "v")
	_, s := u.h.Start(t.Context(), "work")
	s.End(nil)
}

// read returns the labels plugin of the series and the plugins of the spans, sorted by the
// provider.
func (u *user) read(t *testing.T) (series, spans string) {
	t.Helper()
	got, err := u.m.Gather(t.Context())
	done, terr := u.t.Finished(t.Context())
	if err := errors.Join(err, terr); err != nil {
		t.Fatal(err)
	}
	for _, s := range got {
		series += s.Labels[0].Value + " "
	}
	for _, s := range done {
		spans += s.Plugin + " "
	}
	return series, spans
}

func TestKillSwitchServesNothing(t *testing.T) {
	for off, want := range map[bool]string{false: "test/plugin-2 ", true: ""} {
		t.Run(fmt.Sprint(off), func(t *testing.T) {
			s, u := newSite(t, off), user{}
			f := s.provide(t)
			s.mount(t, s.root.Context(), kernel.Define(kernel.Plugin{ID: "test/other", Inject: []kernel.Dep{kernel.Need(metrics.Key)},
				Apply: func(c *kernel.Context, _ any) error { metrics.Key.Of(c); return nil }}))
			s.mount(t, s.root.Context(), u.plugin())
			u.use(t)
			if series, spans := u.read(t); series != want || spans != want {
				t.Errorf("the series are of %q and the spans of %q; want %q", series, spans, want)
			}
			if st, err := f.State(t.Context()); st != kernel.Active || err != nil {
				t.Errorf("the row is %s, %v; want ACTIVE", st, err)
			}
			if got := u.m.Inventory(); len(got) != 1 {
				t.Errorf("Inventory = %q; want the metric, switch or no switch", got)
			}
			// What is malformed is refused all the same, so a site finds it with either.
			if _, err := u.m.Register(u.c, metrics.Desc{}); !errors.Is(err, metrics.ErrDesc) {
				t.Errorf("Register = %v; want ErrDesc", err)
			}
		})
	}
}

func TestTwoRowsEachCarryTheirOwnID(t *testing.T) {
	s := newSite(t, false)
	s.provide(t)
	var a, b user
	s.mount(t, s.root.Context(), a.plugin())
	s.mount(t, s.root.Context(), b.plugin())
	b.use(t)
	a.use(t)
	if series, spans := a.read(t); series != "test/plugin-1 test/plugin-2 " || spans != "test/plugin-2 test/plugin-1 " {
		t.Errorf("the series are of %q and the spans of %q", series, spans)
	}
}

// A row under an installed artifact carries the id of its plugin and not that of the
// artifact, and the row of a remote plugin that of the remote plugin, which the module table
// answers from the origin (ADR-064 decision 3).
func TestPluginLabelOfAnArtifactRow(t *testing.T) {
	s := newSite(t, false)
	s.remote = map[string]string{"acme/remote": "acme/far"}
	s.provide(t)
	var host *kernel.Context
	s.mount(t, s.root.Context(), kernel.Define(kernel.Plugin{ID: "test/loader", Provides: []kernel.AnyKey{loader.Key},
		Apply: func(c *kernel.Context, _ any) error {
			host = c
			return loader.Key.Provide(c, struct{ loader.Loader }{})
		}}))
	for origin, want := range map[string]string{"acme/bundle": "test/plugin-1 ", "acme/remote": "acme/far "} {
		t.Run(origin, func(t *testing.T) {
			scoped, err := loader.OriginScope.With(host, origin)
			if err != nil {
				t.Fatal(err)
			}
			var u user
			p := u.plugin()
			s.ids = nil
			f := scoped.Plugin(p, nil)
			if err := errors.Join(f.Await(t.Context()), s.root.Settle(t.Context())); err != nil {
				t.Fatal(err)
			}
			u.use(t)
			series, spans := u.read(t)
			if series != want || !strings.HasSuffix(spans, want) {
				t.Errorf("the series are of %q and the spans of %q; want %q", series, spans, want)
			}
			if err := errors.Join(f.Dispose(t.Context()), f.Await(t.Context())); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A caller that the module table does not hold has no label, so nothing takes it.
func TestCallerOutsideTheModuleTableIsRefused(t *testing.T) {
	s := newSite(t, false)
	s.provide(t)
	var u user
	p := u.plugin()
	s.mount(t, s.root.Context(), kernel.Plugin{ID: p.ID, Inject: p.Inject, Apply: func(c *kernel.Context, _ any) error {
		u.c, u.m, u.t = c, metrics.Key.Of(c), tracer.Key.Of(c)
		return nil
	}})
	if i, err := u.m.Register(u.c, metrics.Desc{Name: calls, Kind: metrics.Counter}); !errors.Is(err, metrics.ErrCaller) || i != nil {
		t.Errorf("Register = %v, %v; want ErrCaller", i, err)
	}
	at := time.Now()
	if err := u.t.Record(t.Context(), tracer.SpanData{Trace: [16]byte{1}, Span: [8]byte{1}, Name: "work", Start: at, End: at}); !errors.Is(err, tracer.ErrCaller) {
		t.Errorf("Record = %v; want ErrCaller", err)
	}
}

func TestTheOldestSpansGiveWay(t *testing.T) {
	const kept = 1024
	s := newSite(t, false)
	s.provide(t)
	var u user
	s.mount(t, s.root.Context(), u.plugin())
	for i := range 3*kept + 7 {
		_, span := u.h.Start(t.Context(), fmt.Sprint(i))
		span.End(nil)
	}
	got, err := u.t.Finished(t.Context())
	if err != nil || len(got) != kept || got[0].Name != fmt.Sprint(2*kept+7) || got[kept-1].Name != fmt.Sprint(3*kept+6) {
		t.Fatalf("Finished holds %d spans, %v; want the last %d", len(got), err, kept)
	}
}

// A plugin with many spans takes the room of its own ones, not of those of the others.
func TestAPluginKeepsItsShareOfTheSpans(t *testing.T) {
	const kept = 1024
	s := newSite(t, false)
	s.provide(t)
	var few, many user
	s.mount(t, s.root.Context(), few.plugin())
	s.mount(t, s.root.Context(), many.plugin())
	finish := func(u *user, n int) {
		for i := range n {
			_, span := u.h.Start(t.Context(), fmt.Sprint(i))
			span.End(nil)
		}
	}
	finish(&many, 100)
	finish(&few, 10)
	finish(&many, 3*kept)
	finish(&few, 10)
	got, err := few.t.Finished(t.Context())
	if err != nil || len(got) != kept {
		t.Fatalf("Finished holds %d spans, %v; want %d", len(got), err, kept)
	}
	var names []string
	last := map[string]tracer.SpanData{}
	for _, g := range got {
		if g.End.Before(last[g.Plugin].End) {
			t.Errorf("the span %s of %s is not in its order", g.Name, g.Plugin)
		}
		if last[g.Plugin] = g; g.Plugin == "test/plugin-1" {
			names = append(names, g.Name)
		}
	}
	if want := "0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9"; strings.Join(names, " ") != want || last["test/plugin-2"].Name != fmt.Sprint(3*kept-1) {
		t.Errorf("the spans %v of the plugin with few are left, want all; the last of the other is %s", names, last["test/plugin-2"].Name)
	}
}

// A dropped observation is said once for each metric, with the plugin that made it.
func TestDroppedObservationIsLoggedOnce(t *testing.T) {
	var log bytes.Buffer
	s := newSite(t, false, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(&log, nil) }))
	s.provide(t)
	var u user
	s.mount(t, s.root.Context(), u.plugin())
	for range 3 {
		u.n.Record(t.Context(), 1)
		u.n.Record(t.Context(), -1, "v")
	}
	if got := log.String(); strings.Count(got, calls) != 1 || !strings.Contains(got, "test/plugin-1") {
		t.Errorf("the log holds\n%s\nwant one line that names the metric and its plugin", got)
	}
}
