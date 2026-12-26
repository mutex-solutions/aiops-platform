// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
)

// The required-set audit (00-decisions.md section 6.1; 03-c3-kernel.md:359,
// 361; 08-profiles-roadmap-adrs.md:451-459). "Required" is one concept with
// two sources: the signed distribution manifest, which no layer can remove,
// and required: true on a row, which a layer may add and never remove. The
// set is the keys that must have an ACTIVE provider and the rows named by id.
// A required key or row that is absent, disabled or not ACTIVE stops boot;
// every other row that is not ACTIVE is one grouped warning.
//
// The audit has a static half, run by `aiopsctl profile render` before any
// row mounts (AuditStatic), and a run half over a view of the fiber states
// that the launcher feeds from the kernel later (AuditRequired).

// State is the state of a fiber, in capitals as the failure matrix names it
// (test/failure-matrix/matrix.yaml). boot defines its own so that it does not
// import the kernel.
type State string

// The six fiber states.
const (
	StatePending   State = "PENDING"
	StateLoading   State = "LOADING"
	StateActive    State = "ACTIVE"
	StateFailed    State = "FAILED"
	StateUnloading State = "UNLOADING"
	StateDisposed  State = "DISPOSED"
)

// StateView is a read-only view of the tree: the state of each row and
// whether each key has an ACTIVE provider. A row that is not in Rows has no
// fiber. The run path builds it from the kernel; a test builds it by hand.
type StateView struct {
	Rows      map[string]State
	Providers map[string]bool
	// Held is, by row, what a row that is not ACTIVE waits for beside its keys: the
	// instance that the provider of sidecars holds after a report, with the time of the
	// report (ADR-041 decision 18, "The report"), or why the durable leader did not serve
	// the row (ADR-064 decision 28).
	Held map[string]string
	// Idle is, by row, why an ACTIVE row does not do its work: the durable leader that
	// cannot lead.
	Idle map[string]string
}

// RequiredSet is the required set of one process: the ids of the required
// rows and the keys that need an ACTIVE provider, both sorted.
type RequiredSet struct {
	Rows []string
	Keys []string
}

// RequiredFor computes the required set. A row is required when its own
// required field is set or the distribution manifest names it. The required keys of the
// manifest apply only under the server rule (Composition.Server): aiopsctl turns it off
// and checks the required rows only (ADR-064 decision 35). Neither applies to an agent
// profile (Composition.Agent), whose set is what its layers mark. Where an executor row runs
// in any role, the keys of the way of a write (executorKeys, wayOfAWrite) join those of the manifest, so
// that no profile can write with no ledger. With roles, the
// set applies to the rows that role runs (08-profiles-roadmap-adrs.md:459): a
// required row of another role drops out, and so does a required key whose
// providers in the composition all run in another role. A key with no provider
// row at all stays, and the audit reports it. When a required row of the role holds a
// reference, the launcher adds the config-refs rows that serve the process (refsRows)
// and configRefsReady to the set (ADR-059 decision 18): the row is applied only while
// config-refs is. An active provider of a required key in the root realm counts as a
// required row here (decision 24). That key stays even when every config-refs row runs
// in another role.
func RequiredFor(c Composition, mods ModuleTable, dist DistManifest, roles []Role) RequiredSet {
	in, active := RoleFilter(roles), ActiveRows(c, roles)
	b := builder{rows: make(map[string]ComposedRow, len(c.Rows)), mods: mods, keyReq: map[string]bool{}}
	for _, r := range c.Rows {
		b.rows[r.ID] = r
	}
	if c.Agent {
		dist.RequiredRows, dist.RequiredKeys = nil, nil
	} else if c.Server && runsExecutor(c, mods) {
		dist.RequiredKeys = wayOfAWrite(c, b, dist.RequiredRows, union(dist.RequiredKeys, executorKeys()))
	}
	if c.Server {
		for _, k := range dist.RequiredKeys {
			b.keyReq[k] = true
		}
	}
	rows := map[string]bool{}
	for _, id := range dist.RequiredRows {
		rows[id] = true
	}
	for _, r := range c.Rows {
		if r.Required {
			rows[r.ID] = true
		}
	}
	for _, r := range c.Rows {
		if !in(r.Row) {
			delete(rows, r.ID)
		}
	}
	var want []string
	if c.Server {
		want = dist.RequiredKeys
	}
	refs := slices.ContainsFunc(c.Rows, func(r ComposedRow) bool {
		return len(r.Refs) > 0 && r.Plugin != ConfigRefsID && (rows[r.ID] || active[r.ID] && b.byKey(r.ID))
	})
	if refs {
		want = union(want, []string{configRefsReady})
		for _, id := range refsRows(c, in, active, b) {
			rows[id] = true
		}
	}
	keys := []string{}
	for _, k := range want {
		providers, local := 0, 0
		for _, r := range c.Rows {
			if inSet(k, mods[r.Plugin].Provides...) {
				providers++
				if in(r.Row) {
					local++
				}
			}
		}
		// config-refs serves its own process only, so one of another role never meets
		// the need decision 18 adds.
		if providers == 0 || local > 0 || refs && k == configRefsReady {
			keys = append(keys, k)
		}
	}
	return RequiredSet{Rows: sortedKeys(rows), Keys: keys}
}

// executorKeys returns the keys that a server profile requires with any executor row: the
// ledger, the leases and the dispatcher (08-profiles-roadmap-adrs.md section 1.6). The
// manifest cannot list them, since a release with no executor boots without them.
func executorKeys() []string { return []string{"changes", "credentials", "executors"} }

// wayOfAWrite returns keys with what the providers of the three keys of an executor need, followed
// transitively, as far as the composition provides it from no row that is required already, by its id in
// rows, by its own mark or by a key that is there. Boot
// asks for the three where the manifest does not list them, so what they stand on is required with them, or
// the last clause of gate check 7 would refuse the site for it. It only ever adds. The manifest of a
// release lists all of it. The needs of observability keys and of config-refs are no part, as in a closure.
func wayOfAWrite(c Composition, b builder, rows, keys []string) []string {
	runs := runningRows(c, nil)
	providers := func(k string) (out []string) {
		for _, r := range c.Rows {
			if runs[r.ID] && inSet(k, b.provides(r.ID)...) && b.realm(r.ID, k) == "" {
				out = append(out, r.ID)
			}
		}
		return out
	}
	inside, set := map[string]bool{}, map[string]bool{}
	for _, r := range c.Rows {
		inside[r.ID] = r.Required || inSet(r.ID, rows...)
	}
	for _, k := range keys {
		set[k] = true
		for _, id := range providers(k) {
			inside[id] = true
		}
	}
	for queue := executorKeys(); len(queue) > 0; queue = queue[1:] {
		for _, id := range providers(queue[0]) {
			for _, k := range b.needs(id) {
				from := providers(k)
				if set[k] || b.realm(id, k) != "" || k == configRefsReady || inSet(k, observability()...) || len(from) == 0 || slices.ContainsFunc(from, func(p string) bool { return inside[p] }) {
					continue
				}
				set[k] = true
				queue = append(queue, k)
				for _, p := range from {
					inside[p] = true
				}
			}
		}
	}
	return sortedKeys(set)
}

// runsExecutor says whether a row that contributes to executors runs in any role, in the
// process or in the tree of a tenant.
func runsExecutor(c Composition, mods ModuleTable) bool {
	runs := runningRows(c, nil)
	return slices.ContainsFunc(c.Rows, func(r ComposedRow) bool {
		return runs[r.ID] && slices.Contains(mods[r.Plugin].Registers, "executors")
	})
}

// refsRows returns the config-refs rows that serve the process: active in the roles
// and providing configRefsReady in the root realm. A disabled one, one inside a
// disabled group and one of a private realm do not. With none, it returns every
// config-refs row of the roles, so that the audit names the row that does not serve.
func refsRows(c Composition, in func(Row) bool, active map[string]bool, b builder) []string {
	var serving, all []string
	for _, r := range c.Rows {
		if r.Plugin != ConfigRefsID || !in(r.Row) {
			continue
		}
		all = append(all, r.ID)
		if active[r.ID] && b.realm(r.ID, configRefsReady) == "" {
			serving = append(serving, r.ID)
		}
	}
	if len(serving) == 0 {
		return all
	}
	return serving
}

// observability returns the keys that are never in a closure
// (08-profiles-roadmap-adrs.md:459): they are never a Need.
func observability() []string { return []string{"health", "logger", "metrics", "tracer"} }

// RequiredClosure returns the active rows of the required set and the rows
// they need, followed transitively and sorted: the static closure of its
// needs that the dump prints. Observability keys never enter it.
func RequiredClosure(g Graph, set RequiredSet) []string {
	in := map[string]bool{}
	var queue []string
	add := func(id string) {
		if !in[id] {
			in[id] = true
			queue = append(queue, id)
		}
	}
	for _, id := range set.Rows {
		if inSet(id, g.Active...) {
			add(id)
		}
	}
	for _, p := range g.Providers {
		if inSet(p.Key, set.Keys...) && p.Realm == "" {
			for _, id := range p.Rows {
				add(id)
			}
		}
	}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, e := range g.Edges {
			if e.From == n && !inSet(e.Key, observability()...) {
				add(e.To)
			}
		}
	}
	return sortedKeys(in)
}

// AuditStatic is the static half of the audit: it needs no running fiber.
// Every required row must be present, enabled and active in the selected
// roles; every required key must have a provider among the active rows; and
// the static need closure of the required set must hold no provider outside
// it, which is the last clause of gate check 7 (08-profiles-roadmap-adrs.md:503).
// A provider is inside the required set when its row is required or it provides
// a required key; the edge from a child to its group is not a need, and neither is
// the need of configRefsReady, which RequiredFor adds with config-refs where such a
// provider holds a reference (ADR-059 decision 18; for a provider of a required key,
// decision 24).
func AuditStatic(c Composition, mods ModuleTable, dist DistManifest, g Graph, roles []Role) []StaticError {
	set := RequiredFor(c, mods, dist, roles)
	var errs []StaticError
	for _, id := range set.Rows {
		if inSet(id, g.Active...) {
			continue
		}
		why := "is absent"
		if r, ok := findRow(c, id); ok {
			why = "is disabled, detached by the gate, or inside a group that is"
			if r.Scoped {
				why = "is of tenant scope: it has no fiber in the process, whose readiness waits for each required row (ADR-065 decision 5)"
			}
		}
		errs = append(errs, StaticError{Stage: "required set", Rule: RuleRequiredMissing, Rows: []string{id},
			Msg: fmt.Sprintf("required row %q %s", id, why)})
	}
	for _, k := range set.Keys {
		found := false
		for _, p := range g.Providers {
			found = found || p.Key == k && p.Realm == ""
		}
		if !found {
			errs = append(errs, StaticError{Stage: "required set", Rule: RuleRequiredKey, Keys: []string{k},
				Msg: fmt.Sprintf("required key %q has no provider among the active rows", k)})
		}
	}
	inside := map[string]bool{}
	for _, id := range set.Rows {
		inside[id] = true
	}
	for _, p := range g.Providers {
		if inSet(p.Key, set.Keys...) && p.Realm == "" {
			for _, id := range p.Rows {
				inside[id] = true
			}
		}
	}
	if !c.Server {
		// With the server rule off (aiopsctl) only the required rows are checked;
		// required keys and the closure clause that depends on them do not apply
		// (ADR-064 decision 35).
		return errs
	}
	closure := RequiredClosure(g, set)
	for _, e := range g.Edges {
		if e.Key == "" || e.Key == configRefsReady || inside[e.To] || !inSet(e.From, closure...) || inSet(e.Key, observability()...) {
			continue
		}
		errs = append(errs, StaticError{Stage: "required set", Rule: RuleRequiredClosure, Rows: []string{e.From, e.To}, Keys: []string{e.Key},
			Msg: fmt.Sprintf("row %q is in the static closure of the required set and needs key %q from row %q, which is outside the required set", e.From, e.Key, e.To)})
	}
	return errs
}

func findRow(c Composition, id string) (ComposedRow, bool) {
	for _, r := range c.Rows {
		if r.ID == id {
			return r, true
		}
	}
	return ComposedRow{}, false
}

// AuditRequired is the run half, over the states observed once the tree has
// settled (03-c3-kernel.md:361). Every active required row must be ACTIVE and
// every required key must have an ACTIVE provider: otherwise boot stops. Every
// other active row that is not ACTIVE is named in one grouped warning, with its
// state and the keys it waits for.
func AuditRequired(g Graph, set RequiredSet, v StateView) ([]StaticError, []StaticWarning) {
	var errs []StaticError
	required := map[string]bool{}
	for _, id := range set.Rows {
		required[id] = true
		if inSet(id, g.Active...) && v.Rows[id] != StateActive {
			errs = append(errs, StaticError{Stage: "required set", Rule: RuleRequiredMissing, Rows: []string{id},
				Msg: fmt.Sprintf("required row %q is %s, not ACTIVE%s", id, stateName(v.Rows[id]), waitsFor(g, v, id))})
		}
	}
	for _, k := range set.Keys {
		if !v.Providers[k] {
			errs = append(errs, StaticError{Stage: "required set", Rule: RuleRequiredKey, Keys: []string{k},
				Msg: fmt.Sprintf("required key %q has no ACTIVE provider", k)})
		}
	}
	var rows, parts []string
	keys := map[string]bool{}
	for _, id := range g.Active {
		if required[id] || v.Rows[id] == StateActive {
			continue
		}
		rows = append(rows, id)
		parts = append(parts, fmt.Sprintf("%q is %s%s", id, stateName(v.Rows[id]), waitsFor(g, v, id)))
		for _, k := range g.needs[id] {
			if !v.Providers[k] {
				keys[k] = true
			}
		}
	}
	if len(rows) == 0 {
		return errs, nil
	}
	return errs, []StaticWarning{{Stage: "required set", Rule: RuleNoProvider, Rows: rows, Keys: sortedKeys(keys),
		Msg: fmt.Sprintf("%d rows are not ACTIVE: %s", len(rows), strings.Join(parts, "; "))}}
}

func stateName(s State) string {
	if s == "" {
		return "without a fiber"
	}
	return string(s)
}

// waiting returns the keys of a row that have no ACTIVE provider, sorted, and, for a row
// that is not ACTIVE, what it waits for of v.Held, or its reason of v.Idle.
func waiting(g Graph, v StateView, id string) []string {
	var ks []string
	needs := g.needs[id]
	if row, ok := copyOf(id); ok {
		needs = g.needs[row]
	}
	for _, k := range needs {
		if !v.Providers[k] {
			ks = append(ks, k)
		}
	}
	sort.Strings(ks)
	if h := v.Held[id]; h != "" && v.Rows[id] != StateActive {
		ks = append(ks, h)
	}
	if why := v.Idle[id]; why != "" {
		ks = append(ks, why)
	}
	return ks
}

// waitsFor returns " and waits for k1, k2" for what a row waits for, or "".
func waitsFor(g Graph, v StateView, id string) string {
	ks := waiting(g, v, id)
	if len(ks) == 0 {
		return ""
	}
	return " and waits for " + strings.Join(ks, ", ")
}

// rowStates lists each row that g mounts with its state in v and what it waits for:
// the rows of the status (ADR-059 decision 31 as amended), and behind them the copies of the
// rows of tenant scope that are in the trees now, by their entries (ADR-065 decision 5).
func rowStates(g Graph, v StateView) []RowStatus {
	out := make([]RowStatus, 0, len(g.Active))
	for _, id := range g.Active {
		out = append(out, RowStatus{ID: id, State: v.Rows[id], WaitsFor: waiting(g, v, id)})
	}
	for _, id := range slices.Sorted(maps.Keys(v.Rows)) {
		if row, ok := copyOf(id); ok && inSet(row, g.Scoped...) {
			out = append(out, RowStatus{ID: id, State: v.Rows[id], WaitsFor: waiting(g, v, id)})
		}
	}
	return out
}

// copyOf returns the row of which the entry id of the loader is a copy in the tree of a tenant,
// "@<tenant>/<row id>".
func copyOf(id string) (row string, ok bool) {
	if !strings.HasPrefix(id, "@") {
		return "", false
	}
	_, row, ok = strings.Cut(id, "/")
	return row, ok
}
