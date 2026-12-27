// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/correlate"
	alertwebhook "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-alert-webhook"
	stormmode "github.com/mutex-solutions/aiops-platform/plugins/storm-mode"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	incidentsfake "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// placingSite is a site whose alerts the rows correlate and storm-mode place. The incidents are of the
// fake, which takes the placements from the event signal.received, as casefile does.
type placingSite struct {
	*signalProcess
	inc       *incidentsfake.Fake
	incidents kernel.Plugin
}

func newPlacingSite(t *testing.T) *placingSite {
	t.Helper()
	inc, ip := incidentsfake.New()
	stateful := append(append([]kernel.Plugin{}, signalStateful...), stormmode.Plugin)
	p := &placingSite{newSignalProcess(t, newSecretsSite(t, stateful...), alertwebhook.Plugin, ip, correlate.Plugin, stormmode.Plugin), inc, ip}
	p.mount(kernel.Define(kernel.Plugin{ID: "aiops-test/subscriber", Inject: []kernel.Dep{kernel.Need(events.Key), kernel.Need(signals.Key)}, Apply: func(c *kernel.Context, _ any) error {
		reg := signals.Key.Of(c)
		return events.Key.Of(c).Subscribe(c, signals.TopicReceived, func(ctx context.Context, e events.Event) error {
			var r signals.Received
			if err := json.Unmarshal(e.Payload, &r); err != nil {
				return err
			}
			g, err := reg.Group(ctx, r.Group)
			if err != nil {
				return err
			}
			h, _ := tenants.FromContext(ctx)
			for _, s := range g.Signals {
				inc.Apply(h.Tenant(), s.Placement)
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			p.told = append(p.told, h.Tenant()+" "+r.Group)
			return nil
		})
	}}), nil, launch.ModuleInfo{ID: "aiops-test/subscriber", Scope: "aiops-test/subscriber"})
	return p
}

// replica is a second process of the site, whose workers place alerts as well and know the same
// incidents.
func (p *placingSite) replica(t *testing.T) *signalProcess {
	t.Helper()
	s := p.peer(t, kekKey('k'))
	comp, rows := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	kerneltest.Mount(s.root, rows)
	return newSignalProcess(t, s, alertwebhook.Plugin, p.incidents, correlate.Plugin, stormmode.Plugin)
}

// alertsPayload is a payload of the alert router with an alert for each set of labels, whose
// fingerprint is its place in the list.
func alertsPayload(name string, omitted int, sets ...map[string]string) []byte {
	type alert struct {
		Status      string            `json:"status"`
		Labels      map[string]string `json:"labels"`
		StartsAt    time.Time         `json:"startsAt"`
		Fingerprint string            `json:"fingerprint"`
	}
	list := []alert{}
	for i, labels := range sets {
		list = append(list, alert{"firing", labels, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), fmt.Sprintf("%s-%d", name, i)})
	}
	out, err := json.Marshal(map[string]any{"version": "4", "truncatedAlerts": omitted, "alerts": list, "groupKey": name})
	if err != nil {
		panic(err)
	}
	return out
}

// TestPlacementOnDSN: an alert of each rule that ships, with the labels that ADR-026 decision 2
// gives it, comes in by the row of the alert router with no map of a tenant, and is placed on the
// entity of its rule with the priority of its type. Beside them the beat, which belongs nowhere, and
// alerts of other senders.
func TestPlacementOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	p := newPlacingSite(t)
	workload := map[string]string{"cluster": "c1", "namespace": "shop", "workload_kind": "Deployment", "workload": "web"}
	node := map[string]string{"cluster": "c1", "node": "n1"}
	host := map[string]string{"fleet_collector_id": "acme.7f3c"}
	var sets []map[string]string
	var want []string
	add := func(labels map[string]string, placed string, more ...string) {
		set := map[string]string{"alertname": "A", "severity": "warning"}
		for k, v := range labels {
			set[k] = v
		}
		for i := 0; i < len(more); i += 2 {
			set[more[i]] = more[i+1]
		}
		sets, want = append(sets, set), append(want, placed)
	}
	const onWorkload, onNode, onHost = "workload:c1/shop/Deployment/web", "host:k8s/c1/n1", "host:agent/acme.7f3c"
	for _, r := range [][3]string{{"workload-down", "down", "P2"}, {"workload-replicas-short", "degraded", "P3"}, {"workload-rollout-stuck", "failing", "P3"}, {"workload-crash-loop", "failing", "P3"}, {"workload-job-failed", "failing", "P3"}} {
		add(workload, onWorkload+" "+r[2]+" automatic", "rule_id", r[0], "rule_pack", "kubernetes-workload", "signal_type", r[1])
	}
	for _, r := range [][3]string{{"down", "down", "P2"}, {"filesystem-space", "saturated", "P3"}, {"memory", "saturated", "P3"}, {"filesystem-read-only", "faulty", "P3"}, {"clock-drift", "faulty", "P3"}} {
		add(host, onHost+" "+r[2]+" automatic", "rule_id", "host-"+r[0], "rule_pack", "host-basics", "signal_type", r[1])
		add(node, onNode+" "+r[2]+" automatic", "rule_id", "node-"+r[0], "rule_pack", "host-basics", "signal_type", r[1])
	}
	add(nil, "  ", "alertname", "Watchdog", "service", "alerting")
	add(nil, "service:prod/shop/cart P2 automatic", "service_name", "cart", "environment", "prod", "k8s_namespace_name", "shop", "severity", "critical")
	add(nil, "unmapped: P3 on-demand", "job", "node", "instance", "db01:9100", "cluster", "c1")
	if code, _, _ := p.posts(t, p.token(t, "acme"), alertsPayload("rules", 0, sets...)); code != http.StatusOK {
		t.Fatalf("the payload is answered %d", code)
	}
	p.until("the incidents", func() bool { return len(p.events()) == 1 })
	acme := tenantsfake.As(t.Context(), "acme")
	for i, w := range want {
		s, err := p.reg.Latest(acme, "alert-webhook", fmt.Sprintf("rules-%d", i))
		key := s.Placement.Key.String()
		if strings.HasPrefix(w, "unmapped") {
			key, _, _ = strings.Cut(key, s.Placement.Fingerprint)
		}
		if got := key + " " + s.Placement.Priority + " " + s.Placement.Policy; err != nil || got != w {
			t.Errorf("the alert with the labels %v is placed at %q, %v; want %q", sets[i], got, err, w)
		}
	}
	// Each entity has one incident, at the highest priority of its alerts.
	got := map[string]string{}
	for _, k := range p.inc.Kept("acme") {
		got[string(k.Key.Kind())+fmt.Sprint(len(k.Fingerprints))] += k.Priority
	}
	if fmt.Sprint(got) != fmt.Sprint(map[string]string{"workload5": "P2", "host5": "P2P2", "service1": "P2", "unmapped1": "P3"}) {
		t.Errorf("the incidents are %v", got)
	}
}

// TestEveryWebhookBoundsItsAlerts: each webhook configuration of an alert router or a dashboard server
// that the tree holds sets how many alerts a payload has, so that none outgrows the bound of a body
// and what it leaves out reaches the count of a storm (row 21 of the P1 list).
func TestEveryWebhookBoundsItsAlerts(t *testing.T) {
	seen := 0
	err := fs.WalkDir(os.DirFS(filepath.Join("..", "..", "..")), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); path == "docs" || name == "node_modules" || name == "testdata" || strings.HasPrefix(name, ".") && name != "." && name != ".github" {
				return fs.SkipDir
			}
			return nil
		}
		if !slices.Contains([]string{".yaml", ".yml", ".tpl", ".sh", ".json", ".tmpl"}, filepath.Ext(path)) {
			return nil
		}
		b, err := os.ReadFile(filepath.Join("..", "..", "..", path))
		if err != nil {
			return err
		}
		text := string(b)
		for _, w := range []struct{ config, bound string }{{"webhook_configs:", "max_alerts:"}, {"type: webhook\n", "maxAlerts:"}} {
			n := strings.Count(text, w.config)
			seen += n
			if strings.Count(text, w.bound) < n {
				t.Errorf("%s has %d of %q and %d of %q", path, n, strings.TrimSpace(w.config), strings.Count(text, w.bound), w.bound)
			}
		}
		return nil
	})
	if err != nil || seen == 0 {
		t.Errorf("%d webhook configurations are read, %v", seen, err)
	}
}

// TestAStormOnDSN: two processes read a burst of one tenant. What is above the rate of a minute joins
// one storm incident, which nobody investigates. A payload that a sender cut makes one incident of
// the whole burst of another tenant, and a third one, which is calm, is left alone. A known alert that
// comes again keeps the priority that its entity gave it.
func TestAStormOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	one := newPlacingSite(t)
	two := one.replica(t)
	one.clk.Advance(two.clk.Now().Sub(one.clk.Now())) // else a minute may end between the two, and each has a rate
	for _, p := range []*signalProcess{one.signalProcess, two} {
		p.directory.Put(tenants.Record{ID: "initech", Status: tenants.StatusActive}, tenants.Limits{})
	}
	tokens := map[string]string{}
	for _, tenant := range []string{"acme", "globex", "initech"} {
		tokens[tenant] = one.token(t, tenant)
	}
	globex := tenantsfake.As(t.Context(), "globex")
	if _, err := one.reg.PutMap(globex, signals.Map{Kind: signals.Criticalities, Words: map[string]string{"host:agent/globex.1": "critical"}}); err != nil {
		t.Fatal(err)
	}
	const payloads, alerts, rate = 12, 100, 500
	var wg sync.WaitGroup
	posts := func(p *signalProcess, tenant string, body []byte) {
		if code, _, _ := p.posts(t, tokens[tenant], body); code != http.StatusOK {
			t.Errorf("a payload of %s is answered %d", tenant, code)
		}
	}
	began := time.Now()
	for i := range payloads {
		wg.Go(func() {
			posts([]*signalProcess{one.signalProcess, two}[i%2], "acme", routerPayload(fmt.Sprint("g", i), alerts))
		})
	}
	host := map[string]string{"alertname": "HostDown", "rule_id": "host-down", "signal_type": "down", "severity": "critical", "fleet_collector_id": "globex.1"}
	cut := []map[string]string{host}
	for i := range 4 {
		cut = append(cut, map[string]string{"alertname": "A", "service": fmt.Sprint("s", i)})
	}
	wg.Go(func() { posts(two, "globex", alertsPayload("cut", 10000, cut...)) })
	wg.Go(func() { posts(two, "initech", routerPayload("calm", 5)) })
	wg.Wait()
	// How long all of them take is the machine's: only a stall fails it. The alerts of a payload are counted one by
	// one and stored at its end, so a payload that is under way shows in the counter of the storm.
	for done, since := 0, time.Now(); ; time.Sleep(50 * time.Millisecond) {
		seen := map[string]bool{}
		for _, e := range one.events() {
			seen[e] = true
		}
		if len(seen) == payloads+2 {
			break
		}
		if n := len(seen) + one.count("storm_mode.counted") + one.count("signal_core.signal"); n > done {
			done, since = n, time.Now()
		} else if time.Since(since) > 10*time.Second {
			t.Fatalf("nothing was counted, stored or read for 10s, after %d of %d payloads", len(seen), payloads+2)
		}
	}
	t.Logf("%d alerts in %d payloads are placed %s after the first was sent", payloads*alerts+10, payloads+2, time.Since(began))
	var storms, inStorm, alone int
	if err := one.admin.QueryRow(t.Context(), `SELECT count(DISTINCT correlation_key) FILTER (WHERE correlation_key LIKE 'storm:%'), count(*) FILTER (WHERE correlation_key LIKE 'storm:%'),
		count(*) FILTER (WHERE correlation_key LIKE 'service:%') FROM signal_core.signal WHERE tenant_id = 'acme'`).Scan(&storms, &inStorm, &alone); err != nil {
		t.Fatal(err)
	}
	if storms != 1 || inStorm+alone != payloads*alerts || alone > rate {
		t.Errorf("of %d alerts %d are in %d storms and %d on their own; want one storm with all but %d at most", payloads*alerts, inStorm, storms, alone, rate)
	}
	kept := one.inc.Kept("globex")
	if len(kept) != 1 || len(kept[0].Fingerprints) != 5 || kept[0].Priority != "P1" || kept[0].Policy != "never" {
		t.Fatalf("a payload that was cut makes %+v; want one incident at the priority of its gravest alert, which nobody investigates", kept)
	}
	if got := one.inc.Investigate(globex, kept[0].Incident); got != incidents.Deny {
		t.Errorf("a run of the storm incident: %s", got)
	}
	if kept := one.inc.Kept("initech"); len(kept) != 5 || kept[0].Policy != "automatic" {
		t.Errorf("the calm tenant has %+v", kept)
	}
	// The alert comes again, in a payload with one more, after the first by the clock of its process too.
	one.clk.Advance(two.clk.Now().Sub(one.clk.Now()) + time.Second)
	posts(one.signalProcess, "globex", alertsPayload("cut", 0, append(cut, map[string]string{"service": "late"})...))
	one.until("the alert to come again", func() bool { return len(one.inc.Kept("globex")[0].Fingerprints) == 6 })
	if s, err := one.reg.Latest(globex, "alert-webhook", "cut-0"); err != nil || s.Placement.Rule != "refresh" || s.Placement.Priority != "P1" || s.Criticality != "critical" || s.Placement.Key != kept[0].Key {
		t.Errorf("the alert that came again is %+v, %v; want its incident, its criticality and its priority", s, err)
	}
}
