// SPDX-License-Identifier: Apache-2.0

package incidents

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// The topics of the outbox events that the provider of Key writes in the transaction that they tell
// of. The payload of each is an Event as JSON.
const (
	TopicOpened    = "incident.opened"
	TopicJoined    = "incident.joined" // alerts or a change came, or the alerts of a merged incident
	TopicMoved     = "incident.moved"  // a change that it follows took it to another state
	TopicEscalated = "incident.escalated"
	TopicResolved  = "incident.resolved"
	TopicMerged    = "incident.merged"
	TopicFinding   = "investigation.finding" // a text for a person, while the run goes on
	TopicCompleted = "investigation.completed"
)

// Topics returns every topic.
func Topics() []string {
	return []string{TopicOpened, TopicJoined, TopicMoved, TopicEscalated, TopicResolved, TopicMerged, TopicFinding, TopicCompleted}
}

// Event is the payload of the topics. It holds no text that a sender or a model wrote: that is in the
// record and on the timeline, for whoever scrubs it.
type Event struct {
	Incident string     `json:"incident"`
	Key      entity.Ref `json:"key"`
	Pillar   string     `json:"pillar"`
	State    State      `json:"state"`
	Policy   string     `json:"policy"`
	Priority string     `json:"priority"`
	// Was is the priority before, "" for an incident that has just opened.
	Was   string `json:"was,omitempty"`
	Entry int    `json:"entry"`         // the line of the timeline that says it
	Run   string `json:"run,omitempty"` // of an investigation, or the one that the marker is on
	// Uncovered says that the answer of Run does not cover what came, for the first time.
	Uncovered bool   `json:"uncovered,omitempty"`
	Into      string `json:"into,omitempty"`
}

// Raised reports whether the event tells of a higher priority.
func (e Event) Raised() bool { return e.Was != "" && e.Priority < e.Was }

// Meets reports whether the incident first meets the threshold, P1 to P4, with this event. The
// priority of an incident only rises, so of all its events one meets a threshold, or none does, and
// that one is the page (00-decisions.md section 2.1 row 5). Who has the threshold asks: the policy
// that a tenant binds to its on-call provider (06-c3-chatops-oncall.md section 8.2).
func (e Event) Meets(threshold string) bool {
	return e.Priority != "" && e.Priority <= threshold && (e.Was == "" || e.Was > threshold)
}

// Marks returns the detail of the line that says e: detail with the priority, the one before, the run and
// whether its answer is uncovered. A provider writes it with every line of a topic, so that Record.Tells
// reads the event back.
func (e Event) Marks(detail map[string]string) map[string]string {
	out := maps.Clone(detail)
	if out == nil {
		out = map[string]string{}
	}
	for k, v := range map[string]string{"priority": e.Priority, "was": e.Was, "run": e.Run, "uncovered": map[bool]string{true: "true"}[e.Uncovered]} {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

// Tells returns the event that the line l of the timeline of r says, under the topic l.Kind, and false for
// a line of no topic. State, Policy and Into are left out, which no line keeps.
func (r Record) Tells(l Entry) (Event, bool) {
	return Event{Incident: r.ID, Key: r.Key, Pillar: r.Pillar, Priority: cmp.Or(l.Detail["priority"], r.Priority), Was: l.Detail["was"], Entry: l.Seq,
		Run: l.Detail["run"], Uncovered: l.Detail["uncovered"] != ""}, slices.Contains(Topics(), l.Kind)
}

// Subject is what a run on the incident of the id is about, for harnesses.Task.Subject, and
// OfSubject reads it back.
func Subject(id string) string { return subject + id }

const subject = "incident:"

// OfSubject returns the id of the incident that a run is about, and false for another subject.
func OfSubject(s string) (id string, ok bool) {
	id, ok = strings.CutPrefix(s, subject)
	return id, ok && id != ""
}
