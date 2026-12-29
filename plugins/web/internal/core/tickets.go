// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"
	"slices"
	"strings"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The page of a ticket is read before it is decided (ADR-072 decisions 15 and 16). It has buttons only where
// it shows whole what the ticket stands for, and a vote names the revision of what was shown.

const (
	ticketsPath = "/ui/approvals"
	voteSource  = "web"    // of a vote that came through here
	maxVote     = 16 << 10 // of the form of a vote, in bytes
	waitingMost = 100      // changes that wait for a vote, among which the page looks for those of a ticket
)

//kernelcheck:allow-var a table, which nothing writes
var ticketStates = map[approval.State]mark{approval.Open: {"Waits for votes", "warn"}, approval.Approved: {"Approved", "ok"},
	approval.Denied: {"Denied", "error"}, approval.Expired: {"Not approved in time", "error"}}

func ticketState(t approval.Ticket, now time.Time) mark {
	if t.Over(now) {
		return mark{"Its time is over", "error"}
	}
	if m, ok := ticketStates[t.State]; ok {
		return m
	}
	return mark{string(t.State), ""}
}

// names are the names of the plans that wait for a vote, by their digest. A ticket has the action of its plan
// alone, and that of a rollback is the action that it undoes.
func (a *asker) names() map[[32]byte]string {
	out := map[[32]byte]string{}
	waiting, _ := a.waitingChanges()
	for _, c := range waiting {
		out[c.Plan.Digest()] = c.Plan.Name()
	}
	return out
}

// waitingChanges are the newest changes that wait for a vote, or why they cannot be read.
func (a *asker) waitingChanges() ([]changes.Change, string) {
	if no := a.refused(tenants.IncidentsView); no != "" {
		return nil, no
	}
	d, ok := a.r.changes.get()
	if !ok {
		return nil, a.failed("changes", nil)
	}
	list, err := d.List(a.ctx, changes.Filter{States: []changes.State{changes.Planned, changes.PendingApproval}, Limit: waitingMost})
	if err != nil {
		return nil, a.failed("changes", err)
	}
	return list, ""
}

type ticketsPage struct {
	Tickets part[ticket]
	All     bool
}

func (r *row) ticketList(w nethttp.ResponseWriter, q *nethttp.Request) {
	a, p := r.asks(q), ticketsPage{All: q.URL.Query().Get("all") != ""}
	state := approval.Open
	if p.All {
		state = ""
	}
	p.Tickets = a.tickets(state)
	r.render(w, nethttp.StatusOK, "tickets", "page", a.frame("Tickets", "Changes", p))
}

type vote struct {
	Who       string
	Yes, Void bool
	At        time.Time
}

// unlike is one thing that a ticket had when a person read it and has not any more. Who begins the sentence.
type unlike struct{ Who, Text string }

// read is what a form keeps of the ticket that it was written for, so that the page can say what is different.
// It is worth something only where the revision that comes with it is that of the ticket with these values.
type read struct {
	Asked, Tier, Quorum int
	Ends                time.Time
	Votes               []approval.Decision // that counted
}

type ticketPage struct {
	ID, Title, Kind, About string
	Action                 string // the one that the ticket names, for a page with no plan
	State                  mark
	Open                   bool
	Plan                   *plan
	Change                 string   // the one that an approval is for
	Others                 []string // the changes that wait on the ticket beside it
	Unsure                 bool     // whether there are others is not known
	NoPlan                 string   // why the plan is not shown
	Says                   [][2]string
	Targets                []string
	Warning, Requester     string
	Created, Ends          time.Time
	Tier, Need, Have, Lack int
	Roles                  []string
	NoRule                 string // why the rule of the tier is not known
	Votes                  []vote
	Mine                   *vote
	Reason                 string
	For                    *because

	NoVote                        string // why there are no buttons
	Digest, Print, Revision, Read string // of the form
	Told                          string // why the last vote was not taken
	Unlike                        []unlike
	Again                         bool // the person has to say that they read what is different
}

func (r *row) ticket(w nethttp.ResponseWriter, q *nethttp.Request) {
	r.ticketPage(w, q, nethttp.StatusOK, "", nil)
}

// ticketPage writes the page of a ticket as it is now. told says what became of a vote that was not taken, ""
// for none, and stands too where the ticket cannot be shown. more adds to the page what follows from it.
func (r *row) ticketPage(w nethttp.ResponseWriter, q *nethttp.Request, code int, told string, more func(*ticketPage, approval.Ticket)) {
	a, id := r.asks(q), q.PathValue("id")
	and := func(says string) string { return strings.TrimSpace(told + " " + says) }
	if no := a.refused(tenants.ApprovalsRead); no != "" {
		r.message(w, a, nethttp.StatusForbidden, "No right", and(no))
		return
	}
	d, ok := r.approval.get()
	if !ok {
		r.message(w, a, nethttp.StatusServiceUnavailable, "Not available", and(a.failed("approvals", nil)))
		return
	}
	t, err := approval.Ticket{}, approval.ErrUnknown
	if ticketID.MatchString(id) {
		t, err = d.Get(q.Context(), id)
	}
	switch {
	case errors.Is(err, approval.ErrUnknown):
		r.message(w, a, nethttp.StatusNotFound, "Not found", cmp.Or(told, "There is no such ticket."))
		return
	case err != nil:
		r.message(w, a, nethttp.StatusServiceUnavailable, "Not available", and(a.failed("approvals", err)))
		return
	}
	p := a.ticketOf(d, t)
	f := a.frame(p.Title, "Changes", p)
	if p.Told = told; told != "" {
		more(p, t)
		f.Watch = 0 // the page at this address does not have what is told, so it would differ from itself
	}
	r.render(w, code, "ticket", "page", f)
}

// ticketOf is t for the person who asks, with buttons only where they may vote on what they see.
func (a *asker) ticketOf(d approval.Approval, t approval.Ticket) *ticketPage {
	now := a.r.clk.Now()
	p := &ticketPage{ID: t.ID, Title: "Ticket " + t.ID, Kind: string(t.For.Kind), About: t.For.ID, Action: t.ActionClass, State: ticketState(t, now), Open: t.State == approval.Open && !t.Over(now), Requester: t.Requester,
		Created: t.Created, Ends: t.Expires, Tier: t.Tier, Need: t.Quorum, Have: len(t.Approvers()), Reason: t.Reason, Digest: hex.EncodeToString(t.Digest[:]), Revision: string(t.Revision())}
	p.Print = strings.Join([]string{p.Digest[:4], p.Digest[4:8], p.Digest[8:12], p.Digest[12:16]}, " ")
	shown := a.standsFor(p, t)
	var cut bool
	p.Warning, cut = whole(t.Warning)
	shown = shown && !cut
	who, _ := identities.FromContext(a.ctx)
	for _, x := range t.Decisions {
		v := vote{x.Subject, x.Vote == approval.VoteApprove, x.Void, x.At}
		p.Votes = append(p.Votes, v)
		if x.Subject == who.Subject() {
			p.Mine = &v
		}
	}
	if !p.Open {
		return p
	}
	rule, err := d.Rule(a.ctx, t)
	if err != nil {
		a.r.log.WarnContext(a.ctx, "the rule of a ticket cannot be read", "error", err)
		p.NoRule = "Who may vote is not known: the rules of this tenant on approvals do not hold, or cannot be read. Nobody can vote until they do."
	}
	p.Roles, p.Need = rule.Roles, max(t.Quorum, rule.Approvers)
	p.Lack = max(p.Need-p.Have, 0)
	switch no := a.refused(tenants.ApprovalsDecide); {
	case t.Requester == who.Subject():
		p.NoVote = "You asked for this, so you have no vote on it. Another person has to decide."
	case no != "":
		p.NoVote = "You have no vote here. " + no
	case !who.Verified():
		p.NoVote = "You have no vote here: your issuer does not vouch for who you are."
	case p.Mine != nil && !p.Mine.Void:
		p.NoVote = "You have voted, and a vote is not taken back."
	case p.NoRule != "":
		p.NoVote = "Nobody can vote now."
	case !shown:
		p.NoVote = "This page cannot show all that the ticket stands for, so it takes no vote on it. aiopsctl approvals show " + t.ID + " may show more."
	default:
		count := slices.DeleteFunc(slices.Clone(t.Decisions), func(d approval.Decision) bool { return d.Void })
		if kept, err := json.Marshal(read{t.Asked, t.Tier, t.Quorum, t.Expires, count}); err == nil && len(kept) < maxVote/4 { // else the page cannot say what is different, and the vote is as safe
			p.Read = string(kept)
		}
	}
	return p
}

// standsFor writes into p what t is for. It reports whether that is there whole: a plan whose digest, computed
// here, is that of the ticket, or the words that a ticket on something else has itself.
func (a *asker) standsFor(p *ticketPage, t approval.Ticket) bool {
	said := a.texts(p, t.For.Says)
	for _, r := range t.Targets {
		p.Targets = append(p.Targets, r.String())
	}
	switch t.For.Kind {
	case approval.ForRisk:
		p.Title = "May this decision on a risk stand?"
		return said && len(p.Says) > 0
	case approval.ForPurge:
		p.Title = "May the data of " + t.For.ID + " be dropped?"
		return said && len(p.Says) > 0
	}
	var c *changes.Change
	waiting, note := []changes.Change(nil), ""
	if p.Open { // one ticket of a plan is open at a time, so whoever waits with this plan waits on this one
		waiting, note = a.waitingChanges()
		p.Unsure = note != "" || len(waiting) >= waitingMost
	}
	for i := len(waiting) - 1; i >= 0; i-- { // the oldest first, and an approval is for that one
		switch x := &waiting[i]; {
		case !waitsOn(*x, t):
		case c == nil:
			c = x
		default:
			p.Others = append(p.Others, x.ID)
		}
	}
	if d, ok := a.r.changes.get(); c == nil && ok && t.For.ID != "" && a.refused(tenants.IncidentsView) == "" {
		x, err := d.Get(a.ctx, t.For.ID)
		switch {
		case err == nil && waitsOn(x, t):
			c = &x
		case err == nil:
			note = "The change " + t.For.ID + " has another plan by now than the one that this ticket is on."
		case !errors.Is(err, changes.ErrUnknown):
			note = a.failed("changes", err)
		}
	}
	if c == nil {
		p.NoPlan = cmp.Or(note, "No change that this page can find has the plan of this ticket.")
		if no := a.refused(tenants.IncidentsView); no != "" {
			p.NoPlan = "What is written: " + no
		}
		return false
	}
	p.Plan, p.Change = planOf(c.Plan), c.ID
	on := p.Plan.Target
	if parts := c.Plan.Target.Parts(); len(parts) > 0 {
		on = parts[len(parts)-1]
	}
	p.Title = "May " + p.Plan.Action + " run on " + on + "?"
	p.For = a.because(c.ID)
	return said && len(p.Says) == 0 && !p.Plan.Cut // words beside a plan would be on no screen
}

// texts copies the words of a ticket, and reports whether they are there whole.
func (a *asker) texts(p *ticketPage, says [][2]string) bool {
	all := true
	for _, x := range says {
		if x[1] == "" {
			continue
		}
		name, cut := whole(x[0])
		value, cut2 := whole(x[1])
		p.Says = append(p.Says, [2]string{name, value})
		all = all && !cut && !cut2
	}
	return all
}

// decide takes a vote from the form of the page. It is the call of approval.Decide with the checks of
// POST /v1/approvals/{id}:decide, and with the revision that the form was written for. A vote that is taken
// ends in a redirect to the ticket. One that is refused has written nothing: the page then says why, under the
// code of the refusal, and nothing sends the vote again. Where the store failed, it says that nobody knows.
func (r *row) decide(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	form, code, no := r.sent(w, q, maxVote)
	if no != "" {
		r.message(w, a, code, "Refused", no+" Nothing was done.")
		return
	}
	one := func(name string) string { // of the body alone, and there once
		if v := form[name]; len(v) == 1 {
			return v[0]
		}
		return ""
	}
	id, says, seen := q.PathValue("id"), approval.Vote(one("vote")), approval.Revision(one("revision"))
	digest, err := hex.DecodeString(one("digest"))
	// With no revision approval.Decide would vote on the ticket as it is, whatever the person saw.
	if err != nil || len(digest) != 32 || len(seen) != 64 || says != approval.VoteApprove && says != approval.VoteDeny || !ticketID.MatchString(id) {
		r.message(w, a, nethttp.StatusBadRequest, "Refused", "This is not the form of a ticket. Nothing was done. Open the ticket again.")
		return
	}
	d, ok := r.approval.get()
	if !ok {
		r.message(w, a, nethttp.StatusServiceUnavailable, "Not available", a.failed("approvals", nil)+" Nothing was done.")
		return
	}
	by, _ := identities.FromContext(q.Context()) // approval refuses nobody's vote
	_, err = d.Decide(q.Context(), id, by, says, [32]byte(digest), voteSource, seen)
	if err == nil {
		nethttp.Redirect(w, q, ticketsPath+"/"+id, nethttp.StatusSeeOther)
		return
	}
	code, told := refusal(err)
	if code == nethttp.StatusServiceUnavailable {
		r.log.WarnContext(q.Context(), "a vote was not taken", "error", err)
	}
	r.ticketPage(w, q, code, told, func(p *ticketPage, t approval.Ticket) {
		switch {
		case errors.Is(err, approval.ErrRevision) || errors.Is(err, approval.ErrDigest):
			p.Again = p.NoVote == ""
			p.Unlike = differs(one("read"), seen, t)
		case p.Mine != nil && !p.Mine.Void && (errors.Is(err, approval.ErrVoted) || errors.Is(err, approval.ErrClosed)):
			// The first of two presses may have decided the ticket, and nobody may read that it was lost.
			p.Told = "You have voted on this ticket before, and that vote counts, as it stands below. This second one was not taken."
		}
	})
}

// refusal is the code of a vote that was not taken, and what the person reads.
func refusal(err error) (int, string) {
	for _, x := range []struct {
		err  error
		code int
		says string
	}{
		{approval.ErrRevision, nethttp.StatusConflict, "Your vote was not taken: the ticket changed after you opened it. Nothing was written. Read it again before you decide."},
		{approval.ErrDigest, nethttp.StatusConflict, "Your vote was not taken: it was on another plan than that of this ticket. Nothing was written. Read the ticket again."},
		{approval.ErrVoted, nethttp.StatusConflict, "You have voted on this ticket before, and one person has one vote. This one was not taken."},
		{approval.ErrClosed, nethttp.StatusConflict, "Your vote was not taken: the ticket was decided before it came, or its time was over."},
		{approval.ErrRequester, nethttp.StatusForbidden, "Your vote was not taken: who asks has no vote."},
		{approval.ErrCaller, nethttp.StatusForbidden, "Your vote was not taken: your issuer does not vouch for who you are."},
		{tenants.ErrDenied, nethttp.StatusForbidden, "Your vote was not taken: you lack a role that this ticket asks for."},
		{approval.ErrUnknown, nethttp.StatusNotFound, "Your vote was not taken: there is no such ticket."},
		{approval.ErrGate, nethttp.StatusServiceUnavailable, "Your vote was not taken: a rule that has a say in each approval does not answer. Nothing was written. Try again in a moment."},
		{approval.ErrPolicy, nethttp.StatusServiceUnavailable, "Your vote was not taken: the rules of this tenant on approvals do not hold, or cannot be read. Nothing was written."},
		{kernel.ErrInactive, nethttp.StatusServiceUnavailable, "Your vote was not taken: the service that keeps approvals restarts. Try again in a moment."},
	} {
		if errors.Is(err, x.err) {
			return x.code, x.says
		}
	}
	return nethttp.StatusServiceUnavailable, "It is not known whether your vote was taken. Look at the ticket: if your vote is not on it, vote again."
}

// differs says what t had when it was read and has not now. What the form says of that is believed only where
// its revision comes out as the one that was voted on: else it returns nothing.
func differs(form string, seen approval.Revision, t approval.Ticket) (out []unlike) {
	var was read
	old := t.Clone()
	if json.Unmarshal([]byte(form), &was) != nil {
		return nil
	}
	old.Asked, old.Tier, old.Quorum, old.Expires, old.Decisions = was.Asked, was.Tier, was.Quorum, was.Ends, was.Votes
	if old.Revision() != seen {
		return nil
	}
	if old.Tier != t.Tier {
		out = append(out, unlike{"", fmt.Sprintf("It is decided at the level L%d now. It was L%d.", t.Tier, old.Tier)})
	}
	if old.Asked != t.Asked {
		out = append(out, unlike{"", fmt.Sprintf("It is asked for at the level L%d now. It was L%d.", t.Asked, old.Asked)})
	}
	if old.Quorum != t.Quorum {
		out = append(out, unlike{"", fmt.Sprintf("The number of approvals that it needs is %d now. It was %d.", t.Quorum, old.Quorum)})
	}
	if !old.Expires.Equal(t.Expires) {
		out = append(out, unlike{"", "It ends at another time now."})
	}
	counts := func(in []approval.Decision, who string) bool {
		return slices.ContainsFunc(in, func(d approval.Decision) bool { return d.Subject == who && !d.Void })
	}
	for _, d := range t.Decisions {
		if !d.Void && !counts(old.Decisions, d.Subject) {
			out = append(out, unlike{d.Subject, "has voted since."})
		}
	}
	for _, d := range old.Decisions {
		if !d.Void && !counts(t.Decisions, d.Subject) {
			out = append(out, unlike{d.Subject, "has a vote no more that counts."})
		}
	}
	return out
}
