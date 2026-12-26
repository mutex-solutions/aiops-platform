// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	agentruns "github.com/mutex-solutions/aiops-platform/plugins/agent-runs"
	"github.com/mutex-solutions/aiops-platform/plugins/casefile"
	"github.com/mutex-solutions/aiops-platform/plugins/correlate"
	"github.com/mutex-solutions/aiops-platform/plugins/router"
	alertwebhook "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-alert-webhook"
	stormmode "github.com/mutex-solutions/aiops-platform/plugins/storm-mode"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	harnessworld "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// incidentRows are the rows on the way from a stored signal to an answer on an incident.
var incidentRows = []kernel.Plugin{agentruns.Plugin, casefile.Plugin, router.Plugin, correlate.Plugin, stormmode.Plugin}

// incidentProcess is a process with signal-core, correlate, storm-mode, casefile, router and agent-runs
// over the real rows of the stores. The models, the tools and the notifiers are fakes or absent, and
// the harness is of the test.
type incidentProcess struct {
	*signalProcess
	inc incidents.Incidents
}

func newIncidentProcess(t *testing.T, s *secretsSite, h harnesses.Harness) *incidentProcess {
	t.Helper()
	s.launcher.Flags = map[string]string{"role": "all"}
	harnessworld.Over(t, s.root, s.directory, s.rows) // with the pillar incident
	p := &incidentProcess{signalProcess: newSignalProcess(t, s, alertwebhook.Plugin, incidentRows...)}
	if err := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "harness-native"}).Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/harness", Inject: []kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(incidents.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			p.inc = incidents.Key.Of(c)
			return harnesses.Key.Of(c).Register(c, "harness-native", h)
		}}), nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return p
}

// answering is a harness that says a finding and answers. It holds its run while held is not closed.
type answering struct{ held chan struct{} }

func (answering) Describe() *harnesses.Descriptor {
	return &harnesses.Descriptor{ID: "test/answering", Version: "1", Kinds: harnesses.Kinds()}
}

func (a answering) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	if err := out.Send(&harnesses.Step{Run: req.Run.ID, Message: &harnesses.Message{Text: "I look at " + req.Task.Subject}}); err != nil {
		return err
	}
	select {
	case <-a.held:
	case <-ctx.Done():
		return ctx.Err()
	}
	return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: "It is " + req.Task.Trigger, StoppedBy: harnesses.Done}})
}

// TestIncidentsOnDSN: two processes read the alerts of two tenants, which name the same entities. Each
// entity of each tenant has one incident, whichever process opened it, and one run of its own, whose
// answer is behind once another alert has joined; a person has it investigated again; an incident ends
// with its last alert; and no tenant has anything of the other.
func TestIncidentsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	h := answering{make(chan struct{})}
	first := newSecretsSite(t, append(append([]kernel.Plugin{}, signalStateful...), incidentRows...)...)
	one := newIncidentProcess(t, first, h)
	other := one.peer(t, kekKey('k'))
	comp, rows := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	kerneltest.Mount(other.root, rows)
	other.rows = comp
	two := newIncidentProcess(t, other, h)

	const payloads, each, services = 12, 4, 2 // as many incidents as a tenant has runs at a time
	tokens := map[string]string{"acme": one.token(t, "acme"), "globex": one.token(t, "globex")}
	alert := func(i int) map[string]string {
		return map[string]string{"alertname": fmt.Sprint("A", i), "severity": "warning", "service": fmt.Sprint("s", i%services), "namespace": "shop", "cluster": "prod"}
	}
	posts := func(p *incidentProcess, tenant, name string, sets ...map[string]string) {
		if code, _, _ := p.posts(t, tokens[tenant], alertsPayload(name, 0, sets...)); code != http.StatusOK {
			t.Errorf("a payload of %s is answered %d", tenant, code)
		}
	}
	var wg sync.WaitGroup
	for i := range payloads { // each names every service, so all of them are after the same two incidents
		for _, tenant := range []string{"acme", "globex"} {
			wg.Go(func() {
				posts([]*incidentProcess{one, two}[i%2], tenant, fmt.Sprint("p", i), alert(0), alert(1), alert(2), alert(3))
			})
		}
	}
	wg.Wait()
	list := func(tenant string) []incidents.Record {
		t.Helper()
		all, err := two.inc.List(tenantsfake.As(t.Context(), tenant), incidents.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	total := func(tenant string) (n int) {
		for _, r := range list(tenant) {
			n += r.Total
		}
		return n
	}
	one.until("every alert to join", func() bool { return total("acme") == payloads*each && total("globex") == payloads*each })
	for _, tenant := range []string{"acme", "globex"} {
		if all := list(tenant); len(all) != services {
			t.Errorf("%s has %d incidents, want one for each of the %d services: %+v", tenant, len(all), services, all)
		}
	}
	get := func(tenant, id string) incidents.Record {
		t.Helper()
		r, err := one.inc.Get(tenantsfake.As(t.Context(), tenant), id)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// Each tenant has two runs at a time, which are held here. One more alert joins an incident meanwhile.
	var going incidents.Record
	one.until("a run to go on", func() bool {
		for _, r := range list("acme") {
			if r.State == incidents.Investigating {
				going = r
			}
		}
		return going.ID != ""
	})
	service := strings.TrimPrefix(going.Key.String(), "service:prod/shop/s")
	posts(two, "acme", "late", map[string]string{"alertname": "Late", "severity": "critical", "service": "s" + service, "namespace": "shop", "cluster": "prod"})
	one.until("the alert to join", func() bool { return get("acme", going.ID).Total == payloads*each/services+1 })
	close(h.held)
	one.until("every run to end", func() bool {
		for _, tenant := range []string{"acme", "globex"} {
			for _, r := range list(tenant) {
				if r := get(tenant, r.ID); len(r.Runs) != 1 || r.Runs[0].State != incidents.RunComplete || r.State != incidents.Open {
					return false
				}
			}
		}
		return true
	})
	behind := get("acme", going.ID)
	// The run began while the payloads of its incident still came, or after them, and before the late one.
	if run := behind.Runs[0]; run.AlertsAfter < 1 || !strings.HasSuffix(run.Uncovered(), "arrived after this analysis started and are not accounted for.") || run.Text != "It is "+going.Key.String() || behind.Priority != "P2" {
		t.Errorf("the incident at %s has the run %+v, want the marker of the alert that came meanwhile", behind.Priority, run)
	}
	acme, globex := tenantsfake.As(t.Context(), "acme"), tenantsfake.As(t.Context(), "globex")
	again, err := two.inc.Investigate(acme, identitiesfake.Caller("acme", "amy", true), going.ID)
	if err != nil {
		t.Fatal(err)
	}
	one.until("the second run", func() bool {
		r := get("acme", going.ID)
		return len(r.Runs) == 2 && r.Runs[0].ID == again.ID && r.Runs[0].State == incidents.RunComplete && r.Runs[0].Uncovered() == ""
	})
	lines, err := one.inc.Timeline(acme, going.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for i, l := range lines {
		if l.Seq != i+1 {
			t.Errorf("the line %d has the number %d", i+1, l.Seq)
		}
		if l.Kind == incidents.TopicFinding && l.Text == "I look at "+incidents.Subject(going.ID) {
			found++
		}
	}
	if found != 2 {
		t.Errorf("%d findings are on the timeline, want one of each run", found)
	}

	// The tenant ends its alerts, and the incidents of the other stay.
	for i := range payloads {
		body := strings.ReplaceAll(string(alertsPayload(fmt.Sprint("p", i), 0, alert(0), alert(1), alert(2), alert(3))), `"firing"`, `"resolved"`)
		if code, _, _ := one.posts(t, tokens["acme"], []byte(body)); code != http.StatusOK {
			t.Fatalf("a payload is answered %d", code)
		}
	}
	one.until("the incidents to end", func() bool {
		n, err := one.inc.CountOpen(acme, going.Key.Kind())
		return err == nil && n == 1 // the late alert fires still
	})
	if n, err := one.inc.CountOpen(globex, going.Key.Kind()); err != nil || n != services {
		t.Errorf("the other tenant has %d open incidents, %v", n, err)
	}
	if _, err := one.inc.Get(globex, going.ID); err == nil {
		t.Error("a tenant reads the incident of another one")
	}
	// Every table has the rows of both tenants, and the runtime role sees those of one at a time.
	var rowsOf int
	if err := one.admin.QueryRow(t.Context(), `SELECT count(DISTINCT tenant_id) FROM casefile.incident_event`).Scan(&rowsOf); err != nil || rowsOf != 2 {
		t.Errorf("the timelines are of %d tenants, %v", rowsOf, err)
	}
}
