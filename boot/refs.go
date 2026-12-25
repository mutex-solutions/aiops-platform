// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// References of the scheme secret (ADR-064 decision 38). config-refs resolves one through
// the resolver that a row registers, and gets no row beside a config, so the launcher puts
// the row into each such reference that it leaves in a tree, the one that the loader mounts
// and the one that the dry run checks alike. It also decides here, from the composition
// alone, whether the row waits for a resolver or fails at once.

// configRefsResolvers names the registry of config-refs that the row of the resolver needs
// (sdk/def/configrefs/v0). boot names the key, as it names the other two.
const configRefsResolvers = "configRefsResolvers"

// holdsSecret reports whether the config of r holds a reference of the scheme secret.
func holdsSecret(r ComposedRow) bool {
	return slices.ContainsFunc(r.Refs, func(u RefUse) bool { return u.Ref.Scheme == RefSecret })
}

// withStamp returns a copy of v with s in each secret reference.
func withStamp(v Value, s refStamp) Value {
	switch v.Kind {
	case KindRef:
		if v.Ref.Scheme == RefSecret {
			v.stamp = s
		}
	case KindList:
		v.List = slices.Clone(v.List)
		for i, x := range v.List {
			v.List[i] = withStamp(x, s)
		}
	case KindMap:
		v.Map = slices.Clone(v.Map)
		for i, f := range v.Map {
			v.Map[i].Value = withStamp(f.Value, s)
		}
	}
	return v
}

// stampOf returns the stamp of the secret references of v, which all have the same, and
// the zero stamp where v holds none.
func stampOf(v Value) refStamp {
	for _, x := range v.List {
		if s := stampOf(x); s != (refStamp{}) {
			return s
		}
	}
	for _, f := range v.Map {
		if s := stampOf(f.Value); s != (refStamp{}) {
			return s
		}
	}
	return v.stamp
}

// secretRefusals returns why the secret references of each active row of c, and of each row of
// tenant scope, fail at once, for the rows of which they do: g, the graph of c in the roles
// of the process, holds no active row that needs configRefsResolvers, or the row is one
// that such a row needs, or that row itself, and would wait for itself. A row whose schema the leader makes waits for
// the leader too, though no key says so, and the leader for what it needs: a site whose
// schemas are all made would run without that, until one gets a new version. A row that is
// not in it waits, as does one that is not active.
func secretRefusals(c Composition, g Graph) map[string]string {
	needs, via := map[string][]string{}, map[string]string{}
	for _, e := range g.Edges {
		needs[e.From] = append(needs[e.From], e.To)
	}
	plugin := map[string]ModuleEntry{}
	for _, r := range c.Rows {
		plugin[r.ID] = g.mods[r.Plugin]
	}
	leads := slices.DeleteFunc(slices.Clone(g.Active), func(id string) bool {
		return !inSet(launch.ModuleSchemasKey.Name(), plugin[id].Needs...) // which the leader alone may need
	})
	made := func(id string) bool {
		return slices.ContainsFunc(plugin[id].Durable.Entries, func(e any) bool {
			m, _ := e.(map[string]any)
			return m["kind"] == "schema" || m["kind"] == "definitionOwned"
		})
	}
	// via holds each row that a resolver needs at any depth, with the row that needs it on
	// the shortest way, "" for the row of the resolver.
	var queue []string
	for _, id := range g.Active {
		if inSet(configRefsResolvers, g.needs[id]...) {
			via[id] = ""
			queue = append(queue, id)
		}
	}
	none, step := len(queue) == 0, map[string]string{}
	for ; len(queue) > 0; queue = queue[1:] {
		reach := func(ids []string, how string) {
			for _, to := range ids {
				if _, seen := via[to]; !seen {
					via[to], step[to] = queue[0], queue[0]+" "+how+" "+to
					queue = append(queue, to)
				}
			}
		}
		reach(needs[queue[0]], "needs")
		if made(queue[0]) {
			reach(leads, "gets its schema from")
		}
	}
	out := map[string]string{}
	for _, r := range c.Rows {
		from, inNeeds := via[r.ID]
		switch {
		case !holdsSecret(r) || !inSet(r.ID, g.Active...) && !inSet(r.ID, g.Scoped...):
		case none:
			out[r.ID] = "no resolver of `secret` is composed"
		case inNeeds && from == "":
			out[r.ID] = fmt.Sprintf("cycle: %s registers the resolver that the reference would wait for", r.ID)
		case inNeeds:
			var way []string
			for id := r.ID; via[id] != ""; id = via[id] {
				way = append(way, step[id])
			}
			slices.Reverse(way)
			out[r.ID] = "cycle: " + strings.Join(way, ", ") + ", which the reference would wait for"
		}
	}
	return out
}

// stampRefs returns c with the row in each of its secret references: the module-table entry
// of the code that runs it, which for a locked remote plugin is the proxy's; the origin
// that the loader writes into its scope, that of the row at the top of its groups; and why
// it fails at once, if it does. mods and g are those that the gate and the graph of c read.
func (p *profileContext) stampRefs(c Composition, mods ModuleTable, g Graph) Composition {
	refusals, origins := secretRefusals(c, g), map[string]string{}
	c.Rows = slices.Clone(c.Rows)
	for i, r := range c.Rows { // parents before their children
		origins[r.ID] = origins[r.Parent]
		if r.Parent == "" {
			origins[r.ID] = installedBundle(r)
		}
		if holdsSecret(r) {
			code := r.Plugin
			if runs := mods[code].Runs; runs != "" {
				code = runs
			}
			c.Rows[i].Config = withStamp(r.Config, refStamp{p.cat.entryByID[code], origins[r.ID], refusals[r.ID]})
		}
	}
	return c
}

// rowIntercept is the intercept of a row as the loader mounts it: its own and, for one with
// a secret reference, what tells config-refs whether it waits for the resolver, in place of
// anything that a layer wrote there.
func rowIntercept(r ComposedRow) map[string]any {
	out := plainFields(r.Intercept)
	if !holdsSecret(r) {
		return out
	}
	delete(out, configRefsReady)
	if stampOf(r.Config).refused == "" {
		wait := map[string]any{configRefsReady: map[string]any{"secret": true}}
		maps.Copy(wait, out)
		return wait
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// lifted returns old, the row that runs, with the references of nw where the generation
// brings the resolver that old failed for the lack of. The verdict of the launcher alone is
// then no change that admission checks: no resolver is ACTIVE before the generation is
// applied. The opposite, a row whose reference would fail in the new generation, stays one.
func lifted(old, nw Row) Row {
	if s := stampOf(nw.Config); stampOf(old.Config).refused != "" && s.refused == "" {
		old.Config = withStamp(old.Config, s)
	}
	return old
}

// waitsForSecrets returns, by row of rows, that the row waits for the resolver of its secret
// references, while no row that needs the registry is ACTIVE. All its keys have a provider
// then, so nothing else says why it is PENDING.
func (p *profileContext) waitsForSecrets(rows []composition.Row) map[string]string {
	out := map[string]string{}
	if slices.ContainsFunc(rows, func(r composition.Row) bool {
		return r.State == kernel.Active && inSet(configRefsResolvers, p.mods[r.Plugin].Needs...)
	}) {
		return out
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, r := range p.committed.Rows {
		if holdsSecret(r) && stampOf(r.Config).refused == "" {
			out[r.ID] = "the resolver of `secret`"
		}
	}
	return out
}
