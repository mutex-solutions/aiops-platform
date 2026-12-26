// SPDX-License-Identifier: Apache-2.0

// Package compliance is the definition of the findings of a tenant, the controls that they are
// measured by and the score (00-decisions.md section 4.1; 05-c3-pillars.md section 7; ADR-018). A
// scanner in the estate of a customer judges resources, and its results come in as signals. The
// provider of Key keeps a Finding for each result that did not pass, reads it against a catalogue
// of controls that the project wrote, and says how many of them pass.
//
// What a scanner wrote is shown only where its rule is known and free of a restricted source: every
// value that a method returns has passed that filter, so no reader needs one of its own. The score
// is named after the catalogue and claims nothing more.
package compliance

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the compliance key, class -: open provider and consumer (00-decisions.md section 4.1).
var Key = kernel.NewKey[Compliance]("compliance", 0)

// The refusals, beside tenants.ErrNoTenant for a call with no handle.
var (
	// ErrUnknown reports a finding or a control that the tenant does not have.
	ErrUnknown = errors.New("compliance: there is none of that id")
	// ErrRequest refuses a request that RiskRequest.Check refuses.
	ErrRequest = errors.New("compliance: the request is not valid")
	// ErrCaller refuses a request of nobody, of a caller who is not verified, or of one of another
	// tenant than the handle's.
	ErrCaller = errors.New("compliance: the caller is not verified for the tenant")
	// ErrNoSignOff refuses a request while nobody can sign it off, since the composition has no
	// provider of approval that is there.
	ErrNoSignOff = errors.New("compliance: nothing can sign a decision off now")
)

// Compliance is what Key serves. Every call is for the tenant of the handle in ctx. Once the
// provider's activation is released every method returns kernel.ErrInactive.
type Compliance interface {
	// Score returns the last score. It has no control evaluated where no scanner has said anything
	// yet, and is Stale where one of its sources is.
	Score(ctx context.Context) (Score, error)
	// Trend returns the last score of each of the last days, the newest first, days of them at most
	// and 1 to 400. Two scores compare only where they have the same Version. They have no Sources.
	Trend(ctx context.Context, days int) ([]Score, error)
	// Controls returns every control of the catalogue with its result, sorted by id.
	Controls(ctx context.Context) ([]Result, error)
	Control(ctx context.Context, id string) (Result, error)
	// Findings returns the findings that f names, sorted by id.
	Findings(ctx context.Context, f Filter) ([]Finding, error)
	Finding(ctx context.Context, id string) (Finding, error)
	// Request asks that a decision on the risk of an open finding be signed off, and returns it as
	// Requested, or as Refused where a rule of the tenant denies it at once. by is the one who asks
	// and has no vote on it. Asked again with nothing changed while it waits, it is the same one.
	Request(ctx context.Context, by identities.Caller, r RiskRequest) (Decision, error)
	// Decisions returns every decision on the finding, or on any for "", the newest first and 1000
	// at most. None is ever changed or removed.
	Decisions(ctx context.Context, finding string) ([]Decision, error)
}

// Catalogue is what a score is named after.
const Catalogue = "aiops baseline"

// Score is how many of the controls that something gave evidence for pass.
type Score struct {
	Name      string    `json:"name"`    // "aiops baseline, version 1"
	Version   int       `json:"version"` // of the catalogue
	Day       string    `json:"day,omitempty"`
	At        time.Time `json:"at,omitzero"` // when it was counted, zero where it never was
	Passed    int       `json:"passed"`
	Evaluated int       `json:"evaluated"`
	Accepted  int       `json:"accepted"` // the findings that fail or are excepted and are left out, since their risk is accepted
	Stale     bool      `json:"stale"`    // a source of it has said nothing for three intervals
	Sources   []Source  `json:"sources,omitempty"`
}

// NameOf is the name of a score by version n of the catalogue.
func NameOf(n int) string { return fmt.Sprintf("%s, version %d", Catalogue, n) }

// Source is a scanner of a cluster, with the last time that it listed all there is.
type Source struct {
	Cluster string        `json:"cluster"`
	Scanner string        `json:"scanner"`
	Listed  time.Time     `json:"listed,omitzero"` // zero where it never did
	Age     time.Duration `json:"age,omitempty"`   // of Listed, now
	Stale   bool          `json:"stale"`
}

// Control is an entry of the catalogue, in the words of the project.
type Control struct {
	ID        string   `json:"id"` // "<area>-<nn>", never given to another one; the id in control:<id>
	Title     string   `json:"title"`
	Statement string   `json:"statement"`
	Why       string   `json:"why"`
	Fix       string   `json:"fix"`
	Sources   []string `json:"sources"` // each an open one, with the number in it
	// Notice is what goes with a source wherever it is shown.
	Notice string `json:"notice,omitempty"`
	// Retired is the version of the catalogue that the control left with, 0 for one that is in it.
	Retired int `json:"retired,omitempty"`
}

// State is what a control came to.
type State string

// The states.
const (
	Passed State = "passed"
	Failed State = "failed"
	// NotEvaluated is a control that nothing gave evidence for, or that fails no more because somebody
	// excepted a finding in the scanner. It is not in the score.
	NotEvaluated State = "not_evaluated"
)

// Result is a control with what became of it.
type Result struct {
	Control
	State    State     `json:"state"`
	Open     int       `json:"open"`           // the findings that count
	Accepted int       `json:"accepted"`       // those that are left out, since their risk is accepted
	Since    time.Time `json:"since,omitzero"` // of the State
}

// Reason is why a finding was closed.
type Reason string

// The reasons.
const (
	Fixed Reason = "fixed" // the resource passes now
	Gone  Reason = "gone"  // the resource is not in a listing of all there is
	// Skipped is a rule that the scanner does not hold against the resource any more: somebody
	// excepted it there, or it does not apply. It is no fix.
	Skipped Reason = "skipped"
)

// NoControl is what stands for a rule that the catalogue has no control for.
const NoControl = "a rule with no control of ours"

// Finding is a result of a scanner that did not pass, as a reader may see it.
type Finding struct {
	ID      string `json:"id"` // one for each cluster, scanner, rule and resource
	Cluster string `json:"cluster"`
	Scanner string `json:"scanner"`
	Rule    string `json:"rule"` // the scanner's id of it
	Control string `json:"control,omitempty"`
	// Title is that of the control, or NoControl.
	Title string `json:"title"`
	// Text is what the scanner says, "" where its rule is not known to be free of a restricted
	// source.
	Text     string     `json:"text,omitempty"`
	Resource string     `json:"resource"` // "<namespace>/<kind>/<name>"
	Entity   entity.Ref `json:"entity,omitzero"`
	Severity string     `json:"severity,omitempty"`
	Open     bool       `json:"open"`
	Reason   Reason     `json:"reason,omitempty"` // of a closed one
	Accepted bool       `json:"accepted"`         // its risk is accepted now
	Opened   time.Time  `json:"opened"`
	Seen     time.Time  `json:"seen"` // the time of the last listing that had it
	Closed   time.Time  `json:"closed,omitzero"`
}

// Filter names findings. The zero Filter names the first 100 of all.
type Filter struct {
	Control string // the id of one
	Cluster string
	Open    bool   // the open ones alone
	After   string // those that follow this id, for the next page
	Limit   int    // at most; 0 is 100, and 1000 the most
}

// MaxPage bounds Filter.Limit.
const MaxPage = 1000

// Page is the number that f asks for.
func (f Filter) Page() int {
	if f.Limit < 1 {
		return 100
	}
	return min(f.Limit, MaxPage)
}

// Risk is what is decided of a risk.
type Risk string

// The decisions. Accept alone changes the score.
const (
	Accept   Risk = "accept"   // the risk is taken: the finding leaves the score until Expires
	Avoid    Risk = "avoid"    // what brings it will be given up
	Mitigate Risk = "mitigate" // it will be made smaller
)

// RiskRequest is a decision that somebody asks for.
type RiskRequest struct {
	Finding string    `json:"finding"`
	Risk    Risk      `json:"risk"`
	Reason  string    `json:"reason"`  // for who signs and for who reads it later: 1 to 2000 bytes
	Expires time.Time `json:"expires"` // from then on it holds no more: a year ahead at most
}

// The bounds of a request.
const (
	MaxReason = 2000
	MaxTerm   = 366 * 24 * time.Hour
)

// Check returns an error that matches ErrRequest, or nil.
func (r RiskRequest) Check(now time.Time) error {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrRequest, what) }
	switch {
	case r.Finding == "":
		return bad("it names no finding")
	case !slices.Contains([]Risk{Accept, Avoid, Mitigate}, r.Risk):
		return bad("risk is accept, avoid or mitigate")
	case strings.TrimSpace(r.Reason) == "" || len(r.Reason) > MaxReason || !utf8.ValidString(r.Reason) ||
		strings.ContainsFunc(r.Reason, func(c rune) bool { return unicode.IsControl(c) && c != '\n' && c != '\t' }):
		return bad("it gives no reason, or one that is no text of 2000 bytes at most")
	case !r.Expires.After(now) || r.Expires.Sub(now) > MaxTerm:
		return bad("it expires at a time that is over, or more than a year away")
	}
	return nil
}

// CheckCaller refuses who may not ask for the tenant.
func CheckCaller(tenant string, by identities.Caller) error {
	if by.Subject() == "" || !by.Verified() || by.Tenant() != tenant {
		return ErrCaller
	}
	return nil
}

// Standing is where a decision stands.
type Standing string

// The standings.
const (
	Requested Standing = "requested"
	Signed    Standing = "signed"
	Refused   Standing = "refused"
	Lapsed    Standing = "lapsed" // nobody signed it in time
)

// Decision is a request with what became of it.
type Decision struct {
	ID string `json:"id"`
	RiskRequest
	Requester string    `json:"requester"` // the platform subject, "<issuer>#<subject>"
	Approval  string    `json:"approval"`  // the id of its ticket
	Standing  Standing  `json:"standing"`
	SignedBy  []string  `json:"signedBy,omitempty"`
	Asked     time.Time `json:"asked"`
	Settled   time.Time `json:"settled,omitzero"`
}

// Holds reports whether d keeps its finding out of the score at now.
func (d Decision) Holds(now time.Time) bool {
	return d.Standing == Signed && d.Risk == Accept && now.Before(d.Expires)
}

var controlID = regexp.MustCompile(`^(workload|access|network|data|supply|platform)-[0-9]{2}$`)

// ValidID reports whether id is one of a control (ADR-018 decision 10).
func ValidID(id string) bool { return controlID.MatchString(id) }

// Ref is the correlation key of the control id, control:<id>, by which it has one incident.
func Ref(id string) (entity.Ref, error) {
	if !ValidID(id) {
		return entity.Ref{}, fmt.Errorf("compliance: %q is no id of a control", id)
	}
	return entity.New(entity.Control, id)
}
