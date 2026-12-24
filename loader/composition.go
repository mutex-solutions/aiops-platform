// SPDX-License-Identifier: Apache-2.0

package loader

import (
	"context"
	"slices"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// reader serves the composition key (03-c3-kernel.md:64): the rows the loader
// mounts, with the live state of each fiber, its declared hooks and its
// registrations (the labels of its effect ledger). The loader holds the process
// scope only, so any other scope has no generation, and it holds no generation
// number or digest (reload commits, 03-c3-kernel.md:382): composition.Generation
// is narrowed to the scope and the rows. A row that is not mounted (disabled, of
// another role) is not part of what runs and is listed apart, in Unmounted.
type reader struct {
	t         *tree
	committed func() launch.Composition
	artifacts kernel.Audience // of def.OriginScope, which the loader alone may build
}

var _ composition.Reader = reader{}

// Committed follows the launcher's membership and order, not the candidate
// the loader is settling. A replaced or removed row has no live fiber until
// restored. Never attribute another plugin's effects to the committed row.
func (r reader) Committed(scope composition.Scope) (composition.Generation, bool) {
	if scope != composition.ScopeProcess {
		return composition.Generation{}, false
	}
	committed := r.committed()
	live := r.Mounted(scope)
	if live == nil {
		return composition.Generation{}, false
	}
	byID := make(map[string]composition.Row, len(live))
	for _, row := range live {
		byID[row.ID] = row
	}
	g := composition.Generation{Scope: scope}
	on, origins := map[string]bool{"": true}, map[string]string{}
	for _, s := range committed.Rows {
		origin := s.Origin
		if s.Parent != "" {
			origin = origins[s.Parent]
		}
		origins[s.ID] = origin
		on[s.ID] = on[s.Parent] && s.Enabled && (r.t.role == launch.RoleAll || slices.Contains(s.Roles, r.t.role))
		row := byID[s.ID]
		if !on[s.ID] || row.ID != s.ID || row.Plugin != s.Plugin || row.Parent != s.Parent || row.Origin != origin {
			row = composition.Row{ID: s.ID, Plugin: s.Plugin, Parent: s.Parent, Origin: origin, State: kernel.Pending}
			r.hooks(&row)
		}
		if on[s.ID] {
			g.Rows = append(g.Rows, row)
		} else {
			g.Unmounted = append(g.Unmounted, row)
		}
	}
	return g, true
}

func (r reader) Artifacts() kernel.Audience { return r.artifacts }

func (r reader) hooks(row *composition.Row) {
	for _, u := range r.t.held(row.Plugin).Hooks {
		row.Hooks = append(row.Hooks, u.Hook())
	}
}

// Mounted returns the current tree in creation order, including candidates.
func (r reader) Mounted(scope composition.Scope) []composition.Row {
	if scope != composition.ScopeProcess {
		return nil
	}
	t := r.t
	t.mu.Lock()
	if t.lc == nil {
		t.mu.Unlock()
		return nil
	}
	type held struct {
		row composition.Row
		f   *kernel.Fiber
	}
	// Creation order puts every parent before its children. Use the same
	// top-level origin as buildFrom, even before the parent can mount them.
	origins := make(map[string]string, len(t.order))
	var rows []held
	for _, id := range t.order {
		if e := t.entries[id]; t.mount(e) == def.Mounted {
			s := e.spec
			origin := s.Origin
			if s.Parent != "" {
				origin = origins[s.Parent]
			}
			origins[id] = origin
			rows = append(rows, held{composition.Row{ID: s.ID, Plugin: s.Plugin, Parent: s.Parent, Origin: origin, State: kernel.Pending}, e.fiber})
		}
	}
	t.mu.Unlock()
	out := make([]composition.Row, len(rows))
	for i, h := range rows {
		row := h.row
		r.hooks(&row)
		if h.f != nil {
			ctx := context.Background()
			row.Fiber = h.f.ID()
			row.State, _ = h.f.State(ctx)
			row.Registrations, _ = h.f.Effects(ctx)
		}
		out[i] = row
	}
	return out
}

// Declaring returns the rows of the process scope that declare hook.
func (r reader) Declaring(scope composition.Scope, hook string) []composition.Row {
	g, _ := r.Committed(scope)
	var out []composition.Row
	for _, row := range g.Rows {
		for _, h := range row.Hooks {
			if h == hook {
				out = append(out, row)
				break
			}
		}
	}
	return out
}
