// SPDX-License-Identifier: Apache-2.0

// Package approval is the approval floor (00-decisions.md section 2.2; 03-c3-kernel.md section
// 8.3; ADR-066 decisions 1, 2, 5 and 6). Every write waits for a Ticket, which binds to the digest
// of its plan and to a tier. People decide on it through Decide, the one entry of every surface,
// and the quorum is counted here and nowhere else. The ledger of changes asks again with Recheck
// before it dispatches.
//
// The rules that no config takes away are functions of this package (rules.go, tiers.go), so they
// are the same for every provider.
package approval

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the approval key, class Ps: provider-bound, and for signed consumers alone.
var Key = kernel.NewKey[Approval]("approval", 0, kernel.ProviderBound(), kernel.Signed())

// The refusals, beside tenants.ErrNoTenant for a call with no handle and tenants.ErrDenied for a
// voter who lacks approvals.decide or a role that the tier asks for. None of them changes a ticket.
var (
	// ErrRequest refuses a request that Request.Check refuses.
	ErrRequest = errors.New("approval: the request is not valid")
	// ErrTaken refuses a request for a digest that is open for another requester, who could else
	// decide on what both asked for.
	ErrTaken = errors.New("approval: another person asks for this plan already")
	// ErrUnknown reports a ticket that the tenant does not have.
	ErrUnknown = errors.New("approval: no such ticket")
	// ErrCaller refuses a voter who is nobody, not verified, or of another tenant than the handle's.
	ErrCaller = errors.New("approval: the caller is not verified for the tenant")
	// ErrVote refuses a vote that is none, and one that names no source.
	ErrVote = errors.New("approval: the vote is not valid")
	// ErrRequester refuses the vote of the person who asked.
	ErrRequester = errors.New("approval: who asks has no vote")
	// ErrVoted refuses a second vote of one person, whatever surface it comes from.
	ErrVoted = errors.New("approval: the person has voted already")
	// ErrDigest refuses a vote on another digest than that of the ticket.
	ErrDigest = errors.New("approval: the vote is on another plan")
	// ErrClosed refuses a vote on a ticket that is decided or whose time is over.
	ErrClosed = errors.New("approval: the ticket is not open")
	// ErrRevision refuses a vote on a ticket that is not any more what the voter read (Ticket.Revision).
	// The same call is refused again: the person has to read the ticket anew.
	ErrRevision = errors.New("approval: the ticket is not the one that was read")
	// ErrPolicy refuses every call that could let a write through while the tier table of the
	// tenant cannot be read, is not valid, or asks less than that of the site.
	ErrPolicy = errors.New("approval: the tier table of the tenant does not hold")
	// ErrGate refuses a call for which a listener of Gates could not be asked: it is absent, late
	// or failed. The same call may pass later.
	ErrGate = errors.New("approval: the gate cannot say yes")
)

// Approval is what Key serves. Every call is for the tenant of the handle in ctx, and a ticket of
// another tenant is unknown. Each change of a ticket commits with its audit record and, where it
// changes the state or is a vote, with its event. Once the provider's activation is released every
// method returns an error that matches kernel.ErrInactive.
type Approval interface {
	// Request asks for the approval of a plan and returns its ticket, which is open, or denied
	// where a listener of Gates denies it. While a ticket for the digest is open there is no
	// second one: its requester gets it again, at the higher tier of the two.
	Request(ctx context.Context, r Request) (Ticket, error)
	// Decide records the vote of by, whom the provider of identities verified, on the ticket id.
	// The vote counts when by is verified, holds approvals.decide in the tenant and the roles of
	// the tier, is not the requester and has no vote on the ticket, which is open and has the
	// digest. A deny ends it, and so does a listener of Gates that denies when somebody approves;
	// one that raises puts it one tier higher than it was asked for. Where the tier asks for roles,
	// an earlier approval of somebody who lacks one is void. source is the id of the surface. Two
	// votes at once are counted one after the other.
	//
	// read is the Revision of the ticket that the person had before them, or "" from a surface that has
	// none. A ticket with another one takes no vote (ErrRevision), and nothing is written. What this very
	// vote brings about, as a listener that raises, does not refuse it.
	Decide(ctx context.Context, id string, by identities.Caller, v Vote, digest [32]byte, source string, read Revision) (Ticket, error)
	// Rule returns what the tier of t asks for by the table of the tenant as it is now: how many people, and
	// which roles each of them holds beside approvals.decide. It is ErrPolicy while the table does not hold.
	Rule(ctx context.Context, t Ticket) (Tier, error)
	// Recheck reads the bindings of everybody whose approval counts for the ticket and voids those
	// that are gone. An approved ticket whose quorum does not hold any more is open again, for the
	// time of its tier, with the votes that still count; where another ticket for the digest is open
	// by then, it is denied for ReasonSuperseded. A write needs a ticket that Recheck returned as
	// Approved just before it. An error says nothing of the ticket and is no approval.
	Recheck(ctx context.Context, id string) (Ticket, error)
	// Withdraw ends the open ticket id, because nobody asks for the write any more: it is denied for
	// ReasonWithdrawn. It is no vote, and says nothing of the plan. A ticket that has ended is returned as
	// it is, so that a caller may ask twice.
	Withdraw(ctx context.Context, id string) (Ticket, error)
	Get(ctx context.Context, id string) (Ticket, error)
	// List returns the tickets in state, or in any for "", the newest first and 1000 at most,
	// without their decisions.
	List(ctx context.Context, state State) ([]Ticket, error)
}

// Request is what an approval is asked for.
type Request struct {
	Digest      [32]byte     // of the plan (changes.Plan.Digest)
	ActionClass string       // the action of the plan, one word
	Targets     []entity.Ref // the target, then the blast radius
	Tier        int          // of the action, 0 to MaxTier: the size of the blast radius
	Requester   string       // the platform subject that asks, "<issuer>#<subject>"
	// Warning is what whoever decides has to know of the write beside its plan, on one line of at most
	// MaxWarning bytes, "" for nothing. It is shown and changes no rule.
	Warning string
	For     Matter // the zero Matter for a caller that does not say
}

// Matter is what a ticket stands for: the write or the decision that its digest is of. Whoever asks says it,
// so that a surface can show it to whoever votes. It changes no rule.
type Matter struct {
	Kind Kind   `json:"kind"`
	ID   string `json:"id,omitempty"` // of the change, the finding or the plugin
	// Says is what is decided, as names with their values and MaxSays bytes at most, where no other
	// definition shows it. A change says nothing here: its plan has the digest of the ticket.
	Says [][2]string `json:"says,omitempty"`
}

// Kind is what a Matter is.
type Kind string

// The kinds.
const (
	ForChange Kind = "change" // ID is the change that opened the ticket: others of the same plan may wait on it too
	ForRisk   Kind = "risk"   // a decision on the risk of a finding
	ForPurge  Kind = "purge"  // the data of a plugin is dropped
)

// MaxSays bounds the texts of a Matter together, in bytes.
const MaxSays = 8000

// MaxWarning bounds Request.Warning, in bytes.
const MaxWarning = 1000

// State is where a ticket stands. Open is the only one that a ticket leaves, but for Recheck.
type State string

// The states.
const (
	Open     State = "open"
	Approved State = "approved"
	Denied   State = "denied"
	Expired  State = "expired" // nobody decided in time, which denies the write too
)

// ReasonSuperseded is the reason of a ticket that Recheck ends because its quorum is gone while another
// ticket for the plan is open. Who still wants the write asks again, and gets that one.
const ReasonSuperseded = "approval: the quorum is gone, and another ticket for the plan is open"

// ReasonWithdrawn is the reason of a ticket that Withdraw ends.
const ReasonWithdrawn = "approval: the request is taken back"

// Vote is what a person says to a ticket.
type Vote string

// The votes.
const (
	VoteApprove Vote = "approve"
	VoteDeny    Vote = "deny"
)

// Ticket is a request with what became of it.
type Ticket struct {
	ID          string // lower-case letters and digits, 40 at most
	Digest      [32]byte
	ActionClass string
	Targets     []entity.Ref
	Requester   string
	Asked       int // the tier of the request
	Tier        int // the tier that it is decided at: Asked, or a higher one of the table or of Gates
	Quorum      int // how many distinct people have to approve
	State       State
	Reason      string // names the rows of Gates that denied it, or is ReasonSuperseded or ReasonWithdrawn, "" else
	Warning     string // of the request
	For         Matter // of the request that opened the ticket
	Decisions   []Decision
	Created     time.Time
	Expires     time.Time // while it is open: nobody decides on it from then on
}

// Decision is the vote of one person.
type Decision struct {
	Subject string // the platform subject, whom the quorum counts
	Vote    Vote
	Source  string // the id of the surface that it came through
	Void    bool   // the person lost the right to it: it counts no more, and may be given again
	At      time.Time
}

// Clone returns a copy of t that shares nothing with it.
func (t Ticket) Clone() Ticket {
	t.Targets, t.Decisions, t.For.Says = slices.Clone(t.Targets), slices.Clone(t.Decisions), slices.Clone(t.For.Says)
	return t
}

// Verdict is what a listener of Gates says to an approval.
type Verdict string

// The verdicts, the loosest first.
const (
	Allow Verdict = "allow" // it grants nothing: it only declines to restrict
	Raise Verdict = "raise" // decided one tier higher, MaxTier at most
	Deny  Verdict = "deny"
)

// GateRequest is what a listener learns: no parameter, and no state of the target.
type GateRequest struct {
	Digest      [32]byte
	ActionClass string
	Targets     []entity.Ref
	Requester   string
	At          time.Time // now, by the clock of the provider
}

// GateTime is how long the listeners of one check may take (ADR-066 decision 7).
const GateTime = 2 * time.Second

// Gates is the gate of an approval (07-c4-plugin-sdk.md section 3.4), for change windows, freezes
// and a rule of the tenant. It is asked when a request comes and each time somebody approves, since
// a freeze may begin in between.
var Gates = gate.New[GateRequest]("approval/gates", Key, []Verdict{Allow, Raise, Deny}, "window", "policy")

// Gate returns what Gates is asked about t.
func (t Ticket) Gate(now time.Time) GateRequest {
	return GateRequest{Digest: t.Digest, ActionClass: t.ActionClass, Targets: slices.Clone(t.Targets), Requester: t.Requester, At: now}
}

// The topics of the outbox events, each written in the transaction of what it reports. The payload
// is an Event as JSON.
const (
	// TopicRequested says that a ticket waits for votes: it is new, asks more than before, or is
	// open again after a Recheck.
	TopicRequested = "approval.requested"
	// TopicDecided says that somebody voted or that the ticket ended. State tells the two apart:
	// it stays open while the quorum is not there. Expired escalates its incident.
	TopicDecided = "approval.decided"
)

// ActionVoided is the action of the audit record of a vote that a Recheck voids. The records of all
// else have the topic of their event as the action. The object is the id of the ticket.
const ActionVoided = "approval.voided"

// Event is the payload of the topics. It names nobody: Get says who.
type Event struct {
	ApprovalID string `json:"approvalId"`
	Digest     string `json:"digest"` // in hex
	State      State  `json:"state"`
	Tier       int    `json:"tier"`
	Reason     string `json:"reason,omitempty"`
}

// Event returns the payload that reports t.
func (t Ticket) Event() Event {
	return Event{ApprovalID: t.ID, Digest: hex.EncodeToString(t.Digest[:]), State: t.State, Tier: t.Tier, Reason: t.Reason}
}
