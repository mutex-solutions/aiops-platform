// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	nethttp "net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// The pages of the agents, each with fleet.view and the fields of ListAgents, GetAgent, ListPipelines and
// ListRevisions of FleetService. What an agent has loaded (fleet.Fleet.EffectiveConfigs) is on no route and may
// hold an address or a credential of the estate, so no page shows it; nor the lines of its secret, which GetAgent
// takes from another definition.

const fleetPath = "/ui/fleet"

// agentID is the form of the id of an agent, "<tenant>.<uuid>".
//
//kernelcheck:allow-var a compiled pattern, which nothing writes
var agentID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)

type agentRow struct {
	ID, Name, Kind, Version string
	Heard, Config           mark
	Error, Withheld         string // why it refused its configuration, and why nothing composes for it
	Seen                    time.Time
}

// configs are in the past: they are what the agent said last, and it may be silent or revoked since.
//
//kernelcheck:allow-var a table, which nothing writes
var configs = map[fleet.ConfigState]mark{
	fleet.ConfigApplied: {"Took the configuration that it was served", "ok"}, fleet.ConfigApplying: {"Began to load its configuration", ""},
	fleet.ConfigFailed: {"Refused its configuration", "error"}, fleet.ConfigUnset: {"Has not said how it took its configuration", ""}, "": {"Has not said how it took its configuration", ""},
}

func agentOf(x fleet.Agent) agentRow {
	out := agentRow{ID: x.ID, Name: cmp.Or(x.Name, x.ID), Kind: string(x.Facts.Kind), Version: x.Version, Heard: mark{"Heard", "ok"}, Error: x.Config.Error, Withheld: x.Withheld, Seen: x.LastSeen}
	switch {
	case x.Revoked:
		out.Heard = mark{"Revoked", ""}
	case x.LastSeen.IsZero():
		out.Heard = mark{"Never heard", "warn"}
	case x.Inactive:
		out.Heard = mark{"Silent", "error"}
	}
	var ok bool
	if out.Config, ok = configs[x.Config.State]; !ok {
		out.Config = mark{string(x.Config.State), ""}
	}
	return out
}

// document is a published features document as its current revision, or one of its revisions.
type document struct {
	Name, Author, Did string
	Number            int
	Off               bool
	At                time.Time
}

func documentOf(x fleet.Revision) document {
	did := map[string]string{fleet.Created: "published", fleet.Updated: "changed", fleet.Restored: "restored"}[x.Operation]
	return document{x.Pipeline, x.Author, cmp.Or(did, x.Operation), x.Number, x.Disabled, x.At}
}

type fleetView struct {
	Agents       part[agentRow]
	After, Older string
	Documents    part[document]
}

func (r *row) fleetPage(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	d, ok := theOne(a, w, tenants.FleetView, &r.fleet, "the agents")
	if !ok {
		return
	}
	var p fleetView
	if after := q.URL.Query().Get("after"); agentID.MatchString(after) {
		p.After = after
	}
	if list, err := d.Agents(a.ctx, fleet.AgentQuery{After: p.After, Limit: rows + 1}); err != nil {
		p.Agents.Note = a.failed("the agents", err)
	} else {
		var out []agentRow
		for _, x := range list {
			out = append(out, agentOf(x))
		}
		if p.Agents = cut(out); p.Agents.Capped {
			p.Older = out[rows-1].ID
		}
	}
	if list, err := d.Pipelines(a.ctx); err != nil {
		p.Documents.Note = a.failed("the documents", err)
	} else {
		var out []document
		for _, x := range list {
			out = append(out, documentOf(x))
		}
		p.Documents = cut(out)
	}
	r.calmly(w, "fleet", a.frame("Fleet", "Fleet", p))
}

type agentView struct {
	agentRow
	System, Cluster, Hash string
	Enrolled              time.Time
	Documents             part[document] // that select it now
	History               part[document] // the revisions of those and the enrolment, which has no Name, the newest first
}

func (r *row) agentPage(w nethttp.ResponseWriter, q *nethttp.Request) {
	a, id := r.asks(q), q.PathValue("id")
	d, ok := theOne(a, w, tenants.FleetView, &r.fleet, "the agents")
	if !ok {
		return
	}
	var list []fleet.Agent
	var err error
	if agentID.MatchString(id) {
		list, err = d.Agents(a.ctx, fleet.AgentQuery{ID: id})
	}
	if err == nil && len(list) == 0 {
		err = fleet.ErrNotFound
	}
	if err != nil {
		r.none(w, a, err, fleet.ErrNotFound, "There is no such agent.", "the agents")
		return
	}
	x, f := list[0], list[0].Facts
	system := slices.DeleteFunc([]string{cmp.Or(f.Distro, f.OS), f.Kernel, f.Arch}, func(s string) bool { return s == "" })
	p := agentView{agentRow: agentOf(x), System: strings.Join(system, ", "), Cluster: f.ClusterName, Hash: x.ServedHash, Enrolled: x.EnrolledAt}
	p.Documents, p.History = a.configured(d, x)
	r.calmly(w, "agent", a.frame(p.Name, "Fleet", p))
}

// configured returns the documents that select x now, by what it said of itself last, and the last revisions of
// those with the enrolment of x.
//
// ponytail: one question for each document that selects the agent, fleet.MaxPipelines at most; a read of the last
// revisions of all documents joins fleet when a tenant has so many.
func (a *asker) configured(d fleet.Fleet, x fleet.Agent) (now, history part[document]) {
	past := []document{{At: x.EnrolledAt}}
	all, err := d.Pipelines(a.ctx)
	if err != nil {
		note := a.failed("the documents", err)
		return part[document]{Note: note}, part[document]{Note: note, List: past}
	}
	at := map[string]fleet.Revision{}
	for _, p := range all {
		at[p.Pipeline] = p
	}
	const each = 10
	for _, s := range fleet.InputOf(all, x.LocalAttributes, x.RemoteAttributes, "").Pipelines {
		p := at[s.Revision[:strings.LastIndexByte(s.Revision, '@')]] // "<name>@<number>"
		now.List = append(now.List, documentOf(p))
		revisions, err := d.Revisions(a.ctx, p.Pipeline, 0, each)
		if err != nil {
			history.Note = a.failed("the revisions", err)
			continue
		}
		for _, one := range revisions {
			past = append(past, documentOf(one))
		}
		history.Capped = history.Capped || len(revisions) == each && revisions[each-1].Number > 1
	}
	slices.SortStableFunc(past, func(x, y document) int { return y.At.Compare(x.At) })
	last := cut(past)
	history.List, history.Capped = last.List, last.Capped || history.Capped
	return now, history
}
