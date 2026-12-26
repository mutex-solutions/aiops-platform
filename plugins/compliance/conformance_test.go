// SPDX-License-Identifier: Apache-2.0

package compliance_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	compliancerow "github.com/mutex-solutions/aiops-platform/plugins/compliance"
	approvalfake "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0/conformance"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	incidentsfake "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	signalsfake "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The scanners of the shipped table, and three rules of one of them.
const (
	reports = "kyverno"
	scans   = "kubescape"
	known   = "disallow-host-path/host-path"                  // workload-04, and clean
	quiet   = "restrict-image-registries/validate-registries" // supply-02, and not clean
	foreign = "require-ns-labels/check-team"                  // of nobody
)

// site is one process with the row over the fakes of what it needs, and a database.
type site struct {
	testing.TB
	root     *kernel.Root
	fiber    *kernel.Fiber
	http     *httpfake.Fake
	clk      *clockfake.Clock
	jobs     *jobsfake.Fake
	signals  *signalsfake.Fake
	floor    *approvalfake.Fake
	cases    *incidentsfake.Fake
	rows     *compositionfake.Reader // the committed composition, which has approval
	db       driver.Driver
	out      events.Events
	audit    audit.Audit
	series   metrics.Metrics
	c        compliance.Compliance
	relay    func() error
	evaluate time.Duration
	beside   map[string]*kernel.Fiber // the providers that the row does without
}

func newSite(t testing.TB, cfg map[string]any) *site {
	t.Helper()
	s := &site{TB: t, root: kerneltest.New(t), evaluate: time.Minute, beside: map[string]*kernel.Fiber{}}
	db := sqlfake.For(t, compliancerow.Plugin)
	var web, clk, work, sender, floor, cases kernel.Plugin
	s.http, web = httpfake.New()
	s.clk, clk = clockfake.New()
	s.jobs, work = jobsfake.NewWith(s.clk.Now)
	s.signals, sender = signalsfake.New()
	s.floor, floor = approvalfake.New()
	s.cases, cases = incidentsfake.New()
	rows, tree := compositionfake.New()
	s.rows = rows
	s.commits(composition.Row{ID: "approval", Plugin: "aiops/approval"})
	outbox, relay := eventsfake.New()
	_, chain := auditfake.New()
	_, gauges := metricsfake.New()
	for _, p := range []kernel.Plugin{floor, cases} {
		s.beside[p.ID] = s.root.Plugin(p, nil)
	}
	kerneltest.Mount(s.root, web, clk, work, sender, tree, relay, chain, gauges, db.Plugin,
		kernel.Define(kernel.Plugin{ID: "test/scanner", Inject: []kernel.Dep{kernel.Need(signals.Key)}, Apply: func(c *kernel.Context, _ any) error {
			return signals.Key.Of(c).Register(c, "scanner", signals.Reader(c, &signals.RouteList{Routes: []signals.Route{{Family: "findings", Auth: signals.Bearer()}}},
				func(raw *signals.RawGroup) (*signals.Parsed, error) {
					var p signals.Parsed
					return &p, signals.Decode(raw.Body, &p)
				}))
		}}))
	s.fiber = s.root.Plugin(compliancerow.Plugin, cfg)
	if err := s.fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(compliance.Key), kernel.Need(events.Key), kernel.Need(audit.Key), kernel.Need(metrics.Key), kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error {
			s.c, s.out, s.audit, s.series, s.db = compliance.Key.Of(c), events.Key.Of(c), audit.Key.Of(c), metrics.Key.Of(c), driver.DriverKey.Of(c)
			return nil
		}}))
	s.relay = func() error { _, err := outbox.RunDue(t.Context()); return err }
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

// commits makes rows the committed composition.
func (s *site) commits(rows ...composition.Row) {
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: rows})
}

func (s *site) unload(id string) {
	s.Helper()
	if err := s.beside[id].Dispose(s.Context()); err != nil {
		s.Fatal(err)
	}
	if err := s.root.Settle(s.Context()); err != nil {
		s.Fatal(err)
	}
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

// result is what a scanner says of a resource: a result of the list, or "excepted" for a skip that it
// calls an exception.
type result struct{ rule, resource, result, message string }

// pushes sends one payload of a scope, as the job in the cluster of the customer does, and has it
// taken in. It evaluates nothing.
func (s *site) pushes(tenant, scanner, scope string, complete bool, at time.Time, results ...result) {
	s.Helper()
	s.delivers(tenant, listing(scanner, scope, complete, at, results...))
}

func listing(scanner, scope string, complete bool, at time.Time, results ...result) signals.Parsed {
	p := signals.Parsed{CompleteSnapshot: complete, Snapshot: &signals.Snapshot{Cluster: "prod", Scanner: scanner, Scope: scope, TakenAt: at}}
	if scope == signals.IndexScope {
		for _, r := range results {
			p.Snapshot.Scopes = append(p.Snapshot.Scopes, r.resource)
		}
		results = nil
	}
	for _, r := range results {
		id := scanner + r.rule + r.resource
		state := signals.Firing
		excepted := r.result == "excepted"
		if excepted {
			r.result = "skip"
		}
		if r.result == "pass" || r.result == "skip" {
			state = signals.Resolved
		}
		p.Signals = append(p.Signals, signals.Signal{Kind: signals.Finding, State: state, SourceID: id, IdempotencyKey: id,
			Finding: &signals.FindingDetail{Rule: r.rule, Result: r.result, Severity: "medium", Resource: r.resource, Message: r.message, Excepted: excepted}})
	}
	return p
}

func (s *site) delivers(tenant string, p signals.Parsed) {
	s.Helper()
	s.emits(tenant, p)
	if err := s.relay(); err != nil {
		s.Fatal(err)
	}
}

func (s *site) emits(tenant string, p signals.Parsed) {
	s.Helper()
	body, err := json.Marshal(p)
	if err != nil {
		s.Fatal(err)
	}
	g, err := s.signals.Deliver(s.as(tenant), "scanner", body)
	if err != nil {
		s.Fatal(err)
	}
	said, _ := json.Marshal(signals.Received{Group: g.ID, Row: "scanner", Findings: len(g.Signals), Snapshot: g.Snapshot != nil})
	if err := s.db.InTx(s.as(tenant), func(tx sql.Tx) error {
		return s.out.EmitTx(tx, events.Event{Topic: signals.TopicReceived, Payload: said})
	}); err != nil {
		s.Fatal(err)
	}
}

// evaluates lets the time of an evaluation come, and runs it.
func (s *site) evaluates() {
	s.Helper()
	s.clk.Advance(s.evaluate)
	if _, err := s.jobs.RunDue(s.Context()); err != nil {
		s.Fatal(err)
	}
}

func (s *site) score(tenant string) compliance.Score {
	s.Helper()
	got, err := s.c.Score(s.as(tenant))
	if err != nil {
		s.Fatal(err)
	}
	return got
}

func (s *site) findings(f compliance.Filter) []compliance.Finding {
	s.Helper()
	got, err := s.c.Findings(s.as("acme"), f)
	if err != nil {
		s.Fatal(err)
	}
	return got
}

// states prints the findings of acme, each as "<rule> <resource> <open or why it is closed>".
func (s *site) states() string {
	s.Helper()
	var out []string
	for _, f := range s.findings(compliance.Filter{}) {
		state := string(f.Reason)
		if f.Open {
			state = "open"
		}
		out = append(out, f.Rule+" "+f.Resource+" "+state)
	}
	return sorted(out)
}

func (s *site) request(method, path, body string) (int, string) {
	s.Helper()
	res := s.http.Do(httpdef.Public, httptest.NewRequest(method, path, strings.NewReader(body)))
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		s.Fatal(err)
	}
	return res.StatusCode, string(raw)
}

// The suite of the definition runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountCompliance) }

// MountCompliance is the mount that step 5 of plugin check looks up by its name.
func MountCompliance(t *testing.T) (*kernel.Fiber, conformance.Site, *kernel.Root) {
	s := newSite(t, nil)
	says := func(what string) func(tenant, rule, resource string) {
		return func(tenant, rule, resource string) {
			scope, _, _ := strings.Cut(resource, "/")
			s.pushes(tenant, reports, scope, false, s.clk.Now(), result{rule, resource, what, "the scanner says why"})
			s.evaluates()
		}
	}
	return s.fiber, conformance.Site{Fail: says("fail"), Pass: says("pass"),
		Sign: func(tenant, ticket string, yes bool) error {
			vote := s.floor.Deny
			if yes {
				vote = s.floor.Approve
			}
			if err := vote(tenant, ticket); err != nil {
				return fmt.Errorf("the vote: %w", err)
			}
			s.evaluates()
			return nil
		},
		Advance: func(d time.Duration) { s.clk.Advance(d); s.evaluates() },
		Now:     s.clk.Now, Known: known, Quiet: quiet, Foreign: foreign}, s.root
}
