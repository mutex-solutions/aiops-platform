// SPDX-License-Identifier: Apache-2.0

package tenantdirectory_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tenantdirectory "github.com/mutex-solutions/aiops-platform/plugins/tenant-directory"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

func TestConfigIsChecked(t *testing.T) {
	admin := func(subject, role string) map[string]any { return map[string]any{"subject": subject, "role": role} }
	ann := admin("https://id.example.org#ann", "tenant-admin")
	group := func(name, role string) map[string]any {
		return map[string]any{"groups": []any{map[string]any{"group": name, "role": role}, map[string]any{"group": "i#other", "role": "viewer"}}}
	}
	for name, tc := range map[string]struct {
		raw  map[string]any
		want string // "" for a config that is good
	}{
		"none":                  {nil, ""},
		"all":                   {map[string]any{"admins": []any{ann, admin("i#root", "platform-admin")}, "limits": map[string]any{"jobRates": map[string]any{"ingest": int64(0)}}}, ""},
		"no issuer":             {map[string]any{"admins": []any{admin("ann", "viewer")}}, "is not <issuer>#<subject>"},
		"an empty issuer":       {map[string]any{"admins": []any{admin("#ann", "viewer")}}, "is not <issuer>#<subject>"},
		"no subject":            {map[string]any{"admins": []any{admin("i#", "viewer")}}, "is not <issuer>#<subject>"},
		"no role":               {map[string]any{"admins": []any{admin("i#ann", "owner")}}, "is no role"},
		"twice":                 {map[string]any{"admins": []any{ann, ann}}, "twice"},
		"no class":              {map[string]any{"limits": map[string]any{"jobRates": map[string]any{"fast": int64(1)}}}, "fast"},
		"below zero":            {map[string]any{"limits": map[string]any{"jobRates": map[string]any{"ingest": int64(-1)}}}, "a rate of -1"},
		"a budget of nothing":   {map[string]any{"limits": map[string]any{"runBudgets": map[string]any{"incident": map[string]any{}}}}, "is not <pillar>/<kind>"},
		"a group":               {group("https://id.example.org#/platform admins#1", "tenant-admin"), ""},
		"a group twice":         {group("i#other", "viewer"), "twice"},
		"a group of nobody":     {group("/platform-admins", "viewer"), "is not <issuer>#<name>"},
		"a group with no name":  {group("i#", "viewer"), "is not <issuer>#<name>"},
		"a group on two lines":  {group("i#a\nb", "viewer"), "on one line"},
		"a group of installers": {group("i#a", "platform-admin"), "is no role that a group gives"},
		"a group of processes":  {group("i#a", "harness"), "is no role that a group gives"},
		"a group of owners":     {group("i#a", "owner"), "is no role that a group gives"},
		"a negative cap":        {map[string]any{"limits": map[string]any{"runBudgets": map[string]any{"default": map[string]any{"steps": int64(-1)}}}}, "is negative"},
	} {
		if _, err := tenantdirectory.Plugin.Decode(tc.raw); (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

// TestNoConfigStopsTheSealOfAChain: the seal of the audit chain of a tenant is a job of the
// class reconcile, so a rate of 0 for it would leave what is changed in the chain unseen.
func TestNoConfigStopsTheSealOfAChain(t *testing.T) {
	if _, err := tenantdirectory.Plugin.Decode(rates(map[string]any{"reconcile": int64(0)})); err == nil || !strings.Contains(err.Error(), "audit") {
		t.Errorf("a rate of 0 for reconcile: %v", err)
	}
	if _, err := tenantdirectory.Plugin.Decode(rates(map[string]any{"reconcile": int64(1)})); err != nil {
		t.Errorf("a rate of 1 for reconcile: %v", err)
	}
}

func rates(of map[string]any) map[string]any {
	return map[string]any{"limits": map[string]any{"jobRates": of}}
}

// actions are the actions of the chain of a tenant, in order.
func (s *site) actions(tenant string) (out []string) {
	s.Helper()
	page, err := s.chain.Export(s.as(tenant), 0, audit.MaxPage)
	if err != nil {
		s.Fatal(err)
	}
	for _, e := range page.Events {
		if e.Action != audit.Sealed {
			out = append(out, e.Action)
		}
	}
	return out
}

func (s *site) until(what string, ok func() bool) {
	s.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			s.Fatalf("not in 20 s: %s", what)
		}
	}
}

// TestLimitsAreTheConfigOfTheRow: a tenant is made with the limits of the config, whose rates
// the provider of jobs has, and a start of the row with others is the next version for each
// tenant. A class that leaves the config goes back to the rate of that provider.
func TestLimitsAreTheConfigOfTheRow(t *testing.T) {
	s := newSite(t, rates(map[string]any{"ingest": int64(30), "notify": int64(0)}))
	s.made("default", "acme")
	is := func(version int, want map[string]int) {
		t.Helper()
		for _, id := range []string{"default", "acme"} {
			l, err := s.dir.Limits(s.as(id))
			held := map[string]int{}
			for class, r := range l.JobRates {
				if held[class] = r.PerMinute; r.Burst != r.PerMinute {
					t.Errorf("the burst of %s is %d, and a bucket of jobs holds %d", class, r.Burst, r.PerMinute)
				}
			}
			if err != nil || l.Version != version || !maps.Equal(held, want) {
				t.Errorf("the limits of %s are %+v, %v; want version %d of %v", id, l, err, version, want)
			}
			for _, class := range []durable.QueueClass{durable.QueueIngest, durable.QueueNotify, durable.QueueReport} {
				rate, set := want[string(class)]
				if !set {
					rate = int(jobs.DefaultRate)
				}
				if got := s.jobs.Rate(id, class); got != jobs.Rate(rate) {
					t.Errorf("the rate of %s for %s is %d, want %d", class, id, got, rate)
				}
			}
		}
	}
	is(1, map[string]int{"ingest": 30, "notify": 0})
	if l, err := s.dir.Limits(s.as("acme")); err != nil || l.RunBudgets != nil {
		t.Errorf("the budgets of a run are %+v, %v; want none", l.RunBudgets, err)
	}
	again := func(config map[string]any, version, notify int) {
		t.Helper()
		if err := s.row.Dispose(t.Context()); err != nil {
			t.Fatal(err)
		}
		s.mount(config)
		s.until("the version and the rates of the config", func() bool {
			l, err := s.dir.Limits(s.as("acme"))
			d, derr := s.dir.Limits(s.as("default"))
			return err == nil && derr == nil && l.Version == version && d.Version == version &&
				s.jobs.Rate("acme", durable.QueueNotify) == jobs.Rate(notify) && s.jobs.Rate("default", durable.QueueNotify) == jobs.Rate(notify)
		})
	}
	again(rates(map[string]any{"ingest": int64(45)}), 2, int(jobs.DefaultRate))
	is(2, map[string]int{"ingest": 45})
	again(rates(map[string]any{"ingest": int64(45), "notify": int64(5)}), 3, 5)
	// A process that ended behind the commit of a version may have left a rate that only an older
	// one has. The next start takes it back.
	for _, id := range []string{"default", "acme"} {
		s.exec(id, `UPDATE tenant_limits SET doc = '{"jobRates":{"notify":9,"report":7}}' WHERE version = 1`)
		s.exec(id, `UPDATE tenant_limits SET doc = '{"jobRates":{}}' WHERE version = 2`)
		if err := s.limits.Limit(s.as(id), durable.QueueReport, 7); err != nil {
			t.Fatal(err)
		}
	}
	again(rates(map[string]any{"ingest": int64(45), "notify": int64(5)}), 3, 5) // no change is no version
	s.until("the rate that only an older version has is taken back", func() bool {
		return s.jobs.Rate("acme", durable.QueueReport) == jobs.DefaultRate && s.jobs.Rate("default", durable.QueueReport) == jobs.DefaultRate
	})
	is(3, map[string]int{"ingest": 45, "notify": 5})
	if got, want := s.actions("acme"), []string{"tenant.created", "tenant_limits.changed", "tenant_limits.changed", "tenant_limits.changed"}; !slices.Equal(got, want) {
		t.Errorf("the chain of acme holds %q, want %q", got, want)
	}
}

func admins(of ...string) map[string]any {
	var list []any
	for i := 0; i < len(of); i += 2 {
		list = append(list, map[string]any{"subject": of[i], "role": of[i+1]})
	}
	return map[string]any{"admins": list}
}

// TestTheFirstAdministrators: the config names them, each with an audit record, at the making of
// a tenant, or at the first later start whose config names them. Each is bound once, so a role that
// was taken back stays so.
func TestTheFirstAdministrators(t *testing.T) {
	s := newSite(t, nil)
	s.made("acme")
	if err := s.authz.Check(s.as("acme"), "i#ann", tenants.BindingsWrite); err == nil {
		t.Fatal("a site with no administrator has one")
	}
	start := func(config map[string]any) {
		t.Helper()
		if err := s.row.Dispose(t.Context()); err != nil {
			t.Fatal(err)
		}
		s.mount(config)
	}
	named := admins("i#ann", "tenant-admin", "i#ann", "approver", "i#root", "platform-admin")
	maps.Copy(named, rates(map[string]any{})) // no rate at all, as before, so no version
	key := tenants.Binding{Subject: "llm-gateway#h", Role: tenants.Harness}
	if err := s.dir.PutBinding(s.as("acme"), key); err != nil {
		t.Fatal(err)
	}
	start(named)
	s.until("the administrators of acme", func() bool {
		b, err := s.dir.Bindings(s.as("acme"))
		u, uerr := s.dir.PlatformUsers(t.Context())
		return err == nil && uerr == nil && len(b) == 3 && slices.Equal(u, []tenants.PlatformUser{{Subject: "i#root", Role: tenants.PlatformAdmin}})
	})
	s.made("globex")
	for id, bound := range map[string]int{"acme": 3, "globex": 2} {
		if err := s.authz.Check(s.as(id), "i#ann", tenants.ApprovalsDecide); err != nil {
			t.Errorf("the approver of %s: %v", id, err)
		}
		if got := s.actions(id); !slices.Equal(got, append([]string{"tenant.created", "tenant_limits.changed"}, slices.Repeat([]string{"tenant_binding.added"}, bound)...)) {
			t.Errorf("the chain of %s holds %q", id, got)
		}
	}
	if err := s.dir.DeleteBinding(s.as("acme"), tenants.Binding{Subject: "i#ann", Role: tenants.Approver}); err != nil {
		t.Fatal(err)
	}
	const taken = "names an administrator whose role was taken back"
	if early := s.log.lines(taken); len(early) != 0 {
		t.Errorf("before anything was taken back the log says %q", early)
	}
	start(named)
	s.made("initech")
	s.until("the start says what stays taken back", func() bool { return len(s.log.lines(taken)) > 0 })
	time.Sleep(200 * time.Millisecond) // a start that gives it back, or says more, would have by then
	if got := s.log.lines(taken); len(got) != 1 || !strings.Contains(got[0], "level=WARN") || !strings.Contains(got[0], "tenant=acme subject=i#ann role=approver") {
		t.Errorf("the log says %q, want one warning of the approver of acme", got)
	}
	if b, err := s.dir.Bindings(s.as("acme")); err != nil || !slices.Equal(b, []tenants.Binding{{Subject: "i#ann", Role: tenants.TenantAdmin}, key}) {
		t.Errorf("a start gave acme back what was taken: %v, %v", b, err)
	}
}

// TestAnAdministratorNamedWronglyIsCorrected: the first administrators may be named wrongly, by an
// issuer that is written otherwise or by another role. The next start applies what the corrected
// config names, though somebody is bound by then, and takes back what the wrong one gave, each with its
// record. Nobody else could: each route to a binding asks for a permission that nobody who can log in has.
func TestAnAdministratorNamedWronglyIsCorrected(t *testing.T) {
	const right = "https://id.example.org#ann"
	for name, wrong := range map[string]map[string]any{
		"another issuer": admins("https://id.example.org/#ann", "tenant-admin", "https://id.example.org/#ann", "platform-admin"),
		"another role":   admins(right, "viewer"),
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, wrong)
			s.made("acme")
			if err := s.authz.Check(s.as("acme"), right, tenants.BindingsWrite); !errors.Is(err, tenants.ErrDenied) {
				t.Fatalf("the subject that the config misses has the role: %v", err)
			}
			corrected := admins(right, "tenant-admin", right, "platform-admin")
			maps.Copy(corrected, rates(map[string]any{}))
			for range 2 { // the second start changes nothing
				if err := s.row.Dispose(t.Context()); err != nil {
					t.Fatal(err)
				}
				s.mount(corrected)
				s.until("the administrators of the corrected config", func() bool {
					return s.authz.Check(s.as("acme"), right, tenants.BindingsWrite) == nil && s.authz.Check(s.as("acme"), right, tenants.ManagePlatform) == nil
				})
			}
			if got := s.actions("acme"); !slices.Equal(got, []string{"tenant.created", "tenant_limits.changed", "tenant_binding.added", "tenant_binding.added", "tenant_binding.removed"}) {
				t.Errorf("the chain of acme holds %q", got)
			}
		})
	}
}

// TestWhoLeavesTheConfigLosesTheRole: at the next start, in each tenant and over the platform, with a record, also
// where somebody bound him by hand as well. Whom the config never named keeps what he has, and the last platform
// user stays, with a warning. Who is named again later is named anew.
func TestWhoLeavesTheConfigLosesTheRole(t *testing.T) {
	all := admins("i#ann", "tenant-admin", "i#ann", "operator", "i#bob", "tenant-admin", "i#vic", "viewer", "i#ann", "platform-admin", "i#bob", "platform-admin")
	s := newSite(t, all)
	s.made("acme", "globex")
	byHand := tenants.Binding{Subject: "i#eve", Role: tenants.Approver}
	if err := errors.Join(s.dir.PutBinding(s.as("acme"), byHand), s.dir.PutBinding(s.as("acme"), tenants.Binding{Subject: "i#ann", Role: tenants.TenantAdmin})); err != nil {
		t.Fatal(err)
	}
	has := func(what string, acme, globex []tenants.Binding, platform ...string) {
		t.Helper()
		s.until(what, func() bool {
			a, aerr := s.dir.Bindings(s.as("acme"))
			g, gerr := s.dir.Bindings(s.as("globex"))
			u, uerr := s.dir.PlatformUsers(t.Context())
			return aerr == nil && gerr == nil && uerr == nil && slices.Equal(a, acme) && slices.Equal(g, globex) &&
				slices.EqualFunc(u, platform, func(u tenants.PlatformUser, subject string) bool { return u.Subject == subject })
		})
	}
	bob, operator := tenants.Binding{Subject: "i#bob", Role: tenants.TenantAdmin}, tenants.Binding{Subject: "i#ann", Role: tenants.Operator}
	s.again(admins("i#bob", "tenant-admin", "i#bob", "platform-admin", "i#ann", "operator"))
	has("ann is an operator alone", []tenants.Binding{operator, bob, byHand}, []tenants.Binding{operator, bob}, "i#bob")
	if got := s.actions("globex"); len(got) != 8 || got[6] != "tenant_binding.removed" || got[7] != got[6] {
		t.Errorf("the chain of globex holds %q", got)
	}
	const stays = "names a platform user no more, who stays"
	if early := s.log.lines(stays); len(early) != 0 {
		t.Errorf("with another platform user the log says %q", early)
	}
	s.again(nil)
	has("nobody whom the config named", []tenants.Binding{byHand}, nil, "i#bob")
	if got := s.log.lines(stays); len(got) == 0 || !strings.Contains(got[0], "level=WARN") || !strings.Contains(got[0], "subject=i#bob") {
		t.Errorf("of the last platform user the log says %q", got)
	}
	s.again(admins("i#ann", "tenant-admin", "i#ann", "platform-admin"))
	ann := tenants.Binding{Subject: "i#ann", Role: tenants.TenantAdmin}
	has("ann, named anew, and bob gone", []tenants.Binding{ann, byHand}, []tenants.Binding{ann}, "i#ann")
}

// TestTheStepIsMadeOnceAndUndone: a step that the saga asks for again writes nothing, and one
// that it takes back leaves the tenant as if it was never made, also one that was never made.
func TestTheStepIsMadeOnceAndUndone(t *testing.T) {
	config := admins("i#ann", "tenant-admin")
	maps.Copy(config, rates(map[string]any{"ingest": int64(3)}))
	s := newSite(t, config)
	rows := func() []string {
		return slices.Concat(s.held("acme", `SELECT concat_ws(' ', 'binding', tenant_id, subject, role) FROM tenant_binding UNION ALL SELECT concat_ws(' ', 'limits', tenant_id, version) FROM tenant_limits
			UNION ALL SELECT concat_ws(' ', 'tenant', tenant_id, status) FROM tenant ORDER BY 1`), s.held(tenants.Platform, "SELECT concat_ws(' ', 'index', tenant_id, id, status) FROM tenant_index"))
	}
	want := []string{"binding acme i#ann tenant-admin", "limits acme 1", "tenant acme active", "index platform acme active"}
	created := []string{"tenant.created", "tenant_limits.changed", "tenant_binding.added"}
	removed := []string{"tenant_binding.removed", "tenant.removed"}
	// Drive asks for the undo and then for the step.
	for n := range 3 {
		if err := s.life.Drive(s.as("acme")); err != nil {
			t.Fatal(err)
		}
		if got := rows(); !slices.Equal(got, want) {
			t.Fatalf("after %d rounds the directory holds %q, want %q", n+1, got, want)
		}
		if got := s.jobs.Rate("acme", durable.QueueIngest); got != 3 {
			t.Errorf("the rate is %d", got)
		}
	}
	if got, want := s.actions("acme"), slices.Concat(created, removed, created, removed, created); !slices.Equal(got, want) {
		t.Errorf("the chain of acme holds %q, want %q", got, want)
	}
	if got, want := s.actions("platform"), []string{"tenant.listed", "tenant.unlisted", "tenant.listed", "tenant.unlisted", "tenant.listed"}; !slices.Equal(got, want) {
		t.Errorf("the chain of the platform holds %q, want %q", got, want)
	}
	s.made("acme") // the saga asks for the step alone
	if got := rows(); !slices.Equal(got, want) {
		t.Errorf("a repeated step leaves %q, want %q", got, want)
	}
	if n := len(s.actions("acme")); n != 13 {
		t.Errorf("a repeated step wrote to the chain, which holds %d events", n)
	}
}

// TestTheSameWriteAtOnceIsSaidOnce: of writes of one binding or platform user that overlap, as
// those of processes that start together, one changes something, and that one alone says so.
func TestTheSameWriteAtOnceIsSaidOnce(t *testing.T) {
	s := newSite(t, nil)
	s.made("acme")
	const rounds = 25
	for n := range rounds {
		b := tenants.Binding{Subject: fmt.Sprintf("i#%02d", n), Role: tenants.Viewer}
		var all sync.WaitGroup
		for range 3 {
			all.Go(func() {
				if err := errors.Join(s.dir.PutBinding(s.as("acme"), b), s.dir.PutPlatformUser(t.Context(), tenants.PlatformUser{Subject: b.Subject, Role: tenants.PlatformAdmin})); err != nil {
					t.Error(err)
				}
			})
		}
		all.Wait()
	}
	for tenant, action := range map[string]string{"acme": "tenant_binding.added", tenants.Platform: "platform_user.added"} {
		got := 0
		for _, a := range s.actions(tenant) {
			if a == action {
				got++
			}
		}
		if got != rounds {
			t.Errorf("%d writes are recorded as %d of %s", rounds, got, action)
		}
	}
}

// TestNoBindingOfATenantThatIsRemoved: a binding that is written while the tenant is undone finds
// the tenant gone, and leaves nothing that would give its subject a role once there is a tenant of
// that id again.
func TestNoBindingOfATenantThatIsRemoved(t *testing.T) {
	s := newSite(t, nil)
	b := tenants.Binding{Subject: "i#ann", Role: tenants.TenantAdmin}
	for name, write := range map[string]func(context.Context, tenants.Binding) error{"PutBinding": s.dir.PutBinding, "DeleteBinding": s.dir.DeleteBinding} {
		s.made("acme")
		said, answer := len(s.actions("acme")), make(chan error, 1)
		// What the undo does last: it takes the turn, and with it the record.
		if err := s.driver.InTx(s.as("acme"), func(tx sql.Tx) error {
			for _, table := range []string{"write_turn", "tenant_binding", "tenant_limits", "tenant"} {
				if _, err := s.driver.Pgx(tx).Exec(t.Context(), "DELETE FROM "+table); err != nil {
					return err
				}
			}
			go func() { answer <- write(s.as("acme"), b) }()
			time.Sleep(300 * time.Millisecond) // it waits for the turn by now
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := <-answer; !errors.Is(err, tenants.ErrNotFound) {
			t.Errorf("%s behind the undo of its tenant = %v, want ErrNotFound", name, err)
		}
		if got := s.held("acme", "SELECT subject FROM tenant_binding"); len(got) != 0 || len(s.actions("acme")) != said {
			t.Errorf("%s behind the undo of its tenant leaves the bindings %q and the chain %q", name, got, s.actions("acme"))
		}
	}
}

// The caps of a run are limits as the rates are: those of the config, by pillar and kind, with those of
// every other run under "".
func TestTheBudgetsOfRunsAreLimits(t *testing.T) {
	s := newSite(t, map[string]any{"limits": map[string]any{"runBudgets": map[string]any{"default": map[string]any{"steps": int64(9)}, "incident/ask": map[string]any{"toolCalls": int64(3), "deadline": "90s"}}}})
	s.made("acme")
	want := map[string]tenants.RunBudget{"": {Steps: 9}, "incident/ask": {ToolCalls: 3, Deadline: 90 * time.Second}}
	l, err := s.dir.Limits(s.as("acme"))
	if err != nil || l.Version != 1 || !maps.Equal(l.RunBudgets, want) {
		t.Fatalf("the limits are %+v, %v; want the version 1 with %+v", l, err, want)
	}
	if err := s.row.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.mount(map[string]any{"limits": map[string]any{"runBudgets": map[string]any{"default": map[string]any{"steps": int64(8)}}}})
	s.until("the next version, with the budgets of the config", func() bool {
		l, err := s.dir.Limits(s.as("acme"))
		return err == nil && l.Version == 2 && maps.Equal(l.RunBudgets, map[string]tenants.RunBudget{"": {Steps: 8}})
	})
}

// TestTheBudgetAndTheIngestAreLimitsToo: what a tenant may spend on models in a day and what it may
// send of signals are part of the version, reach each reader as Limits, and an edit of either is
// the next version. A name that the config leaves out is absent, so its reader takes its own.
func TestTheBudgetAndTheIngestAreLimitsToo(t *testing.T) {
	config := func(limits map[string]any) map[string]any { return map[string]any{"limits": limits} }
	first := config(map[string]any{"modelBudget": map[string]any{"usd": int64(5_000_000)}, "ingest": map[string]any{"perSecond": int64(9), "openUnmapped": int64(5)}})
	for name, tc := range map[string]struct {
		raw  map[string]any
		want string
	}{
		"good":                     {first, ""},
		"a budget of nothing":      {config(map[string]any{"modelBudget": map[string]any{"runs": int64(0)}}), ""},
		"no unit":                  {config(map[string]any{"modelBudget": map[string]any{"euro": int64(1)}}), "euro"},
		"a budget below zero":      {config(map[string]any{"modelBudget": map[string]any{"runs": int64(-1)}}), "-1"},
		"no limit of signals":      {config(map[string]any{"ingest": map[string]any{"persecond": int64(1)}}), "persecond"},
		"no payload a second":      {config(map[string]any{"ingest": map[string]any{"perSecond": int64(0)}}), "perSecond"},
		"less than one payload":    {config(map[string]any{"ingest": map[string]any{"bytesBurst": int64(1024)}}), "bytesBurst"},
		"no open incident":         {config(map[string]any{"ingest": map[string]any{"openUnmapped": int64(0)}}), "openUnmapped"},
		"more than a limiter has":  {config(map[string]any{"ingest": map[string]any{"burst": int64(math.MaxInt64)}}), "burst"},
		"a budget of more than so": {config(map[string]any{"modelBudget": map[string]any{"usd": int64(math.MaxInt64)}}), "usd"},
	} {
		if _, err := tenantdirectory.Plugin.Decode(tc.raw); (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	if t.Failed() {
		return
	}
	s := newSite(t, first)
	s.made("acme")
	is := func(version int, budget, ingest map[string]int64) bool {
		l, err := s.dir.Limits(s.as("acme"))
		return err == nil && l.Version == version && maps.Equal(l.ModelBudget, budget) && maps.Equal(l.Ingest, ingest) && len(l.JobRates) == 0
	}
	if !is(1, map[string]int64{"usd": 5_000_000}, map[string]int64{"perSecond": 9, "openUnmapped": 5}) {
		l, err := s.dir.Limits(s.as("acme"))
		t.Fatalf("the limits are %+v, %v", l, err)
	}
	for n, c := range []struct{ budget, ingest map[string]any }{
		{map[string]any{"usd": int64(6_000_000)}, map[string]any{"perSecond": int64(9), "openUnmapped": int64(5)}},
		{map[string]any{"usd": int64(6_000_000)}, map[string]any{"alertsPerMinute": int64(700)}},
		{map[string]any{"usd": int64(6_000_000)}, map[string]any{"alertsPerMinute": int64(700)}}, // no edit
	} {
		if err := s.row.Dispose(t.Context()); err != nil {
			t.Fatal(err)
		}
		s.mount(config(map[string]any{"modelBudget": c.budget, "ingest": c.ingest}))
		amounts := func(of map[string]any) map[string]int64 {
			out := map[string]int64{}
			for name, n := range of {
				out[name] = n.(int64)
			}
			return out
		}
		s.until(fmt.Sprintf("the edit %d", n+1), func() bool { return is(min(n+2, 3), amounts(c.budget), amounts(c.ingest)) })
	}
}
