// SPDX-License-Identifier: Apache-2.0

package tenanttrees_test

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tenanttrees "github.com/mutex-solutions/aiops-platform/plugins/tenant-trees"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	lifecyclefake "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// site is a root with the row and the fakes of what it injects, on which the copies run: the
// tenants are default, acme and globex. test/trees runs the row on the real loader and the real
// reload.
type site struct {
	*testing.T
	root   *kernel.Root
	loader *rows
	dir    *tenantsfake.Fake
	saga   *lifecyclefake.Fake
	fibers map[string]*kernel.Fiber // of what mount mounted, by name
}

// newSite mounts all but the row. scoped are the rows of tenant scope of the committed
// composition, by their ids, and providers the plugins of the process keys.
func newSite(t *testing.T, scoped []row, providers ...kernel.Plugin) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t), fibers: map[string]*kernel.Fiber{}}
	launcher, lp := launchfake.New()
	for _, r := range scoped {
		e := launch.CatalogEntry{ID: r.plugin.ID}
		for _, d := range r.plugin.Inject {
			e.Needs = append(e.Needs, d.Key().Name())
		}
		launcher.Modules = append(launcher.Modules, e)
	}
	var ldp, dp, sp, rp kernel.Plugin
	s.loader, ldp = newRows(scoped)
	s.dir, dp = tenantsfake.NewWithComposition()
	s.saga, sp = lifecyclefake.New()
	_, rp = reloadfake.New()
	s.mount("launch", lp)
	s.mount("loader", ldp)
	s.mount("directory", dp)
	s.mount("saga", sp)
	s.mount("reload", rp)
	for _, p := range providers {
		s.mount(p.ID, p)
	}
	return s
}

func (s *site) mount(name string, p kernel.Plugin) *kernel.Fiber {
	s.Helper()
	f := s.root.Plugin(p, nil)
	err := f.Await(s.Context())
	if st, _ := f.State(s.Context()); st != kernel.Active {
		s.Fatalf("%s is %s: %v", name, st, err)
	}
	s.fibers[name] = f
	return f
}

// trees mounts the row, and waits for the trees of the tenants.
func (s *site) trees(tenants ...string) (v def.Trees) {
	s.Helper()
	s.mount("trees", tenanttrees.New())
	s.mount("viewer", toy("test/viewer", []kernel.Dep{kernel.Need(def.Key)}, func(c *kernel.Context) error { v = def.Key.Of(c); return nil }))
	for _, tenant := range tenants {
		s.until("the tree of "+tenant, func() bool { return v.Ensure(s.as(tenant)) == nil })
	}
	return v
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

func (s *site) until(what string, ok func() bool) {
	s.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			s.Fatalf("not in 20 s: %s", what)
		}
	}
}

// runs waits until the entry is ACTIVE.
func (s *site) runs(id string) {
	s.Helper()
	s.until(id+" is ACTIVE", func() bool { st, _ := s.loader.Await(s.Context(), id); return st == kernel.Active })
}

func toy(id string, inject []kernel.Dep, apply func(c *kernel.Context) error) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: id, Inject: inject, Apply: func(c *kernel.Context, _ any) error { return apply(c) }})
}

// row is a row of tenant scope of the committed composition.
type row struct {
	id        string
	plugin    kernel.Plugin
	registers []string
}

// rows is a loader whose entries run, which the fake of the definition does not have: it
// provides composition beside loader, as the real one does, and knows the rows of tenant scope
// that it was made with. An entry that stays keeps its fiber, whatever its spec says now.
type rows struct {
	scoped []row

	mu      sync.Mutex
	c       *kernel.Context
	patch   kernel.WaterfallDispatcher[loader.PatchContextArgs, *kernel.Context]
	apart   kernel.Audience // of loader.OriginScope, which no row here has
	entries map[string]*running
	order   []string
	refuse  error // of every call of Apply
}

type running struct {
	spec  loader.EntrySpec
	at    *kernel.Context // of a group
	fiber *kernel.Fiber   // of a row
}

func newRows(scoped []row) (*rows, kernel.Plugin) {
	l := &rows{scoped: scoped, entries: map[string]*running{}}
	return l, kernel.Define(kernel.Plugin{ID: "test/loader", Provides: []kernel.AnyKey{loader.Key, composition.Key}, Apply: func(c *kernel.Context, _ any) error {
		l.c, l.patch = c, loader.PatchContext.Bind(c)
		err := loader.Key.Provide(c, l)
		if err == nil {
			l.apart, err = loader.OriginScope.Audience(c, func(string) bool { return true })
		}
		return errors.Join(err, composition.Key.Provide(c, reader{l}))
	}})
}

var _ loader.Loader = (*rows)(nil)

func (l *rows) Create(ctx context.Context, e loader.EntrySpec) error {
	_, err := l.Apply(ctx, []loader.Op{{Kind: loader.OpCreate, Entry: e}})
	return err
}
func (l *rows) Update(ctx context.Context, e loader.EntrySpec) error {
	_, err := l.Apply(ctx, []loader.Op{{Kind: loader.OpUpdate, Entry: e}})
	return err
}
func (l *rows) Remove(ctx context.Context, id string) error {
	_, err := l.Apply(ctx, []loader.Op{{Kind: loader.OpRemove, Entry: loader.EntrySpec{ID: id}}})
	return err
}

func (l *rows) Apply(ctx context.Context, ops []loader.Op) (out []loader.Result, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.refuse != nil {
		return nil, l.refuse
	}
	for _, op := range ops {
		out = append(out, loader.Result{ID: op.Entry.ID, Outcome: loader.Unchanged})
		e := l.entries[op.Entry.ID]
		switch {
		case op.Kind == loader.OpRestart:
			continue
		case op.Kind == loader.OpRemove:
			for _, id := range slices.Clone(l.order) {
				if x := l.entries[id]; id == op.Entry.ID || x.spec.Parent == op.Entry.ID {
					if x.fiber != nil {
						err = errors.Join(err, x.fiber.Dispose(ctx))
					}
					delete(l.entries, id)
					l.order = slices.DeleteFunc(l.order, func(o string) bool { return o == id })
				}
			}
			continue
		case (e != nil) != (op.Kind == loader.OpUpdate):
			return nil, cmp.Or(map[bool]error{true: loader.ErrExists}[e != nil], loader.ErrNotFound)
		case e == nil:
			e = &running{}
			l.entries[op.Entry.ID], l.order = e, append(l.order, op.Entry.ID)
		}
		e.spec = op.Entry
		if e.spec.Plugin == loader.GroupPlugin {
			at, perr := l.patch.RunWith(ctx, kernel.Unscoped, loader.PatchContextArgs{Entry: e.spec, Context: l.c},
				func(_ context.Context, a loader.PatchContextArgs) (*kernel.Context, error) { return a.Context, nil })
			e.at, err = at, errors.Join(err, perr)
			continue
		}
		if g := l.entries[e.spec.Parent]; g != nil && g.at != nil && (e.fiber == nil || ended(e.fiber)) {
			e.fiber = l.run(g.at, e.spec)
		}
	}
	return out, err
}

// processKeys are the process keys below the bound ones.
func processKeys() []kernel.AnyKey {
	return []kernel.AnyKey{audit.Key, blob.Key, kv.Key, secrets.Key, sidecars.Key, sql.Key, tenants.Key}
}

func ended(f *kernel.Fiber) bool {
	st, err := f.State(context.Background())
	return st == kernel.Disposed || errors.Is(err, kernel.ErrExpired)
}

// run mounts a row from the context of its group, with its inject.
func (l *rows) run(at *kernel.Context, e loader.EntrySpec) *kernel.Fiber {
	i := slices.IndexFunc(l.scoped, func(r row) bool { return r.plugin.ID == e.Plugin })
	p := l.scoped[i].plugin
	p.Inject = slices.Clone(p.Inject)
	for _, name := range e.Inject {
		for _, k := range processKeys() {
			if k.Name() == name && !slices.ContainsFunc(p.Inject, func(d kernel.Dep) bool { return d.Key().Name() == name }) {
				p.Inject = append(p.Inject, kernel.NeedKey(k))
			}
		}
	}
	return at.Intercept(composition.Key, composition.RowInfo{ID: e.ID}).Plugin(p, nil)
}

func (l *rows) Await(ctx context.Context, id string) (kernel.State, error) {
	l.mu.Lock()
	e := l.entries[id]
	l.mu.Unlock()
	switch {
	case e == nil:
		return "", loader.ErrNotFound
	case e.fiber == nil:
		return kernel.Active, nil
	}
	_ = e.fiber.Await(ctx)
	return e.fiber.State(ctx)
}

func (l *rows) Locate(id string) (loader.Entry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.entries[id]; e != nil {
		out := loader.Entry{Spec: e.spec, Mount: loader.Mounted, State: kernel.Active}
		if e.fiber != nil {
			out.State, _ = e.fiber.State(context.Background())
		}
		return out, true
	}
	for _, r := range l.scoped {
		if r.id == id {
			return loader.Entry{Spec: loader.EntrySpec{ID: id, Plugin: r.plugin.ID, Enabled: true, Scoped: true}, Mount: loader.Scoped}, true
		}
	}
	return loader.Entry{}, false
}

// reader is the composition of the rows.
type reader struct{ l *rows }

func (r reader) Committed(s composition.Scope) (g composition.Generation, ok bool) {
	r.l.mu.Lock()
	scoped := slices.Clone(r.l.scoped)
	r.l.mu.Unlock()
	for _, of := range scoped {
		g.Unmounted = append(g.Unmounted, composition.Row{ID: of.id, Plugin: of.plugin.ID, State: kernel.Pending, Hooks: []string{}, Scoped: true, Registers: of.registers})
	}
	return g, s == composition.ScopeProcess
}

func (r reader) Mounted(composition.Scope) (out []composition.Row) {
	r.l.mu.Lock()
	ids := slices.Clone(r.l.order)
	r.l.mu.Unlock()
	for _, id := range ids {
		if e, ok := r.l.Locate(id); ok {
			out = append(out, composition.Row{ID: id, Plugin: e.Spec.Plugin, Parent: e.Spec.Parent, State: e.State})
		}
	}
	return out
}

func (reader) Declaring(composition.Scope, string) []composition.Row { return nil }
func (r reader) Artifacts() kernel.Audience                          { return r.l.apart }

// The row takes no config, and what it mounts of itself is no part of one.
func TestConfigHasNoKey(t *testing.T) {
	for _, raw := range []any{nil, map[string]any{}} {
		if _, err := tenanttrees.New().Decode(raw); err != nil {
			t.Errorf("Decode(%v) = %v", raw, err)
		}
	}
	for _, raw := range []any{map[string]any{"part": "x"}, "tree", &tenanttrees.Config{}} {
		if _, err := tenanttrees.New().Decode(raw); err == nil || !strings.HasPrefix(err.Error(), "invalid config") {
			t.Errorf("Decode(%v) = %v, want a refusal", raw, err)
		}
	}
}

// The series of the row says how its passes over the trees ended.
func TestThePassesAreCounted(t *testing.T) {
	s := newSite(t, []row{{id: "each", plugin: toy("test/each", nil, func(*kernel.Context) error { return nil })}})
	fake, m := metricsfake.New()
	s.mount("metrics", m)
	refuse := func(err error) { s.loader.mu.Lock(); defer s.loader.mu.Unlock(); s.loader.refuse = err }
	counted := func(outcome string) bool {
		return slices.ContainsFunc(fake.Series(), func(x metrics.Series) bool {
			return x.Name == "aiops_tenant_trees_pass_total" && x.Labels[len(x.Labels)-1].Value == outcome
		})
	}
	refuse(errors.New("the loader takes nothing"))
	s.mount("trees", tenanttrees.New())
	s.until("a pass that failed", func() bool { return counted("error") })
	if counted("ok") {
		t.Error("a pass that brought no tree is counted as ok")
	}
	refuse(nil)
	s.until("a pass that did not", func() bool { return counted("ok") })
}

// While the directory cannot say whether the tenant has a row on, the copy that stands stays, and none
// is mounted: it could be one that the tenant turned off.
func TestNoCopyComesWithoutTheWordOfTheDirectory(t *testing.T) {
	toyRow := func(id string) row {
		return row{id: id, plugin: toy("test/"+id, nil, func(*kernel.Context) error { return nil })}
	}
	s := newSite(t, []row{toyRow("each")})
	v := s.trees("acme")
	s.runs("@acme/each")
	s.dir.Break()
	s.loader.mu.Lock()
	s.loader.scoped = append(s.loader.scoped, toyRow("late"))
	s.loader.mu.Unlock()
	lists := func() (n int) {
		for _, c := range s.dir.Calls() {
			if c.Method == "List" {
				n++
			}
		}
		return n
	}
	begun := lists()
	_ = v.Ensure(s.as("nobody")) // which starts a pass
	s.until("two passes", func() bool { return lists() >= begun+3 })
	if _, there := s.loader.Locate("@acme/late"); there {
		t.Error("a copy is mounted of a row that nobody could read the switch of")
	}
	s.runs("@acme/each")
}
