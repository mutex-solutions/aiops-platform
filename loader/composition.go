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
// another role, Scoped) is not part of what runs and is listed apart, in Unmounted.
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
	g := composition.Generation{Scope: scope, Uncomposed: slices.Clone(committed.Uncomposed)}
	on, kept, lit, origins := map[string]bool{"": true}, map[string]bool{"": true}, map[string]bool{"": true}, map[string]string{} // kept: on, but for the denials; lit: on, but for the roles
	for _, s := range committed.Rows {
		origin := s.Origin
		if s.Parent != "" {
			origin = origins[s.Parent]
		}
		origins[s.ID] = origin
		kept[s.ID] = kept[s.Parent] && (s.Enabled || s.Denied) && (r.t.role == launch.RoleAll || slices.Contains(s.Roles, r.t.role))
		on[s.ID], lit[s.ID] = on[s.Parent] && kept[s.ID] && s.Enabled, lit[s.Parent] && s.Enabled && len(s.Roles) > 0
		row := byID[s.ID]
		if !on[s.ID] || s.Scoped || row.ID != s.ID || row.Plugin != s.Plugin || row.Parent != s.Parent || row.Origin != origin {
			row = composition.Row{ID: s.ID, Plugin: s.Plugin, Parent: s.Parent, Origin: origin, State: kernel.Pending,
				Scoped: kept[s.ID] && s.Scoped, Denied: kept[s.ID] && !on[s.ID], Elsewhere: lit[s.ID] && !on[s.ID]}
			r.hooks(&row)
		}
		if s.Hooks != nil { // what the manifest says holds for a value that was not built too
			row.Hooks = s.Hooks
		}
		row.Registers, row.Revision, row.Config = s.Registers, s.Revision, composition.GroupConfig(s.Plugin, s.Config)
		if on[s.ID] && !s.Scoped {
			g.Rows = append(g.Rows, row)
		} else {
			g.Unmounted = append(g.Unmounted, row)
		}
	}
	for _, id := range committed.Lost {
		g.Unmounted = append(g.Unmounted, composition.Row{ID: id, State: kernel.Pending, Denied: true})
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
			rows = append(rows, held{composition.Row{ID: s.ID, Plugin: s.Plugin, Parent: s.Parent, Origin: origin, State: kernel.Pending, Revision: s.Revision}, e.fiber})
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
	return slices.DeleteFunc(g.Rows, func(row composition.Row) bool { return !slices.Contains(row.Hooks, hook) })
}
