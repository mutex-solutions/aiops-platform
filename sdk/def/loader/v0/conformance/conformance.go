// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the loader definition: what the real loader
// and the fake must both do (07-c4-plugin-sdk.md, T2 "every provider and the fake
// behave the same"). It drives a loader through its interface and its three hooks
// and checks the outcomes, the refusals, the mount state and fiber state of each
// entry, the payloads the hooks carry, that a call after the provider's release
// fails with kernel.ErrInactive, and that the provided value has no method outside
// the interface. It imports the standard library,
// sdk/kernel and definitions only.
package conformance

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Setup is what the launcher gives a loader: the role of the process, the plugins
// that rows name, by id, and the volatile config paths of each plugin id.
type Setup struct {
	Role     string
	Plugins  map[string]kernel.Plugin
	Volatile map[string][]string
	// Remote names the plugin whose activation reports Reason and fails.
	// It is absent from Plugins. With Pending set it reports Reason and stays
	// PENDING instead. An empty Remote asks for no such fixture.
	Remote, Reason string
	Pending        bool
}

// Mount mounts a provider of loader.Key with no entry, set up as s says, on a root of
// its own, and returns the root and the provider's fiber, ACTIVE. The suite reads the
// loader through a consumer of the key, mounts its listener on the root and releases
// the provider by disposing the fiber.
type Mount func(t *testing.T, s Setup) (*kernel.Root, *kernel.Fiber)

// The process role and the two plugins that rows name. Neither plugin does anything.
const (
	role = "api"
	p    = "conformance/p"
	q    = "conformance/q"
)

const group = loader.GroupPlugin

// Run runs the suite, each case on a loader of its own.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "loader", "obligations", "guard")
	rec.Run(t, "mount states", func(t *testing.T) {
		s := start(t, mount, nil)
		off, other, h := row("off", p), row("w", p), row("h", group)
		off.Enabled, other.Roles, h.Enabled = false, []string{"worker"}, false
		s.apply([]string{"created a", "recorded off", "recorded w", "created g", "created g:c", "recorded h", "recorded h:c"},
			create(row("a", p)), create(off), create(other), create(row("g", group)), create(child("g", "c", p)), create(h), create(child("h", "c", p)))
		s.is("a", loader.Mounted, kernel.Active)
		s.is("g", loader.Mounted, kernel.Active)
		s.is("g:c", loader.Mounted, kernel.Active)
		s.is("off", loader.Disabled, "")
		s.is("w", loader.OtherRole, "")
		s.is("h", loader.Disabled, "")
		s.is("h:c", loader.ParentUnmounted, "")
		if _, err := s.ld.Await(t.Context(), "nope"); !errors.Is(err, loader.ErrNotFound) {
			t.Errorf("Await of an unknown id = %v", err)
		}
		if _, ok := s.ld.Locate("nope"); ok {
			t.Error("Locate found an unknown id")
		}
		h.Enabled = true // enabling a group mounts the entries under it
		s.apply([]string{"created h"}, update(h))
		s.is("h", loader.Mounted, kernel.Active)
		s.is("h:c", loader.Mounted, kernel.Active)
		s.heard([]string{"a", "g", "g:c", "h", "h:c"})
	})

	rec.Run(t, "a row of tenant scope is recorded and not mounted", func(t *testing.T) {
		s := start(t, mount, nil)
		one, in, off := row("one", p), child("g", "in", p), row("off", p)
		one.Scoped, in.Scoped, off.Scoped, off.Enabled = true, true, true, false
		s.apply([]string{"recorded one", "created g", "recorded g:in", "created g:c", "recorded off"},
			create(one), create(row("g", group)), create(in), create(child("g", "c", q)), create(off))
		s.is("one", loader.Scoped, "")
		s.is("g:in", loader.Scoped, "")
		s.is("off", loader.Disabled, "")
		s.is("g:c", loader.Mounted, kernel.Active)
		if e, _ := s.ld.Locate("one"); !e.Spec.Scoped {
			t.Error("Locate drops Scoped")
		}
		s.heard([]string{"g", "g:c"})
		copied := row("@one/one", p) // the copy of a tenant is an entry of its own
		copied.Revision = "1"
		s.apply([]string{"created @one/one"}, create(copied))
		s.is("@one/one", loader.Mounted, kernel.Active)
		copied.Revision = "2"
		s.apply([]string{"unchanged @one/one"}, update(copied))
		if e, _ := s.ld.Locate("@one/one"); e.Spec.Revision != "2" {
			t.Errorf("Locate has the revision %q after an update to 2", e.Spec.Revision)
		}
		one.Config = 1
		s.apply([]string{"unchanged one"}, update(one))
		one.Scoped = false
		s.apply([]string{"created one"}, update(one))
		s.is("one", loader.Mounted, kernel.Active)
		one.Scoped = true
		s.apply([]string{"unmounted one"}, update(one))
		s.is("one", loader.Scoped, "")
	})

	rec.Run(t, "the reason belongs to the mounted proxy alone", func(t *testing.T) {
		const remote, reason = "conformance/remote", "gate check 3: no common major"
		local := kernel.Define(kernel.Plugin{ID: p, Apply: func(*kernel.Context, any) error { return nil }})
		root, _ := mount(t, Setup{Role: role, Remote: remote, Reason: reason, Plugins: map[string]kernel.Plugin{p: local}})
		_, _, ld := deftest.Consume(t, root, loader.Key)
		r := row("one", remote)
		if err := ld.Create(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		if st, err := ld.Await(t.Context(), r.ID); err != nil || st != kernel.Failed {
			t.Fatalf("Await of the proxy: %s, %v", st, err)
		}
		if e, ok := ld.Locate(r.ID); !ok || e.State != kernel.Failed || e.RemoteReason != reason {
			t.Errorf("the failed proxy: %+v, want %q", e, reason)
		}
		r.Enabled = false
		if err := ld.Update(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		if e, ok := ld.Locate(r.ID); !ok || e.Mount != loader.Disabled || e.RemoteReason != "" {
			t.Errorf("the unmounted proxy kept a reason: %+v", e)
		}
		if err := ld.Update(t.Context(), row(r.ID, p)); err != nil {
			t.Fatal(err)
		}
		if st, err := ld.Await(t.Context(), r.ID); err != nil || st != kernel.Active {
			t.Fatalf("Await of the replacement: %s, %v", st, err)
		}
		if e, ok := ld.Locate(r.ID); !ok || e.Spec.Plugin != p || e.State != kernel.Active || e.RemoteReason != "" {
			t.Errorf("the new mount inherited the refusal: %+v", e)
		}
	})

	rec.Run(t, "a pending proxy shows its reason", func(t *testing.T) {
		const remote, reason = "conformance/remote-pending", "waiting for a provider"
		local := kernel.Define(kernel.Plugin{ID: p, Apply: func(*kernel.Context, any) error { return nil }})
		root, _ := mount(t, Setup{Role: role, Remote: remote, Reason: reason, Pending: true, Plugins: map[string]kernel.Plugin{p: local}})
		_, _, ld := deftest.Consume(t, root, loader.Key)
		r := row("one", remote)
		if err := ld.Create(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		if e, ok := ld.Locate(r.ID); !ok || e.State != kernel.Pending || e.RemoteReason != reason {
			t.Errorf("the pending proxy: %+v, want PENDING with %q", e, reason)
		}
	})

	rec.Run(t, "the origin scope reaches each row and its nested children", func(t *testing.T) {
		s := start(t, mount, nil)
		top, core, g := row("top", p), row("core", p), row("g", group)
		top.Origin, g.Origin = "acme/pack", "acme/pack"
		c := child("g", "c", p)
		s.apply([]string{"created top", "created core", "created g", "created g:c"}, create(top), create(core), create(g), create(c))
		for _, id := range []string{"top", "core", "g", "g:c"} {
			s.is(id, loader.Mounted, kernel.Active)
		}
		s.origins(map[string]origin{"top": {"acme/pack", true}, "core": {"", false}, "g": {"acme/pack", true}, "g:c": {"acme/pack", true}})
	})

	rec.Run(t, "a refused plan changes nothing", func(t *testing.T) {
		s := start(t, mount, nil)
		s.apply([]string{"created a", "created g"}, create(row("a", p)), create(row("g", group)))
		orphan, under, moved, changed := row("x", p), row("x", p), row("a", p), row("a", p)
		orphan.Parent, under.Parent, moved.Parent, changed.Config = "nope", "a", "g", "changed"
		for _, tc := range []struct {
			want error
			ops  []loader.Op
		}{
			{loader.ErrExists, []loader.Op{create(row("x", p)), create(row("a", p))}},
			{loader.ErrEmptyID, []loader.Op{create(row("x", p)), create(row("", p))}},
			{loader.ErrEmptyID, []loader.Op{update(row("", p))}},
			{loader.ErrParent, []loader.Op{create(orphan)}},
			{loader.ErrNotGroup, []loader.Op{create(under)}},
			{loader.ErrParent, []loader.Op{update(moved)}},
			{loader.ErrNotFound, []loader.Op{update(changed), update(row("x", p))}},
			{loader.ErrNotFound, []loader.Op{remove("x")}},
			{loader.ErrNotFound, []loader.Op{create(row("x", p)), restart("y")}},
			{nil, []loader.Op{create(row("x", p)), {Kind: "rename", Entry: row("a", p)}}}, // any error
		} {
			if _, err := s.ld.Apply(t.Context(), tc.ops); err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("Apply = %v, want %v", err, tc.want)
			}
			if _, ok := s.ld.Locate("x"); ok {
				t.Error("a refused plan created x")
			}
			if e, _ := s.ld.Locate("a"); e.Spec.Config != nil || e.Spec.Parent != "" {
				t.Errorf("a refused plan changed a: %+v", e.Spec)
			}
		}
		s.is("a", loader.Mounted, kernel.Active)
	})

	rec.Run(t, "updates", func(t *testing.T) {
		s := start(t, mount, map[string][]string{p: {"level"}})
		a, off, g := row("a", p), row("off", p), row("g", group)
		a.Config, off.Enabled = map[string]any{"level": "info", "port": int64(1)}, false
		s.apply([]string{"created a", "recorded off", "created g"}, create(a), create(off), create(g))
		s.is("a", loader.Mounted, kernel.Active)
		s.restarts(p, 0, []string{"unchanged a"}, update(a))
		a.Config = map[string]any{"level": "debug", "port": int64(1)}
		s.apply([]string{"committed a"}, update(a))
		s.is("a", loader.Mounted, kernel.Active)
		a.Config = map[string]any{"level": "debug", "port": int64(2)}
		s.apply([]string{"restarted a"}, update(a))
		s.is("a", loader.Mounted, kernel.Active)
		a.Plugin = q // a new plugin is a new fiber
		s.apply([]string{"restarted a"}, update(a))
		s.is("a", loader.Mounted, kernel.Active)
		s.restarts(q, 1, []string{"restarted a"}, restart("a"))
		s.is("a", loader.Mounted, kernel.Active)
		off.Config, g.Config = "changed", "changed"
		s.apply([]string{"unchanged off", "unchanged g", "unchanged off"}, update(off), update(g), restart("off"))
		off.Enabled = true
		s.apply([]string{"created off", "unchanged off"}, update(off), restart("off"))
		s.is("off", loader.Mounted, kernel.Active)
		a.Enabled = false
		s.apply([]string{"unmounted a"}, update(a))
		s.is("a", loader.Disabled, "")
		s.heard([]string{"a", "a", "g", "off"})
		s.h.mu.Lock()
		defer s.h.mu.Unlock()
		want := []loader.VolatileUpdateArgs{{ID: "a", Config: map[string]any{"level": "debug", "port": int64(1)}, Paths: [][]string{{"level"}}}}
		if !reflect.DeepEqual(s.h.volatile, want) {
			t.Errorf("volatile-update heard %+v, want %+v", s.h.volatile, want)
		}
	})

	// A volatile value that is or becomes a reference restarts the entry, as the tree
	// holds it unresolved; a literal changed beside an unchanged reference is committed
	// in place, and loader/volatile-update leaves the reference out (ADR-059 decision 17).
	rec.Run(t, "volatile changes and references", func(t *testing.T) {
		s := start(t, mount, map[string][]string{p: {"level"}})
		ref := launch.Ref{Scheme: "env", Name: "AIOPS_REF_PORT"}
		a := row("a", p)
		a.Config = map[string]any{"level": "info", "port": ref}
		s.apply([]string{"created a"}, create(a))
		s.is("a", loader.Mounted, kernel.Active)
		a.Config = map[string]any{"level": "debug", "port": ref}
		s.apply([]string{"committed a"}, update(a))
		a.Config = map[string]any{"level": ref, "port": ref}
		s.apply([]string{"restarted a"}, update(a))
		s.is("a", loader.Mounted, kernel.Active)
		a.Config = map[string]any{"level": "warn", "port": ref}
		s.apply([]string{"restarted a"}, update(a))
		s.is("a", loader.Mounted, kernel.Active)
		s.h.mu.Lock()
		defer s.h.mu.Unlock()
		want := []loader.VolatileUpdateArgs{{ID: "a", Config: map[string]any{"level": "debug", "port": nil}, Paths: [][]string{{"level"}}}}
		if !reflect.DeepEqual(s.h.volatile, want) {
			t.Errorf("volatile-update heard %+v, want %+v", s.h.volatile, want)
		}
	})

	// An entry that runs no activation: a FAILED fiber has none to take values in place,
	// so a volatile-only change restarts it and announces nothing; an entry under a
	// group that never activated has no fiber and nothing to mount it from, so a change
	// of its config changes nothing until the group mounts it.
	rec.Run(t, "updates of inactive entries", func(t *testing.T) {
		s := start(t, mount, map[string][]string{p: {"level"}})
		failed := row("nil", p)
		failed.Config = map[string]any{"level": "info"}
		s.apply([]string{"created nil", "created veto", "created veto:c"},
			create(failed), create(row("veto", group)), create(child("veto", "c", p)))
		s.is("nil", loader.Mounted, kernel.Failed)
		s.is("veto:c", loader.Mounted, kernel.Pending)
		c := child("veto", "c", p)
		failed.Config, c.Config = map[string]any{"level": "debug"}, "changed"
		s.restarts("nil", 1, []string{"restarted nil", "unchanged veto:c"}, update(failed), update(c))
		// The kernel keeps a fiber FAILED until something updates it. An update that
		// changes nothing leaves it as it is; a restart restarts it, as a retry does, and
		// leaves an entry with no fiber to restart as it is.
		s.is("nil", loader.Mounted, kernel.Failed)
		s.restarts("nil", 0, []string{"unchanged nil", "unchanged veto:c"}, update(failed), update(c))
		s.restarts("nil", 1, []string{"restarted nil", "unchanged veto:c"}, restart("nil"), restart("veto:c"))
		// So does a restart after such an update in the same plan, as a rollback sends.
		s.restarts("nil", 1, []string{"unchanged nil", "restarted nil"}, update(failed), restart("nil"))
		s.is("nil", loader.Mounted, kernel.Failed)
		s.h.mu.Lock()
		defer s.h.mu.Unlock()
		if len(s.h.volatile) != 0 {
			t.Errorf("volatile-update heard %+v for entries with no activation", s.h.volatile)
		}
	})

	// The operations apply in order against the tree as the earlier ones leave it. A
	// later operation that retires an entry takes back what an earlier one did to its
	// activation: none is left to tell on loader/volatile-update.
	rec.Run(t, "an update then the remove of the entry", func(t *testing.T) {
		s := start(t, mount, map[string][]string{p: {"level"}})
		a := row("a", p)
		for _, tc := range []struct {
			to   map[string]any
			want string
		}{{map[string]any{"level": "debug"}, "committed a"}, {map[string]any{"level": "info", "port": int64(2)}, "restarted a"}} {
			a.Config = map[string]any{"level": "info"}
			s.apply([]string{"created a"}, create(a))
			s.is("a", loader.Mounted, kernel.Active)
			a.Config = tc.to
			s.apply([]string{tc.want, "removed a"}, update(a), remove("a"))
			if _, ok := s.ld.Locate("a"); ok {
				t.Fatalf("a survived its remove after %s", tc.want)
			}
		}
		s.h.mu.Lock()
		defer s.h.mu.Unlock()
		if len(s.h.volatile) != 0 {
			t.Errorf("volatile-update heard %+v for a removed entry", s.h.volatile)
		}
	})

	// A child under a group that the plan replaces is mounted by the group's next
	// activation with the spec the plan gives it: a change of its config restarts it,
	// whatever the order of the operations. When the child's comes first, the
	// replacement of the group makes its commit in place a restart and takes back the
	// announce.
	rec.Run(t, "a child of a group the plan replaces", func(t *testing.T) {
		s := start(t, mount, map[string][]string{p: {"level"}})
		g, c := row("g", group), child("g", "c", p)
		c.Config = map[string]any{"level": "info"}
		s.apply([]string{"created g", "created g:c"}, create(g), create(c))
		s.is("g:c", loader.Mounted, kernel.Active)
		g.Plugin, c.Config = loader.IncludePlugin, map[string]any{"level": "debug"}
		s.apply([]string{"restarted g", "restarted g:c"}, update(g), update(c))
		s.is("g:c", loader.Mounted, kernel.Active)
		g.Plugin, c.Config = group, map[string]any{"level": "warn"}
		s.apply([]string{"restarted g:c", "restarted g"}, update(c), update(g))
		s.is("g:c", loader.Mounted, kernel.Active)
		g.Plugin = loader.IncludePlugin // an unchanged child is mounted again as it was
		s.apply([]string{"restarted g", "unchanged g:c"}, update(g), update(c))
		s.is("g:c", loader.Mounted, kernel.Active)
		if e, _ := s.ld.Locate("g:c"); !reflect.DeepEqual(e.Spec.Config, c.Config) {
			t.Errorf("g:c holds %v, want %v", e.Spec.Config, c.Config)
		}
		s.h.mu.Lock()
		defer s.h.mu.Unlock()
		if len(s.h.volatile) != 0 {
			t.Errorf("volatile-update heard %+v for a child its group's replacement disposes", s.h.volatile)
		}
	})

	// No use after release (07-c4-plugin-sdk.md:518): every method of the value kept
	// from before the provider's release that has an error result returns
	// kernel.ErrInactive. Locate has none.
	rec.Run(t, "a call after release fails with ErrInactive", func(t *testing.T) {
		s := start(t, mount, nil)
		s.apply([]string{"created a"}, create(row("a", p)))
		deftest.Dispose(t, s.root, s.provider)
		ctx := t.Context()
		_, errApply := s.ld.Apply(ctx, []loader.Op{create(row("b", p))})
		_, errAwait := s.ld.Await(ctx, "a")
		for name, err := range map[string]error{"Apply": errApply, "Create": s.ld.Create(ctx, row("b", p)),
			"Update": s.ld.Update(ctx, row("a", p)), "Remove": s.ld.Remove(ctx, "a"), "Await": errAwait} {
			if !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("%s after release = %v, want ErrInactive", name, err)
			}
		}
	})

	rec.Run(t, "no side door", func(t *testing.T) {
		if doors := deftest.SideDoors[loader.Loader](start(t, mount, nil).ld); len(doors) > 0 {
			t.Errorf("the provided value has methods outside loader.Loader: %v", doors)
		}
	})

	rec.Run(t, "remove takes the entries beneath", func(t *testing.T) {
		s := start(t, mount, nil)
		s.apply([]string{"created g", "created g:c", "created a"}, create(row("g", group)), create(child("g", "c", p)), create(row("a", p)))
		s.is("g:c", loader.Mounted, kernel.Active)
		s.apply([]string{"removed g"}, remove("g"))
		for _, id := range []string{"g", "g:c"} {
			if _, ok := s.ld.Locate(id); ok {
				t.Errorf("%s survived the remove of g", id)
			}
		}
		s.is("a", loader.Mounted, kernel.Active)
		s.apply([]string{"created g", "created g:c"}, create(row("g", group)), create(child("g", "c", p)))
		s.is("g:c", loader.Mounted, kernel.Active)
	})

	// The built-in step is innermost (ADR-034 G8): a listener that does not call next,
	// or returns no context, vetoes the entry, which is FAILED; the entries under a
	// vetoed group wait, PENDING. entry-init carries the context the entry was mounted
	// from: the one the chain returned, or a child of it that says which row it is.
	rec.Run(t, "patch-context and entry-init", func(t *testing.T) {
		s := start(t, mount, nil)
		s.apply([]string{"created ok", "created veto", "created veto:c", "created nil"},
			create(row("ok", p)), create(row("veto", group)), create(child("veto", "c", p)), create(row("nil", p)))
		s.is("ok", loader.Mounted, kernel.Active)
		s.is("veto", loader.Mounted, kernel.Failed)
		s.is("veto:c", loader.Mounted, kernel.Pending)
		s.is("nil", loader.Mounted, kernel.Failed)
		s.heard([]string{"nil", "ok", "veto"})
		s.h.mu.Lock()
		defer s.h.mu.Unlock()
		for _, in := range s.h.inits {
			var want []string
			if in.Entry.ID == "ok" {
				want = []string{"ok"}
			}
			if in.Context == nil || !slices.Equal(kernel.Intercepts[string](in.Context, returned), want) {
				t.Errorf("entry-init of %s has a context that is not of the one the chain returned", in.Entry.ID)
			}
		}
	})
}

type suite struct {
	t        *testing.T
	ld       loader.Loader
	h        *heard
	root     *kernel.Root
	provider *kernel.Fiber
}

func start(t *testing.T, mount Mount, volatile map[string][]string) *suite {
	t.Helper()
	plugins := map[string]kernel.Plugin{}
	for _, id := range []string{p, q} {
		plugins[id] = kernel.Define(kernel.Plugin{ID: id, Apply: func(*kernel.Context, any) error { return nil }})
	}
	root, provider := mount(t, Setup{Role: role, Plugins: plugins, Volatile: volatile})
	_, _, ld := deftest.Consume(t, root, loader.Key)
	return &suite{t: t, ld: ld, h: listen(t, root), root: root, provider: provider}
}

// apply applies ops and wants the outcomes, as "<outcome> <id>".
func (s *suite) apply(want []string, ops ...loader.Op) {
	s.t.Helper()
	res, err := s.ld.Apply(s.t.Context(), ops)
	var got []string
	for _, r := range res {
		got = append(got, string(r.Outcome)+" "+r.ID)
	}
	if err != nil || !slices.Equal(got, want) {
		s.t.Fatalf("Apply = %q, %v; want %q", got, err, want)
	}
}

// restarts is apply that also wants the fiber of plugin restarted n times, by its
// restart counter (kernel.FiberSnapshot.Revision): a loader that reports a restart
// restarts the fiber, and one that reports none restarts nothing. A vetoed entry's
// fiber is named for the entry. A loader that runs no fiber of plugin in the root, as
// the fake runs none, has no counter to show.
func (s *suite) restarts(plugin string, n uint64, want []string, ops ...loader.Op) {
	s.t.Helper()
	before, ok := s.revision(plugin)
	s.apply(want, ops...)
	if after, _ := s.revision(plugin); ok && after != before+n {
		s.t.Errorf("%q: the fiber of %s restarted %d times, want %d", want, plugin, after-before, n)
	}
}

// revision is the restart counter of the fiber of plugin that is not DISPOSED, and
// whether the root holds one.
func (s *suite) revision(plugin string) (uint64, bool) {
	s.t.Helper()
	in, err := s.root.Inspect(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	for _, f := range in.Fibers {
		if f.Plugin == plugin && f.State != kernel.Disposed {
			return f.Revision, true
		}
	}
	return 0, false
}

// is awaits the entry and wants its mount and state; an entry that is not mounted
// has no state and Await refuses it.
func (s *suite) is(id string, m loader.Mount, st kernel.State) {
	s.t.Helper()
	got, err := s.ld.Await(s.t.Context(), id)
	if m == loader.Mounted && (err != nil || got != st) || m != loader.Mounted && !errors.Is(err, loader.ErrNotMounted) {
		s.t.Errorf("Await(%s) = %q, %v; want %q (%s)", id, got, err, st, m)
	}
	if e, ok := s.ld.Locate(id); !ok || e.Spec.ID != id || e.Mount != m || e.State != st {
		s.t.Errorf("Locate(%s) = %+v, %v; want %s and %q", id, e, ok, m, st)
	}
}

// heard wants the ids that entry-init was dispatched for, in any order: a group
// mounts its children while the plan that created them is being committed.
func (s *suite) heard(want []string) {
	s.t.Helper()
	s.h.mu.Lock()
	var got []string
	for _, in := range s.h.inits {
		got = append(got, in.Entry.ID)
	}
	s.h.mu.Unlock()
	if slices.Sort(got); !slices.Equal(got, want) {
		s.t.Errorf("entry-init heard %q, want %q", got, want)
	}
}

// origins wants each entry's origin scope value and presence.
func (s *suite) origins(want map[string]origin) {
	s.t.Helper()
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	for id, w := range want {
		if got := s.h.origins[id]; got != w {
			s.t.Errorf("%s sees origin %q, %v; want %q, %v", id, got.value, got.ok, w.value, w.ok)
		}
	}
}

// returned marks the context that the listener returned for an entry, with its id.
var returned = kernel.NewKey[int]("conformance/returned", 0, kernel.InterceptConfig[string]())

type origin struct {
	value string
	ok    bool
}

// heard records the three hooks. Its listener vetoes the entry "veto" by not calling
// next and the entry "nil" by returning no context, and returns what next returned,
// marked, for any other.
type heard struct {
	mu       sync.Mutex
	inits    []loader.EntryInitArgs
	volatile []loader.VolatileUpdateArgs
	origins  map[string]origin
}

func listen(t *testing.T, root *kernel.Root) *heard {
	t.Helper()
	h := &heard{origins: map[string]origin{}}
	l := kernel.Define(kernel.Plugin{ID: "conformance/listener",
		Hooks: []kernel.HookUse{loader.PatchContext.Use(kernel.DefaultStage), loader.EntryInit.Use(kernel.DefaultStage), loader.VolatileUpdate.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			loader.PatchContext.On(c, kernel.DefaultStage, func(_ context.Context, a loader.PatchContextArgs, next kernel.Next[*kernel.Context]) (*kernel.Context, error) {
				if a.Entry.ID == "veto" {
					return a.Context, nil
				}
				built, err := next()
				if a.Entry.ID == "nil" || built == nil {
					return nil, err
				}
				return built.Intercept(returned, a.Entry.ID), err
			})
			loader.EntryInit.On(c, kernel.DefaultStage, func(_ context.Context, a loader.EntryInitArgs) (any, error) {
				v, ok := loader.OriginScope.From(a.Context)
				h.mu.Lock()
				defer h.mu.Unlock()
				h.inits = append(h.inits, a)
				h.origins[a.Entry.ID] = origin{v, ok}
				return nil, nil
			})
			loader.VolatileUpdate.On(c, kernel.DefaultStage, func(_ context.Context, a loader.VolatileUpdateArgs) (any, error) {
				h.mu.Lock()
				defer h.mu.Unlock()
				h.volatile = append(h.volatile, a)
				return nil, nil
			})
			return nil
		}})
	if err := root.Plugin(l, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return h
}

func row(id, plugin string) loader.EntrySpec {
	return loader.EntrySpec{ID: id, Plugin: plugin, Enabled: true, Roles: []string{role}}
}

func child(parent, id, plugin string) loader.EntrySpec {
	e := row(parent+":"+id, plugin)
	e.Parent = parent
	return e
}

func create(e loader.EntrySpec) loader.Op { return loader.Op{Kind: loader.OpCreate, Entry: e} }
func update(e loader.EntrySpec) loader.Op { return loader.Op{Kind: loader.OpUpdate, Entry: e} }

func restart(id string) loader.Op {
	return loader.Op{Kind: loader.OpRestart, Entry: loader.EntrySpec{ID: id}}
}
func remove(id string) loader.Op {
	return loader.Op{Kind: loader.OpRemove, Entry: loader.EntrySpec{ID: id}}
}
