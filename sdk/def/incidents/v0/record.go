// SPDX-License-Identifier: Apache-2.0

package incidents

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// State is where an incident stands (05-c3-pillars.md section 5.3).
type State string

// The states. An incident in one of the last two has ended.
const (
	Open             State = "open"
	Investigating    State = "investigating"     // a run goes on
	AwaitingApproval State = "awaiting_approval" // a change of its target waits for an approval
	Remediating      State = "remediating"       // that change is approved and is being applied
	Verifying        State = "verifying"         // it is applied, and the checks run
	Escalated        State = "escalated"         // the approval lapsed or no fix is left: a person has it
	Resolved         State = "resolved"
	Merged           State = "merged"
)

// moves are the moves that an incident makes. An incident whose alerts have all cleared is resolved
// from open, verifying and escalated; a person resolves and merges it from every state but the two in
// which a write is under way, since the checks after it read the alerts of the incident.
var moves = map[State][]State{
	Open:             {Investigating, AwaitingApproval, Escalated, Resolved, Merged},
	Investigating:    {Open, AwaitingApproval, Resolved, Merged},
	AwaitingApproval: {Remediating, Open, Escalated, Resolved, Merged},
	Remediating:      {Verifying, AwaitingApproval},
	Verifying:        {Open, AwaitingApproval, Escalated, Resolved},
	Escalated:        {Resolved, Merged},
}

// States returns every state.
func States() []State {
	return []State{Open, Investigating, AwaitingApproval, Remediating, Verifying, Escalated, Resolved, Merged}
}

// To reports whether an incident goes from s to next in one move.
func (s State) To(next State) bool { return slices.Contains(moves[s], next) }

// Ended reports whether an incident in s has ended.
func (s State) Ended() bool { return s == Resolved || s == Merged }

// Way returns the states that lead from s to next, next at the end, by the fewest moves: none for s
// itself, and false where there is no way. An event that tells of a change
// may come after a later one, and the incident then makes the moves between.
func (s State) Way(next State) ([]State, bool) {
	if s == next {
		return nil, true
	}
	ways, seen := [][]State{{s}}, map[State]bool{s: true}
	for len(ways) > 0 {
		at := ways[0]
		ways = ways[1:]
		for _, to := range moves[at[len(at)-1]] {
			way := append(slices.Clone(at), to)
			if to == next {
				return way[1:], true
			}
			if !seen[to] {
				seen[to] = true
				ways = append(ways, way)
			}
		}
	}
	return nil, false
}

// Record is an incident with what is known of it.
type Record struct {
	Incident
	State   State  `json:"state"`
	Title   string `json:"title"`
	Summary string `json:"summary,omitempty"`
	// Pillar is the one that its alerts or its finder name. The provider of routing says whose agent
	// has it.
	Pillar      string `json:"pillar"`
	Priority    string `json:"priority"` // P1 to P4; it only rises
	Basis       string `json:"basis"`    // of the priority
	Severity    string `json:"severity,omitempty"`
	Criticality string `json:"criticality,omitempty"`
	// Policy says whether a run starts by itself (correlator.Policy).
	Policy string `json:"policy"`
	Into   string `json:"into,omitempty"`   // of a merged one: the incident that has its alerts
	Change string `json:"change,omitempty"` // that State follows
	// Total counts its alerts, and Firing those that are not over.
	Total   int       `json:"alerts"`
	Firing  int       `json:"firing"`
	Opened  time.Time `json:"opened"`
	Updated time.Time `json:"updated"`
	Closed  time.Time `json:"closed,omitzero"`

	// Get alone fills these. Members are its alerts, the newest first and MaxMembers at most.
	Members  []Alert      `json:"members,omitempty"`
	Entities []entity.Ref `json:"entities,omitempty"` // that its alerts name, sorted
	Runs     []Run        `json:"runs,omitempty"`     // the newest first
	Feedback []Feedback   `json:"feedback,omitempty"` // the last of each person
}

// MaxMembers is how many alerts a Record has at most. A storm has more.
const MaxMembers = 1000

// Alert is an alert of an incident. The signal itself is with the provider of signals.
type Alert struct {
	Fingerprint string       `json:"fingerprint"`
	Signal      string       `json:"signal,omitempty"` // the id of the last signal of it, "" for a condition
	Row         string       `json:"row,omitempty"`
	SourceID    string       `json:"sourceId,omitempty"`
	Name        string       `json:"name"`
	RuleID      string       `json:"ruleId,omitempty"`
	Severity    string       `json:"severity,omitempty"`
	Firing      bool         `json:"firing"`
	Joined      time.Time    `json:"joined"`
	Seen        time.Time    `json:"seen"`
	Entities    []entity.Ref `json:"entities,omitempty"`
}

// EntitiesOf returns the entities that the labels of a signal name: what a change has to have landed
// on to be a candidate for the incident of it (05-c3-pillars.md section 5.2). A cluster alone is none:
// every alert of a site would name it.
func EntitiesOf(s signals.Stored) []entity.Ref {
	at := s.Canonical
	out := slices.Clone(s.Entities)
	add := func(r entity.Ref, err error) {
		if err == nil && !slices.Contains(out, r) { // refused where a part is missing
			out = append(out, r)
		}
	}
	if at["service"] != "" {
		add(signals.ServiceOf(at["service"], at))
	}
	add(entity.New(entity.Workload, at["cluster"], at["namespace"], at["workload_kind"], at["workload"]))
	add(entity.New(entity.Host, "agent", at["fleet_collector_id"]))
	add(entity.New(entity.Host, entity.HostForms()[2], at["cluster"], at["node"]))
	add(entity.New(entity.Host, "ext", at["host_id"]))
	add(entity.New(entity.Namespace, at["cluster"], at["namespace"]))
	return slices.DeleteFunc(out, func(r entity.Ref) bool { return r.Kind() == entity.Cluster })
}

// RunState is where an investigation stands.
type RunState string

// The states of a run. One in the first two has not ended.
const (
	RunWaiting    RunState = "waiting"
	RunRunning    RunState = "running"
	RunComplete   RunState = "complete"   // there is an answer
	RunIncomplete RunState = "incomplete" // a cap cut it short, or it has a digest and no answer
	RunFailed     RunState = "failed"
	RunDenied     RunState = "denied"    // a listener of Investigate denies it
	RunCancelled  RunState = "cancelled" // the incident ended first
)

// Run is one investigation of an incident. Its transcript is with the provider of harnesses.
type Run struct {
	ID    string    `json:"id"` // that the run has there
	State RunState  `json:"state"`
	By    string    `json:"by,omitempty"`    // the subject who asked for it, "" for one that started by itself
	Waits string    `json:"waits,omitempty"` // why it does not start
	Asked time.Time `json:"asked"`
	// Started is when the run that gave the result began: what came after it is not in the answer.
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`

	Harness   string `json:"harness,omitempty"`
	Version   string `json:"version,omitempty"`
	Instead   string `json:"instead,omitempty"` // the harness that was selected and did not come
	StoppedBy string `json:"stoppedBy,omitempty"`
	Steps     int    `json:"steps,omitempty"`
	// Flags are the marks that code sets on the answer (ADR-030 decision 13), Contract the form of RCA.
	Flags    []string        `json:"flags,omitempty"`
	Contract string          `json:"contract,omitempty"`
	RCA      json.RawMessage `json:"rca,omitempty"`
	Text     string          `json:"text,omitempty"`   // the answer as it was given
	Digest   string          `json:"digest,omitempty"` // where there is no answer
	Failure  string          `json:"failure,omitempty"`

	// How many alerts and changes came after Started.
	AlertsAfter  int `json:"alertsAfter,omitempty"`
	ChangesAfter int `json:"changesAfter,omitempty"`
}

// Over reports whether the run has ended.
func (r Run) Over() bool { return r.State != RunWaiting && r.State != RunRunning }

// Uncovered is the line on what the answer does not know (ADR-030 decision 14), "" where it knows all.
func (r Run) Uncovered() string {
	if r.State != RunComplete && r.State != RunIncomplete || r.AlertsAfter+r.ChangesAfter == 0 {
		return ""
	}
	n := func(n int, what string) string {
		if n == 1 {
			return "1 " + what
		}
		return fmt.Sprintf("%d %ss", n, what)
	}
	return n(r.AlertsAfter, "alert") + " and " + n(r.ChangesAfter, "change") + " arrived after this analysis started and are not accounted for."
}

// Answer is what the run found, as text: the keys of the RCA contract that a person reads first (ADR-030
// decision 8), or else what the run gave.
func (r Run) Answer() string {
	var rca RCA
	if json.Unmarshal(r.RCA, &rca) == nil && rca.Summary+rca.Cause != "" {
		out := strings.TrimSpace(rca.Summary + "\n\n" + rca.Cause)
		if len(rca.FollowUps) > 0 {
			out += "\n\nNext:\n- " + strings.Join(rca.FollowUps, "\n- ")
		}
		return out
	}
	return cmp.Or(r.Text, r.Digest, "The investigation gave nothing: "+r.Failure)
}

// MarshalJSON adds the line of Uncovered, so that whoever reads a run has it.
func (r Run) MarshalJSON() ([]byte, error) {
	type plain Run
	return json.Marshal(struct {
		plain
		Uncovered string `json:"uncovered,omitempty"`
	}{plain(r), r.Uncovered()})
}

// Entry is one line of the timeline. No line is ever changed.
type Entry struct {
	Seq   int       `json:"seq"` // counts from 1 in an incident
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"` // the topic of the event that tells of it, or one of the kinds below
	Actor string    `json:"actor,omitempty"`
	// Rule is the rule of correlation that placed the alerts of the line (05-c3-pillars.md section 5.2).
	Rule string `json:"rule,omitempty"`
	Text string `json:"text"`
	// Detail of a line of a topic has the marks of its event too (Event.Marks).
	Detail map[string]string `json:"detail,omitempty"`
}

// The kinds of lines beside the topics.
const (
	KindAlerts    = "alerts.changed"          // alerts of the incident cleared, or fire again
	KindPriority  = "priority.raised"         // with the basis
	KindRequested = "investigation.requested" // by a person
	KindStarted   = "investigation.started"
	KindWaiting   = "investigation.waiting"
	KindChange    = "change.recorded" // a change landed on what the incident is about, or moved on
	KindFeedback  = "feedback.recorded"
	KindNote      = "note.added"
)

// Filter names incidents. The zero one names all of the tenant.
type Filter struct {
	Open  bool   // those that have not ended
	State State  // "" for every one
	After string // the older ones than the incident of this id, for the next page
	Limit int    // at most; 0 is 100, and no page has more than 1000
}

// Page returns how many incidents a page of f has.
func (f Filter) Page() int {
	if f.Limit <= 0 {
		return 100
	}
	return min(f.Limit, 1000)
}

// Rating is what a person says of an answer.
type Rating string

// The ratings.
const (
	Helpful Rating = "helpful"
	Wrong   Rating = "wrong"
)

// Feedback is a rating of the last answer, what fixed the incident, or both.
type Feedback struct {
	By     string    `json:"by,omitempty"`
	At     time.Time `json:"at,omitzero"`
	Rating Rating    `json:"rating,omitempty"`
	Fix    string    `json:"fix,omitempty"`
}

// MaxNote bounds what a person writes, in bytes.
const MaxNote = 4 << 10

// CheckNote returns an error that matches ErrRequest for a text that no provider takes. An empty one
// is for the caller to judge.
func CheckNote(text string) error {
	if len(text) > MaxNote || strings.ToValidUTF8(text, "") != text || strings.ContainsRune(text, 0) {
		return fmt.Errorf("%w: a note is text of %d bytes at most", ErrRequest, MaxNote)
	}
	return nil
}

// Check returns an error that matches ErrRequest, or nil.
func (f Feedback) Check() error {
	if f.Rating != "" && f.Rating != Helpful && f.Rating != Wrong || f.Rating == "" && strings.TrimSpace(f.Fix) == "" {
		return fmt.Errorf("%w: feedback is helpful, wrong, what fixed it, or a rating with that", ErrRequest)
	}
	return CheckNote(f.Fix)
}
