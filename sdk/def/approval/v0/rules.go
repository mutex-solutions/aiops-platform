// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
)

// Check returns an error that matches ErrRequest, or nil.
func (r Request) Check() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{ErrRequest}, a...)...)
	}
	issuer, subject, ok := strings.Cut(r.Requester, "#")
	switch {
	case r.Digest == [32]byte{}:
		return bad("it names no plan")
	case !oneWord(r.ActionClass):
		return bad("%q is no action", r.ActionClass)
	case r.Tier < 0 || r.Tier > MaxTier:
		return bad("there is no tier %d", r.Tier)
	case !ok || issuer == "" || subject == "" || !text(r.Requester):
		return bad("the requester is no platform subject")
	case len(r.Warning) > MaxWarning || !text(r.Warning):
		return bad("its warning is no line of %d bytes at most", MaxWarning)
	case !r.For.valid():
		return bad("what it stands for is of no kind, or no text of %d bytes at most", MaxSays)
	case len(r.Targets) == 0:
		return bad("it names no target")
	}
	for _, t := range r.Targets {
		if t.String() == "" || t.KeyOnly() {
			return bad("%q is no target", t)
		}
	}
	return nil
}

func (m Matter) valid() bool {
	all := m.ID
	for _, x := range m.Says {
		all += x[0] + x[1]
	}
	lines := strings.NewReplacer("\n", "", "\t", "").Replace(all) // a reason that a person wrote has them
	return slices.Contains([]Kind{"", ForChange, ForRisk, ForPurge}, m.Kind) && (m.Kind != "" || all == "") && len(all) <= MaxSays && text(lines)
}

// Revision names a ticket as somebody read it. Two readings with one revision ask for the same: the plan, the
// tier asked for and in force, the quorum, the warning, the end, and the votes that count.
type Revision string

// Revision returns that of t, which has its decisions: a ticket out of List has another one.
func (t Ticket) Revision() Revision {
	votes := []string{}
	for _, d := range t.Decisions {
		if !d.Void {
			votes = append(votes, string(d.Vote)+" "+d.Subject)
		}
	}
	slices.Sort(votes)
	raw, _ := json.Marshal([]any{t.Digest, t.Asked, t.Tier, t.Quorum, t.Warning, t.For, t.Expires.UnixMicro(), votes}) // of numbers and texts: no error
	sum := sha256.Sum256(raw)
	return Revision(hex.EncodeToString(sum[:]))
}

// CheckVote refuses a vote before the ticket is read: ErrCaller for a voter whom the provider of
// identities did not verify for the tenant, and ErrVote.
func CheckVote(tenant string, by identities.Caller, v Vote, source string) error {
	switch {
	case by.Subject() == "" || !by.Verified() || by.Tenant() != tenant:
		return ErrCaller
	case v != VoteApprove && v != VoteDeny:
		return fmt.Errorf("%w: %q", ErrVote, v)
	case !oneWord(source):
		return fmt.Errorf("%w: it names no surface that it came through", ErrVote)
	}
	return nil
}

// Admits returns why the ticket takes no vote of subject on digest now, or nil.
func (t Ticket) Admits(subject string, digest [32]byte, now time.Time) error {
	switch {
	case t.Requester == subject:
		return ErrRequester
	case t.Digest != digest:
		return ErrDigest
	case t.State != Open:
		return fmt.Errorf("%w: it is %s", ErrClosed, t.State)
	case t.Over(now):
		return fmt.Errorf("%w: its time is over", ErrClosed)
	}
	for _, d := range t.Decisions {
		if d.Subject == subject && !d.Void {
			return ErrVoted
		}
	}
	return nil
}

// Over reports whether t is open and its time has ended.
func (t Ticket) Over(now time.Time) bool { return t.State == Open && !now.Before(t.Expires) }

// Approvers returns whose approval counts for t, sorted. Each counts once, whatever surface they came
// through, and the requester never.
func (t Ticket) Approvers() (who []string) {
	for _, d := range t.Decisions {
		if d.Vote == VoteApprove && !d.Void && d.Subject != t.Requester {
			who = append(who, d.Subject)
		}
	}
	slices.Sort(who)
	return slices.Compact(who)
}

// Holds reports whether as many people as the quorum asks for approve of t.
func (t Ticket) Holds() bool { return t.Quorum > 0 && len(t.Approvers()) >= t.Quorum }

// Settle returns the state that the votes on an open ticket put it in.
func (t Ticket) Settle() State {
	for _, d := range t.Decisions {
		if d.Vote == VoteDeny && !d.Void {
			return Denied
		}
	}
	if t.Holds() {
		return Approved
	}
	return Open
}

// Ruled reads a check of Gates. A Deny that a listener gave ends the ticket, for the reason that
// names its row. One that stands in the place of a listener that could not be asked is an error
// that matches ErrGate: nobody has decided, and nothing is approved.
func Ruled(d gate.Decision[Verdict]) (v Verdict, reason string, err error) {
	if d.Verdict != Deny {
		return d.Verdict, "", nil
	}
	var rows []string
	var faults []error
	for _, vote := range d.Votes {
		switch {
		case vote.Err != nil:
			faults = append(faults, vote.Err)
		case vote.Verdict == Deny:
			rows = append(rows, cmp.Or(vote.Row, "with no id"))
		}
	}
	if len(rows) == 0 {
		return Deny, "", fmt.Errorf("%w: %w", ErrGate, errors.Join(faults...))
	}
	return Deny, "approval/gates: denied by the row " + strings.Join(rows, ", "), nil
}

func text(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

// oneWord reports whether s is a name that code gives: not empty, with no space and no control.
func oneWord(s string) bool { return s != "" && text(s) && !strings.ContainsFunc(s, unicode.IsSpace) }
