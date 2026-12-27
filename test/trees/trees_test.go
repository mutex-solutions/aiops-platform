// SPDX-License-Identifier: Apache-2.0

package trees

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tenanttrees "github.com/mutex-solutions/aiops-platform/plugins/tenant-trees"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	sidecarsfake "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// TestTwoTreesSeeTheirOwnRows: one row runs in two trees, on the bound views alone. Each copy
// writes and reads as its own tenant in the scope of its plugin, whatever handle a context
// carries, and each view is one of the row that asks and not of tenant-trees.
func TestTwoTreesSeeTheirOwnRows(t *testing.T) {
	var said notes
	type views struct {
		kv      kv.KV
		blob    blob.Blob
		secrets secrets.Secrets
		audit   audit.Audit
		db      sql.DB
		tenant  tenants.BoundTenant
	}
	got := map[string]views{}
	each1 := toy("test/each", []kernel.Dep{kernel.Need(kv.Bound), kernel.Need(blob.Bound), kernel.Need(secrets.Bound), kernel.Need(audit.Bound), kernel.Need(sql.Bound), kernel.Need(tenants.Bound)},
		func(c *kernel.Context, _ any) error {
			id, _ := composition.RowOf(c)
			said.mu.Lock()
			defer said.mu.Unlock()
			got[id] = views{kv.Bound.Of(c), blob.Bound.Of(c), secrets.Bound.Of(c), audit.Bound.Of(c), sql.Bound.Of(c), tenants.Bound.Of(c)}
			return nil
		})
	s := newSite(t, []kernel.Plugin{each1}, each("each", "test/each"))
	v := s.trees("default", "acme", "globex")
	if err := v.Ensure(s.as("nobody")); !errors.Is(err, def.ErrNoTree) {
		t.Errorf("Ensure of a tenant that is not there = %v", err)
	}
	for _, tenant := range []string{"acme", "globex"} {
		s.is("@"+tenant+"/each", kernel.Active)
	}
	said.mu.Lock()
	defer said.mu.Unlock()
	for tenant, other := range map[string]string{"acme": "globex", "globex": "acme"} {
		w, ctx := got["@"+tenant+"/each"], s.as(other) // a handle that the caller carries is not used
		if err := errors.Join(w.kv.Set(ctx, "k", []byte(tenant), 0), w.blob.Put(ctx, "k", []byte(tenant)), w.secrets.Put(ctx, "k", []byte(tenant)),
			w.audit.Append(ctx, audit.Record{Action: "of." + tenant, Object: "k"})); err != nil {
			t.Fatalf("the views of %s: %v", tenant, err)
		}
	}
	for _, tenant := range []string{"acme", "globex"} {
		w, ctx := got["@"+tenant+"/each"], t.Context()
		k, _, kerr := w.kv.Get(ctx, "k")
		b, _, berr := w.blob.Get(ctx, "k")
		x, xerr := w.secrets.Get(ctx, "k")
		if err := errors.Join(kerr, berr, xerr); err != nil || string(k) != tenant || string(b) != tenant || string(x) != tenant {
			t.Errorf("the copy of %s reads %q, %q and %q, %v; want its own", tenant, k, b, x, err)
		}
		page, err := w.audit.Export(ctx, 0, audit.MaxPage)
		if err != nil || page.Tenant != tenant || len(page.Events) != 1 || page.Events[0].Row != "@"+tenant+"/each" {
			t.Errorf("the chain of %s = %+v, %v; want the one record of the row", tenant, page, err)
		}
		if err := w.db.InTx(ctx, nil); err == nil || err.Error() != fmt.Sprintf("a transaction of %q", tenant) {
			t.Errorf("a transaction of the copy of %s: %v", tenant, err)
		}
		r, err := w.tenant.Record(ctx)
		h, _ := tenants.FromContext(w.tenant.Ctx())
		if err != nil || r.ID != tenant || h.Tenant() != tenant {
			t.Errorf("tenants.Bound in the tree of %s = %+v, %v, and a context of %q", tenant, r, err, h.Tenant())
		}
	}
}

// TestARowNeedingABoundKeyOutsideATreeStaysPending: a bound key has a provider in the trees and
// nowhere else, whoever is asked.
func TestARowNeedingABoundKeyOutsideATreeStaysPending(t *testing.T) {
	var said notes
	p := toy("test/bound", []kernel.Dep{kernel.Need(kv.Bound)}, func(c *kernel.Context, _ any) error { said.add(c, "ran"); return nil })
	s := newSite(t, []kernel.Plugin{p}, row("outside", "test/bound"), each("inside", "test/bound"))
	s.trees("acme")
	s.is("@acme/inside", kernel.Active)
	if st, err := s.loader.Await(t.Context(), "outside"); st != kernel.Pending || err != nil || len(said.of("outside")) != 0 {
		t.Errorf("the row of the process is %s, %v, and ran %d times; want PENDING", st, err, len(said.of("outside")))
	}
}

// TestAHookForAIsNotSeenInB: a dispatch for one tenant reaches the copy in its tree, and that of
// a row under an artifact with it, and nothing in another tree but through the audience of the
// artifacts, whose listeners a gate holds to their tenant.
func TestAHookForAIsNotSeenInB(t *testing.T) {
	owner := kernel.NewKey[int]("test.gate", 0)
	hook := kernel.NewEvent[int]("test/gate", kernel.OwnedBy(owner))
	var said notes
	listener := kernel.Define(kernel.Plugin{ID: "test/listener", Hooks: []kernel.HookUse{hook.Use(kernel.DefaultStage)}, Apply: func(c *kernel.Context, _ any) error {
		hook.On(c, kernel.DefaultStage, func(context.Context, int) (any, error) { said.add(c, "heard"); return nil, nil })
		return nil
	}})
	s := newSite(t, []kernel.Plugin{listener}, each("own", "test/listener"), row("shared", "test/listener"))
	s.trees("acme", "globex")
	s.is("@acme/own", kernel.Active)
	s.is("@globex/own", kernel.Active)
	var d kernel.EventDispatcher[int]
	var dir tenants.Tenants
	s.mount("gate", kernel.Define(kernel.Plugin{ID: "test/gate-owner", Inject: []kernel.Dep{kernel.Need(tenants.Key)}, Provides: []kernel.AnyKey{owner}, Apply: func(c *kernel.Context, _ any) error {
		d, dir = hook.Bind(c), tenants.Key.Of(c)
		return owner.Provide(c, 0)
	}}), nil)
	to, err := dir.Audience(s.as("acme"))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range to {
		if err := d.Emit(t.Context(), a, 0); err != nil {
			t.Fatal(err)
		}
	}
	if a, b, p := said.of("@acme/own"), said.of("@globex/own"), said.of("shared"); len(a) != 1 || len(b) != 0 || len(p) != 1 {
		t.Errorf("a dispatch for acme was heard %d times in its tree, %d in that of globex and %d in the process", len(a), len(b), len(p))
	}
}

// TestDirectoryRestartRemountsTrees: the trees go with the directory, whose context they hang
// on, and come back with it, with the entries that they had.
func TestDirectoryRestartRemountsTrees(t *testing.T) {
	var said notes
	p := toy("test/each", []kernel.Dep{kernel.Need(kv.Bound)}, func(c *kernel.Context, _ any) error { said.add(c, "ran"); return nil })
	s := newSite(t, []kernel.Plugin{p}, each("each", "test/each"))
	s.trees("acme", "globex")
	s.is("@acme/each", kernel.Active)
	s.is("@globex/each", kernel.Active) // a copy that has not run yet runs once less than the count below
	entries := s.entries()
	for n := 2; n <= 3; n++ {
		if _, err := s.root.Batch(t.Context(), kernel.UpdateOp(s.fibers["directory"])); err != nil {
			t.Fatal(err)
		}
		s.until("the copies run again", func() bool { return len(said.of("@acme/each")) == n && len(said.of("@globex/each")) == n })
		s.is("@acme/each", kernel.Active)
		s.is("@globex/each", kernel.Active)
		if got := s.live("test/each"); got != 3 {
			t.Errorf("%d fibers of the row after a restart, want one for each tenant", got)
		}
		if got := s.entries(); !slices.Equal(got, entries) {
			t.Errorf("the entries are %q, were %q", got, entries)
		}
	}
}

// TestTreesRestartLeavesNoFiber: a restart of the row mounts nothing beside what is left of the
// trees before, and its end leaves no fiber of a tree.
func TestTreesRestartLeavesNoFiber(t *testing.T) {
	var here, most atomic.Int32
	p := toy("test/each", []kernel.Dep{kernel.Need(kv.Bound)}, func(c *kernel.Context, _ any) error {
		if n := here.Add(1); n > most.Load() {
			most.Store(n)
		}
		c.Defer("count", func(context.Context) error { here.Add(-1); return nil })
		return nil
	})
	s := newSite(t, []kernel.Plugin{p}, each("each", "test/each"))
	s.trees("default", "acme", "globex")
	s.is("@acme/each", kernel.Active)
	own := s.live(tenanttrees.ID)
	for range 3 {
		if _, err := s.root.Batch(t.Context(), kernel.UpdateOp(s.fibers["trees"])); err != nil {
			t.Fatal(err)
		}
		v := s.view()
		for _, tenant := range []string{"default", "acme", "globex"} {
			s.stands(v, tenant)
			s.is("@"+tenant+"/each", kernel.Active)
		}
		if n, m := s.live("test/each"), s.live(tenanttrees.ID); n != 3 || m != own {
			t.Errorf("after a restart there are %d copies and %d fibers of the row, want 3 and %d", n, m, own)
		}
	}
	if most.Load() > 3 {
		t.Errorf("%d copies ran at once, of a row in 3 trees", most.Load())
	}
	if err := s.fibers["trees"].Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.until("the trees are gone", func() bool {
		return s.live("test/each") == 0 && s.live(tenanttrees.ID) == 0 && s.live(loader.GroupPlugin) == 0 && here.Load() == 0
	})
}

// TestDisablingTheGroupRemovesTheCopies: the copies of a child are there while its declaring
// group is, and wait for what the group injects, since the group is mounted in no tree (00-decisions.md
// section 5.1).
func TestDisablingTheGroupRemovesTheCopies(t *testing.T) {
	var said notes
	p := toy("test/each", []kernel.Dep{kernel.Need(kv.Bound)}, func(c *kernel.Context, _ any) error { said.add(c, "ran"); return nil })
	group := row("pillar", loader.GroupPlugin)
	needs := with(group, func(r *launch.Row) { r.Inject = []string{late.Name()} })
	s := newSite(t, []kernel.Plugin{p}, needs, in("pillar", each("each", "test/each")))
	s.trees("acme", "globex")
	if st, _ := s.loader.Await(t.Context(), "@acme/pillar:each"); st != kernel.Pending || len(said.of("@acme/pillar:each")) != 0 {
		t.Errorf("the copy is %s before its group has what it injects, want PENDING", st)
	}
	s.mount("late", kernel.Define(kernel.Plugin{ID: "test/late", Provides: []kernel.AnyKey{late}, Apply: func(c *kernel.Context, _ any) error { return late.Provide(c, 0) }}), nil)
	s.is("@acme/pillar:each", kernel.Active)
	s.is("@globex/pillar:each", kernel.Active)
	off := with(needs, func(r *launch.Row) { r.Enabled = false })
	if r := s.submit(off, in("pillar", each("each", "test/each"))); r.Status != reload.Passed {
		t.Fatalf("the group disabled: %s, %v", r.Status, r.Err)
	}
	if got := s.entries(); len(got) != 0 {
		t.Errorf("once the group is disabled the trees hold %q", got)
	}
	s.until("no copy runs", func() bool { return s.live("test/each") == 0 })
	if r := s.submit(needs, in("pillar", each("each", "test/each"))); r.Status != reload.Passed || !judged(r.Report, "@acme/pillar:each", "pass") {
		t.Fatalf("the group enabled again: %s, %v, %+v", r.Status, r.Err, r.Report)
	}
	s.is("@acme/pillar:each", kernel.Active)
}

func judged(r composition.Report, id, outcome string) bool {
	return slices.ContainsFunc(r.Rows, func(r composition.RowReport) bool { return r.ID == id && r.Outcome == outcome })
}

// TestAFailedCopyFailsTheGeneration: a generation that changes a row of tenant scope is judged
// by its copies: one that fails in one tree rolls it back, and the way back has every copy that
// ran before run again, with the config before.
func TestAFailedCopyFailsTheGeneration(t *testing.T) {
	var said notes
	p := toy("test/each", []kernel.Dep{kernel.Need(kv.Bound)}, func(c *kernel.Context, cfg any) error {
		h, _ := tenants.Scope.From(c)
		said.add(c, fmt.Sprint(cfg))
		if cfg == "bad for "+h.Tenant() {
			return errors.New("this tenant has no such client")
		}
		return nil
	})
	cfg := func(v string) launch.Row {
		return with(each("each", "test/each"), func(r *launch.Row) { r.Config, r.Revision = v, v })
	}
	s := newSite(t, []kernel.Plugin{p}, cfg("one"))
	s.trees("acme", "globex")
	s.is("@acme/each", kernel.Active)
	s.is("@globex/each", kernel.Active)

	r := s.submit(cfg("bad for globex"))
	if r.Status != reload.RolledBack || !judged(r.Report, "@globex/each", "fail") || !judged(r.Report, "@acme/each", "pass") {
		t.Fatalf("a generation that fails in one tree: %s, %v, %+v", r.Status, r.Err, r.Report)
	}
	for _, id := range []string{"@acme/each", "@globex/each"} {
		s.is(id, kernel.Active)
		if got := said.of(id); got[len(got)-1] != "one" {
			t.Errorf("%s ran with %q; want the config of the generation before at last", id, got)
		}
		if e, _ := s.loader.Locate(id); e.Spec.Config != "one" || e.Spec.Revision != "one" {
			t.Errorf("%s has the config %v at the revision %q", id, e.Spec.Config, e.Spec.Revision)
		}
	}

	r = s.submit(cfg("two"))
	if r.Status != reload.Passed || !judged(r.Report, "@globex/each", "pass") {
		t.Fatalf("a good generation: %s, %v, %+v", r.Status, r.Err, r.Report)
	}
	for _, row := range s.comp.Mounted(composition.ScopeProcess) {
		if strings.HasSuffix(row.ID, "/each") && row.Revision != "two" {
			t.Errorf("%s is at the revision %q", row.ID, row.Revision)
		}
	}
	// A row that the generation adds is judged too, and the way back takes it out of the trees.
	r = s.submit(cfg("two"), with(each("new", "test/each"), func(r *launch.Row) { r.Config = "bad for acme" }))
	if r.Status != reload.RolledBack || !judged(r.Report, "@acme/new", "fail") {
		t.Fatalf("a generation that adds a row that fails: %s, %v, %+v", r.Status, r.Err, r.Report)
	}
	if got, want := s.entries(), []string{"@acme", "@acme/each", "@default", "@default/each", "@globex", "@globex/each"}; !slices.Equal(got, want) {
		t.Errorf("after the way back the trees hold %q, want %q", got, want)
	}
}

// A copy that had failed before a generation that does not touch it is a warning in both
// verdicts, as a row of the process is, and never the reason for a state that nobody knows.
func TestACopyThatWasNotActiveIsAWarning(t *testing.T) {
	p := toy("test/each", nil, func(c *kernel.Context, cfg any) error {
		if h, _ := tenants.Scope.From(c); h.Tenant() == "acme" {
			return errors.New("no client")
		}
		return nil
	})
	bad := toy("test/bad", nil, func(*kernel.Context, any) error { return errors.New("never") })
	s := newSite(t, []kernel.Plugin{p, bad}, each("each", "test/each"))
	s.trees("acme", "globex")
	s.is("@acme/each", kernel.Failed)
	s.is("@globex/each", kernel.Active) // else the way back finds no tree of it to judge
	r := s.submit(each("each", "test/each"), row("process", "test/bad"))
	if r.Status != reload.RolledBack || !judged(r.Report, "@acme/each", "warning") || !judged(r.Rollback.Report, "@acme/each", "warning") || !judged(r.Rollback.Report, "@globex/each", "pass") {
		t.Errorf("a generation that fails elsewhere: %s, %v,\n%+v\n%+v", r.Status, r.Err, r.Report, r.Rollback)
	}
}

// A generation that restarts the row itself is judged by the copies too: the activation that
// follows knows what ran before it.
func TestAGenerationThatRestartsTheTreesIsJudged(t *testing.T) {
	var broken atomic.Bool
	p := toy("test/each", []kernel.Dep{kernel.Need(kv.Bound)}, func(c *kernel.Context, _ any) error {
		if h, _ := tenants.Scope.From(c); broken.Load() && h.Tenant() == "acme" {
			return errors.New("no client")
		}
		return nil
	})
	restarts := toy("test/clock", nil, func(*kernel.Context, any) error { return nil })
	restarts.Provides = []kernel.AnyKey{late}
	restarts.Apply = func(c *kernel.Context, cfg any) error { broken.Store(cfg == "two"); return late.Provide(c, 0) }
	clock := func(v string) launch.Row {
		return with(row("clock", "test/clock"), func(r *launch.Row) { r.Config = v })
	}
	trees := with(row("tenant-trees", tenanttrees.ID), func(r *launch.Row) { r.Inject = []string{late.Name()} })
	s := newSite(t, []kernel.Plugin{p, restarts, tenanttrees.New()}, clock("one"), trees, each("each", "test/each"))
	s.is("@acme/each", kernel.Active)
	r := s.submit(clock("two"), trees, each("each", "test/each"))
	if r.Status != reload.RolledBack || !judged(r.Report, "@acme/each", "fail") || !judged(r.Rollback.Report, "@acme/each", "pass") {
		t.Fatalf("a generation that restarts the trees, whose copy then fails: %s, %v,\n%+v\n%+v", r.Status, r.Err, r.Report, r.Rollback)
	}
	s.is("@acme/each", kernel.Active)
}

// slow mounts a row that uses the trees and takes a second to leave them, so that tenant-trees,
// once it is taken away, stays UNLOADING for as long and its judge registered.
func (s *site) slow() {
	s.root.Plugin(toy("test/slow", []kernel.Dep{kernel.Need(def.Key)}, func(c *kernel.Context, _ any) error {
		c.Defer("slow", func(context.Context) error { time.Sleep(time.Second); return nil })
		return nil
	}), nil)
	s.until("the slow row runs or waits", func() bool { return s.live("test/slow") == 1 })
}

// A generation that brings the trees and fails is taken back while they are still leaving: they
// were not there before, so nothing is missing, and the process goes on.
func TestAGenerationThatBringsTheTreesAndFailsIsRolledBack(t *testing.T) {
	bad := toy("test/bad", nil, func(*kernel.Context, any) error { return errors.New("never") })
	good := toy("test/good", nil, func(*kernel.Context, any) error { return nil })
	s := newSite(t, []kernel.Plugin{bad, good, tenanttrees.New()}, row("good", "test/good"))
	s.slow()
	trees := row("tenant-trees", tenanttrees.ID)
	if r := s.submit(row("good", "test/good"), trees, row("bad", "test/bad")); r.Status != reload.RolledBack || errors.Is(r.Err, reload.ErrStateUnknown) {
		t.Fatalf("a generation that brings the trees and a row that fails: %s, %v,\n%+v\n%+v", r.Status, r.Err, r.Report, r.Rollback)
	}
}

// A rollback brings back the copy that the generation took away, though the directory cannot say any
// more whether the tenant has the row on: the tree had it before (ADR-065).
func TestARollbackBringsACopyBackWithoutTheWordOfTheDirectory(t *testing.T) {
	var said notes
	p := toy("test/each", nil, func(c *kernel.Context, _ any) error { said.add(c, "ran"); return nil })
	var s *site
	bad := toy("test/bad", nil, func(*kernel.Context, any) error { s.dir.Break(); return errors.New("never") })
	s = newSite(t, []kernel.Plugin{p, bad}, each("each", "test/each"))
	s.trees("acme")
	s.is("@acme/each", kernel.Active)
	r := s.submit(row("bad", "test/bad"))
	if r.Status != reload.RolledBack || !judged(r.Rollback.Report, "@acme/each", "pass") {
		t.Fatalf("a generation without the row, and with one that fails: %s, %v,\n%+v\n%+v", r.Status, r.Err, r.Report, r.Rollback)
	}
	s.is("@acme/each", kernel.Active)
	if got := said.of("@acme/each"); len(got) != 2 {
		t.Errorf("the copy ran %d times, want once before the generation and once after it", len(got))
	}
}

// A generation that takes the trees away is not judged by them.
func TestAGenerationThatTakesTheTreesAwayPasses(t *testing.T) {
	good := toy("test/good", nil, func(*kernel.Context, any) error { return nil })
	trees := row("tenant-trees", tenanttrees.ID)
	s := newSite(t, []kernel.Plugin{good, tenanttrees.New()}, row("good", "test/good"), trees)
	s.is("tenant-trees", kernel.Active)
	s.slow()
	if r := s.submit(row("good", "test/good")); r.Status != reload.Passed {
		t.Fatalf("a generation without the trees: %s, %v,\n%+v\n%+v", r.Status, r.Err, r.Report, r.Rollback)
	}
}

// A judge that panics fails its row with the verdict. The way back starts that row again, as it
// does any that ran before and failed in the generation, though it is slow to leave.
func TestARowWhoseJudgePanicsIsStartedAgain(t *testing.T) {
	var calls atomic.Int32
	judge := toy("test/judge", []kernel.Dep{kernel.Need(reload.Key)}, func(c *kernel.Context, _ any) error {
		c.Defer("slow", func(context.Context) error { time.Sleep(100 * time.Millisecond); return nil })
		return reload.Key.Of(c).Judge(c, "judge", func(context.Context, launch.Plan) ([]composition.RowReport, error) {
			if calls.Add(1) == 1 {
				panic("no tree")
			}
			return nil, nil
		})
	})
	s := newSite(t, []kernel.Plugin{judge}, row("judge", "test/judge"))
	s.is("judge", kernel.Active)
	r := s.submit(row("judge", "test/judge"))
	if r.Status != reload.RolledBack || !judged(r.Report, "judge", "fail") || !judged(r.Rollback.Report, "judge", "pass") || calls.Load() != 2 {
		t.Fatalf("%d calls of a judge that panics once: %s, %v,\n%+v\n%+v", calls.Load(), r.Status, r.Err, r.Report, r.Rollback)
	}
}

// The rows of an installed artifact keep the scope of the artifact in the trees, so that their
// secrets, prefixes and chain records are those of the artifact.
func TestTheCopyOfAnArtifactsRowHasItsOrigin(t *testing.T) {
	var said notes
	p := toy("test/each", nil, func(c *kernel.Context, _ any) error {
		origin, _ := loader.OriginScope.From(c)
		h, _ := tenants.Scope.From(c)
		said.add(c, h.Tenant()+" "+origin)
		return nil
	})
	pack := with(row("acme/pack", loader.GroupPlugin), func(r *launch.Row) { r.Origin = "acme/pack" })
	s := newSite(t, []kernel.Plugin{p}, pack, in("acme/pack", each("each", "test/each")), each("own", "test/each"))
	s.trees("globex")
	s.is("@globex/acme/pack:each", kernel.Active)
	s.is("@globex/own", kernel.Active)
	if got := said.of("@globex/acme/pack:each"); !slices.Equal(got, []string{"globex acme/pack"}) {
		t.Errorf("the copy of the row of the artifact has the scopes %q", got)
	}
	if got := said.of("@globex/own"); !slices.Equal(got, []string{"globex "}) {
		t.Errorf("the copy of a row of no artifact has the scopes %q", got)
	}
	for _, r := range s.comp.Mounted(composition.ScopeProcess) {
		if r.ID == "@globex/acme/pack:each" && r.Origin != "acme/pack" {
			t.Errorf("composition names the origin %q for the copy", r.Origin)
		}
	}
}

// A copy waits for the process key below each bound key that it takes, which its provider
// answers for by the row that asks: sql is not there for a plugin whose schema is behind. It
// runs as soon as that provider says so.
func TestACopyWaitsForTheProcessKeyOfItsRow(t *testing.T) {
	p := toy("test/stateful", []kernel.Dep{kernel.Need(sql.Bound)}, func(*kernel.Context, any) error { return nil })
	line := toy("test/driver", []kernel.Dep{kernel.NeedWith(sidecars.Bound, sidecars.Instances{"goalert"})}, func(c *kernel.Context, _ any) error {
		_, err := sidecars.Bound.Of(c).Endpoint("goalert")
		return err
	})
	s := newSite(t, []kernel.Plugin{p, line}, each("stateful", "test/stateful"), each("driver", "test/driver"))
	s.behind.Store(true)
	s.trees("acme")
	for _, id := range []string{"@acme/stateful", "@acme/driver"} {
		if st, err := s.loader.Await(t.Context(), id); st != kernel.Pending {
			t.Errorf("%s is %s, %v; want PENDING", id, st, err)
		}
	}
	s.behind.Store(false)
	if err := s.root.Notify(t.Context(), sql.Key); err != nil {
		t.Fatal(err)
	}
	s.is("@acme/stateful", kernel.Active)
	f, sp := sidecarsfake.New()
	f.Recheck = func() { _ = s.root.Notify(context.Background(), sidecars.Key) }
	s.mount("sidecars", sp, nil)
	if st, err := s.loader.Await(t.Context(), "@acme/driver"); st != kernel.Pending {
		t.Errorf("the driver is %s, %v, with a provider of sidecars that has no line for it; want PENDING", st, err)
	}
	f.Set("goalert", "goalert.test.invalid:80", "try1")
	f.Recheck()
	s.is("@acme/driver", kernel.Active)
}

// The secret references of a row resolve in each copy as the tenant of its tree, and no other
// reference changes.
func TestSecretReferencesAreOfTheTree(t *testing.T) {
	p := toy("test/each", nil, func(*kernel.Context, any) error { return nil })
	secret, env := launch.Ref{Scheme: "secret", Name: "token"}, launch.Ref{Scheme: "env", Name: "AIOPS_REF_X"}
	s := newSite(t, []kernel.Plugin{p}, with(each("each", "test/each"), func(r *launch.Row) {
		r.Config = map[string]any{"token": secret, "more": []any{map[string]any{"token": secret}, env, int64(1)}}
	}))
	s.trees("acme", "globex")
	for _, tenant := range []string{"acme", "globex"} {
		e, _ := s.loader.Locate("@" + tenant + "/each")
		cfg := e.Spec.Config.(map[string]any)
		more := cfg["more"].([]any)
		for _, ref := range []any{cfg["token"], more[0].(map[string]any)["token"]} {
			if r := ref.(launch.Ref); r.Tenant.Tenant() != tenant || r.Name != "token" {
				t.Errorf("a secret reference of the copy of %s is %+v", tenant, r)
			}
		}
		if more[1] != any(env) || more[2] != any(int64(1)) {
			t.Errorf("the rest of the config of the copy of %s is %v", tenant, more)
		}
	}
	if e, _ := s.loader.Locate("each"); e.Spec.Config.(map[string]any)["token"] != any(secret) {
		t.Errorf("the config of the row itself changed: %v", e.Spec.Config)
	}
}

// The saga that makes a tenant has its tree when it ends, and its undo takes the tree away.
func TestTheSagaMakesTheTree(t *testing.T) {
	p := toy("test/each", nil, func(*kernel.Context, any) error { return nil })
	s := newSite(t, []kernel.Plugin{p}, each("each", "test/each"))
	v := s.trees("acme")
	if err := s.saga.Make(s.as("initech")); !errors.Is(err, def.ErrNoTree) {
		t.Errorf("the saga of a tenant that the directory does not list ends with %v, want ErrNoTree", err)
	}
	s.dir.Put(tenants.Record{ID: "initech", Status: tenants.StatusActive}, tenants.Limits{})
	if err := errors.Join(s.saga.Make(s.as("initech")), v.Ensure(s.as("initech"))); err != nil {
		t.Fatalf("the saga of a new tenant: %v", err)
	}
	s.is("@initech/each", kernel.Active)
	s.dir.Put(tenants.Record{ID: "initech", Status: "suspended"}, tenants.Limits{})
	if err := s.saga.Drive(s.as("initech")); err != nil { // an undo, and then the step again
		t.Fatal(err)
	}
	if err := v.Ensure(s.as("initech")); !errors.Is(err, def.ErrNoTree) {
		t.Errorf("after the undo Ensure = %v", err)
	}
	s.until("the copy is gone", func() bool { _, ok := s.loader.Locate("@initech/each"); return !ok && s.live("test/each") == 3 })
	// Another process may make a tenant: who asks for its tree has it soon.
	s.dir.Put(tenants.Record{ID: "umbrella", Status: tenants.StatusActive}, tenants.Limits{})
	s.stands(v, "umbrella")
}

// The row ends with its entries left in the loader, without a fiber. The next start uses them
// again, and removes those of a tenant that left meanwhile.
func TestTheEntriesOfATenantThatLeftAreRemoved(t *testing.T) {
	p := toy("test/each", nil, func(*kernel.Context, any) error { return nil })
	s := newSite(t, []kernel.Plugin{p}, each("each", "test/each"))
	s.trees("default", "acme", "globex")
	s.is("@globex/each", kernel.Active)
	if err := s.fibers["trees"].Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.until("the trees are gone", func() bool { return s.live("test/each") == 0 })
	s.dir.Put(tenants.Record{ID: "globex", Status: "suspended"}, tenants.Limits{})
	s.trees("default", "acme")
	s.is("@acme/each", kernel.Active)
	if got, want := s.entries(), []string{"@acme", "@acme/each", "@default", "@default/each"}; !slices.Equal(got, want) {
		t.Errorf("the trees hold %q, want %q", got, want)
	}
}
