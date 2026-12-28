// SPDX-License-Identifier: Apache-2.0

package answer

import (
	"cmp"
	"slices"

	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

const agentID = "fleet_collector_id"

// Reference builds the entity that n names, the zero value where that is none or more than one (ADR-030
// decision 10): the one that the alerts which have every name give, or, where no alert has them all, the
// one of the names alone. A host is on an alert or nowhere, since the id of an agent is nothing that a
// model should compose. A name is compared as it stands: one that is near is the name of another thing.
// Beside the id of the agent of a host, which names it alone, a label that the alert does not have is passed
// over: models add the name of the machine that they read in the text of the alert.
func Reference(n incidents.Named, alerts []incidents.Told) entity.Ref {
	kind, names := entity.Kind(n.Kind), map[string]string{}
	for _, l := range n.Names {
		if v, twice := names[l.Label]; twice && v != l.Value {
			return entity.Ref{}
		}
		names[l.Label] = l.Value
	}
	if len(names) == 0 {
		return entity.Ref{}
	}
	var found []entity.Ref
	held := false
	for _, a := range alerts {
		labels := a.Labels()
		byAgent := kind == entity.Host && names[agentID] != "" && labels[agentID] == names[agentID]
		if slices.ContainsFunc(n.Names, func(l incidents.Label) bool { v, ok := labels[l.Label]; return ok && v != l.Value || !ok && !byAgent }) {
			continue
		}
		held = true
		if r := entityOf(kind, a.Said.Canonical, a.Said.Entities); r != (entity.Ref{}) && !slices.Contains(found, r) {
			found = append(found, r)
		}
	}
	switch {
	case len(found) == 1:
		return found[0]
	case held || kind == entity.Host:
		return entity.Ref{}
	}
	return entityOf(kind, names, nil)
}

// entityOf is the entity of the kind that an alert with the labels names, in the order in which
// correlate looks for it: a label that was stamped at the source before one that a map gives to the
// kind.
func entityOf(kind entity.Kind, at map[string]string, mapped []entity.Ref) entity.Ref {
	stamped := func(parts ...string) entity.Ref {
		r, _ := entity.New(kind, parts...) // refused where a part is missing
		return r
	}
	var own entity.Ref
	switch kind {
	case entity.Service:
		own, _ = signals.ServiceOf(at["service"], at)
	case entity.Workload:
		own = stamped(at["cluster"], at["namespace"], at["workload_kind"], at["workload"])
	case entity.Host:
		own = cmp.Or(stamped("agent", at[agentID]), stamped("k8s", at["cluster"], at["node"]), stamped("ext", at["host_id"]))
	case entity.Namespace:
		own = stamped(at["cluster"], at["namespace"])
	case entity.Cluster:
		own = stamped(at["cluster"])
	default: // unknown, and what the contract has no kind for
		return entity.Ref{}
	}
	for _, r := range mapped {
		if own == (entity.Ref{}) && r.Kind() == kind {
			own = r
		}
	}
	return own
}
