// SPDX-License-Identifier: Apache-2.0

// Package trees runs tenant-trees on the real loader and the real reload, with the fakes of the
// other definitions: a plugin imports neither (07-c4-plugin-sdk.md section 1.1), and the suites in
// its own package run on a loader of the test.
package trees

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	loaderrow "github.com/mutex-solutions/aiops-platform/loader"
	reloadrow "github.com/mutex-solutions/aiops-platform/plugins/reload"
	tenanttrees "github.com/mutex-solutions/aiops-platform/plugins/tenant-trees"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	blobfake "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	lifecyclefake "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// site is a process with the real loader and the real reload, the fakes of what tenant-trees
// injects beside them, and the row. The tenants are default, acme and globex.
type site struct {
	*testing.T
	root     *kernel.Root
	launcher *launchfake.Launcher
	dir      *tenantsfake.Fake
	saga     *lifecyclefake.Fake
	fibers   map[string]*kernel.Fiber // of the plugins that a test takes away
	plugins  map[string]kernel.Plugin

	loader loader.Loader
	comp   composition.Reader
	reload reload.Reload
	next   launch.Composition
	behind atomic.Bool // sql is not there for the copy @acme/stateful
}

// database stands for the provider of sql. Its views say who asks and for which tenant.
type database struct {
	caller *kernel.Context
}

func (d database) InTx(ctx context.Context, _ func(sql.Tx) error) error {
	h, _ := tenants.FromContext(ctx)
	return fmt.Errorf("a transaction of %q", h.Tenant())
}

func (d database) SchemaVersion(context.Context) (int, error) { return 1, nil }

func newSite(t *testing.T, plugins []kernel.Plugin, rows ...launch.Row) *site {
	t.Helper()
	root := kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(t.Output(), nil) }))
	s := &site{T: t, root: root, fibers: map[string]*kernel.Fiber{}, plugins: map[string]kernel.Plugin{}}
	var lp, dp, sp kernel.Plugin
	s.launcher, lp = launchfake.New()
	s.dir, dp = tenantsfake.NewWithComposition()
	s.saga, sp = lifecyclefake.New()
	s.launcher.RoleName, s.launcher.Keys = "worker", map[string]kernel.AnyKey{}
	for _, k := range []kernel.AnyKey{sql.Key, sql.Bound, kv.Key, kv.Bound, blob.Key, blob.Bound, secrets.Key, secrets.Bound, audit.Key, audit.Bound,
		sidecars.Key, sidecars.Bound, tenants.Key, tenants.Bound, late} {
		s.launcher.Keys[k.Name()] = k
	}
	s.launcher.ComposeFn = func(context.Context) (launch.Composition, error) { return s.next, nil }
	s.launcher.PlanFn = func(_ context.Context, from, to launch.Composition) (launch.Plan, error) { return diff(from, to), nil }
	for _, p := range plugins {
		s.plugins[p.ID] = p
		e := launch.CatalogEntry{ID: p.ID}
		for _, d := range p.Inject {
			if !d.Optional() {
				e.Needs = append(e.Needs, d.Key().Name())
			}
		}
		s.launcher.Modules = append(s.launcher.Modules, e)
	}
	s.launcher.Current = composed(1, rows...)
	db := kernel.Define(kernel.Plugin{ID: "test/sql", Provides: []kernel.AnyKey{sql.Key}, Apply: func(c *kernel.Context, _ any) error {
		return sql.Key.ProvideFor(c, func(caller *kernel.Context) sql.DB { return database{caller} },
			kernel.Available(func(caller *kernel.Context) bool {
				id, _ := composition.RowOf(caller)
				return !s.behind.Load() || id != "@acme/stateful"
			}))
	}})
	_, kvp := kvfake.New()
	_, blobp := blobfake.New()
	_, secretsp := secretsfake.New()
	_, auditp := auditfake.New()
	s.mount("launch", lp, nil)
	var specs []loader.EntrySpec
	for _, r := range rows {
		specs = append(specs, spec(r))
	}
	s.mount("loader", loaderrow.New(), loaderrow.Config{Rows: specs, Batch: s.root.Batch, Plugins: s.plugins})
	s.mount("directory", dp, nil)
	for name, p := range map[string]kernel.Plugin{"sql": db, "kv": kvp, "blob": blobp, "secrets": secretsp, "audit": auditp, "saga": sp} {
		s.mount(name, p, nil)
	}
	s.mount("reload", reloadrow.New(), map[string]any{"queue": int64(4), "history": int64(8)})
	s.mount("reader", kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(loader.Key), kernel.Need(composition.Key), kernel.Need(reload.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			s.loader, s.comp, s.reload = loader.Key.Of(c), composition.Key.Of(c), reload.Key.Of(c)
			return nil
		}}), nil)
	return s
}

// late is a key that nothing provides until a test mounts it.
var late = kernel.NewKey[int]("test.late", 0)

func (s *site) mount(name string, p kernel.Plugin, cfg any) *kernel.Fiber {
	s.Helper()
	f := s.root.Plugin(p, cfg)
	err := f.Await(s.Context())
	if st, _ := f.State(s.Context()); st != kernel.Active {
		s.Fatalf("%s is %s: %v", name, st, err)
	}
	s.fibers[name] = f
	return f
}

// trees mounts the row, and waits for the trees of the tenants that are there.
func (s *site) trees(tenants ...string) def.Trees {
	s.Helper()
	s.mount("trees", tenanttrees.New(), nil)
	v := s.view()
	for _, tenant := range tenants {
		s.stands(v, tenant)
	}
	return v
}

func (s *site) view() (v def.Trees) {
	s.Helper()
	s.until("the row runs", func() bool {
		st, err := s.fibers["trees"].State(s.Context())
		return err == nil && st == kernel.Active
	})
	s.mount("viewer", kernel.Define(kernel.Plugin{ID: "test/viewer", Inject: []kernel.Dep{kernel.Need(def.Key)},
		Apply: func(c *kernel.Context, _ any) error { v = def.Key.Of(c); return nil }}), nil)
	return v
}

func (s *site) stands(v def.Trees, tenant string) {
	s.Helper()
	s.until("the tree of "+tenant, func() bool { return v.Ensure(s.as(tenant)) == nil })
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

func (s *site) until(what string, ok func() bool) {
	s.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			s.Fatalf("not in 20 s: %s", what)
		}
	}
}

// is waits until the entry has the state.
func (s *site) is(id string, want kernel.State) {
	s.Helper()
	var st kernel.State
	var err error
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		if st, err = s.loader.Await(s.Context(), id); st == want {
			return
		}
		if time.Now().After(end) {
			s.Fatalf("%s is %q, %v; want %s", id, st, err, want)
		}
	}
}

// entries lists the entries of the trees.
func (s *site) entries() (ids []string) {
	for _, r := range s.comp.Mounted(composition.ScopeProcess) {
		if r.ID[0] == '@' {
			ids = append(ids, r.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

// live counts the fibers of the plugin that are not DISPOSED.
func (s *site) live(plugin string) (n int) {
	s.Helper()
	view, err := s.root.Inspect(s.Context())
	if err != nil {
		s.Fatal(err)
	}
	for _, f := range view.Fibers {
		if f.Plugin == plugin && f.State != kernel.Disposed {
			n++
		}
	}
	return n
}

// submit applies the rows as the next generation.
func (s *site) submit(rows ...launch.Row) reload.Result {
	s.Helper()
	s.next = composed(s.launcher.Current.Digest[0]+1, rows...)
	id, err := s.reload.Submit(s.Context(), reload.Op{Source: "test"})
	if err != nil {
		s.Fatal(err)
	}
	r, err := s.reload.Await(s.Context(), id)
	if err != nil {
		s.Fatal(err)
	}
	return r
}

func composed(digest byte, rows ...launch.Row) launch.Composition {
	return launch.Composition{Digest: launch.Digest{digest}, Rows: rows}
}

func row(id, plugin string) launch.Row {
	return launch.Row{ID: id, Plugin: plugin, Enabled: true, Roles: []string{"worker"}, Hooks: []string{}, Revision: "1"}
}

func each(id, plugin string) launch.Row {
	r := row(id, plugin)
	r.Scoped = true
	return r
}

func in(group string, r launch.Row) launch.Row {
	r.ID, r.Parent = group+":"+r.ID, group
	return r
}

func with(r launch.Row, change func(*launch.Row)) launch.Row {
	change(&r)
	return r
}

func spec(r launch.Row) loader.EntrySpec {
	return loader.EntrySpec{ID: r.ID, Parent: r.Parent, Plugin: r.Plugin, Config: r.Config, Enabled: r.Enabled, Roles: r.Roles, Inject: r.Inject,
		Isolate: r.Isolate, Intercept: r.Intercept, Origin: r.Origin, Scoped: r.Scoped, Revision: r.Revision}
}

// diff is a plan by row id, as the launcher makes it.
func diff(from, to launch.Composition) launch.Plan {
	p := launch.Plan{From: from.Digest, To: to.Digest}
	old := map[string]launch.Row{}
	for _, r := range from.Rows {
		old[r.ID] = r
	}
	for _, r := range to.Rows {
		o, ok := old[r.ID]
		delete(old, r.ID)
		action := launch.ActionUnchanged
		if !ok {
			action = launch.ActionCreate
		} else if !reflect.DeepEqual(o, r) {
			action = launch.ActionUpdate
		}
		p.Entries = append(p.Entries, launch.PlanEntry{ID: r.ID, Action: action})
	}
	for _, id := range slices.Sorted(maps.Keys(old)) {
		p.Entries = append(p.Entries, launch.PlanEntry{ID: id, Action: launch.ActionRemove})
	}
	return p
}

// notes is what the rows of a test say, by entry.
type notes struct {
	mu  sync.Mutex
	all map[string][]string
}

func (n *notes) add(c *kernel.Context, what string) {
	id, _ := composition.RowOf(c)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.all == nil {
		n.all = map[string][]string{}
	}
	n.all[id] = append(n.all[id], what)
}

func (n *notes) of(id string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.all[id])
}

func toy(id string, inject []kernel.Dep, apply func(c *kernel.Context, cfg any) error) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: id, Inject: inject, Apply: apply})
}
