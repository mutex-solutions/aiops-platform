// SPDX-License-Identifier: Apache-2.0

package web_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	approvalfake "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func (f *floor) Get(ctx context.Context, id string) (approval.Ticket, error) {
	if f.Approval != nil {
		return f.Approval.Get(ctx, id)
	}
	for _, t := range f.tickets {
		if ofAcme(ctx) && t.ID == id {
			return t, f.fail
		}
	}
	return approval.Ticket{}, errors.Join(approval.ErrUnknown, f.fail)
}

func (f *floor) Rule(ctx context.Context, t approval.Ticket) (approval.Tier, error) {
	if f.Approval != nil {
		return f.Approval.Rule(ctx, t)
	}
	return f.rule, f.fail
}

// ticketed has the ticket t1 on the change that changed has.
func ticketed(s *site, text string) {
	s.Helper()
	changed(s, text)
	c := s.ledger.change
	s.floor.tickets = []approval.Ticket{{ID: "t1", Digest: c.Plan.Digest(), ActionClass: c.Plan.Action, Targets: []entity.Ref{c.Plan.Target}, Requester: c.Requester, Asked: 1, Tier: 1, Quorum: 1, State: approval.Open,
		Warning: "Traffic stops " + text, For: approval.Matter{Kind: approval.ForChange, ID: c.ID}, Created: c.Created, Expires: start.Add(26 * time.Minute)}}
	s.floor.rule = approval.Tier{Approvers: 1, TTL: 30 * time.Minute}
}

// voting puts the fake of approval, which keeps the rules that a provider owes, behind the pages. sam asks for
// the change c-1, and ann, bob and cat may vote.
func voting(t *testing.T, s *site) (*approvalfake.Fake, func(tier int) approval.Ticket) {
	t.Helper()
	s.clock.Advance(time.Since(s.clock.Now())) // the fake reads the clock of the machine
	changed(s, "")
	f, p := approvalfake.New()
	kerneltest.Mount(kerneltest.New(t), p, kernel.Define(kernel.Plugin{ID: "aiops-test/floor", Inject: []kernel.Dep{kernel.Need(approval.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.floor.Approval = approval.Key.Of(c); return nil }}))
	if s.floor.Approval == nil {
		t.Fatal("no approval behind the pages")
	}
	for _, who := range []string{"ann", "bob", "cat", "sam"} {
		s.bind(who, tenants.Approver)
	}
	return f, func(tier int) approval.Ticket {
		t.Helper()
		c := s.ledger.change
		got, err := s.floor.Request(tenantsfake.As(t.Context(), "acme"), approval.Request{Digest: c.Plan.Digest(), ActionClass: c.Plan.Action, Targets: []entity.Ref{c.Plan.Target},
			Tier: tier, Requester: c.Requester, For: approval.Matter{Kind: approval.ForChange, ID: c.ID}})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
}

var field = regexp.MustCompile(`<input type="hidden" name="([a-z]+)" value="([^"]*)">`)

// form is what the form of the page would send with a press of the button for v, nil where it has no button.
func form(page string, v approval.Vote) url.Values {
	if !strings.Contains(page, `name="vote" value="`+string(v)+`"`) {
		return nil
	}
	out := url.Values{"vote": {string(v)}}
	for _, m := range field.FindAllStringSubmatch(page, -1) {
		out.Add(m[1], html.UnescapeString(m[2]))
	}
	return out
}

func (s *site) held(f *approvalfake.Fake, id string) approval.Ticket {
	s.Helper()
	for _, t := range f.Tickets("acme") {
		if t.ID == id {
			return t
		}
	}
	s.Fatalf("there is no ticket %s", id)
	return approval.Ticket{}
}

func TestTicketPages(t *testing.T) {
	s := around(t, true)
	ticketed(s, "")
	s.bind("alice", tenants.Approver)
	b := signedIn(s, "alice")
	s.golden(map[string]got{"tickets": b.do("GET", "/ui/approvals"), "ticket": b.do("GET", "/ui/approvals/t1")})
	page := b.do("GET", "/ui/approvals/t1").body
	at := -1
	for _, x := range []string{"What is written", "Where", "What else it touches", "Warning", "How to undo it", "Who asks", "Who may vote", "Who has voted", "It ends", `name="vote"`} { // read first, then decide
		i := strings.Index(page, x)
		if i <= at {
			t.Errorf("%q is at %d, before what a person reads first", x, i)
		}
		at = i
	}
	// The Enter key presses the first button of a form, which may be none that votes.
	if off := strings.Index(page, `<button type="submit" formmethod="dialog" hidden></button>`); off < 0 || off > strings.Index(page, `name="vote"`) {
		t.Error("the Enter key gives a vote")
	}
}

// Two people approve, each on what they read, and the page says what counts and what still lacks.
func TestTwoPeopleVoteOnThePage(t *testing.T) {
	s := around(t, true)
	f, ask := voting(t, s)
	k := ask(3)
	at := "/ui/approvals/" + k.ID
	ann, bob := signedIn(s, "ann"), signedIn(s, "bob")
	page := ann.do("GET", at).body
	has(t, "before the votes", page, true, "2 approvals of different people are needed", "0 of 2 approvals count now. 2 more are needed.", "Nobody has voted yet.")
	if out := ann.posts(at, form(page, approval.VoteApprove).Encode(), ours...); out.code != 303 || out.header.Get("Location") != at {
		t.Fatalf("the vote of ann = %d %s", out.code, out.body)
	}
	page = ann.do("GET", at).body
	has(t, "after one vote", page, true, "1 of 2 approvals count now. 1 more is needed.", "ann approved at", "You have voted, and a vote is not taken back.")
	if form(page, approval.VoteApprove) != nil || form(page, approval.VoteDeny) != nil {
		t.Error("ann has buttons after her vote")
	}
	if out := bob.posts(at, form(bob.do("GET", at).body, approval.VoteApprove).Encode(), ours...); out.code != 303 {
		t.Fatalf("the vote of bob = %d %s", out.code, out.body)
	}
	page = bob.do("GET", at).body
	has(t, "after two votes", page, true, "Approved is not written, and written is not solved.", `<span class="mark ok">Approved</span>`, `href="/ui/changes/c-1"`)
	has(t, "after two votes", page, false, `name="vote"`)
	if got := s.held(f, k.ID); got.State != approval.Approved || len(got.Decisions) != 2 || got.Decisions[0].Source != "web" || got.Decisions[0].Subject != s.idp.server.URL+"#ann" {
		t.Errorf("the ticket is %+v", got)
	}
}

// A person never votes on something else than what the page showed them.
func TestATicketThatChangedBehindTheReader(t *testing.T) {
	s := around(t, true)
	f, ask := voting(t, s)
	k := ask(1)
	at := "/ui/approvals/" + k.ID
	ann, bob, cat := signedIn(s, "ann"), signedIn(s, "bob"), signedIn(s, "cat")
	read, hers := ann.do("GET", at).body, cat.do("GET", at).body
	ask(3) // the same plan, asked for at a higher level
	for _, v := range []approval.Vote{approval.VoteApprove, approval.VoteDeny} {
		out := ann.posts(at, form(read, v).Encode(), ours...)
		has(t, "a vote on the older ticket", out.body, true, "Your vote was not taken: the ticket changed after you opened it.", "It is decided at the level L3 now. It was L1.",
			"The number of approvals that it needs is 2 now. It was 1.", `<input type="checkbox" required>`)
		if got := s.held(f, k.ID); out.code != 409 || got.State != approval.Open || len(got.Decisions) != 0 || strings.Contains(out.body, "data-watch") {
			t.Fatalf("a vote on the older ticket = %d, and the ticket is %+v", out.code, got)
		}
	}
	again := ann.posts(at, form(read, approval.VoteApprove).Encode(), ours...).body
	if out := ann.posts(at, form(again, approval.VoteApprove).Encode(), ours...); out.code != 303 {
		t.Fatalf("a vote on the page that asks again = %d %s", out.code, out.body)
	}
	// The vote of another person is a difference too, and it is named.
	seen := bob.do("GET", at).body
	has(t, "bob reads", seen, true, "ann approved at")
	out := cat.posts(at, form(hers, approval.VoteDeny).Encode(), ours...)
	has(t, "a vote on what stood before that of ann", out.body, true, "ann has voted since.", "It was L1.")
	// What the form says of the past is believed only with its revision.
	lies := form(hers, approval.VoteApprove)
	lies.Set("read", strings.Replace(lies.Get("read"), `"Tier":1`, `"Tier":0`, 1))
	out = cat.posts(at, lies.Encode(), ours...)
	has(t, "a form that lies about the past", out.body, true, "What is different cannot be told here, so read all of it.")
	has(t, "a form that lies about the past", out.body, false, "It was L0")
	if got := s.held(f, k.ID); out.code != 409 || len(got.Decisions) != 1 {
		t.Errorf("= %d, and the ticket is %+v", out.code, got)
	}
	// A form on another plan.
	other := form(seen, approval.VoteApprove)
	other.Set("digest", strings.Repeat("0", 64))
	if out = bob.posts(at, other.Encode(), ours...); out.code != 409 || !strings.Contains(out.body, "it was on another plan than that of this ticket") {
		t.Errorf("a vote on another plan = %d", out.code)
	}
	if got := s.held(f, k.ID); len(got.Decisions) != 1 {
		t.Errorf("the ticket is %+v", got)
	}
}

func TestAVoteComesFromThePageAndIsWhole(t *testing.T) {
	s := around(t, true)
	f, ask := voting(t, s)
	k := ask(1)
	at := "/ui/approvals/" + k.ID
	ann := signedIn(s, "ann")
	good := form(ann.do("GET", at).body, approval.VoteApprove)
	for _, h := range [][]string{nil, {"Sec-Fetch-Site", "same-origin"}, {"Origin", "null"}, {"Origin", "https://example.com"}, {"Origin", siteURL, "Sec-Fetch-Site", "cross-site"}, {"Origin", siteURL, "Sec-Fetch-Site", "same-site"}} {
		if out := ann.posts(at, good.Encode(), h...); out.code != 403 || !strings.Contains(out.body, "Nothing was done.") {
			t.Errorf("a vote with %q = %d", h, out.code)
		}
	}
	with := func(name string, values ...string) string {
		x := url.Values{}
		for k, v := range good {
			x[k] = v
		}
		if x[name] = values; values == nil {
			delete(x, name)
		}
		return x.Encode()
	}
	for what, body := range map[string]string{
		"no revision":       with("revision"), // which approval.Decide would take for a surface that has none
		"an empty revision": with("revision", ""),
		"a short revision":  with("revision", "00"),
		"two revisions":     with("revision", good.Get("revision"), good.Get("revision")),
		"no digest":         with("digest"),
		"a short digest":    with("digest", "00"),
		"no vote":           with("vote"),
		"another vote":      with("vote", "yes"),
		"two votes":         with("vote", "deny", "approve"),
		"nothing":           "",
		"no form":           "%zz",
	} {
		if out := ann.posts(at, body, ours...); out.code != 400 {
			t.Errorf("a form with %s = %d", what, out.code)
		}
	}
	if out := ann.posts(at+"?"+good.Encode(), "", ours...); out.code != 400 {
		t.Errorf("a vote in the address = %d", out.code)
	}
	if out := ann.posts(at, good.Encode()+"&more="+strings.Repeat("a", 20<<10), ours...); out.code != 413 {
		t.Errorf("a form that is too long = %d", out.code)
	}
	if out := ann.do("GET", at+"?"+good.Encode()); out.code != 200 {
		t.Errorf("a GET with a vote = %d", out.code)
	}
	if got := s.held(f, k.ID); got.State != approval.Open || len(got.Decisions) != 0 {
		t.Fatalf("a refused vote was counted: %+v", got)
	}
	if out := ann.posts(at, good.Encode(), ours...); out.code != 303 {
		t.Fatalf("the vote itself = %d %s", out.code, out.body)
	}
	// Sent twice, it counts once.
	out := ann.posts(at, good.Encode(), ours...)
	if out.code != 409 || len(s.held(f, k.ID).Decisions) != 1 {
		t.Errorf("the same vote again = %d", out.code)
	}
	has(t, "the same vote again", out.body, true, "You have voted on this ticket before, and that vote counts", "ann approved at")
	has(t, "the same vote again", out.body, false, "Your vote was not taken")
}

func TestWhoReadsATicketAndWhoVotes(t *testing.T) {
	s := around(t, true)
	f, ask := voting(t, s)
	k := ask(1)
	at := "/ui/approvals/" + k.ID
	good := form(signedIn(s, "ann").do("GET", at).body, approval.VoteApprove).Encode()

	// The one who asked reads why there is no vote, and a form of somebody else gives none.
	sam := signedIn(s, "sam")
	page := sam.do("GET", at).body
	has(t, "who asked", page, true, "You asked for this, so you have no vote on it.", "sam asks, and so has no vote.")
	has(t, "who asked", page, false, `name="vote"`, `name="revision"`)
	if out := sam.posts(at, good, ours...); out.code != 403 || !strings.Contains(out.body, "who asks has no vote") {
		t.Errorf("the vote of who asked = %d %s", out.code, out.body)
	}

	// An administrator reads the ticket, and neither its plan nor a button.
	s.bind("admin", tenants.TenantAdmin)
	admin := signedIn(s, "admin")
	page = admin.do("GET", at).body
	has(t, "a tenant-admin", page, true, "What is written: This is for the roles viewer, operator, approver.", "You have no vote here. This is for the role approver.", "scale", `<a href="/ui/approvals" aria-current="page">Changes</a>`)
	has(t, "a tenant-admin", page, false, "it hangs", "scale back", "Checkout is failing", `name="vote"`)
	has(t, "the list of a tenant-admin", admin.do("GET", "/ui/approvals").body, true, `href="`+at+`"`)

	for who, role := range map[string]tenants.Role{"viewer": tenants.Viewer, "operator": tenants.Operator} {
		s.bind(who, role)
	}
	for _, who := range []string{"viewer", "operator", "nobody", "admin"} {
		b := signedIn(s, who)
		if who != "admin" {
			for _, p := range []string{"/ui/approvals", at} {
				if out := b.do("GET", p); out.code != 303 || !strings.HasPrefix(out.header.Get("Location"), "/ui/?code=403") {
					t.Errorf("%s on %s = %d", who, p, out.code)
				}
			}
		}
		if out := b.posts(at, good, ours...); out.code != 303 || out.header.Get("Location") != "/ui/?code=403" {
			t.Errorf("the vote of %s = %d %q", who, out.code, out.header.Get("Location"))
		}
	}
	if out := s.browser().posts(at, good, ours...); out.code != 303 || out.header.Get("Location") != "/ui/?code=401" {
		t.Errorf("a vote with no session = %d %q", out.code, out.header.Get("Location"))
	}

	eve := s.of("globex", "eve", tenants.Approver)
	if out := eve.do("GET", at); out.code != 404 || !strings.Contains(out.body, "There is no such ticket.") {
		t.Errorf("a ticket of another tenant = %d", out.code)
	}
	if out := eve.posts(at, good, ours...); out.code != 404 {
		t.Errorf("a vote on a ticket of another tenant = %d", out.code)
	}
	has(t, "the list of another tenant", eve.do("GET", "/ui/approvals").body, true, "There is no ticket.")
	if got := s.held(f, k.ID); got.State != approval.Open || len(got.Decisions) != 0 {
		t.Errorf("the ticket is %+v", got)
	}
}

// The page takes no vote on what it cannot show whole.
func TestAPageThatShowsLessTakesNoVote(t *testing.T) {
	for what, c := range map[string]struct {
		do   func(*site)
		says string
	}{
		"a change with another plan by now": {func(s *site) { s.ledger.change.Plan.Params = json.RawMessage(`{"why":"another"}`) }, "The change c-1 has another plan by now than the one that this ticket is on."},
		"a change of another requester":     {func(s *site) { s.ledger.change.Requester = "https://other.example.com#sam" }, "It is not shown here."},
		"no change":                         {func(s *site) { s.ledger.change = changes.Change{} }, "No change that this page can find has the plan of this ticket."},
		"a ledger that fails":               {func(s *site) { s.ledger.fail = errors.New("synthetic") }, "The service that keeps changes does not answer."},
		"a plan that is too long": {func(s *site) {
			s.ledger.change.Plan.Params = json.RawMessage(`{"a":"` + strings.Repeat("a", 17<<10) + `"}`)
			s.floor.tickets[0].Digest = s.ledger.change.Plan.Digest()
		}, "This plan is too long for this page"},
		"words beside the plan":    {func(s *site) { s.floor.tickets[0].For.Says = [][2]string{{"and", "more"}} }, "This page cannot show all"},
		"a risk that says nothing": {func(s *site) { s.floor.tickets[0].For = approval.Matter{Kind: approval.ForRisk, ID: "f-1"} }, "It is not shown here."},
		"rules that do not hold":   {func(s *site) { s.floor.fail = nil; s.floor.Approval = noRule{s.floor.tickets[0]} }, "Nobody can vote until they do."},
	} {
		s := around(t, true)
		ticketed(s, "")
		s.bind("alice", tenants.Approver)
		b := signedIn(s, "alice")
		has(t, "before "+what, b.do("GET", "/ui/approvals/t1").body, true, `name="vote"`)
		c.do(s)
		out := b.do("GET", "/ui/approvals/t1")
		has(t, what, out.body, true, c.says)
		has(t, what, out.body, false, `name="vote"`, "synthetic")
		if out.code != 200 {
			t.Errorf("%s = %d", what, out.code)
		}
	}
}

// noRule has one ticket and a level table that does not hold.
type noRule struct{ ticket approval.Ticket }

func (n noRule) Request(context.Context, approval.Request) (approval.Ticket, error) {
	return approval.Ticket{}, approval.ErrPolicy
}
func (n noRule) Decide(context.Context, string, identities.Caller, approval.Vote, [32]byte, string, approval.Revision) (approval.Ticket, error) {
	return approval.Ticket{}, approval.ErrPolicy
}
func (n noRule) Rule(context.Context, approval.Ticket) (approval.Tier, error) {
	return approval.Tier{}, approval.ErrPolicy
}
func (n noRule) Recheck(context.Context, string) (approval.Ticket, error) {
	return approval.Ticket{}, approval.ErrPolicy
}
func (n noRule) Withdraw(context.Context, string) (approval.Ticket, error) {
	return approval.Ticket{}, approval.ErrPolicy
}
func (n noRule) Get(context.Context, string) (approval.Ticket, error) { return n.ticket, nil }
func (n noRule) List(context.Context, approval.State) ([]approval.Ticket, error) {
	return []approval.Ticket{n.ticket}, nil
}

func TestATicketSaysWhatItStandsFor(t *testing.T) {
	s := around(t, true)
	ticketed(s, "")
	s.bind("alice", tenants.Approver)
	b := signedIn(s, "alice")
	page := func() string { return b.do("GET", "/ui/approvals/t1").body }

	// Several changes of one plan wait on one ticket, and the approval is for the oldest.
	older := s.ledger.change
	older.ID = "b-1"
	s.ledger.more = []changes.Change{older}
	has(t, "two changes", page(), true, `The change is <a href="/ui/changes/b-1">b-1</a>`, `wait on this ticket: <a href="/ui/changes/c-1">c-1</a>. An approval is for b-1 alone, and the others ask again. A denial is for all of them.`)
	s.ledger.more = nil

	// The ticket of a rollback has the action that it undoes, and the page the name of what it does.
	plan := &s.ledger.change.Plan
	plan.RollbackOf, plan.PreState = "c-0", json.RawMessage(`{"replicas":3}`)
	s.floor.tickets[0].Digest = plan.Digest()
	has(t, "a rollback", page(), true, "May the rollback of scale run on checkout?", "writes back", "It does not plan that again.")
	has(t, "a rollback", page(), false, "The platform plans the write again")
	has(t, "the list", b.do("GET", "/ui/approvals").body, true, `<a href="/ui/approvals/t1">the rollback of scale on`)

	k := &s.floor.tickets[0]
	k.For = approval.Matter{Kind: approval.ForRisk, ID: "f-1", Says: [][2]string{{"decision", "accept the risk"}, {"reason", "nobody uses it\nany more"}, {"holds until", "2027-01-31T00:00:00Z"}}}
	out := page()
	has(t, "a risk", out, true, "May this decision on a risk stand?", "accept the risk", "nobody uses it\nany more", "2027-01-31T00:00:00Z", "The decision stands until the time that it names.", `name="vote"`)
	has(t, "a risk", out, false, "The platform plans the write again")
	k.For = approval.Matter{Kind: approval.ForPurge, ID: "acme/ledger", Says: [][2]string{{"drops", "all durable data"}, {"cleared by hand", ""}}}
	has(t, "a purge", page(), true, "May the data of acme/ledger be dropped?", "all durable data", "nothing brings that back", `name="vote"`)

	s.floor.rule = approval.Tier{Approvers: 2, Roles: []string{"operator"}}
	has(t, "a level that asks for more", page(), true, "2 approvals of different people are needed, at the level L1. Whoever has the role approver and the role operator may give one.", "0 of 2 approvals count now.")

	// A vote that is void may be given again.
	me := s.idp.server.URL + "#alice"
	k.Decisions = []approval.Decision{{Subject: me, Vote: approval.VoteApprove, Source: "web", Void: true, At: start}}
	has(t, "a void vote", page(), true, "This vote does not count any more", "You may give another one.", "0 of 2 approvals count now.", `name="vote"`)

	for _, c := range []struct {
		state  approval.State
		reason string
		says   []string
	}{
		{approval.Denied, "approval/gates: denied by the row freeze", []string{"Denied", "denied by the row freeze"}},
		{approval.Expired, "", []string{"Not approved in time"}},
		{approval.Approved, "", []string{"Approved"}},
	} {
		k.State, k.Reason = c.state, c.reason
		has(t, string(c.state), page(), true, c.says...)
		has(t, string(c.state), page(), false, `name="vote"`, "It ends</dt>", "If it is approved")
	}
	k.State, k.Expires = approval.Open, start.Add(-time.Second)
	has(t, "a ticket that no sweep has met", page(), true, "Its time is over")
	has(t, "a ticket that no sweep has met", page(), false, `name="vote"`)
}

func TestAFloorThatFails(t *testing.T) {
	s := around(t, true)
	_, ask := voting(t, s)
	k := ask(1)
	at := "/ui/approvals/" + k.ID
	ann := signedIn(s, "ann")
	good := form(ann.do("GET", at).body, approval.VoteApprove).Encode()
	holds := s.floor.Approval
	for _, c := range []struct {
		err  error
		code int
		says string
	}{
		{approval.ErrGate, 503, "a rule that has a say in each approval does not answer"},
		{approval.ErrPolicy, 503, "the rules of this tenant on approvals do not hold"},
		{kernel.ErrInactive, 503, "the service that keeps approvals restarts"},
		{approval.ErrClosed, 409, "the ticket was decided before it came"},
		{approval.ErrCaller, 403, "your issuer does not vouch for who you are"},
		{tenants.ErrDenied, 403, "you lack a role that this ticket asks for"},
		{errors.New("the connection is gone"), 503, "It is not known whether your vote was taken."},
	} {
		s.floor.Approval = deaf{holds, fmt.Errorf("%w: SECRET", c.err)}
		out := ann.posts(at, good, ours...)
		has(t, c.err.Error(), out.body, true, c.says, "What is written")
		has(t, c.err.Error(), out.body, false, "SECRET")
		if out.code != c.code {
			t.Errorf("%v = %d, want %d", c.err, out.code, c.code)
		}
	}
	// What is not known of the vote is said where the ticket cannot be read either.
	s.floor.Approval = lost{holds}
	out := ann.posts(at, good, ours...)
	has(t, "a floor that is lost at the vote", out.body, true, "It is not known whether your vote was taken.", "The service that keeps approvals does not answer.")
	if out.code != 503 {
		t.Errorf("a floor that is lost at the vote = %d", out.code)
	}
	s.floor.Approval = nil
	s.floor.fail = errors.New("synthetic: the store is down")
	s.floor.tickets = []approval.Ticket{{ID: k.ID}}
	if out := ann.do("GET", at); out.code != 503 || strings.Contains(out.body, "synthetic") {
		t.Errorf("a ticket of a floor that fails = %d", out.code)
	}
	has(t, "the list", ann.do("GET", "/ui/approvals").body, true, "The service that keeps approvals does not answer.")
	for _, id := range []string{"none", "no%00such", "A.B", "a-b", strings.Repeat("a", 41)} {
		s.floor.fail = nil
		if out := ann.do("GET", "/ui/approvals/"+id); out.code != 404 {
			t.Errorf("the ticket %s = %d", id, out.code)
		}
	}
	s.floor.tickets = nil
	has(t, "no ticket", ann.do("GET", "/ui/approvals").body, true, "There is no ticket.")
	s.floor.tickets = make([]approval.Ticket, 51)
	has(t, "many tickets", ann.do("GET", "/ui/approvals").body, true, "The list is cut: these are the newest.")
}

// deaf takes no vote.
type deaf struct {
	approval.Approval
	err error
}

func (d deaf) Decide(context.Context, string, identities.Caller, approval.Vote, [32]byte, string, approval.Revision) (approval.Ticket, error) {
	return approval.Ticket{}, d.err
}

// lost fails at a vote and at each read after it.
type lost struct{ approval.Approval }

func (lost) Decide(context.Context, string, identities.Caller, approval.Vote, [32]byte, string, approval.Revision) (approval.Ticket, error) {
	return approval.Ticket{}, errors.New("synthetic: the connection is gone")
}
func (lost) Get(context.Context, string) (approval.Ticket, error) {
	return approval.Ticket{}, errors.New("synthetic: the connection is gone")
}

func TestWhatATicketHoldsIsText(t *testing.T) {
	s := around(t, true)
	ticketed(s, hostile)
	s.bind("alice", tenants.Approver)
	b := signedIn(s, "alice")
	check := func(what, body string) {
		t.Helper()
		has(t, what, body, true, "&lt;script&gt;")
		has(t, what, body, false, "<script>alert", "ZgotmplZ", turned, "\u200b")
		if n := strings.Count(body, "<script"); n != 1 {
			t.Errorf("%s has %d scripts; want the one of the site", what, n)
		}
	}
	k := &s.floor.tickets[0]
	check("the list", b.do("GET", "/ui/approvals").body)
	check("a change", b.do("GET", "/ui/approvals/t1").body)
	k.Warning = "Traffic\u200b stops" // of no width: nobody would see it
	k.Decisions = []approval.Decision{{Subject: hostile, Vote: approval.VoteApprove, At: start}}
	k.For = approval.Matter{Kind: approval.ForRisk, ID: hostile, Says: [][2]string{{hostile, hostile}}}
	page := b.do("GET", "/ui/approvals/t1").body
	check("a risk", page)
	// The controls are gone from what the form keeps for the differences too, and the vote does not rest on that.
	if f := form(page, approval.VoteDeny); f == nil || len(f.Get("revision")) != 64 {
		t.Errorf("the form is %v", f)
	}
}

// What approval hands to the pages of the tickets, and what of it a person reads: fields of GET /v1/approvals/{id}.
func TestTheTicketPagesShowTheseFieldsAlone(t *testing.T) {
	s := around(t, true)
	s.floor.tickets = make([]approval.Ticket, 1)
	k := &s.floor.tickets[0]
	fill(reflect.ValueOf(k).Elem(), "Ticket")
	k.ID, k.State, k.Expires = "t1", approval.Open, start.Add(time.Hour)
	k.For = approval.Matter{Kind: approval.ForRisk, ID: "zzTicket.For.ID.", Says: [][2]string{{"zzTicket.For.Name.", "zzTicket.For.Value."}}}
	k.Decisions[0].Void = false
	s.floor.rule = approval.Tier{Approvers: 1, Roles: []string{"zzTier.Roles."}}
	s.bind("alice", tenants.Approver)
	b := signedIn(s, "alice")
	look := func(paths ...string) (got []string) {
		for _, page := range paths {
			out := b.do("GET", page)
			if out.code != 200 {
				t.Fatalf("%s = %d %s", page, out.code, out.body)
			}
			got = append(got, regexp.MustCompile(`zz[A-Za-z]+(\.[A-Za-z]+)*`).FindAllString(field.ReplaceAllString(out.body, ""), -1)...)
		}
		slices.Sort(got)
		return slices.Compact(got)
	}
	want := []string{"zzTicket.ActionClass", "zzTicket.Decisions.Subject", "zzTicket.For.ID", "zzTicket.For.Name", "zzTicket.For.Value", "zzTicket.Requester", "zzTicket.Targets", "zzTicket.Warning", "zzTier.Roles"}
	if got := look("/ui/approvals", "/ui/approvals/t1"); !slices.Equal(got, want) {
		t.Errorf("the pages show\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	k.State = "zzTicket.State."
	want = []string{"zzTicket.Decisions.Subject", "zzTicket.For.ID", "zzTicket.For.Name", "zzTicket.For.Value", "zzTicket.Reason", "zzTicket.Requester", "zzTicket.State", "zzTicket.Targets", "zzTicket.Warning"}
	if got := look("/ui/approvals/t1"); !slices.Equal(got, want) {
		t.Errorf("the page of one that has ended shows\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
