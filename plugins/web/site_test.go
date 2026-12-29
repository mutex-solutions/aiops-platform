// SPDX-License-Identifier: Apache-2.0

package web_test

import (
	"context"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func (r *rota) WhoIsOnCall(context.Context) ([]oncallproviders.Duty, error) { return r.duties, r.fail }

func (r *rota) Watch(context.Context) (oncallproviders.Watch, error) { return r.watch, r.fail }

// trail is the audit chain of acme. sealed is the entry up to which it is sealed.
type trail struct {
	audit.Audit
	events []audit.Event
	sealed int64
	fail   error
}

func (l *trail) Export(ctx context.Context, after int64, limit int) (p audit.Page, _ error) {
	if !ofAcme(ctx) {
		return p, l.fail
	}
	p.Head = audit.Checkpoint{Seq: l.sealed, Hash: [32]byte{0xab}}
	if l.sealed == 0 {
		p.Head = audit.Checkpoint{}
	}
	if after > int64(len(l.events)) {
		return p, audit.ErrInvalid
	}
	p.Events = l.events[after:min(after+int64(limit), int64(len(l.events)))]
	return p, l.fail
}

type senders struct {
	signals.Registry
	tokens []signals.Token
	fail   error
}

func (r *senders) Tokens(ctx context.Context) ([]signals.Token, error) {
	if !ofAcme(ctx) {
		return nil, r.fail
	}
	return r.tokens, r.fail
}

type mounted struct {
	plugininventory.Inventory
	rows []plugininventory.Row
	fail error
}

func (m *mounted) List(context.Context) ([]plugininventory.Row, error) { return m.rows, m.fail }

// look has the definitions of the pages Findings, Fleet and Site.
type look struct {
	*site
	scans   *scans
	agents  *agents
	trail   *trail
	senders *senders
	mounted *mounted
	people  tenants.Tenants
}

// looked mounts the row with them beside those of around.
func looked(t *testing.T) *look {
	t.Helper()
	l := &look{site: around(t, true), scans: &scans{}, agents: &agents{}, trail: &trail{}, senders: &senders{}, mounted: &mounted{}}
	kerneltest.Mount(l.root, kernel.Define(kernel.Plugin{ID: "aiops-test/look", Inject: []kernel.Dep{kernel.Need(tenants.Key)},
		Provides: []kernel.AnyKey{compliance.Key, fleet.Key, audit.Key, signals.Key, plugininventory.Key},
		Apply: func(c *kernel.Context, _ any) error {
			l.people = tenants.Key.Of(c)
			return errors.Join(compliance.Key.Provide(c, compliance.Compliance(l.scans)), fleet.Key.Provide(c, fleet.Fleet(l.agents)), audit.Key.Provide(c, audit.Audit(l.trail)),
				signals.Key.Provide(c, signals.Registry(l.senders)), plugininventory.Key.Provide(c, plugininventory.Inventory(l.mounted)))
		}}))
	if err := l.root.Settle(t.Context()); err != nil { // the body of each When has run
		t.Fatal(err)
	}
	return l
}

// platformAdmin gives who the role over the platform, beside those of the tenant.
func (l *look) platformAdmin(who string) {
	l.Helper()
	if err := l.people.PutPlatformUser(l.Context(), tenants.PlatformUser{Subject: l.idp.server.URL + "#" + who, Role: tenants.PlatformAdmin}); err != nil {
		l.Fatal(err)
	}
}

// markers are the fields that fill wrote and that a reader of pages sees, compared with want.
func markers(t *testing.T, b *browser, pages []string, want ...string) {
	t.Helper()
	var shown []string
	for _, page := range pages {
		out := b.do("GET", page)
		if out.code != 200 {
			t.Fatalf("%s = %d %s", page, out.code, out.body)
		}
		for _, m := range regexp.MustCompile(`zz[A-Za-z]+(\.[A-Za-z]+)*`).FindAllString(out.body, -1) {
			shown = append(shown, strings.TrimPrefix(m, "zz"))
		}
	}
	slices.Sort(shown)
	shown = slices.Compact(shown)
	slices.Sort(want)
	if !slices.Equal(shown, want) {
		t.Errorf("the pages show\n%s\nwant\n%s", strings.Join(shown, "\n"), strings.Join(want, "\n"))
	}
}

func seededSite(l *look, text string) {
	alice := l.idp.server.URL + "#alice"
	l.rota.providers = []string{"pager"}
	l.rota.bindings = []oncallproviders.Binding{{Match: oncallproviders.Every, Provider: "pager", Policy: "first", MinPriority: "P2"}}
	l.rota.duties = []oncallproviders.Duty{
		{Binding: l.rota.bindings[0], Known: true, At: start, OnCall: oncallproviders.OnCall{Responders: []oncallproviders.Responder{{Subject: "u1", Name: "Sam Rivera" + text}, {Subject: "u2" + text}}}},
		{Binding: oncallproviders.Binding{Match: "service:prod/shop/cart", Provider: "pager", Policy: "cart" + text}, Known: true, At: start},
		{Binding: oncallproviders.Binding{Match: "service:prod/shop/pay", Provider: "pager", Policy: "pay", MinPriority: "P1"}},
		{Binding: oncallproviders.Binding{Match: "service:prod/office/*", Provider: "gone", Policy: "office", MinPriority: "P1"}, Known: true, At: start}}
	l.rota.watch = oncallproviders.Watch{Beat: start.Add(-time.Minute), Target: "https://monitor.example.com/secret-target"}
	l.senders.tokens = []signals.Token{{ID: "token-id", Name: "Alert router" + text, CreatedBy: alice, CreatedAt: start.Add(-72 * time.Hour)}}
	l.mounted.rows = []plugininventory.Row{{ID: "base", Plugin: "core:group", State: kernel.Active},
		{ID: "sql", Plugin: "aiops/sql-postgres", Version: "0.1.1", State: kernel.Active, Health: health.OK},
		{ID: "kv", Plugin: "aiops/kv", Version: "0.1.1", State: kernel.Active, Health: health.Degraded},
		{ID: "notifier", Plugin: "aiops/notifier" + text, Version: "0.1.1", State: kernel.Failed, Reason: "secret-reason", Effects: []string{"secret-effect"}}}
	seal := audit.Checkpoint{Seq: 2, Hash: [32]byte{0xab}}
	l.trail.sealed = 2
	l.trail.events = []audit.Event{{Seq: 1, At: start.Add(-2 * time.Hour), Plugin: "aiops/tenant-directory", Row: "tenant-directory", Record: audit.Record{Actor: alice, Action: "binding.added", Object: "bob" + text, Detail: map[string]string{"role": "secret-detail"}}},
		{Seq: 2, At: start.Add(-time.Hour), Row: "approval", Record: audit.Record{Action: "approval.decided" + text, Object: "t-1"}},
		{Seq: 3, At: start.Add(-time.Minute), Row: "audit-chain", Record: seal.Record()}}
}

func TestEachSectionOfTheSiteAsksForItsPermission(t *testing.T) {
	l := looked(t)
	seededSite(l, "")
	l.bind("alice", tenants.TenantAdmin, tenants.Viewer)
	l.bind("root", tenants.Viewer)
	l.platformAdmin("root")
	const oncall, people, sender, plugins, chain = "Sam Rivera", "Manage the site", "Alert router</td>", "aiops/sql-postgres", "binding.added"
	all := []string{oncall, people, sender, plugins, chain}
	for who, sees := range map[string][]string{
		"viewer": {oncall}, "operator": {oncall}, "approver": {oncall}, "tenant-admin": {people, sender, chain}, "root": {oncall, plugins}, "alice": {oncall, people, sender, chain},
	} {
		if who != "root" && who != "alice" {
			l.bind(who, tenants.Role(who))
		}
		out := signedIn(l.site, who).do("GET", "/ui/site")
		if out.code != 200 {
			t.Errorf("the site for %s = %d", who, out.code)
		}
		for _, x := range all {
			has(t, "the site for "+who, out.body, slices.Contains(sees, x), x)
		}
		has(t, "the site for "+who, out.body, false, "secret-", "token-id", "for the roles .")
	}
	has(t, "the site for a viewer", signedIn(l.site, "viewer").do("GET", "/ui/site").body, true, "This is for the role tenant-admin.", "This is for the role platform-admin.")
	if out := signedIn(l.site, "nobody").do("GET", "/ui/site"); out.code != 303 || !strings.HasPrefix(out.header.Get("Location"), "/ui/?code=403") {
		t.Errorf("the site for nobody = %d %q", out.code, out.header.Get("Location"))
	}
	if out := l.browser().do("GET", "/ui/site"); out.code != 303 || !strings.HasPrefix(out.header.Get("Location"), "/ui/?code=401") {
		t.Errorf("the site with no session = %d %q", out.code, out.header.Get("Location"))
	}
}

func TestTheLandingDoesNotSendPeopleToNowWithoutATenantRole(t *testing.T) {
	l := looked(t)
	l.platformAdmin("platform")
	l.platformAdmin("both")
	l.bind("both", tenants.TenantAdmin)
	l.bind("tenant", tenants.TenantAdmin)
	l.dir.BindGroup("acme", l.idp.server.URL+"#/readers", tenants.Viewer)
	l.idp.lies = func(claims map[string]any) {
		if claims["sub"] == "grouped" {
			claims["groups"] = []string{"/readers"}
		}
	}
	for _, c := range []struct {
		who, says string
		code      int
	}{
		{"platform", "The Plugins page is not available yet.", 403},
		{"nobody", "Ask whoever runs this site for a role.", 403},
		{"tenant", "", 303},
		{"both", "", 303},
		{"grouped", "", 303},
	} {
		b := l.browser()
		if out := b.signs(c.who, ""); out.code != 303 || out.header.Get("Location") != "/ui/" {
			t.Fatalf("sign-in of %s = %d %q", c.who, out.code, out.header.Get("Location"))
		}
		out := b.do("GET", "/ui/")
		if out.code != c.code || c.code == 303 && out.header.Get("Location") != "/ui/now" || c.code == 403 && out.header.Get("Location") != "" {
			t.Errorf("landing for %s = %d %q", c.who, out.code, out.header.Get("Location"))
		}
		if c.says != "" {
			has(t, c.who, out.body, true, c.says, l.idp.server.URL+"#"+c.who)
		}
	}
}

func TestARefusedPageNamesItsRolesAndGivesALinkToSend(t *testing.T) {
	l := looked(t)
	l.bind("tenant", tenants.TenantAdmin)
	l.bind("operator", tenants.Operator)
	l.platformAdmin("platform")
	const page = "/ui/incidents/i-1"
	for _, who := range []string{"tenant", "platform", "nobody"} {
		b := signedIn(l.site, who)
		first := b.do("GET", page+"?after=123")
		if first.code != 303 {
			t.Fatalf("the incident for %s = %d", who, first.code)
		}
		out := b.do("GET", first.header.Get("Location"))
		if out.code != 403 {
			t.Errorf("the refusal for %s = %d", who, out.code)
		}
		has(t, who, out.body, true, "This is for the roles viewer, operator, approver.", `href="`+siteURL+page+`"`, l.idp.server.URL+"#"+who)
		has(t, who, out.body, false, "after=123")
	}
	seeded(l.site, "")
	if out := signedIn(l.site, "operator").do("GET", page); out.code != 200 {
		t.Errorf("the link for an operator = %d", out.code)
	}
	b := signedIn(l.site, "tenant")
	if out := b.posts(page+"/resolve", "", ours...); out.code != 303 || out.header.Get("Location") != "/ui/?code=403" {
		t.Errorf("the refused form = %d %q", out.code, out.header.Get("Location"))
	}
	for _, at := range []string{"/ui/?code=403", "/ui/?code=403&to=/ui/sign-out", "/ui/?code=403&to=https://example.org/ui/now"} {
		out := b.do("GET", at)
		if out.code != 403 {
			t.Errorf("%s = %d", at, out.code)
		}
		has(t, at, out.body, false, "Send this link")
	}
}

func TestTheSiteOfAnotherTenant(t *testing.T) {
	l := looked(t)
	seededSite(l, "")
	l.rota.duties = nil // the stand-in of on call knows no tenant
	l.bind("alice", tenants.TenantAdmin)
	l.dir.Bind("globex", l.idp.server.URL+"#bob", tenants.TenantAdmin)
	out := l.of("globex", "bob").do("GET", "/ui/site")
	has(t, "the site of globex", out.body, true, "in globex", "<td>bob</td>", "No sender has a token.", "Nothing is sealed yet")
	has(t, "the site of globex", out.body, false, "alice", "Alert router</td>", "binding.added")
	// A role in one tenant is none in another.
	if out := l.of("globex", "alice").do("GET", "/ui/site"); out.code != 303 {
		t.Errorf("a person of acme at globex = %d", out.code)
	}
}

func TestTheSiteSaysWhetherAnybodyIsPaged(t *testing.T) {
	l := looked(t)
	seededSite(l, "")
	l.bind("alice", tenants.Viewer)
	b := signedIn(l.site, "alice")
	page := func() string { return b.do("GET", "/ui/site").body }
	has(t, "a site that pages", page(), true, "Every incident", "Sam Rivera, u2", ">Nobody</span>", "Not known now", "Nobody: the provider is not there", "The last beat of the alert router came", ">P2</td>")
	has(t, "a site that pages", page(), false, "Nobody is paged", "pages nobody", "is heard")

	l.rota.duties = l.rota.duties[1:]
	has(t, "no binding for the rest", page(), true, "An incident that is for none of these pages nobody.")
	l.rota.watch = oncallproviders.Watch{Beat: start.Add(-time.Hour), Missed: true}
	has(t, "a beat that is missed", page(), true, "The alert router is not heard.")
	l.rota.watch, l.rota.duties, l.rota.bindings = oncallproviders.Watch{}, nil, nil
	has(t, "nothing bound", page(), true, oncallproviders.SaysNoPolicy, "No beat of the alert router has come yet")
	l.rota.providers = nil
	has(t, "no provider", page(), true, oncallproviders.SaysNoProvider)
}

func TestTheEndOfTheAuditLog(t *testing.T) {
	l := looked(t)
	l.bind("alice", tenants.TenantAdmin)
	b := signedIn(l.site, "alice")
	page := func() string { return b.do("GET", "/ui/site").body }
	has(t, "an empty chain", page(), true, "Nothing is sealed yet")

	seededSite(l, "")
	out := page()
	has(t, "a chain", out, true, "Sealed up to entry 2, ", "ab"+strings.Repeat("0", 62), "aiopsctl audit export", "by alice", "by the platform")
	if strings.Index(out, "Entry 3,") > strings.Index(out, "Entry 1,") {
		t.Error("the newest entry is not the first")
	}
	add := func(n int) {
		l.trail.events = make([]audit.Event, n)
		for i := range l.trail.events {
			l.trail.events[i] = audit.Event{Seq: int64(i + 1), At: start, Record: audit.Record{Action: "a"}}
		}
	}
	add(130)
	l.trail.sealed = 120
	out = page()
	has(t, "a long chain", out, true, "Entry 130,", "Entry 111,")
	has(t, "a long chain", out, false, "Entry 110,", "There may be later entries")
	add(3000)
	has(t, "more than a page behind the seal", page(), true, "There may be later entries than these.")
}

func TestTheSiteShowsTheseFieldsAlone(t *testing.T) {
	l := looked(t)
	l.bind("alice", tenants.TenantAdmin, tenants.Viewer)
	l.platformAdmin("alice")
	l.rota.duties, l.senders.tokens, l.mounted.rows, l.trail.events = make([]oncallproviders.Duty, 1), make([]signals.Token, 1), make([]plugininventory.Row, 1), make([]audit.Event, 1)
	fill(reflect.ValueOf(&l.rota.duties[0]).Elem(), "Duty")
	fill(reflect.ValueOf(&l.rota.watch).Elem(), "Watch")
	fill(reflect.ValueOf(&l.senders.tokens[0]).Elem(), "Token")
	fill(reflect.ValueOf(&l.mounted.rows[0]).Elem(), "Row")
	fill(reflect.ValueOf(&l.trail.events[0]).Elem(), "Event")
	l.rota.bindings = []oncallproviders.Binding{l.rota.duties[0].Binding}
	l.rota.providers = []string{l.rota.duties[0].Binding.Provider}
	markers(t, signedIn(l.site, "alice"), []string{"/ui/site"},
		"Duty.Binding.Match", "Duty.Binding.MinPriority", "Duty.Binding.Policy", "Duty.Binding.Provider", "Duty.OnCall.Responders.Name",
		"Event.Action", "Event.Actor", "Event.Object", "Event.Row", "Row.ID", "Row.Plugin", "Row.Version", "Row.WaitsFor", "Token.Name")
}

func TestTheSiteWithStoppedServices(t *testing.T) {
	l := looked(t)
	seededSite(l, "")
	l.bind("alice", tenants.TenantAdmin, tenants.Viewer)
	l.platformAdmin("alice")
	down := errors.New("synthetic: the store is down")
	l.rota.fail, l.trail.fail, l.senders.fail, l.mounted.fail = down, down, down, down
	out := signedIn(l.site, "alice").do("GET", "/ui/site")
	has(t, "a stopped site", out.body, true, "The service that keeps who is on call does not answer.", "The service that keeps the audit log does not answer.",
		"The service that keeps the senders does not answer.", "The service that keeps the plugins does not answer.", "Manage the site")
	has(t, "a stopped site", out.body, false, "synthetic")

	s := around(t, true) // where nothing gives the data at all
	s.bind("alice", tenants.TenantAdmin)
	b := signedIn(s, "alice")
	out = b.do("GET", "/ui/site")
	has(t, "a site with no such service", out.body, true, "The service that keeps the audit log does not answer.", "The service that keeps the senders does not answer.", `href="/ui/site"`)
	has(t, "a site with no such service", out.body, false, `href="/ui/fleet"`, `href="/ui/findings"`)
}

func TestTheLookOfThePages(t *testing.T) {
	l := looked(t)
	seededSite(l, "")
	seededFindings(l, "")
	seededFleet(l, "")
	l.bind("alice", tenants.TenantAdmin, tenants.Viewer)
	l.platformAdmin("alice")
	b := signedIn(l.site, "alice")
	l.golden(map[string]got{"findings": b.do("GET", "/ui/findings"), "finding": b.do("GET", "/ui/findings/f-1"), "control": b.do("GET", "/ui/findings/controls/workload-01"),
		"fleet": b.do("GET", "/ui/fleet"), "agent": b.do("GET", "/ui/fleet/acme.a-1"), "site": b.do("GET", "/ui/site")})
}

func TestWhatScannersAgentsAndSendersWriteIsText(t *testing.T) {
	l := looked(t)
	seededSite(l, hostile)
	seededFindings(l, hostile)
	seededFleet(l, hostile)
	l.bind("alice", tenants.TenantAdmin, tenants.Viewer)
	l.platformAdmin("alice")
	b := signedIn(l.site, "alice")
	for _, page := range []string{"/ui/findings", "/ui/findings/f-1", "/ui/findings/controls/workload-01", "/ui/fleet", "/ui/fleet/acme.a-1", "/ui/site"} {
		out := b.do("GET", page)
		has(t, page, out.body, true, "&lt;script&gt;")
		has(t, page, out.body, false, "<script>alert", "ZgotmplZ", turned, " style=")
		if n := strings.Count(out.body, "<script"); out.code != 200 || n != 1 {
			t.Errorf("%s = %d with %d scripts; want the one of the site", page, out.code, n)
		}
	}
}
