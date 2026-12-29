// SPDX-License-Identifier: Apache-2.0

package web_test

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// book keeps what the definitions were asked to do, in the order of the calls, and refuses with no.
type book struct {
	did []string
	no  error
}

func (b *book) write(ctx context.Context, by identities.Caller, words ...string) error {
	h, _ := tenants.FromContext(ctx)
	if by.Tenant() != h.Tenant() || by.Subject() == "" {
		return errors.New("the caller is not of the tenant of the call")
	}
	if h.Tenant() != "acme" {
		return incidents.ErrNotFound
	}
	if b.no != nil {
		return b.no
	}
	_, who, _ := strings.Cut(by.Subject(), "#")
	b.did = append(b.did, strings.Join(append([]string{h.Tenant(), who}, words...), " "))
	return nil
}

func (c *cases) Investigate(ctx context.Context, by identities.Caller, id string) (incidents.Run, error) {
	return incidents.Run{}, c.write(ctx, by, "investigates", id)
}

func (c *cases) Close(ctx context.Context, by identities.Caller, id, fix string) error {
	return errors.Join(incidents.CheckNote(fix), c.write(ctx, by, "resolves", id, fix))
}

func (c *cases) Merge(ctx context.Context, by identities.Caller, id, into string) error {
	return c.write(ctx, by, "merges", id, into)
}

func (c *cases) Rate(ctx context.Context, by identities.Caller, id string, f incidents.Feedback) error {
	if err := f.Check(); err != nil {
		return err
	}
	return c.write(ctx, by, "rates", id, string(f.Rating), f.Fix)
}

func (r *rota) Ack(ctx context.Context, by identities.Caller, via oncallproviders.Via, incident string) error {
	return r.write(ctx, by, "acks", incident, string(via))
}

// acted is seeded with another open incident, i-3.
func acted(s *site, text string) {
	seeded(s, text)
	s.cases.records = append(s.cases.records, incidents.Record{Incident: incidents.Incident{ID: "i-3"}, State: incidents.Open, Title: "Search is slow", Priority: "P2", Total: 1, Firing: 1, Opened: start.Add(-time.Hour)})
}

type aWrite struct {
	path string
	form url.Values
	did  string // after the tenant and the person
	to   string
}

func theWrites() []aWrite {
	const at = "/ui/incidents/i-1"
	return []aWrite{
		{at + "/ack", nil, "acks i-1 api", at},
		{at + "/ack", url.Values{"from": {"now"}}, "acks i-1 api", "/ui/now"},
		{at + "/investigate", nil, "investigates i-1", at},
		{at + "/resolve", nil, "resolves i-1 ", at},
		{at + "/resolve", url.Values{"fix": {" the pool\r\nof orders "}}, "resolves i-1 the pool\nof orders", at},
		{at + "/merge", url.Values{"into": {"i-3"}}, "merges i-1 i-3", "/ui/incidents/i-3"},
		{at + "/feedback", url.Values{"rating": {"helpful"}}, "rates i-1 helpful ", at},
		{at + "/feedback", url.Values{"rating": {"wrong"}, "fix": {"the cache"}}, "rates i-1 wrong the cache", at},
	}
}

func TestEachWriteIsTheCallOfItsAPIRoute(t *testing.T) {
	s := around(t, true)
	acted(s, "")
	s.bind("olga", tenants.Operator)
	b := signedIn(s, "olga")
	for _, w := range theWrites() {
		s.book.did = nil
		out := b.posts(w.path, w.form.Encode(), ours...)
		if out.code != 303 || out.header.Get("Location") != w.to || !slices.Equal(s.book.did, []string{"acme olga " + w.did}) {
			t.Errorf("%s %v = %d to %q, and did %q; want 303 to %q and %q", w.path, w.form, out.code, out.header.Get("Location"), s.book.did, w.to, w.did)
		}
		// A GET of the same path does nothing.
		s.book.did = nil
		if b.do("GET", w.path); len(s.book.did) != 0 {
			t.Errorf("GET %s did %q", w.path, s.book.did)
		}
	}
}

// Whoever may not act, and a request that no page of this site sent, reaches no definition.
func TestWhoMayWrite(t *testing.T) {
	s := around(t, true)
	acted(s, "")
	s.bind("olga", tenants.Operator)
	for who, role := range map[string]tenants.Role{"viewer": tenants.Viewer, "approver": tenants.Approver, "admin": tenants.TenantAdmin} {
		s.bind(who, role)
	}
	olga := signedIn(s, "olga")
	for _, w := range theWrites() {
		for _, who := range []string{"viewer", "approver", "admin", "nobody"} {
			if out := signedIn(s, who).posts(w.path, w.form.Encode(), ours...); out.code != 303 || !strings.HasPrefix(out.header.Get("Location"), "/ui/?code=403") {
				t.Errorf("%s on %s = %d %q", who, w.path, out.code, out.header.Get("Location"))
			}
		}
		if out := s.browser().posts(w.path, w.form.Encode(), ours...); out.code != 303 || out.header.Get("Location") != "/ui/?code=401" {
			t.Errorf("a stranger on %s = %d %q", w.path, out.code, out.header.Get("Location"))
		}
		for _, h := range [][]string{{}, {"Origin", "null"}, {"Origin", "https://example.com"}, {"Sec-Fetch-Site", "same-origin"}, {"Origin", siteURL, "Sec-Fetch-Site", "cross-site"}, {"Origin", siteURL, "Sec-Fetch-Site", "same-site"}} {
			if out := olga.posts(w.path, w.form.Encode(), h...); out.code != 403 || !strings.Contains(out.body, "did not come from a page of this site") {
				t.Errorf("%s with %q = %d", w.path, h, out.code)
			}
		}
	}
	if len(s.book.did) != 0 {
		t.Errorf("the definitions were asked for %q", s.book.did)
	}
	// Where such a write lands says that nothing was done, and promises no way back.
	for code, b := range map[string]*browser{"401": s.browser(), "403": signedIn(s, "viewer")} {
		out := b.do("GET", "/ui/?code="+code)
		has(t, "the landing of a write, "+code, out.body, true, "nothing was done")
		has(t, "the landing of a write, "+code, out.body, false, "come back")
	}
}

// An operator of one tenant does nothing to the incidents of another, and is told no more than that there is none.
func TestAWriteForAnotherTenant(t *testing.T) {
	s := around(t, true)
	acted(s, "")
	b := s.of("globex", "gina", tenants.Operator)
	for _, w := range theWrites() {
		out := b.posts(w.path, w.form.Encode(), ours...)
		if out.code != 404 {
			t.Errorf("%s = %d %s", w.path, out.code, out.header.Get("Location"))
		}
		has(t, w.path, out.body, false, "Checkout is failing", "Search is slow")
	}
	if out := b.do("GET", "/ui/incidents/i-1/merge?into=i-3"); out.code != 404 {
		t.Errorf("the page before a merge = %d", out.code)
	}
	if len(s.book.did) != 0 {
		t.Errorf("the definitions did %q", s.book.did)
	}
}

func TestAWriteThatIsRefused(t *testing.T) {
	s := around(t, true)
	acted(s, "")
	s.bind("olga", tenants.Operator)
	b := signedIn(s, "olga")
	const at = "/ui/incidents/i-1"
	typed := url.Values{"rating": {"wrong"}, "fix": {"it was the cache " + hostile}}
	for name, c := range map[string]struct {
		no   error
		path string
		form url.Values
		code int
		says string
	}{
		"another state":        {incidents.ErrState, at + "/feedback", typed, 409, "not in a state for this any more"},
		"purged":               {incidents.ErrNotFound, at + "/feedback", typed, 404, "There is no such incident"},
		"no page":              {oncallproviders.ErrNoPage, at + "/ack", nil, 404, "No page is open"},
		"another tenant's":     {oncallproviders.ErrCaller, at + "/ack", nil, 403, "You cannot act"},
		"a store that is down": {errors.New("synthetic: the store is down"), at + "/feedback", typed, 503, "nobody knows whether it was done"},
		"no id":                {nil, "/ui/incidents/no%00such/ack", nil, 404, "There is no such incident"},
		"into no id":           {nil, at + "/merge", url.Values{"into": {"no\x00such"}}, 404, "not open"},
		"into nothing":         {nil, at + "/merge", nil, 404, "not open"},
		"a rating of no list":  {nil, at + "/feedback", url.Values{"rating": {"fine"}}, 400, "cannot be taken"},
		"no rating":            {nil, at + "/feedback", nil, 400, "cannot be taken"},
		"a long text":          {nil, at + "/feedback", url.Values{"rating": {"wrong"}, "fix": {strings.Repeat("x", incidents.MaxNote+1)}}, 400, "cannot be taken"},
		"as long as the field": {nil, at + "/feedback", url.Values{"rating": {"wrong"}, "fix": {strings.Repeat("\u1ed9", incidents.MaxNote)}}, 400, "\u1ed9\u1ed9\u1ed9"}, // three bytes each: given back
		"a body with no end":   {nil, at + "/feedback", url.Values{"rating": {"wrong"}, "fix": {strings.Repeat("x", 11*incidents.MaxNote)}}, 413, "too long"},
	} {
		s.book.no, s.book.did = c.no, nil
		out := b.posts(c.path, c.form.Encode(), ours...)
		if out.code != c.code || len(s.book.did) != 0 {
			t.Errorf("%s = %d and did %q; want %d and nothing", name, out.code, s.book.did, c.code)
		}
		has(t, name, out.body, true, c.says, "Not done")
		has(t, name, out.body, false, "synthetic", "<script>alert", turned, "incidents:")
		has(t, name, out.body, false, "not kept") // after a store that did not answer nobody knows
		if c.form.Get("fix") == typed.Get("fix") {
			has(t, name, out.body, true, "it was the cache &lt;script&gt;") // what the person typed is not lost
		}
	}
}

// It names the other incident and what becomes of a change that waits, and does nothing.
func TestThePageBeforeAMerge(t *testing.T) {
	s := around(t, true)
	acted(s, hostile)
	s.bind("olga", tenants.Operator)
	s.bind("viewer", tenants.Viewer)
	b := signedIn(s, "olga")
	const at = "/ui/incidents/i-1/merge"

	out := b.do("GET", at).body
	has(t, "the choice", out, true, `href="/ui/incidents/i-1/merge?into=i-3"`, "Nothing is merged before", "&lt;script&gt;")
	has(t, "the choice", out, false, "into=i-1", "into=i-2", `method="post" action="/ui/incidents/`, "<script>alert", turned)

	out = b.do("GET", at+"?into=i-3").body
	has(t, "the merge", out, true, "Search is slow", "it is taken back", "An on-call page of the one that ends is closed", "rollback", `name="into" value="i-3"`, "takes the higher priority", "sam")
	has(t, "the merge", out, false, "<script>alert", turned)
	s.cases.records[0].State = incidents.Open
	has(t, "with no change that waits", b.do("GET", at+"?into=i-3").body, false, "it is taken back.</strong>")

	for _, into := range []string{"i-1", "i-2", "none", "no%00such"} { // itself, one that has ended, and none
		out = b.do("GET", at+"?into="+into).body
		has(t, into, out, true, "That is no other open incident")
		has(t, into, out, false, `name="into" value=`)
	}
	s.cases.records[0].State = incidents.Remediating
	has(t, "while a change is written", b.do("GET", at+"?into=i-3").body, true, "cannot be merged")

	out = signedIn(s, "viewer").do("GET", at+"?into=i-3").body
	has(t, "a viewer", out, true, "This is for the role operator.")
	has(t, "a viewer", out, false, `name="into" value=`)
	if got := b.do("GET", "/ui/incidents/none/merge"); got.code != 404 {
		t.Errorf("no incident = %d", got.code)
	}

	// A list that is cut offers to name another one.
	s.cases.records[0].State = incidents.Open
	for range 60 {
		s.cases.records = append(s.cases.records, s.cases.records[2])
	}
	has(t, "a cut list", b.do("GET", at).body, true, "The list is cut", `<input name="into"`)
	s.cases.fail = errors.New("synthetic: the store is down")
	if got := b.do("GET", at); got.code != 503 || strings.Contains(got.body, "synthetic") {
		t.Errorf("a stopped service = %d", got.code)
	}
	if len(s.book.did) != 0 {
		t.Errorf("the pages did %q", s.book.did)
	}
}

// A page offers what the incident admits as it stands, and says who may where the person may not.
func TestWhatAPersonCanDo(t *testing.T) {
	s := around(t, true)
	acted(s, "")
	s.bind("olga", tenants.Operator)
	s.bind("viewer", tenants.Viewer)
	b := signedIn(s, "olga")
	rec := &s.cases.records[0]
	const ack, ask, merge, resolve, right = `/ui/incidents/i-1/ack"`, `/ui/incidents/i-1/investigate"`, `/ui/incidents/i-1/merge"`, `/ui/incidents/i-1/resolve"`, `/ui/incidents/i-1/feedback"`
	check := func(name string, want ...string) string {
		t.Helper()
		out := b.do("GET", "/ui/incidents/i-1").body
		for _, x := range []string{ack, ask, merge, resolve, right} {
			has(t, name, out, slices.Contains(want, x), x)
		}
		return out
	}
	runs := rec.Runs
	has(t, "a change waits", check("a change waits", ack, merge, resolve, right), true, "It is not taken back by this", "Alerts still fire")
	rec.State = incidents.Open
	check("a run goes on", ack, merge, resolve, right)
	rec.Runs = runs[1:]
	has(t, "open", check("open", ack, ask, merge, resolve, right), true, "Investigate again")
	rec.Runs = nil
	has(t, "never investigated", check("never investigated", ack, ask, merge, resolve), true, "Investigate now")
	rec.Runs = runs[1:]
	for _, state := range []incidents.State{incidents.Remediating, incidents.Verifying} {
		rec.State = state
		has(t, string(state), check(string(state), ack, right), true, "A change is under way.")
	}
	rec.State = incidents.Escalated
	has(t, "escalated", check("escalated", ack, merge, resolve, right), true, "handed to a person")
	s.rota.pages[0].Status = oncallproviders.Failed
	rec.State = incidents.Resolved
	rec.Feedback = []incidents.Feedback{{By: s.idp.server.URL + "#kim", At: start, Rating: incidents.Wrong, Fix: "the cache " + hostile}, {By: "https://other.example.com#lee", At: start, Fix: "nothing"}}
	out := check("resolved", right)
	has(t, "resolved", out, true, "The incident has ended.", "<strong>kim</strong> says that it was wrong", "the cache &lt;script&gt;", "<strong>https://other.example.com#lee</strong></p>")
	has(t, "resolved", out, false, "<script>alert", turned)

	rec.State, s.rota.pages[0].Status = incidents.Open, oncallproviders.Sent
	viewer := signedIn(s, "viewer")
	for _, page := range []string{"/ui/incidents/i-1", "/ui/now"} {
		out := viewer.do("GET", page).body
		has(t, "a viewer on "+page, out, true, "You cannot acknowledge", "This is for the role operator.")
		has(t, "a viewer on "+page, out, false, ack, ask, merge, resolve, right)
	}
	has(t, "now", b.do("GET", "/ui/now").body, true, ack, `name="from" value="now"`)
	s.rota.pages[0].Status = oncallproviders.Failed
	has(t, "now with a page that failed", b.do("GET", "/ui/now").body, false, ack)
}

func TestPagesOfActs(t *testing.T) {
	s := around(t, true)
	acted(s, "")
	s.bind("alice", tenants.Operator)
	b := signedIn(s, "alice")
	pages := map[string]got{"merge": b.do("GET", "/ui/incidents/i-1/merge?into=i-3"), "merge-choice": b.do("GET", "/ui/incidents/i-1/merge"), "now-operator": b.do("GET", "/ui/now")}
	s.cases.records[0].State, s.cases.records[0].Runs = incidents.Open, s.cases.records[0].Runs[1:]
	s.cases.records[0].Feedback = []incidents.Feedback{{By: s.idp.server.URL + "#kim", At: start, Rating: incidents.Helpful}}
	pages["incident-operator"] = b.do("GET", "/ui/incidents/i-1")
	s.golden(pages)
}
