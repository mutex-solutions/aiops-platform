// SPDX-License-Identifier: Apache-2.0

package changes

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// Scope is what an incident is about, for Changes.Candidates.
type Scope struct {
	Key      entity.Ref   // the correlation key of the incident
	Entities []entity.Ref // that its alerts name
	Began    time.Time    // the start of its first alert
}

// Match says by what a change is a candidate for an incident (05-c3-pillars.md section 5.2). There is
// none by time alone.
type Match string

// The matches. The text of each begins with "same", by which CandidateIDs finds a line.
const (
	MatchKey       Match = "same key"       // the change is on what the incident is keyed on
	MatchEntity    Match = "same entity"    // on a service or a workload that an alert names beside the key
	MatchHost      Match = "same host"      // on a host that an alert names
	MatchNamespace Match = "same namespace" // in a namespace that an alert names
)

// Matches returns every match, the nearest first.
func Matches() []Match { return []Match{MatchKey, MatchEntity, MatchHost, MatchNamespace} }

// Places returns the targets of a change with the namespace of each workload among them, sorted: a
// change of a workload is one in its namespace, which only some senders name beside it.
func Places(targets []entity.Ref) []entity.Ref {
	out := slices.Clone(targets)
	for _, r := range targets {
		if p := r.Parts(); r.Kind() == entity.Workload && len(p) > 1 {
			if ns, err := entity.New(entity.Namespace, p[0], p[1]); err == nil {
				out = append(out, ns)
			}
		}
	}
	slices.SortFunc(out, func(a, b entity.Ref) int { return cmp.Compare(a.String(), b.String()) })
	return slices.Compact(out)
}

// Near returns what the incident is about by the match that a change on it is, each in one list
// alone, the nearest that it has.
func (s Scope) Near() map[Match][]entity.Ref {
	of := map[entity.Kind]Match{entity.Service: MatchEntity, entity.Workload: MatchEntity, entity.Host: MatchHost, entity.Namespace: MatchNamespace}
	out := map[Match][]entity.Ref{}
	if s.Key != (entity.Ref{}) && !s.Key.KeyOnly() {
		out[MatchKey] = []entity.Ref{s.Key}
	}
	for _, r := range Places(s.Entities) {
		if m := of[r.Kind()]; m != "" && r != s.Key {
			out[m] = append(out[m], r)
		}
	}
	return out
}

// ActorKind says who made a change, as far as the ledger knows by itself: what a sender writes about
// an actor is the text of a stranger.
type ActorKind string

// The kinds of actors.
const (
	Platform   ActorKind = "platform"   // this platform wrote it, by a change of this ledger
	Automation ActorKind = "automation" // a controller or a pipeline of the site told of it
	Unknown    ActorKind = "unknown"
)

// Candidate is a change on what an incident is about. The id of one that this platform wrote is the
// one that Get takes.
type Candidate struct {
	ID      string       `json:"id"`
	Match   Match        `json:"match"`
	Source  string       `json:"source"`
	Actor   ActorKind    `json:"actor"`
	Start   time.Time    `json:"start"`
	Outcome string       `json:"outcome"`
	Targets []entity.Ref `json:"targets"`
	Summary string       `json:"summary,omitempty"`
}

// Candidate is c as a candidate, with no Match yet, whose last call began at start.
func (c Change) Candidate(start time.Time) Candidate {
	out := Candidate{ID: c.ID, Source: c.Plan.Executor, Actor: Platform, Start: start, Outcome: string(c.State), Targets: []entity.Ref{c.Plan.Target}, Summary: c.Plan.Action}
	if c.Verdict != "" {
		out.Outcome += " as " + string(c.Verdict)
	}
	if c.Plan.RollbackOf != "" {
		out.Summary = "the rollback of " + c.Plan.Action + " by the change " + c.Plan.RollbackOf
	}
	return out
}

// Candidates is what Changes.Candidates found.
type Candidates struct {
	Since time.Time   `json:"since"` // from when on the ledger was read
	List  []Candidate `json:"list"`
}

// MaxCandidates is how many changes a list has at most.
const MaxCandidates = 5

// Window is what Changes.Landed is asked for: what happened to On from From to To, both included.
type Window struct {
	On       entity.Ref
	From, To time.Time
	Limit    int // 1 to MaxLanded
}

// MaxLanded is how many changes an answer of Landed has at most.
const MaxLanded = 100

// Check returns an error that matches ErrWindow, or nil.
func (w Window) Check() error {
	switch {
	case w.On == (entity.Ref{}):
		return fmt.Errorf("%w: it is on nothing", ErrWindow)
	case w.From.IsZero() || w.To.Before(w.From):
		return fmt.Errorf("%w: it ends before it begins", ErrWindow)
	case w.Limit < 1 || w.Limit > MaxLanded:
		return fmt.Errorf("%w: its limit is from 1 to %d", ErrWindow, MaxLanded)
	}
	return nil
}

// Landed is what Changes.Landed found.
type Landed struct {
	List []Candidate `json:"list"`
	More bool        `json:"more,omitempty"` // the window has older ones too
}

// maxText bounds the text of one candidate, in bytes (ADR-030 decision 4).
const maxText = 512

// Text is the candidate for a model and for a reader: one line of maxText bytes at most that begins
// with the id. What a sender wrote stands behind what code knows, so a cut takes the end of that.
func (c Candidate) Text() string {
	flat := func(s string) string { return strings.Join(strings.Fields(strings.ToValidUTF8(s, "\uFFFD")), " ") }
	targets := make([]string, len(c.Targets))
	for i, r := range c.Targets {
		targets[i] = r.String()
	}
	match := ""
	if c.Match != "" { // of a list of candidates
		match = string(c.Match) + ", "
	}
	out := flat(fmt.Sprintf("%s: %sby %s (%s) at %s, %s, on %s", c.ID, match, cmp.Or(flat(c.Source), "an unnamed source"), c.Actor, c.Start.UTC().Format(time.RFC3339), c.Outcome, strings.Join(targets, " ")))
	if s := flat(c.Summary); s != "" {
		out += "; " + s
	}
	const said = "[cut]"
	if len(out) > maxText {
		out = strings.ToValidUTF8(out[:maxText-len(said)], "") + said
	}
	return out
}

var candidateID = regexp.MustCompile(`(?m)^([a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?): same `)

// CandidateIDs returns the ids of the candidates whose texts are lines of text: what a run was given
// is what stands in its first message, and not what the ledger has now.
func CandidateIDs(text string) (out []string) {
	for _, m := range candidateID.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}
