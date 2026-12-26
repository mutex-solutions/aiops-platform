// SPDX-License-Identifier: Apache-2.0

package trees

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// groupOf is the id of the group that holds the copies of a tenant whose rows have origin: the
// loader keeps the scope of an artifact on its group. No row has an id with an "@", so no copy
// has the id of one either.
func groupOf(tenant, origin string) string {
	if origin == "" {
		return "@" + tenant
	}
	return "@" + tenant + "/@" + origin
}

// wanted lists the entries of the tree of h, each group before what it holds: a copy of each
// row that the loader records as one of tenant scope and that is enabled for the tenant. Where the
// directory cannot say so of a row, err tells, and the copy is wanted if the tree has it, or had it
// before the operation that runs: what stands stays, and nothing comes that the tenant may have off.
func (r *row) wanted(ctx context.Context, h tenants.Handle) (_ []loader.EntrySpec, err error) {
	groups, seen := map[string]*loader.EntrySpec{}, map[string]bool{}
	var order []string
	var copies []loader.EntrySpec
	for _, id := range r.composed() {
		e, ok := r.loader.Locate(id)
		if !ok || seen[id] || e.Mount != loader.Scoped {
			continue
		}
		on, failed := r.dir.Switch(tenants.With(ctx, h), id)
		if failed != nil && !errors.Is(failed, tenants.ErrNotFound) {
			on, err = r.had("@"+h.Tenant()+"/"+id), fmt.Errorf("whether the row %q is enabled: %w", id, failed)
		}
		if !on {
			continue
		}
		seen[id] = true
		s := e.Spec
		inject, origin := s.Inject, s.Origin
		for p := s.Parent; p != ""; { // a group holds its rows back until it has what it injects
			g, ok := r.loader.Locate(p)
			if !ok {
				break
			}
			inject, origin, p = slices.Concat(inject, g.Spec.Inject), g.Spec.Origin, g.Spec.Parent
		}
		// A bound view is made of the process view of the row that asks, so the copy needs that key
		// as well. Its provider then answers for the copy as for any row, such as sql for a schema
		// that is behind, and the kernel asks it again when the provider says so.
		ce, _ := r.cat.Lookup(s.Plugin)
		for _, k := range ce.Needs {
			if slices.ContainsFunc(bound(), func(b kernel.AnyKey) bool { return b.Name() == k }) {
				inject = append(inject, strings.TrimSuffix(k, ".Bound"))
			}
		}
		slices.Sort(inject)
		group := groupOf(h.Tenant(), origin)
		if groups[group] == nil {
			groups[group] = &loader.EntrySpec{ID: group, Plugin: loader.GroupPlugin, Enabled: true, Origin: origin}
			order = append(order, group)
		}
		groups[group].Roles = slices.Concat(groups[group].Roles, s.Roles) // each has the role of the process
		copies = append(copies, loader.EntrySpec{ID: "@" + h.Tenant() + "/" + id, Parent: group, Plugin: s.Plugin, Config: ofTenant(s.Config, h),
			Enabled: true, Roles: s.Roles, Inject: slices.Compact(inject), Isolate: s.Isolate, Intercept: s.Intercept, Revision: s.Revision})
	}
	out := make([]loader.EntrySpec, 0, len(order)+len(copies))
	for _, id := range order {
		slices.Sort(groups[id].Roles)
		groups[id].Roles = slices.Compact(groups[id].Roles)
		out = append(out, *groups[id])
	}
	return append(out, copies...), err
}

// had reports whether the loader has the copy, or had it when the operation that runs began.
func (r *row) had(id string) bool {
	_, there := r.loader.Locate(id)
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	if r.m.op != nil && !there {
		_, there = r.m.op.before[id]
	}
	return there
}

// composed lists the ids of the rows of the committed composition and, while an operation runs,
// of the one that it brings.
func (r *row) composed() (ids []string) {
	g, _ := r.rows.Committed(composition.ScopeProcess)
	for _, row := range slices.Concat(g.Rows, g.Unmounted) {
		ids = append(ids, row.ID)
	}
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	if r.m.op != nil {
		ids = append(ids, r.m.op.ids...)
	}
	return ids
}

// ofTenant returns the config of a copy: each secret reference in it is one to the secret of
// the tenant (ADR-065 decision 18).
func ofTenant(v any, h tenants.Handle) any {
	switch x := v.(type) {
	case launch.Ref:
		if x.Scheme == "secret" {
			x.Tenant = h
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = ofTenant(e, h)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = ofTenant(e, h)
		}
		return out
	}
	return v
}

// present lists the entries of the tree of the tenant that the loader holds, parents first.
func (r *row) present(tenant string) (ids []string) {
	for _, row := range r.rows.Mounted(composition.ScopeProcess) {
		if row.ID == "@"+tenant || strings.HasPrefix(row.ID, "@"+tenant+"/") {
			ids = append(ids, row.ID)
		}
	}
	return ids
}

// copies brings the entries of the tree t to what they are to be, in one plan of the loader.
// An entry that stays gets its spec again, which mounts one whose fiber went with an earlier
// tree and changes nothing else.
func (r *row) copies(ctx context.Context, t *tree) error {
	want, unread := r.wanted(ctx, t.h)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ops, rest []loader.Op
	stays := map[string]bool{}
	for _, s := range want {
		kind := loader.OpCreate
		if e, ok := r.loader.Locate(s.ID); ok && e.Spec.Parent == s.Parent {
			kind, stays[s.ID] = loader.OpUpdate, true
		}
		rest = append(rest, loader.Op{Kind: kind, Entry: s})
	}
	for _, id := range slices.Backward(r.present(t.h.Tenant())) {
		if !stays[id] {
			ops = append(ops, loader.Op{Kind: loader.OpRemove, Entry: loader.EntrySpec{ID: id}})
		}
	}
	return errors.Join(r.apply(ctx, append(ops, rest...)), unread)
}

// drop removes the entries of the tree of a tenant.
func (r *row) drop(ctx context.Context, tenant string) error {
	var ops []loader.Op
	for _, id := range slices.Backward(r.present(tenant)) {
		ops = append(ops, loader.Op{Kind: loader.OpRemove, Entry: loader.EntrySpec{ID: id}})
	}
	return r.apply(ctx, ops)
}

// sweep removes the entries of the tenants that left while no activation of the row was there:
// the end of the row leaves its entries, with no fiber, since it cannot wait for the loader.
func (r *row) sweep(ctx context.Context, tenants []string) error {
	var ops []loader.Op
	for _, row := range r.rows.Mounted(composition.ScopeProcess) {
		if row.Plugin == loader.GroupPlugin && strings.HasPrefix(row.ID, "@") && !slices.ContainsFunc(tenants, func(t string) bool { return row.ID == groupOf(t, row.Origin) }) {
			ops = append(ops, loader.Op{Kind: loader.OpRemove, Entry: loader.EntrySpec{ID: row.ID}})
		}
	}
	return r.apply(ctx, ops)
}

func (r *row) apply(ctx context.Context, ops []loader.Op) error {
	if len(ops) == 0 {
		return nil
	}
	_, err := r.loader.Apply(ctx, ops)
	return err
}

// settle returns the state of each entry once two readings agree, as reload reads the rows of
// the process: all at once, so that each is read when it settles, whatever another takes. One
// that was read FAILED stays so, whatever a retry made of it since.
func (r *row) settle(ctx context.Context, ids []string) (map[string]kernel.State, error) {
	var last []kernel.State
	failed := make([]bool, len(ids))
	for {
		now := make([]kernel.State, len(ids))
		var reads sync.WaitGroup
		for i, id := range ids {
			reads.Add(1)
			if !r.track("tenant trees settle", func(context.Context) {
				defer reads.Done()
				if st, err := r.loader.Await(ctx, id); err == nil {
					now[i] = st
				}
			}) {
				reads.Done()
			}
		}
		reads.Wait()
		if err := cmp.Or(ctx.Err(), r.c.Std().Err()); err != nil {
			return nil, err
		}
		for i := range now {
			if failed[i] = failed[i] || now[i] == kernel.Failed; failed[i] {
				now[i] = kernel.Failed
			}
		}
		if slices.Equal(now, last) || len(ids) == 0 {
			break
		}
		last = now
	}
	out := make(map[string]kernel.State, len(ids))
	for i, id := range ids {
		out[id] = last[i]
	}
	return out, nil
}
