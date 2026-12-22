// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the tracer definition: a span names the plugin and the
// tenant that the provider read, its ids travel in the context, and the handle of For
// records while a provider is ACTIVE (ADR-064 decision 18; 07-c4-plugin-sdk.md §8.2). Each
// case mounts a provider of its own.
package conformance

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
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
	// Plugin is what the provider writes into SpanData.Plugin for the fibers of entry.
	Plugin func(entry kernel.Entry) string
}

// Run runs the suite on the provider that mount gives.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "tracer", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, *Env)
		}{
			{"tracer.O1 a span has its trace and its parent", family},
			{"tracer.O2 the provider writes the plugin and the tenant", stamped},
			{"tracer.O3 a handle records while a provider is ACTIVE and gives ids otherwise", handle},
			{"tracer.O4 a span ends once and keeps its error", ends},
			{"tracer.O5 a malformed span is refused", malformed},
			{"tracer.O6 a span outlives the fiber that ended it", outlives},
		} {
			rec.Run(t, c.name, func(t *testing.T) { c.run(t, mount(t)) })
		}
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "tracer.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) { released(t, mount(t)) })
		rec.Run(t, "tracer.G2 no side door", func(t *testing.T) {
			env := mount(t)
			env.Provide(t)
			if doors := deftest.SideDoors[tracer.Tracer](env.caller(t).t); len(doors) > 0 {
				t.Fatalf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

// caller is one fiber of a plugin of its own that needs tracer and holds a handle.
type caller struct {
	fiber *kernel.Fiber
	c     *kernel.Context
	t     tracer.Tracer
	h     *tracer.Handle
	name  string
}

func (env *Env) caller(t *testing.T) caller {
	t.Helper()
	var a caller
	a.fiber = env.Root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/caller", Inject: []kernel.Dep{kernel.Need(tracer.Key)},
		Apply: func(c *kernel.Context, _ any) error { a.c, a.t, a.h = c, tracer.Key.Of(c), tracer.For(c); return nil }}), nil)
	deftest.Active(t, a.fiber)
	settle(t, env.Root)
	entry, _ := kernel.EntryOf(a.c)
	a.name = env.Plugin(entry)
	return a
}

// settle waits until the When child of a handle has bound it, or left.
func settle(t *testing.T, root *kernel.Root) {
	t.Helper()
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// finished returns the spans of every caller, which are the want named ones in this order.
func (a caller) finished(t *testing.T, want ...string) []tracer.SpanData {
	t.Helper()
	got, err := a.t.Finished(t.Context())
	var names []string
	for _, s := range got {
		names = append(names, s.Name)
	}
	if err != nil || !slices.Equal(names, want) {
		t.Fatalf("Finished = %q, %v; want %q", names, err, want)
	}
	return got
}

func span(name string) tracer.SpanData {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return tracer.SpanData{Trace: [16]byte{1}, Span: [8]byte{2}, Parent: [8]byte{3}, Name: name, Start: at, End: at.Add(time.Second),
		Attrs: []tracer.Attr{{Key: "k", Value: "v"}}}
}

func family(t *testing.T, env *Env) {
	env.Provide(t)
	a, b := env.caller(t), env.caller(t)
	before := time.Now()
	ctx, root := a.h.Start(t.Context(), "root", tracer.Attr{Key: "k", Value: "v"})
	inner, child := b.h.Start(ctx, "child") // on the handle of another plugin
	_, grandchild := a.h.Start(inner, "grandchild")
	_, sibling := a.h.Start(ctx, "sibling")
	_, other := a.h.Start(t.Context(), "other")
	for _, s := range []*tracer.Span{grandchild, child, sibling, root, other} {
		s.End(nil)
	}
	got := a.finished(t, "grandchild", "child", "sibling", "root", "other")
	g, c, s, r, o := got[0], got[1], got[2], got[3], got[4]
	if r.Parent != [8]byte{} || o.Parent != [8]byte{} || r.Trace == o.Trace {
		t.Errorf("the two roots are %+v and %+v; want two traces with no parent", r, o)
	}
	if c.Trace != r.Trace || g.Trace != r.Trace || s.Trace != r.Trace || c.Parent != r.Span || s.Parent != r.Span || g.Parent != c.Span {
		t.Errorf("the tree is broken: %+v", got)
	}
	ids := map[[8]byte]bool{}
	for _, s := range got {
		ids[s.Span] = true
		if s.Check() != nil || s.Start.Before(before) || s.End.After(time.Now()) {
			t.Errorf("the span is malformed: %+v", s)
		}
	}
	if len(ids) != 5 || !slices.Equal(r.Attrs, []tracer.Attr{{Key: "k", Value: "v"}}) {
		t.Errorf("%d ids of 5 spans, and the root has the attributes %v", len(ids), r.Attrs)
	}
}

func stamped(t *testing.T, env *Env) {
	env.Provide(t)
	a, b := env.caller(t), env.caller(t)
	if a.name == "" || a.name == b.name {
		t.Fatalf("the plugins have the names %q and %q", a.name, b.name)
	}
	forged := span("forged")
	forged.Plugin, forged.Tenant = b.name, "tenant-b"
	if err := a.t.Record(t.Context(), forged); err != nil {
		t.Fatal(err)
	}
	if err := a.t.Record(tenantsfake.As(t.Context(), "tenant-a"), forged); err != nil {
		t.Fatal(err)
	}
	_, s := b.h.Start(tenantsfake.As(t.Context(), "tenant-b"), "handle")
	s.End(nil)
	forged.Attrs[0].Value = "changed" // it was copied
	got := a.finished(t, "forged", "forged", "handle")
	want := span("forged")
	want.Plugin = a.name
	if !reflect.DeepEqual(got[0], want) {
		t.Errorf("the span is %+v; want %+v", got[0], want)
	}
	if want.Tenant = "tenant-a"; !reflect.DeepEqual(got[1], want) {
		t.Errorf("the span is %+v; want %+v", got[1], want)
	}
	if got[2].Plugin != b.name || got[2].Tenant != "tenant-b" {
		t.Errorf("the span of the handle is of %q and %q; want %q and tenant-b", got[2].Plugin, got[2].Tenant, b.name)
	}
	got[0].Attrs[0].Value = "changed"
	if again := a.finished(t, "forged", "forged", "handle"); again[0].Attrs[0].Value != "v" {
		t.Error("Finished gave its own attributes away")
	}
}

func handle(t *testing.T, env *Env) {
	applied := 0
	var h *tracer.Handle
	f := env.Root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/handle", Inject: []kernel.Dep{kernel.Want(tracer.Key)},
		Apply: func(c *kernel.Context, _ any) error { applied++; h = tracer.For(c); return nil }}), nil)
	deftest.Active(t, f) // with no provider
	ctx, early := h.Start(t.Context(), "early")
	early.End(nil)
	provider := env.Provide(t)
	reader := env.caller(t)
	_, s := h.Start(ctx, "bound")
	_, late := h.Start(ctx, "late")
	s.End(nil)
	got := reader.finished(t, "bound")
	if got[0].Trace == [16]byte{} || got[0].Parent == [8]byte{} {
		t.Errorf("the context of a span that nobody recorded carries no ids: %+v", got[0])
	}
	deftest.Dispose(t, env.Root, provider)
	late.End(nil)
	if _, s := h.Start(ctx, "gone"); s != nil {
		s.End(nil)
	}
	env.Provide(t)
	reader = env.caller(t)
	_, s = h.Start(ctx, "again")
	s.End(nil)
	names, err := reader.t.Finished(t.Context()) // what the first provider held is its own
	if err != nil || len(names) == 0 || names[len(names)-1].Name != "again" ||
		slices.ContainsFunc(names, func(s tracer.SpanData) bool { return s.Name == "gone" || s.Name == "late" || s.Name == "early" }) {
		t.Errorf("Finished = %+v, %v; want again, and no span that ended with no provider", names, err)
	}
	if st, err := f.State(t.Context()); st != kernel.Active || err != nil || applied != 1 {
		t.Errorf("the plugin is %s, %v and applied %d times; want ACTIVE and once", st, err, applied)
	}
}

func ends(t *testing.T, env *Env) {
	env.Provide(t)
	a := env.caller(t)
	_, failed := a.h.Start(t.Context(), "failed")
	failed.End(errors.New("no route"))
	failed.End(nil)
	_, well := a.h.Start(t.Context(), "well")
	well.End(nil)
	well.End(errors.New("too late"))
	if got := a.finished(t, "failed", "well"); got[0].Error != "no route" || got[1].Error != "" {
		t.Errorf("the errors are %q and %q", got[0].Error, got[1].Error)
	}
}

func malformed(t *testing.T, env *Env) {
	env.Provide(t)
	a := env.caller(t)
	for name, change := range map[string]func(*tracer.SpanData){
		"no name": func(s *tracer.SpanData) { s.Name = "" }, "no trace": func(s *tracer.SpanData) { s.Trace = [16]byte{} },
		"no id": func(s *tracer.SpanData) { s.Span = [8]byte{} }, "its own parent": func(s *tracer.SpanData) { s.Parent = s.Span },
		"no start": func(s *tracer.SpanData) { s.Start = time.Time{} }, "an end before its start": func(s *tracer.SpanData) { s.End = s.Start.Add(-1) },
	} {
		s := span("span")
		change(&s)
		if err := a.t.Record(t.Context(), s); !errors.Is(err, tracer.ErrSpan) {
			t.Errorf("Record of a span with %s = %v; want ErrSpan", name, err)
		}
	}
	a.finished(t)
}

func outlives(t *testing.T, env *Env) {
	env.Provide(t)
	a, b := env.caller(t), env.caller(t)
	_, s := a.h.Start(t.Context(), "last")
	s.End(nil)
	_, open := a.h.Start(t.Context(), "open")
	deftest.Dispose(t, env.Root, a.fiber)
	open.End(nil) // the handle left with its fiber
	if got := b.finished(t, "last"); got[0].Plugin != a.name {
		t.Errorf("the span is of %q; want %q", got[0].Plugin, a.name)
	}
}

func released(t *testing.T, env *Env) {
	provider := env.Provide(t)
	a := env.caller(t)
	deftest.Dispose(t, env.Root, provider)
	if err := deftest.ReadError(func() { tracer.Key.Of(a.c) }); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("the key = %v, want ErrInactive", err)
	}
	if err := a.t.Record(context.Background(), span("span")); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Record = %v, want ErrInactive", err)
	}
	if got, err := a.t.Finished(t.Context()); !errors.Is(err, kernel.ErrInactive) || got != nil {
		t.Errorf("Finished = %v, %v; want ErrInactive", got, err)
	}
}
