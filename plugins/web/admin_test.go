// SPDX-License-Identifier: Apache-2.0

package web_test

import (
	"context"
	"errors"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	web "github.com/mutex-solutions/aiops-platform/plugins/web"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	adminRoot    = "/ui/admin/"
	adminPlugins = adminRoot + "plugins"
	adminTrust   = adminRoot + "trust"
	packPage     = adminPlugins + "/acme/runbooks"
	remotePage   = adminPlugins + "/acme/queue-reader"
	gitPage      = adminPlugins + "/acme/till-watch"
	bundlePage   = adminPlugins + "/aiops-chatops-slack"
)

// The embedded methods must never be called by a read page.
type adminSource struct {
	pluginmanager.Manager
	answer  pluginmanager.Site
	fail    error
	callers []string
}

func (d *adminSource) Site(ctx context.Context) (pluginmanager.Site, error) {
	by, _ := identities.FromContext(ctx)
	d.callers = append(d.callers, by.Subject())
	return d.answer, d.fail
}

func (d *adminSource) Acts(context.Context, string) (pluginmanager.Page, error) {
	return pluginmanager.Page{}, nil
}

func (d *adminSource) Settings(context.Context, string) (operations.RowSettings, error) {
	return operations.RowSettings{}, operations.ErrUsage
}

func (d *adminSource) Wants(context.Context, string) ([]operations.Want, error) { return nil, nil }

func (d *adminSource) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/admin-site", Provides: []kernel.AnyKey{pluginmanager.Key},
		Apply: func(c *kernel.Context, _ any) error { return pluginmanager.Key.Provide(c, pluginmanager.Manager(d)) }})
}

type releaseInventory struct {
	plugininventory.Inventory
	rows    []plugininventory.Row
	callers []string
}

func (d *releaseInventory) List(ctx context.Context) ([]plugininventory.Row, error) {
	by, _ := identities.FromContext(ctx)
	d.callers = append(d.callers, by.Subject())
	return d.rows, nil
}

func (d *releaseInventory) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/admin-inventory", Provides: []kernel.AnyKey{plugininventory.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return plugininventory.Key.Provide(c, plugininventory.Inventory(d))
		}})
}

func withAdmin(t *testing.T, d *adminSource, more ...kernel.Plugin) *site {
	t.Helper()
	return adminSite(t, siteOptions{config: map[string]any{"administration": true, "freshSignIn": false}}, d, more...)
}

func adminSite(t *testing.T, opts siteOptions, d *adminSource, more ...kernel.Plugin) *site {
	t.Helper()
	if d != nil {
		more = append(more, d.plugin())
	}
	s := aroundWith(t, true, opts, more...)
	s.platformAdmin("root")
	return s
}

func TestNoAdministrationRoutesOrMenuByDefault(t *testing.T) {
	d := &adminSource{}
	s := adminSite(t, siteOptions{}, d)
	s.bind("root", tenants.Viewer) // the platform administrator can see the main menu
	b := signedIn(s, "root")
	// Include the pages from ADR-073 decision 5 and one unlisted address.
	for _, page := range []string{strings.TrimSuffix(adminRoot, "/"), adminRoot, adminPlugins, adminTrust,
		packPage, bundlePage, adminRoot + "secrets/acme/echo", addPage, adminRoot + "catalogue",
		adminRoot + "catalogue/project/acme/echo", activityPage, activityPage + "/one", removeAct + "/acme/runbooks", removeAct + "/aiops-chatops-slack",
		adminRoot + "people", adminRoot + "people/platform", adminRoot + "again/none", adminRoot + "anywhere/else"} {
		if out := b.do("GET", page); out.code != http.StatusNotFound {
			t.Errorf("%s = %d, Location %q; want 404", page, out.code, out.header.Get("Location"))
		}
	}
	for _, path := range []string{addPage, installAct, switchAct, removeAct, undoAct, adminRoot + "secrets/acme/echo", adminRoot + "settings/acme/echo"} {
		if out := b.posts(path, "", ours...); out.code != http.StatusNotFound {
			t.Errorf("POST %s = %d; want 404", path, out.code)
		}
	}
	for _, route := range s.http.Inventory() {
		if strings.Contains(route, strings.TrimSuffix(adminRoot, "/")) {
			t.Errorf("registered an administration route while off: %s", route)
		}
	}
	out := b.do("GET", "/ui/now")
	if out.code != http.StatusOK {
		t.Fatalf("Now = %d; want 200", out.code)
	}
	has(t, "Now with administration off", out.body, false, adminRoot, ">Admin</a>")
	if len(d.callers) != 0 {
		t.Error("the plugin manager was called while administration was off")
	}
}

func TestTheInstallerCanTurnOnAdministration(t *testing.T) {
	s := adminSite(t, siteOptions{config: map[string]any{"administration": false}, env: map[string]string{"AIOPS_REF_ADMINISTRATION": "on"}}, &adminSource{})
	b := signedIn(s, "root")
	if out := b.do("GET", adminRoot); out.code != http.StatusSeeOther || out.header.Get("Location") != adminPlugins {
		t.Fatalf("administration root = %d, Location %q", out.code, out.header.Get("Location"))
	}
	for _, page := range []string{adminPlugins, adminTrust} {
		if out := b.do("GET", page); out.code != http.StatusOK {
			t.Errorf("%s = %d; want 200", page, out.code)
		}
	}
}

func TestFreshSignInDefaultsToOn(t *testing.T) {
	cfg := map[string]any{"publicURL": siteURL, "issuer": "https://issuer.example.com", "clientID": "example", "clientSecret": "synthetic"}
	for _, want := range []bool{true, false} {
		if !want {
			cfg["freshSignIn"] = false
		}
		decoded, err := web.Plugin.Decode(cfg)
		if err != nil || decoded.(*web.Config).FreshSignIn != want {
			t.Errorf("freshSignIn did not decode to %t", want)
		}
	}
}

func TestAdministrationIsForPlatformAdministrators(t *testing.T) {
	d := &adminSource{}
	s := withAdmin(t, d)
	pages := []string{adminRoot, adminPlugins, adminTrust, packPage, bundlePage, addPage, activityPage, activityPage + "/" + strings.Repeat("a", 64), removeAct + "/acme/runbooks"}
	for _, role := range []tenants.Role{tenants.Viewer, tenants.Operator, tenants.Approver, tenants.TenantAdmin, ""} {
		who := string(role)
		if who == "" {
			who = "nobody"
		} else {
			s.bind(who, role)
		}
		b := signedIn(s, who)
		for _, page := range pages {
			target := page + "?example=omitted"
			out := b.do("GET", target)
			want := "/ui/?" + url.Values{"code": {"403"}, "to": {target}}.Encode()
			if out.code != http.StatusSeeOther || out.header.Get("Location") != want {
				t.Errorf("%s for %s = %d, Location %q; want 303 to %s", page, who, out.code, out.header.Get("Location"), want)
				continue
			}
			out = b.do("GET", want)
			if out.code != http.StatusForbidden {
				t.Errorf("landing for %s on %s = %d; want 403", who, page, out.code)
			}
			has(t, who+" landing on "+page, out.body, true, "This is for the role platform-admin.", `href="`+siteURL+page+`"`, "Send this link")
			has(t, who+" landing on "+page, out.body, false, "example=omitted")
		}
		if role == tenants.TenantAdmin {
			has(t, who+" on Now", b.do("GET", "/ui/now").body, true, `href="/ui/admin/secrets"`, ">Admin</a>")
		} else if role != "" {
			has(t, who+" on Now", b.do("GET", "/ui/now").body, false, adminRoot, ">Admin</a>")
		}
	}
	for _, page := range pages {
		if out := s.browser().do("GET", page); out.code != http.StatusSeeOther || !strings.HasPrefix(out.header.Get("Location"), "/ui/?code=401&") {
			t.Errorf("%s without a session = %d, Location %q", page, out.code, out.header.Get("Location"))
		}
	}
	if len(d.callers) != 0 {
		t.Error("a refused request read Site")
	}
}

func TestTheLinksOfAPlatformAdministrator(t *testing.T) {
	d := &adminSource{answer: pluginAdministration()}
	inv := &releaseInventory{}
	s := withAdmin(t, d, inv.plugin())
	b := s.browser()
	if out := b.signs("root", ""); out.code != http.StatusSeeOther || out.header.Get("Location") != "/ui/" {
		t.Fatalf("sign-in callback = %d, Location %q", out.code, out.header.Get("Location"))
	}
	for _, page := range []string{"/ui/", adminRoot} {
		if out := b.do("GET", page); out.code != http.StatusSeeOther || out.header.Get("Location") != adminPlugins {
			t.Fatalf("%s = %d, Location %q; want 303 to Plugins", page, out.code, out.header.Get("Location"))
		}
	}
	plugs := b.do("GET", adminPlugins)
	if plugs.code != http.StatusOK || len(d.callers) != 1 {
		t.Fatalf("Plugins = %d with %d Site calls; want 200 and one call", plugs.code, len(d.callers))
	}
	has(t, "Plugins", plugs.body, true, "<h1>Plugins</h1>", "What this site has added", `href="`+packPage+`"`, `href="`+bundlePage+`"`)
	trust := b.do("GET", adminTrust)
	if trust.code != http.StatusOK {
		t.Fatalf("Trust = %d; want 200", trust.code)
	}
	links := regexp.MustCompile(`href="(/ui/[^"]*)"`)
	menu := regexp.MustCompile(`(?s)<nav\b[^>]*\bid="menu"[^>]*>.*?</nav>`)
	parts := regexp.MustCompile(`(?s)<nav\b[^>]*\bclass="parts"[^>]*>.*?</nav>`)
	for _, page := range []struct{ title, part, body string }{
		{"Plugins", adminPlugins, plugs.body}, {"Trust", adminTrust, trust.body},
		{"Pack", adminPlugins, b.do("GET", packPage).body}, {"Bundle", adminPlugins, b.do("GET", bundlePage).body},
	} {
		has(t, page.title, page.body, true, `class="brand" href="/ui/"`, ">Admin</a>")
		items := links.FindAllStringSubmatch(menu.FindString(page.body), -1)
		if len(items) != 1 || items[0][1] != adminPlugins {
			t.Errorf("%s: menu links = %q; want Admin alone", page.title, items)
		}
		part := parts.FindString(page.body)
		has(t, page.title+" section links", part, true, `href="`+adminPlugins+`"`, `href="`+adminTrust+`"`, `href="`+activityPage+`"`, `href="`+page.part+`" aria-current="page"`)
		main := strings.SplitN(page.body, `<main`, 2)
		if len(main) != 2 || strings.Count(main[1], "<h1>") != 1 {
			t.Errorf("%s: want one main heading", page.title)
		} else {
			has(t, page.title, main[1], false, "Add a catalogue", "Stop trusting it", "Find a plugin")
			if page.part == adminTrust {
				has(t, page.title, main[1], false, "<form", "<button", "Last changes", "Add by address")
			}
			for _, section := range regexp.MustCompile(`<section\b[^>]*>`).FindAllString(main[1], -1) {
				has(t, page.title, section, true, `aria-labelledby="`)
			}
		}
		for _, href := range links.FindAllStringSubmatch(page.body, -1) {
			target := html.UnescapeString(href[1])
			out := b.do("GET", target)
			if out.code == http.StatusSeeOther && strings.HasPrefix(out.header.Get("Location"), "/ui/") {
				out = b.do("GET", out.header.Get("Location"))
			}
			if out.code != http.StatusOK {
				t.Errorf("%s links to %s, which ends at %d", page.title, target, out.code)
			}
		}
	}

	s.bind("root", tenants.Viewer)
	if out := b.do("GET", "/ui/"); out.code != http.StatusSeeOther || out.header.Get("Location") != "/ui/now" {
		t.Fatalf("landing with both kinds of role = %d, Location %q", out.code, out.header.Get("Location"))
	}
	mixed := menu.FindString(b.do("GET", "/ui/now").body)
	items := links.FindAllStringSubmatch(mixed, -1)
	if len(items) < 2 || items[0][1] != "/ui/now" || items[len(items)-1][1] != adminPlugins {
		t.Errorf("the mixed menu links = %q; want Now first and Admin last", items)
	}
	has(t, "the mixed menu", mixed, true, `class="apart"><a href="`+adminPlugins+`"`)
}

func fullTrust() operations.SiteTrust {
	return operations.SiteTrust{
		File: "/etc/aiops/trust.yaml", Release: true, ReleaseKey: strings.Repeat("ab12", 16),
		Signers: []operations.SiteSigner{
			{KeyID: strings.Repeat("cd34", 16), IDs: []string{"acme/*", "acme/audit", "office/sender"}, Runtimes: []string{"remote", "inproc"}},
			{KeyID: strings.Repeat("ef56", 16), IDs: []string{"north/pack"}},
		},
		Indexes: []operations.SiteIndex{
			{Name: "project", URL: "https://index.example.org/index.json", KeyID: operations.Release, IDs: []string{"acme/*"}, Serial: 214,
				Expires: time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC), Read: start.Add(-time.Hour)},
			{Name: "north", URL: "https://north.example.org/index.json", KeyID: strings.Repeat("ef56", 16), IDs: []string{"north/*"}},
		},
		AllowUnsigned: []string{"local/workbench"}, Additions: "two-people", Confirmers: []string{"https://identity.example.org#sam"},
	}
}

func TestTrustPages(t *testing.T) {
	d := &adminSource{}
	s := withAdmin(t, d)
	b := signedIn(s, "root")
	d.answer.Trust = fullTrust()
	full := b.do("GET", adminTrust)
	d.answer.Trust = operations.SiteTrust{Additions: "two-people"}
	empty := b.do("GET", adminTrust)
	s.golden(map[string]got{"trust": full, "trust-empty": empty})
}

func TestTrustOnlyReadsSiteAndDoesNotDial(t *testing.T) {
	d := &adminSource{}
	d.answer.Trust = fullTrust()
	s := withAdmin(t, d)
	b := signedIn(s, "root")
	before := s.dial.Calls()
	out := b.do("GET", adminTrust)
	if out.code != http.StatusOK {
		t.Fatalf("Trust = %d; want 200", out.code)
	}
	if want := []string{s.idp.server.URL + "#root"}; !slices.Equal(d.callers, want) {
		t.Errorf("Site callers = %q; want %q", d.callers, want)
	}
	if after := s.dial.Calls(); !slices.Equal(before, after) {
		t.Errorf("the dials changed from %v to %v on Trust", before, after)
	}
}

func TestTrustShowsAddressesAndSubjectsAsText(t *testing.T) {
	d := &adminSource{}
	d.answer.Trust = operations.SiteTrust{Additions: "two-people",
		Indexes: []operations.SiteIndex{{Name: "project", URL: "https://index.example.org/" + hostile, IDs: []string{"listed/" + hostile}}},
		Signers: []operations.SiteSigner{{IDs: []string{"signed/" + hostile}}}, Confirmers: []string{"https://identity.example.org#" + hostile}}
	s := withAdmin(t, d)
	out := signedIn(s, "root").do("GET", adminTrust)
	if n := strings.Count(out.body, "<script"); out.code != http.StatusOK || n != 1 {
		t.Fatalf("Trust = %d with %d scripts; want 200 and the site's own script", out.code, n)
	}
	has(t, "hostile Trust", out.body, true, "index.example.org/&lt;script&gt;", "listed/&lt;script&gt;", "signed/&lt;script&gt;", "https://identity.example.org#&lt;script&gt;")
	has(t, "hostile Trust", out.body, false, "<script>alert", "https://index.example.org/", "ZgotmplZ", turned, `href="javascript:`)
	if regexp.MustCompile(`href="[^"]*index\.example\.org`).MatchString(out.body) {
		t.Error("Trust made the catalogue address a link")
	}
}

func TestTrustSaysHowPublishersCanBeAdded(t *testing.T) {
	d := &adminSource{}
	s := withAdmin(t, d)
	b := signedIn(s, "root")
	for _, tc := range []struct {
		mode, file                  string
		confirmers, shown, notShown []string
	}{
		{mode: "two-people", confirmers: []string{"https://identity.example.org#sam"},
			shown: []string{"One person asks for it, and another agrees.", "https://identity.example.org#sam", "aiopsctl trust add"}, notShown: []string{"Nobody can agree."}},
		{mode: "two-people", shown: []string{"One person asks for it, and another agrees.", "Nobody can agree.", "confirmers: [&lt;issuer&gt;#&lt;subject&gt;]", "trust.yaml"}},
		{mode: "one-person", file: "/etc/aiops/trust.yaml", shown: []string{"One person can add a publisher.", "/etc/aiops/trust.yaml", "kernel.trust"}, notShown: []string{"Nobody can agree.", "aiopsctl trust add"}},
		{mode: "off", shown: []string{"the site has switched that off."}, notShown: []string{"Nobody can agree.", "One person can add a publisher."}},
	} {
		d.answer.Trust = operations.SiteTrust{Additions: tc.mode, File: tc.file, Confirmers: tc.confirmers}
		out := b.do("GET", adminTrust)
		if out.code != http.StatusOK {
			t.Fatalf("Trust for %s = %d; want 200", tc.mode, out.code)
		}
		has(t, tc.mode, out.body, true, tc.shown...)
		has(t, tc.mode, out.body, false, tc.notShown...)
	}
}

func TestTrustDistinguishesReleaseAndCatalogueStates(t *testing.T) {
	d := &adminSource{}
	s := withAdmin(t, d)
	b := signedIn(s, "root")
	out := b.do("GET", adminTrust)
	if out.code != http.StatusOK {
		t.Fatalf("empty Trust = %d; want 200", out.code)
	}
	has(t, "empty Trust", out.body, true, "The release key is not trusted here.", "No publisher is trusted here.", "No catalogue is set here.")
	has(t, "empty Trust", out.body, false, "These plugins run here without a signature:")

	d.answer.Trust = fullTrust()
	d.answer.Trust.Indexes = append(d.answer.Trust.Indexes, operations.SiteIndex{Name: "over", Serial: 9, Expires: start})
	out = b.do("GET", adminTrust)
	if out.code != http.StatusOK {
		t.Fatalf("full Trust = %d; want 200", out.code)
	}
	has(t, "full Trust", out.body, true, "These plugins run here without a signature:", "local/workbench",
		`issue 214, good until <time datetime="2027-01-12T00:00:00Z">12 Jan</time>`, "acme, office", "code in a process of its own", "Go code inside the server", "without code")
	has(t, "full Trust", out.body, false, "The release key is not trusted here.")
	for _, state := range []string{"Out of date since", "Never read"} {
		if !regexp.MustCompile(`<span class="mark\b[^"]*\bwarn\b[^"]*">(<span>)?` + state + `\b`).MatchString(out.body) {
			t.Errorf("%q is not a warning mark", state)
		}
	}
	key := strings.Repeat("ab12", 16)
	if n := strings.Count(plainHTML(out.body), key); n != 2 {
		t.Errorf("the release fingerprint appears %d times; want the release and its catalogue", n)
	}
	d.answer.Trust.ReleaseKey = ""
	out = b.do("GET", adminTrust)
	keys := regexp.MustCompile(`<code class="key">.*?</code>`).FindAllString(out.body, -1)
	if out.code != http.StatusOK || !slices.ContainsFunc(keys, func(key string) bool { return plainHTML(key) == operations.Release }) {
		t.Errorf("Trust = %d; want 200 and the catalogue's release label for a build without a release fingerprint", out.code)
	}
}

// plainHTML joins the adjacent spans of a fingerprint without adding spaces to the original text.
func plainHTML(body string) string {
	return html.UnescapeString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(body, ""))
}

type logLines chan string

func (l logLines) Write(p []byte) (int, error) {
	select {
	case l <- string(p):
	default:
	}
	return len(p), nil
}

func TestTrustWithAStoppedPluginManager(t *testing.T) {
	const diagnostic = "synthetic manager diagnostic"
	for _, tc := range []struct {
		name   string
		source *adminSource
	}{{"missing", nil}, {"error", &adminSource{fail: errors.New(diagnostic)}}} {
		t.Run(tc.name, func(t *testing.T) {
			logs := make(logLines, 256)
			s := adminSite(t, siteOptions{config: map[string]any{"administration": true}, log: slog.NewTextHandler(logs, nil)}, tc.source)
			out := signedIn(s, "root").do("GET", adminTrust)
			if out.code != http.StatusServiceUnavailable {
				t.Errorf("Trust = %d; want 503", out.code)
			}
			has(t, "unavailable Trust", out.body, true, "The service that keeps the plugins does not answer.")
			has(t, "unavailable Trust", out.body, false, diagnostic, "No publisher is trusted here.", "No catalogue is set here.")
			var logged bool
			for range len(logs) {
				if text := <-logs; strings.Contains(text, diagnostic) && strings.Contains(text, "level=WARN") {
					logged = true
				}
			}
			if logged != (tc.source != nil) {
				t.Errorf("logged a warning with the read error = %t", logged)
			}
		})
	}
}

func TestTrustShowsOnlyItsAllowlistedFields(t *testing.T) {
	d := &adminSource{}
	fill(reflect.ValueOf(&d.answer).Elem(), "Site")
	d.answer.Trust.Additions = "two-people"
	d.answer.Trust.Indexes[0].Serial = 214
	d.answer.Trust.Indexes[0].Read = time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	s := withAdmin(t, d)
	out := signedIn(s, "root").do("GET", adminTrust)
	if out.code != http.StatusOK {
		t.Fatalf("Trust = %d; want 200", out.code)
	}
	shown := regexp.MustCompile(`zz[A-Za-z]+(\.[A-Za-z]+)*`).FindAllString(plainHTML(out.body), -1)
	slices.Sort(shown)
	shown = slices.Compact(shown)
	want := []string{"zzSite.Trust.AllowUnsigned", "zzSite.Trust.Confirmers", "zzSite.Trust.File", "zzSite.Trust.Indexes.IDs",
		"zzSite.Trust.Indexes.KeyID", "zzSite.Trust.Indexes.Name", "zzSite.Trust.Indexes.URL", "zzSite.Trust.ReleaseKey", "zzSite.Trust.Signers.IDs", "zzSite.Trust.Signers.KeyID"}
	if !slices.Equal(shown, want) {
		t.Errorf("Trust shows\n%s\nwant\n%s", strings.Join(shown, "\n"), strings.Join(want, "\n"))
	}
	has(t, "allowlisted Trust", out.body, false, "2001-02-03", "3 Feb")
}

func pluginAdministration() pluginmanager.Site {
	withPlugin := operations.SiteLayer{Layer: operations.LayerBundle}
	onSite := operations.SiteLayer{Layer: operations.LayerProfile}
	inHome := operations.SiteLayer{Layer: operations.LayerSite}
	inGit := operations.SiteLayer{Layer: operations.LayerPatch, File: "/etc/aiops/patches/stores.yaml"}
	signer := strings.Repeat("cd34", 16)
	return pluginmanager.Site{
		Site: operations.Site{
			Trust: fullTrust(),
			Added: []operations.Added{
				{ID: "acme/climate", Title: "Climate alarms", Version: "0.9.1", Publisher: "Brinewood", Why: "No version of it fits",
					Rows: []operations.AddedRow{{ID: "climate:alarms", Enabled: true}, {ID: "climate:display", Enabled: true}}},
				{ID: "acme/deliveries", Title: "Deliveries of the build pipeline", Version: "2.0.1", Publisher: "Brinewood",
					Rows: []operations.AddedRow{{ID: "deliveries", Enabled: true}}},
				{ID: "acme/digest", Title: "Weekly digest by mail", Version: "0.4.0", Publisher: "Brinewood",
					Rows: []operations.AddedRow{{ID: "digest"}}},
				{ID: "acme/fan-out", Title: "Fan out notices", Version: "1.0.0", Publisher: "Brinewood",
					Rows: []operations.AddedRow{{ID: "fan-out:mail", Enabled: true}, {ID: "fan-out:chat"}}},
				{ID: "acme/lookup", Title: "Lookup in the warehouse", Version: "1.3.0", Publisher: "Brinewood",
					Rows: []operations.AddedRow{{ID: "lookup:warehouse", Enabled: true}, {ID: "lookup:queue", Enabled: true}}},
				{ID: "acme/meter", Title: "Power use", Rows: []operations.AddedRow{{ID: "meter", Enabled: true}}},
				{ID: "acme/queue-reader", Title: "Queue reader", Description: "Shows what is waiting in the broker.", Version: "1.4.0", Publisher: "Brinewood", Signer: signer,
					Runtimes: []string{"remote"}, Registers: []string{"tools", "connectors/tools"}, Network: []string{"config:endpoint", "help.brinewood.example"},
					Rows: []operations.AddedRow{{ID: "queue-reader:queue", Settings: []string{"endpoint", "token"}, Secrets: []string{"broker-token"}, ConfigBy: onSite},
						{ID: "queue-reader:inspect", Settings: []string{"limit"}, Secrets: []string{"broker-token"}, ConfigBy: withPlugin}}},
				{ID: "acme/runbooks", Title: "Runbooks of the storefront", Description: "The runbooks of checkout, search and stock", Version: "1.1.0", Publisher: "Brinewood",
					License: "Apache-2.0", Source: "https://code.brinewood.example/runbooks", Support: []string{"help@brinewood.example", "https://help.brinewood.example"},
					Signer: signer, Index: "project", Digest: "sha256:" + strings.Repeat("ab12", 16), Registers: []string{"runbooks"},
					Rows: []operations.AddedRow{{ID: "runbooks", Enabled: true, ConfigBy: withPlugin}}},
				{ID: "acme/tickets", Title: "Ticket for each incident", Version: "1.1.0", Publisher: "Brinewood",
					Rows: []operations.AddedRow{{ID: "tickets", Enabled: true}}},
				{ID: "acme/till-watch", Title: "Till watch", Description: "Says which tills are offline.", Version: "0.3.0", Publisher: "Brinewood", Signer: signer,
					Runtimes: []string{"inproc"}, Registers: []string{"signals"},
					Rows: []operations.AddedRow{{ID: "till-watch", Enabled: true, ConfigBy: inGit, EnabledBy: inHome, Settings: []string{"after", "endpoint"}}}},
				{ID: "aiops-chatops-slack", Bundle: true, Rows: []operations.AddedRow{
					{ID: "chatops-slack:identity", Plugin: "aiops/identity-slack", Enabled: true, Settings: []string{"workspace"}, Secrets: []string{"slack-token"}, ConfigBy: onSite}}},
			},
			Blocked: []operations.Blocked{{Row: "climate:alarms", Added: "acme/climate", Reason: "It asks for an older plugin API."},
				{Row: "site-notifier", Reason: "The gate refuses this row."}, {Row: "meter", Added: "acme/meter", Reason: "Its publisher is no longer trusted."}},
		},
		Mounted: []plugininventory.Row{
			{ID: "climate:display", State: kernel.Failed, Reason: "Nothing supplies its image."},
			{ID: "deliveries", State: kernel.Active, Health: health.Degraded},
			{ID: "fan-out:mail", State: kernel.Active, Health: health.OK},
			{ID: "lookup:warehouse", State: kernel.Failed, Reason: "Cannot read the warehouse."},
			{ID: "lookup:queue", State: kernel.Pending, WaitsFor: []string{"tools"}},
			{ID: "runbooks", State: kernel.Active, Health: health.OK, Activations: 1},
			{ID: "tickets", State: kernel.Pending, Reason: "It waits for the ticket system."},
			{ID: "till-watch", State: kernel.Active, Health: health.OK, Activations: 3},
			{ID: "chatops-slack:identity", State: kernel.Active, Health: health.OK, Activations: 2},
		},
	}
}

func TestPluginAdministrationPages(t *testing.T) {
	d := &adminSource{answer: pluginAdministration()}
	inv := &releaseInventory{rows: []plugininventory.Row{
		{ID: "shipped-group", Plugin: "core:group", State: kernel.Active},
		{ID: "shipped-first", Plugin: "aiops/clock", Version: "0.2.0", State: kernel.Active, Health: health.OK},
		{ID: "shipped-notifier", Plugin: "aiops/notifier-webhook", State: kernel.Active, Health: health.Degraded},
		{ID: "added-origin-only", Origin: "acme/runbooks", Plugin: "aiops/runbooks", State: kernel.Active},
		{ID: "chatops-slack:identity", Plugin: "aiops/identity-slack", State: kernel.Active},
	}}
	s := withAdmin(t, d, inv.plugin())
	b := signedIn(s, "root")
	list := b.do("GET", adminPlugins)
	d.answer.Blocked = nil
	pack := b.do("GET", packPage)
	remote := b.do("GET", remotePage)
	git := b.do("GET", gitPage)
	bundle := b.do("GET", bundlePage)
	d.answer = pluginmanager.Site{}
	inv.rows = inv.rows[:3]
	empty := b.do("GET", adminPlugins)
	goldenAdmin(s, map[string]got{"admin-plugins": list, "admin-plugins-empty": empty, "admin-plugin-pack": pack,
		"admin-plugin-remote": remote, "admin-plugin-git": git, "admin-plugin-bundle": bundle})
	for _, tc := range []struct{ title, tone, word string }{
		{"Climate alarms", "error", "Does not fit"}, {"Deliveries of the build pipeline", "warn", "On, with less than it should have"},
		{"Weekly digest by mail", "", "Switched off"}, {"Fan out notices", "", "Partly on"},
		{"Lookup in the warehouse", "error", "Failed"}, {"Power use", "error", "Held back"}, {"Runbooks of the storefront", "ok", "On"},
		{"Ticket for each incident", "warn", "Waits for you"},
	} {
		row := regexp.MustCompile(`(?s)>` + regexp.QuoteMeta(tc.title) + `</a>.*?</li>`).FindString(list.body)
		if tc.title == "Fan out notices" {
			has(t, tc.title, row, true, `>Partly on</span>`)
		} else {
			class := "mark"
			if tc.tone != "" {
				class += " " + tc.tone
			}
			has(t, tc.title, row, true, `class="`+class+`">`+tc.word+`</span>`)
		}
	}
	_, release, _ := strings.Cut(list.body, "What aiops brings")
	has(t, "release inventory", release, true, "shipped-first", "shipped-notifier", "<details>", "On, with less than it should have")
	has(t, "release inventory", release, false, "shipped-group", "added-origin-only", "aiops/identity-slack")
	has(t, "added plugins", list.body, true, "Version 1.1.0, by Brinewood", "Of this release")
	has(t, "blocking rows", plainHTML(list.body), true, "Climate alarms does not fit, and it blocks every other change.",
		"The row site-notifier is refused, and it blocks every other change.", "Switch it off", "aiopsctl plugin disable site-notifier")
	has(t, "the Plugins head", list.body, true, `href="`+addPage+`"`, "Add by address", "Last changes")
	has(t, "empty list", empty.body, true, "This site has added nothing. All that runs is of the release.")
	has(t, "pack", pack.body, true, "What this site knows", "What the publisher says", "What it may do", "Nothing on the network, by its description", "Settings and texts, and no code of its own")
	has(t, "pack", pack.body, true, `href="`+removeAct+`/acme/runbooks"`, "Switch off or remove")
	has(t, "pack", pack.body, false, "What is still missing", "Where it is decided")
	has(t, "unstarted remote code", plainHTML(remote.body), true, "What is still missing", "Its secrets: broker-token", "A tenant admin gives them.",
		"aiopsctl plugin start acme/queue-reader", "queue-reader:queue", "queue-reader:inspect", "the address in its setting endpoint")
	has(t, "unstarted remote code", remote.body, true, `href="`+siteURL+`/ui/admin/secrets/acme/queue-reader"`)
	has(t, "unstarted remote code", remote.body, false, "plugins.remote", "broker-token, broker-token", "aiopsctl plugin enable", `action="`+switchAct+`"`)
	has(t, "overrides", git.body, false, "Switched in Git") // the home decides that
	has(t, "overrides", git.body, true, "Settings in Git", "Where it is decided", "What Git says wins over what is set here.", "It names no address: its settings may")
	has(t, "bundle", bundle.body, false, "What is still missing", "What this site knows", "What the publisher says", "Signed by", "By Brinewood")
}

func TestPluginPagesDoNotReadTheReleaseInventory(t *testing.T) {
	d := &adminSource{answer: pluginAdministration()}
	inv := &releaseInventory{}
	s := withAdmin(t, d, inv.plugin())
	b := signedIn(s, "root")
	before := s.dial.Calls()
	for _, page := range []string{packPage, remotePage, gitPage, bundlePage} {
		if out := b.do("GET", page); out.code != http.StatusOK {
			t.Errorf("%s = %d; want 200", page, out.code)
		}
	}
	if len(inv.callers) != 0 {
		t.Error("a detail page read the inventory")
	}
	if out := b.do("GET", adminPlugins); out.code != http.StatusOK {
		t.Errorf("Plugins = %d; want 200", out.code)
	}
	who := s.idp.server.URL + "#root"
	if want := []string{who, who, who, who, who}; !slices.Equal(d.callers, want) {
		t.Errorf("Site callers = %q; want %q", d.callers, want)
	}
	if want := []string{who}; !slices.Equal(inv.callers, want) {
		t.Errorf("inventory callers = %q; want %q", inv.callers, want)
	}
	if after := s.dial.Calls(); !slices.Equal(before, after) {
		t.Errorf("the dials changed from %v to %v on the plugin pages", before, after)
	}
}

type setupManager struct{ secretManager }

func (d *setupManager) Settings(_ context.Context, row string) (operations.RowSettings, error) {
	return operations.RowSettings{Row: row, Added: "acme/queue-reader", Digest: "read-settings",
		Schema: []byte(`{"type":"object","required":["endpoint"],"properties":{"endpoint":{"type":"string"}}}`)}, nil
}

func (d *setupManager) Acts(context.Context, string) (pluginmanager.Page, error) {
	return pluginmanager.Page{Acts: []pluginmanager.Act{{ID: strings.Repeat("a", 64), Do: pluginmanager.Enable,
		Rows: []string{"queue-reader:queue"}, End: pluginmanager.EndRefused, Cause: "config"}}}, nil
}

func TestPluginSetupNamesWhatIsMissingAndWhoCanHelp(t *testing.T) {
	const id = "acme/queue-reader"
	d := &setupManager{secretManager{wants: map[string][]operations.Want{id: {
		{Scope: id, Name: "broker-token", Digest: "read-destination", To: []string{"https://queue.example"}},
	}}}}
	d.answer = pluginAdministration()
	v := &adminVault{}
	m := kernel.Define(kernel.Plugin{ID: "aiops-test/setup", Provides: []kernel.AnyKey{pluginmanager.Key},
		Apply: func(c *kernel.Context, _ any) error { return pluginmanager.Key.Provide(c, pluginmanager.Manager(d)) }})
	s := adminSite(t, siteOptions{config: map[string]any{"administration": true, "freshSignIn": false}}, nil, m, v.plugin())
	b := signedIn(s, "root")
	role := b.do("GET", remotePage)
	s.bind("root", tenants.TenantAdmin)
	both := b.do("GET", remotePage)
	for _, page := range []got{role, both} {
		text := plainHTML(page.body)
		has(t, "setup steps", text, true, "Its settings", "needs: endpoint", "The server refused to start a row because of its settings", "Its secrets", "Its process has not been started")
		has(t, "setup link", page.body, true, activityPage+"/"+strings.Repeat("a", 64))
	}
	has(t, "setup role", role.body, true, "A tenant admin gives them.", siteURL+adminRoot+"secrets/"+id)
	has(t, "setup with both roles", both.body, true, "Some are missing.", `href="`+adminRoot+`secrets/`+id+`"`)
	goldenAdmin(s, map[string]got{"admin-setup-missing": both, "admin-setup-role": role})
}

func TestPluginPagesWithoutASiteAnswer(t *testing.T) {
	const diagnostic = "synthetic Site read error"
	for _, tc := range []struct {
		name   string
		source *adminSource
	}{{"missing", nil}, {"error", &adminSource{fail: errors.New(diagnostic)}}} {
		t.Run(tc.name, func(t *testing.T) {
			inv := &releaseInventory{}
			s := withAdmin(t, tc.source, inv.plugin())
			b := signedIn(s, "root")
			for _, page := range []string{adminPlugins, packPage, bundlePage} {
				out := b.do("GET", page)
				if out.code != http.StatusServiceUnavailable {
					t.Errorf("%s = %d; want 503", page, out.code)
				}
				has(t, page, out.body, true, "The service that keeps the plugins does not answer.")
				has(t, page, out.body, false, diagnostic, "This site has added nothing.", "What aiops brings")
			}
			if len(inv.callers) != 0 {
				t.Error("read the inventory even though Site did not answer")
			}
		})
	}
}

func TestAPluginDetailRequiresAnAddedID(t *testing.T) {
	d := &adminSource{answer: pluginAdministration()}
	s := withAdmin(t, d)
	b := signedIn(s, "root")
	for _, id := range []string{"acme/not-installed", "not-a-bundle", "acme%2Frunbooks", "acme/runbooks%2Felse", "acme/runbooks/else",
		"Acme/runbooks", "acme/invalid%3Cname%3E", "acme/" + strings.Repeat("a", 129)} {
		out := b.do("GET", adminPlugins+"/"+id)
		if out.code != http.StatusNotFound {
			t.Errorf("%s = %d; want 404", id, out.code)
		}
		decoded, _ := url.PathUnescape(id)
		has(t, "not found", out.body, true, "This site has no such plugin.")
		has(t, "not found", out.body, false, id, html.EscapeString(decoded))
		has(t, "not found", out.body, false, `href="/ui/now"`)
	}
	if len(d.callers) != 2 {
		t.Errorf("Site was read %d times; want once for each valid ID", len(d.callers))
	}
}

func TestPluginPagesNameTheClusterInsteadOfTheHost(t *testing.T) {
	d := &adminSource{answer: pluginAdministration()}
	s := adminSite(t, siteOptions{config: map[string]any{"administration": true}, flags: map[string]string{"install-method": "helm"}}, d)
	b := signedIn(s, "root")
	list := b.do("GET", adminPlugins)
	detail := b.do("GET", remotePage)
	for page, out := range map[string]got{adminPlugins: list, remotePage: detail} {
		if out.code != http.StatusOK {
			t.Errorf("%s = %d; want 200", page, out.code)
		}
	}
	has(t, "blocked rows on a cluster", list.body, true, "POST /v1/admin/plugins/disable", "internal listener")
	has(t, "blocked rows on a cluster", list.body, false, "aiopsctl plugin disable")
	has(t, "remote code on a cluster", detail.body, true, "plugins.remote", "Still switched off")
	has(t, "remote code on a cluster", detail.body, false, "aiopsctl plugin start", "aiopsctl plugin enable")
}

func TestAnOverriddenSwitchNamesTheFileInsteadOfACommand(t *testing.T) {
	d := &adminSource{answer: pluginAdministration()}
	i := slices.IndexFunc(d.answer.Added, func(x operations.Added) bool { return x.ID == "acme/till-watch" })
	d.answer.Added[i].Rows[0].Enabled = false
	d.answer.Added[i].Rows[0].EnabledBy = operations.SiteLayer{Layer: operations.LayerPatch, File: "switches.yml"}
	d.answer.Blocked = nil // whose notices have a form of their own
	s := withAdmin(t, d)
	out := signedIn(s, "root").do("GET", gitPage)
	if out.code != http.StatusOK {
		t.Fatalf("the plugin with an overridden switch = %d; want 200", out.code)
	}
	has(t, "an overridden switch", plainHTML(out.body), true, "till-watch: switch it on in Git, switches.yml.")
	has(t, "an overridden switch", out.body, true, "Switched in Git")
	has(t, "an overridden switch", out.body, false, "aiopsctl plugin enable till-watch", `action="`+switchAct+`"`)
}

func TestBlockingNoticesComeFirstAndAreCapped(t *testing.T) {
	d := &adminSource{answer: pluginAdministration()}
	d.answer.Blocked = append(d.answer.Blocked, operations.Blocked{Row: "site-fourth"}, operations.Blocked{Row: "site-fifth"})
	s := withAdmin(t, d)
	b := signedIn(s, "root")
	list := b.do("GET", adminPlugins)
	beforeLead, _, _ := strings.Cut(list.body, "What this site has added")
	if n := strings.Count(beforeLead, `<div class="notice bad told">`); n != 3 {
		t.Errorf("found %d blocking notices before the list; want 3", n)
	}
	has(t, "the first three blockers", beforeLead, true, "climate:alarms", "site-notifier", "Power use", "Its publisher is no longer trusted.")
	has(t, "the remaining blockers", list.body, false, "site-fourth", "site-fifth")
	if !regexp.MustCompile(`(?i)\b(2|two)\b[^.]*\b(other|more)\b`).MatchString(plainHTML(beforeLead)) {
		t.Error("the list does not give the count of the other blockers")
	}
	detail := b.do("GET", adminPlugins+"/acme/climate")
	has(t, "the blocked plugin", plainHTML(detail.body), true, "Climate alarms does not fit, and it blocks every other change.",
		"It asks for an older plugin API.", "Switch it off", "site-notifier", "Power use")
	has(t, "the blocked plugin", detail.body, false, "site-fourth", "site-fifth")
	d.answer.Added[0].Why = ""
	row := regexp.MustCompile(`(?s)>Climate alarms</a>.*?</li>`).FindString(b.do("GET", adminPlugins).body)
	has(t, "a blocker without a bundle error", row, true, `class="mark error">Held back</span>`)
}

func TestTheListClipsWhatARowWaitsFor(t *testing.T) {
	d := &adminSource{answer: pluginAdministration()}
	for i := range d.answer.Mounted {
		x := &d.answer.Mounted[i]
		switch x.ID {
		case "tickets":
			x.Reason = strings.Repeat("a", 199) + "界not on the list"
		case "lookup:warehouse":
			x.State = kernel.Active
		}
	}
	s := withAdmin(t, d)
	b := signedIn(s, "root")
	list := b.do("GET", adminPlugins)
	if !utf8.ValidString(list.body) {
		t.Error("the clipped reason is not valid UTF-8")
	}
	has(t, "short waiting text", list.body, true, "Waits for tools", strings.Repeat("a", 190))
	has(t, "short waiting text", list.body, false, "界", "�", "not on the list")
	detail := b.do("GET", adminPlugins+"/acme/tickets")
	has(t, "complete row reason on the detail page", detail.body, true, "界not on the list")
}

func TestAPluginNeedsItsSignerAndACoveringPattern(t *testing.T) {
	d := &adminSource{answer: pluginAdministration()}
	x := d.answer.Added[slices.IndexFunc(d.answer.Added, func(x operations.Added) bool { return x.ID == "acme/runbooks" })]
	d.answer.Added = []operations.Added{x}
	s := withAdmin(t, d)
	b := signedIn(s, "root")
	for _, tc := range []struct {
		name, key, pattern string
		trusted            bool
	}{
		{"an exact ID", x.Signer, x.ID, true}, {"an owner pattern", x.Signer, "acme/*", true},
		{"another ID", x.Signer, "acme/walkthrough", false}, {"another key", strings.Repeat("abcd", 16), "acme/*", false},
		{"unsigned", "unsigned", "acme/*", false},
	} {
		d.answer.Trust.Signers = []operations.SiteSigner{{KeyID: tc.key, IDs: []string{tc.pattern}}}
		if tc.name == "unsigned" {
			d.answer.Added[0].Signer = tc.key
		}
		out := b.do("GET", packPage)
		if out.code != http.StatusOK {
			t.Errorf("%s = %d; want 200", tc.name, out.code)
		}
		has(t, tc.name, out.body, !tc.trusted, "What is still missing")
	}
	d.answer.Trust.AllowUnsigned = []string{x.ID}
	out := b.do("GET", packPage)
	has(t, "let in unsigned", out.body, true, "this site lets it in with no signature")
	has(t, "let in unsigned", out.body, false, "What is still missing", "The trusted release key")
}

func TestPluginPagesShowManifestAndRowTextAsText(t *testing.T) {
	text := func(s string) string { return s + hostile }
	x := operations.Added{ID: "acme/till-watch", Title: text("title-"), Description: text("description-"), Version: text("version-"),
		Publisher: text("publisher-"), License: text("licence-"), Source: text("javascript:source-"), Support: []string{text("https://help.example.org/help-")},
		Digest: text("digest-"), Signer: text("fingerprint-"), Index: text("catalogue-"), Registers: []string{text("registry-")},
		Network: []string{text("address-"), text("config:path-")}, Rows: []operations.AddedRow{
			{ID: "till-watch", Settings: []string{text("setting-")}, Secrets: []string{text("secret-")}, Enabled: true,
				ConfigBy: operations.SiteLayer{Layer: operations.LayerPatch, File: text("patch-")}},
			{ID: "till-watch:watch", Enabled: true}}}
	d := &adminSource{answer: pluginmanager.Site{
		Site:    operations.Site{Added: []operations.Added{x}, Blocked: []operations.Blocked{{Row: "till-watch:watch", Added: x.ID, Reason: text("blocked-")}}},
		Mounted: []plugininventory.Row{{ID: "till-watch", State: kernel.Failed, Reason: text("failed-")}},
	}}
	s := withAdmin(t, d)
	b := signedIn(s, "root")
	list, detail := b.do("GET", adminPlugins), b.do("GET", gitPage)
	for page, out := range map[string]got{adminPlugins: list, gitPage: detail} {
		if n := strings.Count(out.body, "<script"); out.code != http.StatusOK || n != 1 {
			t.Errorf("%s = %d with %d scripts; want 200 and the site's own script", page, out.code, n)
		}
		has(t, page, out.body, false, "<script>alert", "ZgotmplZ", turned, `href="javascript:`, `href="https://help.example.org/`)
	}
	for _, field := range []string{"title-", "description-", "version-", "publisher-", "blocked-"} {
		has(t, "list text", plainHTML(list.body), true, field+`<script>alert(1)</script>"'�`)
	}
	for _, field := range []string{"title-", "description-", "version-", "publisher-", "licence-", "javascript:source-", "https://help.example.org/help-",
		"digest-", "fingerprint-", "catalogue-", "registry-", "address-", "path-", "setting-", "secret-", "patch-", "failed-", "blocked-"} {
		has(t, "detail text", plainHTML(detail.body), true, field+`<script>alert(1)</script>"'�`)
	}
}

func TestPluginPagesShowOnlyTheirAllowlistedFields(t *testing.T) {
	d := &adminSource{}
	fill(reflect.ValueOf(&d.answer).Elem(), "Site")
	x := &d.answer.Added[0]
	x.ID, x.Bundle = "acme/till-watch", false
	x.Rows[0].ConfigBy.Layer, x.Rows[0].EnabledBy.Layer = operations.LayerPatch, operations.LayerPatch
	x.Rows = append(x.Rows, operations.AddedRow{ID: "denied", Denied: x.Rows[0].Denied})
	x.Rows[0].Denied = ""
	d.answer.Mounted[0].ID, d.answer.Mounted[0].State = x.Rows[0].ID, kernel.Pending
	d.answer.Blocked[0].Added = ""
	inv := &releaseInventory{rows: make([]plugininventory.Row, 1)}
	fill(reflect.ValueOf(&inv.rows[0]).Elem(), "Release")
	inv.rows[0].State = kernel.Failed
	s := withAdmin(t, d, inv.plugin())
	b := signedIn(s, "root")
	var shown []string
	for _, page := range []string{adminPlugins, gitPage} {
		out := b.do("GET", page)
		if out.code != http.StatusOK {
			t.Fatalf("%s = %d; want 200", page, out.code)
		}
		body := strings.ReplaceAll(out.body, "</span><span>", "") // a fingerprint is in groups
		shown = append(shown, regexp.MustCompile(`zz[A-Za-z]+(\.[A-Za-z]+)*`).FindAllString(body, -1)...)
	}
	slices.Sort(shown)
	shown = slices.Compact(shown)
	want := []string{"zzRelease.ID", "zzRelease.Plugin", "zzRelease.Version",
		"zzSite.Added.Description", "zzSite.Added.Digest", "zzSite.Added.Index", "zzSite.Added.License", "zzSite.Added.Network", "zzSite.Added.Publisher", "zzSite.Added.Registers",
		"zzSite.Added.Rows.ConfigBy.File", "zzSite.Added.Rows.Denied", "zzSite.Added.Rows.EnabledBy.File", "zzSite.Added.Rows.ID", "zzSite.Added.Rows.Secrets", "zzSite.Added.Rows.Settings",
		"zzSite.Added.Signer", "zzSite.Added.Source", "zzSite.Added.Support", "zzSite.Added.Title", "zzSite.Added.Version", "zzSite.Added.Why",
		"zzSite.Blocked.Reason", "zzSite.Blocked.Row", "zzSite.Mounted.Health", "zzSite.Mounted.Reason", "zzSite.Mounted.WaitsFor"}
	if !slices.Equal(shown, want) {
		t.Errorf("plugin pages show\n%s\nwant\n%s", strings.Join(shown, "\n"), strings.Join(want, "\n"))
	}
}
