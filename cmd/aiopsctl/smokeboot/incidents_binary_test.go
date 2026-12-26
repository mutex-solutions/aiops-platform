// SPDX-License-Identifier: Apache-2.0

package smokeboot_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// inbox is a web server that keeps what notifier-webhook posts, each as "<class> <kind> <title>".
type inbox struct {
	*httptest.Server
	mu  sync.Mutex
	got []string
	all string
}

func newInbox(t *testing.T) *inbox {
	b := &inbox{}
	b.Server = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var n struct {
			Class string `json:"class"`
			Kind  string `json:"kind"`
			Title string `json:"title"`
		}
		_ = json.Unmarshal(raw, &n)
		b.mu.Lock()
		defer b.mu.Unlock()
		b.got, b.all = append(b.got, strings.Join([]string{n.Class, n.Kind, n.Title}, " ")), b.all+string(raw)+"\n"
	}))
	t.Cleanup(b.Close)
	return b
}

// of returns the messages that begin with prefix.
func (b *inbox) of(prefix string) (out []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, m := range b.got {
		if strings.HasPrefix(m, prefix) {
			out = append(out, m)
		}
	}
	return out
}

// TestIncidentsOnTheBinary: on the built binary, with the rows of the release and aiops-base,
// aiops-datasources and aiops-pillars-mvp, alerts come in over the webhook of the alert router and
// become incidents: one opens on the entity of its rule, one joins it and lifts it to the threshold,
// which is one page, each with its rule on the timeline; the gate incident/investigate lets the run go
// to the dispatcher of the harnesses, of which this composition turns off the only one; a person merges and resolves
// with aiopsctl; a storm of another tenant is one incident that nobody investigates; and neither
// tenant sees the other's.
func TestIncidentsOnTheBinary(t *testing.T) {
	s := newLifecycleSite(t)
	s.bundles = "aiops-datasources, aiops-pillars-mvp, "
	in := newInbox(t)
	o := harness.NewOperators(t)
	amy, eve := o.Subject("default", "amy"), o.Subject("acme", "eve")
	const both, worker = "[api, worker]", "[worker]"
	p := s.boot("[default, acme]", "{}", "{}", o.Rows(both, "default", "acme"),
		fmt.Sprintf("    - {id: pages-probe, plugin: aiops-test/pages-probe, roles: %s, config: {address: %q}}\n", worker, in.URL+"/page"),
		"- {id: notifications, config: {digest: 1s, pace: {perSecond: 100}}}\n",
		fmt.Sprintf("- {id: notifier-webhook, config: {receives: [incidents, digests, pages], url: %q}}\n", in.URL),
		"- {id: agent-runs, config: {cold: 1s}}\n- {id: harness-native, enabled: false}\n",
		"- {id: storm-mode, config: {alertsPerMinute: 30}}\n",
		fmt.Sprintf("- {id: tenant-directory, config: {admins: [{subject: %q, role: tenant-admin}, {subject: %q, role: operator}]}}\n", amy, amy))
	s.until("the sagas", time.Minute, s.saga, "acme"+made+"1 ", "default"+made+"1 ")
	if got, ok := p.Until(time.Minute, func(got harness.Snapshot) bool {
		for _, row := range []string{"signal-core", "signal-ingest-generic-json", "signal-ingest-alert-webhook", "correlate", "storm-mode", "casefile", "router", "paging", "pillar-compliance:compliance", "pages-probe", "agent-runs", "pillar-incident", "context-pack", "rca-contract", "content", "pillar-incident:tool-runbook-fetch", "tool-oncall-who", "operators-default", "operators-acme"} {
			if got.RowState(row) != "ACTIVE" {
				return false
			}
		}
		return true
	}); !ok {
		t.Fatalf("the rows are not ACTIVE: %+v", got.State.Rows)
	}
	if err := smokeboot.Exec(t.Context(), s.db, "INSERT INTO tenant_directory.tenant_binding SELECT 'acme', '"+eve+"', role, now() FROM unnest(ARRAY['tenant-admin', 'operator']) role"); err != nil {
		t.Fatal(err)
	}
	person, other := o.At(p, "default", "amy"), o.At(p, "acme", "eve")
	url, token := person.Site()
	ask := func(who harness.Operator, route, body string, code int, to any) {
		t.Helper()
		got, text := who.Ask(route, body)
		if got != code {
			t.Fatalf("%s = %d %s, want %d", route, got, text, code)
		}
		if to != nil {
			if err := json.Unmarshal([]byte(text), to); err != nil {
				t.Fatalf("%s answers %s: %v", route, text, err)
			}
		}
	}
	// posts sends the alerts as the alert router does, with the token of the tenant.
	posts := func(who harness.Operator) func(status string, alerts ...map[string]string) {
		var made struct{ Token string }
		ask(who, "POST /v1/admin/signals/tokens", `{"name":"router"}`, 201, &made)
		return func(status string, alerts ...map[string]string) {
			t.Helper()
			var list []map[string]any
			for _, labels := range alerts {
				list = append(list, map[string]any{"status": status, "labels": labels, "annotations": map[string]string{"summary": "It is " + labels["alertname"]}, "startsAt": "2026-01-02T03:04:05Z", "endsAt": map[string]string{"firing": "0001-01-01T00:00:00Z", "resolved": "2026-01-02T03:14:05Z"}[status], "fingerprint": labels["alertname"]})
			}
			body, err := json.Marshal(map[string]any{"version": "4", "status": status, "alerts": list, "groupKey": status, "truncatedAlerts": 0})
			if err != nil {
				t.Fatal(err)
			}
			r, err := http.NewRequestWithContext(t.Context(), "POST", url+"/v1/ingest/signal-ingest-alert-webhook", bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set("Authorization", "Bearer "+made.Token)
			res, err := http.DefaultClient.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != 200 {
				said, _ := io.ReadAll(res.Body)
				t.Fatalf("the payload is answered %d %s", res.StatusCode, said)
			}
		}
	}
	mine, theirs := posts(person), posts(other)
	// The tenant default binds the provider of the test distribution, and the other one none.
	ask(person, "PUT /v1/oncall/bindings", `{"provider":"probe","policy":"one-person"}`, 204, nil)
	list := func(who harness.Operator, query string) (out []incidents.Record) {
		t.Helper()
		var page struct{ Incidents []incidents.Record }
		ask(who, "GET /v1/incidents"+query, "", 200, &page)
		return page.Incidents
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(time.Minute); !ok(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s did not come; the incidents are %+v, and the inbox has %q", what, list(person, ""), in.of(""))
			}
		}
	}
	timeline := func(id string) (out []string) {
		t.Helper()
		var page struct{ Entries []incidents.Entry }
		ask(person, "GET /v1/incidents/"+id+"/timeline", "", 200, &page)
		for _, e := range page.Entries {
			out = append(out, strings.TrimSpace(e.Kind+" "+e.Rule)+": "+e.Text)
		}
		return out
	}
	has := func(id, part string) bool {
		return slices.ContainsFunc(timeline(id), func(l string) bool { return strings.Contains(l, part) })
	}

	// The rule workload-replicas-short opens the incident of its workload below the threshold.
	const web = "workload:c1/shop/Deployment/web"
	alert := func(name, kind string) map[string]string {
		return map[string]string{"alertname": name, "severity": "warning", "cluster": "c1", "namespace": "shop", "workload_kind": "Deployment", "workload": "web", "rule_id": name, "rule_pack": "kubernetes-workload", "signal_type": kind}
	}
	mine("firing", alert("workload-replicas-short", "degraded"))
	until("the first incident", func() bool { return len(list(person, "")) == 1 })
	first := list(person, "")[0]
	if first.Key.String() != web || first.Priority != "P3" || first.Policy != "automatic" {
		t.Errorf("the incident is %+v", first)
	}
	// The gate allows its run, which the dispatcher of the harnesses then holds, as it has none.
	until("the run to reach the dispatcher", func() bool {
		return has(first.ID, "The investigation waits: the harness is not active: harness-native")
	})
	if !has(first.ID, "incident.opened open: The incident opens on "+web) || len(in.of("page ")) != 0 {
		t.Errorf("the timeline is %q, and the pages are %q", timeline(first.ID), in.of("page "))
	}
	// The rule workload-down joins it and lifts it to the threshold: one page. The third pages nobody.
	mine("firing", alert("workload-down", "down"))
	until("the page", func() bool { return has(first.ID, "One page is out by the provider probe") })
	mine("firing", alert("workload-crash-loop", "failing"))
	until("the third alert", func() bool { return list(person, "")[0].Total == 3 })
	if !has(first.ID, "incident.joined join: The rule join brings the alert workload-down") || !has(first.ID, "priority.raised refresh: The priority rises from P3 to P2") {
		t.Errorf("the timeline is %q", timeline(first.ID))
	}

	// An alert that nothing places waits for a person, who merges it with aiopsctl.
	mine("firing", map[string]string{"alertname": "Odd", "severity": "critical", "job": "node"})
	until("the unmapped incident and its page", func() bool {
		all := list(person, "?open=true")
		return len(all) == 2 && has(all[0].ID, "One page is out by the provider probe")
	})
	odd := list(person, "?open=true")[0]
	if odd.Policy != "on-demand" || has(odd.ID, "investigation") {
		t.Errorf("the unmapped incident is %+v with the timeline %q", odd, timeline(odd.ID))
	}
	// The beat of the dead-man watch opens nothing, and paging has it.
	mine("firing", map[string]string{"alertname": "Watchdog", "severity": "info"})
	until("the beat", func() bool {
		var on struct {
			Providers []string
			Watch     struct{ Beat time.Time }
		}
		ask(person, "GET /v1/oncall", "", 200, &on)
		return !on.Watch.Beat.IsZero() && slices.Equal(on.Providers, []string{"probe"})
	})
	d, err := testdist.Distribution()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir() // which trusts the distribution and has nothing else: the profile is the shipped one
	trusted.Write(t, home, d.Signed)
	ctl := func(argv ...string) string {
		t.Helper()
		var out, said bytes.Buffer
		if code := aiopsctl.Run(t.Context(), append([]string{"incident"}, argv...), aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &said, Dir: home, Files: os.DirFS("/"),
			Environ: []string{"AIOPS_HOME=" + home, "PWD=" + home, "AIOPS_API_URL=" + url, "AIOPS_API_TOKEN=" + token}},
			aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Limits: boot.DefaultLimits(), Shipped: d.Shipped, Suites: packSuites}); code != 0 {
			t.Errorf("aiopsctl incident %q: exit %d, %s", argv, code, said.String())
		}
		return out.String()
	}
	if out := ctl("list"); strings.Count(out, "\n") != 3 || !strings.Contains(out, odd.ID) || !strings.Contains(out, first.ID) {
		t.Errorf("incident list prints\n%s", out)
	}
	ctl("ack", first.ID)
	until("the notice of the acknowledgement", func() bool {
		return has(first.ID, "The page is acknowledged by "+amy) && len(in.of("incident paging.acked Acknowledged: P2")) == 1
	})
	ctl("merge", odd.ID, "--into", first.ID)
	if out := ctl("show", first.ID); !strings.Contains(out, "alerts, 4 of 4 fire") || !strings.Contains(out, "it waits: the harness is not active") {
		t.Errorf("incident show prints\n%s", out)
	}
	ctl("resolve", first.ID, "--fix", "the image was rolled back")
	if out := ctl("timeline", first.ID); !strings.Contains(out, "A person resolves the incident ("+amy+")") || !strings.Contains(out, "the image was rolled back") {
		t.Errorf("incident timeline prints\n%s", out)
	}
	until("the notice of the end", func() bool {
		return strings.Contains(strings.Join(in.of("incident incident.resolved"), ""), "Resolved: workload-replicas-short on "+web)
	})
	if got := in.of("page "); len(got) != 2 {
		t.Errorf("the pages are %q, want one for each of the two incidents", got)
	}
	if got := in.of("incident incident.opened"); len(got) != 2 {
		t.Errorf("the notices of an opening are %q, want two", got)
	}

	// A burst of the other tenant is one incident and one digest.
	var burst []map[string]string
	for i := range 60 {
		burst = append(burst, map[string]string{"alertname": fmt.Sprint("burst-", i), "severity": "warning", "job": "node"})
	}
	theirs("firing", burst...)
	until("the storm", func() bool {
		return slices.ContainsFunc(list(other, "?open=true"), func(r incidents.Record) bool { return strings.HasPrefix(r.Key.String(), "storm:") && r.Total >= 25 })
	})
	all := list(other, "?open=true&limit=1000")
	storm := all[slices.IndexFunc(all, func(r incidents.Record) bool { return strings.HasPrefix(r.Key.String(), "storm:") })]
	if storm.Policy != "never" || storm.Total+len(all)-1 != 60 {
		t.Errorf("of 60 alerts %d are in the storm %+v, and %d incidents stand beside it", storm.Total, storm, len(all)-1)
	}
	if code, text := other.Ask("POST /v1/incidents/"+storm.ID+"/ack", ""); code != 404 || !strings.Contains(text, "no page is open") {
		t.Errorf("an acknowledgement where nobody is paged is answered %d %s, want 404", code, text)
	}
	if code, text := other.Ask("POST /v1/incidents/"+storm.ID+":investigate", ""); code != 409 {
		t.Errorf("a run on the storm is answered %d %s, want 409", code, text)
	}
	until("the digest of the storm", func() bool { return len(in.of("digest incident.opened")) == 1 })

	// Each tenant has its own.
	if code, _ := person.Ask("GET /v1/incidents/"+storm.ID, ""); code != 404 {
		t.Errorf("the incident of another tenant is answered %d", code)
	}
	if mine := list(person, "?limit=1000"); len(mine) != 2 {
		t.Errorf("after the burst of the other tenant this one has %d incidents", len(mine))
	}
	s.is("the open incidents on one key", "SELECT count(*)::text FROM (SELECT 1 FROM casefile.incident WHERE open GROUP BY tenant_id, correlation_key HAVING count(*) > 1) twice", "0")
	s.stop(p)
}
