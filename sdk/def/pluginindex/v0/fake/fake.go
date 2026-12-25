// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the pluginindex definition: it answers from the
// indexes that a test lists, by the rules that the definition of operations shares
// (07-c4-plugin-sdk.md §8.2). It imports the standard library, sdk/kernel and sdk/def only.
package fake

import (
	"context"
	"fmt"
	"slices"
	"sync"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginindex "github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake holds the indexes, in the order of trust.yaml.
type Fake struct {
	mu    sync.Mutex
	trust []operations.Index
	has   map[string][]operations.Found // by the name of the index
}

// New returns the fake, which names no index, and the plugin that provides pluginindex.Key.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{has: map[string][]operations.Found{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/plugin-index-fake", Provides: []kernel.AnyKey{pluginindex.Key},
		Apply: func(c *kernel.Context, _ any) error { return pluginindex.Key.Provide(c, view{f, c}) }})
}

// List adds the index name with its patterns in trust.yaml and what it lists: each version of an
// entry, the newest first, and for a renamed entry one Found with no Version.
func (f *Fake) List(name string, ids []string, has ...operations.Found) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.trust = append(f.trust, operations.Index{Name: name, IDs: slices.Clone(ids)})
	f.has[name] = copies(has)
}

// Inventory is empty: a caller of pluginIndex only reads, so it leaves nothing behind
// (ADR-060 decision 12).
func (*Fake) Inventory() []string { return nil }

func copies(fs []operations.Found) []operations.Found {
	out := slices.Clone(fs)
	for i := range out {
		out[i].Runtimes, out[i].Systems = slices.Clone(out[i].Runtimes), slices.Clone(out[i].Systems)
	}
	return out
}

type view struct {
	f   *Fake
	act *kernel.Context
}

// read returns the indexes and what they list, once ctx and the activation allow it.
func (v view) read(ctx context.Context) ([]operations.Index, map[string][]operations.Found, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, nil, fmt.Errorf("pluginindex fake after release: %w", kernel.ErrInactive)
	}
	defer leave()
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	has := map[string][]operations.Found{}
	for name, fs := range v.f.has {
		has[name] = copies(fs)
	}
	return slices.Clone(v.f.trust), has, ctx.Err()
}

func (v view) Resolve(ctx context.Context, id, version, index string) (operations.Found, error) {
	xs, has, err := v.read(ctx)
	if err != nil {
		return operations.Found{}, err
	}
	spec := id
	if version != "" {
		spec += "@" + version
	}
	if got, v, ok := operations.IndexSpec(spec); !ok || got != id || v != version {
		return operations.Found{}, fmt.Errorf("%w: %q at %q names no version of a plugin", operations.ErrUsage, id, version)
	}
	x, err := operations.IndexOf(xs, id, index)
	if err != nil {
		return operations.Found{}, err
	}
	find := func(id string) (operations.Found, bool) {
		i := slices.IndexFunc(has[x.Name], func(f operations.Found) bool { return f.ID == id && (version == "" || f.Version == version) })
		if i < 0 {
			i = slices.IndexFunc(has[x.Name], func(f operations.Found) bool { return f.ID == id && f.RenamedTo != "" })
		}
		if i < 0 {
			return operations.Found{}, false
		}
		return has[x.Name][i], true
	}
	f, ok := find(id)
	if ok && f.Version == "" {
		if f, ok = find(f.RenamedTo); ok {
			f.RenamedFrom = id
		}
	}
	if !ok || f.Version == "" || !x.MayList(f.ID) {
		return operations.Found{}, fmt.Errorf("%w: the index %s lists no %s", operations.ErrRefused, x.Name, spec)
	}
	return f, nil
}

func (v view) Search(ctx context.Context, query string) ([]operations.Found, error) {
	xs, has, err := v.read(ctx)
	if err != nil {
		return nil, err
	}
	if len(xs) == 0 {
		return nil, pluginindex.ErrNoIndex
	}
	var out []operations.Found
	for _, x := range xs {
		last := ""
		for _, f := range has[x.Name] {
			if f.ID != last && x.MayList(f.ID) && f.Matches(query) {
				out = append(out, f)
			}
			last = f.ID
		}
	}
	return out, nil
}
