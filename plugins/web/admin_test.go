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

	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	adminRoot    = "/ui/admin/"
	adminPlugins = adminRoot + "plugins"
	adminTrust   = adminRoot + "trust"
)

// The embedded methods are deliberately unimplemented: the Trust page reads Site and nothing else.
type trustSource struct {
	pluginmanager.Manager
	answer  pluginmanager.Site
	fail    error
	callers []string
}

func (d *trustSource) Site(ctx context.Context) (pluginmanager.Site, error) {
	by, _ := identities.FromContext(ctx)
	d.callers = append(d.callers, by.Subject())
	return d.answer, d.fail
}

func (d *trustSource) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/trust", Provides: []kernel.AnyKey{pluginmanager.Key},
		Apply: func(c *kernel.Context, _ any) error { return pluginmanager.Key.Provide(c, pluginmanager.Manager(d)) }})
}

func withAdmin(t *testing.T, d *trustSource) *site {
	t.Helper()
	return adminSite(t, siteOptions{config: map[string]any{"administration": true}}, d)
}

func adminSite(t *testing.T, opts siteOptions, d *trustSource) *site {
	t.Helper()
	var more []kernel.Plugin
	if d != nil {
		more = append(more, d.plugin())
	}
	s := aroundWith(t, true, opts, more...)
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.platformAdmin("root")
	return s
}

func TestNoAdministrationRoutesOrMenuByDefault(t *testing.T) {
	d := &trustSource{}
	s := adminSite(t, siteOptions{}, d)
	s.bind("root", tenants.Viewer) // the platform administrator can see the main menu
	b := signedIn(s, "root")
	// Include the future detail pages from ADR-073 decision 5 and one unlisted address.
	for _, page := range []string{strings.TrimSuffix(adminRoot, "/"), adminRoot, adminPlugins, adminTrust,
		adminPlugins + "/acme/echo", adminRoot + "secrets/acme/echo", adminRoot + "add", adminRoot + "catalogue",
		adminRoot + "catalogue/project/acme/echo", adminRoot + "activity", adminRoot + "activity/one",
		adminRoot + "people", adminRoot + "people/platform", adminRoot + "anywhere/else"} {
		if out := b.do("GET", page); out.code != http.StatusNotFound {
			t.Errorf("%s = %d, Location %q; want 404", page, out.code, out.header.Get("Location"))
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
	s := adminSite(t, siteOptions{config: map[string]any{"administration": false}, env: map[string]string{"AIOPS_REF_ADMINISTRATION": "on"}}, &trustSource{})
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

func TestAdministrationIsForPlatformAdministrators(t *testing.T) {
	d := &trustSource{}
	s := withAdmin(t, d)
	for _, role := range []tenants.Role{tenants.Viewer, tenants.Operator, tenants.Approver, tenants.TenantAdmin, ""} {
		who := string(role)
		if who == "" {
			who = "nobody"
		} else {
			s.bind(who, role)
		}
		b := signedIn(s, who)
		for _, page := range []string{adminRoot, adminPlugins, adminTrust} {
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
		if role != "" {
			has(t, who+" on Now", b.do("GET", "/ui/now").body, false, adminRoot, ">Admin</a>")
		}
	}
	for _, page := range []string{adminRoot, adminPlugins, adminTrust} {
		if out := s.browser().do("GET", page); out.code != http.StatusSeeOther || !strings.HasPrefix(out.header.Get("Location"), "/ui/?code=401&") {
			t.Errorf("%s without a session = %d, Location %q", page, out.code, out.header.Get("Location"))
		}
	}
	if len(d.callers) != 0 {
		t.Error("a refused request read Site")
	}
}

func TestTheLinksOfAPlatformAdministrator(t *testing.T) {
	d := &trustSource{}
	s := withAdmin(t, d)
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
	if plugs.code != http.StatusOK || len(d.callers) != 0 {
		t.Fatalf("Plugins = %d with %d Site calls; want 200 and no calls", plugs.code, len(d.callers))
	}
	has(t, "Plugins", plugs.body, true, "<h1>Plugins</h1>", "Not here yet.")
	trust := b.do("GET", adminTrust)
	if trust.code != http.StatusOK {
		t.Fatalf("Trust = %d; want 200", trust.code)
	}
	links := regexp.MustCompile(`href="(/ui/[^"]*)"`)
	menu := regexp.MustCompile(`(?s)<nav\b[^>]*\bid="menu"[^>]*>.*?</nav>`)
	parts := regexp.MustCompile(`(?s)<nav\b[^>]*\bclass="parts"[^>]*>.*?</nav>`)
	for _, page := range []struct{ title, path, body string }{{"Plugins", adminPlugins, plugs.body}, {"Trust", adminTrust, trust.body}} {
		has(t, page.title, page.body, true, `class="brand" href="/ui/"`, ">Admin</a>")
		items := links.FindAllStringSubmatch(menu.FindString(page.body), -1)
		if len(items) != 1 || items[0][1] != adminPlugins {
			t.Errorf("%s: menu links = %q; want Admin alone", page.title, items)
		}
		part := parts.FindString(page.body)
		has(t, page.title+" section links", part, true, `href="`+adminPlugins+`"`, `href="`+adminTrust+`"`, `href="`+page.path+`" aria-current="page"`)
		main := strings.SplitN(page.body, `<main`, 2)
		if len(main) != 2 || strings.Count(main[1], "<h1>") != 1 {
			t.Errorf("%s: want one main heading", page.title)
		} else {
			has(t, page.title, main[1], false, "<form", "<button", "Add a catalogue", "Stop trusting it")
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
	d := &trustSource{}
	s := withAdmin(t, d)
	b := signedIn(s, "root")
	d.answer.Trust = fullTrust()
	full := b.do("GET", adminTrust)
	d.answer.Trust = operations.SiteTrust{Additions: "two-people"}
	empty := b.do("GET", adminTrust)
	s.golden(map[string]got{"trust": full, "trust-empty": empty})
}

func TestTrustOnlyReadsSiteAndDoesNotDial(t *testing.T) {
	d := &trustSource{}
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
	d := &trustSource{}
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
	d := &trustSource{}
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
		{mode: "off", shown: []string{"This site has switched that off."}, notShown: []string{"Nobody can agree.", "One person can add a publisher."}},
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
	d := &trustSource{}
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
		source *trustSource
	}{{"missing", nil}, {"error", &trustSource{fail: errors.New(diagnostic)}}} {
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
	d := &trustSource{}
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
