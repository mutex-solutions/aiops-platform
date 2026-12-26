// SPDX-License-Identifier: Apache-2.0

// Package signals is the registry of the senders whose alerts, changes and findings the platform
// takes (00-decisions.md section 2.1 row 5; 07-c4-plugin-sdk.md sections 4.3 and 4.6; ADR-047
// decisions 78 to 80). A contribution parses one family of payloads and says how its sender
// signs, what the sender does with a busy answer and how its labels are spelled. The provider of
// Key does the rest, and is the only caller of a contribution: it says whose a request is, admits
// it, keeps the payload, acknowledges it, and only then has it parsed, maps the labels and stores
// the signals. No contribution sees a payload that was not admitted, and none sets the type of a
// signal or its correlation key.
package signals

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

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the signals registry, class -: open provider and consumer (00-decisions.md section 4.1).
var Key = kernel.NewKey[Registry]("signals", 0)

// The refusals of the registry, beside tenants.ErrNoTenant for a call with no handle.
var (
	// ErrRoute refuses a registration whose routes Route.Check refuses, or whose path is taken.
	ErrRoute = errors.New("signals: the route is not valid")
	// ErrPayload is in the error of Ingest.Parse for a payload that is none of the family, now or
	// ever: the group is kept as refused and is not parsed again, and the guard of the row takes
	// it for no failure. Any other error of Parse is one of the row, and the group comes again.
	ErrPayload = errors.New("signals: the payload is none of the family")
	// ErrMap refuses a label map or a word map (LabelMap.CheckDefault, Map.Check).
	ErrMap = errors.New("signals: the map is not valid")
	// ErrStale refuses a map that was written on a version which is not the last one.
	ErrStale = errors.New("signals: the map has changed since it was read")
	// ErrUnknown reports a signal, a group or a token that the tenant does not have.
	ErrUnknown = errors.New("signals: the tenant has none of that id")
)

// Kind is what a signal says that happened.
type Kind string

// The kinds.
const (
	Alert   Kind = "alert"   // something is wrong, or is well again
	Change  Kind = "change"  // somebody changed something outside this platform
	Finding Kind = "finding" // a scanner judged a resource
)

// State is where the thing that a signal is about stands. A change has happened and a finding that
// did not pass is open: both are Firing.
type State string

// The states.
const (
	Firing   State = "firing"
	Resolved State = "resolved"
)

// RawGroup is a payload as it was sent.
type RawGroup struct {
	Family, Suffix string // of the Route that it came by
	Body           []byte // at most MaxBody; a contribution does not change it
	Received       time.Time
}

// MaxBody bounds a payload (03-c3-kernel.md section 6). A sender that has more to say caps its
// payload and says how much it left out.
const MaxBody = 1 << 20

// Parsed is what one payload says.
type Parsed struct {
	Signals []Signal
	// Truncated is how many alerts the sender says that it left out.
	Truncated int
	// CompleteSnapshot says that the payload lists every finding of its Snapshot, so what it does
	// not list is gone (ADR-018). It is the sender's word and never worked out.
	CompleteSnapshot bool
	Snapshot         *Snapshot // of a payload of findings
}

// maxID bounds the ids that a payload gives, which are keys of a store.
const maxID = 1024

// Check returns why a provider keeps nothing of p, an error that matches ErrPayload, or nil. It
// names the field and says nothing of what is in it.
func (p *Parsed) Check() error {
	if p == nil {
		return fmt.Errorf("%w: it gives nothing", ErrPayload)
	}
	if p.Truncated < 0 || p.CompleteSnapshot && p.Snapshot == nil {
		return fmt.Errorf("%w: truncated is below 0, or a complete snapshot says not of what", ErrPayload)
	}
	years := func(all ...time.Time) bool { // that JSON has, in UTC and as they stand
		return !slices.ContainsFunc(all, func(t time.Time) bool {
			return min(t.Year(), t.UTC().Year()) < 0 || max(t.Year(), t.UTC().Year()) > 9999
		})
	}
	if p.Snapshot != nil && !years(p.Snapshot.TakenAt) {
		return fmt.Errorf("%w: its snapshot is of no year from 0 to 9999", ErrPayload)
	}
	id := func(s string) bool {
		return s != "" && len(s) <= maxID && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
	}
	for i, s := range p.Signals {
		bad := func(what string) error { return fmt.Errorf("%w: signals[%d] %s", ErrPayload, i, what) }
		switch {
		case s.Kind != Alert && s.Kind != Change && s.Kind != Finding:
			return bad("has no kind")
		case s.State != Firing && (s.State != Resolved || s.Kind == Change):
			return bad("has no state of its kind")
		case !id(s.SourceID) || !id(s.IdempotencyKey):
			return bad("has no id or no idempotency key, or one that is no id")
		case !years(s.StartsAt, s.EndsAt):
			return bad("starts or ends in no year from 0 to 9999")
		case (s.Kind == Change) != (s.Change != nil) || (s.Kind == Finding) != (s.Finding != nil):
			return bad("has not the detail of its kind")
		case s.Change != nil && !slices.Contains([]Outcome{Synced, Degraded, Failed}, s.Change.Outcome):
			return bad("is a change with no outcome")
		case s.Kind != Change && len(s.Targets) > 0:
			return bad("has targets and is no change")
		case slices.ContainsFunc(s.Targets, func(r entity.Ref) bool { return r.KeyOnly() || r == entity.Ref{} }):
			return bad("has a target that is no entity")
		}
	}
	return nil
}

// Snapshot says what a listing of findings is of.
type Snapshot struct {
	Cluster string    `json:"cluster"`
	Scanner string    `json:"scanner"`
	Scope   string    `json:"scope"` // a namespace, "_cluster", either with "/<kind>", or IndexScope
	TakenAt time.Time `json:"takenAt"`
	Scopes  []string  `json:"scopes,omitempty"` // of IndexScope: every scope that was listed
}

// IndexScope is the scope of the payload that names the scopes themselves (ADR-018 decision 5).
const IndexScope = "_index"

// Signal is one thing that a payload says. Its correlation key and its type are not here, since no
// contribution sets them.
type Signal struct {
	Kind  Kind  `json:"kind"`
	State State `json:"state"`
	// SourceID is the sender's own id of what the signal is about: a resolved signal has that of
	// the firing one.
	SourceID string `json:"sourceId"`
	// IdempotencyKey is one value for each occurrence of it, the same in every delivery: for an
	// alert the id with the time of its start, for a change what changed to what with which
	// outcome (05-c3-pillars.md section 6.1), for a finding the SourceID.
	IdempotencyKey string `json:"idempotencyKey"`
	// Labels are as the sender spells them.
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"` // texts for a reader
	StartsAt    time.Time         `json:"startsAt,omitzero"`
	EndsAt      time.Time         `json:"endsAt,omitzero"`
	URL         string            `json:"url,omitempty"` // where the sender shows it
	// Targets are the entities that a change says it landed on: each that the payload names, none
	// derived from another, and none of a key-only kind (ADR-025 decision 8).
	Targets []entity.Ref   `json:"targets,omitempty"`
	Change  *ChangeDetail  `json:"change,omitempty"`  // of a Change alone
	Finding *FindingDetail `json:"finding,omitempty"` // of a Finding alone
}

// Outcome is how a change ended.
type Outcome string

// The outcomes (05-c3-pillars.md section 6).
const (
	Synced   Outcome = "synced"
	Degraded Outcome = "degraded" // it is in place, and what it touched is not well
	Failed   Outcome = "failed"
)

// ChangeDetail says what was changed to what.
type ChangeDetail struct {
	Source   string  `json:"source"` // the kind of sender: a controller, a pipeline
	App      string  `json:"app"`    // what the sender calls it, which is no name of a service
	Revision string  `json:"revision"`
	Outcome  Outcome `json:"outcome"`
	Actor    string  `json:"actor,omitempty"`
	Summary  string  `json:"summary,omitempty"`
}

// FindingDetail is one result of a scanner, in its own words. Which of them a person may see is for
// its consumer to judge (ADR-018 decision 12).
type FindingDetail struct {
	Rule     string `json:"rule"` // the scanner's id of it
	Policy   string `json:"policy,omitempty"`
	Result   string `json:"result"` // pass, fail, warn, error or skip
	Severity string `json:"severity,omitempty"`
	Resource string `json:"resource"` // "<namespace>/<kind>/<name>", with no namespace "/<kind>/<name>"
	Message  string `json:"message,omitempty"`
	// Excepted says of a skip that somebody excepted the resource from the rule in the scanner. Where
	// it is false the rule does not apply, or the scanner does not say why it skips.
	Excepted bool `json:"excepted,omitempty"`
}

// Ingest is the contribution. Its methods may be called at once.
type Ingest interface {
	// Routes returns what Register reads once, for the life of the registration.
	Routes(ctx context.Context) (*RouteList, error)
	// Parse reads one payload that was admitted. It is a pure function of raw: the same payload
	// gives the same signals, and nothing is asked and nothing kept. It returns an error that
	// matches ErrPayload for a payload that is none of the family, and one that ctx or
	// kernel.ErrInactive gives. No error holds what the payload says. ctx carries the tenant.
	Parse(ctx context.Context, raw *RawGroup) (*Parsed, error)
}

// RouteList is the routes of a contribution, one for each family of payloads.
type RouteList struct{ Routes []Route }

// Route is where a family of payloads comes in and what its sender can do.
type Route struct {
	// Suffix is the end of the path /v1/ingest/<row-id>/<suffix>, "" for the row itself.
	Suffix string
	Family string
	Auth   Auth
	// Busy is what is answered when the platform takes no more: 429, which 0 stands for, or 503
	// for a sender that tries only a 5xx again. Both answers have Retry-After.
	Busy int
	// NoResolve says that the sender never says that a thing is well again.
	NoResolve bool
	// DefaultLabelMap maps the sender's labels before the maps of a tenant do.
	DefaultLabelMap LabelMap
}

// The busy answers.
const (
	Busy429 = 429
	Busy503 = 503
)

var word = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Check returns an error that matches ErrRoute, or nil.
func (l *RouteList) Check() error {
	if l == nil || len(l.Routes) == 0 {
		return fmt.Errorf("%w: there is none", ErrRoute)
	}
	for i, r := range l.Routes {
		bad := func(format string, a ...any) error {
			return fmt.Errorf("%w: routes[%d]: %s", ErrRoute, i, fmt.Sprintf(format, a...))
		}
		switch {
		case r.Suffix != "" && (!word.MatchString(r.Suffix) || len(r.Suffix) > 40):
			return bad("the suffix %q is not lower-case words with hyphens, of 40 characters at most", r.Suffix)
		case slices.ContainsFunc(l.Routes[:i], func(o Route) bool { return o.Suffix == r.Suffix }):
			return bad("the suffix %q is there twice", r.Suffix)
		case !word.MatchString(r.Family):
			return bad("the family %q is not lower-case words with hyphens", r.Family)
		case r.Busy != 0 && r.Busy != Busy429 && r.Busy != Busy503:
			return bad("busy is %d, not 429 or 503", r.Busy)
		}
		if err := r.Auth.check(); err != nil {
			return bad("%v", err)
		}
		if err := r.DefaultLabelMap.CheckDefault(); err != nil {
			return bad("%v", err)
		}
	}
	return nil
}

// BusyCode is the status of the busy answer.
func (r Route) BusyCode() int {
	if r.Busy == 0 {
		return Busy429
	}
	return r.Busy
}

// Prefix is where the paths of all routes begin.
const Prefix = "/v1/ingest/"

// Path is the path of the route of the row id.
func (r Route) Path(row string) string {
	if r.Suffix == "" {
		return Prefix + row
	}
	return Prefix + row + "/" + r.Suffix
}

// Registration says where a contribution is filed: its row and its name.
type Registration = tenants.Registration

// Registry is what Key serves. A call that reads or writes is for the tenant of the handle in ctx,
// and what another tenant has is ErrUnknown. Once the provider's activation is released every
// method returns kernel.ErrInactive or nothing.
type Registry interface {
	// Register adds i under name as an effect of c's fiber, labelled Label(name), and opens its
	// routes, which leave with it. The path has the id of the row of c, and name where no loader
	// mounted it. It returns ErrRoute, tenants.ErrName for an empty or taken name, and
	// kernel.ErrScope for a row in the tree of a tenant, for which the way to the
	// acknowledgement never waits.
	Register(c *kernel.Context, name string, i Ingest) error
	// Inventory returns every registration, sorted by name.
	Inventory() []Registration

	Get(ctx context.Context, id string) (Stored, error)
	// Latest returns the signal of the source id that the row saw last: whether an alert is well
	// again is its State. It needs no question to the sender.
	Latest(ctx context.Context, row, sourceID string) (Stored, error)
	// Group returns what one payload said when it was read last, also while it waits to be read
	// again. A group is kept for 30 days.
	Group(ctx context.Context, id string) (Group, error)

	// CreateToken makes a token that lets a sender in for the tenant, and returns it this once:
	// what is kept is its hash. name says whose it is, so that each sender has its own.
	CreateToken(ctx context.Context, name string) (Token, string, error)
	// RevokeToken ends a token with its next request.
	RevokeToken(ctx context.Context, id string) error
	// Tokens returns the tokens of the tenant, sorted by name.
	Tokens(ctx context.Context) ([]Token, error)

	// Map returns the last version of a map of the tenant, one with the version 0 and no entry
	// where there is none. row is that of a label map, "" for the one of every row.
	Map(ctx context.Context, kind MapKind, row string) (Map, error)
	// PutMap writes m, whose Version is the one that it was made from, as the next version and
	// returns that. It applies to the signals that come after it. It returns ErrMap or ErrStale.
	PutMap(ctx context.Context, m Map) (Map, error)
}

// Label is the ledger label of the registration of name.
func Label(name string) string { return "signals:" + name }

// Token is a credential of a sender, less its text.
type Token struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedBy string    `json:"createdBy,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// Group is a payload that was read.
type Group struct {
	ID, Row, Family  string
	Received         time.Time // the last time that it came
	Truncated        int
	CompleteSnapshot bool
	Snapshot         *Snapshot
	Signals          []Stored // in the order of the payload
}

// Stored is a signal as the platform keeps it. A signal that is sent again, with its key and its
// state, is the same one.
type Stored struct {
	Signal
	ID     string `json:"id"`
	Row    string `json:"row"`
	Family string `json:"family"`
	Group  string `json:"group"` // the last one that had it
	// Seen is when that group came.
	Seen time.Time `json:"seen"`
	// FirstResolved is when this alert's resolution was first heard. Until a repeat, Seen says it.
	FirstResolved time.Time `json:"firstResolved,omitzero"`
	// NoResolve is that of the route: no resolved signal follows this one.
	NoResolve bool `json:"noResolve,omitempty"`

	// Canonical are the labels under the names of CanonicalLabels, after the map of the family and
	// those of the tenant. The labels that a map gives to a kind of entity are in Entities.
	Canonical map[string]string `json:"canonical,omitempty"`
	Entities  []entity.Ref      `json:"entities,omitempty"`
	// SignalType is one of SignalTypes, lifted from a rule that ships with the platform, and "" for
	// every other one. RuleID and RulePack are of such a rule too.
	SignalType  string `json:"signalType,omitempty"`
	RuleID      string `json:"ruleId,omitempty"`
	RulePack    string `json:"rulePack,omitempty"`
	Pillar      string `json:"pillar"`
	Severity    string `json:"severity"`              // critical, high, warning or info
	Criticality string `json:"criticality,omitempty"` // that the tenant declares for the entity that the alert names
	// Maps are the versions of the maps that made this, which stay: a later map changes no signal
	// that is stored.
	Maps map[string]int `json:"maps,omitempty"`

	Placement Placement `json:"placement"` // of an alert
}

// Joined keeps what the later payload says of the same signal, whichever was read last.
// A repeat cannot move the end of an alert past a write. Only a firing in between
// starts another occurrence where the sender reuses the key (ADR-066, the addition of 2026-12-26).
// Two notices of one change may each name a part of what it landed on.
func Joined(old, s Stored, firing time.Time) Stored {
	if old.Seen.After(s.Seen) {
		old, s = s, old
	}
	if s.Kind == Alert && s.State == Resolved {
		first := s.Seen
		for _, x := range []Stored{old, s} {
			from := x.FirstResolved
			if from.IsZero() {
				from = x.Seen
			}
			if firing.Before(s.Seen) && from.Before(firing) {
				if x.Seen.Before(firing) {
					continue // the previous occurrence
				}
				from = firing // receipts on both sides leave the first one after it unknown
			}
			if from.Before(first) {
				first = from
			}
		}
		s.FirstResolved = first
	}
	for _, t := range old.Targets {
		if !slices.Contains(s.Targets, t) {
			s.Targets = append(slices.Clone(s.Targets), t)
		}
	}
	return s
}

// Placement is where correlate puts an alert (09-c3-estate-and-troubleshooting.md section 3.1).
type Placement struct {
	// Key is the correlation key. An alert with none belongs to no incident, as the beat of the
	// dead-man watch does.
	Key         entity.Ref `json:"key,omitzero"`
	Fingerprint string     `json:"fingerprint,omitempty"`
	// Rule is refresh, join or open, and what a listener adds. A firing alert whose end came later and
	// was read first is placed as that end is, so its rule says that it is over and its state does not.
	Rule     string `json:"rule,omitempty"`
	Priority string `json:"priority,omitempty"`
	Basis    string `json:"basis,omitempty"`  // of the priority, for the timeline
	Policy   string `json:"policy,omitempty"` // whether an investigation starts by itself
}

// TopicReceived is the topic of the event that is written with the signals of a group. It comes
// once for each time that the group was read, and a group that is sent again has the same signals,
// so a subscriber is idempotent on the id of a signal.
const TopicReceived = "signal.received"

// Received is the payload of TopicReceived. A subscriber reads the group itself. The counts let it
// leave out one that has nothing for it; a snapshot with no finding is a group with no signal.
type Received struct {
	Group    string `json:"group"`
	Row      string `json:"row"`
	Alerts   int    `json:"alerts"`
	Changes  int    `json:"changes"`
	Findings int    `json:"findings"`
	Snapshot bool   `json:"snapshot"`
}

// Admission is what a listener of Admit learns of a request.
type Admission struct {
	Row, Family string
	Bytes       int
}

// Verdict is what a listener of Admit says.
type Verdict string

// The verdicts, the loosest first.
const (
	Allow Verdict = "allow"
	Shed  Verdict = "shed" // the busy answer of the family
)

// The hooks. Admit is asked about each request of a tenant before anything is written, and only
// rows of process scope listen on it, so that no acknowledgement waits for a tree. Normalize wraps
// the owner's own maps: next returns the signal with the labels, the entities and the type set.
var (
	Admit     = gate.New[Admission]("signal/admit", Key, []Verdict{Allow, Shed}).ProcessOnly()
	Normalize = kernel.NewWaterfall[Stored, Stored]("signal/normalize", kernel.OwnedBy(Key))
)

// SignalTypes is the closed list of what a shipped rule says of its entity (ADR-026 decision 3).
func SignalTypes() []string { return []string{"down", "degraded", "failing", "saturated", "faulty"} }
