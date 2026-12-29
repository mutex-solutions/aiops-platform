// SPDX-License-Identifier: Apache-2.0

package web_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// scans stands in for compliance, and answers for the tenant acme alone.
type scans struct {
	compliance.Compliance
	score     compliance.Score
	trend     []compliance.Score
	controls  []compliance.Result
	findings  []compliance.Finding
	decisions []compliance.Decision
	fail      error // of all
	failList  error // of the findings alone
}

func (s *scans) Score(ctx context.Context) (compliance.Score, error) {
	if !ofAcme(ctx) {
		return compliance.Score{}, s.fail
	}
	return s.score, s.fail
}

func (s *scans) Trend(ctx context.Context, _ int) ([]compliance.Score, error) {
	if !ofAcme(ctx) {
		return nil, s.fail
	}
	return s.trend, s.fail
}

func (s *scans) Controls(ctx context.Context) ([]compliance.Result, error) {
	if !ofAcme(ctx) {
		return nil, s.fail
	}
	return s.controls, s.fail
}

func (s *scans) Control(ctx context.Context, id string) (compliance.Result, error) {
	for _, c := range s.controls {
		if ofAcme(ctx) && c.ID == id {
			return c, s.fail
		}
	}
	return compliance.Result{}, compliance.ErrUnknown
}

func (s *scans) Findings(ctx context.Context, f compliance.Filter) (out []compliance.Finding, _ error) {
	for _, x := range s.findings {
		if ofAcme(ctx) && x.ID > f.After && (!f.Open || x.Open) && (f.Control == "" || x.Control == f.Control) && len(out) < f.Page() {
			out = append(out, x)
		}
	}
	return out, errors.Join(s.fail, s.failList)
}

func (s *scans) Finding(ctx context.Context, id string) (compliance.Finding, error) {
	i := slices.IndexFunc(s.findings, func(x compliance.Finding) bool { return x.ID == id })
	if i < 0 || !ofAcme(ctx) {
		return compliance.Finding{}, compliance.ErrUnknown
	}
	return s.findings[i], s.fail
}

func (s *scans) Decisions(ctx context.Context, finding string) (out []compliance.Decision, _ error) {
	for _, d := range s.decisions {
		if ofAcme(ctx) && (finding == "" || d.Finding == finding) {
			out = append(out, d)
		}
	}
	return out, s.fail
}

func seededFindings(l *look, text string) {
	at := start.Add(-time.Hour)
	l.scans.score = compliance.Score{Name: compliance.NameOf(1), Version: 1, Day: "2026-12-29", At: at, Passed: 1, Evaluated: 2, Accepted: 1, Stale: true,
		Sources: []compliance.Source{{Cluster: "prod" + text, Scanner: "sample", Listed: at}, {Cluster: "lab", Scanner: "sample", Stale: true}}}
	l.scans.trend = []compliance.Score{{Day: "2026-12-29", Version: 1, Passed: 1, Evaluated: 2, Accepted: 1}, {Day: "2026-12-28", Version: 1, Passed: 0, Evaluated: 2}}
	control := func(id, title string, s compliance.State) compliance.Result {
		return compliance.Result{Control: compliance.Control{ID: id, Title: title, Statement: "Each container has a user.", Why: "Root is one fault away from the node.", Fix: "Name a user.", Sources: []string{"sample 1"}}, State: s, Since: at}
	}
	l.scans.controls = []compliance.Result{control("access-01", "Few hold every right", compliance.Passed), control("network-01", "Traffic is closed", compliance.NotEvaluated), control("workload-01", "Nothing runs as root", compliance.Failed)}
	l.scans.controls[2].Open = 1
	l.scans.findings = []compliance.Finding{
		{ID: "f-1", Cluster: "prod", Scanner: "sample", Rule: "root-user", Control: "workload-01", Title: "Nothing runs as root", Text: "runs as root" + text, Resource: "shop/Deployment/cart" + text, Severity: "high", Open: true, Opened: at, Seen: start},
		{ID: "f-2", Cluster: "prod", Scanner: "sample", Rule: "house-rule", Title: compliance.NoControl, Resource: "shop/Deployment/pay", Open: true, Accepted: true, Opened: at, Seen: start},
		{ID: "f-3", Cluster: "prod", Scanner: "sample", Rule: "root-user", Control: "workload-01", Title: "Nothing runs as root", Resource: "shop/Deployment/old", Reason: compliance.Skipped, Opened: at, Seen: at, Closed: start}}
	decision := func(finding string, r compliance.Risk, s compliance.Standing, ends time.Duration) compliance.Decision {
		return compliance.Decision{ID: "d", RiskRequest: compliance.RiskRequest{Finding: finding, Risk: r, Reason: "The node is retired" + text, Expires: start.Add(ends)}, Requester: l.idp.server.URL + "#sam" + text, Approval: "ticket-id",
			Standing: s, SignedBy: []string{l.idp.server.URL + "#kim"}, Asked: at}
	}
	l.scans.decisions = []compliance.Decision{decision("f-2", compliance.Accept, compliance.Signed, 24*time.Hour), decision("f-1", compliance.Mitigate, compliance.Requested, 48*time.Hour), decision("f-1", compliance.Accept, compliance.Signed, -time.Hour)}
}

func TestWhoSeesTheFindingsAndTheFleet(t *testing.T) {
	l := looked(t)
	seededFindings(l, "")
	seededFleet(l, "")
	findings := []string{"/ui/findings", "/ui/findings/f-1", "/ui/findings/controls/workload-01"}
	agents := []string{"/ui/fleet", "/ui/fleet/acme.a-1"}
	for _, role := range []tenants.Role{tenants.Viewer, tenants.Operator, tenants.Approver, tenants.TenantAdmin, "nobody"} {
		who := string(role)
		if role != "nobody" {
			l.bind(who, role)
		}
		b := signedIn(l.site, who)
		check := func(pages []string, may bool) {
			for _, page := range pages {
				out := b.do("GET", page)
				if may && out.code != 200 || !may && (out.code != 303 || !strings.HasPrefix(out.header.Get("Location"), "/ui/?code=403")) {
					t.Errorf("%s for %s = %d %q; may see it: %v", page, who, out.code, out.header.Get("Location"), may)
				}
			}
		}
		check(findings, role.Allows(tenants.ReportView))
		check(agents, role.Allows(tenants.FleetView))
	}
	out := signedIn(l.site, "tenant-admin").do("GET", "/ui/fleet").body
	has(t, "the menu of a tenant-admin", out, true, `href="/ui/fleet" aria-current="page"`, `href="/ui/site"`)
	has(t, "the menu of a tenant-admin", out, false, `href="/ui/findings"`)
	has(t, "the menu of a viewer", signedIn(l.site, "viewer").do("GET", "/ui/now").body, true, `href="/ui/findings"`, `href="/ui/fleet"`, `href="/ui/site"`)
}

func TestTheFindingsAndTheFleetOfAnotherTenant(t *testing.T) {
	l := looked(t)
	seededFindings(l, "")
	seededFleet(l, "")
	l.dir.Bind("globex", l.idp.server.URL+"#bob", tenants.Viewer)
	b := l.of("globex", "bob")
	out := b.do("GET", "/ui/findings")
	has(t, "the findings of globex", out.body, true, "No control is evaluated yet", "No scanner has sent a listing yet.", "No finding is open here.", "Nobody has asked for a decision.", "No score was counted")
	has(t, "the findings of globex", out.body, false, "shop/Deployment")
	has(t, "the fleet of globex", b.do("GET", "/ui/fleet").body, true, "There is no agent.", "Nothing is published")
	for _, page := range []string{"/ui/findings/f-1", "/ui/findings/controls/workload-01", "/ui/fleet/acme.a-1"} {
		if out := b.do("GET", page); out.code != 404 {
			t.Errorf("%s for globex = %d", page, out.code)
		}
	}
}

func TestTheFindingsSayWhatIsKnown(t *testing.T) {
	l := looked(t)
	seededFindings(l, "")
	l.bind("alice", tenants.Viewer)
	b := signedIn(l.site, "alice")
	page := func(path string) string { return b.do("GET", path).body }

	out := page("/ui/findings")
	has(t, "the findings", out, true, "1 of 2 evaluated controls pass", "Controls that it leaves out: 1 of 3.", "accepted their risk: 1.", "may be old", ">Never</span>", "It is no certificate.",
		"Signed: its finding is out of the score", "Waits for a signature", "Was signed, and holds no more", "Ends <time", "Ended <time", "Signed by kim", "The scanner gives no severity")
	has(t, "the findings", out, false, "shop/Deployment/old", "ticket-id")
	if fails, unknown, passes := strings.Index(out, "controls/workload-01\">Nothing"), strings.Index(out, "controls/network-01"), strings.Index(out, "controls/access-01"); fails > unknown || unknown > passes {
		t.Errorf("the controls stand at %d, %d and %d; want what fails first", fails, unknown, passes)
	}
	has(t, "a finding whose text is held back", page("/ui/findings/f-2"), true, "The words of the scanner are not shown", "None of ours, so it is not in the score", "Its risk is accepted")
	has(t, "a closed finding", page("/ui/findings/f-3"), true, "which is no fix", "Nobody has asked for a decision.")
	has(t, "a control that nothing speaks for", page("/ui/findings/controls/network-01"), true, "This control is not in the score", "No finding is open here.")

	for _, path := range []string{"/ui/findings/none", "/ui/findings/no%00such", "/ui/findings/controls/workload-99", "/ui/findings/controls/no%00such"} {
		if out := b.do("GET", path); out.code != 404 || !strings.Contains(out.body, "There is no such") {
			t.Errorf("%s = %d %s", path, out.code, out.body)
		}
	}
}

func TestLongListsOfFindingsAreCut(t *testing.T) {
	l := looked(t)
	seededFindings(l, "")
	l.bind("alice", tenants.Viewer)
	b := signedIn(l.site, "alice")
	one, decision := l.scans.findings[0], l.scans.decisions[0]
	l.scans.findings, l.scans.decisions = nil, nil
	for i := range 60 {
		one.ID = fmt.Sprintf("f-%03d", i)
		l.scans.findings, l.scans.decisions = append(l.scans.findings, one), append(l.scans.decisions, decision)
	}
	out := b.do("GET", "/ui/findings").body
	has(t, "a long list", out, true, `href="/ui/findings?after=f-049"`, "f-049", "The list is cut: there are older decisions.")
	has(t, "a long list", out, false, "f-050")
	out = b.do("GET", "/ui/findings?after=f-049").body
	has(t, "its second part", out, true, "f-050", "f-059", "From the first finding")
	has(t, "its second part", out, false, "More findings")
	has(t, "that of a control", b.do("GET", "/ui/findings/controls/workload-01").body, true, `href="/ui/findings/controls/workload-01?after=f-049"`)
	has(t, "an after that is no id", b.do("GET", "/ui/findings?after=%22%3E%3Cb%3E").body, true, "f-000")
}

func TestTheFindingsShowTheseFieldsAlone(t *testing.T) {
	l := looked(t)
	l.bind("alice", tenants.Viewer)
	s := l.scans
	s.trend, s.controls, s.findings, s.decisions = make([]compliance.Score, 1), make([]compliance.Result, 1), make([]compliance.Finding, 1), make([]compliance.Decision, 1)
	fill(reflect.ValueOf(&s.score).Elem(), "Score")
	fill(reflect.ValueOf(&s.trend[0]).Elem(), "Trend")
	fill(reflect.ValueOf(&s.controls[0]).Elem(), "Control")
	fill(reflect.ValueOf(&s.findings[0]).Elem(), "Finding")
	fill(reflect.ValueOf(&s.decisions[0]).Elem(), "Decision")
	s.controls[0].ID, s.findings[0].ID = "workload-01", "f-1"
	b := signedIn(l.site, "alice")
	markers(t, b, []string{"/ui/findings", "/ui/findings/f-1", "/ui/findings/controls/workload-01"},
		"Control.Fix", "Control.Notice", "Control.Sources", "Control.State", "Control.Statement", "Control.Title", "Control.Why",
		"Decision.Finding", "Decision.Reason", "Decision.Requester", "Decision.Risk", "Decision.SignedBy", "Decision.Standing",
		"Finding.Cluster", "Finding.Control", "Finding.Resource", "Finding.Rule", "Finding.Scanner", "Finding.Severity", "Finding.Text", "Finding.Title",
		"Score.Name", "Score.Sources.Cluster", "Score.Sources.Scanner", "Trend.Day")
}

func TestTheFindingsWithAStoppedService(t *testing.T) {
	l := looked(t)
	seededFindings(l, "")
	l.bind("alice", tenants.Viewer)
	b := signedIn(l.site, "alice")
	l.scans.failList = errors.New("synthetic: the list is down")
	out := b.do("GET", "/ui/findings")
	has(t, "a list that failed", out.body, true, "The service that keeps findings does not answer.", "1 of 2 evaluated controls pass", "Few hold every right")
	has(t, "a list that failed", out.body, false, "synthetic", "No finding is open")
	l.scans.fail = errors.New("synthetic: the store is down")
	out = b.do("GET", "/ui/findings")
	has(t, "a store that is down", out.body, true, "The service that keeps the score does not answer.", "The service that keeps the controls does not answer.", "The service that keeps decisions does not answer.")
	if out := b.do("GET", "/ui/findings/f-1"); out.code != 503 || strings.Contains(out.body, "synthetic") {
		t.Errorf("a finding of a stopped service = %d %s", out.code, out.body)
	}

	s := around(t, true) // where nothing gives findings or agents at all
	s.bind("alice", tenants.Viewer)
	b = signedIn(s, "alice")
	for _, page := range []string{"/ui/findings", "/ui/findings/f-1", "/ui/findings/controls/workload-01", "/ui/fleet", "/ui/fleet/acme.a-1"} {
		if out := b.do("GET", page); out.code != 503 || !strings.Contains(out.body, "does not answer.") {
			t.Errorf("%s with no provider = %d %s", page, out.code, out.body)
		}
	}
}
