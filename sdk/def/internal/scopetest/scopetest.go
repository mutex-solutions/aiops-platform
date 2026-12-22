// SPDX-License-Identifier: Apache-2.0

// Package scopetest mounts the consumers of a key in the scopes that a site has, for the
// suites of the definitions whose namespaces are keyed by the scope of a row: a plugin of
// its own, or a row of an instantiable plugin under the group of an installed artifact
// (ADR-064 decisions 3 and 26). It imports the standard library, sdk/kernel and
// definitions only.
package scopetest

import (
	"context"
	"slices"
	"sync"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Scopes mounts rows on one root and knows the plugin of each entry it mounted.
type Scopes struct {
	t    *testing.T
	host *kernel.Context // of the fiber that provides loader.Key

	mu   sync.Mutex
	rows map[kernel.Entry]launch.ModuleInfo
}

// New provides loader.Key on root, whose provider alone may write loader.OriginScope. The
// provided loader has no tree: a call of it panics.
func New(t *testing.T, root *kernel.Root) *Scopes {
	t.Helper()
	s := &Scopes{t: t, rows: map[kernel.Entry]launch.ModuleInfo{}}
	s.active(root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/scopes", Provides: []kernel.AnyKey{loader.Key},
		Apply: func(c *kernel.Context, _ any) error {
			s.host = c
			return loader.Key.Provide(c, struct{ loader.Loader }{})
		}}), nil))
	return s
}

// Mount mounts plugin as the loader mounts a row: under the scope of the artifact origin,
// or of the plugin itself when origin is "". It returns the context of the row and what k
// resolved to there, which the row needs beside what plugin declares. Two mounts of one
// plugin value are two rows of one plugin.
func Mount[T any](s *Scopes, k kernel.Key[T], plugin kernel.Plugin, origin string) (*kernel.Context, T) {
	s.t.Helper()
	s.Entry(plugin)
	parent := s.host
	if origin != "" {
		scoped, err := loader.OriginScope.With(s.host, origin)
		if err != nil {
			s.t.Fatal(err)
		}
		parent = scoped
	}
	var c *kernel.Context
	var v T
	apply := plugin.Apply
	plugin.Inject = append(slices.Clone(plugin.Inject), kernel.Need(k))
	plugin.Apply = func(cc *kernel.Context, cfg any) error {
		c, v = cc, k.Of(cc)
		if apply == nil {
			return nil
		}
		return apply(cc, cfg)
	}
	s.active(parent.Plugin(plugin, nil))
	return c, v
}

// Entry returns the entry of the defined value plugin and adds it to the table. A provider
// may ask the table for a row before the Apply of the row runs, as sql does in its
// availability check, so the entry is read from a probe that runs nothing of the plugin.
func (s *Scopes) Entry(plugin kernel.Plugin) kernel.Entry {
	s.t.Helper()
	info := launch.ModuleInfo{ID: plugin.ID}
	for _, d := range plugin.Inject {
		info.Inject = append(info.Inject, d.Key().Name())
	}
	for _, k := range plugin.Provides {
		info.Provides = append(info.Provides, k.Name())
	}
	var entry kernel.Entry
	plugin.Inject, plugin.Provides, plugin.Hooks, plugin.Decode = nil, nil, nil, nil
	plugin.Apply = func(c *kernel.Context, _ any) error { entry, _ = kernel.EntryOf(c); return nil }
	f := s.host.Plugin(plugin, nil)
	s.active(f)
	if err := f.Dispose(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	if err := f.Await(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	if host, _ := kernel.EntryOf(s.host); entry == host {
		s.t.Fatalf("scopetest: plugin %q is no value of kernel.Define, so it has no entry of its own", plugin.ID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[entry] = info
	return entry
}

// Table answers launch.ModuleTable.Lookup for the entries that Mount and Entry saw: the id
// of the plugin, and as its scope the origin when it is set. Every other entry is the one
// of the provider under test, the plugin own, which provides the named keys.
func (s *Scopes) Table(own string, provides ...string) func(kernel.Entry, string) (launch.ModuleInfo, bool) {
	return func(entry kernel.Entry, origin string) (launch.ModuleInfo, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		info, ok := s.rows[entry]
		if !ok {
			info = launch.ModuleInfo{ID: own, Provides: slices.Clone(provides)}
		}
		if info.Scope = info.ID; origin != "" {
			info.Scope = origin
		}
		return info, entry != kernel.Entry{}
	}
}

func (s *Scopes) active(f *kernel.Fiber) {
	s.t.Helper()
	err := f.Await(context.Background())
	if st, _ := f.State(context.Background()); err != nil || st != kernel.Active {
		s.t.Fatalf("scopetest: a mounted row is %s, %v; want ACTIVE", st, err)
	}
}
