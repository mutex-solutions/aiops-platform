// SPDX-License-Identifier: Apache-2.0

package stormmode_test

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	stormmode "github.com/mutex-solutions/aiops-platform/plugins/storm-mode"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	correlatorfake "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	incidentsfake "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/twotenants"
)

// rate is what the row of a test has, and noon the minute in which its cases begin.
const rate = 5

var noon = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

// site is the row over its schema on PostgreSQL, on a hook of the fake of correlator.
type site struct {
	t      *testing.T
	rows   driver.Driver
	place  correlator.Correlator
	limits *tenantsfake.Fake
}

// newSite makes the one site of a test: the listeners of a hook are those of the test's process.
func newSite(t *testing.T) *site {
	t.Helper()
	db := sqlfake.For(t, stormmode.Plugin)
	s := &site{t: t}
	root := kerneltest.New(t)
	var dir kernel.Plugin
	s.limits, dir = tenantsfake.New()
	_, placer := correlatorfake.New()
	kerneltest.Mount(root, dir, placer, db.Plugin)
	if err := root.Plugin(stormmode.Plugin, map[string]any{"alertsPerMinute": int64(rate)}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(correlator.Key), kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error {
			s.place, s.rows = correlator.Key.Of(c), driver.DriverKey.Of(c)
			return nil
		}}))
	return s
}

// alert is an alert of a service of its own, which came at the time in a payload of that time.
func alert(id string, at time.Time) correlator.Alert {
	return correlator.Alert{Signal: signals.Stored{Signal: signals.Signal{Kind: signals.Alert, State: signals.Firing, SourceID: id}, ID: id, Row: "router", Group: "g" + at.String(), Seen: at,
		Canonical: map[string]string{"service": id}, Severity: "warning"}}
}

// asks places the alert for the tenant and returns the key with the rule.
func (s *site) asks(tenant string, a correlator.Alert) string {
	s.t.Helper()
	p, err := s.place.Correlate(tenantsfake.As(s.t.Context(), tenant), a)
	if err != nil {
		s.t.Fatal(err)
	}
	return p.Key.String() + " " + p.Rule
}

func (s *site) is(what, got, want string) {
	s.t.Helper()
	if got != want {
		s.t.Errorf("%s goes to %q, want %q", what, got, want)
	}
}

// fills sends n alerts of the tenant in the minute.
func (s *site) fills(tenant string, at time.Time, n int) {
	s.t.Helper()
	for i := range n {
		id := fmt.Sprintf("%s-%d-%d", tenant, at.Unix(), i)
		s.is("alert "+id, s.asks(tenant, alert(id, at)), "service://"+id+" open")
	}
}

const stormAtNoon = "storm:2026-01-02T12:00:00Z storm"

// Above the rate every new alert joins one incident, over the minutes that follow each other and one
// more, and a later storm is another one.
func TestAStormIsOneIncident(t *testing.T) {
	s := newSite(t)
	s.fills("acme", noon, rate)
	s.is("the first alert above the rate", s.asks("acme", alert("a", noon.Add(20*time.Second))), stormAtNoon)
	s.is("the next one", s.asks("acme", alert("b", noon.Add(40*time.Second))), stormAtNoon)
	next := noon.Add(time.Minute)
	for i := range rate + 3 { // which is above the rate as well
		s.is("an alert of the next minute", s.asks("acme", alert(fmt.Sprint("c", i), next.Add(time.Duration(i)*time.Second))), stormAtNoon)
	}
	s.is("an alert of the minute after it", s.asks("acme", alert("d", next.Add(time.Minute))), stormAtNoon)
	calm := next.Add(2 * time.Minute)
	s.fills("acme", calm, rate)
	s.is("a second storm", s.asks("acme", alert("e", calm)), "storm:2026-01-02T12:03:00Z storm")
	s.is("another tenant's alert", s.asks("globex", alert("f", calm)), "service://f open")
}

// An alert that an open incident has stays with it and one that is over opens nothing, so that an
// incident from before the storm sees its end. Both count.
func TestAStormTakesNewAlertsAlone(t *testing.T) {
	s := newSite(t)
	known := alert("known", noon)
	s.is("the first alert", s.asks("acme", known), "service://known open")
	over := func(a correlator.Alert) correlator.Alert { a.Signal.State = signals.Resolved; return a }
	for i := range rate {
		id := fmt.Sprint("over", i)
		s.is("an alert that is over", s.asks("acme", over(alert(id, noon))), "service://"+id+" ended")
	}
	s.is("a new alert", s.asks("acme", alert("new", noon)), stormAtNoon)
	s.is("the alert that comes again", s.asks("acme", known), "service://known refresh")
	s.is("its end", s.asks("acme", over(known)), "service://known refresh")
	s.is("the end of the new one", s.asks("acme", over(alert("new", noon))), "storm:2026-01-02T12:00:00Z refresh")
	s.is("the end of one that nobody has", s.asks("acme", over(alert("other", noon))), "service://other ended")
}

// What a sender left out of a payload counts, so a payload that was cut trips the storm with its
// first alert (08-profiles-roadmap-adrs.md, row 21 of the P1 list).
func TestTheOmittedAlertsCount(t *testing.T) {
	for _, c := range []struct {
		omitted int
		want    string
	}{{rate - 1, "service://a open"}, {rate, stormAtNoon}, {100000, stormAtNoon}, {math.MaxInt, stormAtNoon}} {
		t.Run(fmt.Sprint(c.omitted), func(t *testing.T) {
			s := newSite(t)
			cut := alert("a", noon)
			cut.Omitted = c.omitted
			s.is("the first alert of a payload that was cut", s.asks("acme", cut), c.want)
			s.is("the next one", s.asks("acme", alert("b", noon)), stormAtNoon)
		})
	}
}

// A job that runs again asks about the same alerts of the same payload. They count once, and a
// payload that the sender repeats counts again.
func TestAnAlertCountsOnceForItsPayload(t *testing.T) {
	s := newSite(t)
	for range 4 * rate {
		_ = s.asks("acme", alert("a", noon))
	}
	s.is("a new alert after the retries", s.asks("acme", alert("b", noon)), "service://b open")
	for i := range rate - 2 {
		s.is("the alert in a payload that comes again", s.asks("acme", alert("a", noon.Add(time.Duration(i+1)*time.Second))), "service://a refresh")
	}
	s.is("a new alert after the repeats", s.asks("acme", alert("c", noon)), stormAtNoon)
}

// The minute is that in which the payload came, whenever its job runs: a queue that was behind makes
// no storm, and the alerts of a storm that are read late still join it.
func TestTheMinuteIsThatOfThePayload(t *testing.T) {
	s := newSite(t)
	for i := range 4 {
		s.fills("acme", noon.Add(time.Duration(i)*time.Minute), rate)
	}
	late := noon.Add(10 * time.Minute)
	s.fills("acme", late, rate)
	s.is("a minute above the rate", s.asks("acme", alert("a", late)), "storm:2026-01-02T12:10:00Z storm")
	before := late.Add(-time.Minute)
	s.fills("acme", before, rate)
	s.is("the minute before it, which is read late", s.asks("acme", alert("b", before)), "storm:2026-01-02T12:10:00Z storm")
}

// Every worker of every replica counts in one row, and the row of the plugin keeps nothing in memory:
// calls at once see one storm, and the rate is what they let through.
func TestWorkersSeeOneStorm(t *testing.T) {
	s := newSite(t)
	const workers, each = 8, 10
	var mu sync.Mutex
	got := map[string]int{}
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for i := range each {
				p, err := s.place.Correlate(tenantsfake.As(t.Context(), "acme"), alert(fmt.Sprintf("%d-%d", w, i), noon.Add(time.Duration(i%2)*time.Minute)))
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				got[p.Rule]++
				if p.Rule == correlator.Storm {
					got[p.Key.String()]++
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	// The minute that trips first lets the rate through, and the other one that much at most.
	if n := got["open"]; n < rate || n > 2*rate || n+got["storm"] != workers*each || len(got) != 3 {
		t.Errorf("%d alerts in two minutes give %v; want from %d to %d on their own and one storm", workers*each, got, rate, 2*rate)
	}
}

// The limits of a tenant go before the config of the row.
func TestTheRateOfATenant(t *testing.T) {
	s := newSite(t)
	s.limits.Put(tenants.Record{ID: "acme", Status: tenants.StatusActive}, tenants.Limits{Ingest: map[string]int64{"alertsPerMinute": 1}})
	s.is("the first alert", s.asks("acme", alert("a", noon)), "service://a open")
	s.is("the second one", s.asks("acme", alert("b", noon)), stormAtNoon)
	s.fills("globex", noon, rate)
}

// The minutes of the last hour stay, and no more, with what was counted in them.
func TestOldMinutesGo(t *testing.T) {
	s := newSite(t)
	for i := range 4 {
		_ = s.asks("acme", alert(fmt.Sprint(i), noon.Add(time.Duration(i)*25*time.Minute)))
	}
	var minutes, counted int
	if err := s.rows.InTx(tenantsfake.As(t.Context(), "acme"), func(tx sql.Tx) error {
		return s.rows.Pgx(tx).QueryRow(t.Context(), `SELECT (SELECT count(*) FROM minute_count), (SELECT count(*) FROM counted)`).Scan(&minutes, &counted)
	}); err != nil || minutes != 3 || counted != 3 {
		t.Errorf("after 75 minutes %d minutes are kept with %d alerts, %v; want 3 and 3", minutes, counted, err)
	}
}

// No run of a storm incident starts, and none at all while the row is composed and not ACTIVE. What
// is withheld is the run: no hook is on the page.
func TestTheGate(t *testing.T) {
	root := kerneltest.New(t)
	_, dir := tenantsfake.New()
	comp, rows := compositionfake.New()
	inc, ip := incidentsfake.New()
	db := sqlfake.For(t, stormmode.Plugin)
	kerneltest.Mount(root, dir, rows, ip, db.Plugin)
	if err := root.Settle(t.Context()); err != nil { // the fake of incidents reads the composition from then on
		t.Fatal(err)
	}
	row := composition.Row{ID: "storm-mode", Plugin: stormmode.ID, State: kernel.Failed, Hooks: []string{correlator.Correlate.Name(), incidents.Investigate.Name()}}
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{row}})
	ask := func(key string) incidents.Verdict {
		t.Helper()
		ref, err := entity.Parse(key)
		if err != nil {
			t.Fatal(err)
		}
		return inc.Investigate(tenantsfake.As(t.Context(), "acme"), incidents.Incident{ID: "i", Key: ref})
	}
	if got := ask("service:prod/shop/cart"); got != incidents.Deny {
		t.Errorf("while the row is composed and failed the gate says %s", got)
	}
	f := root.Context().Intercept(composition.Key, composition.RowInfo{ID: row.ID}).Plugin(stormmode.Plugin, nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	row.State = kernel.Active
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{row}})
	for key, want := range map[string]incidents.Verdict{"service:prod/shop/cart": incidents.Allow, "host:ext/db01": incidents.Allow, "unmapped:9f2c": incidents.Allow, "control:workload-03": incidents.Allow,
		"storm:2026-01-02T12:00:00Z": incidents.Deny, "storm:unmapped": incidents.Deny} {
		if got := ask(key); got != want {
			t.Errorf("an investigation of %s: %s, want %s", key, got, want)
		}
	}
}

// Both hooks are asked as two tenants. The generated case drives neither, since the row needs the
// key of no owner (03-c3-kernel.md section 4).
func TestTheHooksOfTwoTenants(t *testing.T) {
	db := sqlfake.For(t, stormmode.Plugin)
	dir, dp := tenantsfake.New()
	placer, pp := correlatorfake.New()
	inc, ip := incidentsfake.New()
	twotenants.Run(t, stormmode.Plugin, nil, twotenants.Fake{Plugin: dp, Fake: dir}, twotenants.Fake{Plugin: db.Plugin, Fake: db.Fake},
		twotenants.Fake{Plugin: pp, Fake: placer}, twotenants.Fake{Plugin: ip, Fake: inc})
}

func TestConfig(t *testing.T) {
	root := kerneltest.New(t)
	_, dir := tenantsfake.New()
	kerneltest.Mount(root, dir, sqlfake.For(t, stormmode.Plugin).Plugin)
	if err := root.Plugin(stormmode.Plugin, map[string]any{"alertsPerMinute": int64(0)}).Await(t.Context()); err == nil || !strings.Contains(err.Error(), "alertsPerMinute") {
		t.Errorf("a rate of 0: %v", err)
	}
}
