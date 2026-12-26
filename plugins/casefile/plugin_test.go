// SPDX-License-Identifier: Apache-2.0

package casefile_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	harnessesfake "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	treesfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const cart = "service:prod/shop/cart"

// An alert opens an incident on the key that correlate gave it, with the rule on the timeline. The next
// on that key joins it, one that is known refreshes it, and a priority only rises. Of all the events of
// the incident one meets the threshold of the page, at the join that lifts it there. It ends with its
// last alert, and the next alert on the key opens another.
func TestAnIncidentFromItsFirstAlertToItsLast(t *testing.T) {
	s := newSite(t)
	s.sends("acme", s.alert(cart, "a", at("P4")))
	first := s.on(cart)
	s.sends("acme", s.alert(cart, "a", at("P4"))) // it comes again, as a sender repeats it
	s.sends("acme", s.alert(cart, "b", at("P1")), s.alert(cart, "c", at("P3")))
	s.sends("acme", s.alert(cart, "d", at("P3")))
	in := s.on(cart)
	if in.ID != first.ID || in.Priority != "P1" || in.Basis != "a basis for P1" || in.Total != 4 || in.Firing != 4 || in.Title != "a on "+cart || in.Summary != "It is a" || in.Policy != "automatic" {
		t.Errorf("the incident is %+v", in)
	}
	want := []string{
		"incident.opened open: The incident opens on " + cart + " with the alert a, at the priority P4: a basis for P4",
		"incident.joined join: The rule join brings 2 alerts (b, c)",
		"priority.raised refresh: The priority rises from P4 to P1: a basis for P1",
		"incident.joined join: The rule join brings the alert d",
	}
	if got := s.lines(in.ID); !slices.Equal(got, want) {
		t.Errorf("the timeline is\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	pages := []string{}
	for _, e := range s.told(in.ID) {
		if e.Meets("P2") {
			pages = append(pages, e.topic)
		}
		if e.tenant != "acme" || e.Key != in.Key || e.Pillar != "incident" {
			t.Errorf("an event says %+v", e)
		}
	}
	if !slices.Equal(pages, []string{incidents.TopicJoined}) {
		t.Errorf("the threshold P2 is first met by %v, want the join of b", pages)
	}
	s.sends("acme", s.alert(cart, "a", over), s.alert(cart, "b", over), s.alert(cart, "unknown", over))
	s.sends("acme", s.alert(cart, "a"), s.alert(cart, "c", over), s.alert(cart, "d", over))
	if in = s.on(cart); in.Firing != 1 || in.Total != 4 || in.Priority != "P1" {
		t.Errorf("with one alert left the incident is %+v", in)
	}
	s.sends("acme", s.alert(cart, "a", over))
	if in = s.get(in.ID); in.State != incidents.Resolved || in.Closed.IsZero() || in.Firing != 0 || in.Runs[0].State != incidents.RunCancelled {
		t.Errorf("with no alert left the incident is %+v", in)
	}
	if got := s.lines(in.ID); s.says(in.ID, "alerts.changed refresh: 2 alerts (a, b) cleared") != 1 || s.says(in.ID, "the alert a fires again") != 1 || !strings.HasPrefix(got[len(got)-1], "incident.resolved: Every alert") {
		t.Errorf("the timeline ends with\n%s", strings.Join(got, "\n"))
	}
	s.sends("acme", s.alert(cart, "e"))
	if next := s.on(cart); next.ID == in.ID || next.Total != 1 {
		t.Errorf("after the end the next incident is %+v", next)
	}
	// Each change is on the audit chain, which has no text of a sender.
	page, err := s.chainOf("acme")
	must(t, err)
	if len(page) < 5 || !strings.Contains(page[0], "incident.opened "+in.ID) || !strings.Contains(page[0], "rule:open") || strings.Contains(strings.Join(page, ""), "It is a") {
		t.Errorf("the chain says %q", page)
	}
}

// What the outbox delivers a second time changes nothing, and a sender that repeats an alert which a
// person resolved opens the next incident (ADR-047 decision 85).
func TestADeliveryThatComesAgain(t *testing.T) {
	s := newSite(t)
	e := s.stores("acme", s.alert(cart, "a"), s.alert("host:ext/db01", "b"))
	s.emits("acme", e)
	in := s.on(cart)
	s.emits("acme", e)
	if n := len(s.lines(in.ID)); n != 1 || s.on(cart).Total != 1 {
		t.Errorf("after the same event the timeline has %d lines", n)
	}
	must(t, s.inc.Close(s.as("acme"), amy, in.ID, ""))
	s.emits("acme", e)
	if got, err := s.inc.On(s.as("acme"), in.Key); !errors.Is(err, incidents.ErrNotFound) {
		t.Errorf("the event of before the end opens %+v, %v", got, err)
	}
	s.sends("acme", s.alert(cart, "a"))
	if next := s.on(cart); next.ID == in.ID {
		t.Error("the alert that comes again after the end is with the incident that has ended")
	}
	// A group that is gone, an event with nothing for the row and a tenant with nothing.
	s.emits("acme", events.Event{Topic: signals.TopicReceived, Payload: []byte(`{"group":"gone","alerts":1}`)})
	s.emits("globex", events.Event{Topic: signals.TopicReceived, Payload: []byte(`{"group":"gone","findings":3}`)})
	if list, err := s.inc.List(s.as("globex"), incidents.Filter{}); err != nil || len(list) != 0 {
		t.Errorf("another tenant has %+v, %v", list, err)
	}
}

// The time from the arrival of a payload to its incident is measured for what opens or joins one, and not for
// an event that comes again (03-c3-kernel.md section 6).
func TestTheTimeToAnIncident(t *testing.T) {
	s := newSite(t)
	e := s.stores("acme", s.alert(cart, "a"), s.alert("host:ext/db01", "b"))
	s.clk.Advance(1500 * time.Millisecond)
	s.emits("acme", e)
	s.clk.Advance(time.Hour)
	s.emits("acme", e)
	n := 0
	for _, x := range s.meters.Series() {
		if x.Name == "aiops_correlate_incident_seconds" {
			n++
			if x.Count != 2 || x.Value != 3 {
				t.Errorf("the times to two incidents are %+v, want 1.5 s for each", x)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d series of the time to an incident, want one", n)
	}
}

// The jobs of a row that was away run in any order, so the event of the end of an alert may come before that
// of its beginning. The last state that its sender gave counts, and never the order of the events (ADR-026,
// the addition of 2026-12-24): a late beginning opens nothing, since nothing would end it, and an alert that
// is over in an open incident does not fire there again.
func TestTheLastStateOfAnAlertCounts(t *testing.T) {
	s := newSite(t)
	late, end := s.stores("acme", s.alert(cart, "a")), s.stores("acme", s.alert(cart, "a", over, by(correlator.Ended)))
	s.emits("acme", end)
	s.emits("acme", late)
	if in, err := s.inc.On(s.as("acme"), ref(t, cart)); !errors.Is(err, incidents.ErrNotFound) {
		t.Errorf("a beginning that came after its end opens %+v, %v", in, err)
	}
	s.sends("acme", s.alert(cart, "b"), s.alert(cart, "c"))
	late, end = s.stores("acme", s.alert(cart, "b", at("P1"))), s.stores("acme", s.alert(cart, "b", over))
	s.emits("acme", end)
	s.emits("acme", late)
	if in := s.on(cart); in.Total != 2 || in.Firing != 1 || in.Priority != "P3" {
		t.Errorf("with an alert that is over %d of %d fire, at %s", in.Firing, in.Total, in.Priority)
	}
	end, anew := s.stores("acme", s.alert(cart, "c", over)), s.stores("acme", s.alert(cart, "c", func(a *signals.Stored) { a.IdempotencyKey = "c/2" }))
	s.emits("acme", anew)
	s.emits("acme", end)
	if in := s.on(cart); in.Total != 2 || in.Firing != 1 {
		t.Errorf("with an alert that fires anew %d of %d fire", in.Firing, in.Total)
	}
	s.sends("acme", s.alert(cart, "c", over, func(a *signals.Stored) { a.IdempotencyKey = "c/2" }))
	if list, err := s.inc.List(s.as("acme"), incidents.Filter{Open: true}); err != nil || len(list) != 0 {
		t.Errorf("once every alert is over there are %+v, %v", list, err)
	}
}

// The placement of an alert is older than its incident may be: what is open now decides, and a storm
// and an overflow keep the rule that says so.
func TestTheRuleOnTheTimeline(t *testing.T) {
	s := newSite(t)
	s.sends("acme", s.alert(cart, "a", by(correlator.Join)), s.alert("storm:now", "b", by(correlator.Storm)), s.alert("storm:unmapped", "c", by(correlator.Overflow)))
	s.sends("acme", s.alert(cart, "d", by(correlator.Open)), s.alert("storm:now", "e", by(correlator.Storm)))
	for key, want := range map[string]string{cart: "open join", "storm:now": "storm storm", "storm:unmapped": "unmapped-cap"} {
		list, err := s.inc.Timeline(s.as("acme"), s.on(key).ID, 0)
		must(t, err)
		var rules []string
		for _, l := range list {
			rules = append(rules, l.Rule)
		}
		if got := strings.Join(rules, " "); got != want {
			t.Errorf("the rules on %s are %q, want %q", key, got, want)
		}
	}
	// An alert that a storm has stays there, whatever its placement says.
	s.sends("acme", s.alert(cart, "b", at("P1")))
	if in := s.on("storm:now"); in.Priority != "P1" || in.Total != 2 {
		t.Errorf("the storm is %+v", in)
	}
}

var (
	says   = func(text string) *harnesses.Step { return &harnesses.Step{Message: &harnesses.Message{Text: text}} }
	calls  = &harnesses.Step{ModelCall: &harnesses.ModelCall{Request: 1, Tier: "standard"}}
	answer = func(text string, by harnesses.StoppedBy) *harnesses.Step {
		return &harnesses.Step{Answer: &harnesses.Answer{Text: text, StoppedBy: by}}
	}
)

// An incident on a service is investigated once by itself: the gate is asked, the run is of the agent
// of the pillar and has the incident as its subject, its findings are on the timeline while it goes
// on, and the answer gives the incident back.
func TestARunByItself(t *testing.T) {
	s := newSite(t)
	s.answers(calls, says("the disk is slow"), calls, answer("It is the disk.", harnesses.Done))
	s.sends("acme", s.alert(cart, "a"))
	in := s.on(cart)
	if len(in.Runs) != 1 || in.Runs[0].State != incidents.RunWaiting || in.Runs[0].By != "" {
		t.Fatalf("the runs of an incident that opens are %+v", in.Runs)
	}
	s.works()
	in = s.get(in.ID)
	run := in.Runs[0]
	if in.State != incidents.Open || run.State != incidents.RunComplete || run.Text != "It is the disk." || run.Harness != harnessesfake.Default || run.StoppedBy != "done" || run.Steps != 2 || run.Uncovered() != "" || run.Started.IsZero() || run.Ended.IsZero() {
		t.Errorf("the incident is %s and its run %+v", in.State, run)
	}
	rec, err := s.record(run.ID)
	if err != nil || rec.Task.Kind != harnesses.Investigate || rec.Task.Agent != "incident" || rec.Task.Subject != incidents.Subject(in.ID) || rec.Task.Trigger != cart {
		t.Errorf("the run is asked for with %+v, %v", rec, err)
	}
	want := []string{"incident.opened", "investigation.started", "investigation.finding", "investigation.completed"}
	var kinds []string
	for _, l := range s.lines(in.ID) {
		kind, _, _ := strings.Cut(l, ":")
		kinds = append(kinds, strings.TrimSuffix(kind, " open"))
	}
	if !slices.Equal(kinds, want) || s.says(in.ID, "the disk is slow") != 1 {
		t.Errorf("the timeline is %v", s.lines(in.ID))
	}
	if got := s.heard(in.ID); !slices.Equal(got, []string{"incident.opened", "investigation.finding", "investigation.completed"}) {
		t.Errorf("the events are %v", got)
	}
	if got := s.held("SELECT kind || ' ' || id FROM casefile.artifact"); !slices.Equal(got, []string{"rca " + run.ID}) {
		t.Errorf("the artifacts are %v", got)
	}
	s.later(time.Hour)
	if n := s.dispatched(); n != 1 {
		t.Errorf("%d runs are dispatched, want one", n)
	}
}

// A tenant whose tree is not mounted: the job of the investigation snoozes and no attempt counts, until
// the tree is there and the investigation goes on.
func TestTheInvestigationSnoozesOnNoTree(t *testing.T) {
	s := newSite(t)
	trees, tp := treesfake.New()
	kerneltest.Mount(s.root, tp)
	trees.Set("acme", false)
	s.register(func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: "It is the disk.", StoppedBy: harnesses.Done}})
	})
	s.sends("acme", s.alert(cart, "a"))
	in := s.on(cart)
	s.works() // the tree is away: the job snoozes, and the attempt does not count
	if held := s.jobs.Held(); len(held) != 1 || held[0].Job.Kind != "investigate" || held[0].State != jobsfake.Waiting || held[0].Attempts != 0 {
		t.Fatalf("the jobs are %+v, want one investigate waiting with no attempt", held)
	}
	trees.Set("acme", true)
	s.later(time.Hour) // the tree is there: the investigation goes on
	if run := s.get(in.ID).Runs[0]; run.State != incidents.RunComplete || run.Text != "It is the disk." {
		t.Errorf("with the tree there the run is %+v, want it complete", run)
	}
}

// The not-covered marker (row 5 of the P1 list; ADR-030 decision 14): what joins after the start of the
// analysis, while it goes on too, is counted in one line on the answer, the first time says so in the
// event, no join starts a run, and a person has it investigated again.
func TestTheMarkerAndInvestigateAgain(t *testing.T) {
	s := newSite(t)
	s.sends("acme", s.alert(cart, "a"))
	in := s.on(cart)
	s.register(func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
		if s.dispatched() == 1 { // an alert joins while the first run goes on
			s.sends("acme", s.alert(cart, "during"))
			if got := s.on(cart); got.State != incidents.Investigating || got.Runs[0].State != incidents.RunRunning || got.Runs[0].Uncovered() != "" {
				t.Errorf("while the run goes on the incident is %s and the run %+v", got.State, got.Runs[0])
			}
		}
		step := *answer("It is the disk.", harnesses.Done)
		step.Run = req.Run.ID
		return out.Send(&step)
	})
	s.works()
	const line = "1 alert and 0 changes arrived after this analysis started and are not accounted for."
	if got := s.get(in.ID).Runs[0]; got.Uncovered() != line {
		t.Errorf("after the run the line is %q, want %q", got.Uncovered(), line)
	}
	if e := s.told(in.ID); !e[len(e)-1].Uncovered || e[len(e)-1].topic != incidents.TopicCompleted {
		t.Errorf("the last event is %+v, want the end of the run with the marker", e[len(e)-1])
	}
	change := s.change("db", "workload:prod/shop/Deployment/other", cart)
	s.sends("acme", s.alert(cart, "later"), change)
	s.sends("acme", change) // the controller sends it again
	s.sends("acme", s.alert(cart, "later", over))
	if got := s.get(in.ID).Runs[0]; got.Uncovered() != "2 alerts and 1 change arrived after this analysis started and are not accounted for." || s.says(in.ID, "A change landed on what the incident is about: pipeline db at the revision r1 is synced") != 1 {
		t.Errorf("after a join and a change the line is %q, and the timeline\n%s", got.Uncovered(), strings.Join(s.lines(in.ID), "\n"))
	}
	for _, e := range s.told(in.ID)[3:] {
		if e.topic == incidents.TopicJoined && e.Uncovered {
			t.Errorf("the marker is there already, and the event says that it is new: %+v", e)
		}
	}
	s.later(time.Hour)
	if n := s.dispatched(); n != 1 {
		t.Errorf("a join starts a run: %d are dispatched", n)
	}
	again, err := s.inc.Investigate(s.as("acme"), amy, in.ID)
	must(t, err)
	s.works()
	got := s.get(in.ID)
	if len(got.Runs) != 2 || got.Runs[0].ID != again.ID || got.Runs[0].By != amy.Subject() || got.Runs[0].State != incidents.RunComplete || got.Runs[0].Uncovered() != "" || got.Runs[1].Uncovered() == "" {
		t.Errorf("investigated again the runs are %+v", got.Runs)
	}
	if s.says(in.ID, "A person asks for an investigation") != 1 || s.says(in.ID, "The investigation starts for "+amy.Subject()) != 1 {
		t.Errorf("the timeline is\n%s", strings.Join(s.lines(in.ID), "\n"))
	}
	// The first alert that the new answer does not know sets the marker anew.
	s.sends("acme", s.alert(cart, "newest"))
	if e := s.told(in.ID); !e[len(e)-1].Uncovered || e[len(e)-1].Run != again.ID {
		t.Errorf("the last event is %+v, want the marker on the second run", e[len(e)-1])
	}
	s.sends("acme", s.alert(cart, "gravest", at("P1")))
	s.retells(in.ID)
}

// An unmapped incident and that of a control are investigated when a person asks, and a storm never
// (row 4 of the P1 list). No denial of a run touches the event that pages.
func TestWhoIsInvestigated(t *testing.T) {
	s := newSite(t)
	s.sends("acme", s.alert("unmapped:x", "a", at("P1")), s.alert("storm:now", "b", at("P1"), by(correlator.Storm)))
	id, err := s.inc.Open(s.as("acme"), incidents.Opening{Key: ref(t, "control:workload-04"), Pillar: "compliance", Title: "A control fails", Priority: "P3", Basis: "a finding"})
	must(t, err)
	s.settles()
	s.later(time.Hour)
	if n := s.dispatched(); n != 0 {
		t.Fatalf("%d runs start by themselves", n)
	}
	s.routes.Compose(map[string]string{"incident": "", "compliance": ""})
	for _, in := range []string{s.on("unmapped:x").ID, id} {
		_, err := s.inc.Investigate(s.as("acme"), amy, in)
		must(t, err)
		s.works()
		if r := s.get(in); len(r.Runs) != 1 || r.Runs[0].State != incidents.RunComplete {
			t.Errorf("the run that a person asks for on %s is %+v", r.Key, r.Runs)
		}
	}
	if rec, err := s.record(s.get(id).Runs[0].ID); err != nil || rec.Task.Agent != "compliance" {
		t.Errorf("the incident of a control is with the agent %+v, %v", rec, err)
	}
	storm := s.on("storm:now")
	if _, err := s.inc.Investigate(s.as("acme"), amy, storm.ID); !errors.Is(err, incidents.ErrState) {
		t.Errorf("a run on a storm: %v, want ErrState", err)
	}
	if e := s.told(storm.ID); len(e) != 1 || !e[0].Meets("P2") {
		t.Errorf("the events of the storm are %+v, want one that meets the threshold", e)
	}
}

// What a run waits for is on the timeline once, the incident is open meanwhile, and the run starts when
// it may: after the kill switch, a listener of the gate that is not active, a slot, and a change that is
// under way. A listener that denies ends it.
func TestARunThatWaits(t *testing.T) {
	s := newSite(t)
	s.sends("acme", s.alert(cart, "a"))
	in := s.on(cart)
	waits := func(what, why string) {
		t.Helper()
		s.later(time.Minute)
		s.later(time.Minute)
		if got := s.get(in.ID); got.State != incidents.Open || got.Runs[0].State != incidents.RunWaiting || got.Runs[0].Waits != why || s.says(in.ID, "The investigation waits: "+why) != 1 {
			t.Errorf("%s: the incident is %s, its run %+v, and the timeline\n%s", what, got.State, got.Runs[0], strings.Join(s.lines(in.ID), "\n"))
		}
	}
	s.paused.Store(true)
	waits("agents-paused", "the agents are paused")
	s.paused.Store(false)
	storm := composition.Row{ID: "storm-mode", Plugin: "aiops/storm-mode", State: kernel.Failed, Hooks: []string{incidents.Investigate.Name()}}
	s.expects(storm)
	waits("a listener that failed", "the row storm-mode is not active")
	s.expects()
	s.runs.Refuse(&harnesses.Wait{Why: harnesses.NoSlot, After: time.Minute})
	waits("no slot", "every slot of the tenant is taken")
	if n := s.says(in.ID, "The investigation starts"); n != 0 {
		t.Errorf("%d lines say that it starts, and it did not", n)
	}
	s.runs.Refuse(nil)
	s.unloads("harnesses")
	s.later(time.Hour)
	if got := s.get(in.ID); got.State != incidents.Open || got.Runs[0].State != incidents.RunWaiting {
		t.Errorf("with no harnesses the incident is %s and its run %+v", got.State, got.Runs[0])
	}

	// A denial of a listener that is there.
	s = newSite(t)
	s.sends("acme", s.alert(cart, "a"))
	in = s.on(cart)
	denier := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "quiet"}).Plugin(kernel.Define(kernel.Plugin{ID: "test/quiet", Hooks: []kernel.HookUse{incidents.Investigate.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			incidents.Investigate.On(c, kernel.DefaultStage, func(_ context.Context, i incidents.Investigation) (incidents.Verdict, error) {
				if i.Incident.ID != in.ID {
					t.Errorf("the gate is asked about %+v", i)
				}
				return incidents.Deny, nil
			})
			return nil
		}}), nil)
	must(t, denier.Await(t.Context()))
	s.works()
	if got := s.get(in.ID).Runs[0]; got.State != incidents.RunDenied || got.Failure != "the row quiet denies it" || s.dispatched() != 0 {
		t.Errorf("the run that a listener denies is %+v after %d dispatches", got, s.dispatched())
	}
}

// A run that a harness fails is tried again and has failed after the third time, with why on the
// timeline. One that a cap cut short, and one with no answer, are incomplete. The incident is open after
// each of them.
func TestHowARunEnds(t *testing.T) {
	s := newSite(t)
	s.sends("acme", s.alert(cart, "a"))
	in := s.on(cart)
	var gives func(*harnesses.Request, harnesses.Sink) error
	s.register(func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error { return gives(req, out) })
	gives = func(*harnesses.Request, harnesses.Sink) error { return errors.New("the loop is broken") }
	for range 4 {
		s.later(time.Hour)
	}
	time.Sleep(200 * time.Millisecond) // the breaker of the fake lets the next one through
	got := s.get(in.ID)
	if got.State != incidents.Open || got.Runs[0].State != incidents.RunFailed || !strings.Contains(got.Runs[0].Failure, "the loop is broken") || s.dispatched() != 3 || s.says(in.ID, "failed and is tried again") != 2 || s.says(in.ID, "investigation.completed: The investigation failed") != 1 {
		t.Errorf("after %d dispatches the incident is %s, its run %+v, and the timeline\n%s", s.dispatched(), got.State, got.Runs[0], strings.Join(s.lines(in.ID), "\n"))
	}
	again := func() incidents.Run {
		t.Helper()
		_, err := s.inc.Investigate(s.as("acme"), amy, in.ID)
		must(t, err)
		s.works()
		return s.get(in.ID).Runs[0]
	}
	gives = func(req *harnesses.Request, out harnesses.Sink) error {
		step := *answer("Maybe the disk.", harnesses.Steps)
		step.Run = req.Run.ID
		return out.Send(&step)
	}
	if r := again(); r.State != incidents.RunIncomplete || !slices.Equal(r.Flags, []string{"incomplete"}) || r.Text != "Maybe the disk." || r.StoppedBy != "steps" {
		t.Errorf("the run that a cap cut short is %+v", r)
	}
	if got := s.get(in.ID); got.State != incidents.Open {
		t.Errorf("the incident is %s", got.State)
	}
}

// A person who resolves or merges an incident ends its run, which goes on in the harness: its context
// ends with the transaction.
func TestTheEndOfAnIncidentEndsItsRun(t *testing.T) {
	s := newSite(t)
	s.sends("acme", s.alert(cart, "a"), s.alert("host:ext/db01", "b", at("P1")))
	in, other := s.on(cart), s.on("host:ext/db01")
	cancelled := make(chan struct{}, 1)
	s.register(func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
		if !strings.Contains(fmt.Sprint(s.subject(req.Run.ID)), in.ID) {
			step := *answer("Nothing.", harnesses.Done)
			step.Run = req.Run.ID
			return out.Send(&step)
		}
		if err := s.inc.Merge(s.as("acme"), bob, in.ID, other.ID); err != nil {
			t.Error(err)
		}
		select {
		case <-ctx.Done():
			cancelled <- struct{}{}
		case <-time.After(10 * time.Second):
			t.Error("the run goes on after its incident was merged")
		}
		return ctx.Err()
	})
	s.works()
	select {
	case <-cancelled:
	default:
		t.Error("the run was not cancelled")
	}
	s.later(time.Hour)
	if got := s.get(in.ID); got.State != incidents.Merged || got.Into != other.ID || got.Runs[0].State != incidents.RunCancelled {
		t.Errorf("the merged incident is %s and its run %+v", got.State, got.Runs[0])
	}
	got := s.get(other.ID)
	if got.Total != 2 || got.Priority != "P1" || s.says(other.ID, "is merged into this one, with 1 alert") != 1 {
		t.Errorf("the incident that survives is %+v", got)
	}
	s.sends("acme", s.alert(cart, "a", over))
	if got = s.get(other.ID); got.Firing != 1 {
		t.Errorf("the merged alert clears, and %d of the survivor fire", got.Firing)
	}
}

// An incident follows the change that a person asked for on what it is about, by the events and the
// ledger (05-c3-pillars.md section 5.3): through the approval and the write to its end.
func TestAChangeOnTheIncident(t *testing.T) {
	const web = "workload:prod/shop/Deployment/web"
	on := func(a *signals.Stored) { a.Entities = []entity.Ref{ref(t, web)} }
	setup := func(t *testing.T, rollback string) (*site, incidents.Record, func(string, ...any) changes.Change) {
		s := newSite(t)
		s.unloads("harnesses")
		s.sends("acme", s.alert(cart, "a", on))
		in := s.on(cart)
		c, err := s.changes().Propose(s.as("acme"), amy, changes.Plan{Executor: "kubernetes", Action: "scale", Target: ref(t, web), Tier: 1, Rollback: rollback})
		must(t, err)
		return s, in, func(topic string, _ ...any) changes.Change {
			t.Helper()
			all := s.ledger.Changes("acme")
			c = all[len(all)-1]
			for _, x := range all {
				if x.ID == c.ID {
					c = x
				}
			}
			s.tells(topic, c)
			return c
		}
	}
	is := func(t *testing.T, s *site, id string, want incidents.State) {
		t.Helper()
		if got := s.get(id); got.State != want {
			t.Errorf("the incident is %s, want %s; the timeline is\n%s", got.State, want, strings.Join(s.lines(id), "\n"))
		}
	}
	behind := func(t *testing.T, s *site, id string, want ...string) {
		t.Helper()
		list, err := s.inc.Behind(s.as("acme"), id)
		must(t, err)
		var got []string
		for _, a := range list {
			got = append(got, a.Row+" "+a.SourceID)
		}
		if slices.Sort(got); !slices.Equal(got, want) {
			t.Errorf("behind the change %s are %v, want %v", id, got, want)
		}
	}
	t.Run("to the end", func(t *testing.T) {
		s, in, tells := setup(t, "scale back")
		c := tells(approval.TopicRequested)
		is(t, s, in.ID, incidents.AwaitingApproval)
		if err := s.inc.Merge(s.as("acme"), amy, in.ID, "other"); !errors.Is(err, incidents.ErrNotFound) {
			t.Errorf("a merge while an approval waits: %v", err)
		}
		must(t, s.ledger.Approve("acme", c.ID))
		tells(changes.TopicApproved)
		is(t, s, in.ID, incidents.Remediating)
		if err := s.inc.Close(s.as("acme"), amy, in.ID, ""); !errors.Is(err, incidents.ErrState) {
			t.Errorf("an end while a write is under way: %v, want ErrState", err)
		}
		s.applies(c.ID)
		tells(changes.TopicApplied)
		is(t, s, in.ID, incidents.Verifying)
		s.sends("acme", s.alert(cart, "a", on, over))
		is(t, s, in.ID, incidents.Verifying) // the verdict says so, and not the alert
		must(t, s.ledger.Conclude("acme", c.ID, changes.VerdictCleared, ""))
		tells(changes.TopicVerdict)
		is(t, s, in.ID, incidents.Resolved)
		if got := s.heard(in.ID); !slices.Equal(got, []string{"incident.opened", "incident.moved", "incident.moved", "incident.moved", "incident.moved", "investigation.completed", "incident.resolved"}) {
			t.Errorf("the events are %v", got)
		}
	})
	t.Run("events in another order", func(t *testing.T) {
		s, in, tells := setup(t, "scale back")
		c := s.ledger.Changes("acme")[0]
		must(t, s.ledger.Approve("acme", c.ID))
		s.applies(c.ID)
		must(t, s.ledger.Conclude("acme", c.ID, changes.VerdictStillPresent, ""))
		for _, topic := range []string{changes.TopicVerdict, changes.TopicApplied, changes.TopicApproved} {
			tells(topic)
			is(t, s, in.ID, incidents.Open)
		}
		if n := s.says(in.ID, "with the verdict still_present"); n != 1 {
			t.Errorf("the verdict is on the timeline %d times", n)
		}
	})
	t.Run("denied", func(t *testing.T) {
		s, in, tells := setup(t, "scale back")
		c := tells(approval.TopicRequested)
		s.ends(c, approval.Denied) // the ledger has not heard of it yet
		is(t, s, in.ID, incidents.Open)
		must(t, s.ledger.Deny("acme", c.ID))
		s.ends(c, approval.Denied)
		is(t, s, in.ID, incidents.Open)
	})
	t.Run("expired", func(t *testing.T) {
		s, in, tells := setup(t, "scale back")
		c := tells(approval.TopicRequested)
		must(t, s.ledger.Lapse("acme", c.ID))
		s.ends(c, approval.Expired)
		is(t, s, in.ID, incidents.Escalated)
		if _, err := s.inc.Investigate(s.as("acme"), amy, in.ID); !errors.Is(err, incidents.ErrState) {
			// the run that waited since the opening is still there
			if got := s.get(in.ID); got.Runs[0].State != incidents.RunWaiting {
				t.Errorf("a run on an escalated incident: %v", err)
			}
		}
		s.sends("acme", s.alert(cart, "a", on, over))
		is(t, s, in.ID, incidents.Resolved)
	})
	t.Run("a rollback", func(t *testing.T) {
		s, in, tells := setup(t, "scale back")
		c := tells(approval.TopicRequested)
		must(t, s.ledger.Approve("acme", c.ID))
		s.applies(c.ID)
		must(t, s.ledger.Conclude("acme", c.ID, changes.VerdictFailed, ""))
		s.tells(changes.TopicVerdict, s.ledger.Changes("acme")[0])
		is(t, s, in.ID, incidents.AwaitingApproval)
		back := tells(approval.TopicRequested)
		if back.Plan.RollbackOf != c.ID || s.get(in.ID).Change != back.ID {
			t.Errorf("the incident follows %q, want the rollback %+v", s.get(in.ID).Change, back)
		}
		must(t, s.ledger.Lapse("acme", back.ID))
		s.ends(back, approval.Expired)
		is(t, s, in.ID, incidents.Escalated)
		behind(t, s, back.ID, "sender a")
	})
	t.Run("a rollback after a person ended the incident", func(t *testing.T) {
		s, in, tells := setup(t, "scale back")
		c := tells(approval.TopicRequested)
		must(t, s.ledger.Approve("acme", c.ID))
		s.applies(c.ID)
		must(t, s.ledger.Conclude("acme", c.ID, changes.VerdictFailed, ""))
		s.tells(changes.TopicVerdict, s.ledger.Changes("acme")[0])
		must(t, s.inc.Close(s.as("acme"), amy, in.ID, ""))
		n := len(s.lines(in.ID))
		back := tells(approval.TopicRequested)
		behind(t, s, back.ID, "sender a")
		if got := s.lines(in.ID); len(got) != n || s.get(in.ID).State != incidents.Resolved {
			t.Errorf("the rollback changes an incident that has ended:\n%s", strings.Join(got, "\n"))
		}
	})
	t.Run("on two incidents, with an alert that joins later", func(t *testing.T) {
		s, _, tells := setup(t, "scale back")
		s.sends("acme", s.alert("service:prod/shop/till", "b", on))
		s.sends("acme", s.change("web", web))
		c := tells(approval.TopicRequested)
		s.sends("acme", s.alert(cart, "c", on))
		behind(t, s, c.ID, "sender a", "sender b", "sender c")
		for _, id := range []string{"signal:change-web", "change-0", ""} {
			if got, err := s.inc.Behind(s.as("acme"), id); !errors.Is(err, incidents.ErrNotFound) || len(got) != 0 {
				t.Errorf("behind %q are %v, %v; want ErrNotFound", id, got, err)
			}
		}
	})
	t.Run("no way back", func(t *testing.T) {
		s, in, _ := setup(t, changes.Noop)
		c := s.ledger.Changes("acme")[0]
		must(t, s.ledger.Approve("acme", c.ID))
		s.applies(c.ID)
		must(t, s.ledger.Conclude("acme", c.ID, changes.VerdictFailed, ""))
		s.tells(changes.TopicVerdict, s.ledger.Changes("acme")[0])
		is(t, s, in.ID, incidents.Escalated)
		if got := s.heard(in.ID); got[len(got)-1] != incidents.TopicEscalated {
			t.Errorf("the events are %v", got)
		}
	})
	t.Run("two at once", func(t *testing.T) {
		s, in, _ := setup(t, "scale back")
		_, err := s.changes().Propose(s.as("acme"), amy, changes.Plan{Executor: "kubernetes", Action: "restart", Target: ref(t, web), Tier: 1, Rollback: changes.Noop})
		must(t, err)
		all := s.ledger.Changes("acme")
		s.tells(approval.TopicRequested, all[0])
		s.tells(approval.TopicRequested, all[1])
		s.ends(all[0], approval.Denied)
		is(t, s, in.ID, incidents.AwaitingApproval) // on the second
		if got := s.get(in.ID); got.Change != all[1].ID {
			t.Errorf("the incident follows %s, want %s", got.Change, all[1].ID)
		}
	})
}

// A merge raises the severity, the criticality and the priority of the incident that stays, as an alert that
// joins does, and lowers none.
func TestAMergeRaisesWhatOnlyRises(t *testing.T) {
	s := newSite(t)
	grave := func(a *signals.Stored) { a.Severity, a.Criticality = "critical", "critical" }
	s.sends("acme", s.alert("service:prod/shop/cart", "Slow"))
	s.sends("acme", s.alert("service:prod/shop/pay", "Down", at("P1"), grave))
	from, into := s.on("service:prod/shop/pay"), s.on("service:prod/shop/cart")
	must(t, s.inc.Merge(s.as("acme"), amy, from.ID, into.ID))
	if got := s.get(into.ID); got.Priority != "P1" || got.Severity != "critical" || got.Criticality != "critical" {
		t.Errorf("after the merge the incident has the priority %s, the severity %s and the criticality %q", got.Priority, got.Severity, got.Criticality)
	}
}

// A label of any length reaches the row, and the events of a tenant come one after another: a reference that
// the store does not take would hold up every later alert of the tenant for ever. The longest that there is
// goes through, as the key and as an entity of the alert.
func TestTheLongestReference(t *testing.T) {
	s := newSite(t)
	var b strings.Builder
	for b.Len() < 5000 {
		b.WriteString(rand.Text()) // which PostgreSQL does not make shorter
	}
	name := b.String()
	for {
		if _, err := signals.ServiceOf(name, map[string]string{}); err == nil {
			break
		}
		name = name[:len(name)-1]
	}
	k, err := signals.ServiceOf(name, map[string]string{})
	must(t, err)
	s.sends("acme", s.alert(k.String(), "Long", func(a *signals.Stored) { a.Canonical = map[string]string{"service": name} }))
	s.sends("acme", s.alert("service:prod/shop/cart", "Down"))
	if got := s.on("service:prod/shop/cart"); got.Total != 1 {
		t.Errorf("the alert behind the long one is on %+v", got)
	}
}

// A merge takes back what still waits for an approval on the incident that ends (05-c3-pillars.md section
// 5.3): the change that it follows and any other one, a person's and a rollback alike. The incident that
// survives offers the actions again. A write that has begun is not called off, and neither is what waits on
// an incident that nobody merged.
func TestAMergeTakesBackWhatWaits(t *testing.T) {
	s := newSite(t)
	s.unloads("harnesses")
	const web, till = "workload:prod/shop/Deployment/web", "workload:prod/shop/Deployment/till"
	on := func(target string) func(*signals.Stored) {
		return func(a *signals.Stored) { a.Entities = []entity.Ref{ref(t, target)} }
	}
	s.sends("acme", s.alert(cart, "a", on(web)))
	s.sends("acme", s.alert("service:prod/shop/till", "b", on(till)))
	from, into := s.on(cart), s.on("service:prod/shop/till")
	asks := func(action, target string) string {
		c, err := s.changes().Propose(s.as("acme"), amy, changes.Plan{Executor: "kubernetes", Action: action, Target: ref(t, target), Tier: 1, Rollback: "scale back"})
		must(t, err)
		s.tells(approval.TopicRequested, c)
		return c.ID
	}
	one, two, other := asks("scale", web), asks("restart", web), asks("scale", till)
	must(t, s.ledger.Approve("acme", two)) // and nobody told the incident yet
	must(t, s.inc.Merge(s.as("acme"), amy, from.ID, into.ID))
	s.works()
	says := "the incident " + from.ID + " is merged into " + into.ID
	for id, want := range map[string]changes.State{one: changes.Denied, two: changes.Denied, other: changes.PendingApproval} {
		c, err := s.changes().Get(s.as("acme"), id)
		must(t, err)
		if c.State != want || want == changes.Denied && c.Reason != says {
			t.Errorf("after the merge the change %s is %s (%q), want %s", c.Plan.Action, c.State, c.Reason, want)
		}
	}
	// The end of a ticket that was taken back says nothing of another change of its plan, which asks again.
	c, err := s.changes().Get(s.as("acme"), other)
	must(t, err)
	digest := c.Plan.Digest()
	payload, err := json.Marshal(approval.Event{ApprovalID: "t", Digest: hex.EncodeToString(digest[:]), State: approval.Denied, Tier: 1, Reason: approval.ReasonWithdrawn})
	must(t, err)
	s.emits("acme", events.Event{Topic: approval.TopicDecided, Payload: payload})
	if got := s.get(into.ID); got.State != incidents.AwaitingApproval || got.Change != other {
		t.Errorf("the surviving incident is %s and follows %s, want it to wait on its own change %s", got.State, got.Change, other)
	}
}

// What the check of a write reads: the alerts of the incident that the change was proposed for, wherever
// they went, and for a rollback those of the change that it undoes.
func TestTheAlertsBehindAChange(t *testing.T) {
	const web, db = "workload:prod/shop/Deployment/web", "workload:prod/shop/Deployment/db"
	s := newSite(t)
	s.unloads("harnesses")
	behind := func(what, id string, want ...string) {
		t.Helper()
		got, err := s.inc.Behind(s.as("acme"), id)
		var names []string
		for _, a := range got {
			names = append(names, a.Row+" "+a.SourceID)
		}
		if err != nil || !slices.Equal(names, want) {
			t.Errorf("behind %s are %v, %v; want %v", what, names, err, want)
		}
	}
	propose := func(target string) changes.Change {
		t.Helper()
		c, err := s.changes().Propose(s.as("acme"), amy, changes.Plan{Executor: "kubernetes", Action: "scale", Target: ref(t, target), Tier: 1, Rollback: "scale back"})
		must(t, err)
		return c
	}
	s.sends("acme", s.alert(cart, "a", func(a *signals.Stored) { a.Entities = []entity.Ref{ref(t, web)} }))
	in, c := s.on(cart), propose(web)
	if _, err := s.inc.Behind(s.as("acme"), c.ID); !errors.Is(err, incidents.ErrNotFound) {
		t.Errorf("behind a change that no incident has heard of: %v, want ErrNotFound", err)
	}
	s.tells(approval.TopicRequested, c)
	behind("a change", c.ID, "sender a")
	s.sends("acme", s.alert(cart, "b"))
	behind("a change after another alert joined", c.ID, "sender a", "sender b")

	must(t, s.ledger.Approve("acme", c.ID))
	s.applies(c.ID)
	must(t, s.ledger.Conclude("acme", c.ID, changes.VerdictFailed, ""))
	for _, x := range s.ledger.Changes("acme") {
		if x.ID == c.ID {
			s.tells(changes.TopicVerdict, x)
		}
	}
	must(t, s.inc.Close(s.as("acme"), amy, in.ID, ""))
	for _, x := range s.ledger.Changes("acme") {
		if x.Plan.RollbackOf == c.ID {
			before := s.lines(in.ID)
			s.tells(approval.TopicRequested, x)
			behind("the rollback, which came when the incident had ended", x.ID, "sender a", "sender b")
			if got := s.lines(in.ID); !slices.Equal(got, before) || s.get(in.ID).State != incidents.Resolved {
				t.Errorf("the rollback moves an incident that has ended: %v", got)
			}
		}
	}

	s.sends("acme", s.alert(cart, "c", func(a *signals.Stored) { a.Entities = []entity.Ref{ref(t, db)} }))
	s.sends("acme", s.alert("unmapped:other", "d"))
	one, two, c := s.on(cart), s.on("unmapped:other"), propose(db)
	s.tells(approval.TopicRequested, c)
	must(t, s.inc.Merge(s.as("acme"), amy, one.ID, two.ID))
	behind("a change whose incident was merged", c.ID, "sender c", "sender d")

	_, err := s.inc.Open(s.as("acme"), incidents.Opening{Key: ref(t, "service:prod/shop/pay"), Pillar: "compliance", Title: "A finding", Priority: "P3", Basis: "a finding"})
	must(t, err)
	c = propose("service:prod/shop/pay")
	s.tells(approval.TopicRequested, c)
	behind("the change of an incident that no sender told of", c.ID)
}

// The routes of /v1/incidents (03-c3-kernel.md section 8.8).
func TestTheRoutes(t *testing.T) {
	s := newSite(t)
	s.sends("acme", s.alert(cart, "a"))
	s.sends("acme", s.alert("unmapped:x", "b"))
	in, other := s.on(cart), s.on("unmapped:x")
	s.works()
	if code, _ := s.request("GET", "/v1/incidents", ""); code != http.StatusUnauthorized {
		t.Errorf("a request of nobody is answered %d", code)
	}
	var asked []tenants.Permission
	s.http.Identify(func(r *http.Request) (context.Context, bool) { return identities.With(s.as("acme"), amy), true })
	s.http.Permit(func(_ context.Context, p tenants.Permission) bool { asked = append(asked, p); return true })
	base := "/v1/incidents/" + in.ID
	for _, c := range []struct {
		method, path, body string
		code               int
		part               string
	}{
		{"GET", "/v1/incidents", "", 200, `{"incidents":[{"id":"` + other.ID},
		{"GET", "/v1/incidents?open=true&limit=1&after=" + other.ID, "", 200, `{"incidents":[{"id":"` + in.ID},
		{"GET", "/v1/incidents?state=resolved", "", 200, `{"incidents":[]}`},
		{"GET", "/v1/incidents?state=odd", "", 400, "no such state"},
		{"GET", "/v1/incidents?limit=0", "", 400, "limit"},
		{"GET", "/v1/incidents?open=maybe", "", 400, "open"},
		{"GET", base, "", 200, `"key":"` + cart + `"`},
		{"GET", base, "", 200, `"state":"complete"`},
		{"GET", "/v1/incidents/none", "", 404, "no such incident"},
		{"GET", "/v1/incidents/%00", "", 404, "no such incident"},
		{"GET", base + "/timeline", "", 200, `"rule":"open"`},
		{"GET", base + "/timeline?after=1000", "", 200, `{"entries":[]}`},
		{"GET", base + "/timeline?after=x", "", 400, "after"},
		{"POST", base + ":feedback", `{"rating":"wrong","fix":"the cache"}`, 204, ""},
		{"POST", base + ":feedback", `{"rating":"odd"}`, 400, "feedback"},
		{"POST", base + ":investigate", "", 202, `"state":"waiting"`},
		{"POST", base + ":investigate", `{"into":"x"}`, 400, "no request"},
		{"POST", "/v1/incidents/" + other.ID + ":merge", `{"into":"` + in.ID + `"}`, 204, ""},
		{"POST", "/v1/incidents/" + other.ID + ":merge", `{"into":"` + in.ID + `"}`, 409, "it is merged"},
		{"POST", base + ":merge", `{}`, 400, "no request"},
		{"POST", base + ":resolve", `{"fix":"emptied it","who":"bob"}`, 400, "no request"},
		{"POST", base + ":resolve", `{"fix":"emptied it"}`, 204, ""},
		{"POST", base + ":resolve", ``, 409, "it is resolved"},
		{"POST", base + ":delete", ``, 404, "no such incident"},
		{"POST", "/v1/incidents/none:resolve", ``, 404, "no such incident"},
	} {
		if code, text := s.request(c.method, c.path, c.body); code != c.code || !strings.Contains(text, c.part) {
			t.Errorf("%s %s %s is answered %d %s, want %d with %q", c.method, c.path, c.body, code, text, c.code, c.part)
		}
	}
	if !slices.Contains(asked, tenants.IncidentsView) || !slices.Contains(asked, tenants.IncidentsAct) || len(slices.Compact(slices.Sorted(slices.Values(asked)))) != 2 {
		t.Errorf("the routes ask for %v", asked)
	}
	if got := s.get(in.ID); got.State != incidents.Resolved || len(got.Feedback) != 1 || got.Feedback[0].Fix != "emptied it" {
		t.Errorf("the incident is %s with the feedback %+v", got.State, got.Feedback)
	}
}

// Incidents open, are told of and end while no agent, no ledger, no router and no listener is there
// (03-c3-kernel.md section 10, A16 and A24), and what a payload brought meanwhile is not lost.
func TestWithoutItsNeighbours(t *testing.T) {
	s := newSite(t)
	for _, name := range []string{"http", "harnesses", "changes", "routing"} {
		s.unloads(name)
	}
	s.sends("acme", s.alert(cart, "a", at("P1")))
	in := s.on(cart)
	if e := s.told(in.ID); len(e) != 1 || !e[0].Meets("P2") {
		t.Errorf("the events are %+v", e)
	}
	s.sends("acme", s.alert(cart, "a", over))
	if got := s.get(in.ID); got.State != incidents.Resolved {
		t.Errorf("the incident is %s", got.State)
	}
}

// ended is a provider of harnesses whose every run ends as the test says.
type ended struct {
	harnesses.Registry
	res harnesses.Result
	err error
}

func (ended) Get(context.Context, string) (*harnesses.Record, error) {
	return nil, harnesses.ErrNotFound
}

func (e ended) Dispatch(_ context.Context, t *harnesses.Task) (*harnesses.Result, error) {
	res := e.res
	res.Run = t.Run
	return &res, e.err
}

func (e ended) Follow(ctx context.Context, run string, _ int64, out func(*harnesses.Written) error) (*harnesses.Record, error) {
	if e.err != nil {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	res := e.res
	res.Run = run
	for i := range int64(3) { // the first attempt was cut by a restart
		if err := out(&harnesses.Written{Seq: i + 1, Attempt: 1 + int(i)/2, Step: *calls}); err != nil {
			return nil, err
		}
	}
	return &harnesses.Record{Result: res}, nil
}

// What the dispatcher makes of a run is kept as it is: a digest where there is no answer, the harness
// that stood in for another one, and the form and the flags that the checker gave. A task that no
// dispatcher takes fails at once, and a store that is away costs a run nothing.
func TestTheResultOfARun(t *testing.T) {
	for name, c := range map[string]struct {
		of   ended
		want func(incidents.Record, incidents.Run) bool
		says string
	}{
		"no answer": {ended{res: harnesses.Result{StoppedBy: harnesses.Deadline, Harness: "one", Digest: "It read [r1]."}}, func(_ incidents.Record, r incidents.Run) bool {
			return r.State == incidents.RunIncomplete && r.Digest == "It read [r1]." && r.Text == "" && r.Steps == 1 && slices.Equal(r.Flags, []string{"incomplete"})
		}, "The investigation ends with no answer, and with a digest of what it did, stopped by deadline after 1 step (incomplete)"},
		"another harness and a checker": {ended{res: harnesses.Result{StoppedBy: harnesses.Done, Harness: "one", Instead: "two", Answer: &harnesses.Answer{Text: "{}"},
			Checked: &harnesses.Checked{Contract: "rca/v1", Parsed: []byte(`{"summary":"x"}`), Flags: []string{"unresolved"}}}}, func(_ incidents.Record, r incidents.Run) bool {
			return r.State == incidents.RunComplete && r.Contract == "rca/v1" && string(r.RCA) == `{"summary":"x"}` && slices.Equal(r.Flags, []string{"unresolved"})
		}, "The harness two was selected and did not come: one did the investigation"},
		"no such pillar": {ended{err: fmt.Errorf("%w: the composition has no pillar", harnesses.ErrTask)}, func(_ incidents.Record, r incidents.Run) bool {
			return r.State == incidents.RunFailed && strings.Contains(r.Failure, "no pillar")
		}, "The investigation failed: "},
		"no store": {ended{err: errors.New("the store is away")}, func(in incidents.Record, r incidents.Run) bool {
			return in.State == incidents.Investigating && r.State == incidents.RunRunning
		}, "The investigation starts"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.unloads("harnesses")
			s.sends("acme", s.alert(cart, "a"))
			if err := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/ended", Provides: []kernel.AnyKey{harnesses.Key}, Apply: func(k *kernel.Context, _ any) error { return harnesses.Key.Provide(k, harnesses.Registry(c.of)) }}), nil).Await(t.Context()); err != nil {
				t.Fatal(err)
			}
			must(t, s.root.Settle(t.Context()))
			for range 5 {
				s.later(time.Minute)
			}
			in := s.on(cart)
			if !c.want(in, in.Runs[0]) || s.says(in.ID, c.says) != 1 {
				t.Errorf("the incident is %s, its run %+v, and the timeline\n%s", in.State, in.Runs[0], strings.Join(s.lines(in.ID), "\n"))
			}
		})
	}
}
