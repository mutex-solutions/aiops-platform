// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	compliancerow "github.com/mutex-solutions/aiops-platform/plugins/compliance"
	policyreport "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-policyreport"
	approvalfake "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidentsfake "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// postureProcess is a signalProcess with the row of the scanners and compliance. The incidents and
// the approval floor are fakes, which the processes of a site share.
type postureProcess struct {
	*signalProcess
	c compliance.Compliance
}

type posture struct {
	cases  *incidentsfake.Fake
	floor  *approvalfake.Fake
	beside []kernel.Plugin
}

func newPosture() *posture {
	p := &posture{}
	var cases, floor kernel.Plugin
	p.cases, cases = incidentsfake.New()
	p.floor, floor = approvalfake.New()
	p.beside = []kernel.Plugin{cases, floor}
	return p
}

func (x *posture) on(t *testing.T, s *signalProcess) *postureProcess {
	t.Helper()
	p := &postureProcess{signalProcess: s}
	kerneltest.Mount(s.root, x.beside...)
	s.mount(compliancerow.Plugin, map[string]any{"evaluate": "1s"}, moduleOf(t, compliancerow.Plugin))
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/posture", Inject: []kernel.Dep{kernel.Need(compliance.Key)}, Apply: func(c *kernel.Context, _ any) error { p.c = compliance.Key.Of(c); return nil }}))
	return p
}

// push sends a payload of findings/1 to the public route, as the job in the cluster of a customer
// does.
func (p *postureProcess) push(t *testing.T, token, scanner, scope, format string, at time.Time, items ...string) {
	t.Helper()
	body := fmt.Sprintf(`{"schema":"findings/1","cluster":"prod","scanner":%q,"scope":%q,"complete":true,"takenAt":%q,"format":%q,"items":[%s]}`, scanner, scope, at.UTC().Format(time.RFC3339Nano), format, strings.Join(items, ","))
	r := httptest.NewRequest(http.MethodPost, "/v1/ingest/policyreport", bytes.NewReader([]byte(body)))
	r.Header.Set("Authorization", "Bearer "+token)
	res := p.web.Do(httpdef.Public, r)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("a push is answered %d", res.StatusCode)
	}
}

// report is a report of the first family of payloads for one workload, and scan the result of the
// second one for it. Both have the ids of the scanner and a text of ours, and one severity: the priority
// of an incident is that of what was read when it opened, which may be the push of either scanner.
func report(name string, results ...string) string {
	var list []string
	for _, r := range results {
		at, result, _ := strings.Cut(r, " ")
		policy, rule, _ := strings.Cut(at, "/")
		list = append(list, fmt.Sprintf(`{"source":"kyverno","policy":%q,"rule":%q,"result":%q,"severity":"high","message":"synthetic text of %s"}`, policy, rule, result, policy))
	}
	return fmt.Sprintf(`{"apiVersion":"openreports.io/v1alpha1","kind":"Report","metadata":{"name":%q,"namespace":"shop"},"scope":{"kind":"Deployment","namespace":"shop","name":%q},"results":[%s]}`, "r-"+name, name, strings.Join(list, ","))
}

func scan(name string, results ...string) string {
	var list []string
	for _, r := range results {
		id, status, _ := strings.Cut(r, " ")
		list = append(list, fmt.Sprintf(`{"controlID":%q,"name":"synthetic name of %s","severity":"high","status":{"status":%q}}`, id, id, status))
	}
	return fmt.Sprintf(`{"resourceID":"apps/v1/shop/Deployment/%s","controls":[%s]}`, name, strings.Join(list, ","))
}

// TestComplianceTwoReplicasOnDSN is step 5 of leg A (00-decisions.md section 7.1) on the real rows of
// sql, jobs, events, audit and signals: two processes take the pushes of two scanner families for
// two tenants at once, each twice. The score answers from the findings of both, a control that fails
// has one incident, and a text whose rule is not clean is neither shown nor stored. The process that
// evaluates may go away: the other one goes on, a fix is seen, and an acceptance that somebody signed
// leaves the score.
func TestComplianceTwoReplicasOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	signalStateful = append(slices.Clone(signalStateful), compliancerow.Plugin) // of this process alone
	x := newPosture()
	one := x.on(t, newSignalSite(t, policyreport.Plugin))
	two := x.on(t, one.replica(t, policyreport.Plugin))
	tokens := map[string]string{"acme": one.token(t, "acme"), "globex": one.token(t, "globex")}
	at := time.Now().Add(-time.Hour)
	var wg sync.WaitGroup
	for _, p := range []*postureProcess{one, two} {
		for tenant, token := range tokens {
			first := "disallow-host-path/autogen-host-path fail"
			if tenant == "globex" {
				first = "disallow-host-path/autogen-host-path pass"
			}
			wg.Go(func() {
				p.push(t, token, "kyverno", "shop", "openreports", at, report("web", first, "disallow-host-ports/autogen-host-ports-none pass", "team/labels fail"), report("cart", first))
				p.push(t, token, "kubescape", "shop", "kubescape", at, scan("web", "C-0048 failed", "C-0041 failed", "C-0044 passed", "C-0013 failed"))
				p.push(t, token, "kyverno", "_index", "", at, `"shop"`)
				p.push(t, token, "kubescape", "_index", "", at, `"shop"`)
			})
		}
	}
	wg.Wait()
	acme, globex := tenantsfake.As(t.Context(), "acme"), tenantsfake.As(t.Context(), "globex")
	is := func(p *postureProcess, tenant string, passed, evaluated, accepted int) func() bool {
		return func() bool {
			s, err := p.c.Score(tenantsfake.As(t.Context(), tenant))
			return err == nil && s.Passed == passed && s.Evaluated == evaluated && s.Accepted == accepted && len(s.Sources) == 2
		}
	}
	// workload-03 by C-0041, workload-04 by both, and network-01, which passes.
	two.until("the score of acme", is(two, "acme", 1, 3, 0))
	two.until("the score of globex", is(two, "globex", 1, 3, 0))
	open := func(tenant string) string {
		var out []string
		for _, i := range x.cases.Kept(tenant) {
			if !i.Resolved {
				out = append(out, i.Key.String()+" "+i.Priority)
			}
		}
		slices.Sort(out)
		return strings.Join(out, ", ")
	}
	one.until("the incidents", func() bool {
		return open("acme") == "control:workload-03 P3, control:workload-04 P3" && open("globex") == open("acme")
	})
	if a, b := len(x.cases.Kept("acme")), len(x.cases.Kept("globex")); a != 2 || b != 2 {
		t.Errorf("there are %d and %d incidents, want one for each control that fails", a, b)
	}
	found, err := two.c.Findings(acme, compliance.Filter{Open: true})
	if err != nil || len(found) != 6 {
		t.Fatalf("the findings are %+v, %v; want 6", found, err)
	}
	for _, f := range found {
		clean := strings.HasPrefix(f.Rule, "disallow-host-path/")
		if (f.Text != "") != clean || f.Title == "" {
			t.Errorf("a finding is shown as %+v", f)
		}
	}
	for _, query := range []string{`SELECT f::text FROM compliance.finding f`, `SELECT l::text FROM compliance.listing l`} {
		rows, err := Column(t.Context(), one.db, query)
		if err != nil || len(rows) == 0 {
			t.Fatalf("%s: %d rows, %v", query, len(rows), err)
		}
		for _, row := range rows {
			if strings.Contains(row, "synthetic name of") || strings.Contains(row, "synthetic text of team") {
				t.Errorf("the text of a rule that is not clean is stored: %s", row)
			}
		}
	}

	if err := one.root.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	later := at.Add(time.Minute)
	two.push(t, tokens["acme"], "kyverno", "shop", "openreports", later, report("web", "disallow-host-path/autogen-host-path pass", "disallow-host-ports/autogen-host-ports-none pass"))
	two.push(t, tokens["acme"], "kubescape", "shop", "kubescape", later, scan("web", "C-0048 passed", "C-0041 failed", "C-0044 passed"))
	two.until("the score after a fix", is(two, "acme", 2, 3, 0))
	two.until("the end of an incident", func() bool { return open("acme") == "control:workload-03 P3" })
	reasons := map[string]string{}
	all, err := two.c.Findings(acme, compliance.Filter{Control: "workload-04"})
	for _, f := range all {
		reasons[f.Rule+" "+f.Resource] = string(f.Reason)
	}
	if err != nil || reasons["disallow-host-path/autogen-host-path shop/Deployment/web"] != "fixed" || reasons["disallow-host-path/autogen-host-path shop/Deployment/cart"] != "gone" {
		t.Errorf("the findings closed for %v, %v; want the one that passes fixed and the one that is not listed gone", reasons, err)
	}

	left, err := two.c.Findings(acme, compliance.Filter{Control: "workload-03", Open: true})
	if err != nil || len(left) != 1 {
		t.Fatalf("what is left is %+v, %v", left, err)
	}
	d, err := two.c.Request(acme, identitiesfake.Caller("acme", "ann", true), compliance.RiskRequest{Finding: left[0].ID, Risk: compliance.Accept, Reason: "the proxy of the node needs it", Expires: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	two.directory.Bind("acme", "fake#person-1", tenants.Approver) // whom the floor asks for again before it counts
	if err := x.floor.Approve("acme", d.Approval); err != nil {
		t.Fatal(err)
	}
	two.until("the score with a risk accepted", is(two, "acme", 2, 2, 1))
	two.until("the end of the last incident", func() bool { return open("acme") == "" })
	if s, err := two.c.Score(globex); err != nil || s.Passed != 1 || s.Evaluated != 3 || s.Accepted != 0 {
		t.Errorf("the score of the other tenant is %+v, %v; want it as it was", s, err)
	}
	var events int
	if err := two.admin.QueryRow(t.Context(), `SELECT count(*) FROM audit_chain.audit_event WHERE tenant_id = 'acme' AND action IN ('risk.requested', 'risk.signed')`).Scan(&events); err != nil || events != 2 {
		t.Errorf("the chain has %d records of the decision, %v; want 2", events, err)
	}
}
