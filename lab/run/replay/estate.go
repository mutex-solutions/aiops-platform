// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// labels are the canonical ones that make up a reference of each kind (ADR-025 decision 2), in the
// order of its parts.
var labels = map[entity.Kind][]string{
	entity.Service:   {"cluster", "namespace", "service"},
	entity.Workload:  {"cluster", "namespace", "workload_kind", "workload"},
	entity.Namespace: {"cluster", "namespace"},
	entity.Cluster:   {"cluster"},
}

// of is the reference of the kind that a set of labels gives, the zero value for none.
func of(kind entity.Kind, set map[string]string) entity.Ref {
	var r entity.Ref
	if kind == entity.Host {
		if r, _ = entity.New(kind, "agent", set["fleet_collector_id"]); r == (entity.Ref{}) {
			r, _ = entity.New(kind, "k8s", set["cluster"], set["node"])
		}
		return r
	}
	parts := make([]string, len(labels[kind]))
	for i, l := range labels[kind] {
		parts[i] = set[l]
	}
	r, _ = entity.New(kind, parts...) // refused where a part is missing
	return r
}

// alerting are the entities that the alerts are about. Where something is, its namespace and its
// cluster, is on most alerts, and an alert is about them where it names nothing smaller.
func (t *transcript) alerting() []entity.Ref {
	var out []entity.Ref
	for _, a := range t.Alerts {
		for _, rung := range [][]entity.Kind{{entity.Service, entity.Workload, entity.Host}, {entity.Namespace}, {entity.Cluster}} {
			n := len(out)
			for _, kind := range rung {
				if r := of(kind, a.Labels); r != (entity.Ref{}) {
					out = append(out, r)
				}
			}
			if len(out) > n {
				break
			}
		}
	}
	return out
}

// The transcript as context-pack and rca-contract read it: one incident on what its first alert is
// about, the alerts as their senders told them, and the changes that the ledger has for it.
type (
	incidentOf struct {
		incidents.Incidents
		t *transcript
	}
	alertsOf struct {
		signals.Registry
		t *transcript
	}
	changesOf struct {
		changes.Changes
		t *transcript
	}
)

func (o incidentOf) Get(_ context.Context, id string) (incidents.Record, error) {
	r := incidents.Record{Incident: incidents.Incident{ID: id, Key: o.t.alerting()[0]}, Total: len(o.t.Alerts), Firing: len(o.t.Alerts), Opened: o.t.Alerts[0].Start, Entities: o.t.alerting()}
	for i, a := range o.t.Alerts {
		r.Members = append(r.Members, incidents.Alert{Fingerprint: fmt.Sprint(i), Row: tape, SourceID: fmt.Sprint(i), Name: a.Rule, Firing: true, Joined: a.Start})
	}
	return r, nil
}

func (o alertsOf) Latest(_ context.Context, _, id string) (signals.Stored, error) {
	for i, a := range o.t.Alerts {
		if fmt.Sprint(i) == id {
			return signals.Stored{Signal: signals.Signal{Kind: signals.Alert, State: signals.Firing, SourceID: id, StartsAt: a.Start, Annotations: map[string]string{"summary": a.Summary}}, Canonical: a.Labels}, nil
		}
	}
	return signals.Stored{}, signals.ErrUnknown
}

func (o changesOf) Candidates(_ context.Context, s changes.Scope) (out changes.Candidates, err error) {
	out.Since = s.Began.Add(-24 * time.Hour)
	for _, c := range o.t.Changes {
		x := changes.Candidate{ID: c.ID, Match: c.Match, Source: c.Source, Actor: changes.Unknown, Start: c.At, Outcome: string(signals.Synced), Summary: c.Summary}
		for _, on := range c.Targets {
			r, err := entity.Parse(on)
			if err != nil {
				return out, err
			}
			x.Targets = append(x.Targets, r)
		}
		out.List = append(out.List, x)
	}
	return out, nil
}
