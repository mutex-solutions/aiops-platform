// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

const (
	offering  = 5 * time.Second // that a notice waits for what can be done about its incident
	maxOffers = 10              // in a notice
)

// offered says which notices have the actions that can be asked for: the end of an investigation, the line on
// what it does not cover, which takes its place, and the end of a change that left the condition there
// (06-c3-chatops-oncall.md section 3.1; 03-c3-kernel.md section 6). While a change is under way there is none.
func offered(topic string, e incidents.Event, in incidents.Record) bool {
	return in.State == incidents.Open && (topic == incidents.TopicCompleted || topic == incidents.TopicMoved || topic == incidents.TopicJoined && e.Uncovered)
}

// offers returns the actions of the catalogue that the labels of the alerts allow, and says how each is asked
// for without a chat. The entities of an incident come from those labels alone, and no word of a model is
// read. Each action is planned here, which writes nothing: what its executor would refuse, for a cluster that it
// does not know or a write credential that nobody makes, is not offered. One that needs a value is, since
// the executor refuses the target before the parameters. Whoever asks has it planned again.
func (r *row) offers(ctx context.Context, in incidents.Record) (out []notifiers.Action, says string) {
	x := r.actions.Load()
	if x == nil {
		return nil, ""
	}
	ctx, cancel := context.WithTimeout(ctx, offering)
	defer cancel()
	all, err := (*x).Catalogue(ctx)
	errs := []error{err}
	targets := in.Entities
	if !slices.Contains(targets, in.Key) {
		targets = append([]entity.Ref{in.Key}, targets...)
	}
	for _, target := range targets {
		for _, a := range all {
			if a.Takes(target) != nil || len(out) == maxOffers {
				continue
			}
			_, err := (*x).Plan(ctx, &executors.PlanRequest{Executor: a.Executor, Action: a.Name, Target: target, Params: json.RawMessage(`{}`)})
			needs := errors.Is(err, executors.ErrParams)
			if err != nil && !needs {
				if !errors.Is(err, executors.ErrTarget) {
					errs = append(errs, err)
				}
				continue
			}
			name, ask := a.Name, "aiopsctl change request "+a.Name+" --target "+target.String()
			if slices.ContainsFunc(all, func(b executors.ActionSpec) bool { return b.Name == a.Name && b.Executor != a.Executor }) {
				name = a.Executor + "/" + a.Name
			}
			if a.Executor != "kubernetes" { // the default of the command
				ask += " --executor " + a.Executor
			}
			if needs {
				ask += " --params '" + values(a.Params) + "'"
			}
			out = append(out, notifiers.Action{Kind: notifiers.Catalogue, Name: name, Ref: target.String()})
			says += "\n- " + a.Title + ": " + ask
		}
	}
	if err := errors.Join(errs...); err != nil {
		r.log.WarnContext(ctx, "a notice may lack actions that can be asked for", "incident", in.ID, "error", err)
	}
	if says != "" {
		says = "What can be asked for, and is done once a second person approves it:" + says
	}
	return out, says
}

// values is the form of the parameters that a schema requires.
func values(schema json.RawMessage) string {
	var s struct {
		Properties map[string]struct{ Type string }
		Required   []string
	}
	if json.Unmarshal(schema, &s) != nil { // the registry has read it
		return "{}"
	}
	var out []string
	for _, name := range s.Required {
		out = append(out, fmt.Sprintf("%q: <%s>", name, s.Properties[name].Type))
	}
	return "{" + strings.Join(out, ", ") + "}"
}
