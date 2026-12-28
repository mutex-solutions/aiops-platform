// SPDX-License-Identifier: Apache-2.0

package incidents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// RCAv1 is the contract of the answer of an investigation (ADR-030 decision 8), and Run.Contract of an
// answer that was checked by it. A key is added by a contract of another name.
const RCAv1 = "rca/v1"

// RCASchema returns the JSON Schema of the answer that is asked for. It has no bounds, since servers of
// models differ in which they take: code holds them when it reads the answer.
func RCASchema() json.RawMessage { return json.RawMessage(rcaSchema) }

const rcaSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "rca/v1",
  "type": "object",
  "additionalProperties": false,
  "required": ["summary", "cause", "rootCause", "evidence", "suspectChangeId", "actionsTaken", "confidence", "followUps"],
  "properties": {
    "summary": {"type": "string", "description": "What happened and to whom, in one to three sentences."},
    "cause": {"type": "string", "description": "Why it happened, and how the evidence shows it. Say so when it is not known."},
    "rootCause": {
      "type": "object",
      "additionalProperties": false,
      "required": ["kind", "names"],
      "properties": {
        "kind": {"type": "string", "enum": ["service", "workload", "host", "namespace", "cluster", "unknown"]},
        "names": {
          "type": "array",
          "description": "The labels that name the entity, spelled as the alerts spell them. Empty for unknown.",
          "items": {
            "type": "object",
            "additionalProperties": false,
            "required": ["label", "value"],
            "properties": {"label": {"type": "string"}, "value": {"type": "string"}}
          }
        }
      }
    },
    "evidence": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["result", "shows"],
        "properties": {
          "result": {"type": "string", "description": "The id of a tool result of this run, such as r7."},
          "shows": {"type": "string", "description": "What it shows, in one sentence."}
        }
      }
    },
    "suspectChangeId": {"type": "string", "description": "The id of a change of the list you were given, or empty."},
    "actionsTaken": {"type": "array", "items": {"type": "string"}, "description": "What you looked at."},
    "confidence": {"type": "number", "description": "From 0 to 1."},
    "followUps": {"type": "array", "items": {"type": "string"}, "description": "What a person should do or check next."}
  }
}`

// RCAKeys asks for the same keys in words, for a server that leaves the schema out.
const RCAKeys = `Answer with one JSON object, with no text around it, and with every one of these keys:
summary: text; what happened and to whom, in one to three sentences.
cause: text; why it happened and how the evidence shows it. Say so when it is not known.
rootCause: what is broken, or unknown where that is not known and where nothing is broken; object with "kind", one of service, workload, host, namespace, cluster, unknown, and "names", a list of {"label", "value"} copied from the labels of one alert, with no label that this alert does not have. For a service or a workload that raised no alert: cluster and namespace, with service, or with workload_kind and workload. An empty list for unknown.
evidence: list of {"result", "shows"}; the id of a tool result, such as r7, and what it shows in one sentence.
suspectChangeId: text; the id of a change of the list that you were given, or empty.
actionsTaken: list of texts; what you looked at.
confidence: number from 0 to 1.
followUps: list of texts; what a person should do or check next.`

// RCA is Run.RCA of the contract RCAv1: what the model said, cut to the bounds of ADR-030 decision 9,
// and what code made of it.
type RCA struct {
	Summary   string `json:"summary"`
	Cause     string `json:"cause"`
	RootCause Named  `json:"rootCause"`
	// Reference is the entity that code built from RootCause, the zero value where it could not.
	Reference entity.Ref `json:"reference,omitzero"`
	Evidence  []Evidence `json:"evidence"`
	// SuspectChangeID is a change to show as the suspect only where SuspectListed says that the run was
	// given it. Any other id is a sign of doubt.
	SuspectChangeID string   `json:"suspectChangeId"`
	SuspectListed   bool     `json:"suspectListed,omitempty"`
	ActionsTaken    []string `json:"actionsTaken"`
	Confidence      *float64 `json:"confidence,omitempty"` // nil for none that is a number from 0 to 1
	FollowUps       []string `json:"followUps"`
	Cut             []string `json:"cut,omitempty"` // the lists whose end is left out, by their keys
}

// Named is an entity as the model names it.
type Named struct {
	Kind  string  `json:"kind"`
	Names []Label `json:"names"`
}

// Label is one name of an entity, as Told.Labels has it.
type Label struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Evidence is what a result of the run shows, by the word of the model. The rest is what the result is
// of, by the word of the transcript. Where Found is false the run has no result of that id.
type Evidence struct {
	Result    string    `json:"result"`
	Shows     string    `json:"shows"`
	Found     bool      `json:"found"`
	Tool      string    `json:"tool,omitempty"`
	Operation string    `json:"operation,omitempty"`
	Query     string    `json:"query,omitempty"`
	From      time.Time `json:"from,omitzero"`
	To        time.Time `json:"to,omitzero"`
	Link      string    `json:"link,omitempty"`
}

// The flags of an answer (ADR-030 decision 13).
const (
	Degraded   = "degraded"   // it could not be read, and stands as text
	Unresolved = "unresolved" // no reference came out of what it names
	Incomplete = "incomplete" // a cap, the budget or the deadline cut the run, or there is no answer
)

// Told is an alert of an incident with what its sender said last.
type Told struct {
	Alert
	Said signals.Stored
}

// Labels returns the names that the alert has for things, as a run is shown them and an answer spells
// them: the canonical labels, and by its kind each entity that a label map named and no label has.
func (t Told) Labels() map[string]string {
	out := maps.Clone(t.Said.Canonical)
	if out == nil {
		out = map[string]string{}
	}
	for _, e := range t.Said.Entities {
		if p := e.Parts(); out[string(e.Kind())] == "" && len(p) > 0 {
			out[string(e.Kind())] = p[len(p)-1]
		}
	}
	return out
}

// Traits returns Labels with what a shipped rule says of its alert, by the names of the rule: its id, its
// pack and its signal type. A runbook says by them which alerts it is for.
func (t Told) Traits() map[string]string {
	out := t.Labels()
	for name, v := range map[string]string{"rule_id": t.Said.RuleID, "rule_pack": t.Said.RulePack, "signal_type": t.Said.SignalType} {
		if v != "" {
			out[name] = v
		}
	}
	return out
}

// ScopeOf is what the incident r with these alerts is about, for the ledger of changes. The first
// message of a run and the tool that looks changes up ask by it, so that they never disagree.
func ScopeOf(r Record, alerts []Told) changes.Scope {
	s := changes.Scope{Key: r.Key, Entities: r.Entities, Began: r.Opened}
	for _, a := range alerts {
		if a.Said.StartsAt.Before(s.Began) {
			s.Began = a.Said.StartsAt
		}
	}
	return s
}

// Tell returns the incident that a run is about, with its alerts as their senders told them. Of an
// alert that no sender told, as that of a control, and of one whose signal is not kept any more, Said
// has what the incident knows. A subject that is no incident of the tenant is ErrNotFound.
//
// ponytail: one question to signals for each alert, 1000 at most, before a run that takes minutes. A
// read of many alerts at once joins signals when an incident that is investigated has that many.
func Tell(ctx context.Context, from Incidents, reg signals.Registry, subject string) (Record, []Told, error) {
	id, ok := OfSubject(subject)
	if !ok {
		return Record{}, nil, fmt.Errorf("%w: %q names none", ErrNotFound, subject)
	}
	r, err := from.Get(ctx, id)
	if err != nil {
		return Record{}, nil, err
	}
	out := make([]Told, len(r.Members))
	for i, a := range r.Members {
		said, err := signals.Stored{}, error(signals.ErrUnknown)
		if a.Row != "" {
			said, err = reg.Latest(ctx, a.Row, a.SourceID)
		}
		switch {
		case errors.Is(err, signals.ErrUnknown):
			said = signals.Stored{Row: a.Row, Entities: a.Entities, Signal: signals.Signal{Kind: signals.Alert, State: signals.Resolved, SourceID: a.SourceID}}
			if a.Firing {
				said.State = signals.Firing
			}
			if a.Row == "" && r.Summary != "" {
				said.Annotations = map[string]string{"summary": r.Summary}
			}
		case err != nil:
			return Record{}, nil, err
		}
		if said.StartsAt.IsZero() {
			said.StartsAt = a.Joined
		}
		out[i] = Told{a, said}
	}
	return r, out, nil
}
