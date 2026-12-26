// SPDX-License-Identifier: Apache-2.0

// Package loader is the loader plugin: the entry tree (03-c3-kernel.md:64). The
// launcher mounts it first (03-c3-kernel.md:360; 07-c4-plugin-sdk.md:1360). It owns
// one fiber per enabled row of the composition whose roles include the process role,
// mounted as its children, with the row's inject, intercept and isolate applied to
// the row's context (07-c4-plugin-sdk.md:1347). It provides the loader key and the
// composition key.
//
// A group (core:group, and core:include after the launcher resolved it) is an entry
// whose own fiber mounts the entries that name it as Parent, so a group's inject
// gates them and its isolate and intercept scope them (00-decisions.md:475;
// 07-c4-plugin-sdk.md:1252).
//
// The package imports the standard library, sdk/kernel and sdk/def only: it reads
// no file, no YAML and no other plugin.
package loader

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// BatchFunc commits operations as one kernel batch: it is (*kernel.Root).Batch. A
// plugin never holds the Root, and the kernel has no batch on a context, so the
// launcher hands the loader this function in its config, the value of
// "root.Plugin(loader, tree)" (07-c4-plugin-sdk.md:1360). A launch key would be a
// seventh one (03-c3-kernel.md:63 names six), and it would offer the power to
// dispose any fiber to every consumer of the key.
type BatchFunc func(ctx context.Context, ops ...kernel.BatchOp) ([]*kernel.Fiber, error)

// Config is the config of the loader plugin: the tree to mount, parents before children, the batch function,
// and the module table's plugin values by id, which come here as Batch does: a holder of one runs code under
// its entry's bindings. A loader with no Batch mounts Rows and serves its keys; Apply answers ErrUnsupported.
//
// Remote builds the plugin value of an id that Plugins does not hold: it is the launcher's function that turns
// the manifest that install kept of a locked remote plugin into a value (ADR-063 decision 12). It comes here as
// Plugins does, and the loader alone holds it and every value it builds. Boot always hands its function, which
// answers ErrUnknownPlugin with the reason where the module table carries none that builds such a value; a
// loader with no Remote answers ErrUnknownPlugin itself.
//
// The function may report why the value is not usable yet, through report: the text reaches Locate of the row
// while the fiber that this call mounts is PENDING or FAILED. It is first-party text that the caller owns; an
// empty report takes the text back. Each mount gets its own report, so a late report of a replaced mount is not
// read.
type Config struct {
	Rows    []def.EntrySpec
	Batch   BatchFunc
	Plugins map[string]kernel.Plugin
	Remote  func(id string, report func(string)) (kernel.Plugin, error)
}

// New returns the loader plugin. Each call returns a new plugin value, a new entry:
// the module table holds one, and the binding maps list it.
func New() kernel.Plugin {
	return kernel.Define(kernel.Plugin{
		ID:       "aiops/loader",
		Inject:   []kernel.Dep{kernel.Need(launch.ProfileContextKey), kernel.Need(launch.CatalogKey)},
		Provides: []kernel.AnyKey{def.Key, composition.Key},
		Decode: func(raw any) (any, error) {
			switch v := raw.(type) {
			case nil:
				return Config{}, nil
			case Config:
				return v, nil
			}
			return nil, fmt.Errorf("loader: config is %T, want loader.Config", raw)
		},
		Apply: func(c *kernel.Context, raw any) error {
			cfg := raw.(Config)
			profile := launch.ProfileContextKey.Of(c)
			t := &tree{
				role: profile.Role(), cat: launch.CatalogKey.Of(c), batch: cfg.Batch,
				plugins: cfg.Plugins, remote: cfg.Remote, sem: make(chan struct{}, 1), excl: make(chan struct{}, 1), lc: c,
				patch: def.PatchContext.Bind(c), init: def.EntryInit.Bind(c), volatile: def.VolatileUpdate.Bind(c),
				entries: map[string]*entry{}, prev: map[string][]previous{},
			}
			c.Defer("loader-tree", func(context.Context) error { t.close(); return nil })
			ops := make([]def.Op, len(cfg.Rows))
			for i, r := range cfg.Rows {
				ops[i] = def.Op{Kind: def.OpCreate, Entry: r}
			}
			if _, err := t.stage(c.Std(), ops); err != nil {
				return err
			}
			if err := def.Key.Provide(c, t); err != nil {
				return err
			}
			artifacts, err := def.OriginScope.Audience(c, func(string) bool { return true })
			if err = errors.Join(err, composition.Key.Provide(c, reader{t, profile.Committed, artifacts})); err != nil {
				return err
			}
			t.mountUnder(c, "")
			return nil
		},
	})
}

// entry is one row of the tree. fiber is nil while the entry has none: it is not
// mounted, or its group is not active. kids is the context a group mounts its
// children from, set while the group's activation lives. claim is the group
// activation that is mounting the entry, from mountUnder until adopt. rebuild says
// that fiber is the stand-in of a row of an id that the module table does not hold
// (build), which a restart mounts again (stage). reason is the cell of the remote
// mount that built fiber, nil unless Config.Remote built it; it is adopted and
// dropped with fiber and never read for another fiber.
type entry struct {
	spec    def.EntrySpec
	fiber   *kernel.Fiber
	kids    *kernel.Context
	claim   *kernel.Context
	rebuild bool
	reason  *remoteReason
}

// remoteReason is the cell of one mount through Config.Remote. The function it is
// handed writes the text Locate returns; the write is atomic because the function may
// report from another goroutine, after its call returned. An empty report clears the
// text. The text is immutable once stored, so a reader needs no lock.
type remoteReason struct {
	text atomic.Pointer[string]
}

func (r *remoteReason) report(s string) {
	if s == "" {
		r.text.Store(nil)
		return
	}
	r.text.Store(&s)
}

func (r *remoteReason) load() string {
	if p := r.text.Load(); p != nil {
		return *p
	}
	return ""
}

type tree struct {
	role    string
	cat     launch.Catalog
	plugins map[string]kernel.Plugin // Config.Plugins
	// remote is Config.Remote, and built holds, by plugin id, the kernel.Plugin that it
	// built at the last mount of a row of an id that plugins does not hold. It is asked at
	// every mount of such a row: a create, a replacement of its fiber, a group activation
	// that mounts its children, and a restart, or an update of the config, of a row whose
	// value it did not build (entry.rebuild). A restart of a row's fiber, by def.OpRestart,
	// a retry or a provider's epoch, reuses the value of its mount. Each call gets a fresh
	// reason cell (remoteReason), which the entry adopts with the fiber it builds.
	remote func(id string, report func(string)) (kernel.Plugin, error)
	built  sync.Map
	batch  BatchFunc
	sem    chan struct{} // one Apply at a time; a channel so that a wait can end with its context
	// excl is held by a group activation while it mounts its children and by a plan
	// from its stage until its first batch is committed or undone (Apply), so neither
	// sees the other half done. A listener of a loader hook must not call Apply.
	excl chan struct{}

	patch    kernel.WaterfallDispatcher[def.PatchContextArgs, *kernel.Context]
	init     kernel.EventDispatcher[def.EntryInitArgs]
	volatile kernel.EventDispatcher[def.VolatileUpdateArgs]

	mu      sync.Mutex // guards what follows; never held across a kernel call that runs a hook
	lc      *kernel.Context
	entries map[string]*entry
	order   []string              // ids in creation order: parents before children
	prev    map[string][]previous // removed fibers that may not be DISPOSED yet, by entry id
}

// previous is a fiber an entry gave up, with the keys it provides by the specs it was
// mounted from (provides): an entry that provides one of them waits for it too (stage).
type previous struct {
	fiber *kernel.Fiber
	keys  []string
}

var _ def.Loader = (*tree)(nil)

func (t *tree) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lc, t.order = nil, nil
	clear(t.entries)
	clear(t.prev)
}

func isGroup(plugin string) bool { return plugin == def.GroupPlugin || plugin == def.IncludePlugin }

// mount says whether e has a fiber: an entry that is disabled, of another role or Scoped has
// none, nor has one under a group that has none (03-c3-kernel.md:64;
// 03-c3-kernel.md:547: --role all mounts every row). Call with mu held.
func (t *tree) mount(e *entry) def.Mount {
	switch p := t.entries[e.spec.Parent]; {
	case !e.spec.Enabled:
		return def.Disabled
	case t.role != launch.RoleAll && !slices.Contains(e.spec.Roles, t.role):
		return def.OtherRole
	case p != nil && t.mount(p) != def.Mounted:
		return def.ParentUnmounted
	case e.spec.Scoped:
		return def.Scoped
	}
	return def.Mounted
}

// parentCtx is the context e is mounted from: nil while its group has none, and
// while the activation it has is ending, which mounts nothing more (a MountOp from
// it refuses the whole batch) and whose successor mounts e itself.
func (t *tree) parentCtx(e *entry) *kernel.Context {
	c := t.lc
	if e.spec.Parent != "" {
		c = t.entries[e.spec.Parent].kids // a child always has its group: Remove takes both
	}
	if c == nil || c.Std().Err() != nil {
		return nil
	}
	return c
}

func cloneSpec(e def.EntrySpec) def.EntrySpec {
	e.Roles, e.Inject, e.Isolate, e.Intercept = slices.Clone(e.Roles), slices.Clone(e.Inject), slices.Clone(e.Isolate), maps.Clone(e.Intercept)
	return e
}

// Create, Update and Remove are Apply with one operation: one code path.
func (t *tree) Create(ctx context.Context, e def.EntrySpec) error {
	return t.one(ctx, def.Op{Kind: def.OpCreate, Entry: e})
}

func (t *tree) Update(ctx context.Context, e def.EntrySpec) error {
	return t.one(ctx, def.Op{Kind: def.OpUpdate, Entry: e})
}

func (t *tree) Remove(ctx context.Context, id string) error {
	return t.one(ctx, def.Op{Kind: def.OpRemove, Entry: def.EntrySpec{ID: id}})
}

func (t *tree) one(ctx context.Context, op def.Op) error {
	_, err := t.Apply(ctx, []def.Op{op})
	return err
}

// Locate returns the entry of id with the state of its fiber. RemoteReason is the
// text that the remote mount of that same fiber reported, and only while the fiber is
// PENDING or FAILED: an ACTIVE row has no reason to show, an ordinary plugin has no
// cell, and a callback of a replaced mount writes to a cell that this entry no longer
// reads (entry.reason).
func (t *tree) Locate(id string) (def.Entry, bool) {
	t.mu.Lock()
	e := t.entries[id]
	if e == nil {
		t.mu.Unlock()
		return def.Entry{}, false
	}
	out, f, reason := def.Entry{Spec: cloneSpec(e.spec), Mount: t.mount(e)}, e.fiber, e.reason
	t.mu.Unlock()
	if out.Mount == def.Mounted {
		out.State = kernel.Pending
		if f != nil {
			out.State, _ = f.State(context.Background())
		}
	}
	if f == nil || reason == nil || out.State != kernel.Pending && out.State != kernel.Failed {
		return out, true
	}
	// The state was read outside the lock: report the cell only if the entry still
	// maps that fiber, so a remount that happened meanwhile is not given the old text.
	t.mu.Lock()
	if cur := t.entries[id]; cur != nil && cur.fiber == f && cur.reason == reason && t.mount(cur) == def.Mounted {
		out.RemoteReason = reason.load()
	}
	t.mu.Unlock()
	return out, true
}

// Await waits for the fiber of id to settle. A child whose group has not mounted it
// yet waits for the group first, and is PENDING if it still has no fiber.
func (t *tree) Await(ctx context.Context, id string) (kernel.State, error) {
	f, parent, err := t.fiberOf(id)
	if err != nil {
		return "", err
	}
	if f == nil && parent != "" {
		if _, err := t.Await(ctx, parent); err != nil {
			return "", err
		}
		f, _, _ = t.fiberOf(id)
	}
	if f == nil {
		return kernel.Pending, nil
	}
	_ = f.Await(ctx) // a startup error is the FAILED state, which is the answer
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return f.State(ctx)
}

func (t *tree) fiberOf(id string) (*kernel.Fiber, string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.entries[id]
	switch {
	case t.lc == nil:
		return nil, "", kernel.ErrInactive
	case e == nil:
		return nil, "", def.ErrNotFound
	case t.mount(e) != def.Mounted:
		return nil, "", def.ErrNotMounted
	}
	return e.fiber, e.spec.Parent, nil
}

// group is the plugin of a group entry: it mounts the entries under id whenever it
// activates, which is again after each restart, and gives their fibers up when it
// unloads. Its inject, which gates it, is added by resolve. One that has an origin and no scope
// of it above (buildFrom) provides the loader key in the realm it was given, and so writes it.
func (t *tree) group(e def.EntrySpec) kernel.Plugin {
	return kernel.Plugin{ID: e.Plugin, Apply: func(c *kernel.Context, _ any) error {
		if _, ok := def.OriginScope.From(c); !ok && e.Parent == "" && e.Origin != "" {
			err := def.Key.Provide(c, t)
			if err == nil {
				c, err = def.OriginScope.With(c, e.Origin)
			}
			if err != nil {
				return err
			}
		}
		c.Defer("group-children", func(context.Context) error { t.detach(e.ID, c); return nil })
		t.mountUnder(c, e.ID)
		return nil
	}}
}

// detach forgets the fibers of the children of group id, which went with the
// activation c of the group.
func (t *tree) detach(id string, c *kernel.Context) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.forget(id, c)
}

// forget is detach with mu held.
func (t *tree) forget(id string, c *kernel.Context) {
	if g := t.entries[id]; g != nil && g.kids == c {
		g.kids = nil
		now := t.snapshot().entries
		for _, k := range t.order {
			if e := t.entries[k]; e.spec.Parent == id && e.fiber != nil {
				t.addPrev(k, previous{e.fiber, t.provides(now, k)})
				e.fiber, e.reason = nil, nil
			}
		}
	}
}

func (t *tree) addPrev(id string, f previous) { t.prev[id] = append(slices.Clone(t.prev[id]), f) }

// disposing reports whether a previous fiber of id is not DISPOSED yet, and forgets
// those that are: a group the kernel restarts adds its children's fibers here with no
// Apply to sweep them. Call with mu held.
func (t *tree) disposing(ctx context.Context, id string) bool {
	live := slices.DeleteFunc(slices.Clone(t.prev[id]), func(f previous) bool { return gone(ctx, f.fiber) })
	if len(live) == 0 {
		delete(t.prev, id)
		return false
	}
	t.prev[id] = live
	return true
}

// mountUnder mounts, from c, every entry that is to be mounted under parent: the
// loader's own activation for "" and a group's for its id. It runs in the Apply of
// that fiber, so it uses Context.Plugin. Each child is an effect of c, so the
// kernel disposes the children when c unloads: it requests their disposals in
// reverse order of their mounts and joins them after c's own disposers, with no
// clock of c's (ADR-034, 2026-11-19 teardown order). Their disposers may overlap,
// and each is held to the child's own deadlines.
func (t *tree) mountUnder(c *kernel.Context, parent string) {
	select {
	case t.excl <- struct{}{}:
	case <-c.Std().Done():
		return // the activation ends: its successor mounts the entries
	}
	defer func() { <-t.excl }()
	t.mu.Lock()
	if g := t.entries[parent]; g != nil {
		g.kids = c
	}
	var specs []def.EntrySpec
	for _, id := range t.order {
		// An entry whose previous fiber is not DISPOSED is not created: the plan that
		// retired that fiber mounts it after its wait (07-c4-plugin-sdk.md:341; Apply).
		if e := t.entries[id]; e.spec.Parent == parent && t.mount(e) == def.Mounted && !t.disposing(c.Std(), id) {
			e.claim = c
			specs = append(specs, e.spec)
		}
	}
	t.mu.Unlock()
	for _, s := range specs {
		p, cfg, mc, rebuild, reason := t.buildFrom(c.Std(), c, s)
		f := mc.Plugin(p, cfg)
		t.adopt(c.Std(), mountItem{spec: s, pc: c, mc: mc, rebuild: rebuild, reason: reason}, f)
	}
}

// mountItem is an entry that is being mounted from pc, with the context made for it
// and the reason cell of the mount, nil unless Config.Remote built the plugin.
type mountItem struct {
	spec    def.EntrySpec
	pc      *kernel.Context
	mc      *kernel.Context
	op      kernel.BatchOp
	rebuild bool // entry.rebuild
	reason  *remoteReason
}

// adopt records f as the fiber of the entry, unless its group has restarted since
// pc was read: the group's new activation mounts the entry itself. It then
// dispatches loader/entry-init. A dispatch error means the loader ended or ctx
// ended: the entry is created, so it is not an error of the operation.
func (t *tree) adopt(ctx context.Context, m mountItem, f *kernel.Fiber) {
	t.mu.Lock()
	if e := t.entries[m.spec.ID]; e != nil {
		if e.claim == m.pc {
			e.claim = nil
		}
		if t.parentCtx(e) == m.pc {
			e.fiber, e.rebuild, e.reason = f, m.rebuild, m.reason
		}
	}
	t.mu.Unlock()
	_ = t.init.Emit(ctx, kernel.Unscoped, def.EntryInitArgs{Entry: m.spec, Context: m.mc})
}

// buildFrom mounts e from pc, writing the origin artifact of a top-level row into the origin
// scope of its context, which nested children inherit down the context tree (ADR-064
// decision 3), and last, so that nothing hides it, the id of the row (ADR-065 decision 8). For
// a group that a listener placed on a context of another fiber, where no scope of the loader
// can be written, its own fiber writes it (group).
func (t *tree) buildFrom(ctx context.Context, pc *kernel.Context, e def.EntrySpec) (p kernel.Plugin, cfg any, mc *kernel.Context, rebuild bool, reason *remoteReason) {
	p, cfg, mc, rebuild, reason = t.build(ctx, pc, e)
	if e.Parent == "" && e.Origin != "" {
		scoped, err := def.OriginScope.With(mc, e.Origin)
		switch {
		case err != nil && isGroup(e.Plugin):
			scoped, p.Provides = mc.Isolate(def.Key), []kernel.AnyKey{def.Key}
		case err != nil:
			return kernel.Plugin{ID: e.ID, Apply: func(*kernel.Context, any) error { return err }}, nil, pc, false, nil
		}
		mc = scoped
	}
	return p, cfg, mc.Intercept(composition.Key, composition.RowInfo{ID: e.ID}), rebuild, reason
}

// build makes what mounts e from pc: the plugin, its config, the context and the reason cell of a remote mount.
// A row that cannot be built (an unknown plugin or key name, an isolate or intercept the kernel refuses, a
// listener of loader/patch-context that fails or vetoes with def.ErrPatchVetoed, a value that the launcher's
// function did not build) is mounted as a stand-in, a fiber whose Apply returns the reason: that row is FAILED,
// its plugin never runs, and the loader and the other rows are not. For a row of an id that the module table
// does not hold, rebuild is true: the function's refusals pass as the home changes, so a restart mounts the row
// again rather than the stand-in (stage). A stand-in never ran the proxy, so it has no report.
func (t *tree) build(ctx context.Context, pc *kernel.Context, e def.EntrySpec) (p kernel.Plugin, cfg any, mc *kernel.Context, rebuild bool, reason *remoteReason) {
	p, cfg, mc, reason, err := t.resolve(ctx, pc, e)
	if err != nil {
		_, held := t.plugins[e.Plugin]
		return kernel.Plugin{ID: e.ID, Apply: func(*kernel.Context, any) error { return err }}, nil, pc, !held && !isGroup(e.Plugin), nil
	}
	return p, cfg, mc, false, reason
}

func (t *tree) resolve(ctx context.Context, pc *kernel.Context, e def.EntrySpec) (p kernel.Plugin, cfg any, mc *kernel.Context, reason *remoteReason, err error) {
	if isGroup(e.Plugin) {
		p = t.group(e)
	} else {
		var ok bool
		if p, ok = t.plugins[e.Plugin]; !ok {
			// An id that the module table does not hold is that of a locked remote plugin,
			// whose value the launcher's function builds from what install kept, at every
			// mount (tree.remote): the plugin may have been installed since the loader
			// mounted. The function refuses an artifact that no generation admitted, so a
			// mount builds no code that the gate did not read (ADR-063 decision 12). The
			// cell is per mount: the function reports into it, and only the entry that
			// adopts this mount's fiber reads it.
			err := def.ErrUnknownPlugin
			if t.remote != nil {
				reason = &remoteReason{}
				p, err = t.remote(e.Plugin, reason.report)
			}
			if err != nil {
				return p, nil, nil, reason, fmt.Errorf("row %q: plugin %q: %w", e.ID, e.Plugin, err)
			}
			t.built.Store(e.Plugin, p)
		}
		cfg = e.Config
	}
	key := func(list string, name string) (kernel.AnyKey, error) {
		k, ok := t.cat.Key(name)
		if !ok {
			return nil, fmt.Errorf("row %q: %s %q: %w", e.ID, list, name, def.ErrUnknownKey)
		}
		return k, nil
	}
	scope := func(mc *kernel.Context) (*kernel.Context, error) {
		for _, n := range e.Isolate {
			k, err := key("isolate", n)
			if err == nil {
				mc, err = guard(func() *kernel.Context { return mc.Isolate(k) })
			}
			if err != nil {
				return nil, err
			}
		}
		for _, n := range slices.Sorted(maps.Keys(e.Intercept)) {
			k, err := key("intercept", n)
			var v any
			if err == nil {
				v, err = typed(k, e.Intercept[n])
			}
			if err == nil {
				mc, err = guard(func() *kernel.Context { return mc.Intercept(k, v) })
			}
			if err != nil {
				return nil, err
			}
		}
		return mc, nil
	}
	p.Inject = slices.Clone(p.Inject)
	for _, n := range e.Inject {
		k, err := key("inject", n)
		if err != nil {
			return p, nil, nil, reason, err
		}
		// The row's inject is a Need: it replaces a Want of the same key, which would
		// otherwise be declared twice.
		if !slices.ContainsFunc(p.Inject, func(d kernel.Dep) bool { return !d.Optional() && sameKey(d.Key(), k) }) {
			p.Inject = append(slices.DeleteFunc(p.Inject, func(d kernel.Dep) bool { return sameKey(d.Key(), k) }), kernel.NeedKey(k))
		}
	}
	// The row's isolate and intercept are the built-in step of loader/patch-context,
	// innermost (07-c4-plugin-sdk.md:386): a listener wraps what next returns, and one
	// that does not call next vetoes the entry. built is set by the step alone, so a
	// listener cannot hide its error.
	var built *kernel.Context
	var berr error
	patched, err := t.patch.RunWith(ctx, kernel.Unscoped, def.PatchContextArgs{Entry: e, Context: pc},
		func(context.Context, def.PatchContextArgs) (*kernel.Context, error) {
			if built, berr = scope(pc); berr != nil {
				return nil, berr
			}
			return built, nil
		})
	switch {
	case berr != nil:
		return p, nil, nil, reason, berr
	case err != nil:
		return p, nil, nil, reason, fmt.Errorf("row %q: loader/patch-context: %w", e.ID, err)
	case built == nil || patched == nil:
		return p, nil, nil, reason, fmt.Errorf("row %q: loader/patch-context: %w", e.ID, def.ErrPatchVetoed)
	}
	return p, cfg, patched, reason, nil
}

// held returns the plugin value of id: the module table's, or the one that the
// launcher's function built at the last mount of a row of id, or the zero value.
func (t *tree) held(id string) kernel.Plugin {
	p, ok := t.plugins[id]
	if v, built := t.built.Load(id); !ok && built {
		p = v.(kernel.Plugin)
	}
	return p
}

func sameKey(a, b kernel.AnyKey) bool { return a.Name() == b.Name() && a.Major() == b.Major() }

// guard runs f, which Isolate or Intercept refuse by panicking, and returns the
// refusal as an error: the loader fails the row, never itself.
func guard(f func() *kernel.Context) (c *kernel.Context, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = r.(error)
		}
	}()
	return f(), nil
}

// typed makes the value that Context.Intercept takes for k from the parsed config v:
// a key with a declared intercept config type gets v decoded into it through its
// JSON form, a key with none gets v itself (kernel.InterceptType).
func typed(k kernel.AnyKey, v any) (any, error) {
	t, ok := kernel.InterceptType(k)
	if !ok {
		return v, nil
	}
	b, err := json.Marshal(v)
	out, dec := reflect.New(t), json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields() // a misspelt bound is an error, and not the default one
	if err := cmp.Or(err, dec.Decode(out.Interface())); err != nil {
		return nil, fmt.Errorf("intercept %q: %w", k.Name(), err)
	}
	return out.Elem().Interface(), nil
}
