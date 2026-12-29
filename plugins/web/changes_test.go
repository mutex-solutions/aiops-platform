// SPDX-License-Identifier: Apache-2.0

package web_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// List is that of the ledger of a real provider, the newest first, without its order by id.
func (l *ledger) List(ctx context.Context, f changes.Filter) (out []changes.Change, _ error) {
	all := append([]changes.Change{l.change}, l.more...)
	if f.After != "" {
		i := slices.IndexFunc(all, func(c changes.Change) bool { return c.ID == f.After })
		if i < 0 {
			return nil, changes.ErrUnknown
		}
		all = all[i+1:]
	}
	for _, c := range all {
		if ofAcme(ctx) && c.ID != "" && (len(f.States) == 0 || slices.Contains(f.States, c.State)) && (f.RollbackOf == "" || c.Plan.RollbackOf == f.RollbackOf) && (f.Limit == 0 || len(out) < f.Limit) {
			out = append(out, c)
		}
	}
	return out, l.fail
}

func target(t testing.TB) entity.Ref {
	t.Helper()
	ref, err := entity.New(entity.Workload, "eu-1", "shop", "Deployment", "checkout")
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// rollout is a plan as an executor makes one, with text in each place that is not a name.
func rollout(t testing.TB, text string) changes.Plan {
	t.Helper()
	params, err := json.Marshal(map[string]string{"why": "it hangs" + text})
	if err != nil {
		t.Fatal(err)
	}
	found, err := json.Marshal(map[string]string{"uid": "u-1", "note": "found" + text})
	if err != nil {
		t.Fatal(err)
	}
	return changes.Plan{Executor: "kubernetes", Action: "scale", Target: target(t), Params: params, Resolved: found, Tier: 1, Rollback: "scale back" + text, Window: 10 * time.Minute}
}

// changed has one change that waits, as seeded has the rest.
func changed(s *site, text string) {
	s.Helper()
	seeded(s, text)
	at := start.Add(-4 * time.Minute)
	s.ledger.change = changes.Change{ID: "c-1", State: changes.PendingApproval, Requester: s.idp.server.URL + "#sam", Tier: 1, Created: at, Updated: at, Plan: rollout(s.T, text)}
}

func TestChangePages(t *testing.T) {
	s := around(t, true)
	changed(s, "")
	s.bind("alice", tenants.Approver)
	b := signedIn(s, "alice")
	s.golden(map[string]got{"changes": b.do("GET", "/ui/changes"), "change": b.do("GET", "/ui/changes/c-1"), "change-reported": b.do("GET", "/ui/changes/ext-1234")})
}

func TestWhoReadsAChange(t *testing.T) {
	s := around(t, true)
	changed(s, "")
	for who, role := range map[string]tenants.Role{"viewer": tenants.Viewer, "operator": tenants.Operator, "approver": tenants.Approver} {
		s.bind(who, role)
		b := signedIn(s, who)
		has(t, who, b.do("GET", "/ui/changes").body, true, `href="/ui/changes/c-1"`, "Waits for an approval")
		out := b.do("GET", "/ui/changes/c-1").body
		has(t, who, out, true, "Cluster eu-1, namespace shop, deployment checkout", "scale back", "Checkout is failing", "Payments fail")
		has(t, who, out, role != tenants.Approver, "Its ticket: This is for the roles approver, tenant-admin.")
		has(t, who, b.do("GET", "/ui/now").body, true, `href="/ui/changes"`)
	}
	s.bind("admin", tenants.TenantAdmin)
	for _, who := range []string{"admin", "nobody"} {
		b := signedIn(s, who)
		for _, page := range []string{"/ui/changes", "/ui/changes/c-1", "/ui/changes/ext-1234"} {
			if out := b.do("GET", page); out.code != 303 || !strings.HasPrefix(out.header.Get("Location"), "/ui/?code=403") {
				t.Errorf("%s on %s = %d %q", who, page, out.code, out.header.Get("Location"))
			}
		}
	}
	eve := s.of("globex", "eve", tenants.Approver)
	for _, id := range []string{"c-1", "ext-1234"} {
		if out := eve.do("GET", "/ui/changes/"+id); out.code != 404 || !strings.Contains(out.body, "There is no such change.") {
			t.Errorf("change %s of another tenant = %d", id, out.code)
		}
	}
	has(t, "the list of another tenant", eve.do("GET", "/ui/changes").body, true, "Nobody has asked for a change.")
}

func setSuspect(t *testing.T, run *incidents.Run, id string, listed bool) {
	t.Helper()
	var rca incidents.RCA
	if err := json.Unmarshal(run.RCA, &rca); err != nil {
		t.Fatal(err)
	}
	rca.SuspectChangeID, rca.SuspectListed = id, listed
	raw, err := json.Marshal(rca)
	if err != nil {
		t.Fatal(err)
	}
	run.RCA = raw
}

func TestAnIncidentShowsOnlyItsListedSuspect(t *testing.T) {
	s := around(t, true)
	changed(s, "")
	s.bind("alice", tenants.Viewer)
	b := signedIn(s, "alice")
	page := func() string {
		out := b.do("GET", "/ui/incidents/i-1")
		if out.code != 200 {
			t.Fatalf("the incident = %d %s", out.code, out.body)
		}
		return out.body
	}
	const title = `id="suspect">Suspect change`
	out := page()
	has(t, "a reported suspect", out, true, title, `<a href="/ui/changes/ext-1234">checkout at the revision r-42: Sync finished</a>`,
		"<dt>Source</dt><dd>argo-cd</dd>", "<dt>Outcome</dt><dd>synced</dd>", "Cluster eu-1, namespace shop", "namespace:eu-1/shop", "workload:eu-1/shop/Deployment/checkout", "29 Dec, 02:58 UTC")
	if n, change := strings.Count(out, "<dt>Target</dt>"), strings.Index(out, `id="change">Change`); n != 2 || change < 0 || strings.Index(out, title) < change {
		t.Errorf("the suspect panel follows Change and has two targets; got %d targets", n)
	}

	run := &s.cases.records[0].Runs[1]
	setSuspect(t, run, "ext-1234", false)
	has(t, "an unlisted suspect", page(), false, title, "ext-1234")
	other := s.ledger.change
	other.ID, other.State = "c-2", changes.Approved
	s.ledger.more = []changes.Change{other}
	setSuspect(t, run, "c-2", true)
	has(t, "a requested suspect", page(), true, title, `<a href="/ui/changes/c-2">scale on Cluster eu-1, namespace shop, deployment checkout</a>`, "Approved, and not written yet")

	setSuspect(t, run, "c-1", true)
	out = page()
	has(t, "the same change", out, true, `id="change">Change`, "The agent suspects this change.")
	has(t, "the same change", out, false, title)
	if n := strings.Count(out, `href="/ui/changes/c-1"`); n != 1 {
		t.Errorf("the same change has %d links; want one", n)
	}
}

func TestAnUnreadableSuspectDoesNotStopAnIncident(t *testing.T) {
	for _, tc := range []struct {
		name      string
		noChanges bool
		err       error
	}{
		{name: "not there"},
		{name: "no ledger", noChanges: true},
		{name: "the report cannot be read", err: errors.New("synthetic")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := aroundWith(t, true, siteOptions{noChanges: tc.noChanges})
			seeded(s, "")
			s.ledger.toldFail = tc.err
			setSuspect(t, &s.cases.records[0].Runs[1], "ext-missing", true)
			s.bind("alice", tenants.Viewer)
			b := signedIn(s, "alice")
			out := b.do("GET", "/ui/incidents/i-1")
			if out.code != 200 {
				t.Fatalf("the incident = %d %s", out.code, out.body)
			}
			why := "The service that keeps changes does not answer."
			if tc.err == nil && !tc.noChanges {
				why = "The ledger of changes has no entry of this id."
			}
			has(t, tc.name, out.body, true, "Suspect change", "<code>ext-missing</code>", why)
			has(t, tc.name, out.body, false, "synthetic", `href="/ui/changes/ext-missing"`)
			if tc.err != nil {
				out = b.do("GET", "/ui/changes/ext-missing")
				if out.code != 503 || strings.Contains(out.body, "synthetic") {
					t.Errorf("a report that cannot be read = %d %s", out.code, out.body)
				}
			} else if !tc.noChanges {
				out = b.do("GET", "/ui/changes/ext-missing")
				if out.code != 404 || !strings.Contains(out.body, "There is no such change.") {
					t.Errorf("an unknown change = %d %s", out.code, out.body)
				}
			}
		})
	}
}

func TestAReportedChangeIsNotInTheList(t *testing.T) {
	s := around(t, true)
	changed(s, "")
	s.bind("alice", tenants.Viewer)
	b := signedIn(s, "alice")
	out := b.do("GET", "/ui/changes").body
	has(t, "the list", out, true, "This list shows only changes asked for here.", `href="/ui/changes/c-1"`)
	has(t, "the list", out, false, "ext-1234", "Sync finished")

	const path = "/ui/changes/ext-1234"
	report := b.do("GET", path)
	if report.code != 200 {
		t.Fatalf("the reported change = %d %s", report.code, report.body)
	}
	has(t, path, report.body, true, "<h1>checkout at the revision r-42: Sync finished</h1>", "<dt>Who</dt><dd>A controller or pipeline of the site</dd>",
		"<code>ext-1234</code>", "It was neither asked for nor approved here.")
	has(t, path, report.body, false, `id="why"`, "The plan")
	s.ledger.reported.Actor = changes.Unknown
	has(t, path, b.do("GET", path).body, true, "<dt>Who</dt><dd>Not known</dd>")
	s.ledger.fail = errors.New("synthetic")
	if out := b.do("GET", path); out.code != 503 {
		t.Errorf("a failed read is not an unknown ID: %d", out.code)
	}
}

func TestReportedChangeTextIsEscapedAndKeptOnOneLine(t *testing.T) {
	s := around(t, true)
	changed(s, "")
	ref, err := entity.New(entity.Cluster, "shop\r\n<img>")
	if err != nil {
		t.Fatal(err)
	}
	c := &s.ledger.reported
	c.Summary, c.Source, c.Outcome = "summary\r\n"+hostile, "source\r\n"+hostile, "outcome\r\n"+hostile
	c.Actor, c.Targets = changes.ActorKind("actor\r\n"+hostile), []entity.Ref{ref}
	s.bind("alice", tenants.Viewer)
	b := signedIn(s, "alice")
	for _, path := range []string{"/ui/incidents/i-1", "/ui/changes/ext-1234"} {
		out := b.do("GET", path)
		if out.code != 200 {
			t.Fatalf("%s = %d %s", path, out.code, out.body)
		}
		has(t, path, out.body, true, "summary &lt;script&gt;", "source &lt;script&gt;", "outcome &lt;script&gt;", "Cluster shop &lt;img&gt;", ref.String())
		has(t, path, out.body, false, "<script>alert", "<img>", "actor", "\r", "summary\n", "source\n", "outcome\n", turned)
	}
	setSuspect(t, &s.cases.records[0].Runs[1], "lost\r\n<img>", true)
	out := b.do("GET", "/ui/incidents/i-1").body
	has(t, "the unreadable ID", out, true, "<code>lost &lt;img&gt;</code>")
	has(t, "the unreadable ID", out, false, "<img>", "lost\n")
}

// Written is not solved, and what nobody knows is said so.
func TestAChangeSaysHowItStands(t *testing.T) {
	s := around(t, true)
	changed(s, "")
	s.bind("alice", tenants.Viewer)
	b := signedIn(s, "alice")
	done := &changes.Receipt{Ref: "revision 43", Detail: "three replicas"}
	for _, c := range []struct {
		state   changes.State
		verdict changes.Verdict
		reason  string
		receipt *changes.Receipt
		says    []string
	}{
		{changes.PendingApproval, "", "the plan is not the approved one any more", nil, []string{"Waits for an approval", "the plan is not the approved one any more", "Nothing is written yet", "There is none."}},
		{changes.Approved, "", "", nil, []string{"Approved, and not written yet"}},
		{changes.Applying, "", "", nil, []string{"Is being written now", "The write is under way."}},
		{changes.Verifying, "", "", done, []string{"Written, and the checks run", "nobody knows", "revision 43", "three replicas"}},
		{changes.Completed, changes.VerdictCleared, "", done, []string{"Written, and the problem is gone"}},
		{changes.Completed, changes.VerdictStillPresent, "", done, []string{"Written, and the problem is still there", "is still there too"}},
		{changes.Failed, changes.VerdictFailed, "", done, []string{"The target does not show the write."}},
		{changes.Failed, "", "no room", nil, []string{"no room", "A part of the write may be on the target"}},
		{changes.Uncertain, changes.VerdictUncertain, changes.ExecutorLost, nil, []string{"a person has to look", "Nobody knows whether it was written", "Nothing was checked.", "Nothing is rolled back"}},
		{changes.Uncertain, changes.VerdictUncertain, changes.Unreadable, done, []string{"The checks could not read the target.", "The checks cannot tell what became of the write"}},
		{changes.Denied, "", "", nil, []string{"Denied, and not written", "nothing to check"}},
		{changes.Expired, "", "", nil, []string{"Not approved in time, and not written"}},
		{"lost", "", "", nil, []string{"lost"}},
	} {
		x := &s.ledger.change
		x.State, x.Verdict, x.Reason, x.Receipt = c.state, c.verdict, c.reason, c.receipt
		out := b.do("GET", "/ui/changes/c-1")
		has(t, string(c.state+" ")+string(c.verdict), out.body, true, c.says...)
		if solved := c.verdict == changes.VerdictCleared; strings.Contains(out.body, "problem is gone</span>") != solved {
			t.Errorf("%s %s says that the problem is gone: %v", c.state, c.verdict, !solved)
		}
	}
}

func TestAChangeAndItsRollback(t *testing.T) {
	s := around(t, true)
	changed(s, "")
	s.bind("alice", tenants.Viewer)
	b := signedIn(s, "alice")
	back := s.ledger.change
	back.ID, back.Plan.RollbackOf, back.Plan.PreState = "c-2", "c-1", json.RawMessage(`{"replicas":3}`)
	s.ledger.change.State, s.ledger.more = changes.Failed, []changes.Change{back}
	has(t, "the change that failed", b.do("GET", "/ui/changes/c-1").body, true, "Its rollback", `href="/ui/changes/c-2"`, "the rollback of scale")
	out := b.do("GET", "/ui/changes/c-2").body
	has(t, "its rollback", out, true, `<a href="/ui/changes/c-1">The change that it undoes</a>`, "the rollback of scale", "writes back", "&#34;replicas&#34;: 3", "No open incident names this change.")
	has(t, "its rollback", out, false, "it hangs", "scale back", "Its rollback")
}

func TestAListOfChangesIsCut(t *testing.T) {
	s := around(t, true)
	changed(s, "")
	s.bind("alice", tenants.Viewer)
	b := signedIn(s, "alice")
	for i := range 60 {
		c := s.ledger.change
		c.ID = fmt.Sprintf("d-%02d", i)
		s.ledger.more = append(s.ledger.more, c)
	}
	has(t, "the first page", b.do("GET", "/ui/changes").body, true, "The list is cut.", `href="/ui/changes?after=d-48"`)
	out := b.do("GET", "/ui/changes?after=d-48").body
	has(t, "the second page", out, true, `href="/ui/changes/d-49"`, `href="/ui/changes/d-59"`, `<a href="/ui/changes">The newest</a>`)
	has(t, "the second page", out, false, "The list is cut.", `href="/ui/changes/d-48"`)
	has(t, "a page after none", b.do("GET", "/ui/changes?after=none").body, true, "The change at which this list would begin is not there.")
	s.ledger.fail = errors.New("synthetic: the ledger is down")
	out = b.do("GET", "/ui/changes").body
	has(t, "a ledger that fails", out, true, "The service that keeps changes does not answer.")
	has(t, "a ledger that fails", out, false, "synthetic", "Nobody has asked")
	if got := b.do("GET", "/ui/changes/d-01"); got.code != 503 || strings.Contains(got.body, "synthetic") {
		t.Errorf("a change of a ledger that fails = %d", got.code)
	}
	s.ledger.fail = nil
	for _, id := range []string{"none", "no%00such", "A.B", strings.Repeat("a", 41)} {
		if got := b.do("GET", "/ui/changes/"+id); got.code != 404 {
			t.Errorf("the change %s = %d", id, got.code)
		}
	}
}

func TestWhatAPlanHoldsIsText(t *testing.T) {
	s := around(t, true)
	changed(s, hostile)
	s.ledger.change.Reason, s.ledger.change.Receipt = "no "+hostile, &changes.Receipt{Ref: hostile, Detail: hostile}
	s.bind("alice", tenants.Approver)
	b := signedIn(s, "alice")
	for _, page := range []string{"/ui/changes", "/ui/changes/c-1"} {
		out := b.do("GET", page).body
		has(t, page, out, false, "<script>alert", "ZgotmplZ", turned)
		if n := strings.Count(out, "<script"); n != 1 {
			t.Errorf("%s has %d scripts; want the one of the site", page, n)
		}
	}
	has(t, "the change", b.do("GET", "/ui/changes/c-1").body, true, "&lt;script&gt;")
}

func fillCandidate(c *changes.Candidate) {
	fill(reflect.ValueOf(c).Elem(), "Candidate")
	c.ID, c.Start = "zzcandidateid", start.Add(-14*time.Minute)
	c.Summary += "<report>"
	c.Source += "<report>"
	c.Outcome += "<report>"
}

// What the ledgers hand to the pages of the changes, and what of it a person reads.
func TestTheChangePagesShowTheseFieldsAlone(t *testing.T) {
	s := around(t, true)
	fill(reflect.ValueOf(&s.ledger.change).Elem(), "Change")
	c := &s.ledger.change
	c.ID, c.Plan.RollbackOf = "c-1", ""
	c.Plan.Params, c.Plan.Resolved, c.Plan.PreState = json.RawMessage(`{"a":"zzChange.Plan.Params."}`), json.RawMessage(`{"a":"zzChange.Plan.Resolved."}`), json.RawMessage(`{"a":"zzChange.Plan.PreState."}`)
	fillCandidate(&s.ledger.reported)
	s.cases.records = []incidents.Record{}
	s.bind("alice", tenants.Viewer)
	b := signedIn(s, "alice")
	var got []string
	for _, page := range []string{"/ui/changes", "/ui/changes/c-1", "/ui/changes/zzcandidateid"} {
		out := b.do("GET", page)
		if out.code != 200 {
			t.Fatalf("%s = %d %s", page, out.code, out.body)
		}
		got = append(got, regexp.MustCompile(`zz[A-Za-z]+(\.[A-Za-z]+)*`).FindAllString(out.body, -1)...)
	}
	out := b.do("GET", "/ui/changes/zzcandidateid").body
	has(t, "the report", out, true, "zzCandidate.Summary.&lt;report&gt;", "zzCandidate.Outcome.&lt;report&gt;", "zzCandidate.Source.&lt;report&gt;",
		"<dt>Who</dt><dd>Not known</dd>", "2026-12-29T02:58:04Z", "<code>zzcandidateid</code>")
	has(t, "the report", out, false, "<report>", "zzCandidate.Match", "zzCandidate.Actor")
	slices.Sort(got)
	want := []string{"zzCandidate.Outcome", "zzCandidate.Source", "zzCandidate.Summary", "zzCandidate.Targets",
		"zzChange.Plan.Action", "zzChange.Plan.Blast", "zzChange.Plan.Executor", "zzChange.Plan.Params", "zzChange.Plan.Resolved", "zzChange.Plan.Rollback", "zzChange.Plan.Target",
		"zzChange.Reason", "zzChange.Receipt.Detail", "zzChange.Receipt.Ref", "zzChange.Requester", "zzChange.State", "zzcandidateid"}
	if got = slices.Compact(got); !slices.Equal(got, want) {
		t.Errorf("the pages show\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
