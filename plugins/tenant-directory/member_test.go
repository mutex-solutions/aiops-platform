// SPDX-License-Identifier: Apache-2.0

package tenantdirectory_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

const issuer = "https://id.example.org"

// groups is a config in which each group of the pairs gives the role behind it.
func groups(of ...string) map[string]any {
	var list []any
	for i := 0; i < len(of); i += 2 {
		list = append(list, map[string]any{"group": of[i], "role": of[i+1]})
	}
	return map[string]any{"groups": list}
}

// by is a request of name in the tenant, whose token names the groups, and the subject of name.
func (s *site) by(tenant, name string, groups ...string) (context.Context, string) {
	who := identitiesfake.CallerOf(tenant, identities.Claim{Issuer: issuer, Subject: name, Verified: true, Groups: groups})
	return identities.With(s.as(tenant), who), who.Subject()
}

// may says whether subject has the permission under ctx. An error that is no denial ends the test.
func (s *site) may(ctx context.Context, subject string, p tenants.Permission) bool {
	s.Helper()
	err := s.authz.Check(ctx, subject, p)
	if err != nil && !errors.Is(err, tenants.ErrDenied) {
		s.Fatalf("Check of %s for %s: %v", p, subject, err)
	}
	return err == nil
}

// again starts the row with another config.
func (s *site) again(config map[string]any) {
	s.Helper()
	if err := s.row.Dispose(s.Context()); err != nil {
		s.Fatal(err)
	}
	s.mount(config)
}

// changes are the details of the records that say what a group gave, in order.
func (s *site) changes(tenant string) (out []map[string]string) {
	s.Helper()
	page, err := s.chain.Export(s.as(tenant), 0, audit.MaxPage)
	if err != nil {
		s.Fatal(err)
	}
	for _, e := range page.Events {
		if e.Action == "tenant_member.changed" {
			if e.Actor != e.Object || e.Object != issuer+"#ann" {
				s.Errorf("the record is of %s by %s, want ann for both", e.Object, e.Actor)
			}
			out = append(out, e.Detail)
		}
	}
	return out
}

const members = "SELECT concat_ws(' ', subject, groups, roles) FROM group_member"

// TestAGroupGivesItsRoles: by its whole name, for the people of its issuer alone, in the tenant of the caller
// alone, and beside what is bound. It gives nothing over the platform.
func TestAGroupGivesItsRoles(t *testing.T) {
	s := newSite(t, groups(issuer+"#/platform-admins", "tenant-admin", issuer+"#/platform-admins", "operator", "https://partner.example.org#/guests", "viewer"))
	s.made("acme", "globex")
	for name, c := range map[string]struct {
		groups []string
		want   []tenants.Role
	}{
		"the group":                  {[]string{"/others", "/platform-admins"}, []tenants.Role{tenants.Operator, tenants.TenantAdmin}},
		"none":                       {nil, nil},
		"another case":               {[]string{"/Platform-Admins"}, nil},
		"a group below it":           {[]string{"/platform-admins/x", "/guests/platform-admins"}, nil},
		"its short name":             {[]string{"platform-admins"}, nil},
		"a space behind it":          {[]string{"/platform-admins "}, nil},
		"two names in one":           {[]string{"/others,/platform-admins", "/others\n/platform-admins"}, nil},
		"the group of an issuer":     {[]string{"/guests"}, nil},
		"the text of the config":     {[]string{issuer + "#/platform-admins"}, nil},
		"the group of all of a site": {[]string{""}, nil},
	} {
		ctx, ann := s.by("acme", "ann", c.groups...)
		if got, err := s.authz.Roles(ctx, ann); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s gives %q, %v; want %q", name, got, err, c.want)
		}
		if got := s.may(ctx, ann, tenants.BindingsWrite); got != (c.want != nil) {
			t.Errorf("%s gives the right to bind: %t", name, got)
		}
		if s.may(ctx, ann, tenants.ManagePlatform) || s.may(ctx, ann, tenants.ManagePlugins) {
			t.Errorf("%s gives something over the platform", name)
		}
	}
	ctx, ann := s.by("acme", "ann", "/platform-admins")
	for _, tenant := range []string{"globex", "nobody"} { // the second is not in the directory
		in, _ := tenants.FromContext(s.as(tenant))
		if s.may(tenants.With(ctx, in), ann, tenants.ChatAsk) {
			t.Errorf("a group of acme counts in %s", tenant)
		}
	}
	if there, _ := s.by("nobody", "ann", "/platform-admins"); s.may(there, ann, tenants.ChatAsk) {
		t.Error("a group counts in a tenant that the directory does not hold")
	}
	if _, bob := s.by("acme", "bob"); s.may(ctx, bob, tenants.ChatAsk) {
		t.Error("the group of the caller counts for another subject")
	}
	if err := s.dir.PutBinding(s.as("acme"), tenants.Binding{Subject: ann, Role: tenants.Approver}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.authz.Roles(ctx, ann); err != nil || !slices.Equal(got, []tenants.Role{tenants.Approver, tenants.Operator, tenants.TenantAdmin}) {
		t.Errorf("a role by hand and two by group are %q, %v", got, err)
	}
	operator := identitiesfake.SiteOperator()
	if err := s.dir.PutBinding(s.as("acme"), tenants.Binding{Subject: operator.Subject(), Role: tenants.TenantAdmin}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.authz.Roles(identities.With(s.as("acme"), operator), operator.Subject()); err != nil || got != nil {
		t.Errorf("the site operator has the roles %q, %v", got, err)
	}
}

// TestATokenWithoutTheGroupEndsTheRole: at once, for the request and behind it, and nothing of it is kept.
func TestATokenWithoutTheGroupEndsTheRole(t *testing.T) {
	s := newSite(t, groups(issuer+"#ops", "operator"))
	s.made("acme")
	in, ann := s.by("acme", "ann", "ops")
	behind := tenants.LastSeen(s.as("acme"))
	if !s.may(in, ann, tenants.ChatAsk) || !s.may(behind, ann, tenants.ChatAsk) {
		t.Fatal("the group gives nothing")
	}
	out, _ := s.by("acme", "ann", "others")
	for name, ctx := range map[string]context.Context{"the request": out, "the request with the mark": tenants.LastSeen(out)} {
		if s.may(ctx, ann, tenants.ChatAsk) {
			t.Errorf("%s of a token without the group has the role", name)
		}
	}
	if s.may(behind, ann, tenants.ChatAsk) {
		t.Error("what an older token said counts still")
	}
	if got := s.held("acme", members); len(got) != 0 {
		t.Errorf("the directory keeps %q", got)
	}
	if got := s.changes("acme"); len(got) != 2 || got[0]["roles"] != `["operator"]` || got[1]["roles"] != "" {
		t.Errorf("the chain says %v, want the role and then none", got)
	}
}

// TestWhatWasSeenLastCountsForADay: for whoever asks for it and nobody else, such as a chat surface, which has
// neither the caller nor the mark; and by the mapping of now.
func TestWhatWasSeenLastCountsForADay(t *testing.T) {
	config := groups(issuer+"#ops", "operator")
	s := newSite(t, config)
	s.made("acme", "globex")
	in, ann := s.by("acme", "ann", "ops")
	if !s.may(in, ann, tenants.ChatAsk) {
		t.Fatal("the group gives nothing")
	}
	behind := func(what string, want bool) {
		t.Helper()
		if got := s.may(tenants.LastSeen(s.as("acme")), ann, tenants.ChatAsk); got != want {
			t.Errorf("behind the request, %s: %t, want %t", what, got, want)
		}
		if s.may(s.as("acme"), ann, tenants.ChatAsk) || s.may(tenants.LastSeen(s.as("globex")), ann, tenants.ChatAsk) {
			t.Errorf("%s, it counts without the mark or in another tenant", what)
		}
		bob, _ := s.by("acme", "bob", "others")
		if got := s.may(tenants.LastSeen(bob), ann, tenants.ChatAsk); got != want { // as for a vote given before that of bob
			t.Errorf("in the request of another person, %s: %t, want %t", what, got, want)
		}
	}
	behind("at once", true)
	s.exec("acme", "UPDATE group_member SET seen_at = now() - interval '23 hours'")
	behind("after 23 hours", true)
	s.exec("acme", "UPDATE group_member SET seen_at = now() - interval '25 hours'")
	behind("after 25 hours", false)
	if !s.may(in, ann, tenants.ChatAsk) {
		t.Error("a token of now gives nothing behind an old line")
	}
	behind("seen again", true)
	s.again(groups(issuer+"#others", "operator"))
	behind("with a mapping that lacks the group", false)
	s.again(config)
	behind("with the mapping back", true)
	if err := s.life.Drive(s.as("acme")); err != nil { // the undo, and then the step
		t.Fatal(err)
	}
	behind("in a tenant that was removed and made again", false)
	if got := s.held("acme", members); len(got) != 0 {
		t.Errorf("the undo leaves %q", got)
	}
}

// TestTheChainExplainsAGroupOnce: a change is one record however many requests come at once, and what stays the
// same is none; and no role counts that the chain does not explain.
func TestTheChainExplainsAGroupOnce(t *testing.T) {
	s := newSite(t, groups(issuer+"#ops", "operator", issuer+"#ops", "viewer"))
	s.made("acme")
	ctx, ann := s.by("acme", "ann", "ops", "a stranger's\nname")
	s.mute.Store(true)
	if err := s.authz.Check(ctx, ann, tenants.ChatAsk); err == nil || errors.Is(err, tenants.ErrDenied) {
		t.Errorf("Check with a chain that takes no record = %v; want an error that is no denial", err)
	}
	if got := s.held("acme", members); len(got) != 0 {
		t.Errorf("without its record the directory keeps %q", got)
	}
	s.mute.Store(false)
	asks := func(rounds, atOnce int) {
		t.Helper()
		for range rounds {
			var all sync.WaitGroup
			for range atOnce {
				all.Go(func() {
					if err := s.authz.Check(ctx, ann, tenants.ChatAsk); err != nil {
						t.Error(err)
					}
				})
			}
			all.Wait()
		}
	}
	want := []map[string]string{{"groups": `["` + issuer + `#ops"]`, "roles": `["operator","viewer"]`}}
	says := func(when string) {
		t.Helper()
		if got := s.changes("acme"); !slices.EqualFunc(got, want, maps.Equal) {
			t.Errorf("%s the chain says %v, want %v", when, got, want)
		}
	}
	asks(1, 8)
	says("after requests at once")
	asks(50, 1)
	says("after fifty more")
	s.exec("acme", "UPDATE group_member SET seen_at = now() - interval '2 hours'")
	asks(1, 8)
	if got := s.held("acme", "SELECT (seen_at > now() - interval '1 hour')::text FROM group_member"); !slices.Equal(got, []string{"true"}) {
		t.Errorf("the line was seen lately: %q", got)
	}
	says("after a line of two hours")
	s.again(groups(issuer+"#ops", "operator"))
	want = append(want, map[string]string{"groups": want[0]["groups"], "roles": `["operator"]`})
	asks(2, 4)
	says("after a change of the mapping")
	s.again(groups(issuer+"#ops", "operator", issuer+"#ops", "approver"))
	behind := tenants.LastSeen(s.as("acme"))
	if !s.may(behind, ann, tenants.ChatAsk) || s.may(behind, ann, tenants.ApprovalsDecide) {
		t.Error("behind the request the roles are not those that the chain has")
	}
	says("before a request with a role more")
	want = append(want, map[string]string{"groups": want[0]["groups"], "roles": `["approver","operator"]`})
	asks(2, 4)
	says("after a request with a role more")
	if !s.may(behind, ann, tenants.ApprovalsDecide) {
		t.Error("behind the request the role that the chain has now does not count")
	}
}

// TestWithoutGroupsNothingIsKept: a site that maps none keeps and says nothing of a token that names some.
func TestWithoutGroupsNothingIsKept(t *testing.T) {
	s := newSite(t, admins(issuer+"#ann", "approver"))
	s.made("acme")
	ctx, ann := s.by("acme", "ann", "ops")
	if s.may(ctx, ann, tenants.ChatAsk) || !s.may(ctx, ann, tenants.ApprovalsDecide) {
		t.Error("the roles of ann are not those that are bound to her")
	}
	if got, said := s.held("acme", members), s.changes("acme"); len(got)+len(said) != 0 {
		t.Errorf("the directory keeps %q, and the chain says %v", got, said)
	}
}

// TestWhoAdministersByAGroupMayWrite: the directory asks for the right of a writer as authz does, so a site whose
// administrators are a group is not locked out of its own bindings, nor is one that moves from names to a group.
// The group ends with the token, counts in its tenant alone, and nobody gets the platform by it.
func TestWhoAdministersByAGroupMayWrite(t *testing.T) {
	s := newSite(t, admins(issuer+"#ann", "tenant-admin", issuer+"#root", "platform-admin"))
	s.made("acme", "globex")
	config := groups(issuer+"#admins", "tenant-admin")
	config["admins"] = admins(issuer+"#root", "platform-admin")["admins"]
	s.again(config)
	s.until("ann, whom the config names no more, has no role", func() bool {
		held, err := s.dir.Bindings(s.as("acme"))
		return err == nil && len(held) == 0
	})
	in, ann := s.by("acme", "ann", "admins")
	b := tenants.Binding{Subject: issuer + "#bob", Role: tenants.TenantAdmin}
	// The first call of ann with a group is the write itself: its transaction has the record of the group too.
	if err := s.dir.PutBinding(in, b); err != nil {
		t.Fatalf("an administrator by group binds: %v", err)
	}
	if got := s.changes("acme"); len(got) != 1 || got[0]["roles"] != `["tenant-admin"]` {
		t.Errorf("the chain says %v of the group", got)
	}
	out, _ := s.by("acme", "ann", "others")
	other, _ := tenants.FromContext(s.as("globex"))
	self := tenants.PlatformUser{Subject: ann, Role: tenants.PlatformAdmin}
	root, _ := s.by("acme", "root")
	for name, err := range map[string]error{
		"the token of ann without the group":   s.dir.DeleteBinding(out, b),
		"the group of acme in globex":          s.dir.PutBinding(tenants.With(in, other), b),
		"an administrator by group, for more":  s.dir.PutPlatformUser(in, self),
		"the platform-admin, who has no group": s.dir.PutBinding(root, b),
	} {
		if !errors.Is(err, tenants.ErrDenied) {
			t.Errorf("%s: %v, want ErrDenied", name, err)
		}
	}
	if held, err := s.dir.Bindings(s.as("acme")); err != nil || !slices.Equal(held, []tenants.Binding{b}) {
		t.Errorf("after the refusals the bindings are %v, %v", held, err)
	}
	if err := s.dir.DeleteBinding(in, b); err != nil {
		t.Errorf("an administrator by group takes back: %v", err)
	}
	if err := s.dir.DeletePlatformUser(root, tenants.PlatformUser{Subject: issuer + "#root", Role: tenants.PlatformAdmin}); !errors.Is(err, tenants.ErrLast) {
		t.Errorf("the last platform-admin removes himself: %v, want ErrLast", err)
	}
}
