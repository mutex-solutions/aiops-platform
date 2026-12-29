// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the approval definition (07-c4-plugin-sdk.md section 8.2;
// 03-c3-kernel.md section 8.3; ADR-066 decisions 2, 5 and 6). It holds the provider of the key and
// the fake to the floor: nobody approves what they asked for, nobody counts twice, two people at
// the tier 3, nothing past a gate that denies or cannot be asked, and no change of a ticket
// without its audit record and its event.
//
// Every case has an id, and a failed case prints one line that starts with it. The package imports
// the standard library, sdk/kernel, sdk/entity and definitions with their fakes only.
package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Site is the provider under test with what stands around it on its root: the fakes of tenants,
// with authz, and of composition. The tier table of its config is Table.
type Site struct {
	Root        *kernel.Root
	Provider    *kernel.Fiber
	Config      any // that Provider was mounted with
	Tenants     *tenantsfake.Fake
	Composition *compositionfake.Reader
	// Store has the tenant store the parts of the table that are not nil, which may be no valid ones.
	Store func(t *testing.T, tenant string, table approval.Table)
	// Lapse ends the time of the ticket, and Sweep returns once the sweep of the overdue tickets of
	// the tenant has run.
	Lapse func(t *testing.T, tenant, id string)
	Sweep func(t *testing.T, tenant string)
	// Break has the provider of the key, audit or events, refuse every write from now on, or none
	// for "".
	Break func(t *testing.T, key string)
	// Records returns the audit records of the provider for the tenant, and Events its events, both
	// in order.
	Records func(t *testing.T, tenant string) []audit.Record
	Events  func(t *testing.T, tenant string) []events.Event
}

// Mount mounts the provider under test on a root of its own (ADR-059 decision 32). Run calls it
// once per case.
type Mount func(t *testing.T) Site

// Table is the tier table that the config of the provider under test has: the floor, and an hour.
func Table() approval.Table {
	return approval.Table{Tiers: approval.Tiers{"0": {Approvers: 1}, "1": {Approvers: 1}, "2": {Approvers: 1}, "3": {Approvers: 2}}}.Within(time.Hour)
}

// Request is a valid request of "fake#alice" for the plan n.
func Request(n byte, tier int) approval.Request {
	return approval.Request{Digest: [32]byte{n}, ActionClass: "scale", Targets: []entity.Ref{ref("workload:prod/shop/Deployment/web"), ref("service:prod/shop/web")}, Tier: tier, Requester: identitiesfake.Issuer + "#alice"}
}

// Config is t as a row config or a tenant holds it: the fields tiers and raise, for each part that
// is not nil.
func Config(t approval.Table) map[string]any {
	out, tiers, raise := map[string]any{}, map[string]any{}, map[string]any{}
	if t.Tiers != nil {
		out["tiers"] = tiers
	}
	if t.Raise != nil {
		out["raise"] = raise
	}
	for action, to := range t.Raise {
		raise[action] = to
	}
	for n, r := range t.Tiers {
		roles := []any{}
		for _, role := range r.Roles {
			roles = append(roles, role)
		}
		tiers[n] = map[string]any{"approvers": int64(r.Approvers), "roles": roles, "ttl": r.TTL.String()}
	}
	return out
}

// Overlay is Config as the JSON of the fields that a tenant stores.
func Overlay(t approval.Table) string {
	b, err := json.Marshal(Config(t))
	if err != nil {
		panic(err)
	}
	return string(b)
}

// Run runs each case on a mount of its own.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	rec := deftest.Ran(t, "approval", "obligations", "guard")
	for _, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "approval/"), func(t *testing.T) {
			e := &env{Site: mount(t), t: t, id: c.id}
			e.Composition.Commit(composition.Generation{Scope: composition.ScopeProcess})
			for _, who := range []string{"ann", "bob", "cat", "alice"} { // alice asks, and may decide on what others ask
				e.bind("acme", who, tenants.Approver)
				e.bind("globex", who, tenants.Approver)
			}
			e.active(e.Provider, "the provider")
			e.consume()
			c.run(e)
		})
	}
}

type check struct {
	id  string
	run func(e *env)
}

var ticketID = regexp.MustCompile(`^[a-z0-9]{1,40}$`)

var cases = []check{
	{"approval/request", func(e *env) {
		before := time.Now().Add(-time.Minute)
		q := Request(1, 1)
		q.Warning = "somebody undoes it"
		q.For = approval.Matter{Kind: approval.ForRisk, ID: "f-1", Says: [][2]string{{"reason", "two\nlines \"<b>\u2028"}}}
		t := e.request("acme", q)
		if !ticketID.MatchString(t.ID) || t.State != approval.Open || t.Digest != q.Digest || t.ActionClass != q.ActionClass || !slices.Equal(t.Targets, q.Targets) || t.Requester != q.Requester || t.Warning != q.Warning || !reflect.DeepEqual(t.For, q.For) ||
			t.Asked != 1 || t.Tier != 1 || t.Quorum != 1 || t.Reason != "" || len(t.Decisions) != 0 || t.Created.Before(before) || t.Expires.Sub(t.Created) != time.Hour {
			e.fail("the ticket of a request is %+v; want it open for an hour, at the tier 1, for one approver", t)
		}
		e.same("acme", t)
		e.wrote("acme", 1, approval.TopicRequested, t, q.Requester)
		if other := e.request("acme", Request(2, 0)); other.ID == t.ID || other.Tier != 0 {
			e.fail("a request for another plan has the ticket %+v", other)
		}
		q.Targets[0] = ref("cluster:other")
		if got := e.get("acme", t.ID); got.Targets[0] != ref("workload:prod/shop/Deployment/web") {
			e.fail("the caller changes a ticket through what it asked with")
		}
	}},
	{"approval/request-refused", func(e *env) {
		for what, do := range map[string]func(*approval.Request){
			"of no plan": func(q *approval.Request) { q.Digest = [32]byte{} }, "of no action": func(q *approval.Request) { q.ActionClass = "" }, "of an action of two words": func(q *approval.Request) { q.ActionClass = "scale up" },
			"with no target": func(q *approval.Request) { q.Targets = nil }, "with an empty target": func(q *approval.Request) { q.Targets = append(q.Targets, entity.Ref{}) },
			"on a key-only target": func(q *approval.Request) { q.Targets = []entity.Ref{ref("control:c-1")} }, "of the tier 4": func(q *approval.Request) { q.Tier = 4 }, "of the tier -1": func(q *approval.Request) { q.Tier = -1 },
			"by nobody": func(q *approval.Request) { q.Requester = "" }, "by a name with no issuer": func(q *approval.Request) { q.Requester = "alice" }, "by two lines": func(q *approval.Request) { q.Requester = "fake#a\nb" },
			"for a thing of no kind": func(q *approval.Request) { q.For.ID = "c-1" }, "for a thing of an unknown kind": func(q *approval.Request) { q.For.Kind = "lunch" },
			"for a thing with a control": func(q *approval.Request) {
				q.For = approval.Matter{Kind: approval.ForRisk, Says: [][2]string{{"reason", "\x1b[2J"}}}
			},
			"for a thing that says too much": func(q *approval.Request) {
				q.For = approval.Matter{Kind: approval.ForRisk, Says: [][2]string{{"", strings.Repeat("a", approval.MaxSays+1)}}}
			},
			"with a warning of two lines": func(q *approval.Request) { q.Warning = "a\nb" }, "with a warning that is too long": func(q *approval.Request) { q.Warning = strings.Repeat("a", approval.MaxWarning+1) },
		} {
			q := Request(1, 1)
			do(&q)
			if t, err := e.floor.Request(as(e.t, "acme"), q); !errors.Is(err, approval.ErrRequest) || t.ID != "" {
				e.fail("a request %s = %+v, %v; want approval.ErrRequest", what, t, err)
			}
		}
		e.empty("acme")
	}},
	{"approval/one-open", func(e *env) {
		q := Request(1, 1)
		t := e.request("acme", q)
		if again := e.request("acme", q); again.ID != t.ID || len(e.list("acme", "")) != 1 {
			e.fail("a request for a plan that waits already has the ticket %s beside %s", again.ID, t.ID)
		}
		e.wrote("acme", 1, approval.TopicRequested, t, q.Requester) // the repeat said nothing
		theirs := q
		theirs.Requester = person("acme", "bob").Subject()
		if got, err := e.floor.Request(as(e.t, "acme"), theirs); !errors.Is(err, approval.ErrTaken) || got.ID != "" {
			e.fail("a request of bob for the plan that alice asks for = %+v, %v; want approval.ErrTaken, or bob could approve it for both", got, err)
		}
		q.Tier = 3
		if again := e.request("acme", q); again.ID != t.ID || again.Tier != 3 || again.Quorum != 2 || again.State != approval.Open {
			e.fail("a request for the same plan at the tier 3 has %+v; want the open ticket, with two approvers", again)
		}
		q.Tier = 0
		if again := e.request("acme", q); again.ID != t.ID || again.Tier != 3 || again.Quorum != 2 {
			e.fail("a request at a lower tier brings the ticket down: %+v", again)
		}
		e.vote("acme", t, "ann", approval.VoteApprove)
		e.vote("acme", t, "bob", approval.VoteApprove)
		if next := e.request("acme", q); next.ID == t.ID || next.State != approval.Open {
			e.fail("a request for a plan whose ticket is decided has %+v, want a new ticket", next)
		}
		// Of requests at once one makes the ticket.
		for n := range 10 {
			var all sync.WaitGroup
			ids, errs := make([]string, 6), make([]error, 6)
			q := Request(byte(n+10), 1)
			for i := range ids {
				all.Go(func() {
					t, err := e.floor.Request(as(e.t, "acme"), q)
					ids[i], errs[i] = t.ID, err
				})
			}
			all.Wait()
			if err := errors.Join(errs...); err != nil || ids[0] == "" || len(slices.Compact(ids)) != 1 {
				e.fail("six requests at once for one plan have the tickets %q, %v; want one", ids, err)
			}
		}
	}},
	{"approval/requester", func(e *env) {
		t := e.request("acme", Request(1, 1))
		for _, v := range []approval.Vote{approval.VoteApprove, approval.VoteDeny} {
			e.refused("a vote of the requester", t, "alice", v, approval.ErrRequester)
		}
		e.same("acme", t)
	}},
	{"approval/unverified", func(e *env) {
		t := e.request("acme", Request(1, 1))
		for what, by := range map[string]identities.Caller{"nobody": {}, "a caller who is not verified": identitiesfake.Caller("acme", "ann", false), "a caller of another tenant": person("globex", "ann")} {
			if got, err := e.floor.Decide(as(e.t, "acme"), t.ID, by, approval.VoteApprove, t.Digest, "test", ""); !errors.Is(err, approval.ErrCaller) || got.ID != "" {
				e.fail("a vote of %s = %+v, %v; want approval.ErrCaller", what, got, err)
			}
		}
		e.same("acme", t)
	}},
	{"approval/permission", func(e *env) {
		t := e.request("acme", Request(1, 1))
		e.bind("acme", "dan", tenants.TenantAdmin)
		e.bind("acme", "dan", tenants.Operator)
		e.bind("globex", "dan", tenants.Approver)
		for _, v := range []approval.Vote{approval.VoteApprove, approval.VoteDeny} {
			e.refused("a vote of a person without approvals.decide in the tenant", t, "dan", v, tenants.ErrDenied)
			e.refused("one on a ticket that is none, which tells no such person so", approval.Ticket{ID: "none"}, "dan", v, tenants.ErrDenied)
		}
		e.same("acme", t)
	}},
	{"approval/vote", func(e *env) {
		t := e.request("acme", Request(1, 1))
		for what, bad := range map[string][2]string{"that is none": {"yes", "test"}, "with no source": {"approve", ""}, "with a source of two words": {"approve", "a b"}} {
			if _, err := e.floor.Decide(as(e.t, "acme"), t.ID, person("acme", "ann"), approval.Vote(bad[0]), t.Digest, bad[1], ""); !errors.Is(err, approval.ErrVote) {
				e.fail("a vote %s = %v, want approval.ErrVote", what, err)
			}
		}
		if _, err := e.floor.Decide(as(e.t, "acme"), "none", person("acme", "ann"), approval.VoteApprove, t.Digest, "test", ""); !errors.Is(err, approval.ErrUnknown) {
			e.fail("a vote on a ticket that is none = %v, want approval.ErrUnknown", err)
		}
		e.same("acme", t)
		got := e.vote("acme", t, "ann", approval.VoteApprove)
		if d := got.Decisions; got.State != approval.Approved || len(d) != 1 || d[0].Subject != person("acme", "ann").Subject() || d[0].Vote != approval.VoteApprove || d[0].Source != "test" || d[0].Void || d[0].At.IsZero() {
			e.fail("a ticket of the tier 1 with one approval is %+v", got)
		}
		e.same("acme", got)
		e.wrote("acme", 2, approval.TopicDecided, got, person("acme", "ann").Subject())
		e.refused("a vote on an approved ticket", t, "bob", approval.VoteDeny, approval.ErrClosed)
	}},
	{"approval/digest", func(e *env) {
		t := e.request("acme", Request(1, 1))
		t.Digest[0]++
		e.refused("a vote on another plan", t, "ann", approval.VoteApprove, approval.ErrDigest)
		t.Digest = [32]byte{}
		e.refused("a vote on no plan", t, "ann", approval.VoteDeny, approval.ErrDigest)
		if got := e.get("acme", t.ID); got.State != approval.Open || len(got.Decisions) != 0 {
			e.fail("refused votes leave %+v", got)
		}
	}},
	{"approval/revision", func(e *env) {
		// ask is a vote on the ticket as it was read, and changes nothing where it is refused.
		ask := func(what string, seen approval.Ticket, name string, v approval.Vote, want error) approval.Ticket {
			e.t.Helper()
			before, said := e.get("acme", seen.ID), len(e.Events(e.t, "acme"))
			got, err := e.floor.Decide(as(e.t, "acme"), seen.ID, person("acme", name), v, seen.Digest, "test", seen.Revision())
			if !errors.Is(err, want) || (err != nil) != (got.ID == "") {
				e.fail("%s = %+v, %v; want %v", what, got, err, want)
			}
			if n := len(e.Events(e.t, "acme")); err != nil && n != said {
				e.fail("%s is refused and writes %d events", what, n-said)
			}
			if err != nil {
				e.same("acme", before)
			}
			return got
		}
		asked := e.request("acme", Request(1, 1))
		if read := e.get("acme", asked.ID); read.Revision() != asked.Revision() || read.Revision() == "" {
			e.fail("one ticket has the revisions %q and %q", asked.Revision(), read.Revision())
		}
		raised := e.request("acme", Request(1, 3)) // under the same digest
		for _, v := range []approval.Vote{approval.VoteApprove, approval.VoteDeny} {
			ask("a vote on a ticket whose tier went up behind the reader", asked, "ann", v, approval.ErrRevision)
		}
		one := ask("a vote on what was read", raised, "ann", approval.VoteApprove, nil)
		ask("a vote behind another one", raised, "bob", approval.VoteApprove, approval.ErrRevision)
		ask("a second vote of one person", raised, "ann", approval.VoteApprove, approval.ErrVoted)
		ask("a vote of the requester", raised, "alice", approval.VoteApprove, approval.ErrRequester)
		if got := ask("a vote on the ticket read again", one, "bob", approval.VoteApprove, nil); got.State != approval.Approved {
			e.fail("with two votes, each on what was read, the ticket is %s", got.State)
		}
		ask("a vote on what is decided", one, "cat", approval.VoteDeny, approval.ErrClosed)
		for n := range 6 { // of votes at once on one reading the ticket takes one
			t := e.request("acme", Request(byte(n+10), 3))
			var all sync.WaitGroup
			errs := make([]error, 3)
			for i, who := range []string{"ann", "bob", "cat"} {
				all.Go(func() {
					_, errs[i] = e.floor.Decide(as(e.t, "acme"), t.ID, person("acme", who), approval.VoteApprove, t.Digest, "test", t.Revision())
				})
			}
			all.Wait()
			old := 0
			for _, err := range errs {
				if errors.Is(err, approval.ErrRevision) {
					old++
				}
			}
			if got := e.get("acme", t.ID); old != 2 || len(got.Decisions) != 1 || got.State != approval.Open {
				e.fail("three votes at once on one reading = %v, and the ticket is %+v; want one vote and two approval.ErrRevision", errs, got)
			}
		}
		// What the vote itself brings about does not refuse it.
		t := e.request("acme", Request(2, 2))
		e.listens(e.Root.Context(), "", func(context.Context, approval.GateRequest) (approval.Verdict, error) { return approval.Raise, nil })
		if got := ask("a vote that a listener raises", t, "ann", approval.VoteApprove, nil); got.Tier != 3 || got.State != approval.Open || len(got.Decisions) != 1 {
			e.fail("a vote that a listener raises gives %+v; want it counted, and the ticket open at the tier 3", got)
		}
	}},
	{"approval/one-person-two-sources", func(e *env) {
		t := e.request("acme", Request(1, 3))
		if got := e.vote("acme", t, "ann", approval.VoteApprove); got.State != approval.Open {
			e.fail("one approval of the tier 3 makes the ticket %s", got.State)
		}
		for _, v := range []approval.Vote{approval.VoteApprove, approval.VoteDeny} {
			if _, err := e.floor.Decide(as(e.t, "acme"), t.ID, person("acme", "ann"), v, t.Digest, "chat", ""); !errors.Is(err, approval.ErrVoted) {
				e.fail("a second vote of ann, from another source = %v, want approval.ErrVoted", err)
			}
		}
		if got := e.get("acme", t.ID); got.State != approval.Open || len(got.Decisions) != 1 {
			e.fail("ann counts more than once: %+v", got)
		}
	}},
	{"approval/tier-3-needs-two", func(e *env) {
		t := e.request("acme", Request(1, 3))
		if t.Quorum != 2 {
			e.fail("the quorum of the tier 3 is %d", t.Quorum)
		}
		one := e.vote("acme", t, "ann", approval.VoteApprove)
		e.wrote("acme", 2, approval.TopicDecided, one, person("acme", "ann").Subject())
		e.refused("the vote of the requester as the second", t, "alice", approval.VoteApprove, approval.ErrRequester)
		if got := e.vote("acme", t, "bob", approval.VoteApprove); one.State != approval.Open || got.State != approval.Approved || len(got.Decisions) != 2 {
			e.fail("a ticket of the tier 3 is %s with one approval and %s with two; want open and approved", one.State, got.State)
		}
	}},
	{"approval/first-deny-ends", func(e *env) {
		t := e.request("acme", Request(1, 3))
		e.vote("acme", t, "ann", approval.VoteApprove)
		if got := e.vote("acme", t, "bob", approval.VoteDeny); got.State != approval.Denied {
			e.fail("a ticket that somebody denies is %s", got.State)
		}
		e.refused("a vote after a deny", t, "cat", approval.VoteApprove, approval.ErrClosed)
		if got := e.recheck("acme", t.ID); got.State != approval.Denied {
			e.fail("a recheck makes a denied ticket %s", got.State)
		}
	}},
	{"approval/expired", func(e *env) {
		q := Request(1, 1)
		t, later := e.request("acme", q), e.request("acme", Request(2, 1))
		done := e.vote("acme", e.request("acme", Request(3, 1)), "ann", approval.VoteApprove)
		e.Lapse(e.t, "acme", t.ID)
		e.Lapse(e.t, "acme", done.ID)
		e.refused("a vote after the time of the ticket", t, "ann", approval.VoteApprove, approval.ErrClosed)
		e.Sweep(e.t, "acme")
		got := e.get("acme", t.ID)
		if got.State != approval.Expired || len(got.Decisions) != 0 {
			e.fail("a ticket that was swept is %+v, want it expired", got)
		}
		said := e.wrote("acme", 5, approval.TopicDecided, got, "")
		e.Sweep(e.t, "acme")
		if again := len(e.Events(e.t, "acme")); again != said {
			e.fail("a second sweep wrote %d events more", again-said)
		}
		if a, b := e.get("acme", later.ID).State, e.get("acme", done.ID).State; a != approval.Open || b != approval.Approved {
			e.fail("the sweep left a ticket with time as %s and an approved one as %s", a, b)
		}
		// A ticket whose time is over and that no sweep has met yet holds up no new request.
		e.Lapse(e.t, "acme", later.ID)
		next := e.request("acme", Request(2, 1))
		if next.ID == later.ID || next.State != approval.Open || e.get("acme", later.ID).State != approval.Expired {
			e.fail("a request beside a ticket whose time is over has %+v, and that one is %s", next, e.get("acme", later.ID).State)
		}
	}},
	{"approval/withdraw", func(e *env) {
		withdraw := func(id string) approval.Ticket {
			e.t.Helper()
			t, err := e.floor.Withdraw(as(e.t, "acme"), id)
			if err != nil || t.ID != id {
				e.fail("Withdraw = %+v, %v", t, err)
			}
			e.same("acme", t)
			return t
		}
		q := Request(1, 3)
		t := e.request("acme", q)
		e.vote("acme", t, "ann", approval.VoteApprove)
		got := withdraw(t.ID)
		if got.State != approval.Denied || got.Reason != approval.ReasonWithdrawn || len(got.Decisions) != 1 || got.Decisions[0].Void {
			e.fail("a ticket that was taken back is %+v; want it denied for that, with its vote", got)
		}
		e.wrote("acme", 3, approval.TopicDecided, got, "")
		e.refused("a vote on a ticket that was taken back", t, "bob", approval.VoteApprove, approval.ErrClosed)
		withdraw(t.ID)
		done := e.vote("acme", e.request("acme", Request(2, 1)), "ann", approval.VoteApprove)
		if again := withdraw(done.ID); again.State != approval.Approved || len(e.Events(e.t, "acme")) != 5 {
			e.fail("to take back what has ended makes an approved ticket %s, and the tenant has %d events; want it as it was, and 5", again.State, len(e.Events(e.t, "acme")))
		}
		if next := e.request("acme", q); next.ID == t.ID || next.State != approval.Open || len(next.Decisions) != 0 {
			e.fail("who asks for the plan again has %+v, want a new ticket", next)
		}
		if _, err := e.floor.Withdraw(as(e.t, "acme"), "none"); !errors.Is(err, approval.ErrUnknown) {
			e.fail("Withdraw of a ticket that is none = %v, want approval.ErrUnknown", err)
		}
	}},
	{"approval/two-votes-at-once", func(e *env) {
		for n := range 6 {
			tier := []int{1, 3}[n%2]
			t := e.request("acme", Request(byte(n+1), tier))
			before := len(e.Events(e.t, "acme"))
			who := []string{"ann", "bob"}
			errs := make([]error, 4)
			var all sync.WaitGroup
			for i := range errs { // each of the two twice
				all.Go(func() {
					_, errs[i] = e.floor.Decide(as(e.t, "acme"), t.ID, person("acme", who[i%2]), approval.VoteApprove, t.Digest, "test", "")
				})
			}
			all.Wait()
			took := 0
			for _, err := range errs {
				if err == nil {
					took++
				} else if !errors.Is(err, approval.ErrClosed) && !errors.Is(err, approval.ErrVoted) {
					e.fail("a vote beside another = %v; want it counted, approval.ErrClosed or approval.ErrVoted", err)
				}
			}
			got := e.get("acme", t.ID)
			if took != got.Quorum || len(got.Decisions) != took || got.State != approval.Approved || len(e.Events(e.t, "acme")) != before+took {
				e.fail("of four votes of two people at once on a ticket of the tier %d %d were taken, with %d events, and it is %+v; want its quorum of votes, each once", tier, took, len(e.Events(e.t, "acme"))-before, got)
			}
		}
	}},
	{"approval/lost-binding", func(e *env) {
		t := e.request("acme", Request(1, 3))
		e.vote("acme", t, "ann", approval.VoteApprove)
		done := e.vote("acme", t, "bob", approval.VoteApprove)
		said := len(e.Events(e.t, "acme"))
		if got := e.recheck("acme", t.ID); !reflect.DeepEqual(plain(got), plain(done)) || len(e.Events(e.t, "acme")) != said {
			e.fail("a recheck of a quorum that holds gives %+v, want %+v and no event", got, done)
		}
		e.unbind("acme", "ann", tenants.Approver)
		e.Lapse(e.t, "acme", t.ID) // it was approved in time, long ago
		got := e.recheck("acme", t.ID)
		if got.State != approval.Open || len(got.Decisions) != 2 || !got.Decisions[0].Void || got.Decisions[1].Void || !got.Expires.After(time.Now().Add(30*time.Minute)) {
			e.fail("with the role of ann gone the ticket is %+v; want it open again for its time, with her vote void", got)
		}
		e.same("acme", got)
		e.wrote("acme", said+1, approval.TopicRequested, got, "")
		if e.voids("acme", t.ID) == 0 {
			e.fail("no record says that a vote is void")
		}
		e.refused("a vote of ann without her role", t, "ann", approval.VoteApprove, tenants.ErrDenied)
		e.refused("a second vote of bob", t, "bob", approval.VoteApprove, approval.ErrVoted)
		e.bind("acme", "ann", tenants.Approver)
		if again := e.recheck("acme", t.ID); again.State != approval.Open {
			e.fail("a void vote counts again once the role is back")
		}
		if again := e.vote("acme", t, "ann", approval.VoteApprove); again.State != approval.Approved || len(again.Decisions) != 2 {
			e.fail("after a new vote of ann the ticket is %+v", again)
		}
		if _, err := e.floor.Recheck(as(e.t, "acme"), "none"); !errors.Is(err, approval.ErrUnknown) {
			e.fail("Recheck of a ticket that is none = %v, want approval.ErrUnknown", err)
		}
	}},
	{"approval/recheck-beside-open", func(e *env) {
		q := Request(1, 1)
		first := e.vote("acme", e.request("acme", q), "ann", approval.VoteApprove)
		other := e.request("acme", q)
		said := len(e.Events(e.t, "acme"))
		e.unbind("acme", "ann", tenants.Approver)
		got := e.recheck("acme", first.ID)
		if got.State != approval.Denied || got.Reason != approval.ReasonSuperseded || len(got.Decisions) != 1 || !got.Decisions[0].Void {
			e.fail("with its quorum gone while another ticket of the plan is open the ticket is %+v; want it denied for that, with the vote void", got)
		}
		e.same("acme", got)
		e.wrote("acme", said+1, approval.TopicDecided, got, "")
		if n := e.voids("acme", first.ID); n != 1 {
			e.fail("%d records say that a vote is void, want one", n)
		}
		e.same("acme", other)
		if again := e.request("acme", q); again.ID != other.ID || len(e.list("acme", approval.Open)) != 1 {
			e.fail("a request behind it has the ticket %s beside %s", again.ID, other.ID)
		}
		// One whose time is over is in nobody's way.
		q = Request(2, 1)
		first = e.vote("acme", e.request("acme", q), "bob", approval.VoteApprove)
		other = e.request("acme", q)
		e.Lapse(e.t, "acme", other.ID)
		e.unbind("acme", "bob", tenants.Approver)
		if got := e.recheck("acme", first.ID); got.State != approval.Open || e.get("acme", other.ID).State != approval.Expired {
			e.fail("beside a ticket whose time is over the ticket is %s, and that one %s; want open and expired", got.State, e.get("acme", other.ID).State)
		}
	}},
	{"approval/recheck-cannot-tell", func(e *env) {
		t := e.request("acme", Request(1, 1))
		e.vote("acme", t, "ann", approval.VoteApprove)
		e.Tenants.Break()
		if got, err := e.floor.Recheck(as(e.t, "acme"), t.ID); err == nil || got.State == approval.Approved {
			e.fail("a recheck that cannot read the bindings = %+v, %v; want an error", got, err)
		}
		if got := e.get("acme", t.ID); got.State != approval.Approved || got.Decisions[0].Void {
			e.fail("a recheck that cannot read the bindings leaves %+v", got)
		}
	}},
	{"approval/gate-raises", func(e *env) {
		var said atomic.Value
		said.Store(approval.Raise)
		e.listens(e.Root.Context(), "", func(context.Context, approval.GateRequest) (approval.Verdict, error) {
			return said.Load().(approval.Verdict), nil
		})
		e.listens(e.Root.Context(), "", func(context.Context, approval.GateRequest) (approval.Verdict, error) { return approval.Allow, nil })
		t := e.request("acme", Request(1, 2))
		if t.Asked != 2 || t.Tier != 3 || t.Quorum != 2 {
			e.fail("a request of the tier 2 that a listener raises has %+v; want the tier 3 with two approvers", t)
		}
		if top := e.request("acme", Request(2, 3)); top.Tier != 3 || top.Quorum != 2 || top.State != approval.Open {
			e.fail("a request of the tier 3 that a listener raises has %+v", top)
		}
		low := e.request("acme", Request(3, 0))
		if got := e.vote("acme", low, "ann", approval.VoteApprove); low.Tier != 1 || got.Tier != 1 || got.State != approval.Approved {
			e.fail("a request of the tier 0 under a listener that always raises is at %d, and after an approval at %d and %s; want 1 both times, and approved", low.Tier, got.Tier, got.State)
		}
		// A listener that starts to raise once the ticket is there.
		said.Store(approval.Allow)
		t = e.request("acme", Request(4, 2))
		said.Store(approval.Raise)
		if got := e.vote("acme", t, "ann", approval.VoteApprove); got.Tier != 3 || got.Quorum != 2 || got.State != approval.Open {
			e.fail("an approval that a listener raises makes %+v of a ticket of the tier 2; want it open at the tier 3", got)
		}
		if got := e.vote("acme", t, "bob", approval.VoteApprove); got.State != approval.Approved {
			e.fail("with two approvals the raised ticket is %s", got.State)
		}
	}},
	{"approval/gate-denies", func(e *env) {
		var said, asked atomic.Value
		said.Store(approval.Deny)
		e.listens(e.Root.Context(), "freeze", func(ctx context.Context, r approval.GateRequest) (approval.Verdict, error) {
			h, _ := tenants.FromContext(ctx)
			end, ok := ctx.Deadline()
			at := time.Since(r.At).Abs() < time.Hour
			r.At = time.Time{}
			asked.Store(fmt.Sprint(h.Tenant(), ok && time.Until(end) <= approval.GateTime, at, r))
			return said.Load().(approval.Verdict), nil
		})
		e.listens(e.Root.Context(), "", func(context.Context, approval.GateRequest) (approval.Verdict, error) { return approval.Allow, nil })
		q := Request(1, 1)
		t := e.request("acme", q)
		if t.State != approval.Denied || !strings.Contains(t.Reason, "freeze") {
			e.fail("a request that a listener denies has %+v; want a denied ticket that names the row", t)
		}
		if want := fmt.Sprint("acme", true, true, approval.GateRequest{Digest: q.Digest, ActionClass: q.ActionClass, Targets: q.Targets, Requester: q.Requester}); asked.Load() != want {
			e.fail("the listener was asked with %v, want %s", asked.Load(), want)
		}
		e.wrote("acme", 1, approval.TopicDecided, t, q.Requester)
		said.Store(approval.Allow)
		t = e.request("acme", q)
		said.Store(approval.Deny)
		got := e.vote("acme", t, "ann", approval.VoteApprove)
		if got.State != approval.Denied || !strings.Contains(got.Reason, "freeze") || len(got.Decisions) != 0 {
			e.fail("a ticket whose approval a listener denies is %+v; want it denied, with no vote", got)
		}
		e.wrote("acme", 3, approval.TopicDecided, got, person("acme", "ann").Subject())
		// A person may deny whatever the listeners say.
		said.Store(approval.Allow)
		t = e.request("acme", q)
		said.Store(approval.Raise)
		if got := e.vote("acme", t, "ann", approval.VoteDeny); got.State != approval.Denied || got.Tier != 1 {
			e.fail("a ticket that a person denies is %+v", got)
		}
	}},
	{"approval/gate-absent", func(e *env) {
		row := composition.Row{ID: "freeze", Plugin: "conformance/listener", State: kernel.Pending, Hooks: []string{approval.Gates.Name()}}
		expect := func(s kernel.State) {
			row.State = s
			e.Composition.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{row}})
		}
		q := Request(1, 1)
		t := e.request("acme", q)
		said := len(e.Events(e.t, "acme"))
		cannot := func(what string) {
			e.t.Helper()
			if got, err := e.floor.Request(as(e.t, "acme"), Request(2, 1)); !errors.Is(err, approval.ErrGate) || got.ID != "" {
				e.fail("a request with %s = %+v, %v; want approval.ErrGate", what, got, err)
			}
			e.refused("an approval with "+what, t, "ann", approval.VoteApprove, approval.ErrGate)
			e.same("acme", t)
			if n := len(e.Events(e.t, "acme")); n != said {
				e.fail("with %s refused calls wrote %d events", what, n-said)
			}
		}
		for _, s := range []kernel.State{kernel.Pending, kernel.Loading, kernel.Failed, kernel.Unloading, kernel.Active} {
			expect(s)
			cannot("an expected listener that is " + string(s) + " and does not answer")
		}
		var fail atomic.Bool
		fail.Store(true)
		e.listens(e.Root.Context(), "freeze", func(context.Context, approval.GateRequest) (approval.Verdict, error) {
			if fail.Load() {
				return approval.Allow, errors.New("conformance: the listener cannot tell")
			}
			return approval.Allow, nil
		})
		cannot("a listener that fails")
		fail.Store(false)
		e.Composition.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: []composition.Row{{ID: "gone", Denied: true}}})
		cannot("a listener that admission detached")
		expect(kernel.Active)
		if got := e.vote("acme", t, "ann", approval.VoteApprove); got.State != approval.Approved {
			e.fail("with its listener back the ticket is %s", got.State)
		}
	}},
	{"approval/gate-tree", func(e *env) {
		_, _, roots := deftest.Consume(e.t, e.Root, tenants.RootsKey)
		h, _ := tenants.FromContext(as(e.t, "globex"))
		tree, err := roots.Tree(h)
		if err != nil {
			e.fail("Tree(globex): %v", err)
		}
		e.listens(tree, "@globex/freeze", func(context.Context, approval.GateRequest) (approval.Verdict, error) { return approval.Deny, nil })
		if a, b := e.request("acme", Request(1, 1)), e.request("globex", Request(1, 1)); a.State != approval.Open || b.State != approval.Denied {
			e.fail("a listener in the tree of globex makes the ticket of acme %s and that of globex %s", a.State, b.State)
		}
	}},
	{"approval/stored-raise", func(e *env) {
		more := Table()
		more.Tiers["1"] = approval.Tier{Approvers: 2, TTL: time.Minute}
		more.Tiers["2"] = approval.Tier{Approvers: 2, TTL: time.Hour}
		more.Tiers["3"] = approval.Tier{Approvers: 2, Roles: []string{string(tenants.Operator)}, TTL: time.Hour}
		old := e.request("acme", Request(9, 1))
		e.Store(e.t, "acme", more)
		if t := e.request("acme", Request(1, 1)); t.Tier != 1 || t.Quorum != 2 || t.Expires.Sub(t.Created) != time.Minute {
			e.fail("with two approvers and a minute stored for the tier 1 the ticket is %+v", t)
		}
		if t := e.request("globex", Request(1, 1)); t.Quorum != 1 {
			e.fail("the table of acme counts for globex: %+v", t)
		}
		if got := e.vote("acme", old, "ann", approval.VoteApprove); got.State != approval.Open || got.Quorum != 2 {
			e.fail("a ticket from before the raise is %s with one approval, and its quorum %d", got.State, got.Quorum)
		}
		e.Store(e.t, "acme", approval.Table{Raise: approval.Raises{"scale": "L2", "restart": "L3"}})
		if t := e.request("acme", Request(3, 0)); t.Asked != 0 || t.Tier != 2 || t.Quorum != 1 {
			e.fail("an action of the tier 0 that the tenant raises to L2 gives %+v", t)
		}
		if t := e.request("acme", Request(4, 3)); t.Tier != 3 {
			e.fail("a raise to L2 brings an action of the tier 3 to %d", t.Tier)
		}
		if t := e.request("globex", Request(3, 0)); t.Tier != 0 {
			e.fail("the raise of acme counts for globex: %+v", t)
		}
		more.Raise = approval.Raises{"scale": "L3"}
		e.Store(e.t, "acme", more)
		t := e.request("acme", Request(2, 2))
		if t.Asked != 2 || t.Tier != 3 || t.Quorum != 2 {
			e.fail("the tier 2 raised to L3 gives %+v", t)
		}
		if r, err := e.floor.Rule(as(e.t, "acme"), t); err != nil || r.Approvers != 2 || !slices.Equal(r.Roles, []string{string(tenants.Operator)}) || r.TTL != time.Hour {
			e.fail("the rule of a ticket of the tier 3 is %+v, %v; want the two approvers, the role and the hour that are stored", r, err)
		}
		if r, err := e.floor.Rule(as(e.t, "globex"), t); err != nil || len(r.Roles) != 0 {
			e.fail("the role that acme asks for is one for globex: %+v, %v", r, err)
		}
		e.refused("an approval without the role that the tier asks for", t, "ann", approval.VoteApprove, tenants.ErrDenied)
		e.bind("acme", "ann", tenants.Operator)
		e.bind("acme", "bob", tenants.Operator)
		e.vote("acme", t, "ann", approval.VoteApprove)
		if got := e.vote("acme", t, "bob", approval.VoteApprove); got.State != approval.Approved {
			e.fail("with two approvers of the role the ticket is %s", got.State)
		}
		e.unbind("acme", "bob", tenants.Operator)
		if got := e.recheck("acme", t.ID); got.State != approval.Open {
			e.fail("with the role of bob gone a recheck gives %s", got.State)
		}
	}},
	{"approval/raise-asks-earlier-votes", func(e *env) {
		var said atomic.Value
		said.Store(approval.Allow)
		e.listens(e.Root.Context(), "", func(context.Context, approval.GateRequest) (approval.Verdict, error) {
			return said.Load().(approval.Verdict), nil
		})
		with := func(roles ...string) approval.Table {
			t := Table()
			t.Tiers["2"] = approval.Tier{Approvers: 2, Roles: roles, TTL: time.Hour}
			t.Tiers["3"] = approval.Tier{Approvers: 2, Roles: []string{string(tenants.Operator)}, TTL: time.Hour}
			return t
		}
		e.bind("acme", "bob", tenants.Operator)
		for n, c := range []struct {
			what string
			do   func()
			tier int
		}{
			{"a listener raises", func() { said.Store(approval.Raise) }, 3},
			{"the tenant asks for a role", func() { e.Store(e.t, "acme", with(string(tenants.Operator))) }, 2},
		} {
			said.Store(approval.Allow)
			e.Store(e.t, "acme", with())
			t := e.request("acme", Request(byte(n+1), 2))
			e.vote("acme", t, "ann", approval.VoteApprove)
			c.do()
			got := e.vote("acme", t, "bob", approval.VoteApprove)
			if got.State != approval.Open || got.Tier != c.tier || len(got.Decisions) != 2 || !got.Decisions[0].Void || got.Decisions[1].Void {
				e.fail("ann, who is no operator, approved before %s, and then bob, who is one: the ticket is %+v; want it open with the vote of bob alone", c.what, got)
			}
			e.same("acme", got)
			if n := e.voids("acme", t.ID); n != 1 {
				e.fail("%d records say that the vote of ann is void, want one", n)
			}
			e.bind("acme", "ann", tenants.Operator)
			if got := e.vote("acme", t, "ann", approval.VoteApprove); got.State != approval.Approved || len(got.Decisions) != 2 {
				e.fail("with two approvers of the role the ticket is %+v", got)
			}
			e.unbind("acme", "ann", tenants.Operator)
		}
	}},
	{"approval/invalid-stored-raise-denies", func(e *env) {
		open := e.request("acme", Request(1, 1))
		done := e.vote("acme", e.request("acme", Request(2, 1)), "ann", approval.VoteApprove)
		with := func(tier string, r approval.Tier) approval.Table {
			t := Table()
			t.Tiers[tier] = r
			return t
		}
		short := Table()
		delete(short.Tiers, "2")
		for what, table := range map[string]approval.Table{
			"that lacks a tier": short, "with a tier 4": with("4", approval.Tier{Approvers: 2, TTL: time.Hour}), "with no approver": with("1", approval.Tier{TTL: time.Hour}), "with one approver at the tier 3": with("3", approval.Tier{Approvers: 1, TTL: time.Hour}),
			"with a raise to no tier": {Raise: approval.Raises{"other": "L4"}}, "with a raise to the lowest tier": {Raise: approval.Raises{"other": "L0"}}, "with more time than the site gives": with("1", approval.Tier{Approvers: 1, TTL: 2 * time.Hour}),
			"with a role that is none": with("3", approval.Tier{Approvers: 2, Roles: []string{"boss"}, TTL: time.Hour}), "in which a higher tier asks less": with("0", approval.Tier{Approvers: 2, TTL: time.Hour}),
		} {
			e.Store(e.t, "acme", table)
			if got, err := e.floor.Request(as(e.t, "acme"), Request(3, 1)); !errors.Is(err, approval.ErrPolicy) || got.ID != "" {
				e.fail("a request with a stored table %s = %+v, %v; want approval.ErrPolicy", what, got, err)
			}
			e.refused("a vote with a stored table "+what, open, "ann", approval.VoteApprove, approval.ErrPolicy)
			if r, err := e.floor.Rule(as(e.t, "acme"), open); !errors.Is(err, approval.ErrPolicy) || r.Approvers != 0 {
				e.fail("the rule with a stored table %s = %+v, %v; want approval.ErrPolicy", what, r, err)
			}
			if got, err := e.floor.Recheck(as(e.t, "acme"), done.ID); !errors.Is(err, approval.ErrPolicy) || got.State == approval.Approved {
				e.fail("a recheck with a stored table %s = %+v, %v; want approval.ErrPolicy", what, got, err)
			}
			if t := e.request("globex", Request(1, 1)); t.State != approval.Open {
				e.fail("the table of acme stops globex")
			}
		}
		e.Store(e.t, "acme", approval.Table{})
		if got := e.vote("acme", open, "ann", approval.VoteApprove); got.State != approval.Approved {
			e.fail("with the table gone the ticket is %s", got.State)
		}
	}},
	{"approval/commit-together", func(e *env) {
		q := Request(1, 3)
		t := e.request("acme", q)
		e.vote("acme", t, "ann", approval.VoteApprove)
		done := e.vote("acme", e.request("acme", Request(2, 1)), "ann", approval.VoteApprove)
		over := e.request("acme", Request(3, 1))
		e.Lapse(e.t, "acme", over.ID)
		e.unbind("acme", "ann", tenants.Approver)
		tickets := func() (out []approval.Ticket) {
			for _, x := range e.list("acme", "") {
				out = append(out, plain(e.get("acme", x.ID)))
			}
			return out
		}
		before, records, said := tickets(), len(e.Records(e.t, "acme")), len(e.Events(e.t, "acme"))
		for _, key := range []string{audit.Key.Name(), events.Key.Name()} {
			e.Break(e.t, key)
			_, asked := e.floor.Request(as(e.t, "acme"), Request(4, 1))
			_, voted := e.floor.Decide(as(e.t, "acme"), t.ID, person("acme", "bob"), approval.VoteApprove, t.Digest, "test", "")
			_, checked := e.floor.Recheck(as(e.t, "acme"), done.ID)
			_, withdrawn := e.floor.Withdraw(as(e.t, "acme"), t.ID)
			e.Break(e.t, "")
			if asked == nil || voted == nil || checked == nil || withdrawn == nil {
				e.fail("with %s refusing Request = %v, Decide = %v, Recheck = %v and Withdraw = %v; want an error each", key, asked, voted, checked, withdrawn)
			}
			if now := tickets(); !reflect.DeepEqual(now, before) || len(e.Records(e.t, "acme")) != records || len(e.Events(e.t, "acme")) != said {
				e.fail("with %s refusing the calls leave %+v with %d records and %d events; want %+v, %d and %d", key, now, len(e.Records(e.t, "acme")), len(e.Events(e.t, "acme")), before, records, said)
			}
		}
		e.vote("acme", t, "bob", approval.VoteApprove)
		if r, n := len(e.Records(e.t, "acme")), len(e.Events(e.t, "acme")); r != records+1 || n != said+1 {
			e.fail("a vote writes %d records and %d events, want one of each", r-records, n-said)
		}
	}},
	{"approval/tenants", func(e *env) {
		t := e.request("acme", Request(1, 1))
		other := Request(1, 1)
		if mine := e.request("globex", other); mine.ID == t.ID {
			e.fail("two tenants share the ticket %s", t.ID)
		}
		ctx := as(e.t, "globex")
		_, get := e.floor.Get(ctx, t.ID)
		_, vote := e.floor.Decide(ctx, t.ID, person("globex", "ann"), approval.VoteApprove, t.Digest, "test", "")
		_, again := e.floor.Recheck(ctx, t.ID)
		if _, err := e.floor.Withdraw(ctx, t.ID); !errors.Is(err, approval.ErrUnknown) {
			e.fail("globex takes the ticket of acme back: %v, want approval.ErrUnknown", err)
		}
		if !errors.Is(get, approval.ErrUnknown) || !errors.Is(vote, approval.ErrUnknown) || !errors.Is(again, approval.ErrUnknown) || len(e.list("globex", "")) != 1 {
			e.fail("with the ticket of acme globex gets %v, %v and %v; want approval.ErrUnknown", get, vote, again)
		}
		_, a := e.floor.Request(e.t.Context(), Request(2, 1))
		_, b := e.floor.Decide(e.t.Context(), t.ID, person("acme", "ann"), approval.VoteApprove, t.Digest, "test", "")
		_, c := e.floor.Recheck(e.t.Context(), t.ID)
		_, d := e.floor.Get(e.t.Context(), t.ID)
		_, l := e.floor.List(e.t.Context(), "")
		_, w := e.floor.Withdraw(e.t.Context(), t.ID)
		_, r := e.floor.Rule(e.t.Context(), t)
		for _, err := range []error{a, b, c, d, l, w, r} {
			if !errors.Is(err, tenants.ErrNoTenant) {
				e.fail("a call with no handle = %v, want tenants.ErrNoTenant", err)
			}
		}
		e.same("acme", t)
	}},
	{"approval/list", func(e *env) {
		var ids []string
		for n := range 3 {
			ids = append(ids, e.request("acme", Request(byte(n+1), 3)).ID)
			time.Sleep(2 * time.Millisecond)
		}
		t := e.get("acme", ids[1])
		e.vote("acme", t, "ann", approval.VoteDeny)
		of := func(s approval.State) (out []string) {
			for _, t := range e.list("acme", s) {
				if t.Decisions != nil {
					e.fail("a list holds the decisions of a ticket")
				}
				out = append(out, t.ID)
			}
			return out
		}
		if all, open, denied := of(""), of(approval.Open), of(approval.Denied); !slices.Equal(all, []string{ids[2], ids[1], ids[0]}) || !slices.Equal(open, []string{ids[2], ids[0]}) || !slices.Equal(denied, ids[1:2]) || of(approval.Expired) != nil {
			e.fail("of %q the lists hold %q, open %q and denied %q", ids, all, open, denied)
		}
	}},
	{"approval/restart", func(e *env) {
		t := e.request("acme", Request(1, 3))
		e.vote("acme", t, "ann", approval.VoteApprove)
		stale := e.floor
		if err := e.Provider.Update(e.t.Context(), e.Config); err != nil {
			e.fail("restart: %v", err)
		}
		e.settle()
		e.active(e.Provider, "the restarted provider")
		_, a := stale.Request(as(e.t, "acme"), Request(2, 1))
		_, b := stale.Decide(as(e.t, "acme"), t.ID, person("acme", "bob"), approval.VoteApprove, t.Digest, "test", "")
		_, c := stale.Recheck(as(e.t, "acme"), t.ID)
		_, d := stale.Get(as(e.t, "acme"), t.ID)
		_, l := stale.List(as(e.t, "acme"), "")
		_, w := stale.Withdraw(as(e.t, "acme"), t.ID)
		_, r := stale.Rule(as(e.t, "acme"), t)
		for _, err := range []error{a, b, c, d, l, w, r} {
			if !errors.Is(err, kernel.ErrInactive) {
				e.fail("a call after the release = %v, want kernel.ErrInactive", err)
			}
		}
		e.consume()
		if got := e.vote("acme", t, "bob", approval.VoteApprove); got.State != approval.Approved {
			e.fail("a ticket with a vote from before a restart is %s", got.State)
		}
	}},
	{"approval/no-side-door", func(e *env) {
		if doors := deftest.SideDoors[approval.Approval](e.floor); len(doors) != 0 {
			e.fail("the provided value has the methods %q beside those of the definition", doors)
		}
	}},
}

type env struct {
	Site
	t     *testing.T
	id    string
	floor approval.Approval
}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

// person is a verified caller of the tenant.
func person(tenant, name string) identities.Caller { return identitiesfake.Caller(tenant, name, true) }

func ref(s string) entity.Ref {
	r, err := entity.Parse(s)
	if err != nil {
		panic(err)
	}
	return r
}

// fail ends the case with its one line.
func (e *env) fail(format string, a ...any) {
	e.t.Helper()
	e.t.Fatalf(e.id+": "+format, a...)
}

func (e *env) settle() {
	e.t.Helper()
	if err := e.Root.Settle(e.t.Context()); err != nil {
		e.fail("the kernel did not settle: %v", err)
	}
}

func (e *env) active(f *kernel.Fiber, what string) {
	e.t.Helper()
	err := f.Await(e.t.Context())
	if st, _ := f.State(e.t.Context()); st != kernel.Active {
		e.fail("%s is %s, want ACTIVE: %v", what, st, err)
	}
}

// consume reads the floor as a consumer of the key does.
func (e *env) consume() {
	e.t.Helper()
	_, _, e.floor = deftest.Consume(e.t, e.Root, approval.Key)
	e.settle()
}

func (e *env) bind(tenant, name string, role tenants.Role) {
	e.Tenants.Bind(tenant, person(tenant, name).Subject(), role)
}

func (e *env) unbind(tenant, name string, role tenants.Role) {
	e.t.Helper()
	_, _, dir := deftest.Consume(e.t, e.Root, tenants.Key)
	if err := dir.DeleteBinding(as(e.t, tenant), tenants.Binding{Subject: person(tenant, name).Subject(), Role: role}); err != nil {
		e.fail("DeleteBinding: %v", err)
	}
}

func (e *env) request(tenant string, q approval.Request) approval.Ticket {
	e.t.Helper()
	t, err := e.floor.Request(as(e.t, tenant), q)
	if err != nil || t.ID == "" {
		e.fail("Request = %+v, %v", t, err)
	}
	return t
}

func (e *env) vote(tenant string, t approval.Ticket, name string, v approval.Vote) approval.Ticket {
	e.t.Helper()
	got, err := e.floor.Decide(as(e.t, tenant), t.ID, person(tenant, name), v, t.Digest, "test", "")
	if err != nil || got.ID != t.ID {
		e.fail("the vote %s of %s = %+v, %v", v, name, got, err)
	}
	return got
}

func (e *env) refused(what string, t approval.Ticket, name string, v approval.Vote, want error) {
	e.t.Helper()
	if got, err := e.floor.Decide(as(e.t, "acme"), t.ID, person("acme", name), v, t.Digest, "test", ""); !errors.Is(err, want) || got.ID != "" {
		e.fail("%s = %+v, %v; want %v", what, got, err, want)
	}
}

func (e *env) recheck(tenant, id string) approval.Ticket {
	e.t.Helper()
	t, err := e.floor.Recheck(as(e.t, tenant), id)
	if err != nil || t.ID != id {
		e.fail("Recheck = %+v, %v", t, err)
	}
	return t
}

func (e *env) get(tenant, id string) approval.Ticket {
	e.t.Helper()
	t, err := e.floor.Get(as(e.t, tenant), id)
	if err != nil || t.ID != id {
		e.fail("Get(%s) = %+v, %v", id, t, err)
	}
	return t
}

func (e *env) list(tenant string, s approval.State) []approval.Ticket {
	e.t.Helper()
	all, err := e.floor.List(as(e.t, tenant), s)
	if err != nil {
		e.fail("List(%q) = %v", s, err)
	}
	return all
}

// voids counts the records of a void vote on the ticket.
func (e *env) voids(tenant, id string) (n int) {
	e.t.Helper()
	for _, r := range e.Records(e.t, tenant) {
		if r.Action == approval.ActionVoided && r.Object == id {
			n++
		}
	}
	return n
}

func (e *env) empty(tenant string) {
	e.t.Helper()
	if all, n := e.list(tenant, ""), len(e.Events(e.t, tenant)); len(all) != 0 || n != 0 {
		e.fail("refused calls leave the tickets %+v and %d events", all, n)
	}
}

// plain is t with its times in one form, so that two readings of it are equal.
func plain(t approval.Ticket) approval.Ticket {
	t = t.Clone()
	form := func(at time.Time) time.Time { return at.UTC().Truncate(time.Microsecond) }
	t.Created, t.Expires = form(t.Created), form(t.Expires)
	for i := range t.Decisions {
		t.Decisions[i].At = form(t.Decisions[i].At)
	}
	if len(t.Decisions) == 0 {
		t.Decisions = nil
	}
	return t
}

// same fails the case unless the floor holds t as it is.
func (e *env) same(tenant string, t approval.Ticket) {
	e.t.Helper()
	if got := e.get(tenant, t.ID); !reflect.DeepEqual(plain(got), plain(t)) {
		e.fail("the floor holds %+v, want %+v", got, t)
	}
}

// wrote fails the case unless the n-th event of the tenant is the last one and reports t under the
// topic, beside a record of the same name. It returns n.
func (e *env) wrote(tenant string, n int, topic string, t approval.Ticket, actor string) int {
	e.t.Helper()
	all := e.Events(e.t, tenant)
	if len(all) != n {
		e.fail("the tenant has %d events, want %d", len(all), n)
	}
	var got approval.Event
	if err := json.Unmarshal(all[n-1].Payload, &got); err != nil || all[n-1].Topic != topic || got != t.Event() {
		e.fail("the last event is %s %+v, %v; want %s %+v", all[n-1].Topic, got, err, topic, t.Event())
	}
	records := e.Records(e.t, tenant)
	if len(records) == 0 {
		e.fail("the tenant has no audit record")
	}
	last := records[len(records)-1]
	if last.Action != topic || last.Object != t.ID || last.Actor != actor || last.Detail["digest"] != t.Event().Digest || last.Detail["state"] != string(t.State) {
		e.fail("the last record is %+v; want %s of %q on %s", last, topic, actor, t.ID)
	}
	return n
}

var listener atomic.Int32

// listens mounts a listener of the gate under at, as the row id where that is not "".
func (e *env) listens(at *kernel.Context, id string, fn func(context.Context, approval.GateRequest) (approval.Verdict, error)) {
	e.t.Helper()
	if id != "" {
		at = at.Intercept(composition.Key, composition.RowInfo{ID: id})
	}
	e.active(at.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/listener-" + strconv.Itoa(int(listener.Add(1))), Hooks: []kernel.HookUse{approval.Gates.Use("window")},
		Apply: func(c *kernel.Context, _ any) error { approval.Gates.On(c, "window", fn); return nil }}), nil), "the listener")
}
