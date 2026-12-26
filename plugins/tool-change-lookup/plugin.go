// SPDX-License-Identifier: Apache-2.0

// Package toolchangelookup is the row tool-change-lookup, a child of the pillar incident: the tool with
// which a run asks the ledger what changed (05-c3-pillars.md sections 5.2 and 5.5; ADR-053 part 5).
// For an incident it asks changes the question that context-pack asked for the first message, so the
// model and the kernel never disagree on what changed. For a question it reads a namespace over a
// range of time.
package toolchangelookup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/readtool"
)

// ID is the plugin id, and Name the name of the tool.
const (
	ID   = "aiops/tool-change-lookup"
	Name = "tool-change-lookup"
)

// Config is the row config.
type Config struct {
	// Pillars are the ids of the pillars whose runs get the tool, beside those whose group names it.
	Pillars []string `json:"pillars"`
}

const month = 30 * 24 * time.Hour

func spec() tools.ToolSpec {
	return tools.ToolSpec{
		Name: Name,
		Description: `Reads the ledger of changes: the deployments, syncs and releases that the site reported, and the changes that this platform made.
incident: the changes that may have caused an incident, at most 5, from 24 hours before its first alert on: those on the same thing first, then on the same host, then in the same namespace, the newest first. It is the list of the first message as it is now.
namespace: every change in one namespace in a time range of 30 days at most, the newest first; 100 at most. The first one is the last deployment.
Each line begins with the id of the change. What nobody reported is not here: an empty answer does not say that nothing changed.`,
		Params: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["operation"],"properties":{
"operation":{"type":"string","enum":["incident","namespace"]},
"incident":{"type":"string","description":"The id of an incident, for incident. Leave it out for the incident that this run is about."},
"cluster":{"type":"string","description":"The cluster of the namespace, as the label cluster of an alert has it."},
"namespace":{"type":"string","description":"The namespace, as the label namespace of an alert has it."},
"from":{"type":"string","description":"The start of the range: UTC, RFC 3339, such as 2026-12-23T07:00:00Z."},
"to":{"type":"string","description":"The end of the range: UTC, RFC 3339."},
"limit":{"type":"integer","minimum":1,"maximum":100,"description":"The most changes to return."}}}`),
		Operations: []tools.Operation{{Name: "incident"}, {Name: "namespace", Needs: []string{"cluster", "namespace", "from", "to", "limit"}}},
		Effects:    tools.Read,
	}
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(tools.Key), kernel.Need(changes.Key), kernel.Need(incidents.Key), kernel.Need(signals.Key)},
	Registers: []kernel.AnyKey{tools.Key},
	Apply: func(c *kernel.Context, cfg *Config) error {
		l := ledger{changes.Key.Of(c), incidents.Key.Of(c), signals.Key.Of(c)}
		return tools.Key.Of(c).Register(c, Name, tools.Options{Pillars: cfg.Pillars},
			&readtool.Tool{Act: c, Spec: spec(), Bounds: map[string]readtool.Bound{"incident": {}, "namespace": {Window: month, Limit: changes.MaxLanded}}, Read: l.read})
	},
})

type ledger struct {
	changes   changes.Changes
	incidents incidents.Incidents
	signals   signals.Registry
}

func (l ledger) read(ctx context.Context, c *readtool.Call) (*readtool.Answer, error) {
	var in struct{ Incident, Cluster, Namespace string }
	if err := c.Args(&in); err != nil {
		return nil, err
	}
	a := &readtool.Answer{}
	if c.Operation == "namespace" {
		on, err := entity.New(entity.Namespace, in.Cluster, in.Namespace)
		if err != nil {
			return nil, readtool.Refuse("The cluster and the namespace name nothing: %v. Write them as the labels of the alert have them.", err)
		}
		a.Query = on.String()
		found, err := l.changes.Landed(ctx, changes.Window{On: on, From: c.From, To: c.To, Limit: c.Limit})
		if err != nil {
			return nil, err
		}
		for _, x := range found.List {
			a.Line("%s", x.Text())
		}
		a.Store(c, found.More, nil)
		return a, nil
	}
	c.From, c.To = time.Time{}, time.Time{} // the range is that of the incident
	subject := c.Subject
	if in.Incident != "" {
		subject = incidents.Subject(in.Incident)
	}
	id, ok := incidents.OfSubject(subject)
	if !ok {
		return nil, readtool.Refuse("This run is about no incident. Name one in incident, or ask for a namespace.")
	}
	a.Query = subject
	record, alerts, err := incidents.Tell(ctx, l.incidents, l.signals, subject)
	if errors.Is(err, incidents.ErrNotFound) {
		return nil, readtool.Refuse("There is no incident %.60q.", id)
	}
	if err != nil {
		return nil, err
	}
	found, err := l.changes.Candidates(ctx, incidents.ScopeOf(record, alerts))
	if err != nil {
		return nil, err
	}
	for _, x := range found.List {
		a.Line("%s", x.Text())
	}
	a.How = fmt.Sprintf("the changes since %s", readtool.Time(found.Since))
	return a, nil
}
