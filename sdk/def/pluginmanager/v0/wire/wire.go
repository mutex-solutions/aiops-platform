// SPDX-License-Identifier: Apache-2.0

// Package wire is how the plugin operations of a running process are written in the requests and
// the answers of /v1/admin/plugins (ADR-062 decisions 7, 28 and 29; ADR-067 decision 10): a result of
// the reload queue and the answer of a purge and of drained, each as JSON, and an error with the
// causes that a client decides on. It stands apart from pluginmanager, since operations, which that
// imports, names the types too.
//
// It is frozen-additive from the first release that ships it: a field or a cause is added and never
// changed or removed, a reader ignores a field that it does not know, and testdata/forms.golden
// holds every form that it has had.
package wire

import (
	"cmp"
	"encoding/hex"
	"errors"
	"slices"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// MaxRequest bounds the body of a request, and MaxScope the scope of a purge, as a plugin id is
// bounded: an owner and a name of at most 128 bytes each (ADR-048 decision 29).
const (
	MaxRequest = 4096
	MaxScope   = 128 + 1 + 128
)

// Request is the body of a request, of which a route reads the fields that are its own:
//
//	POST inspect           Spec, Index
//	POST search            Query
//	POST install           Spec, Digest, Index, AcceptLoss
//	POST enable, disable   Row, AcceptLoss
//	POST remove            ID, AcceptLoss
//	POST purge             ID, ExternalCleared
//
// No field names a tenant, a profile or who asks.
type Request struct {
	Spec   string `json:"spec,omitempty"`
	Index  string `json:"index,omitempty"`
	Digest string `json:"digest,omitempty"` // of the artifact that aiopsctl left under incoming/ of the home
	Row    string `json:"row,omitempty"`
	ID     string `json:"id,omitempty"` // of an artifact, or the scope of a purge
	Query  string `json:"query,omitempty"`
	// ExternalCleared are the external namespaces that the operator cleared by hand (ADR-042
	// decision 11), and AcceptLoss the definitions whose rows may be lost (ADR-066 decision 17).
	ExternalCleared []string `json:"externalCleared,omitempty"`
	AcceptLoss      []string `json:"acceptLoss,omitempty"`
}

// The causes of an error, a closed list. The first eleven are the errors of reload, one for each
// that the error matches; the next four are those of the route and of a purge that its approval
// does not let through; then come those of a purge, and the rest are what the library says of an
// operation. An error may have none.
const (
	CauseQueueFull    = "queue-full"
	CauseClosed       = "closed"
	CauseNested       = "nested"
	CauseUnknown      = "unknown"
	CauseAbandoned    = "abandoned"
	CauseVerdict      = "verdict"
	CauseDenied       = "denied"
	CauseRollback     = "rollback"
	CauseStateUnknown = "state-unknown"
	CauseNotDrained   = "not-drained"
	CauseNotCommitter = "not-committer"
	// CausePeer: nobody vouches for who asks, or who asks may not.
	CausePeer = "peer"
	// CauseBusy: the most requests are open already, or another writer has the home.
	CauseBusy = "busy"
	// CauseRequest: the request is not one of the route.
	CauseRequest = "request"
	// CauseApproval: the purge waits for its approval, or nobody can give it.
	CauseApproval = "approval"
	// CauseInUse: a row of the composition has the scope, and the text names the rows;
	// CauseNoReconciler: no provider of a kind that the scope has on record is composed, and
	// the text names the kind; CauseUnavailable: no durable row serves this process. Nothing
	// was purged after any of the three. CauseNotRecorded: a name that the operator cleared by hand is
	// not on record, the text names it, and nothing was written.
	CauseInUse        = "in-use"
	CauseNoReconciler = "no-reconciler"
	CauseUnavailable  = "unavailable"
	CauseNotRecorded  = "not-recorded"

	CauseRefused    = "refused"          // operations.ErrRefused: the rules refuse it, and nothing was written
	CauseRebuild    = "rebuild-required" // operations.ErrRebuildRequired: the change has the lines of dist.yaml
	CauseSubmission = "submission"       // operations.ErrSubmission: no result shows the change
	CauseNotStopped = "not-stopped"      // operations.ErrNotStopped: the unit of the change has the command
	CauseNotPurged  = "not-purged"       // operations.ErrNotPurged: the same purge finishes it
	CauseGit        = "git"              // operations.ErrLayer: a later layer controls the row (ADR-073 decision 21)

	// The install stops and other refusals of ADR-073.
	CauseUntrusted    = "untrusted"     // no trusted key signed the artifact for this id
	CauseGate         = "gate"          // the artifact does not fit this release or profile
	CauseTakenDown    = "taken-down"    // an index of the site took the digest down
	CauseInstalled    = "installed"     // the id is already installed
	CauseKeyChanged   = "key-changed"   // the id came by another key before
	CauseNotAdded     = "not-added"     // operations.ErrNotAdded: the site did not add this row
	CauseTwoPeople    = "two-people"    // operations.ErrTwoPeople: changing the row takes two people
	CauseUnreachable  = "unreachable"   // operations.ErrUnreachable: the registry does not give the artifact
	CauseConfig       = "config"        // operations.FieldError: the settings do not hold
	CauseChanged      = "changed"       // operations.ErrChanged: the settings no longer stand as read
	CauseSecretsWrite = "secrets-write" // changing these settings needs secrets.write
)

// causes maps each error of reload to its cause, in the order of the list.
var causes = []struct {
	err   error
	cause string
}{
	{reload.ErrQueueFull, CauseQueueFull}, {reload.ErrClosed, CauseClosed}, {reload.ErrNested, CauseNested},
	{reload.ErrUnknown, CauseUnknown}, {reload.ErrAbandoned, CauseAbandoned}, {reload.ErrVerdict, CauseVerdict},
	{reload.ErrDenied, CauseDenied}, {reload.ErrRollback, CauseRollback}, {reload.ErrStateUnknown, CauseStateUnknown},
	{reload.ErrNotDrained, CauseNotDrained}, {reload.ErrNotCommitter, CauseNotCommitter},
}

// Purged is what a purge dropped of Scope (ADR-062 decision 29). An empty list says that
// the registry held nothing of it; a line with no list is refused.
type Purged struct {
	Scope      string      `json:"scope"`
	Namespaces []Namespace `json:"namespaces"`
}

// Namespace is durable.Dropped: a namespace by its kind and by the name on record.
type Namespace struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Drained is launch.DrainedAnswer: what the running provider of one durable-class key
// said (ADR-062 decision 28). Only Drained is a yes.
type Drained struct {
	Key        string `json:"key"`
	Row        string `json:"row"`
	Plugin     string `json:"plugin"`
	Definition string `json:"definition,omitempty"`
	Registered bool   `json:"registered"`
	Drained    bool   `json:"drained"`
	Error      string `json:"error"`
}

// Error is an error with its causes. A client decides on the causes and prints
// the text.
type Error struct {
	Text   string   `json:"text"`
	Causes []string `json:"causes"`
}

// Has reports whether cause is among e's causes.
func (e *Error) Has(cause string) bool {
	if e == nil {
		return false
	}
	return slices.Contains(e.Causes, cause)
}

// Result is reload.Result field for field. Digests are lowercase hex, and Previous is
// the digest of the composition only: its rows hold row configs, which the client
// has in its files.
type Result struct {
	ID         reload.ID     `json:"id"`
	Source     string        `json:"source"`
	Status     reload.Status `json:"status"`
	Stage      reload.Stage  `json:"stage"`
	Error      *Error        `json:"error,omitempty"`
	Generation uint64        `json:"generation"`
	Digest     string        `json:"digest"`
	Previous   string        `json:"previous"`
	Admission  Admission     `json:"admission"`
	Plan       Plan          `json:"plan"`
	Applied    []Applied     `json:"applied"`
	Report     Report        `json:"report"`
	Rollback   *Rollback     `json:"rollback,omitempty"`
}

// Admission is launch.Admission.
type Admission struct {
	Denied []Denial `json:"denied"`
}

// Denial is launch.Denial.
type Denial struct {
	Row    string `json:"row"`
	Check  string `json:"check"`
	Reason string `json:"reason"`
}

// Plan is launch.Plan.
type Plan struct {
	From    string      `json:"from"`
	To      string      `json:"to"`
	Entries []PlanEntry `json:"entries"`
	Closure []string    `json:"closure"`
}

// PlanEntry is launch.PlanEntry.
type PlanEntry struct {
	ID          string   `json:"id"`
	Action      string   `json:"action"`
	Changed     []string `json:"changed"`
	ConfigPaths []string `json:"configPaths"`
}

// Applied is loader.Result.
type Applied struct {
	ID      string `json:"id"`
	Outcome string `json:"outcome"`
}

// Report is composition.Report.
type Report struct {
	Pass bool  `json:"pass"`
	Rows []Row `json:"rows"`
}

// Row is composition.RowReport.
type Row struct {
	ID      string `json:"id"`
	Outcome string `json:"outcome"`
	State   string `json:"state"`
	Detail  string `json:"detail"`
}

// Rollback is reload.Rollback.
type Rollback struct {
	Plan       Plan      `json:"plan"`
	Applied    []Applied `json:"applied"`
	Report     Report    `json:"report"`
	Generation uint64    `json:"generation"`
	Error      *Error    `json:"error,omitempty"`
}

// NewError returns an error with its causes.
func NewError(text string, causes ...string) *Error {
	return &Error{Text: text, Causes: append([]string{}, causes...)}
}

// EncodeError returns err with the causes it matches, nil for nil.
func EncodeError(err error) *Error {
	if err == nil {
		return nil
	}
	e := &Error{Text: err.Error(), Causes: []string{}}
	for _, c := range causes {
		if errors.Is(err, c.err) {
			e.Causes = append(e.Causes, c.cause)
		}
	}
	return e
}

// EncodeResult returns r as an answer carries it.
func EncodeResult(r reload.Result) Result {
	w := Result{
		ID: r.ID, Source: r.Op.Source, Status: r.Status, Stage: r.Stage, Error: EncodeError(r.Err),
		Generation: r.Generation, Digest: digest(r.Digest), Previous: digest(r.Previous.Digest),
		Admission: Admission{Denied: each(r.Admission.Denied, func(d launch.Denial) Denial {
			return Denial{Row: d.Row, Check: d.Check, Reason: d.Reason}
		})},
		Plan: plan(r.Plan), Applied: applied(r.Applied), Report: report(r.Report),
	}
	if b := r.Rollback; b != nil {
		w.Rollback = &Rollback{Plan: plan(b.Plan), Applied: applied(b.Applied), Report: report(b.Report),
			Generation: b.Generation, Error: EncodeError(b.Err)}
	}
	return w
}

// EncodeDrained returns as as an answer carries them, by key and then by row. An answer of a
// provider that registered no Drained(), or whose Drained() failed, is not true.
func EncodeDrained(as []launch.DrainedAnswer) []Drained {
	out := each(as, func(a launch.DrainedAnswer) Drained {
		return Drained{Key: a.Key, Row: a.Row, Plugin: a.Plugin, Definition: a.Definition, Registered: a.Registered,
			Drained: a.Drained && a.Registered && a.Err == "", Error: a.Err}
	})
	slices.SortFunc(out, func(a, b Drained) int { return cmp.Or(cmp.Compare(a.Key, b.Key), cmp.Compare(a.Row, b.Row)) })
	return out
}

func digest(d launch.Digest) string { return hex.EncodeToString(d[:]) }

func plan(p launch.Plan) Plan {
	return Plan{From: digest(p.From), To: digest(p.To), Closure: each(p.Closure, same),
		Entries: each(p.Entries, func(e launch.PlanEntry) PlanEntry {
			return PlanEntry{ID: e.ID, Action: string(e.Action), Changed: each(e.Changed, same), ConfigPaths: each(e.ConfigPaths, same)}
		})}
}

func applied(rs []loader.Result) []Applied {
	return each(rs, func(r loader.Result) Applied { return Applied{ID: r.ID, Outcome: string(r.Outcome)} })
}

func report(r composition.Report) Report {
	return Report{Pass: r.Pass, Rows: each(r.Rows, func(w composition.RowReport) Row {
		return Row{ID: w.ID, Outcome: w.Outcome, State: string(w.State), Detail: w.Detail}
	})}
}

func same(s string) string { return s }

// each maps in to a list that is never nil, so an answer has [] and not null.
func each[T, U any](in []T, f func(T) U) []U {
	out := make([]U, 0, len(in))
	for _, v := range in {
		out = append(out, f(v))
	}
	return out
}
