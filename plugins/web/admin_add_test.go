// SPDX-License-Identifier: Apache-2.0

package web_test

import (
	"context"
	"errors"
	"fmt"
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
	addPage      = adminRoot + "add"
	installAct   = adminRoot + "install"
	switchAct    = adminRoot + "switch"
	removeAct    = adminRoot + "remove"
	undoAct      = adminRoot + "undo"
	activityPage = adminRoot + "activity"
	pluginSpec   = "oci://registry.shop.example/plugins/till-watch:0.3.0"
	pluginDigest = "sha256:9c67a99755fda84ebeb40fbe643301c26262842b954700425fe013a33199dd8d"
	formOnce     = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
)

type askedAct struct {
	ask pluginmanager.Ask
	by  string
}

type reviewedSpec struct{ spec, index, by string }

type adminActsSource struct {
	adminSource
	review              operations.Review
	reviewErr, startErr error
	reviews             []reviewedSpec
	starts              []askedAct
	records             map[string]pluginmanager.Act
	pages               map[string]pluginmanager.Page
	cursors             []string
}

func (d *adminActsSource) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/admin-acts", Provides: []kernel.AnyKey{pluginmanager.Key},
		Apply: func(c *kernel.Context, _ any) error { return pluginmanager.Key.Provide(c, pluginmanager.Manager(d)) }})
}

func (d *adminActsSource) Review(ctx context.Context, spec, index string) (pluginmanager.Review, error) {
	by, _ := identities.FromContext(ctx)
	d.reviews = append(d.reviews, reviewedSpec{spec, index, by.Subject()})
	return d.review, d.reviewErr
}

func (d *adminActsSource) Start(ctx context.Context, ask pluginmanager.Ask) (pluginmanager.Act, error) {
	by, _ := identities.FromContext(ctx)
	d.starts = append(d.starts, askedAct{ask, by.Subject()})
	if d.startErr != nil {
		return pluginmanager.Act{}, d.startErr
	}
	if saved, ok := d.records[ask.ID]; ok {
		return saved, nil
	}
	x := pluginmanager.Act{ID: ask.ID, Do: ask.Do, By: by.Subject(), At: start, Spec: ask.Spec, Index: ask.Index,
		Digest: ask.Digest, Rows: ask.Rows, Target: ask.Target, Undoes: ask.Undoes}
	d.records[x.ID] = x
	return x, nil
}

func (d *adminActsSource) Act(_ context.Context, id string) (pluginmanager.Act, error) {
	if x, ok := d.records[id]; ok {
		return x, nil
	}
	return pluginmanager.Act{}, pluginmanager.ErrNoAct
}

func (d *adminActsSource) Acts(_ context.Context, next string) (pluginmanager.Page, error) {
	d.cursors = append(d.cursors, next)
	return d.pages[next], nil
}

func withAdminActs(t *testing.T, logs slog.Handler) (*site, *adminActsSource) {
	t.Helper()
	d := &adminActsSource{adminSource: adminSource{answer: pluginAdministration()}, records: map[string]pluginmanager.Act{}, pages: map[string]pluginmanager.Page{}}
	d.answer.Blocked = nil
	for _, x := range d.answer.Added {
		if x.ID == "acme/till-watch" {
			x.Runtimes = []string{"remote"}
			x.Rows = []operations.AddedRow{{ID: "till-watch", Secrets: []string{"till-token"}, Settings: []string{"endpoint"}}}
			d.review = operations.Review{ID: x.ID, Version: x.Version, Digest: pluginDigest, Key: x.Signer, Pattern: "acme/*", Added: x, Others: []string{"acme/runbooks"}}
		}
	}
	s := adminSite(t, siteOptions{config: map[string]any{"administration": true, "freshSignIn": false}, log: logs}, nil, d.plugin())
	return s, d
}

func goldenAdmin(s *site, pages map[string]got) {
	s.Helper()
	for name, out := range pages {
		out.body = onceField.ReplaceAllString(out.body, `name="once" value="ONCE"`) // It is another one each time.
		pages[name] = out
	}
	s.golden(pages)
}

func TestAddReviewAndRemovalPages(t *testing.T) {
	s, d := withAdminActs(t, nil)
	b := signedIn(s, "root")
	for i, x := range d.answer.Added {
		if x.ID == "acme/queue-reader" {
			d.answer.Added[i].Started = true
			x.Rows[0].Enabled = true
		}
	}
	prefill := b.do("GET", addPage+"?"+url.Values{"spec": {pluginSpec}}.Encode())
	pages := map[string]got{
		"admin-add":           prefill,
		"admin-remove":        b.do("GET", removeAct+"/acme/queue-reader"),
		"admin-remove-bundle": b.do("GET", removeAct+"/aiops-chatops-slack"),
	}
	has(t, "the address form", prefill.body, true, `value="`+pluginSpec+`"`, "What has to be so", "You have none yet?")
	has(t, "the address form", prefill.body, false, `type="password"`, "Find a plugin")
	remove := pages["admin-remove"].body
	has(t, "remove a remote plugin", plainHTML(remove), true, "What stops", "What stays", "What is lost", "The way back", "queue-reader:queue", "broker-token", "aiopsctl plugin purge acme/queue-reader", "What is left for you to do on the host")
	has(t, "remove a remote plugin", remove, true, `action="`+switchAct+`"`, `action="`+removeAct+`"`, `name="row" value="queue-reader:queue"`)
	has(t, "remove a remote plugin", remove, false, `name="row" value="queue-reader:inspect"`, `action="/ui/admin/purge"`)
	has(t, "remove a bundle", pages["admin-remove-bundle"].body, true, "aiopsctl plugin purge aiops-chatops-slack", "chatops-slack:identity")
	if len(d.reviews) != 0 || len(d.starts) != 0 {
		t.Fatal("opening the forms called Review or Start")
	}
	form := url.Values{"spec": {pluginSpec}}
	post := func() got { return b.posts(addPage, form.Encode(), ours...) }
	pages["admin-read"] = post()
	if want := []reviewedSpec{{pluginSpec, "", s.idp.server.URL + "#root"}}; !slices.Equal(d.reviews, want) {
		t.Errorf("the reviews are %+v, want %+v", d.reviews, want)
	}
	read := pages["admin-read"].body
	has(t, "the reviewed plugin", read, true, "What this site knows", "What the publisher says", "What it may do", "What you do after it", "Your decision",
		`name="spec" value="`+pluginSpec+`"`, `name="digest" value="`+pluginDigest+`"`, `name="index"`, `name="read"`)
	if !onceField.MatchString(read) || !strings.Contains(read, "required") {
		t.Error("install has no fresh number or required checkbox")
	}
	for _, tc := range []struct{ cause, shown string }{
		{operations.StopUntrusted, "trust.yaml"},
		{operations.StopGate, "does not fit this site"},
		{operations.StopRebuild, "- id: acme/till-watch"},
		{operations.StopTaken, "took this artifact down"},
		{operations.StopInstalled, `href="` + gitPage + `"`},
		{operations.StopKey, "came by a different key"},
	} {
		d.review.Stops = []operations.Stop{{Cause: tc.cause, Reason: "The site refused this artifact."}}
		d.review.Index = "shop"
		if tc.cause == operations.StopRebuild {
			d.review.DistLines = []string{"  - id: acme/till-watch"}
		}
		if tc.cause == operations.StopInstalled {
			d.review.Installed = pluginDigest
		}
		out := post()
		has(t, tc.cause, out.body, true, "What this site asks of it", tc.shown)
		has(t, tc.cause, out.body, false, `action="`+installAct+`"`)
		pages["admin-read-stopped-"+tc.cause] = out
		d.review.DistLines, d.review.Installed = nil, ""
	}
	if len(d.starts) != 0 {
		t.Error("a review called Start")
	}
	before := len(d.reviews)
	adminPagesHaveLiveLinks(t, b, pages)
	if len(d.reviews) != before || len(d.starts) != 0 {
		t.Error("following the links reached Review or Start")
	}
	goldenAdmin(s, pages)
}

func TestTheAddressFieldKeepsWhatWasTyped(t *testing.T) {
	logs := make(logLines, 256)
	s, d := withAdminActs(t, slog.NewTextHandler(logs, nil))
	b := signedIn(s, "root")
	for _, spec := range []string{"https://registry.shop.example/path", "acme/till-watch", "till-watch@0.3.0", "oci://",
		"oci://registry.shop.example", "oci://name@registry.shop.example/plugins/till-watch", "  just typed <here>  "} {
		out := b.posts(addPage, url.Values{"spec": {spec}}.Encode(), ours...)
		if out.code != http.StatusBadRequest {
			t.Errorf("invalid address %q = %d; want 400", spec, out.code)
		}
		has(t, "invalid address", out.body, true, `value="`+html.EscapeString(spec)+`"`, `aria-invalid="true"`)
	}
	if len(d.reviews) != 0 {
		t.Error("an invalid address reached Review")
	}
	const diagnostic = "synthetic connection failure"
	d.reviewErr = fmt.Errorf("%w: %s", operations.ErrUnreachable, diagnostic)
	out := b.posts(addPage, url.Values{"spec": {pluginSpec}}.Encode(), ours...)
	if out.code != http.StatusUnprocessableEntity {
		t.Errorf("unreachable address = %d; want 422", out.code)
	}
	has(t, "unreachable address", out.body, true, `value="`+pluginSpec+`"`, `aria-invalid="true"`)
	has(t, "unreachable address", out.body, false, diagnostic)
	for range len(logs) {
		if strings.Contains(<-logs, diagnostic) {
			return
		}
	}
	t.Error("the review error was not logged")
}

func TestAdministrationPostsNeedPermissionAndOrigin(t *testing.T) {
	s, d := withAdminActs(t, nil)
	posts := []struct {
		at   string
		form url.Values
	}{
		{addPage, url.Values{"spec": {"acme/till-watch@0.3.0"}}},
		{installAct, url.Values{"spec": {pluginSpec}, "index": {"shop"}, "digest": {pluginDigest}, "once": {formOnce}, "read": {"yes"}}},
		{switchAct, url.Values{"row": {"till-watch"}, "on": {"yes"}, "once": {formOnce}}},
		{removeAct, url.Values{"id": {"acme/till-watch"}, "once": {formOnce}}},
		{undoAct, url.Values{"act": {strings.Repeat("a", 64)}, "once": {formOnce}}},
	}
	for _, role := range []tenants.Role{tenants.Viewer, tenants.Operator, tenants.Approver, tenants.TenantAdmin, ""} {
		who := string(role)
		if role == "" {
			who = "nobody"
		} else {
			s.bind(who, role)
		}
		b := signedIn(s, who)
		for _, p := range posts {
			if out := b.posts(p.at, p.form.Encode(), ours...); out.code != http.StatusSeeOther || out.header.Get("Location") != "/ui/?code=403" {
				t.Errorf("%s as %s = %d, Location %q", p.at, who, out.code, out.header.Get("Location"))
			}
		}
	}
	b := signedIn(s, "root")
	for _, p := range posts {
		if out := s.browser().posts(p.at, p.form.Encode(), ours...); out.code != http.StatusSeeOther || out.header.Get("Location") != "/ui/?code=401" {
			t.Errorf("%s without a session = %d, Location %q", p.at, out.code, out.header.Get("Location"))
		}
		for _, h := range [][]string{nil, {"Origin", "https://other.example"}, {"Origin", siteURL, "Sec-Fetch-Site", "cross-site"}} {
			if out := b.posts(p.at, p.form.Encode(), h...); out.code != http.StatusForbidden {
				t.Errorf("%s with origin headers %q = %d; want 403", p.at, h, out.code)
			}
		}
		out := b.do("GET", p.at+"?"+p.form.Encode())
		if p.at == addPage && out.code != http.StatusOK || p.at != addPage && out.code != http.StatusMethodNotAllowed && out.code != http.StatusNotFound {
			t.Errorf("GET %s = %d", p.at, out.code)
		}
	}
	if len(d.starts) != 0 || len(d.reviews) != 0 {
		t.Fatal("a refused request or GET reached Start or Review")
	}
	for _, p := range posts {
		out := b.posts(p.at, p.form.Encode(), ours...)
		if p.at == addPage {
			if out.code != http.StatusOK {
				t.Errorf("review as platform-admin = %d; want 200", out.code)
			}
			continue
		}
		if out.code != http.StatusSeeOther || !strings.HasPrefix(out.header.Get("Location"), activityPage+"/") {
			t.Errorf("%s as platform-admin = %d, Location %q", p.at, out.code, out.header.Get("Location"))
		}
	}
	if len(d.starts) != 4 || len(d.reviews) != 1 {
		t.Errorf("platform-admin reached Start %d times and Review %d times", len(d.starts), len(d.reviews))
	}
}

func TestInstallAsksOnlyAfterThePersonTickedTheBox(t *testing.T) {
	s, d := withAdminActs(t, nil)
	b := signedIn(s, "root")
	d.review.Index = "shop"
	const spec = "acme/till-watch@0.3.0"
	read := b.posts(addPage, url.Values{"spec": {spec}}.Encode(), ours...)
	form := url.Values{}
	for _, field := range []string{"spec", "index", "digest", "once"} {
		m := regexp.MustCompile(`name="` + field + `" value="([^"]*)"`).FindStringSubmatch(read.body)
		if m == nil {
			t.Fatalf("the reviewed plugin has no %s field", field)
		}
		form.Set(field, html.UnescapeString(m[1]))
	}
	if out := b.posts(installAct, form.Encode(), ours...); out.code != http.StatusBadRequest || len(d.starts) != 0 {
		t.Fatalf("install without a tick = %d and %d Start calls; want 400 and no call", out.code, len(d.starts))
	}
	form.Set("read", "yes")
	first := b.posts(installAct, form.Encode(), ours...)
	again := b.posts(installAct, form.Encode(), ours...)
	at := first.header.Get("Location")
	if first.code != http.StatusSeeOther || again.code != first.code || at != again.header.Get("Location") || len(d.records) != 1 || len(d.starts) == 0 {
		t.Fatalf("the same install = %d %q and %d %q with %d records", first.code, at, again.code, again.header.Get("Location"), len(d.records))
	}
	for _, call := range d.starts {
		x := call.ask
		if x.Do != pluginmanager.Install || x.Spec != spec || x.Index != "shop" || x.Digest != pluginDigest || call.by != s.idp.server.URL+"#root" || at != activityPage+"/"+x.ID {
			t.Errorf("Start got %+v", call)
		}
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(x.ID) {
			t.Errorf("Start ID %q is not 64 hex digits", x.ID)
		}
	}
	before := len(d.starts)
	if out := b.do("GET", at); out.code != http.StatusOK || len(d.starts) != before || len(d.reviews) != 1 {
		t.Errorf("the redirect destination = %d; Start went from %d to %d, Review called %d times", out.code, before, len(d.starts), len(d.reviews))
	}
}

func TestSwitchFormsNameTheRowsTheRequestAndThePerson(t *testing.T) {
	s, d := withAdminActs(t, nil)
	b := signedIn(s, "root")
	s.platformAdmin("second")
	second := signedIn(s, "second")
	form := url.Values{"row": {"queue-reader:queue", "queue-reader:inspect"}, "on": {"yes"}, "once": {formOnce}}
	post := func(b *browser) string {
		t.Helper()
		out := b.posts(switchAct, form.Encode(), ours...)
		if out.code != http.StatusSeeOther || !strings.HasPrefix(out.header.Get("Location"), activityPage+"/") {
			t.Fatalf("switch = %d, Location %q", out.code, out.header.Get("Location"))
		}
		return out.header.Get("Location")
	}
	first := post(b)
	form["row"] = []string{"queue-reader:inspect", "queue-reader:queue", "queue-reader:inspect"}
	if again := post(b); again != first {
		t.Error("the order of the same rows changed the act ID")
	}
	if other := post(second); other == first {
		t.Error("another person got the same act ID")
	}
	form.Set("on", "no")
	if off := post(b); off == first {
		t.Error("switching off got the same act ID as switching on")
	}
	firstAsk := d.starts[0].ask
	lastAsk := d.starts[len(d.starts)-1].ask
	if firstAsk.Do != pluginmanager.Enable || lastAsk.Do != pluginmanager.Disable || !slices.Equal(firstAsk.Rows, form["row"][:2]) || len(d.records) != 3 {
		t.Errorf("switches sent %+v and %+v with %d acts", firstAsk, lastAsk, len(d.records))
	}
}

func TestRemoveAndUndoNameTheirTargets(t *testing.T) {
	s, d := withAdminActs(t, nil)
	b := signedIn(s, "root")
	out := b.posts(removeAct, url.Values{"id": {"aiops-chatops-slack"}, "once": {formOnce}}.Encode(), ours...)
	id := strings.TrimPrefix(out.header.Get("Location"), activityPage+"/")
	if out.code != http.StatusSeeOther || len(d.starts) != 1 || len(id) != 64 {
		t.Fatalf("remove = %d, Location %q, %d Start calls", out.code, out.header.Get("Location"), len(d.starts))
	}
	if x := d.starts[0].ask; x.Do != pluginmanager.Remove || x.Target != "aiops-chatops-slack" {
		t.Errorf("remove sent %+v", x)
	}
	out = b.posts(undoAct, url.Values{"act": {id}, "once": {formOnce}}.Encode(), ours...)
	if out.code != http.StatusSeeOther || out.header.Get("Location") == activityPage+"/"+id || len(d.starts) != 2 {
		t.Fatalf("undo = %d, Location %q, %d Start calls", out.code, out.header.Get("Location"), len(d.starts))
	}
	if x := d.starts[1].ask; x.Undoes != id || x.Do != "" || x.Target != "" {
		t.Errorf("undo sent %+v", x)
	}
}

func TestARefusalOfStartDoesNotRedirect(t *testing.T) {
	s, d := withAdminActs(t, nil)
	b := signedIn(s, "root")
	d.startErr = errors.New("synthetic store failure " + hostile)
	out := b.posts(switchAct, url.Values{"row": {"till-watch"}, "on": {"yes"}, "once": {formOnce}}.Encode(), ours...)
	if out.code < 400 || out.header.Get("Location") != "" || len(d.records) != 0 || len(d.starts) != 1 {
		t.Fatalf("Start refusal = %d, Location %q, %d acts", out.code, out.header.Get("Location"), len(d.records))
	}
	has(t, "the Start refusal", out.body, true, "<h1 id=\"message\">")
	has(t, "the Start refusal", out.body, false, "synthetic store failure", turned, "<script>alert")
}

func TestAdministrationRefusesLongFormsBeforeReadingOrActing(t *testing.T) {
	s, d := withAdminActs(t, nil)
	b := signedIn(s, "root")
	for _, at := range []string{addPage, installAct, switchAct, removeAct, undoAct} {
		if out := b.posts(at, "ignored="+strings.Repeat("a", 16<<10), ours...); out.code != http.StatusRequestEntityTooLarge {
			t.Errorf("long form at %s = %d; want 413", at, out.code)
		}
	}
	if len(d.starts) != 0 || len(d.reviews) != 0 {
		t.Error("a long form reached Review or Start")
	}
}

func TestActivityPages(t *testing.T) {
	s, d := withAdminActs(t, nil)
	b := signedIn(s, "root")
	const cursor = "end of page&more"
	pages := map[string]got{"admin-activity-empty": b.do("GET", activityPage)}
	var list []pluginmanager.Act
	gitRow := func() *operations.AddedRow {
		for _, x := range d.answer.Added {
			if x.ID == "acme/till-watch" {
				return &x.Rows[0]
			}
		}
		t.Fatal("the fake does not have the Git row")
		return nil
	}()
	for i, tc := range []struct{ end, do, cause, undo string }{
		{"", pluginmanager.Install, "", ""},
		{pluginmanager.EndPassed, pluginmanager.Install, "", pluginmanager.Remove},
		{pluginmanager.EndRefused, pluginmanager.Enable, "two-people", ""},
		{pluginmanager.EndUndone, pluginmanager.Install, "denied", ""},
		{pluginmanager.EndGit, pluginmanager.Enable, "git", ""},
		{pluginmanager.EndUnknown, pluginmanager.Disable, "", ""},
		{pluginmanager.EndInterrupted, pluginmanager.Remove, "", ""},
		{pluginmanager.EndPassed, pluginmanager.Enable, "", pluginmanager.Disable},
		{pluginmanager.EndPassed, pluginmanager.Disable, "", pluginmanager.Enable},
		{pluginmanager.EndPassed, pluginmanager.Remove, "", ""},
	} {
		x := pluginmanager.Act{
			ID: fmt.Sprintf("%064x", i+1), Do: tc.do, Target: "acme/till-watch", Title: "Till watch", Version: "0.3.0",
			Spec: pluginSpec, Digest: pluginDigest, By: s.idp.server.URL + "#root", At: start.Add(-time.Minute), End: tc.end, Cause: tc.cause, Undo: tc.undo,
		}
		if tc.do == pluginmanager.Install {
			x.Stages = []pluginmanager.Stage{{Name: pluginmanager.StageAsked, At: x.At}, {Name: operations.StageFetched, At: x.At.Add(2 * time.Second)},
				{Name: operations.StageVerified, At: x.At.Add(6 * time.Second)}, {Name: operations.StageFits, At: x.At.Add(6 * time.Second)}}
		} else {
			x.Rows = []string{"till-watch"}
		}
		if tc.end == "" || tc.end == pluginmanager.EndPassed || tc.end == pluginmanager.EndUndone {
			x.Stages = append(x.Stages, pluginmanager.Stage{Name: operations.StageWritten, At: x.At.Add(7 * time.Second)}, pluginmanager.Stage{Name: operations.StageSubmitted, At: x.At.Add(8 * time.Second)})
		}
		if tc.end != "" {
			x.Ended = start
		}
		if tc.end == pluginmanager.EndPassed {
			x.Restarted = []string{"notifier"}
		}
		if tc.do == pluginmanager.Remove && tc.end == pluginmanager.EndPassed {
			x.Command = "docker stop remote-plugin-shop--till-watch"
		}
		if tc.end == pluginmanager.EndUndone {
			x.Says = "The gate refuses climate:alarms."
			x.Stages = append(x.Stages, pluginmanager.Stage{Name: operations.StageRestored, At: start})
			d.answer.Blocked = pluginAdministration().Blocked[:1]
		}
		if tc.end == pluginmanager.EndGit {
			gitRow.EnabledBy = operations.SiteLayer{Layer: operations.LayerPatch, File: "/etc/aiops/patches/tills.yaml"}
		}
		d.records[x.ID] = x
		list = append(list, x)
		out := b.do("GET", activityPage+"/"+x.ID)
		d.answer.Blocked = nil
		gitRow.EnabledBy = operations.SiteLayer{}
		if tc.end == "" {
			has(t, "while the act goes on", out.body, true, `data-watch="2"`, "Waiting until the site is steady again")
			pages["admin-act-running"] = out
		} else {
			has(t, "an act that ended", out.body, true, "How the site is now")
			has(t, "an act with steps", out.body, len(x.Stages) > 0 || x.Says != "", "What happened")
			has(t, "an act that ended", out.body, false, "data-watch=")
			has(t, "undo", out.body, tc.undo != "", `action="`+undoAct+`"`)
			pages["admin-act-"+strings.TrimPrefix(tc.do, "plugin.")+"-"+tc.end] = out
		}
		switch tc.end {
		case pluginmanager.EndGit:
			has(t, "Git decides", out.body, true, "till-watch", "/etc/aiops/patches/tills.yaml")
		case pluginmanager.EndRefused:
			has(t, "two people", out.body, true, "one person cannot switch it on here", "aiopsctl plugin enable till-watch", "Nothing was changed.")
		case pluginmanager.EndUndone:
			has(t, "blocked", out.body, true, "Climate alarms", "As it was before you asked", `action="`+switchAct+`"`)
		case pluginmanager.EndUnknown, pluginmanager.EndInterrupted:
			has(t, "the result could not be confirmed", out.body, true, "The site may be between two states")
			has(t, "the result could not be confirmed", out.body, false, `action="`+switchAct+`"`, `action="`+undoAct+`"`)
		case pluginmanager.EndPassed:
			has(t, "rows that restarted", out.body, true, "notifier")
			if x.Command != "" {
				has(t, "stop on the host", out.body, true, x.Command)
			}
		}
	}
	d.pages[""] = pluginmanager.Page{Acts: list[:6], Next: cursor}
	d.pages[cursor] = pluginmanager.Page{Acts: list[6:]}
	pages["admin-activity"] = b.do("GET", activityPage)
	older := regexp.MustCompile(`href="([^"]*)">Older</a>`).FindStringSubmatch(pages["admin-activity"].body)
	if older == nil {
		t.Fatal("activity has no link to its older records")
	}
	pages["admin-activity-older"] = b.do("GET", html.UnescapeString(older[1]))
	if !slices.Contains(d.cursors, cursor) {
		t.Error("the older link did not pass the cursor back to Acts")
	}
	adminPagesHaveLiveLinks(t, b, pages)
	if len(d.reviews) != 0 || len(d.starts) != 0 {
		t.Error("activity reached Review or Start")
	}
	goldenAdmin(s, pages)
}

func TestPluginsShowTheLastThreeActs(t *testing.T) {
	s, d := withAdminActs(t, nil)
	b := signedIn(s, "root")
	for i := range 50 {
		id := fmt.Sprintf("%064x", i+1)
		x := pluginmanager.Act{ID: id, Do: pluginmanager.Remove, Title: fmt.Sprintf("Test artifact %02d", i+1), At: start.Add(-time.Duration(i) * time.Minute), End: pluginmanager.EndPassed, Ended: start}
		p := d.pages[""]
		p.Acts = append(p.Acts, x)
		d.pages[""] = p
	}
	all, recent := b.do("GET", activityPage), b.do("GET", adminPlugins)
	for i := range 50 {
		name := fmt.Sprintf("Test artifact %02d", i+1)
		has(t, "activity", all.body, true, name)
		has(t, "last changes", recent.body, i < 3, name)
	}
	has(t, "last changes", recent.body, true, "Last changes", `href="`+activityPage+`"`)
}

func TestTheReviewAndActShowPublisherAndErrorWordsAsText(t *testing.T) {
	s, d := withAdminActs(t, nil)
	b := signedIn(s, "root")
	d.review.Added.Description = "description-" + hostile
	d.review.Added.Source = "https://maker.example/" + hostile
	read := b.posts(addPage, url.Values{"spec": {pluginSpec}}.Encode(), ours...)
	d.review.Stops = []operations.Stop{{Cause: operations.StopGate, Reason: "reason-" + hostile}}
	stopped := b.posts(addPage, url.Values{"spec": {pluginSpec}}.Encode(), ours...)
	id := strings.Repeat("a", 64)
	d.records[id] = pluginmanager.Act{ID: id, Do: pluginmanager.Install, Target: d.review.ID, End: pluginmanager.EndUndone, Says: "error-" + hostile}
	act := b.do("GET", activityPage+"/"+id)
	for _, tc := range []struct {
		out   got
		words []string
	}{{read, []string{"description-", "https://maker.example/"}}, {stopped, []string{"reason-"}}, {act, []string{"error-"}}} {
		if tc.out.code != http.StatusOK || strings.Count(tc.out.body, "<script") != 1 {
			t.Errorf("page with text %q = %d with %d scripts", tc.words, tc.out.code, strings.Count(tc.out.body, "<script"))
		}
		for _, text := range tc.words {
			has(t, "the text", plainHTML(tc.out.body), true, text+`<script>alert(1)</script>"'�`)
		}
		has(t, "the text", tc.out.body, false, turned, "<script>alert", `href="https://maker.example/`, "ZgotmplZ")
	}
	has(t, "the error", act.body, true, "<details>")
}

func TestAnUntrustedReviewShowsNoArtifactText(t *testing.T) {
	s, d := withAdminActs(t, nil)
	b := signedIn(s, "root")
	const text = "untrusted marker"
	d.review.Version, d.review.Pattern, d.review.Index, d.review.Others = text, text, text, []string{text}
	d.review.Added.Title, d.review.Added.Description, d.review.Added.Source = text, text, text
	d.review.Added.Registers, d.review.Added.Network = []string{text}, []string{text}
	d.review.Stops = []operations.Stop{{Cause: operations.StopUntrusted, Reason: text}, {Cause: operations.StopGate, Reason: text}}
	d.review.DistLines = []string{text}
	out := b.posts(addPage, url.Values{"spec": {pluginSpec}}.Encode(), ours...)
	if out.code != http.StatusOK {
		t.Fatalf("review of an untrusted artifact = %d; want 200", out.code)
	}
	has(t, "an untrusted review", plainHTML(out.body), true, d.review.ID, d.review.Digest, d.review.Key, "trust.yaml")
	has(t, "an untrusted review", out.body, false, text, "What the publisher says", "What it may do", "Your decision", `action="`+installAct+`"`)
}

func TestTheActivityPagesShowOnlyTheirAllowlistedFields(t *testing.T) {
	s, d := withAdminActs(t, nil)
	b := signedIn(s, "root")
	var x pluginmanager.Act
	fill(reflect.ValueOf(&x).Elem(), "Act")
	x.ID, x.Do, x.End = strings.Repeat("a", 64), pluginmanager.Enable, pluginmanager.EndPassed
	d.records[x.ID] = x
	d.pages[""] = pluginmanager.Page{Acts: []pluginmanager.Act{x}}
	assertAdminFields(t, []string{b.do("GET", activityPage).body, b.do("GET", activityPage+"/"+x.ID).body}, []string{
		"zzAct.By", "zzAct.Command", "zzAct.Fields", "zzAct.Restarted", "zzAct.Rows", "zzAct.Says", "zzAct.Target", "zzAct.Title", "zzAct.Version",
	})
}

func TestTheReviewShowsOnlyItsAllowlistedFields(t *testing.T) {
	s, d := withAdminActs(t, nil)
	b := signedIn(s, "root")
	fill(reflect.ValueOf(&d.review).Elem(), "Review")
	stop := d.review.Stops[0]
	d.review.Added.Bundle, d.review.Stops = false, nil
	post := func() string {
		t.Helper()
		out := b.posts(addPage, url.Values{"spec": {pluginSpec}}.Encode(), ours...)
		if out.code != http.StatusOK {
			t.Fatalf("review = %d; want 200", out.code)
		}
		return out.body
	}
	read := post()
	stop.Cause = operations.StopRebuild
	d.review.Stops = []operations.Stop{stop}
	assertAdminFields(t, []string{read, post()}, []string{
		"zzReview.ID", "zzReview.Version", "zzReview.Digest", "zzReview.Key", "zzReview.Pattern", "zzReview.Index", "zzReview.Others",
		"zzReview.Added.Title", "zzReview.Added.Version", "zzReview.Added.Description", "zzReview.Added.Publisher", "zzReview.Added.Source",
		"zzReview.Added.Support", "zzReview.Added.Registers", "zzReview.Added.Network", "zzReview.Added.License", "zzReview.Added.Rows.Secrets",
		"zzReview.DistLines", "zzReview.Stops.Reason",
	})
}

func assertAdminFields(t *testing.T, pages, want []string) {
	t.Helper()
	var seen []string
	marker := regexp.MustCompile(`zz[A-Za-z]+(\.[A-Za-z]+)*`)
	for _, page := range pages {
		// A fingerprint is in groups but is one field.
		seen = append(seen, marker.FindAllString(strings.ReplaceAll(page, "</span><span>", ""), -1)...)
	}
	slices.Sort(seen)
	seen = slices.Compact(seen)
	slices.Sort(want)
	if !slices.Equal(seen, want) {
		t.Errorf("administration shows\n%s\nwant\n%s", strings.Join(seen, "\n"), strings.Join(want, "\n"))
	}
}

func adminPagesHaveLiveLinks(t *testing.T, b *browser, pages map[string]got) {
	t.Helper()
	links := regexp.MustCompile(`<a\b[^>]*\bhref="([^"]*)"`)
	sections := regexp.MustCompile(`<section\b[^>]*>`)
	checked := map[string]bool{}
	for name, out := range pages {
		if strings.Count(out.body, "<h1>") != 1 {
			t.Errorf("%s does not have one main heading", name)
		}
		for _, section := range sections.FindAllString(out.body, -1) {
			has(t, name, section, true, `aria-labelledby="`)
		}
		for _, item := range links.FindAllStringSubmatch(out.body, -1) {
			path := html.UnescapeString(item[1])
			if path == "" || path == "#main" || path == "https://github.com/mutex-solutions/aiops-platform/blob/main/docs/plugins/write-and-publish.md" || checked[path] {
				continue
			}
			if !strings.HasPrefix(path, "/ui/") {
				t.Errorf("%s links outside the pages: %s", name, path)
				continue
			}
			checked[path] = true
			to := b.do("GET", path)
			if to.code == http.StatusSeeOther && strings.HasPrefix(to.header.Get("Location"), "/ui/") {
				to = b.do("GET", to.header.Get("Location"))
			}
			if to.code != http.StatusOK {
				t.Errorf("%s links to %s, which ends at %d", name, path, to.code)
			}
		}
	}
}

// The forms of these tests need no fresh sign-in, for the tests of sure hold that one. Here: each route has it.
func TestEveryActAsksForAFreshSignIn(t *testing.T) {
	d := &adminActsSource{records: map[string]pluginmanager.Act{}}
	s := adminSite(t, siteOptions{config: map[string]any{"administration": true}}, nil, d.plugin())
	b := signedIn(s, "root")
	for _, page := range []string{addPage, installAct, switchAct, removeAct, undoAct} {
		out := b.posts(page, url.Values{"spec": {pluginSpec}, "digest": {pluginDigest}, "read": {"yes"}, "row": {"till-watch"}, "on": {"yes"},
			"id": {"acme/runbooks"}, "act": {strings.Repeat("a", 64)}, "once": {formOnce}}.Encode(), ours...)
		if to := out.header.Get("Location"); out.code != http.StatusSeeOther || !strings.HasPrefix(to, s.idp.server.URL) || !strings.Contains(to, "prompt=login") {
			t.Errorf("%s = %d, Location %q; want the issuer", page, out.code, to)
		}
	}
	if len(d.starts)+len(d.reviews) != 0 {
		t.Error("an act went on without the sign-in")
	}
}

// An index that lists the artifact of an address did not resolve it, and the library refuses the two together.
func TestAnInstallNamesTheIndexOfANameAlone(t *testing.T) {
	s, d := withAdminActs(t, nil)
	b := signedIn(s, "root")
	d.review.Index = "project"
	for spec, want := range map[string]string{pluginSpec: "", "acme/till-watch@0.3.0": "project"} {
		out := b.posts(addPage, url.Values{"spec": {spec}}.Encode(), ours...)
		has(t, spec, out.body, true, `<input type="hidden" name="index" value="`+want+`">`, "<dt>Listed by</dt>")
	}
}
