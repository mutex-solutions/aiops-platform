// SPDX-License-Identifier: Apache-2.0

// Package changes is the ledger of what the platform writes to a target (00-decisions.md section
// 2.2; 03-c3-kernel.md sections 5, 8.3 and 8.4; ADR-066 decisions 1, 5, 8 and 9). A write is a
// Plan first. The provider of Key keeps a Change for it, has it approved, and signs a ChangeToken
// when the approval still holds, the plan is still the one that was approved and no listener of
// PreDispatch objects. The token is the only thing that opens the way to a write credential, and
// it ends with the report of what became of the call.
//
// The ledger calls no executor: the dispatcher of executors plans, asks for the token, applies
// and reports (03-c3-kernel.md section 10, A16).
package changes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the changes key, class P: provider-bound and with an open consumer side.
var Key = kernel.NewKey[Changes]("changes", 0, kernel.ProviderBound())

// The refusals of the ledger, beside tenants.ErrNoTenant for a call with no handle.
var (
	// ErrPlan refuses a plan that Plan.Check refuses, a proposal of a rollback, for which the
	// ledger alone asks, and a dispatch with the plan of another request (Plan.Remakes).
	ErrPlan = errors.New("changes: the plan is not valid")
	// ErrCaller refuses a proposal of nobody, or of a caller of another tenant than the handle's.
	ErrCaller = errors.New("changes: the caller cannot propose for the tenant")
	// ErrUnknown reports a change that the tenant does not have.
	ErrUnknown = errors.New("changes: no such change")
	// ErrState refuses a dispatch of a change that is not approved, and to take back one whose token is out.
	ErrState = errors.New("changes: the change is not in a state for this")
	// ErrReturned reports a dispatch that stopped before anything was applied: the change is
	// pending_approval again, and Change.Reason says why.
	ErrReturned = errors.New("changes: the change went back for approval")
	// ErrToken refuses a token that is forged, spent, expired, of another tenant or from before
	// a restart of the provider.
	ErrToken = errors.New("changes: the token is not valid")
	// ErrWindow refuses a window that Window.Check refuses.
	ErrWindow = errors.New("changes: the window is not valid")
	// ErrOutcome refuses an outcome that Outcome.Check refuses.
	ErrOutcome = errors.New("changes: the outcome is not valid")
)

// Changes is what Key serves. Every call is for the tenant of the handle in ctx, and a change of
// another tenant is unknown. Once the provider's activation is released every method returns an
// error that matches kernel.ErrInactive.
type Changes interface {
	// Propose writes a change for p in the state planned, asks for its approval and returns it as
	// pending_approval. by is the requester, who has no say in the approval.
	Propose(ctx context.Context, by identities.Caller, p Plan) (Change, error)
	// Dispatch opens the way to apply an approved change. fresh is the plan made again now, and
	// for a rollback Change.Plan itself, which fixes what is undone and what is written: one with
	// another pre-state is ErrPlan and leaves the change as it was. The quorum of the approval has
	// to hold still, the digest has to be the approved one, and PreDispatch must not object: else
	// the change goes back, with fresh as its plan, and the error matches ErrReturned. A listener of
	// PreDispatch that is absent, late or failed decides nothing: where nobody else denies, the error
	// is another one, which wraps theirs, and the change stays approved, for a dispatch once the
	// listener is back. Then the pre-state of fresh is captured, the change is applying, and the token
	// is for this one call.
	// Of two dispatches at once one gets a token. A change whose token is void, after a restart of
	// the provider, is never applied again: it is uncertain with ExecutorLost. A ctx that ends
	// before there is a token leaves the change as it was.
	Dispatch(ctx context.Context, id string, fresh Plan) (ChangeToken, error)
	// Check returns what t is for, or an error that matches ErrToken. A write is refused unless
	// the digest of its plan is Claims.Digest.
	Check(ctx context.Context, t ChangeToken) (Claims, error)
	// Report records what became of the call that t was for, and spends t. It takes a token that
	// expired while the call ran. A change whose report does not come within the life of its token
	// and the time that a call may take is uncertain with ExecutorLost.
	Report(ctx context.Context, t ChangeToken, o Outcome) error
	// Withdraw takes back a change that nobody asks for any more: it is denied for the reason, and the
	// ticket that people vote on ends with it, unless another change waits on the same one. by is the platform
	// subject whose act it was, "" for the platform. It is ErrState for a change whose token is out or that
	// may have written, which goes on, and no error for one that was denied or expired before, so that a
	// caller may ask twice. A rollback that is taken back leaves its change failed.
	Withdraw(ctx context.Context, id, by, reason string) error
	Get(ctx context.Context, id string) (Change, error)
	// Told returns a change that a sender told of, as the ledger has it now, with no Match: TopicTold
	// names it. It returns ErrUnknown for an id that no sender told of.
	Told(ctx context.Context, id string) (Candidate, error)
	// List returns the changes that f names, the newest first.
	List(ctx context.Context, f Filter) ([]Change, error)
	// Candidates returns what was changed on what an incident is about, by this platform or as a
	// sender told, from the lookback of the provider before s.Began on: the nearest match first, the
	// newest first within one, and MaxCandidates at most. A change that wrote nothing is none, and so
	// is one that matches by its time alone.
	Candidates(ctx context.Context, s Scope) (Candidates, error)
	// Landed returns what was changed on one thing in a window of time, by this platform or as a sender
	// told, the newest first and with no Match. A change that wrote nothing is none. It returns
	// ErrWindow for a window that Window.Check refuses.
	Landed(ctx context.Context, w Window) (Landed, error)
}

// Change is an entry of the ledger.
type Change struct {
	// ID has lower-case letters, digits and hyphens between them, 40 at most: a mechanism of
	// credentials names what it makes for the change by it (ADR-019 decision 4).
	ID string
	// Plan is the plan that the last approval was asked for, with the pre-state that the last
	// dispatch captured.
	Plan  Plan
	State State
	// Reason says why the change is in State, for its timeline: a refusal, an error, or one of
	// Unreadable, ExecutorLost, NoData and Superseded where it is uncertain. The words of an executor are
	// in it as the provider keeps them, which scrubs and bounds them.
	Reason string
	// Verdict is the one verdict of a change that was applied or may have been, "" before it.
	Verdict Verdict
	// Requester is the platform subject that proposed it, for a rollback that of the failed change.
	Requester string
	// Tier is what the approval is asked at: that of the plan, or a higher one that a listener of
	// PreDispatch asked for.
	Tier    int
	Receipt *Receipt // of an applied change
	Created time.Time
	// Updated is when State began, or when a change that is pending_approval lost its ticket to
	// another one. A change is approved since the last vote that its quorum took, however late the
	// ledger heard of that.
	Updated time.Time
	// Applied is when the receipt came, and the zero time before that.
	Applied time.Time
}

// Filter names changes. The zero Filter names all of the tenant.
type Filter struct {
	States     []State // any of them; none is every state
	RollbackOf string  // the rollbacks of this change alone
	After      string  // the older ones than the change with this id, for the next page
	Limit      int     // at most; 0 is 100
}

// State is where a change stands (03-c3-kernel.md section 8.4).
type State string

// The states.
const (
	Planned         State = "planned"
	PendingApproval State = "pending_approval"
	Approved        State = "approved"
	Applying        State = "applying"
	Applied         State = "applied"
	Verifying       State = "verifying"
	Completed       State = "completed"
	Denied          State = "denied"
	Expired         State = "expired"
	Uncertain       State = "uncertain"
	Failed          State = "failed"
	RollingBack     State = "rolling_back"
	RolledBack      State = "rolled_back"
)

// moves are the moves that a change can make, and there is no other one. A rollback is a change
// of its own: with its approval the failed one is rolling_back, with its end rolled_back, and
// where it does not complete the failed one is failed again.
var moves = map[State][]State{
	Planned:         {PendingApproval},
	PendingApproval: {Approved, Denied, Expired},
	Approved:        {Applying, PendingApproval},
	Applying:        {Applied, PendingApproval, Failed, Uncertain},
	Applied:         {Verifying},
	Verifying:       {Completed, Failed, Uncertain},
	Failed:          {RollingBack},
	RollingBack:     {RolledBack, Failed},
}

// States returns every state.
func States() []State {
	return []State{Planned, PendingApproval, Approved, Applying, Applied, Verifying, Completed, Denied, Expired, Uncertain, Failed, RollingBack, RolledBack}
}

// Wrote reports whether a change in s wrote to its target, or may have.
func (s State) Wrote() bool {
	return !slices.Contains([]State{Planned, PendingApproval, Approved, Denied, Expired}, s)
}

// To reports whether a change can go from s to next.
func (s State) To(next State) bool { return slices.Contains(moves[s], next) }

// Verdict is what the checks after a write say of it: a closed list (03-c3-kernel.md section 8.3).
type Verdict string

// The verdicts.
const (
	VerdictCleared      Verdict = "cleared"       // the condition is gone: the change completes
	VerdictStillPresent Verdict = "still_present" // written, and the condition remains: it completes
	VerdictFailed       Verdict = "failed"        // the write did not take: the rollback policy starts
	VerdictUncertain    Verdict = "uncertain"     // code cannot tell: a person is asked, and nothing rolls back
)

// The reasons of an uncertain change, a closed list too.
const (
	Unreadable   = "unreadable"    // the read-back could not read the target
	ExecutorLost = "executor_lost" // the executor missed its deadline or was lost
	NoData       = "no_data"       // nothing says whether the condition remains
	Superseded   = "superseded"    // a later change of the ledger wrote to the target, which shows that one
)

// State returns the state that v ends a verification in.
func (v Verdict) State() State {
	switch v {
	case VerdictCleared, VerdictStillPresent:
		return Completed
	case VerdictFailed:
		return Failed
	}
	return Uncertain
}

// ChangeToken is the signed permission for one call of one change. It is opaque, and whoever
// holds it can report for the call, so no text of it reaches a log: only string(t) does.
type ChangeToken string

// Format prints no token, whatever the verb.
func (ChangeToken) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, "change token") }

// MarshalText writes no token.
func (ChangeToken) MarshalText() ([]byte, error) { return []byte("change token"), nil }

// Claims is what a token is for.
type Claims struct {
	ChangeID string
	Digest   [32]byte // of the plan that is approved
	Action   string
	Target   entity.Ref
	Rollback bool // the call is Rollback and not Apply
	Expires  time.Time
}

// Receipt is what an executor says that it did.
type Receipt struct {
	Ref    string // what the target calls the write: a revision, a request id
	Detail string // for the timeline: no credential and no personal data
}

// Result is what became of a call.
type Result string

// The results.
const (
	ResultApplied Result = "applied" // there is a receipt: the checks begin
	ResultRefused Result = "refused" // nothing was written: the change goes back for approval, with no verdict
	ResultFailed  Result = "failed"  // the executor began to act and failed: the rollback policy starts
	ResultLost    Result = "lost"    // nobody knows: the change is uncertain with ExecutorLost, and nothing rolls back
)

// Outcome is a Result with its receipt or its reason.
type Outcome struct {
	Result  Result
	Receipt *Receipt // of ResultApplied alone
	Reason  string   // of ResultRefused and ResultFailed; it holds no credential
}

// Check returns an error that matches ErrOutcome, or nil.
func (o Outcome) Check() error {
	switch {
	case !slices.Contains([]Result{ResultApplied, ResultRefused, ResultFailed, ResultLost}, o.Result):
		return fmt.Errorf("%w: %q is no result", ErrOutcome, o.Result)
	case (o.Result == ResultApplied) != (o.Receipt != nil):
		return fmt.Errorf("%w: an applied change has a receipt, and no other has", ErrOutcome)
	case (o.Result == ResultRefused || o.Result == ResultFailed) != (o.Reason != ""):
		return fmt.Errorf("%w: a refusal and a failure have a reason, and nothing else has", ErrOutcome)
	}
	return nil
}

// Ruling is what a listener of PreDispatch says to a dispatch.
type Ruling string

// The rulings, the loosest first.
const (
	Allow Ruling = "allow"
	Raise Ruling = "raise" // approved at one tier more than the plan's, 3 at most
	Deny  Ruling = "deny"
)

// GateRequest is what a listener learns of a change: no parameter and no state of the target.
type GateRequest struct {
	Digest      [32]byte
	ActionClass string       // the action of the plan
	Targets     []entity.Ref // the target, then the blast radius
	Requester   string       // the platform subject
}

// PreDispatch is the gate before a token is signed (07-c4-plugin-sdk.md section 3.4), for change
// windows, freezes and a rule of the tenant. A change that it denies goes back for approval. One
// that it raises does too, unless the ticket that people approved was of the raised tier already. A
// check takes two seconds at most (ADR-066 decision 7).
var PreDispatch = gate.New[GateRequest]("change/pre-dispatch", Key, []Ruling{Allow, Raise, Deny}, "window", "policy")

// Request returns what PreDispatch asks about c with the plan p.
func (c Change) Request(p Plan) GateRequest {
	return GateRequest{Digest: p.Digest(), ActionClass: p.Action, Targets: append([]entity.Ref{p.Target}, p.Blast...), Requester: c.Requester}
}

// RaisedTier is the tier that a change of the plan p has to be approved at once a listener raises it.
func (p Plan) RaisedTier() int { return min(p.Tier+1, MaxTier) }

// The topics of the outbox events that the provider of Key writes in the transaction of the state
// that they report. The payload of each is an Event as JSON, but for the last.
const (
	TopicApproved = "change.approved" // the change may be dispatched
	TopicApplied  = "change.applied"
	TopicVerdict  = "change.verdict"  // it has ended, with a verdict or with none, but for the end of its ticket, of which approval tells
	TopicReturned = "change.returned" // it is pending_approval again
	// TopicTold is that of a change that a sender told of, whenever it tells: the payload is a Candidate
	// with no Match, in the words of the sender, which whoever lets them out of the platform scrubs. It says
	// how the change stood then, and Changes.Told how it stands.
	TopicTold = "change.told"
)

// Event is the payload of the topics.
type Event struct {
	ChangeID string  `json:"changeId"`
	State    State   `json:"state"`
	Verdict  Verdict `json:"verdict,omitempty"`
	Reason   string  `json:"reason,omitempty"`
}

// Event returns the payload that reports c.
func (c Change) Event() Event {
	return Event{ChangeID: c.ID, State: c.State, Verdict: c.Verdict, Reason: c.Reason}
}

// TargetKind is what an action accepts and a mechanism of credentials serves: the kind of an
// entity reference, and for a host its form as well (ADR-019 decisions 7 and 9).
type TargetKind string

// KindOf returns the kind of target that r is, "" for one that is none.
func KindOf(r entity.Ref) TargetKind {
	k := TargetKind(r.Kind())
	if r.Kind() == entity.Host {
		k += TargetKind(":" + r.Parts()[0])
	}
	if !k.Valid() {
		return ""
	}
	return k
}

// TargetKinds returns every kind of target. A reference of a key-only kind is none.
func TargetKinds() []TargetKind {
	out := []TargetKind{TargetKind(entity.Service), TargetKind(entity.Cluster), TargetKind(entity.Namespace), TargetKind(entity.Workload), TargetKind(entity.Datastore), TargetKind(entity.Device)}
	for _, form := range entity.HostForms() {
		out = append(out, TargetKind(entity.Host)+":"+TargetKind(form))
	}
	return out
}

// Valid reports whether k is a kind of target.
func (k TargetKind) Valid() bool { return slices.Contains(TargetKinds(), k) }
