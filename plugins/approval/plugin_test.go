// SPDX-License-Identifier: Apache-2.0

package approval_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/approval"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/conformance"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}

func TestConfigIsChecked(t *testing.T) {
	with := func(do func(tiers map[string]any)) map[string]any {
		c := conformance.Config(conformance.Table())
		do(c["tiers"].(map[string]any))
		return c
	}
	for name, c := range map[string]struct {
		config map[string]any
		want   string // "" for a good one
	}{
		"the floor":        {with(func(map[string]any) {}), ""},
		"nothing":          {nil, "the tier 0 is missing"},
		"a tier missing":   {with(func(m map[string]any) { delete(m, "2") }), "the tier 2 is missing"},
		"nobody at 0":      {with(func(m map[string]any) { m["0"] = map[string]any{} }), "needs 1 approvers"},
		"one person at 3":  {with(func(m map[string]any) { m["3"] = map[string]any{"approvers": int64(1)} }), "needs 2 approvers"},
		"an unknown field": {with(func(m map[string]any) { m["3"] = map[string]any{"approver": int64(2)} }), "unknown field"},
		"a raise":          {map[string]any{"raise": map[string]any{"delete-pod": "L2"}, "tiers": with(func(map[string]any) {})["tiers"]}, ""},
		"a raise too high": {map[string]any{"raise": map[string]any{"delete-pod": "L4"}, "tiers": with(func(map[string]any) {})["tiers"]}, "cannot be raised"},
		"no time":          {map[string]any{"ttl": "0s", "tiers": with(func(map[string]any) {})["tiers"]}, "ttl"},
	} {
		if _, err := approval.Plugin.Decode(c.config); (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// running is a site with a consumer of the row, for which ann and bob may decide.
func running(t *testing.T) (*site, def.Approval) {
	t.Helper()
	s, floor := runningWith(t, conformance.Table())
	for _, who := range []string{"fake#ann", "fake#bob"} {
		s.Tenants.Bind("acme", who, tenants.Approver)
	}
	return s, floor
}

func runningWith(t *testing.T, table def.Table, authz ...kernel.Plugin) (*site, def.Approval) {
	t.Helper()
	s := newSite(t, conformance.Config(table), authz...)
	s.Composition.Commit(composition.Generation{Scope: composition.ScopeProcess})
	var floor def.Approval
	f := s.Root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/consumer", Inject: []kernel.Dep{kernel.Need(def.Key)},
		Apply: func(c *kernel.Context, _ any) error { floor = def.Key.Of(c); return nil }}), nil)
	if err := f.Await(t.Context()); err != nil || floor == nil {
		t.Fatalf("the consumer: %v", err)
	}
	return s, floor
}

// byGroup is an authz in which the group approvers makes an approver: that of the caller for himself, and behind
// his request what was seen last, as aiops/tenant-directory has it (ADR-071 decisions 5 and 6).
type byGroup map[string]bool // who was seen in it last

func (g byGroup) Roles(ctx context.Context, subject string) ([]tenants.Role, error) {
	if who, _ := identities.FromContext(ctx); who.Subject() == subject {
		g[subject] = slices.Contains(who.Groups(), "approvers")
	} else if !tenants.OfLastSeen(ctx) {
		return nil, nil
	}
	if !g[subject] {
		return nil, nil
	}
	return []tenants.Role{tenants.Approver}, nil
}

func (g byGroup) Check(ctx context.Context, subject string, p tenants.Permission) error {
	if held, _ := g.Roles(ctx, subject); !slices.ContainsFunc(held, func(r tenants.Role) bool { return r.Allows(p) }) {
		return tenants.ErrDenied
	}
	return nil
}

// A vote that somebody has by his group holds while others vote and until the action, at a tier that asks for the
// role too, and lapses once what was seen of him does. Who asks has no vote by a group either, and one that nobody
// saw in a request, as from a chat service, has none by what was seen last.
func TestAVoteByGroup(t *testing.T) {
	seen := byGroup{}
	table := conformance.Table()
	for n, tier := range table.Tiers {
		tier.Roles = []string{string(tenants.Approver)}
		table.Tiers[n] = tier
	}
	_, floor := runningWith(t, table, kernel.Define(kernel.Plugin{ID: "aiops-test/authz", Provides: []kernel.AnyKey{tenants.AuthzKey},
		Apply: func(c *kernel.Context, _ any) error { return tenants.AuthzKey.Provide(c, tenants.Authz(seen)) }}))
	as := tenantsfake.As(t.Context(), "acme")
	k, err := floor.Request(as, conformance.Request(1, 3))
	if err != nil {
		t.Fatal(err)
	}
	votes := func(name string, groups ...string) (def.Ticket, error) {
		by := identitiesfake.CallerOf("acme", identities.Claim{Issuer: identitiesfake.Issuer, Subject: name, Verified: true, Groups: groups})
		return floor.Decide(identities.With(as, by), k.ID, by, def.VoteApprove, k.Digest, "test", "")
	}
	if _, err := votes("alice", "approvers"); !errors.Is(err, def.ErrRequester) {
		t.Errorf("the vote of who asks, by a group = %v, want ErrRequester", err)
	}
	if _, err := votes("cat", "others"); !errors.Is(err, tenants.ErrDenied) {
		t.Errorf("a vote with no group = %v, want ErrDenied", err)
	}
	if got, err := votes("ann", "approvers"); err != nil || got.State != def.Open {
		t.Fatalf("the first vote leaves %+v, %v", got, err)
	}
	if _, err := floor.Decide(as, k.ID, identitiesfake.Caller("acme", "bob", true), def.VoteApprove, k.Digest, "chat", ""); !errors.Is(err, tenants.ErrDenied) {
		t.Errorf("a vote with no request behind it = %v, want ErrDenied", err)
	}
	if got, err := votes("bob", "approvers"); err != nil || got.State != def.Approved {
		t.Fatalf("the second vote leaves %+v, %v; want the first one to count", got, err)
	}
	if got, err := floor.Recheck(as, k.ID); err != nil || got.State != def.Approved {
		t.Errorf("before the action the ticket is %+v, %v", got, err)
	}
	seen["fake#ann"] = false // her line is older than a day, or a newer token of hers lacks the group
	if got, err := floor.Recheck(as, k.ID); err != nil || got.State != def.Open || !slices.Equal(got.Approvers(), []string{"fake#bob"}) {
		t.Errorf("once a vote lapsed the ticket is %+v, %v; want it open with that of bob", got, err)
	}
}

// Each ticket has a sweep of its own at the end of its time, written with it, and one that is open
// again after a recheck has another one. A sweep that comes early waits, and one that finds the
// ticket decided writes nothing.
func TestEachTicketIsSweptAtItsEnd(t *testing.T) {
	s, floor := running(t)
	ctx := tenantsfake.As(t.Context(), "acme")
	waiting := func() (at []time.Time) {
		for _, j := range s.jobs.Held() {
			if j.State == jobsfake.Waiting && j.Tenant == "acme" {
				at = append(at, j.Job.RunAt)
			}
		}
		return at
	}
	a, err := floor.Request(ctx, conformance.Request(1, 1))
	b, berr := floor.Request(ctx, conformance.Request(2, 1))
	if err := errors.Join(err, berr); err != nil {
		t.Fatal(err)
	}
	if got := waiting(); len(got) != 2 || !got[0].Equal(a.Expires) || !got[1].Equal(b.Expires) {
		t.Fatalf("the sweeps run at %v, want %v and %v", got, a.Expires, b.Expires)
	}
	s.jobs.Advance(2 * time.Hour) // of the queue alone: the clock of the row is behind it
	if _, err := s.jobs.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := floor.Get(ctx, a.ID); err != nil || got.State != def.Open || len(waiting()) != 2 {
		t.Errorf("a sweep that came early leaves %+v, %v and %d sweeps", got, err, len(waiting()))
	}
	if _, err := floor.Decide(ctx, a.ID, identitiesfake.Caller("acme", "ann", true), def.VoteApprove, a.Digest, "test", ""); err != nil {
		t.Fatal(err)
	}
	s.Tenants.Bind("acme", "fake#ann", tenants.Viewer)
	if err := s.directory(t).DeleteBinding(ctx, tenants.Binding{Subject: "fake#ann", Role: tenants.Approver}); err != nil {
		t.Fatal(err)
	}
	again, err := floor.Recheck(ctx, a.ID)
	if err != nil || again.State != def.Open || !again.Expires.After(a.Expires) {
		t.Fatalf("Recheck = %+v, %v", again, err)
	}
	if got := waiting(); len(got) != 3 || !slices.ContainsFunc(got, again.Expires.Equal) {
		t.Errorf("a ticket that is open again is swept at %v, want %v among them", got, again.Expires)
	}
}

func (s *site) directory(t *testing.T) (d tenants.Tenants) {
	t.Helper()
	f := s.Root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/directory", Inject: []kernel.Dep{kernel.Need(tenants.Key)},
		Apply: func(c *kernel.Context, _ any) error { d = tenants.Key.Of(c); return nil }}), nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return d
}

// A ticket from before version 2 of the schema says of nothing what it stands for, and is voted on as before.
func TestATicketOfTheVersionBefore(t *testing.T) {
	s, floor := running(t)
	ctx := tenantsfake.As(t.Context(), "acme")
	q := conformance.Request(1, 1)
	q.For = def.Matter{Kind: def.ForChange, ID: "c-1"}
	a, err := floor.Request(ctx, q)
	if err != nil || a.For.ID != "c-1" {
		t.Fatalf("Request = %+v, %v", a, err)
	}
	s.exec("acme", "UPDATE approval_request SET stands_for = DEFAULT")
	old, err := floor.Get(ctx, a.ID)
	if err != nil || old.For.Kind != "" || old.For.ID != "" {
		t.Fatalf("Get = %+v, %v; want a ticket that says nothing", old, err)
	}
	if got, err := floor.Decide(ctx, a.ID, identitiesfake.Caller("acme", "ann", true), def.VoteApprove, a.Digest, "test", old.Revision()); err != nil || got.State != def.Approved {
		t.Errorf("a vote on it = %+v, %v", got, err)
	}
}

// A sweep ends more tickets than one page holds, each once.
func TestASweepEndsEveryOverdueTicket(t *testing.T) {
	s, floor := running(t)
	ctx := tenantsfake.As(t.Context(), "acme")
	const n = 120
	for i := range n {
		if _, err := floor.Request(ctx, conformance.Request(byte(i+1), 1)); err != nil {
			t.Fatal(err)
		}
	}
	s.exec("acme", "UPDATE approval_request SET expires_at = now() - interval '1 second'")
	s.Sweep(t, "acme")
	open, err := floor.List(ctx, def.Open)
	expired, xerr := floor.List(ctx, def.Expired)
	if err := errors.Join(err, xerr); err != nil || len(open) != 0 || len(expired) != n {
		t.Errorf("%d tickets are open and %d expired, %v", len(open), len(expired), err)
	}
	ended := 0
	for _, e := range s.Events(t, "acme") {
		if e.Topic == def.TopicDecided {
			ended++
		}
	}
	if ended != n {
		t.Errorf("%d tickets have %d events of an end", n, ended)
	}
}

// The wait of a ticket is measured once, at its end, by how it ended.
func TestTheWaitIsMeasured(t *testing.T) {
	s, floor := running(t)
	ctx := tenantsfake.As(t.Context(), "acme")
	a, err := floor.Request(ctx, conformance.Request(1, 3))
	if err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"ann", "bob"} {
		if _, err := floor.Decide(ctx, a.ID, identitiesfake.Caller("acme", who, true), def.VoteApprove, a.Digest, "test", ""); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	for _, x := range s.metrics.Series() {
		if x.Name == "aiops_approval_wait_seconds" {
			n++
			if x.Count != 1 || x.Labels[len(x.Labels)-1].Value != string(def.Approved) {
				t.Errorf("the wait is %+v", x)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d series of the wait", n)
	}
}

// No text that the row keeps of a call says what a listener answered: its error may hold anything.
func TestAnErrorOfAListenerStaysOut(t *testing.T) {
	s, floor := running(t)
	ctx := tenantsfake.As(t.Context(), "acme")
	f := s.Root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/freeze", Hooks: []kernel.HookUse{def.Gates.Use("policy"), def.Gates.Use("window")},
		Apply: func(c *kernel.Context, _ any) error {
			def.Gates.On(c, "policy", func(context.Context, def.GateRequest) (def.Verdict, error) { return def.Allow, errors.New("SECRET") })
			def.Gates.On(c, "window", func(context.Context, def.GateRequest) (def.Verdict, error) { return def.Deny, nil })
			return nil
		}}), nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := floor.Request(ctx, conformance.Request(1, 1))
	if err != nil || got.State != def.Denied || strings.Contains(got.Reason, "SECRET") {
		t.Errorf("Request = %+v, %v", got, err)
	}
	for _, r := range s.Records(t, "acme") {
		for k, v := range r.Detail {
			if strings.Contains(v, "SECRET") {
				t.Errorf("the record %s holds %s: %s", r.Action, k, v)
			}
		}
	}
}
