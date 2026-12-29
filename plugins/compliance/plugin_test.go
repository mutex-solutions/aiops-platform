// SPDX-License-Identifier: Apache-2.0

package compliance_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	compliancerow "github.com/mutex-solutions/aiops-platform/plugins/compliance"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	approvalfake "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func sorted(list []string) string {
	slices.Sort(list)
	return strings.Join(list, "\n")
}

const (
	web, db, node = "shop/Deployment/web", "shop/StatefulSet/db", "/Node/node-1"
	ago           = -time.Hour
)

func TestConfig(t *testing.T) {
	for want, cfg := range map[string]map[string]any{"interval": {"interval": "1s"}, "evaluate": {"evaluate": "10ms"}} {
		if _, err := compliancerow.Plugin.Decode(cfg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want an error that names %s", cfg, err, want)
		}
	}
	raw, err := compliancerow.Plugin.Decode(nil)
	if cfg, _ := raw.(*compliancerow.Config); err != nil || cfg.Interval != 15*time.Minute || cfg.Evaluate != time.Minute {
		t.Errorf("the config of a row that says nothing is %+v, %v", raw, err)
	}
}

// A push closes a finding as fixed when the resource passes, and as gone only when it is complete
// and leaves the resource out (05-c3-pillars.md section 7; CO-1). A rule that the scanner excepts is
// no fix, and one that it could not judge leaves things as they were.
func TestTheReasonOfAClose(t *testing.T) {
	s := newSite(t, nil)
	at := s.clk.Now().Add(ago)
	fail := func(of string) result { return result{known, of, "fail", "m"} }
	s.pushes("acme", reports, "shop", true, at, fail(web), fail(db), fail("shop/Deployment/a"), fail("shop/Deployment/b"), fail("shop/Deployment/c"))
	s.pushes("acme", reports, "shop", false, at.Add(time.Minute), fail(web))
	if got := s.states(); strings.Count(got, "open") != 5 {
		t.Fatalf("a push that is a part closes by absence:\n%s", got)
	}
	s.pushes("acme", reports, "shop", true, at.Add(2*time.Minute), result{known, web, "pass", ""}, result{known, "shop/Deployment/a", "skip", ""}, result{known, "shop/Deployment/b", "error", "it timed out"},
		result{known, "shop/Deployment/new", "error", "it timed out"}, result{known, "shop/Deployment/c", "warn", "m"})
	want := sorted([]string{known + " " + web + " fixed", known + " " + db + " gone", known + " shop/Deployment/a skipped", known + " shop/Deployment/b open", known + " shop/Deployment/c open"})
	if got := s.states(); got != want {
		t.Errorf("the findings are\n%s\nwant\n%s", got, want)
	}
	opened := s.findings(compliance.Filter{Open: true})[0].Opened
	if !opened.Equal(at) {
		t.Errorf("a finding that is still there opened at %s, want %s", opened, at)
	}
	s.pushes("acme", reports, "shop", true, at.Add(3*time.Minute), fail(web))
	if got := s.findings(compliance.Filter{Open: true}); len(got) != 1 || got[0].Resource != web || !got[0].Opened.Equal(at.Add(3*time.Minute)) || got[0].Reason != "" || !got[0].Closed.IsZero() {
		t.Errorf("a finding that came back is %+v", got)
	}
}

// Only a fix counts toward the score: a control whose last resource is gone is evaluated by nothing.
func TestTheScoreCountsNoAbsence(t *testing.T) {
	s := newSite(t, nil)
	at := s.clk.Now().Add(ago)
	s.pushes("acme", reports, "shop", true, at, result{known, web, "fail", "m"}, result{"disallow-host-ports/host-ports-none", web, "fail", "m"}, result{"disallow-host-ports/host-ports-none", db, "pass", ""})
	s.evaluates()
	if got := s.score("acme"); got.Passed != 0 || got.Evaluated != 2 {
		t.Fatalf("the score is %+v, want 0 of 2", got)
	}
	s.pushes("acme", reports, "shop", true, at.Add(time.Minute), result{"disallow-host-ports/host-ports-none", db, "pass", ""})
	s.evaluates()
	if got := s.score("acme"); got.Passed != 1 || got.Evaluated != 1 {
		t.Errorf("once a resource is gone the score is %+v, want the 1 of 1 that something passes", got)
	}
}

// An exception that somebody writes into the scanner is no fix: the control that failed leaves the
// score with its incident ended, and passes nothing until the resource passes or is gone (ADR-018
// decision 15).
func TestASkipRaisesNoScore(t *testing.T) {
	s := newSite(t, nil)
	at := s.clk.Now().Add(ago)
	is := func(what string, passed, evaluated int, state compliance.State, web string) {
		t.Helper()
		s.evaluates()
		c, err := s.c.Control(s.as("acme"), "workload-04")
		if got := s.score("acme"); err != nil || got.Passed != passed || got.Evaluated != evaluated || c.State != state {
			t.Errorf("%s the score is %d of %d and the control %s, %v; want %d of %d and %s", what, got.Passed, got.Evaluated, c.State, err, passed, evaluated, state)
		}
		if got := s.states(); got != known+" shop/Deployment/web "+web {
			t.Errorf("%s the findings are %q, want that of web %s", what, got, web)
		}
	}
	push := func(minute int, scope string, results ...result) {
		s.pushes("acme", reports, scope, true, at.Add(time.Duration(minute)*time.Minute), append(results, result{known, db, "pass", ""})...)
	}
	push(0, "shop", result{known, web, "fail", "m"})
	is("with a failure", 0, 1, compliance.Failed, "open")
	push(1, "shop", result{known, web, "skip", ""})
	is("with an exception", 0, 0, compliance.NotEvaluated, "skipped")
	if got := s.cases.Kept("acme"); len(got) != 1 || !got[0].Resolved {
		t.Errorf("with an exception the incidents are %+v", got)
	}
	push(2, "shop", result{known, web, "skip", ""})
	push(3, "shop", result{known, web, "error", ""})
	is("with the exception still there", 0, 0, compliance.NotEvaluated, "skipped")
	s.pushes("acme", scans, "shop", true, at, result{"C-0048", db, "pass", ""})
	is("with another scanner that passes", 0, 0, compliance.NotEvaluated, "skipped")
	push(4, "shop", result{known, web, "fail", "m"})
	is("once it fails again", 0, 1, compliance.Failed, "open")
	if got := s.findings(compliance.Filter{Open: true}); len(got) != 1 || !got[0].Opened.Equal(at.Add(4*time.Minute)) || !got[0].Closed.IsZero() {
		t.Errorf("the finding that is back is %+v", got)
	}
	push(5, "shop", result{known, web, "skip", ""})
	push(6, "shop", result{known, web, "pass", ""})
	is("once it is mended", 1, 1, compliance.Passed, "fixed")
	push(7, "shop", result{known, web, "fail", "m"})
	push(8, "shop", result{known, web, "skip", ""})
	push(9, "shop")
	is("once the resource is gone", 1, 1, compliance.Passed, "gone")
	push(10, "shop", result{known, web, "fail", "m"})
	push(11, "shop", result{known, web, "skip", ""})
	s.pushes("acme", reports, "pay", true, at.Add(12*time.Minute), result{known, "pay/Deployment/api", "pass", ""})
	s.pushes("acme", reports, signals.IndexScope, true, at.Add(12*time.Minute), result{resource: "pay"})
	is("once its scope is gone", 1, 1, compliance.Passed, "gone")
}

// An exception holds its control out of the score by what the scanner says of it, whatever its
// resource is called now and whether or not a listing had the failure before (ADR-018 decision 15).
func TestAnExceptionHoldsUnderAnotherName(t *testing.T) {
	s := newSite(t, nil)
	at := s.clk.Now().Add(ago)
	minute := 0
	is := func(what string, passed, evaluated int, state compliance.State, findings []string, results ...result) {
		t.Helper()
		minute++
		s.pushes("acme", reports, "shop", true, at.Add(time.Duration(minute)*time.Minute), append(results, result{known, db, "pass", ""})...)
		s.evaluates()
		c, err := s.c.Control(s.as("acme"), "workload-04")
		if got := s.score("acme"); err != nil || got.Passed != passed || got.Evaluated != evaluated || c.State != state {
			t.Errorf("%s the score is %d of %d and the control %s, %v; want %d of %d and %s", what, got.Passed, got.Evaluated, c.State, err, passed, evaluated, state)
		}
		for i := range findings {
			findings[i] = known + " shop/Pod/" + findings[i]
		}
		if got, want := s.states(), sorted(findings); got != want {
			t.Errorf("%s the findings are\n%s\nwant\n%s", what, got, want)
		}
	}
	of := func(name, what string) result { return result{known, "shop/Pod/" + name, what, "m"} }
	is("with an exception in the first listing", 0, 0, compliance.NotEvaluated, []string{"web-1 skipped"}, of("web-1", "excepted"))
	is("without it", 0, 1, compliance.Failed, []string{"web-1 open"}, of("web-1", "fail"))
	is("with it again", 0, 0, compliance.NotEvaluated, []string{"web-1 skipped"}, of("web-1", "excepted"))
	is("while a rollout goes on", 0, 0, compliance.NotEvaluated, []string{"web-1 skipped", "web-2 skipped"}, of("web-1", "excepted"), of("web-2", "excepted"))
	is("after it", 0, 0, compliance.NotEvaluated, []string{"web-1 gone", "web-2 skipped"}, of("web-2", "excepted"))
	is("after another one", 0, 0, compliance.NotEvaluated, []string{"web-1 gone", "web-2 gone", "web-3 skipped"}, of("web-3", "excepted"))
	is("once it is mended", 1, 1, compliance.Passed, []string{"web-1 gone", "web-2 gone", "web-3 fixed"}, of("web-3", "pass"))
	is("with a rule that does not apply", 1, 1, compliance.Passed, []string{"web-1 gone", "web-2 gone", "web-3 fixed"}, of("web-3", "pass"), of("web-4", "skip"))
}

// A decision that somebody signed counts beside the score for as long as it holds, also where the
// scanner excepts the resource afterwards. One on a finding that is excepted already is refused.
func TestAnAcceptedRiskThatIsExceptedLater(t *testing.T) {
	s := newSite(t, nil)
	is := func(what string, passed, evaluated, accepted int, web string) {
		t.Helper()
		s.pushes("acme", reports, "shop", true, s.clk.Now(), result{known, "shop/Deployment/web", web, "m"}, result{known, db, "pass", ""})
		s.evaluates()
		if got := s.score("acme"); got.Passed != passed || got.Evaluated != evaluated || got.Accepted != accepted {
			t.Errorf("%s the score is %+v, want %d of %d and %d accepted", what, got, passed, evaluated, accepted)
		}
	}
	is("with a failure", 0, 1, 0, "fail")
	q := compliance.RiskRequest{Finding: s.findings(compliance.Filter{})[0].ID, Risk: compliance.Accept, Reason: "it goes", Expires: s.clk.Now().Add(time.Hour)}
	ann := identitiesfake.Caller("acme", "ann", true)
	if _, err := s.c.Request(s.as("acme"), ann, q); err != nil {
		t.Fatal(err)
	}
	if err := s.floor.Approve("acme", s.floor.Tickets("acme")[0].ID); err != nil {
		t.Fatal(err)
	}
	is("with the risk accepted", 1, 1, 1, "fail")
	is("with an exception too", 1, 1, 1, "excepted")
	s.clk.Advance(time.Hour)
	is("once the decision expired", 0, 0, 0, "excepted")
	q.Expires = s.clk.Now().Add(time.Hour)
	if _, err := s.c.Request(s.as("acme"), ann, q); !errors.Is(err, compliance.ErrRequest) {
		t.Errorf("a decision on an excepted finding: %v, want ErrRequest", err)
	}
}

// The payloads of a run are read in any order. An index that is read before the scopes that its run
// split or joined closes nothing that they still say, and what they leave out goes with the next one.
func TestAnIndexThatIsReadBeforeItsScopes(t *testing.T) {
	for name, c := range map[string]struct{ before, after []string }{"split": {[]string{"shop"}, []string{"shop/Deployment", "shop/StatefulSet"}}, "joined": {[]string{"shop/Deployment", "shop/StatefulSet"}, []string{"shop"}}} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, nil)
			at := s.clk.Now().Add(ago)
			run := func(minute int, scopes []string, indexFirst bool, resources ...string) {
				taken := at.Add(time.Duration(minute) * time.Minute)
				index := func() {
					var named []result
					for _, scope := range scopes {
						named = append(named, result{resource: scope})
					}
					s.pushes("acme", reports, signals.IndexScope, true, taken.Add(time.Second), named...)
				}
				if indexFirst {
					index()
					if got := s.states(); minute == 15 && strings.Contains(got, "gone") {
						t.Errorf("before its scopes are read the index leaves\n%s", got)
					}
				}
				for _, scope := range scopes {
					var found []result
					for _, r := range resources {
						if strings.HasPrefix(r, scope+"/") {
							found = append(found, result{known, r, "fail", "m"})
						}
					}
					s.pushes("acme", reports, scope, true, taken, found...)
				}
				if !indexFirst {
					index()
				}
			}
			run(0, c.before, false, web, db)
			run(15, c.after, true, web)
			if got := s.findings(compliance.Filter{Open: true}); len(got) == 0 || !slices.ContainsFunc(got, func(f compliance.Finding) bool { return f.Resource == web && f.Opened.Equal(at) }) {
				t.Errorf("what still fails is %+v", got)
			}
			run(30, c.after, true, web)
			if got, want := s.states(), sorted([]string{known + " " + web + " open", known + " " + db + " gone"}); got != want {
				t.Errorf("after the next run the findings are\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// An older push changes nothing and is counted, whatever scope it is of (ADR-018 decision 6).
func TestAnOlderPushChangesNothing(t *testing.T) {
	s := newSite(t, nil)
	at := s.clk.Now().Add(ago)
	s.pushes("acme", reports, "shop", true, at, result{known, web, "pass", ""}, result{known, db, "fail", "m"})
	s.pushes("acme", reports, "shop", true, at.Add(-time.Minute), result{known, web, "fail", "m"})
	if got, want := s.states(), known+" "+db+" open"; got != want {
		t.Errorf("after an older push the findings are\n%s\nwant\n%s", got, want)
	}
	all, err := s.series.Gather(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	late := 0.0
	for _, x := range all {
		if x.Name == "aiops_compliance_late_pushes_total" {
			late += x.Value
		}
	}
	if late != 1 {
		t.Errorf("%v late pushes are counted, want 1", late)
	}
	// The scope was split since: the older push of the whole closes nothing of its parts.
	s.pushes("acme", reports, "shop/Deployment", true, at.Add(10*time.Minute), result{known, web, "fail", "m"})
	s.pushes("acme", reports, "shop", true, at.Add(5*time.Minute), result{known, web, "pass", ""})
	if got := s.findings(compliance.Filter{Open: true}); len(got) != 1 || got[0].Resource != web {
		t.Errorf("an older push of the whole scope leaves %+v open, want what its part said later", got)
	}
	// A clock that is ahead hides nothing of what comes after it.
	s.pushes("acme", scans, "shop", true, s.clk.Now().Add(24*time.Hour), result{"C-0048", web, "fail", "m"})
	s.clk.Advance(time.Minute)
	s.pushes("acme", scans, "shop", true, s.clk.Now(), result{"C-0048", web, "pass", ""})
	if got := s.states(); !strings.Contains(got, "C-0048 "+web+" fixed") {
		t.Errorf("after a push from the future the findings are\n%s", got)
	}
}

// The relay may see both scans only after the second one has been stored.
func TestAScannerErrorDoesNotHideAFailure(t *testing.T) {
	for name, inverted := range map[string]bool{"in order": false, "older error last": true} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, nil)
			first := s.clk.Now().Add(ago)
			second := first.Add(15 * time.Minute)
			if inverted {
				first, second = second, first
			}
			s.emits("acme", listing(reports, "shop", true, first, result{known, web, "fail", ""}))
			s.emits("acme", listing(reports, "shop", true, second, result{known, web, "error", ""}))
			if err := s.relay(); err != nil {
				t.Fatal(err)
			}
			if got, want := s.states(), known+" "+web+" open"; got != want {
				t.Errorf("after both scans the findings are %q, want %q", got, want)
			}
		})
	}
}

// The index closes what is of a scope that is gone, when it is complete, and nothing that came after
// it was taken (ADR-018 decision 5).
func TestTheIndexClosesAScopeThatIsGone(t *testing.T) {
	s := newSite(t, nil)
	at := s.clk.Now().Add(ago)
	s.pushes("acme", reports, "shop", true, at, result{known, web, "fail", "m"})
	s.pushes("acme", reports, "pay", true, at, result{known, "pay/Deployment/api", "fail", "m"})
	s.pushes("acme", reports, "late", true, at.Add(30*time.Minute), result{known, "late/Deployment/x", "fail", "m"})
	index := []result{{resource: "shop"}, {resource: "_cluster"}}
	s.pushes("acme", reports, signals.IndexScope, false, at.Add(10*time.Minute), index...)
	if got := s.states(); strings.Count(got, "open") != 3 {
		t.Fatalf("an index that is not complete closes something:\n%s", got)
	}
	s.pushes("acme", reports, signals.IndexScope, true, at.Add(20*time.Minute), index...)
	want := sorted([]string{known + " " + web + " open", known + " pay/Deployment/api gone", known + " late/Deployment/x open"})
	if got := s.states(); got != want {
		t.Errorf("after the index the findings are\n%s\nwant\n%s", got, want)
	}
	if n := s.one(`SELECT count(*) FROM listing WHERE scope = 'pay'`); n != 0 {
		t.Error("a scope that is gone still gives evidence")
	}
	s.pushes("acme", scans, signals.IndexScope, true, at.Add(21*time.Minute))
	if got := s.states(); got != want {
		t.Errorf("the index of another scanner closes something:\n%s", got)
	}
}

// A scanner that stopped listing makes the score stale after three intervals, and says how old its
// last complete index is (ADR-018 decision 7).
func TestAScoreGoesStale(t *testing.T) {
	s := newSite(t, map[string]any{"interval": "10m"})
	s.pushes("acme", reports, "shop", true, s.clk.Now(), result{known, web, "pass", ""})
	if got := s.score("acme"); !got.Stale || len(got.Sources) != 1 || !got.Sources[0].Listed.IsZero() {
		t.Errorf("with no index the score is %+v, want it stale", got)
	}
	listed := s.clk.Now()
	s.pushes("acme", reports, signals.IndexScope, true, listed, result{resource: "shop"})
	s.clk.Advance(30 * time.Minute)
	s.pushes("acme", reports, signals.IndexScope, false, s.clk.Now(), result{resource: "shop"})
	got := s.score("acme")
	if got.Stale || len(got.Sources) != 1 || got.Sources[0].Age != 30*time.Minute || !got.Sources[0].Listed.Equal(listed) || got.Sources[0].Cluster != "prod" || got.Sources[0].Scanner != reports {
		t.Errorf("after three intervals the score is %+v; want the age of the last complete index, and not stale yet", got)
	}
	s.clk.Advance(time.Second)
	if got := s.score("acme"); !got.Stale || !got.Sources[0].Stale {
		t.Errorf("after more than three intervals the score is %+v, want it stale", got)
	}
}

// What a scanner writes is neither shown nor stored where its rule is not clean, and a text that names
// a restricted source is not, whatever its rule is (05-c3-pillars.md section 7; ADR-018 decision 12).
func TestNoTextOfARuleThatIsNotClean(t *testing.T) {
	s := newSite(t, nil)
	const held = "wording-that-is-not-ours"
	s.pushes("acme", reports, "shop", true, s.clk.Now(), result{known, web, "fail", "the volume data is a host path"}, result{quiet, web, "fail", held}, result{foreign, web, "fail", held},
		result{"disallow-host-ports/autogen-host-ports-none", web, "fail", "port 80"}, result{"disallow-privileged-containers/privileged-containers", web, "fail", held + " as CIS 5.2.1 asks"})
	s.pushes("acme", scans, "shop", true, s.clk.Now(), result{"C-0013", web, "fail", held}, result{"C-0041", web, "fail", held}, result{"C-9999", web, "fail", held}, result{"C-0057", web, "fail", held}, result{"C-0074", web, "fail", "the socket of the engine"})
	s.pushes("acme", "another", "shop", true, s.clk.Now(), result{"C-0057", web, "fail", held})
	type view struct{ control, title, text string }
	want := map[string]view{
		known:   {"workload-04", "No workload mounts a directory of its node", "the volume data is a host path"},
		quiet:   {"supply-02", "Images come from registries that somebody chose", ""},
		foreign: {"", compliance.NoControl, ""},
		"disallow-host-ports/autogen-host-ports-none":          {"network-01", "No workload takes a port of its node", "port 80"},
		"disallow-privileged-containers/privileged-containers": {"workload-02", "No container runs privileged", ""},
		"C-0013":       {"", compliance.NoControl, ""},
		"C-0041":       {"workload-03", "Workloads stay out of the namespaces of the node", ""},
		"C-9999":       {"", compliance.NoControl, ""},
		"C-0057":       {"workload-02", "No container runs privileged", ""},
		"C-0074":       {"workload-06", "The container engine is out of reach of workloads", "the socket of the engine"},
		"other C-0057": {"", compliance.NoControl, ""},
	}
	got := map[string]view{}
	for _, f := range s.findings(compliance.Filter{}) {
		rule := f.Rule
		if f.Scanner == "another" {
			rule = "other " + rule
		}
		got[rule] = view{f.Control, f.Title, f.Text}
	}
	for rule, w := range want {
		if got[rule] != w {
			t.Errorf("a finding of %s is %+v, want %+v", rule, got[rule], w)
		}
	}
	s.evaluates()
	for _, table := range []string{"finding", "listing", "control_result", "control", "posture_snapshot"} {
		if n := s.one(`SELECT count(*) FROM ` + table + ` x WHERE x::text LIKE '%` + held + `%'`); n != 0 {
			t.Errorf("the table %s holds the text of a rule that is not clean", table)
		}
	}
	for _, path := range []string{"", "/score", "/controls", "/trend", "/decisions"} {
		if _, body := s.request(http.MethodGet, "/v1/findings"+path, ""); strings.Contains(body, held) {
			t.Errorf("GET /v1/findings%s shows it: %s", path, body)
		}
	}
}

// one is what the query, which reads one number, gives for acme.
func (s *site) one(query string) (n int) {
	s.Helper()
	if err := s.db.InTx(s.as("acme"), func(tx sql.Tx) error { return s.db.Pgx(tx).QueryRow(s.Context(), query).Scan(&n) }); err != nil {
		s.Fatalf("%s: %v", query, err)
	}
	return n
}

// A control whose rules both scanners have fails when one of them says so, in one cluster. One of the
// mode any passes where one of its rules does.
func TestAControlOfTwoScanners(t *testing.T) {
	s := newSite(t, nil)
	state := func(id string) compliance.State {
		t.Helper()
		s.evaluates()
		r, err := s.c.Control(s.as("acme"), id)
		if err != nil {
			t.Fatal(err)
		}
		return r.State
	}
	s.pushes("acme", reports, "shop", true, s.clk.Now(), result{known, web, "pass", ""}, result{"restrict-seccomp-strict/check-seccomp-strict", web, "fail", "m"})
	if a, b := state("workload-04"), state("workload-08"); a != compliance.Passed || b != compliance.Failed {
		t.Errorf("on the word of one scanner the controls are %s and %s, want passed and failed", a, b)
	}
	s.pushes("acme", scans, "shop", true, s.clk.Now(), result{"C-0048", web, "fail", "m"}, result{"C-0055", web, "pass", ""})
	if a, b := state("workload-04"), state("workload-08"); a != compliance.Failed || b != compliance.Passed {
		t.Errorf("on the word of both the control of the mode all is %s and that of any %s, want failed and passed", a, b)
	}
	if got := state("workload-01"); got != compliance.NotEvaluated {
		t.Errorf("a control that nothing evaluates is %s", got)
	}
	since := func() time.Time { r, _ := s.c.Control(s.as("acme"), "workload-04"); return r.Since }
	before := since()
	s.evaluates()
	if !since().Equal(before) || before.IsZero() {
		t.Errorf("a control that stays as it is does so since %s and then %s", before, since())
	}
}

// One incident for a control that fails, not one for each resource; it is resolved when nothing fails
// the control any more, and only then (05-c3-pillars.md section 7).
func TestAControlHasOneIncident(t *testing.T) {
	s := newSite(t, nil)
	at := s.clk.Now().Add(ago)
	s.pushes("acme", reports, "shop", true, at, result{known, web, "fail", "secret wording"}, result{known, db, "fail", "secret wording"}, result{foreign, db, "fail", "m"})
	for range 3 {
		s.evaluates()
	}
	got := s.cases.Kept("acme")
	if len(got) != 1 || got[0].Key.String() != "control:workload-04" || got[0].Opening.Pillar != "compliance" || got[0].Resolved || got[0].Priority != "P3" || strings.Contains(got[0].Opening.Title+got[0].Opening.Summary, "secret wording") {
		t.Fatalf("the incidents are %+v; want one of control:workload-04 in our own words", got)
	}
	s.pushes("acme", reports, "shop", true, at.Add(time.Minute), result{known, web, "fail", "m"}, result{known, db, "pass", ""})
	s.evaluates()
	if got := s.cases.Kept("acme"); len(got) != 1 || got[0].Resolved {
		t.Fatalf("while one resource fails the incidents are %+v", got)
	}
	s.pushes("acme", reports, "shop", true, at.Add(2*time.Minute), result{known, db, "pass", ""})
	s.cases.Fail(sql.ErrNotFound)
	s.evaluates()
	s.cases.Fail(nil)
	s.evaluates()
	if got := s.cases.Kept("acme"); len(got) != 1 || !got[0].Resolved || got[0].Reason == "" {
		t.Fatalf("once nothing fails the incidents are %+v", got)
	}
	s.pushes("acme", reports, "shop", true, at.Add(3*time.Minute), result{known, db, "fail", "m"})
	s.evaluates()
	if got := s.cases.Kept("acme"); len(got) != 2 || got[1].Resolved || len(s.cases.Kept("globex")) != 0 {
		t.Errorf("when the control fails again the incidents are %+v", got)
	}
}

// The incident of a control waits for the provider of incidents, and so does nothing else.
func TestTheRowGoesOnWithNoIncidentsAndNoApproval(t *testing.T) {
	s := newSite(t, nil)
	for _, id := range []string{"aiops/incidents-fake", "aiops/approval-fake"} {
		s.unload(id)
	}
	s.commits() // a site with no approval
	s.pushes("acme", reports, "shop", true, s.clk.Now(), result{known, web, "fail", "m"})
	s.evaluates()
	if got := s.score("acme"); got.Evaluated != 1 {
		t.Errorf("the score is %+v", got)
	}
	q := compliance.RiskRequest{Finding: s.findings(compliance.Filter{})[0].ID, Risk: compliance.Accept, Reason: "r", Expires: s.clk.Now().Add(time.Hour)}
	if _, err := s.c.Request(s.as("acme"), identitiesfake.Caller("acme", "ann", true), q); err == nil || !strings.Contains(err.Error(), "sign") {
		t.Errorf("a decision with nobody to sign it: %v", err)
	}
}

// Who asked and who signed is on the audit chain, no step of a decision is ever changed, and an
// acceptance has its incident resolved until it expires.
func TestADecisionIsAppended(t *testing.T) {
	s := newSite(t, nil)
	s.pushes("acme", reports, "shop", true, s.clk.Now(), result{known, web, "fail", "m"})
	s.evaluates()
	f := s.findings(compliance.Filter{})[0]
	d, err := s.c.Request(s.as("acme"), identitiesfake.Caller("acme", "ann", true), compliance.RiskRequest{Finding: f.ID, Risk: compliance.Accept, Reason: "it goes", Expires: s.clk.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	ticket := s.floor.Tickets("acme")[0]
	if ticket.ActionClass != "accept-risk" || len(ticket.Targets) != 1 || ticket.Targets[0].String() != "workload:prod/"+web || ticket.Requester != d.Requester {
		t.Errorf("the ticket is %+v", ticket)
	}
	if says := fmt.Sprint(ticket.For.Says); ticket.For.Kind != approval.ForRisk || ticket.For.ID != f.ID || !strings.Contains(says, "accept the risk") || !strings.Contains(says, "it goes") || !strings.Contains(says, d.Expires.Format(time.RFC3339)) {
		t.Errorf("who signs reads %+v; want the finding, the decision, its reason and its end", ticket.For)
	}
	if err := s.floor.Approve("acme", ticket.ID); err != nil {
		t.Fatal(err)
	}
	s.evaluates()
	if n := s.one(`SELECT count(*) FROM risk_decision`); n != 2 {
		t.Errorf("a decision that is signed has %d rows, want that of the request and that of the signature", n)
	}
	page, err := s.audit.Export(s.as("acme"), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, e := range page.Events {
		said = append(said, e.Action+" "+e.Object+" by "+e.Actor)
	}
	if want := []string{"risk.requested " + d.ID + " by " + d.Requester, "risk.signed " + d.ID + " by "}; !slices.Equal(said, want) {
		t.Errorf("the chain says %q, want %q", said, want)
	}
	if got := s.cases.Kept("acme"); len(got) != 1 || !got[0].Resolved || !strings.Contains(got[0].Reason, "accepted") {
		t.Errorf("with the risk accepted the incidents are %+v", got)
	}
	s.clk.Advance(time.Hour)
	s.evaluates()
	if got := s.cases.Kept("acme"); len(got) != 2 || got[1].Resolved || s.score("acme").Accepted != 0 {
		t.Errorf("once the decision expired the incidents are %+v and the score %+v", got, s.score("acme"))
	}
}

// signed is a site where a risk was accepted and signed and nothing was evaluated since, and whose
// approval has left. provide brings it back with the same tickets, as what as makes of it when the row
// takes it up.
func signed(t testing.TB) (s *site, provide func(as func(approval.Approval) approval.Approval)) {
	t.Helper()
	s = newSite(t, nil)
	s.unload("aiops/approval-fake")
	var floor approval.Approval // on a root of its own, so that a provider can go and come with the same tickets
	tickets, there := approvalfake.New()
	kerneltest.Mount(kerneltest.New(t), there, kernel.Define(kernel.Plugin{ID: "test/floor", Inject: []kernel.Dep{kernel.Need(approval.Key)},
		Apply: func(c *kernel.Context, _ any) error { floor = approval.Key.Of(c); return nil }}))
	provide = func(as func(approval.Approval) approval.Approval) {
		s.beside["test/approval"] = s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/approval", Provides: []kernel.AnyKey{approval.Key},
			Apply: func(c *kernel.Context, _ any) error {
				return approval.Key.ProvideFor(c, func(*kernel.Context) approval.Approval { return as(floor) })
			}}), nil)
	}
	provide(whole)
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.pushes("acme", reports, "shop", true, s.clk.Now(), result{known, web, "fail", "m"})
	if _, err := s.c.Request(s.as("acme"), identitiesfake.Caller("acme", "ann", true), compliance.RiskRequest{Finding: s.findings(compliance.Filter{})[0].ID, Risk: compliance.Accept, Reason: "it goes", Expires: s.clk.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := tickets.Approve("acme", tickets.Tickets("acme")[0].ID); err != nil {
		t.Fatal(err)
	}
	s.unload("test/approval")
	return s, provide
}

func whole(a approval.Approval) approval.Approval { return a }

// silent is an approval that gives no answer.
type silent struct{ approval.Approval }

func (silent) Get(context.Context, string) (approval.Ticket, error) {
	return approval.Ticket{}, errors.New("no answer")
}

// unread fails when the evaluations so far wrote a score or opened an incident, while in is so.
func (s *site) unread(in string) {
	s.Helper()
	if n, got := s.one(`SELECT count(*) FROM posture_snapshot`), s.cases.Kept("acme"); n != 0 || len(got) != 0 {
		s.Errorf("%s the evaluation wrote %d scores and the incidents %+v, want none", in, n, got)
	}
}

// reads evaluates and fails unless the signature counts.
func (s *site) reads() {
	s.Helper()
	s.evaluates()
	if got := s.cases.Kept("acme"); len(got) != 0 || s.score("acme").Accepted != 1 {
		s.Errorf("the risk was accepted before the first evaluation, and the incidents are %+v and the score %+v", got, s.score("acme"))
	}
}

// The row is ACTIVE before the fiber that takes approval up is. An evaluation in between waits for
// that one: with the signature unread, the control whose risk is accepted would fail and get an incident.
func TestAnEvaluationWaitsForTheSignOffThatItTakesUp(t *testing.T) {
	s, provide := signed(t)
	begun, held := make(chan struct{}), make(chan struct{})
	provide(func(a approval.Approval) approval.Approval { close(begun); <-held; return a })
	<-begun
	s.clk.Advance(s.evaluate)
	brief, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, _ = s.jobs.RunDue(brief)
	s.unread("while approval is taken up")
	close(held)
	s.reads()
}

// At the start of a process an evaluation may come before the approval that the composition has is
// ACTIVE, and an approval that is there may not answer. Neither says that nobody signed.
func TestAnEvaluationWaitsForTheSignOffOfTheComposition(t *testing.T) {
	s, provide := signed(t)
	s.evaluates()
	s.unread("while the approval of the composition is not there")
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: []composition.Row{{ID: "approval", Plugin: "aiops/approval", Denied: true}}})
	s.evaluates()
	s.unread("while admission keeps approval out")
	s.rows.Uncommit(composition.ScopeProcess)
	s.evaluates()
	s.unread("before the first commit, when nobody can tell,")
	s.commits(composition.Row{ID: "approval", Plugin: "aiops/approval"})
	provide(func(a approval.Approval) approval.Approval { return silent{a} })
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.evaluates()
	s.unread("while approval gives no answer")
	s.unload("test/approval")
	provide(whole)
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.reads()
}

// Only a decision that waits needs approval: a tenant with none is evaluated while that is away.
func TestATenantWithNoDecisionIsEvaluatedAllTheTime(t *testing.T) {
	s := newSite(t, nil)
	s.unload("aiops/approval-fake")
	s.pushes("acme", reports, "shop", true, s.clk.Now(), result{known, web, "fail", "m"})
	s.evaluates()
	if got := s.score("acme"); got.Evaluated != 1 || len(s.cases.Kept("acme")) != 1 {
		t.Errorf("the score is %+v and the incidents %+v, want one control that failed and its incident", got, s.cases.Kept("acme"))
	}
}

// The score of a day is that of its last evaluation, and the trend has one for each day.
func TestTheTrendHasADayEach(t *testing.T) {
	s := newSite(t, nil)
	for i, what := range []string{"fail", "pass", "pass"} {
		s.pushes("acme", reports, "shop", true, s.clk.Now(), result{known, web, what, "m"})
		s.evaluates()
		s.evaluates()
		if i < 2 {
			s.clk.Advance(24 * time.Hour)
		}
	}
	got, err := s.c.Trend(s.as("acme"), 7)
	if err != nil || len(got) != 3 || got[0].Day <= got[1].Day || got[0].Passed != 1 || got[2].Passed != 0 || got[2].Evaluated != 1 {
		t.Errorf("the trend is %+v, %v; want three days, the newest first", got, err)
	}
	if got, err := s.c.Trend(s.as("acme"), 1); err != nil || len(got) != 1 {
		t.Errorf("the trend of a day is %+v, %v", got, err)
	}
	if name := s.score("acme").Name; name != "aiops baseline, version 2" {
		t.Errorf("the score is named %q", name)
	}
}

// Findings of a sender that says no scope open and are fixed, and absence says nothing of them.
func TestFindingsOfNoListing(t *testing.T) {
	s := newSite(t, nil)
	one := func(resource, what string) signals.Signal {
		state := signals.Firing
		if what == "pass" {
			state = signals.Resolved
		}
		return signals.Signal{Kind: signals.Finding, State: state, SourceID: resource, IdempotencyKey: resource, Labels: map[string]string{"cluster": "edge", "scanner": reports},
			Finding: &signals.FindingDetail{Rule: known, Result: what, Resource: resource}}
	}
	s.delivers("acme", signals.Parsed{Signals: []signals.Signal{one(web, "fail"), one(node, "fail")}})
	s.clk.Advance(time.Minute)
	s.delivers("acme", signals.Parsed{Signals: []signals.Signal{one(web, "pass")}})
	want := sorted([]string{known + " " + web + " fixed", known + " " + node + " open"})
	if got := s.states(); got != want {
		t.Errorf("the findings are\n%s\nwant\n%s", got, want)
	}
	if got := s.findings(compliance.Filter{Open: true}); len(got) != 1 || got[0].Entity.String() != "host:k8s/edge/node-1" || got[0].Cluster != "edge" {
		t.Errorf("the finding of a node is %+v", got)
	}
}

// The routes serve what the key does, to the caller's tenant, under the permission of a reader, and
// a decision under that of who acts.
func TestTheRoutes(t *testing.T) {
	s := newSite(t, nil)
	var may []tenants.Permission
	s.http.Permit(func(_ context.Context, p tenants.Permission) bool { return slices.Contains(may, p) })
	s.http.Identify(func(r *http.Request) (context.Context, bool) {
		return identities.With(s.as("acme"), identitiesfake.Caller("acme", "ann", true)), true
	})
	s.pushes("acme", reports, "shop", true, s.clk.Now(), result{known, web, "fail", "m"}, result{quiet, db, "fail", "m"})
	s.evaluates()
	get := func(path string, want int, into any) {
		t.Helper()
		code, body := s.request(http.MethodGet, "/v1/findings"+path, "")
		if code != want {
			t.Fatalf("GET /v1/findings%s: %d %s, want %d", path, code, body, want)
		}
		if into != nil {
			if err := json.Unmarshal([]byte(body), into); err != nil {
				t.Fatal(err)
			}
		}
	}
	get("", http.StatusForbidden, nil)
	may = []tenants.Permission{tenants.ReportView}
	var list struct{ Findings []compliance.Finding }
	get("?open=true&limit=1", http.StatusOK, &list)
	if len(list.Findings) != 1 {
		t.Fatalf("a page of one is %+v", list)
	}
	var one compliance.Finding
	get("/"+list.Findings[0].ID, http.StatusOK, &one)
	if one.ID != list.Findings[0].ID || one.Title == "" {
		t.Errorf("the finding is %+v", one)
	}
	var score compliance.Score
	get("/score", http.StatusOK, &score)
	var controls struct{ Controls []compliance.Result }
	get("/controls", http.StatusOK, &controls)
	var control compliance.Result
	get("/controls/workload-04", http.StatusOK, &control)
	if score.Evaluated != 2 || len(controls.Controls) < 10 || control.State != compliance.Failed || !strings.Contains(control.Notice, "MITRE") {
		t.Errorf("the score is %+v, there are %d controls, and one is %+v; want the notice of its source with it", score, len(controls.Controls), control)
	}
	get("/trend?days=2", http.StatusOK, nil)
	for path, want := range map[string]int{"/nothing": 404, "/controls/workload-99": 404, "?limit=x": 400, "?open=x": 400, "/trend?days=0": 400} {
		get(path, want, nil)
	}
	body := `{"finding":"` + one.ID + `","risk":"accept","reason":"it goes","expires":"` + s.clk.Now().Add(time.Hour).Format(time.RFC3339) + `"}`
	if code, said := s.request(http.MethodPost, "/v1/findings/decisions", body); code != http.StatusForbidden {
		t.Errorf("a reader decides: %d %s", code, said)
	}
	may = append(may, tenants.IncidentsAct)
	if code, said := s.request(http.MethodPost, "/v1/findings/decisions", body); code != http.StatusCreated || !strings.Contains(said, `"requested"`) {
		t.Errorf("a decision is answered %d %s", code, said)
	}
	for bad, want := range map[string]int{`{`: 400, `{"finding":"x","tenant":"globex"}`: 400, strings.Replace(body, one.ID, "nothing", 1): 404, strings.Replace(body, "accept", "ignore", 1): 400} {
		if code, said := s.request(http.MethodPost, "/v1/findings/decisions", bad); code != want {
			t.Errorf("%s is answered %d %s, want %d", bad, code, said, want)
		}
	}
	var decisions struct{ Decisions []compliance.Decision }
	get("/decisions?finding="+one.ID, http.StatusOK, &decisions)
	if len(decisions.Decisions) != 1 || decisions.Decisions[0].Requester != identitiesfake.Caller("acme", "ann", true).Subject() {
		t.Errorf("the decisions are %+v", decisions)
	}
}
