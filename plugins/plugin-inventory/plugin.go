// SPDX-License-Identifier: Apache-2.0

// Package inventory is the provider of pluginInventory and of health (03-c3-kernel.md:70):
// what each row is, waits for and says of itself, computed at each read from the loader's
// composition, the module table and the committed composition, so the result of a reload is
// read from it. All that it needs is of the root and of the loader, so it is in the restart
// closure of no row and outlives each one it reports on.
//
// It only reads. profileContext tells it the inject and the isolate of a row and why one
// waits for the durable leader, and registry the error of a fiber that failed; both are
// consumer-bound, and internal/status, whose events it counts, is sealed (ADR-059, the
// addition of 2026-12-23).
package inventory

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/plugin-inventory"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(composition.Key), kernel.Need(launch.CatalogKey), kernel.Need(launch.ProfileContextKey),
		kernel.Need(kernel.RegistryKey)},
	Provides: []kernel.AnyKey{plugininventory.Key, health.Key},
	Hooks:    []kernel.HookUse{kernel.InternalStatus.Use(kernel.DefaultStage)},
	Apply: func(c *kernel.Context, _ *Config) error {
		r := &row{act: c, rows: composition.Key.Of(c), cat: launch.CatalogKey.Of(c), pc: launch.ProfileContextKey.Of(c),
			failed: failures(c), seen: map[uint64]uint64{}}
		kernel.InternalStatus.On(c, kernel.DefaultStage, func(_ context.Context, e kernel.LedgerEvent) (any, error) {
			r.status(e)
			return nil, nil
		})
		if err := health.Key.Provide(c, r.probes.Serve(c)); err != nil {
			return err
		}
		return plugininventory.Key.Provide(c, inventory{r})
	},
})

type row struct {
	act    *kernel.Context
	rows   composition.Reader
	cat    launch.Catalog
	pc     launch.ProfileContext
	failed func(ctx context.Context, fiber uint64) string

	probes health.Table

	mu   sync.Mutex
	seen map[uint64]uint64 // how often a fiber became ACTIVE, by its id
}

// failures returns what reads the error of a fiber that is FAILED. It is there at once; the
// bound is for a fiber that somebody restarts at this moment, which has none any more.
func failures(c *kernel.Context) func(context.Context, uint64) string {
	fibers := kernel.RegistryKey.Of(c)
	return func(ctx context.Context, id uint64) string {
		f, ok := fibers.Fiber(id)
		if !ok {
			return ""
		}
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if err := f.Await(ctx); err != nil && ctx.Err() == nil {
			return err.Error()
		}
		return ""
	}
}

// status counts the activations of every fiber, since an event may come before the loader
// lists the fiber. A fiber that is first heard of as it leaves ACTIVE was activated before
// this row listened. After an overflow the count is what was heard: the events are lost.
func (r *row) status(e kernel.LedgerEvent) {
	if e.Kind != "state" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n, heard := r.seen[e.Fiber]
	switch {
	case e.State == kernel.Disposed:
		delete(r.seen, e.Fiber)
	case e.State == kernel.Active:
		r.seen[e.Fiber] = n + 1
	case !heard && e.From == kernel.Active:
		r.seen[e.Fiber] = 1
	}
}

// activations is the count of a fiber in st: one that is ACTIVE and was never heard of was
// activated before this row listened.
func (r *row) activations(fiber uint64, st kernel.State) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n := r.seen[fiber]; n > 0 || st != kernel.Active {
		return n
	}
	return 1
}

// given reports whether the launcher, the kernel or the loader serves key, which no row
// provides and none waits for.
func given(key string) bool {
	return slices.ContainsFunc([]kernel.AnyKey{launch.ProfileContextKey, launch.CatalogKey, launch.CmdlineKey, launch.ReadyKey,
		launch.KillSwitchesKey, launch.AppExitKey, launch.RemoteHandshakeKey, launch.SidecarsRecheckKey, launch.ModuleTableKey,
		launch.ModuleSchemasKey, launch.DrainedKey, launch.AvailabilityRecheckKey, kernel.ReflectKey, kernel.RegistryKey,
		kernel.HooksKey, kernel.LoggerKey, composition.Key, loader.Key}, func(k kernel.AnyKey) bool { return k.Name() == key })
}

// served is a key in the realm of a row, "" for the root realm.
type served struct{ key, realm string }

// view is one read of the tree with what explains it.
type view struct {
	specs   map[string]launch.Row // of the committed composition: the inject and the isolate
	entries map[string]launch.CatalogEntry
	inproc  map[string]bool // the plugins of the module table; an entry of no other is remote
	served  map[served]bool // by an ACTIVE row
	states  map[string]kernel.State
	waits   map[string]string
}

// realm is the realm of key at the row id: that of the nearest row, itself or a group above
// it, that isolates the key (00-decisions.md:475).
func (v *view) realm(id, key string) string {
	for id != "" {
		if slices.Contains(v.specs[id].Isolate, key) {
			return id
		}
		id = v.specs[id].Parent
	}
	return ""
}

func (r *row) look(mounted []composition.Row) *view {
	v := &view{specs: map[string]launch.Row{}, entries: map[string]launch.CatalogEntry{}, inproc: map[string]bool{},
		served: map[served]bool{}, states: map[string]kernel.State{}, waits: r.pc.Waits()}
	for _, s := range r.pc.Committed().Rows {
		v.specs[s.ID] = s
	}
	for _, e := range r.cat.Entries() {
		v.entries[e.ID], v.inproc[e.ID] = e, true
	}
	for _, m := range mounted {
		v.states[m.ID] = m.State
		if _, ok := v.entries[m.Plugin]; !ok {
			if e, ok := r.cat.Lookup(m.Plugin); ok {
				v.entries[m.Plugin] = e
			}
		}
		if m.State == kernel.Active {
			for _, k := range v.entries[m.Plugin].Provides {
				v.served[served{k, v.realm(m.ID, k)}] = true
			}
		}
	}
	return v
}

// waitsFor are the keys that the row m needs and nobody serves to it, those of its plugin and
// those of its own inject. A row that a generation adds has no inject here until the
// generation is committed.
func (v *view) waitsFor(m composition.Row) (needs int, unmet []string) {
	keys := slices.DeleteFunc(slices.Concat(v.entries[m.Plugin].Needs, v.specs[m.ID].Inject), given)
	slices.Sort(keys)
	for _, k := range slices.Compact(keys) {
		if !v.served[served{k, v.realm(m.ID, k)}] {
			unmet = append(unmet, k)
		}
	}
	return len(keys), unmet
}

// list describes each mounted row. The process scope is the one that the loader mounts.
func (r *row) list(ctx context.Context) ([]plugininventory.Row, error) {
	readings, err := r.probes.Read(ctx)
	if err != nil {
		return nil, err
	}
	worst := map[string]health.Status{}
	for _, p := range readings {
		worst[p.Row] = health.Worse(worst[p.Row], p.Status)
	}
	var out []plugininventory.Row
	mounted := r.rows.Mounted(composition.ScopeProcess)
	v := r.look(mounted)
	for _, m := range mounted {
		e, known := v.entries[m.Plugin]
		row := plugininventory.Row{ID: m.ID, Plugin: m.Plugin, Version: e.Version, Origin: m.Origin,
			Signer: r.cat.Signer(cmp.Or(m.Origin, m.Plugin)), Scope: composition.ScopeProcess, State: m.State, Fiber: m.Fiber,
			Activations: r.activations(m.Fiber, m.State), Health: worst[m.ID], Effects: m.Registrations}
		if known {
			row.Runtime = plugininventory.RuntimeRemote
			if v.inproc[m.Plugin] {
				row.Runtime = plugininventory.RuntimeInproc
			}
		}
		needs := 0
		if m.State != kernel.Active {
			needs, row.WaitsFor = v.waitsFor(m)
		}
		switch group := v.states[m.Parent]; {
		case m.State == kernel.Failed:
			row.Reason = r.failed(ctx, m.Fiber)
		case m.State != kernel.Pending && m.State != kernel.Active:
		case v.waits[m.ID] != "":
			row.Reason = v.waits[m.ID]
		case m.State == kernel.Active:
		case m.Parent != "" && group != kernel.Active:
			row.Reason = fmt.Sprintf("its group %s is %s", m.Parent, group)
		case needs > 0 && len(row.WaitsFor) == 0:
			row.Reason = "each key that it needs has an ACTIVE provider, and one of them does not admit the row yet"
		}
		out = append(out, row)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

type inventory struct{ r *row }

func (v inventory) List(ctx context.Context) ([]plugininventory.Row, error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	return v.r.list(ctx)
}

func (v inventory) Inspect(ctx context.Context, id string) (plugininventory.Row, error) {
	rows, err := v.List(ctx)
	if err != nil {
		return plugininventory.Row{}, err
	}
	i := slices.IndexFunc(rows, func(r plugininventory.Row) bool { return r.ID == id })
	if i < 0 {
		return plugininventory.Row{}, fmt.Errorf("%w: %q", plugininventory.ErrNotFound, id)
	}
	return rows[i], nil
}
