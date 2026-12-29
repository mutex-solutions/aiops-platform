// SPDX-License-Identifier: Apache-2.0

package approvalsurfaceapi_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	surface "github.com/mutex-solutions/aiops-platform/plugins/approval-surface-api"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/conformance"
	approvalfake "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// lines is a log that a test reads while the row writes it.
type lines struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lines) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *lines) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// site is the row with fakes around it. A request names its caller in the header As,
// "<tenant> <subject>", with "?" behind one who is not verified. The listener asks the directory for
// the permission of the route, as http-server does.
type site struct {
	*testing.T
	http    *httpfake.Fake
	tenants *tenantsfake.Fake
	book    *approvalfake.Fake
	floor   approval.Approval
	log     *lines
}

// newSite mounts the row. provider takes the place of the fake of approval, nil for that one. In
// acme and in globex ann and bob are approvers, and amy may read alone.
func newSite(t *testing.T, provider approval.Approval) *site {
	t.Helper()
	s := &site{T: t, log: &lines{}}
	root := kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) {
		c.LogHandler = slog.NewTextHandler(s.log, &slog.HandlerOptions{Level: slog.LevelDebug})
	}))
	var routes, directory, floor kernel.Plugin
	s.http, routes = httpfake.New()
	s.tenants, directory = tenantsfake.New()
	s.book, floor = approvalfake.New()
	if provider != nil {
		floor = kernel.Define(kernel.Plugin{ID: "aiops-test/floor", Provides: []kernel.AnyKey{approval.Key},
			Apply: func(c *kernel.Context, _ any) error { return approval.Key.Provide(c, provider) }})
	}
	var authz tenants.Authz
	kerneltest.Mount(root, routes, directory, floor, surface.Plugin, kernel.Define(kernel.Plugin{ID: "aiops-test/reader",
		Inject: []kernel.Dep{kernel.Need(approval.Key), kernel.Need(tenants.AuthzKey)},
		Apply: func(c *kernel.Context, _ any) error {
			s.floor, authz = approval.Key.Of(c), tenants.AuthzKey.Of(c)
			return nil
		}}))
	s.http.Identify(func(r *nethttp.Request) (context.Context, bool) {
		tenant, subject, ok := strings.Cut(r.Header.Get("As"), " ")
		subject, unverified := strings.CutSuffix(subject, "?")
		return identities.With(tenantsfake.As(r.Context(), tenant), identitiesfake.Caller(tenant, subject, !unverified)), ok
	})
	s.http.Permit(func(ctx context.Context, p tenants.Permission) bool {
		who, _ := identities.FromContext(ctx)
		return authz.Check(ctx, who.Subject(), p) == nil
	})
	for _, tenant := range []string{"acme", "globex"} {
		for who, role := range map[string]tenants.Role{"ann": tenants.Approver, "bob": tenants.Approver, "alice": tenants.Approver, "amy": tenants.TenantAdmin} {
			s.tenants.Bind(tenant, "fake#"+who, role)
		}
	}
	return s
}

// asks makes the request "METHOD /path" of the caller and returns the status and the body.
func (s *site) asks(as, route, body string) (int, string) {
	s.Helper()
	method, path, _ := strings.Cut(route, " ")
	r := httptest.NewRequestWithContext(s.Context(), method, path, strings.NewReader(body))
	if as != "" {
		r.Header.Set("As", as)
	}
	resp := s.http.Do(httpdef.Public, r)
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		s.Fatal(err)
	}
	if resp.StatusCode < 300 && (resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Content-Type") != "application/json") {
		s.Errorf("%s answers with the header %v", route, resp.Header)
	}
	if (resp.StatusCode == 503) != (resp.Header.Get("Retry-After") != "") {
		s.Errorf("%s = %d with the header %v", route, resp.StatusCode, resp.Header)
	}
	return resp.StatusCode, string(b)
}

func (s *site) wants(as, route, body string, code int, answer string) {
	s.Helper()
	if got, text := s.asks(as, route, body); got != code || strings.TrimSpace(text) != answer {
		s.Errorf("%s as %q = %d %q, want %d %q", route, as, got, text, code, answer)
	}
}

// answer is the body of a request that succeeds.
func answer[T any](s *site, as, route, body string) (out T) {
	s.Helper()
	code, text := s.asks(as, route, body)
	d := json.NewDecoder(strings.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(&out); code != 200 || err != nil {
		s.Fatalf("%s as %q = %d %q, %v", route, as, code, text, err)
	}
	return out
}

// request asks for the approval of the plan n, as alice, who is an approver too.
func (s *site) request(tenant string, n byte, tier int) approval.Ticket {
	s.Helper()
	t, err := s.floor.Request(tenantsfake.As(s.Context(), tenant), conformance.Request(n, tier))
	if err != nil {
		s.Fatal(err)
	}
	return t
}

// untouched says that nobody has voted on the ticket.
func (s *site) untouched(tenant string, t approval.Ticket) {
	s.Helper()
	got, err := s.floor.Get(tenantsfake.As(s.Context(), tenant), t.ID)
	if err != nil || got.State != approval.Open || len(got.Decisions) != 0 {
		s.Errorf("the ticket is %+v, %v; want it open with no vote", got, err)
	}
}

func votes(t approval.Ticket) string { return "POST /v1/approvals/" + t.ID + ":decide" }

func says(vote approval.Vote, digest [32]byte) string {
	return fmt.Sprintf(`{"vote": %q, "digest": "%x"}`, vote, digest)
}

// ticket is the contract of an answer: a client reads these names.
type ticket struct {
	ID, Digest, ActionClass, Requester, State, Reason, Warning string
	Targets, Roles                                             []string
	For                                                        approval.Matter
	Asked, Tier, Quorum                                        int
	Decisions                                                  []struct {
		Subject, Vote, Source string
		Void                  bool
		At                    time.Time
	}
	Created, Expires time.Time
}

type listing struct{ Approvals []ticket }

func ids(l listing) (out []string) {
	for _, t := range l.Approvals {
		out = append(out, t.ID)
	}
	return out
}

// Two people approve a write of the tier 3 through the routes: each sees the ticket with its digest
// and with who voted before, and the vote is that of the caller, through this surface.
func TestTwoPeopleApproveThroughTheRoutes(t *testing.T) {
	s := newSite(t, nil)
	k, other := s.request("acme", 1, 3), s.request("acme", 2, 1)

	seen := answer[ticket](s, "acme ann", "GET /v1/approvals/"+k.ID, "")
	if seen.ID != k.ID || seen.Digest != hex.EncodeToString(k.Digest[:]) || seen.ActionClass != k.ActionClass || len(seen.Targets) != len(k.Targets) || seen.Targets[0] != k.Targets[0].String() ||
		seen.Requester != k.Requester || seen.Asked != 3 || seen.Tier != 3 || seen.Quorum != 2 || seen.State != "open" || !seen.Created.Equal(k.Created) || !seen.Expires.Equal(k.Expires) || seen.Decisions == nil {
		t.Errorf("the ticket %+v reads %+v", k, seen)
	}
	// Who decides reads what the ledger warns of.
	warned := conformance.Request(9, 1)
	warned.Warning = "A GitOps controller owns the target"
	warned.For = approval.Matter{Kind: approval.ForRisk, ID: "f-1", Says: [][2]string{{"reason", "nobody uses it"}}}
	table := approvalfake.Floor()
	table.Tiers["3"] = approval.Tier{Approvers: 2, Roles: []string{"operator"}, TTL: time.Hour}
	s.book.Store("globex", table)
	w, err := s.floor.Request(tenantsfake.As(s.Context(), "globex"), warned)
	if err != nil {
		t.Fatal(err)
	}
	if got := answer[ticket](s, "globex ann", "GET /v1/approvals/"+w.ID, ""); got.Warning != warned.Warning || seen.Warning != "" || !reflect.DeepEqual(got.For, warned.For) || seen.For.Kind != "" || got.Roles == nil || len(got.Roles) != 0 {
		t.Errorf("the ticket %+v reads %+v, and one with no warning %+v", w, got, seen)
	}
	high, err := s.floor.Request(tenantsfake.As(s.Context(), "globex"), conformance.Request(8, 3))
	if err != nil {
		t.Fatal(err)
	}
	if got := answer[ticket](s, "globex ann", "GET /v1/approvals/"+high.ID, ""); !slices.Equal(got.Roles, []string{"operator"}) {
		t.Errorf("the roles of the tier 3 read %q", got.Roles)
	}
	table.Tiers["3"] = approval.Tier{Approvers: 1}
	s.book.Store("globex", table)
	if got := answer[ticket](s, "globex ann", "GET /v1/approvals/"+high.ID, ""); got.Roles != nil || got.ID != high.ID {
		t.Errorf("with a table that does not hold the ticket reads %+v; want it, with no word on the roles", got)
	}
	if got := answer[ticket](s, "acme ann", votes(k), says("approve", k.Digest)); got.State != "open" || len(got.Decisions) != 1 {
		t.Errorf("the first vote gives %+v", got)
	}
	got := answer[ticket](s, "acme bob", votes(k), says("approve", k.Digest))
	if got.State != "approved" || len(got.Decisions) != 2 {
		t.Fatalf("the second vote gives %+v", got)
	}
	for i, who := range []string{"fake#ann", "fake#bob"} {
		if d := got.Decisions[i]; d.Subject != who || d.Vote != "approve" || d.Source != "approval-surface-api" || d.Void || d.At.IsZero() {
			t.Errorf("the vote %d is %+v, want that of %s", i, d, who)
		}
	}
	if got := answer[ticket](s, "acme ann", votes(other), says("deny", other.Digest)); got.State != "denied" {
		t.Errorf("a deny gives %+v", got)
	}

	for query, want := range map[string][]string{"": {other.ID, k.ID}, "?state=approved": {k.ID}, "?state=denied": {other.ID}, "?state=open": nil, "?state=expired": nil} {
		l := answer[listing](s, "acme amy", "GET /v1/approvals"+query, "")
		if l.Approvals == nil || !slices.Equal(ids(l), want) {
			t.Errorf("the list %q has %q, want %q", query, ids(l), want)
		}
		for _, k := range l.Approvals {
			if k.Decisions != nil {
				t.Errorf("the list %q tells the votes, which List does not give: %+v", query, k)
			}
		}
	}
	s.wants("acme amy", "GET /v1/approvals?state=Open", "", 400, "a state is open, approved, denied or expired")
}

// The voter is the caller of the request, and nothing in a body makes it another one: each body that
// names more than a vote and a digest is refused, whatever it says, and nobody has voted.
func TestABodyThatNamesASubjectIsRefused(t *testing.T) {
	s := newSite(t, nil)
	k := s.request("acme", 1, 1)
	good := says("approve", k.Digest)
	with := func(more string) string { return strings.TrimSuffix(good, "}") + ", " + more + "}" }
	for name, body := range map[string]string{
		"a subject":            with(`"subject": "fake#bob"`),
		"the subject of ann":   with(`"subject": "fake#ann"`),
		"no subject":           with(`"subject": null`),
		"a caller":             with(`"caller": {"tenant": "acme", "subject": "fake#bob", "verified": true}`),
		"verified":             with(`"verified": true`),
		"a tenant":             with(`"tenant": "globex"`),
		"a source":             with(`"source": "chat"`),
		"a subject behind it":  good + `{"subject": "fake#bob"}`,
		"a list":               "[" + good + "]",
		"nothing":              "",
		"null":                 "null",
		"no digest":            `{"vote": "approve"}`,
		"a digest that is not": `{"vote": "approve", "digest": "zz"}`,
		"a short digest":       `{"vote": "approve", "digest": "00"}`,
		"a long digest":        strings.Replace(good, `"digest": "`, `"digest": "00`, 1),
	} {
		if code, text := s.asks("acme ann", votes(k), body); code != 400 || !strings.Contains(text, "the voter is the caller of the request") {
			t.Errorf("a body with %s = %d %q, want 400", name, code, text)
		}
	}
	s.wants("acme ann", votes(k), says("abstain", k.Digest), 400, approval.ErrVote.Error())
	s.wants("acme ann", votes(k), good+strings.Repeat(" ", 5<<10), 413, "the body is over 4096 bytes")
	s.untouched("acme", k)
	if got := answer[ticket](s, "acme ann", votes(k)+"?subject=fake%23bob&tenant=globex", good); len(got.Decisions) != 1 || got.Decisions[0].Subject != "fake#ann" {
		t.Errorf("a vote of ann with bob in its query gives %+v", got)
	}
}

// A ticket of another tenant is one that nobody has: for who reads it, for who votes with its digest,
// and in the list. So is an id that no ticket has.
func TestATicketOfAnotherTenantIsNotFound(t *testing.T) {
	s := newSite(t, nil)
	k, own := s.request("acme", 1, 1), s.request("globex", 1, 1)
	good, unknown := says("approve", k.Digest), approval.ErrUnknown.Error()
	for _, route := range []string{"GET /v1/approvals/" + k.ID, votes(k)} {
		s.wants("globex ann", route, good, 404, unknown)
	}
	for _, id := range []string{"none", "NONE", "a.b", "%00", "a%2Fb", strings.Repeat("a", 41)} {
		s.wants("acme ann", "GET /v1/approvals/"+id, "", 404, unknown)
		s.wants("acme ann", "POST /v1/approvals/"+id+":decide", good, 404, unknown)
	}
	s.wants("acme ann", "POST /v1/approvals/"+k.ID, good, 404, "404 page not found")
	s.wants("acme ann", "POST /v1/approvals/"+k.ID+":delete", good, 404, "404 page not found")
	s.untouched("acme", k)
	s.untouched("globex", own)
	if l := answer[listing](s, "globex ann", "GET /v1/approvals", ""); !slices.Equal(ids(l), []string{own.ID}) {
		t.Errorf("the list of globex has %q, want %q", ids(l), own.ID)
	}
}

// Who may decide sees what to decide on, and an administrator of the tenant may look at it and no more.
func TestEachRouteAsksForItsPermission(t *testing.T) {
	s := newSite(t, nil)
	k := s.request("acme", 1, 1)
	good := says("approve", k.Digest)
	for _, role := range []tenants.Role{tenants.Viewer, tenants.Operator, tenants.Harness} {
		s.tenants.Bind("acme", "fake#"+string(role), role)
	}
	s.tenants.Bind("globex", "fake#ivy", tenants.Approver)
	for _, route := range []string{"GET /v1/approvals", "GET /v1/approvals/" + k.ID, votes(k)} {
		s.wants("", route, good, 401, "unauthorized")
		for _, who := range []string{"nobody", "viewer", "operator", "harness", "ivy"} {
			s.wants("acme "+who, route, good, 403, "forbidden")
		}
	}
	s.wants("acme amy", votes(k), good, 403, "forbidden")
	s.untouched("acme", k)
	for _, who := range []string{"amy", "ann"} {
		answer[listing](s, "acme "+who, "GET /v1/approvals", "")
		answer[ticket](s, "acme "+who, "GET /v1/approvals/"+k.ID, "")
	}
}

// What approval refuses is refused, by its own rules and not by any of the surface.
func TestTheFloorDecides(t *testing.T) {
	s := newSite(t, nil)
	k := s.request("acme", 1, 3)
	good := says("approve", k.Digest)
	s.wants("acme ann?", votes(k), good, 403, approval.ErrCaller.Error())
	s.wants("acme alice", votes(k), good, 403, approval.ErrRequester.Error())
	s.wants("acme ann", votes(k), says("approve", [32]byte{9}), 409, approval.ErrDigest.Error())
	s.untouched("acme", k)
	answer[ticket](s, "acme ann", votes(k), good)
	s.wants("acme ann", votes(k), good, 409, approval.ErrVoted.Error())
	answer[ticket](s, "acme bob", votes(k), good)
	s.wants("acme bob", votes(k), good, 409, approval.ErrClosed.Error())
	if strings.Contains(s.log.String(), "level=WARN") {
		t.Errorf("a refusal that a caller can cause at will is logged as a failure:\n%s", s.log)
	}
}

// broken is an approval of which every call fails.
type broken struct{ err error }

func (b broken) Request(context.Context, approval.Request) (approval.Ticket, error) {
	return approval.Ticket{}, b.err
}
func (b broken) Decide(context.Context, string, identities.Caller, approval.Vote, [32]byte, string, approval.Revision) (approval.Ticket, error) {
	return approval.Ticket{}, b.err
}
func (b broken) Rule(context.Context, approval.Ticket) (approval.Tier, error) {
	return approval.Tier{}, b.err
}
func (b broken) Recheck(context.Context, string) (approval.Ticket, error) {
	return approval.Ticket{}, b.err
}
func (b broken) Withdraw(context.Context, string) (approval.Ticket, error) {
	return approval.Ticket{}, b.err
}
func (b broken) Get(context.Context, string) (approval.Ticket, error) {
	return approval.Ticket{}, b.err
}
func (b broken) List(context.Context, approval.State) ([]approval.Ticket, error) {
	return nil, b.err
}

// What a provider adds to a refusal goes to the log and never to the caller: it may quote a listener
// or the table of the tenant.
func TestAFailureIsForTheLog(t *testing.T) {
	const detail = "what nobody outside is told"
	for name, c := range map[string]struct {
		err    error
		code   int
		says   string
		logged bool
	}{
		"the table":       {fmt.Errorf("%w: %s", approval.ErrPolicy, detail), 503, approval.ErrPolicy.Error(), true},
		"the gate":        {fmt.Errorf("%w: %s", approval.ErrGate, detail), 503, approval.ErrGate.Error(), true},
		"a role":          {fmt.Errorf("%w: %s", tenants.ErrDenied, detail), 403, tenants.ErrDenied.Error(), false},
		"the database":    {errors.New(detail), 500, "the request failed", true},
		"a provider gone": {fmt.Errorf("%s: %w", detail, kernel.ErrInactive), 503, "a provider restarts: try again", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, broken{c.err})
			for _, route := range []string{"GET /v1/approvals", "GET /v1/approvals/a1", "POST /v1/approvals/a1:decide"} {
				s.wants("acme ann", route, says("approve", [32]byte{1}), c.code, c.says)
			}
			if got := strings.Count(s.log.String(), detail); (got == 3) != c.logged || !c.logged && got != 0 {
				t.Errorf("the log has the reason %d times:\n%s", got, s.log)
			}
		})
	}
}
