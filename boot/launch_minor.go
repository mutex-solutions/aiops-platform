// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// moduleTable is the moduleTable service of launch 0.7 (ADR-064 decision 3). An
// entry is mapped to its module before the first availability check, and the origin
// names the artifact scope of a row under an installed artifact's group.
type moduleTable struct{ cat *catalog }

var _ launch.ModuleTable = moduleTable{}

func (m moduleTable) Lookup(entry kernel.Entry, origin string) (launch.ModuleInfo, bool) {
	mod, ok := m.cat.moduleOfRow(entry, origin)
	return publicModule(mod), ok
}

// moduleOfRow finds the module of a row by its entry and its origin. Every remote plugin
// runs under the entry of the proxy, so there the origin names the module, and a proxy row
// with none is no row of a remote plugin.
func (c *catalog) moduleOfRow(entry kernel.Entry, origin string) (launch.ModuleInfo, bool) {
	mod, ok := c.moduleForEntry(entry)
	if ok && mod.ID == RemoteID {
		mod, ok = c.module(origin)
	}
	if !ok {
		return launch.ModuleInfo{}, false
	}
	mod.Scope = cmp.Or(origin, mod.ID)
	return mod, true
}

// remoteModule is the module of a locked remote plugin, read from the plugin.yaml that
// install kept of the artifact at digest.
type remoteModule struct {
	digest string
	info   launch.ModuleInfo
}

// newRemoteModule has the id, what the manifest registers and uses, as a need or a want,
// and the durable entries. Remote code provides nothing (ADR-048 decision 39).
func newRemoteModule(digest string, man Manifest) remoteModule {
	e := remoteEntry(man)
	return remoteModule{digest, launch.ModuleInfo{ID: man.ID, Inject: union(e.Needs, e.Wants), Durable: launch.Durable{Entries: man.Durable}}}
}

// module is the module of the locked remote plugin id, at a digest that a generation whose
// rows the loader may mount pinned (pinned). It is that of the value that the loader was
// last given, which reads no file: a callback of the row looks it up at each call, and an
// install may have replaced the kept files under it. For a row that waits to be mounted it
// is what the loader would be given now.
func (p *profileContext) module(id string) (launch.ModuleInfo, bool) {
	p.mu.Lock()
	m, ok := p.given[id]
	p.mu.Unlock()
	if !ok || !p.pinned(id, m.digest) {
		lock, lerr := ReadLock(p.src.Home, p.profile)
		a := installedArtifact(p.src.Home, p.profile, id, lock, lerr)
		man, err := remoteCode(id, a)
		if err != nil {
			return launch.ModuleInfo{}, false
		}
		m = newRemoteModule(a.Digest, man)
	}
	return m.info, p.pinned(id, m.digest)
}

func (m moduleTable) Modules() []launch.ModuleInfo {
	out := make([]launch.ModuleInfo, 0, len(m.cat.modules))
	for _, id := range sortedKeys2(m.cat.modules) {
		out = append(out, publicModule(m.cat.modules[id]))
	}
	return out
}

// publicModule is the copy of mod that moduleTable answers: the migrations and the
// migrator reach the leader alone, through moduleSchemas.
func publicModule(mod launch.ModuleInfo) launch.ModuleInfo {
	mod.Provides = slices.Clone(mod.Provides)
	mod.Inject = slices.Clone(mod.Inject)
	mod.Durable.Migrations, mod.Durable.Migrator = nil, nil
	return mod
}

// moduleSchemas is the moduleSchemas service of launch 0.7: the migrations and
// static migrator of a module (ADR-064 decisions 3 and 27).
type moduleSchemas struct {
	cat   *catalog
	root  *kernel.Root
	pc    *profileContext
	waits *waits
}

var _ launch.ModuleSchemas = moduleSchemas{}

// The launcher's audit fiber may not yet be active when durable first runs.
// Read the loader's own root-realm provision, not a reader selected by a row.
func (m moduleSchemas) Mounted() map[string]launch.MountedModule {
	ins, _ := m.root.Inspect(m.root.Context().Std())
	for _, p := range ins.Provisions {
		rd, ok := p.Value.(composition.Reader)
		if !ok || !p.Active || p.Plugin != LoaderID || p.Key != "composition@0" {
			continue
		}
		out, need := map[string]launch.MountedModule{}, m.pc.Required()
		for _, row := range rd.Mounted(composition.ScopeProcess) {
			entry, ok := m.cat.entryByID[row.Plugin]
			if !ok && row.Plugin == row.Origin { // a locked remote plugin, under the group of its artifact
				entry, ok = m.cat.entryByID[RemoteID]
			}
			if ok {
				out[row.ID] = launch.MountedModule{Entry: entry, Origin: row.Origin, Required: slices.Contains(need.Rows, row.ID) ||
					slices.ContainsFunc(m.cat.modules[row.Plugin].Provides, func(k string) bool { return slices.Contains(need.Keys, k) })}
			}
		}
		return out
	}
	return nil
}

func (m moduleSchemas) Waits(why map[string]string) error {
	if m.root.Context().Std().Err() != nil {
		return kernel.ErrInactive
	}
	m.waits.mu.Lock()
	defer m.waits.mu.Unlock()
	if !maps.Equal(m.waits.why, why) {
		m.waits.why = maps.Clone(why)
		ping(m.waits.changed)
	}
	return nil
}

// waits is why each row waits that the durable leader did not serve, as it said last. The
// status names the reason beside the keys of the row, as it does the report of a sidecar,
// and follows such a row until it is ACTIVE, since the leader serves it with no commit.
type waits struct {
	mu       sync.Mutex
	why      map[string]string
	withheld map[string]map[string]string // what each provider said last (Withheld), by its plugin id
	shown    map[string]bool              // the rows that the last status did not show ACTIVE
	changed  chan struct{}
}

// of is why a row waits: the reason of the leader, or that of a provider.
func (w *waits) of(row composition.Row) string {
	why := w.why[row.ID]
	for _, id := range sortedKeys2(w.withheld) {
		why = cmp.Or(why, w.withheld[id][row.Plugin])
	}
	return why
}

func (p *profileContext) Waits() map[string]string {
	p.waits.mu.Lock()
	defer p.waits.mu.Unlock()
	return maps.Clone(p.waits.why)
}

// into adds the reasons to v: of a PENDING row, and of the leader, the one plugin that
// needs moduleSchemas, while it is ACTIVE and cannot lead.
func (w *waits) into(v StateView, rows []composition.Row, cat *catalog) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, row := range rows {
		why := w.of(row)
		switch {
		case why == "":
		case v.Rows[row.ID] == StatePending:
			v.Held[row.ID] = strings.TrimPrefix(v.Held[row.ID]+"; "+why, "; ")
			w.shown[row.ID] = true
		case v.Rows[row.ID] == StateActive && slices.Contains(cat.modules[row.Plugin].Inject, launch.ModuleSchemasKey.Name()):
			v.Idle[row.ID] = why
		}
	}
	maps.DeleteFunc(w.shown, func(id string, _ bool) bool { return v.Rows[id] == StateActive || v.Rows[id] == "" })
}

func (w *waits) following() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.shown) != 0
}

func (m moduleSchemas) Lookup(entry kernel.Entry, origin string) (launch.Schema, bool) {
	mod, ok := m.cat.moduleOfRow(entry, origin)
	return launch.Schema{Migrations: mod.Durable.Migrations, Migrator: mod.Durable.Migrator}, ok
}

// indexEntries reads opaque entry tokens without activating plugin code. A copy
// of a defined value keeps its token. Strip declarations and Decode, replace
// Apply, and never update a probe. The short-lived root closes before the live
// kernel starts, so neither probe fibers nor their events enter its ledger.
func (c *catalog) indexEntries(ctx context.Context, cfg kernel.Config) (err error) {
	// The probes declare no services or hooks. The process root alone checks
	// the distribution's bindings, against the original plugin values.
	cfg.Providers, cfg.Consumers, cfg.Listeners = nil, nil, nil
	probe, err := kernel.New(cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, probe.Close(context.WithoutCancel(ctx))) }()
	host, _ := kernel.EntryOf(probe.Context())
	c.entryByID = make(map[string]kernel.Entry, len(c.plugins))
	for _, id := range sortedKeys2(c.plugins) {
		p := c.plugins[id]
		p.Inject, p.Provides, p.Hooks, p.Decode = nil, nil, nil, nil
		p.Apply = func(cc *kernel.Context, _ any) error {
			entry, _ := kernel.EntryOf(cc)
			if entry == host {
				return fmt.Errorf("module %q was never defined", id)
			}
			if other, found := c.byEntry[entry]; found {
				return fmt.Errorf("modules %q and %q share an entry", other, id)
			}
			c.byEntry[entry] = id
			c.entryByID[id] = entry
			return nil
		}
		if err := probe.Plugin(p, nil).Await(ctx); err != nil {
			return err
		}
	}
	return nil
}

// moduleForEntry finds a module by registered identity, never by caller-supplied ID.
func (c *catalog) moduleForEntry(entry kernel.Entry) (launch.ModuleInfo, bool) {
	if entry == (kernel.Entry{}) {
		return launch.ModuleInfo{}, false
	}
	id, ok := c.byEntry[entry]
	if !ok {
		return launch.ModuleInfo{}, false
	}
	m, ok := c.modules[id]
	return m, ok
}

func (c *catalog) provides(entry kernel.Entry, key kernel.AnyKey) (string, bool) {
	if key == nil {
		return "", false
	}
	mod, ok := c.moduleForEntry(entry)
	if !ok || !slices.Contains(mod.Provides, key.Name()) {
		id := mod.ID
		return id, false
	}
	return mod.ID, true
}

// drainedSet is the launcher's table of Drained() registrations, one per key and
// provider row, removed by the disposer of the registration's fiber effect, and of the
// ones that a swap armed (ADR-064 decision 30; swap.go).
type drainedSet struct {
	cat     *catalog
	durable map[string]string // the durable-class keys, each with its definition
	mu      sync.Mutex
	reg     map[drainedID]launch.DrainedFunc
	armed   map[drainedKey]armed
}

// drainedKey is a key of one plugin, by its module-table entry.
type drainedKey struct {
	entry kernel.Entry
	key   string
}

// drainedID is one registration. The kernel gives each activation a context of its own,
// which tells the rows of one plugin apart.
type drainedID struct {
	drainedKey
	fiber context.Context
}

// armed is a provision that the swap s takes away.
type armed struct {
	s *swap
	v provision
}

type drainedService struct{ set *drainedSet }

var _ launch.Drained = drainedService{}

func (d drainedService) Register(c *kernel.Context, key kernel.AnyKey, fn launch.DrainedFunc) error {
	if key == nil || key.Name() == "" {
		return errors.New("drained: no key")
	}
	if fn == nil {
		return fmt.Errorf("drained: nil Drained() for key %q", key.Name())
	}
	if c == nil {
		return fmt.Errorf("drained: key %q has no caller context", key.Name())
	}
	entry, ok := kernel.EntryOf(c)
	if !ok {
		return fmt.Errorf("drained: key %q has no caller entry", key.Name())
	}
	id, ok := d.set.cat.provides(entry, key)
	if !ok {
		return fmt.Errorf("drained: key %q is not provided by the caller %q", key.Name(), id)
	}
	if d.set.durable[key.Name()] == "" {
		return fmt.Errorf("drained: key %q, which %q provides, is of no durable-class definition that the distribution serves", key.Name(), id)
	}
	return c.Effect("drained "+key.Name(), func() (kernel.Disposer, error) {
		d.set.mu.Lock()
		defer d.set.mu.Unlock()
		k := drainedID{drainedKey{entry: entry, key: key.Name()}, c.Std()}
		if _, dup := d.set.reg[k]; dup {
			return nil, fmt.Errorf("drained: key %q is registered already for %q", key.Name(), id)
		}
		d.set.reg[k] = fn
		return func(ctx context.Context) error {
			d.set.leave(ctx, k, fn)
			return nil
		}, nil
	})
}

// Inventory lists the key names registered now, sorted and without repeats.
func (d drainedService) Inventory() []string {
	d.set.mu.Lock()
	defer d.set.mu.Unlock()
	seen := map[string]bool{}
	for k := range d.set.reg {
		seen[k.key] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

// availabilityView is the availabilityRecheck service: Recheck accepts a key that
// the caller's Provides holds and notifies it on the root (ADR-064 decision 3).
type availabilityView struct {
	root   *kernel.Root
	cat    *catalog
	waits  *waits
	caller *kernel.Context
}

var _ launch.AvailabilityRecheck = availabilityView{}

func (v availabilityView) Withheld(why map[string]string) error {
	if v.root.Context().Std().Err() != nil {
		return kernel.ErrInactive
	}
	entry, _ := kernel.EntryOf(v.caller)
	id := v.cat.byEntry[entry]
	v.waits.mu.Lock()
	defer v.waits.mu.Unlock()
	if !maps.Equal(v.waits.withheld[id], why) {
		v.waits.withheld[id] = maps.Clone(why)
		ping(v.waits.changed)
	}
	return nil
}

func (v availabilityView) Recheck(key kernel.AnyKey) error {
	if v.root.Context().Std().Err() != nil {
		return kernel.ErrInactive
	}
	if key == nil || key.Name() == "" {
		return errors.New("availabilityRecheck: no key")
	}
	entry, ok := kernel.EntryOf(v.caller)
	if !ok {
		return fmt.Errorf("availabilityRecheck: key %q has no caller entry", key.Name())
	}
	id, ok := v.cat.provides(entry, key)
	if !ok {
		return fmt.Errorf("availabilityRecheck: key %q is not provided by the caller %q", key.Name(), id)
	}
	return v.root.Notify(v.root.Context().Std(), key)
}

// logTee is the handler of the built-in logger. A record goes to the launcher's own handler,
// which it embeds, and to the one that is attached to logTap, if any, which gets the
// attributes and the groups of the logger with the record.
type logTee struct {
	slog.Handler
	tap  *atomic.Pointer[slog.Handler]
	with []func(slog.Handler) slog.Handler
}

func (h logTee) Handle(ctx context.Context, r slog.Record) error {
	err := h.Handler.Handle(ctx, r)
	if p := h.tap.Load(); p != nil {
		to := *p
		for _, with := range h.with {
			to = with(to)
		}
		err = errors.Join(err, to.Handle(ctx, r))
	}
	return err
}

func (h logTee) and(with func(slog.Handler) slog.Handler) slog.Handler {
	return logTee{with(h.Handler), h.tap, append(slices.Clip(h.with), with)}
}

func (h logTee) WithAttrs(as []slog.Attr) slog.Handler {
	return h.and(func(to slog.Handler) slog.Handler { return to.WithAttrs(as) })
}

func (h logTee) WithGroup(name string) slog.Handler {
	return h.and(func(to slog.Handler) slog.Handler { return to.WithGroup(name) })
}

// logTap is the logTap service: the handler that logTee passes each record on to.
type logTap struct{ tap *atomic.Pointer[slog.Handler] }

var _ launch.LogTap = logTap{}

func (l logTap) Attach(c *kernel.Context, h slog.Handler) error {
	return c.Effect("log tap", func() (kernel.Disposer, error) {
		if !l.tap.CompareAndSwap(nil, &h) {
			return nil, errors.New("logTap: a handler is attached already")
		}
		return func(context.Context) error { l.tap.Store(nil); return nil }, nil
	})
}
