// SPDX-License-Identifier: Apache-2.0

package paging_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/paging"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

var amy = identitiesfake.Caller("acme", "amy", true)

func opened(t testing.TB, id, key, priority string) incidents.Event {
	t.Helper()
	k, err := entity.Parse(key)
	must(t, err)
	return incidents.Event{Incident: id, Key: k, Pillar: "incident", State: incidents.Open, Priority: priority, Entry: 1}
}

const cart = "service:prod/shop/cart"

// pager mounts a provider with two steps and binds it for acme.
func (s *site) pager(monitor bool) *fake.Pager {
	s.Helper()
	p, plugin := fake.NewPager("pager", monitor, map[string][]string{"night": {"first", "second"}})
	f := s.root.Plugin(plugin, nil)
	must(s, f.Await(s.Context()))
	s.beside["pager"] = f
	must(s, s.reg.Bind(s.as("acme"), amy, oncallproviders.Binding{Provider: "pager", Policy: "night"}))
	return p
}

func (s *site) status(id string) oncallproviders.Page {
	s.Helper()
	list, err := s.reg.Pages(s.as("acme"), id)
	must(s, err)
	if len(list) != 1 {
		s.Fatalf("the pages of %s are %+v", id, list)
	}
	return list[0]
}

// What a page says is built by code: no text of a sender is in it, and the address of the incident is
// there where the site says its own.
func TestWhatAPageSays(t *testing.T) {
	s := newSite(t, quick(map[string]any{"publicUrl": "https://aiops.example.com/"}))
	p := s.pager(false)
	must(t, s.tell(s.as("acme"), incidents.TopicOpened, opened(t, "i-1", cart, "P1")))
	req, n := p.Asked("acme", "i-1")
	want := oncallproviders.PageRequest{IncidentID: "i-1", Policy: "night", Key: cart, Priority: "P1", Title: "P1: an incident on " + cart, URL: "https://aiops.example.com/v1/incidents/i-1"}
	if n != 1 || req != want {
		t.Errorf("the provider was asked %d times, for %+v; want once for %+v", n, req, want)
	}
}

// The link of a page opens the page of the incident where the web interface is on, also where another role has it,
// and the API where it is off (ADR-072, step 3). It is read as each page is asked for.
func TestWhereTheLinkOfAPageLeads(t *testing.T) {
	s := newSite(t, quick(map[string]any{"publicUrl": "https://aiops.example.com"}))
	p := s.pager(false)
	web := composition.Row{ID: "web", Plugin: "aiops/web"}
	elsewhere := web
	elsewhere.Elsewhere = true
	for id, c := range map[string]struct {
		g    composition.Generation
		want string
	}{
		"i-here":      {composition.Generation{Rows: []composition.Row{web}}, "/ui/incidents/i-here"},
		"i-elsewhere": {composition.Generation{Unmounted: []composition.Row{elsewhere}}, "/ui/incidents/i-elsewhere"},
		"i-off":       {composition.Generation{Unmounted: []composition.Row{web}}, "/v1/incidents/i-off"},
		"i-none":      {composition.Generation{}, "/v1/incidents/i-none"},
	} {
		c.g.Scope = composition.ScopeProcess
		s.comp.Commit(c.g)
		must(t, s.tell(s.as("acme"), incidents.TopicOpened, opened(t, id, cart, "P1")))
		if req, n := p.Asked("acme", id); n != 1 || req.URL != "https://aiops.example.com"+c.want {
			t.Errorf("%s: asked %d times, with the link %q; want once, with that to %s", id, n, req.URL, c.want)
		}
	}
}

// The page is durable with the incident: a process that dies between the event and the page, and one that
// dies after the provider answered, end with one page and one line for each fact.
func TestAPageSurvivesARestart(t *testing.T) {
	s := newSite(t, quick())
	p := s.pager(false)
	p.Fail(errors.New("the far end is down"))
	must(t, s.tell(s.as("acme"), incidents.TopicOpened, opened(t, "i-1", cart, "P1")))
	if got := s.status("i-1"); got.Status != oncallproviders.Pending || got.Attempts != 1 {
		t.Fatalf("while the provider fails the page is %+v", got)
	}
	p.Fail(nil)
	must(t, s.fiber.Update(t.Context(), quick()))
	must(t, s.root.Settle(t.Context()))
	must(t, s.later(s.as("acme"), 2*time.Minute))
	if got := s.status("i-1"); got.Status != oncallproviders.Sent || got.Ref == "" {
		t.Errorf("after the restart the page is %+v", got)
	}
	if _, n := p.Asked("acme", "i-1"); n != 1 {
		t.Errorf("the provider accepted %d pages", n)
	}
	want := []string{"The page is pending: the provider pager does not accept it yet", "One page is out by the provider pager"}
	if got := s.cases.lines("acme", "i-1"); !slices.Equal(got, want) {
		t.Errorf("the timeline says %q, want %q", got, want)
	}
}

// A provider that was away for twenty minutes gets the page within a minute of its return, and not after
// the backoff of the queue.
func TestAPageComesSoonAfterAnOutage(t *testing.T) {
	s := newSite(t, quick(map[string]any{"attempts": int64(60)}))
	p := s.pager(false)
	p.Fail(errors.New("the far end is down"))
	must(t, s.tell(s.as("acme"), incidents.TopicOpened, opened(t, "i-1", cart, "P1")))
	must(t, s.later(s.as("acme"), 20*time.Minute))
	if got := s.status("i-1"); got.Status != oncallproviders.Pending || got.Attempts < 15 || got.Attempts > 40 {
		t.Fatalf("after an outage of twenty minutes the page is %+v", got)
	}
	p.Fail(nil)
	must(t, s.later(s.as("acme"), 90*time.Second))
	if got := s.status("i-1"); got.Status != oncallproviders.Sent {
		t.Errorf("a minute and a half after the return of the provider the page is %+v", got)
	}
}

// Where nobody can read whether the row of the provider is on for the tenant, no call is made, so none
// counts: the page waits, and has not failed.
func TestAPageWaitsForTheDirectory(t *testing.T) {
	s := newSite(t, quick())
	p := s.pager(false)
	p.Fail(errors.New("the far end is down"))
	must(t, s.tell(s.as("acme"), incidents.TopicOpened, opened(t, "i-1", cart, "P1")))
	s.tenants.Break()
	_ = s.later(s.as("acme"), 10*time.Minute)
	if got := s.status("i-1"); got.Status != oncallproviders.Pending || got.Attempts != 1 {
		t.Errorf("after ten minutes with no directory the page is %+v, want one attempt and pending", got)
	}
}

// While the incidents are away nothing is lost: the page waits, and so does its line.
func TestWhileTheIncidentsAreAway(t *testing.T) {
	s := newSite(t, quick())
	p := s.pager(false)
	s.cases.fails(errors.New("the store is down"))
	must(t, s.tell(s.as("acme"), incidents.TopicOpened, opened(t, "i-1", cart, "P1")))
	if _, n := p.Asked("acme", "i-1"); n != 0 {
		t.Fatalf("the provider was asked %d times for an incident that nobody can read", n)
	}
	s.cases.fails(nil)
	must(t, s.later(s.as("acme"), 5*time.Minute))
	if got := s.status("i-1"); got.Status != oncallproviders.Sent {
		t.Errorf("once the incidents are back the page is %+v", got)
	}
}

// A provider that does not hear of the end of a page hears of it with a later look.
func TestTheEndReachesTheProvider(t *testing.T) {
	s := newSite(t, quick())
	p := s.pager(false)
	must(t, s.tell(s.as("acme"), incidents.TopicOpened, opened(t, "i-1", cart, "P1")))
	p.Fail(errors.New("the far end is down"))
	must(t, s.reg.Ack(s.as("acme"), amy, oncallproviders.ViaChat, "i-1"))
	must(t, s.works(s.as("acme")))
	must(t, s.tell(s.as("acme"), incidents.TopicResolved, opened(t, "i-1", cart, "P1")))
	p.Fail(nil)
	must(t, s.later(s.as("acme"), 3*time.Minute))
	p.Lapse("acme", "i-1")
	if got := p.Rang("acme", "i-1"); !slices.Equal(got, []string{"first"}) {
		t.Errorf("after the end of the incident the provider went on to %v", got)
	}
	if got := s.held("SELECT status || ' ' || live || ' ' || owes || ' ' || acked_by || ' ' || acked_via FROM page"); !slices.Equal(got, []string{"resolved false  " + amy.Subject() + " chat"}) {
		t.Errorf("the page is %q", got)
	}
}

// A page that the provider has no more is over, also when the end of its acknowledgement comes back
// as gone.
func TestAPageTheProviderNoLongerHasEnds(t *testing.T) {
	s := newSite(t, quick())
	p := s.pager(false)
	must(t, s.tell(s.as("acme"), incidents.TopicOpened, opened(t, "i-1", cart, "P1")))
	if got := s.status("i-1"); got.Status != oncallproviders.Sent || got.Ref == "" {
		t.Fatalf("the page is %+v", got)
	}
	must(t, s.reg.Ack(s.as("acme"), amy, oncallproviders.ViaAPI, "i-1"))
	p.Forget("acme", "i-1")
	must(t, s.works(s.as("acme")))
	if got := s.status("i-1"); got.Status != oncallproviders.Resolved {
		t.Errorf("after the provider forgot the page it is %+v, want resolved", got)
	}
	if got := s.held("SELECT status || ' ' || live || ' ' || owes FROM page"); !slices.Equal(got, []string{"resolved false "}) {
		t.Errorf("the page is %q", got)
	}
}

// An incident may end between the look of the job at it and the page that the job writes down, where the
// end finds no page. Nobody is asked for an incident that is over.
func TestAnEndBeforeThePageIsWritten(t *testing.T) {
	s := newSite(t, quick())
	p := s.pager(false)
	s.cases.mu.Lock()
	s.cases.then = func() {
		s.cases.mu.Lock()
		s.cases.kept["acme i-1"].State = incidents.Resolved
		s.cases.mu.Unlock()
		b, _ := json.Marshal(opened(t, "i-1", cart, "P1"))
		err := s.db.InTx(s.as("acme"), func(tx sql.Tx) error {
			return s.out.EmitTx(tx, events.Event{Topic: incidents.TopicResolved, Payload: b})
		})
		if err == nil {
			_, err = s.outbox.RunDue(s.as("acme"))
		}
		if err != nil {
			t.Error(err)
		}
	}
	s.cases.mu.Unlock()
	must(t, s.tell(s.as("acme"), incidents.TopicOpened, opened(t, "i-1", cart, "P1")))
	must(t, s.later(s.as("acme"), 3*time.Minute))
	if got := p.Rang("acme", "i-1"); len(got) != 0 {
		t.Errorf("the provider asks %v for an incident that has ended", got)
	}
	if got := s.held("SELECT status || ' ' || live || ' ' || owes FROM page"); !slices.Equal(got, []string{"resolved false "}) {
		t.Errorf("the page is %q", got)
	}
}

// held is the one column of query, for acme.
func (s *site) held(query string) (out []string) {
	s.Helper()
	must(s, s.raw.InTx(s.as("acme"), func(tx sql.Tx) error {
		rows, err := s.raw.Pgx(tx).Query(s.Context(), query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				return err
			}
			out = append(out, v)
		}
		return rows.Err()
	}))
	return out
}

func (s *site) probe() health.Reading {
	s.Helper()
	list, err := s.health.Read(s.Context())
	must(s, err)
	for _, r := range list {
		if r.Name == "watchdog" {
			return r
		}
	}
	s.Fatalf("no probe watchdog among %+v", list)
	return health.Reading{}
}

// A beat that stops: the notice after the timeout, once, with a probe that reads failed, and the
// recovery with the next beat (ADR-021, its proof).
func TestTheBeatStops(t *testing.T) {
	s := newSite(t, quick())
	must(t, s.beat(s.as("acme")))
	last := s.clk.Now()
	must(t, s.later(s.as("acme"), 9*time.Minute))
	if got := s.probe(); got.Status != health.OK || len(s.toldOf("acme", oncallproviders.TopicMissed)) != 0 {
		t.Fatalf("nine minutes after a beat the probe reads %+v", got)
	}
	must(t, s.later(s.as("acme"), 20*time.Minute))
	missed := s.toldOf("acme", oncallproviders.TopicMissed)
	if len(missed) != 1 {
		t.Fatalf("the missed beat is told %d times, want once", len(missed))
	}
	var e oncallproviders.WatchEvent
	must(t, json.Unmarshal(missed[0], &e))
	if !e.Beat.Equal(last) || !e.Since.Equal(last) {
		t.Errorf("the event says %+v, want the beat of %s", e, last)
	}
	if got := s.probe(); got.Status != health.Failed || !strings.Contains(got.Detail, "acme") || strings.Contains(got.Detail, "globex") {
		t.Errorf("with a missed beat of acme the probe reads %+v", got)
	}
	must(t, s.beat(s.as("acme")))
	if n := len(s.toldOf("acme", oncallproviders.TopicRecovered)); n != 1 || s.probe().Status != health.OK {
		t.Errorf("after the next beat the recovery is told %d times and the probe reads %+v", n, s.probe())
	}
}

// A site that expects the beat hears of a route that never worked, and one that does not hears nothing.
// A restart gives one timeout of grace (ADR-021 decision 3).
func TestABeatThatNeverCame(t *testing.T) {
	for _, word := range []string{"", "expected"} {
		t.Run("watchdog "+word, func(t *testing.T) {
			cfg := quick(map[string]any{"watchdog": word})
			s := newSite(t, cfg)
			must(t, s.later(s.as("acme"), 6*time.Minute))
			must(t, s.fiber.Update(t.Context(), cfg))
			must(t, s.root.Settle(t.Context()))
			must(t, s.later(s.as("acme"), 6*time.Minute))
			if n := len(s.toldOf("acme", oncallproviders.TopicMissed)); n != 0 {
				t.Fatalf("six minutes after a restart the missed beat is told %d times", n)
			}
			must(t, s.later(s.as("acme"), 6*time.Minute))
			want := 0
			if word != "" {
				want = 1
			}
			for _, tenant := range []string{"acme", "globex"} { // each tenant is watched on its own
				if n := len(s.toldOf(tenant, oncallproviders.TopicMissed)); n != want {
					t.Errorf("a beat that %s never got is told %d times, want %d", tenant, n, want)
				}
			}
		})
	}
}

// With a provider that keeps a monitor of its own no notice leaves. The probe reads failed all the same,
// so the second watcher hears of a broken way to the ingest.
func TestAProviderWithAMonitor(t *testing.T) {
	s := newSite(t, quick())
	p := s.pager(true)
	must(t, s.beat(s.as("acme")))
	must(t, s.later(s.as("acme"), 12*time.Minute))
	if n := len(s.toldOf("acme", oncallproviders.TopicMissed)); n != 0 || p.Beats("acme") != 1 || s.probe().Status != health.Failed {
		t.Errorf("the missed beat is told %d times, the provider had %d beats and the probe reads %+v", n, p.Beats("acme"), s.probe())
	}
	must(t, s.beat(s.as("acme")))
	if n := len(s.toldOf("acme", oncallproviders.TopicRecovered)); n != 0 || s.probe().Status != health.OK {
		t.Errorf("a recovery of what was not told is told %d times, and the probe reads %+v", n, s.probe())
	}
}

// A beat that waited in a queue for longer than the timeout ends no silence (ADR-021 decision 12): neither
// that of the row nor that of the monitor of a provider, and one that comes twice beats nothing.
func TestAnOldBeatReachesNoProvider(t *testing.T) {
	s := newSite(t, quick())
	p := s.pager(true)
	must(t, s.beat(s.as("acme")))
	must(t, s.later(s.as("acme"), 12*time.Minute))
	s.board.mu.Lock()
	s.board.groups["acme late"] = signals.Group{ID: "late", Received: s.clk.Now().Add(-11 * time.Minute), Signals: []signals.Stored{
		{Signal: signals.Signal{Kind: signals.Alert, State: signals.Firing, Labels: map[string]string{"alertname": "Watchdog"}}}}}
	s.board.mu.Unlock()
	must(t, s.emits(s.as("acme"), signals.TopicReceived, signals.Received{Group: "late", Alerts: 1}))
	if n := p.Beats("acme"); n != 1 || s.probe().Status != health.Failed {
		t.Errorf("a beat of eleven minutes ago: the provider had %d beats, want 1, and the probe reads %+v", n, s.probe())
	}
	must(t, s.beat(s.as("acme")))
	again := signals.Received{Group: fmt.Sprint("g", s.n), Alerts: 1}
	must(t, s.emits(s.as("acme"), signals.TopicReceived, again))
	if n := p.Beats("acme"); n != 2 {
		t.Errorf("a beat that came twice: the provider had %d beats, want 2", n)
	}
}

// Whoever knows the address of the monitor keeps it quiet, so no route gives it to anybody.
func TestTheAddressOfTheMonitorStaysInside(t *testing.T) {
	s := newSite(t, quick())
	s.http.Identify(func(*http.Request) (context.Context, bool) { return identities.With(s.as("acme"), amy), true })
	s.http.Permit(func(_ context.Context, p tenants.Permission) bool { return p == tenants.IncidentsView })
	s.pager(true).Aim("https://oncall.example.com/api/v2/heartbeat/an-id")
	must(t, s.beat(s.as("acme")))
	w, err := s.reg.Watch(s.as("acme"))
	if err != nil || w.Target == "" {
		t.Fatalf("the watch = %+v, %v; want the address of the monitor for whoever configures the alert router", w, err)
	}
	if code, body := s.request("GET", "/v1/oncall", ""); code != http.StatusOK || !strings.Contains(body, `"beat":`) || strings.Contains(body, w.Target) || strings.Contains(body, "target") {
		t.Errorf("GET /v1/oncall = %d %s", code, body)
	}
}

// The routes, with a provider and with none: the acknowledgement of an incident that nobody was paged
// for says that no page is open.
func TestTheRoutes(t *testing.T) {
	s := newSite(t, quick())
	asked := map[tenants.Permission]bool{}
	s.http.Identify(func(*http.Request) (context.Context, bool) { return identities.With(s.as("acme"), amy), true })
	s.http.Permit(func(_ context.Context, p tenants.Permission) bool { asked[p] = true; return true })
	must(t, s.tell(s.as("acme"), incidents.TopicOpened, opened(t, "i-0", cart, "P1")))
	for _, c := range []struct {
		method, path, body string
		code               int
		says               string
	}{
		{"GET", "/v1/oncall", "", http.StatusOK, `"providers":[]`},
		{"POST", "/v1/incidents/i-0/ack", "", http.StatusNotFound, "no page is open"},
		{"POST", "/v1/incidents/i-0/pages", "", http.StatusConflict, "no provider is bound"},
		{"GET", "/v1/incidents/i-0/pages", "", http.StatusOK, `"pages":[]`},
		{"PUT", "/v1/oncall/bindings", `{"provider":"pager","policy":"night"}`, http.StatusConflict, "pager"},
	} {
		if code, body := s.request(c.method, c.path, c.body); code != c.code || !strings.Contains(body, c.says) {
			t.Errorf("with no provider %s %s = %d %s; want %d with %q", c.method, c.path, code, body, c.code, c.says)
		}
	}
	p := s.pager(false)
	must(t, s.tell(s.as("acme"), incidents.TopicOpened, opened(t, "i-1", cart, "P1")))
	for _, c := range []struct {
		method, path, body string
		code               int
		says               string
	}{
		{"PUT", "/v1/oncall/bindings", `{"match":"host:ext/db01","provider":"pager","policy":"night"}`, http.StatusBadRequest, "match"},
		{"PUT", "/v1/oncall/bindings", `{"provider":"pager","policy":"night"} {}`, http.StatusBadRequest, "no binding"},
		{"PUT", "/v1/oncall/bindings", `{"provider":"pager","policy":"night","color":"red"}`, http.StatusBadRequest, "no binding"},
		{"PUT", "/v1/oncall/bindings", `{"match":"service:prod/shop/*","provider":"pager","policy":"night","pageMinPriority":"P3"}`, http.StatusNoContent, ""},
		{"GET", "/v1/oncall/bindings", "", http.StatusOK, `"match":"service:prod/shop/*","provider":"pager","policy":"night","pageMinPriority":"P3"`},
		{"DELETE", "/v1/oncall/bindings", "", http.StatusBadRequest, "match"},
		{"DELETE", "/v1/oncall/bindings?match=service:prod/shop/*", "", http.StatusNoContent, ""},
		{"GET", "/v1/incidents/i-1/pages", "", http.StatusOK, `"status":"sent"`},
		{"POST", "/v1/incidents/i-1/ack", "", http.StatusNoContent, ""},
		{"GET", "/v1/incidents/i-1/pages", "", http.StatusOK, `"ackedVia":"api"`},
		{"POST", "/v1/incidents/i-0/pages", "", http.StatusAccepted, ""},
		{"POST", "/v1/incidents/none/pages", "", http.StatusNotFound, ""},
		{"GET", "/v1/oncall", "", http.StatusOK, `"providers":["pager"]`},
	} {
		if code, body := s.request(c.method, c.path, c.body); code != c.code || !strings.Contains(body, c.says) {
			t.Errorf("%s %s = %d %s; want %d with %q", c.method, c.path, code, body, c.code, c.says)
		}
	}
	must(t, s.works(s.as("acme")))
	if _, n := p.Asked("acme", "i-0"); n != 1 {
		t.Errorf("a page that a person asks for reached the provider %d times", n)
	}
	if len(asked) != 3 || !asked[tenants.IncidentsView] || !asked[tenants.IncidentsAct] || !asked[tenants.BindingsWrite] {
		t.Errorf("the routes ask for %v", asked)
	}
}

// The row works without each of what it only wants, and with nothing to do it leaves no job behind.
func TestWithoutItsNeighbours(t *testing.T) {
	s := newSite(t, quick())
	for _, name := range []string{"http", "signals", "incidents"} {
		s.away(name)
		if st, err := s.fiber.State(t.Context()); err != nil || st != kernel.Active {
			t.Fatalf("with no %s the row is %s, %v", name, st, err)
		}
	}
	must(t, s.later(s.as("acme"), 3*time.Minute))
	for _, j := range s.jobs.Held() {
		if j.State == jobsfake.Waiting {
			t.Errorf("a job waits with nothing to do: %+v", j)
		}
	}
}

func TestConfig(t *testing.T) {
	type tree = map[string]any
	for name, c := range map[string]struct {
		cfg  tree
		says string
	}{
		"the defaults":              {nil, ""},
		"a route of two minutes":    {tree{"watchdogRoute": tree{"groupInterval": "2m"}}, "watchdogTimeout must be at least 13m30s"},
		"with its timeout":          {tree{"watchdogRoute": tree{"groupInterval": "2m"}, "watchdogTimeout": "14m"}, ""},
		"a timeout under the floor": {tree{"watchdogTimeout": "9m"}, "at least 10m0s"},
		"a word":                    {tree{"watchdog": "on"}, "watchdog"},
		"no attempts":               {tree{"attempts": int64(0)}, "attempts"},
		"an address with a user":    {tree{"publicUrl": "https://me@aiops.example.com"}, "publicUrl"},
		"no guard":                  {tree{"guard": tree{"inFlight": int64(0)}}, "guard"},
	} {
		_, err := paging.Plugin.Decode(c.cfg)
		if c.says == "" && err != nil || c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%s: Decode = %v, want %q", name, err, c.says)
		}
	}
}

// hung is a provider whose WhoIsOnCall ends at its deadline alone.
type hung struct {
	oncallproviders.Provider
	asked func()
}

func (h hung) WhoIsOnCall(ctx context.Context, _ *oncallproviders.WhoRequest) (*oncallproviders.OnCall, error) {
	h.asked()
	<-ctx.Done()
	return nil, ctx.Err()
}

// A provider that does not say who is on call, bound with many policies, is left alone after a few calls, and
// a minute's look at the pages with another provider does not wait for it.
func TestAProviderThatHangsHoldsUpNoLook(t *testing.T) {
	s := newSite(t, quick(map[string]any{"guard": map[string]any{"deadline": "200ms", "inFlight": int64(4), "breakAfter": int64(3), "rest": "1s"}}))
	well := s.pager(false)
	must(t, s.tell(s.as("acme"), incidents.TopicOpened, opened(t, "i-1", cart, "P1")))
	var asked, before atomic.Int32
	must(t, s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/hung", Inject: []kernel.Dep{kernel.Need(oncallproviders.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return oncallproviders.Key.Of(c).Register(c, "hung", hung{asked: func() {
			asked.Add(1)
			if list, err := s.reg.Pages(s.as("acme"), "i-1"); err != nil || len(list) != 1 || list[0].Status != oncallproviders.Acked {
				before.Add(1)
			}
		}})
	}}), nil).Await(t.Context()))
	for i := range 20 {
		must(t, s.reg.Bind(s.as("acme"), amy, oncallproviders.Binding{Match: fmt.Sprint("service:prod/far/s", i), Provider: "hung", Policy: fmt.Sprint("p", i)}))
	}
	well.Answer("acme", "i-1", "bob")
	must(t, s.later(s.as("acme"), oncallproviders.Refresh))
	first := asked.Load()
	if first == 0 || first > 3 {
		t.Errorf("in the first turn a provider that hangs was asked %d times, want 3 at the most", first)
	}
	if n := before.Load(); n != 0 {
		t.Errorf("%d of the calls came before the look at the page with the other provider", n)
	}
	must(t, s.later(s.as("acme"), oncallproviders.Refresh))
	if n := asked.Load() - first; n > 1 {
		t.Errorf("in the next turn it was asked %d times, want one trial", n)
	}
}
