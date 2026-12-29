// SPDX-License-Identifier: Apache-2.0

package router_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/router"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	executorsfake "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0/fake"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	incidentsfake "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	notifiersfake "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/fake"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0/conformance"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// sink is a target. It keeps what it gets, and fails while down is set.
type sink struct {
	mu   sync.Mutex
	got  []notifiers.Notification
	down error
	not  string // a kind that it never takes
}

func (*sink) Capabilities() notifiers.Capabilities {
	return notifiers.Capabilities{Threads: true, Actions: true, Direct: true}
}

func (s *sink) Send(_ context.Context, n notifiers.Notification) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down != nil {
		return "", s.down
	}
	if n.Kind == s.not {
		return "", errors.New("the relay refuses the message")
	}
	s.got = append(s.got, n)
	return n.DedupeKey, nil
}

func (s *sink) fails(err error) { s.mu.Lock(); defer s.mu.Unlock(); s.down = err }

func (s *sink) refuses(kind string) { s.mu.Lock(); defer s.mu.Unlock(); s.not = kind }

func (s *sink) sent() []notifiers.Notification {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.got)
}

// site is one process with the row over the fakes of what it needs.
type site struct {
	*testing.T
	root   *kernel.Root
	fiber  *kernel.Fiber
	clk    *clockfake.Clock
	comp   *compositionfake.Reader
	jobs   *jobsfake.Fake
	meters *metricsfake.Fake
	kits   *executorsfake.Fake
	cases  *incidentsfake.Fake
	sends  *notifiersfake.Fake
	floor  *kernel.Fiber // of the notifiers
	inc    incidents.Incidents
	out    events.Events
	db     sql.DB
	outbox *eventsfake.Fake
	sinks  map[string]*sink
}

func newSite(t *testing.T, opts ...kerneltest.Option) *site {
	t.Helper()
	return newSiteWith(t, map[string]any{}, opts...)
}

func newSiteWith(t *testing.T, cfg map[string]any, opts ...kerneltest.Option) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t, opts...), sinks: map[string]*sink{}}
	var clk, comp, work, cases, sends kernel.Plugin
	s.clk, clk = clockfake.New()
	s.comp, comp = compositionfake.New()
	s.jobs, work = jobsfake.NewWith(s.clk.Now)
	s.cases, cases = incidentsfake.New()
	s.sends, sends = notifiersfake.New()
	outbox, relay := eventsfake.New()
	var meters, kits kernel.Plugin
	s.meters, meters = metricsfake.New()
	s.kits, kits = executorsfake.New()
	_, store := kvfake.NewWith(s.clk.Now)
	s.outbox = outbox
	kerneltest.Mount(s.root, clk, comp, work, relay, store, meters, kits, cases, sqlfake.New(t).Plugin)
	s.floor = s.root.Plugin(sends, nil)
	s.pillars(map[string]string{"incident": ""})
	s.fiber = s.root.Plugin(router.Plugin, cfg)
	if err := s.fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(incidents.Key), kernel.Need(events.Key), kernel.Need(sql.Key)}, Apply: func(c *kernel.Context, _ any) error {
		s.inc, s.out, s.db = incidents.Key.Of(c), events.Key.Of(c), sql.Key.Of(c)
		return nil
	}}))
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

func (s *site) pillars(of map[string]string) {
	g := composition.Generation{Scope: composition.ScopeProcess, Unmounted: []composition.Row{{ID: "pillar-off", Plugin: "core:group"}}}
	for id, channel := range of {
		g.Rows = append(g.Rows, composition.Row{ID: harnesses.PillarRow(id), Plugin: "core:group", State: kernel.Pending, Config: map[string]any{"defaultChannel": channel, "kinds": map[string]any{}}})
	}
	s.comp.Commit(g)
}

// receives registers a target.
func (s *site) receives(name string, classes ...notifiers.Class) *sink {
	s.Helper()
	k := &sink{}
	s.sinks[name] = k
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/" + name, Inject: []kernel.Dep{kernel.Need(notifiers.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return notifiers.Key.Of(c).Register(c, name, notifiers.Options{Receives: classes}, k)
	}}))
	return k
}

// tells emits an event of the tenant and runs what is due.
func (s *site) tells(tenant, topic string, payload any) {
	s.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		s.Fatal(err)
	}
	if err := s.db.InTx(s.as(tenant), func(tx sql.Tx) error { return s.out.EmitTx(tx, events.Event{Topic: topic, Payload: b}) }); err != nil {
		s.Fatal(err)
	}
	s.works()
}

func (s *site) works() {
	s.Helper()
	if _, err := s.outbox.RunDue(s.Context()); err != nil {
		s.Fatal(err)
	}
	for range 3 { // the job of an event makes that of a target
		if _, err := s.jobs.RunDue(s.Context()); err != nil {
			s.Fatal(err)
		}
	}
}

func (s *site) later(d time.Duration) { s.Helper(); s.clk.Advance(d); s.works() }

// waiting counts the jobs that are not final.
func (s *site) waiting() (n int) {
	for _, h := range s.jobs.Held() {
		if h.State == jobsfake.Waiting || h.State == jobsfake.Running {
			n++
		}
	}
	return n
}

func ref(t testing.TB, s string) entity.Ref {
	t.Helper()
	r, err := entity.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// opens makes an incident of acme on key, and returns it with the event that tells of it.
func (s *site) opens(key string) (incidents.Record, incidents.Event) {
	s.Helper()
	k := ref(s, key)
	id, err := s.inc.Open(s.as("acme"), incidents.Opening{Key: k, Pillar: "incident", Title: "The cart is down", Summary: "Every request fails", Priority: "P2", Basis: "down, criticality high"})
	if err != nil {
		s.Fatal(err)
	}
	r, err := s.inc.Get(s.as("acme"), id)
	if err != nil {
		s.Fatal(err)
	}
	return r, incidents.Event{Incident: id, Key: k, Pillar: "incident", State: r.State, Priority: "P2", Entry: 1}
}

func TestConformance(t *testing.T) { conformance.Run(t, MountRouting) }

// MountRouting is the mount that step 5 of plugin check looks up by its name.
func MountRouting(t *testing.T) *conformance.Env {
	s := newSite(t)
	return &conformance.Env{Root: s.root, Provider: s.fiber, Default: "incident", Compose: s.pillars,
		Receive: func(class notifiers.Class, names ...string) {
			for _, n := range names {
				s.receives(n, class)
			}
		},
		Away: func() {
			if err := s.floor.Dispose(t.Context()); err != nil {
				t.Fatal(err)
			}
		}}
}

func TestConfig(t *testing.T) {
	if _, err := router.Plugin.Decode(map[string]any{"defaultPillar": ""}); err == nil || !strings.Contains(err.Error(), "defaultPillar") {
		t.Errorf("no default pillar: %v", err)
	}
	if _, err := router.Plugin.Decode(map[string]any{"publicUrl": "aiops.example.com"}); err == nil || !strings.Contains(err.Error(), "publicUrl") {
		t.Errorf("an address with no scheme: %v", err)
	}
}

// A notice of an incident, and one of its page, has a link where the site says its address: to the page of the
// incident where the web interface is on, also in a process of another role, and else to the API (ADR-072, step 3).
func TestTheLinkOfANotice(t *testing.T) {
	web := composition.Row{ID: "web", Plugin: "aiops/web"}
	elsewhere := web
	elsewhere.Elsewhere = true
	for name, c := range map[string]struct {
		site string
		row  *composition.Row
		want string // before the id, "" for no link
	}{
		"no address":     {"", &elsewhere, ""},
		"no such row":    {"https://aiops.example.com/", nil, "https://aiops.example.com/v1/incidents/"},
		"switched off":   {"https://aiops.example.com", &web, "https://aiops.example.com/v1/incidents/"},
		"on, by the api": {"https://aiops.example.com/", &elsewhere, "https://aiops.example.com/ui/incidents/"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSiteWith(t, map[string]any{"publicUrl": c.site})
			g := composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: harnesses.PillarRow("incident"), Plugin: "core:group"}}}
			if c.row != nil {
				g.Unmounted = []composition.Row{*c.row}
			}
			s.comp.Commit(g)
			k := s.receives("mail", notifiers.Incident)
			in, e := s.opens("service:prod/shop/cart")
			s.tells("acme", incidents.TopicOpened, e)
			s.tells("acme", oncallproviders.TopicFailed, oncallproviders.PageEvent{Incident: in.ID, Key: in.Key, Priority: "P2", Provider: "pager"})
			if err := s.sends.Elapse(); err != nil {
				t.Fatal(err)
			}
			all := k.sent()
			if len(all) == 0 {
				t.Fatal("nothing is sent")
			}
			for _, n := range all {
				said := n.Body // a digest has the fields of its notices there
				for _, f := range n.Fields {
					said += "\n" + f.Name + ": " + f.Value
				}
				if want := "link: " + c.want + in.ID; strings.Contains(said, "link: ") != (c.want != "") || c.want != "" && !strings.Contains(said, want) {
					t.Errorf("the notice %s says %q, want %q", n.Title, said, want)
				}
			}
		})
	}
}

// A notice names the pillar whose agent has the incident, as Pillar chooses it, and not a label that names
// none of the composition: no channel is bound to that.
func TestANoticeNamesThePillarOfTheRun(t *testing.T) {
	s := newSite(t)
	k := s.receives("mail", notifiers.Incident)
	s.pillars(map[string]string{"incident": "", "change": ""})
	for hint, want := range map[string]string{"payments": "incident", "off": "incident", "": "incident", "change": "change"} {
		_, e := s.opens("service:prod/shop/cart-" + hint)
		e.Pillar = hint
		s.tells("acme", incidents.TopicOpened, e)
		if all := k.sent(); len(all) == 0 || all[len(all)-1].Pillar != want || !strings.HasPrefix(all[len(all)-1].IncidentKey, e.Key.String()+"#") {
			t.Errorf("the notices of an incident with the pillar %q are %+v, want the last with %q", hint, all, want)
		}
	}
}

// What a person is told of an incident on its way (06-c3-chatops-oncall.md section 3.1): each notice
// names the incident, its key and its priority, and says what a person can do.
func TestTheNoticesOfAnIncident(t *testing.T) {
	s := newSite(t)
	k := s.receives("mail", notifiers.Incident)
	in, e := s.opens("service:prod/shop/cart")
	last := func(what, topic string, e incidents.Event, title string, body ...string) notifiers.Notification {
		t.Helper()
		before := len(s.sends.Sent())
		s.tells("acme", topic, e)
		if err := s.sends.Elapse(); err != nil { // the window that folds the notices of one incident
			t.Fatal(err)
		}
		all := k.sent()
		if len(s.sends.Sent()) == before {
			t.Fatalf("%s: nothing is sent", what)
		}
		n := all[len(all)-1]
		for _, part := range append(body, title) {
			if !strings.Contains(n.Title+"\n"+n.Body, part) {
				t.Errorf("%s: the notice says %q and %q, want %q", what, n.Title, n.Body, part)
			}
		}
		if n.Class != notifiers.Incident && n.Class != notifiers.Digest || n.Severity != e.Priority || !strings.Contains(n.IncidentKey, e.Key.String()) {
			t.Errorf("%s: the notice is %+v", what, n)
		}
		return n
	}
	n := last("an opening", incidents.TopicOpened, e, "P2: The cart is down", "Every request fails", "down, criticality high")
	if len(n.Actions) != 1 || n.Actions[0] != (notifiers.Action{Kind: notifiers.Ack, Ref: in.ID}) {
		t.Errorf("the steps of an opening are %+v", n.Actions)
	}
	e.Was, e.Priority = "P2", "P1"
	last("a join that raises it", incidents.TopicJoined, e, "P1: The cart is down, from P2 before")

	run, err := s.inc.Investigate(s.as("acme"), identitiesfake.Caller("acme", "amy", true), in.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.cases.Finish("acme", in.ID, incidents.Run{State: incidents.RunIncomplete, StoppedBy: "steps", Steps: 9, Flags: []string{"incomplete", "unresolved"}, AlertsAfter: 2, Text: "{...}",
		RCA: json.RawMessage(`{"summary":"The disk is full.","cause":"A log grew.","followUps":["Rotate it"]}`)})
	e.Was, e.Run, e.Uncovered = "P1", run.ID, true
	last("an answer", incidents.TopicCompleted, e, "The analysis of The cart is down", "stopped by steps after 9 steps", "no one entity goes by that name", "The disk is full.", "A log grew.", "- Rotate it",
		"2 alerts and 0 changes arrived after this analysis started", "aiopsctl incident investigate "+in.ID)
	e.Entry = 3 // a line of its own
	last("the marker", incidents.TopicJoined, e, "The analysis is behind: The cart is down", "2 alerts and 0 changes arrived")
	e.Uncovered = false
	for topic, title := range map[string]string{incidents.TopicMoved: "A change on The cart is down", incidents.TopicEscalated: "Somebody has to look: ", incidents.TopicFinding: "A finding on ", incidents.TopicResolved: "Resolved: ", incidents.TopicMerged: "Merged: "} {
		last(topic, topic, e, title, "The investigation ends")
	}

	// What says nothing new is no notice.
	before := len(s.sends.Sent())
	s.tells("acme", incidents.TopicJoined, e)
	s.cases.Finish("acme", in.ID, incidents.Run{State: incidents.RunCancelled})
	s.tells("acme", incidents.TopicCompleted, e)
	gone := e
	gone.Incident = "none"
	s.tells("acme", incidents.TopicOpened, gone)
	s.tells("globex", incidents.TopicOpened, e) // an incident that this tenant does not have
	if got := len(s.sends.Sent()); got != before {
		t.Errorf("%d notices say nothing new", got-before)
	}
}

// Who gets what: a storm is a digest, an incident that nobody investigates by itself says why and how,
// and an approval has a class of its own.
func TestTheClassOfANotice(t *testing.T) {
	s := newSite(t)
	of := map[notifiers.Class]*sink{notifiers.Incident: s.receives("incidents", notifiers.Incident), notifiers.Digest: s.receives("digests", notifiers.Digest),
		notifiers.Approval: s.receives("approvals", notifiers.Approval), notifiers.Page: s.receives("pages", notifiers.Page)}
	for _, key := range []string{"unmapped:x", "control:workload-04", "storm:now", "storm:unmapped"} {
		in, e := s.opens(key)
		s.tells("acme", incidents.TopicOpened, e)
		class, part, steps := notifiers.Incident, "aiopsctl incident investigate "+in.ID, 2
		if e.Key.Kind() == entity.Storm {
			class, part, steps = notifiers.Digest, "nobody investigates it", 1
		}
		all := of[class].sent()
		if len(all) == 0 || !strings.Contains(all[len(all)-1].Body, part) || len(all[len(all)-1].Actions) != steps {
			t.Errorf("the notice of %s is not one of the class %s with %q: %+v", key, class, part, all)
		}
	}
	s.tells("acme", approval.TopicRequested, approval.Event{ApprovalID: "t1", Digest: "ab", State: approval.Open, Tier: 2})
	s.tells("acme", approval.TopicDecided, approval.Event{ApprovalID: "t1", Digest: "ab", State: approval.Open, Tier: 2}) // a vote
	s.tells("acme", approval.TopicDecided, approval.Event{ApprovalID: "t1", Digest: "ab", State: approval.Expired, Tier: 2})
	got := of[notifiers.Approval].sent()
	if len(got) != 2 || !strings.Contains(got[0].Title, "tier 2") || !strings.Contains(got[0].Body, "/v1/approvals/t1") || got[1].Title != "The approval t1 is expired" {
		t.Errorf("the notices of an approval are %+v", got)
	}
	if len(of[notifiers.Page].sent()) != 0 {
		t.Error("the router sends a page")
	}
}

// Each target has a job of its own, so one that is down delays no other and gets the notice once it is
// back. One whose row is away is asked for again, and the others get nothing twice. A tenant with no
// notifier has no job that waits.
// What becomes of a page, and a beat of the alerting path that stays away, are notices to every target
// that receives incidents, and no page (ADR-021 decision 4).
func TestTheNoticesOfPaging(t *testing.T) {
	s := newSite(t)
	in, pages := s.receives("incidents", notifiers.Incident), s.receives("pages", notifiers.Page)
	key, err := entity.Parse("service:prod/shop/cart")
	if err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	page := oncallproviders.PageEvent{Incident: "i-1", Key: key, Pillar: "incident", Priority: "P1", Provider: "probe", By: "amy", Via: oncallproviders.ViaAPI}
	for i, c := range []struct {
		topic       string
		payload     any
		title, body string
		key         string
	}{
		{oncallproviders.TopicAcked, page, "Acknowledged: P1: " + key.String(), "by amy, by the way of api", key.String() + "#"},
		{oncallproviders.TopicUnacknowledged, page, "Nobody answers", "probe asks nobody any more", key.String() + "#"},
		{oncallproviders.TopicFailed, page, "Nobody was paged", "did not accept", key.String() + "#"},
		{oncallproviders.TopicMissed, oncallproviders.WatchEvent{Since: since}, "The alerting path is silent", "since 2026-01-02T03:04:05Z", ""},
		{oncallproviders.TopicRecovered, oncallproviders.WatchEvent{Since: since}, "The alerting path is back", "since 2026-01-02T03:04:05Z", ""},
	} {
		if p, ok := c.payload.(oncallproviders.PageEvent); ok { // of an incident of its own, as those of one share a window
			p.Incident = fmt.Sprint("i-", i)
			c.payload, c.key = p, c.key+p.Incident
		}
		s.tells("acme", c.topic, c.payload)
		got := in.sent()
		if len(got) != i+1 {
			t.Fatalf("after %s the target has %d notices, want %d", c.topic, len(got), i+1)
		}
		if n := got[i]; n.Class != notifiers.Incident || n.Kind != c.topic || !strings.Contains(n.Title, c.title) || !strings.Contains(n.Body, c.body) || n.IncidentKey != c.key || n.Severity != "P1" {
			t.Errorf("the notice of %s is %+v", c.topic, n)
		}
	}
	if n := len(in.sent()); n != 5 || len(pages.sent()) != 0 {
		t.Errorf("of paging %d notices and %d pages left; want 5 and none", n, len(pages.sent()))
	}
}

func TestTheNoticeSnoozesOnNoTree(t *testing.T) {
	s := newSite(t)
	mail := s.receives("mail", notifiers.Incident)
	mail.fails(fmt.Errorf("acme: %w", tenanttrees.ErrNoTree))
	_, e := s.opens("service:prod/shop/cart")
	s.tells("acme", incidents.TopicOpened, e)
	if sent := s.sends.Sent(); len(sent) != 1 || !errors.Is(sent[0].Err, tenanttrees.ErrNoTree) {
		t.Fatal("want one call to mail that found no tree")
	}
	// The job of the event is done. Only the notice waits.
	held := s.jobs.Held()
	if len(held) != 2 || held[0].State != jobsfake.Completed || held[1].Job.Kind != "notify" {
		t.Fatal("want the completed job of the event and one notice")
	}
	if j := held[1]; j.State != jobsfake.Waiting || j.Attempts != 0 {
		t.Fatalf("the notice is %s with %d attempts, want waiting with none", j.State, j.Attempts)
	}
	mail.fails(nil)
	s.later(30 * time.Second)
	if got := mail.sent(); len(got) != 1 || got[0].Kind != incidents.TopicOpened {
		t.Error("with the tree back mail should have the opening once")
	}
	if n := s.waiting(); n != 0 {
		t.Errorf("%d jobs wait after the notice left", n)
	}
}

func TestATargetThatIsAway(t *testing.T) {
	s := newSite(t)
	_, e := s.opens("service:prod/shop/cart")
	s.tells("acme", incidents.TopicOpened, e)
	if held := s.waiting(); held != 0 {
		t.Errorf("with no notifier %d jobs wait", held)
	}
	mail, hook := s.receives("mail", notifiers.Incident), s.receives("hook", notifiers.Incident)
	mail.fails(errors.New("the relay does not answer"))
	s.sends.Away(notifiers.ErrAway)
	s.tells("acme", incidents.TopicEscalated, e)
	if len(hook.sent()) != 1 || len(mail.sent()) != 0 {
		t.Fatalf("%d and %d notices are out, want that of the target that is there", len(hook.sent()), len(mail.sent()))
	}
	mail.fails(nil)
	chat := s.receives("chat", notifiers.Incident) // the row that was away
	s.later(time.Minute)
	s.sends.Away(nil)
	s.later(time.Hour)
	if len(hook.sent()) != 1 || len(mail.sent()) != 1 || len(chat.sent()) != 1 {
		t.Errorf("%d, %d and %d notices are out, want one for each target", len(hook.sent()), len(mail.sent()), len(chat.sent()))
	}
	if held := s.waiting(); held != 0 {
		t.Errorf("%d jobs wait after each target has its notice", held)
	}
	// A row that never comes back holds up no notice for longer than a day.
	s.sends.Away(notifiers.ErrAway)
	s.tells("acme", incidents.TopicResolved, e)
	for range 30 {
		s.later(time.Hour)
	}
	if held := s.waiting(); held != 0 {
		t.Errorf("%d jobs wait for a target that never came", held)
	}
}

// unbound is a target that has no place for a notice until it is given one, as a webhook with no url.
type unbound struct {
	sink
	placed atomic.Bool
}

func (u *unbound) Reaches(context.Context) bool { return u.placed.Load() }

// A class that nobody receives makes no job, and the log says so once. A place that is set later counts from the
// next notice on.
func TestAClassThatNobodyReceives(t *testing.T) {
	log := new(logs)
	s := newSite(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(log, nil) }))
	k := &unbound{}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/unbound", Inject: []kernel.Dep{kernel.Need(notifiers.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return notifiers.Key.Of(c).Register(c, "hook", notifiers.Options{Receives: []notifiers.Class{notifiers.Incident}}, k)
	}}))
	for i := range 3 {
		_, e := s.opens(fmt.Sprint("service:prod/shop/cart-", i))
		s.tells("acme", incidents.TopicOpened, e)
	}
	if held := s.jobs.Held(); len(held) != 0 || len(s.sends.Sent()) != 0 {
		t.Errorf("with nobody who receives incidents there are %d jobs and %d messages", len(held), len(s.sends.Sent()))
	}
	if said := strings.Count(log.String(), "nobody receives the notices"); said != 1 {
		t.Errorf("the log says %d times that nobody receives incidents, want once:\n%s", said, log)
	}
	// Another class is another line, and an outage is none: somebody may come.
	s.tells("acme", approval.TopicRequested, approval.Event{ApprovalID: "t1", Digest: "ab", State: approval.Open, Tier: 2})
	s.sends.Away(notifiers.ErrAway)
	_, e := s.opens("service:prod/shop/till")
	s.tells("acme", incidents.TopicOpened, e)
	if said := strings.Count(log.String(), "nobody receives the notices"); said != 2 || s.waiting() != 1 {
		t.Errorf("with incidents and approvals the log says it %d times, and %d jobs wait for the row that is away; want 2 and 1", said, s.waiting())
	}
	k.placed.Store(true)
	s.sends.Away(nil)
	s.later(time.Minute)
	_, e = s.opens("service:prod/shop/shelf")
	s.tells("acme", incidents.TopicOpened, e)
	if got := k.sent(); len(got) != 2 {
		t.Errorf("with a place there are %d notices, want that of the incident that waited and the next one", len(got))
	}
}

// logs is what the row says.
type logs struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logs) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }

func (l *logs) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// With no dispatcher of notifiers the pillars are answered for, and what happens meanwhile is told once
// it is there.
func TestWithoutADispatcher(t *testing.T) {
	s := newSite(t)
	if err := s.floor.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.fiber.State(t.Context()); st != kernel.Active {
		t.Fatalf("the row is %s", st)
	}
	_, e := s.opens("service:prod/shop/cart")
	s.tells("acme", incidents.TopicOpened, e)
	f, p := notifiersfake.New()
	kerneltest.Mount(s.root, p)
	k := s.receives("mail", notifiers.Incident)
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.later(time.Minute)
	if len(k.sent()) != 1 || len(f.Sent()) != 1 {
		t.Errorf("%d notices are out, want that of the opening", len(k.sent()))
	}
}

// The events of an incident come each in the order of its topic alone, and each has jobs of its own, which
// any worker takes. A target has the opening first all the same, and then the others as they arose, each once.
func TestTheNoticesOfAnIncidentKeepTheirOrder(t *testing.T) {
	s := newSite(t)
	s.clk.Advance(time.Since(clockfake.Epoch) + time.Hour) // the fake of incidents has the clock of the machine
	mail := s.receives("mail", notifiers.Incident)
	in, e := s.opens("service:prod/shop/cart")
	run, err := s.inc.Investigate(s.as("acme"), identitiesfake.Caller("acme", "amy", true), in.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.cases.Finish("acme", in.ID, incidents.Run{State: incidents.RunComplete, Text: "It is the disk."})
	s.cases.Resolve("acme", in.ID)
	kinds := func() (out []string) {
		for _, n := range mail.sent() {
			out = append(out, n.Kind)
		}
		return out
	}
	lines, err := s.inc.Timeline(s.as("acme"), in.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	said := map[string]incidents.Event{}
	for _, l := range lines {
		x := e
		x.Entry = l.Seq
		if l.Kind == incidents.TopicCompleted {
			x.Run = run.ID
		}
		said[l.Kind] = x
	}
	mail.fails(errors.New("the relay does not answer"))
	s.tells("acme", incidents.TopicResolved, said[incidents.TopicResolved])
	mail.fails(nil)
	s.later(2 * time.Second)
	if got := kinds(); !slices.Equal(got, []string{incidents.TopicOpened}) {
		t.Fatalf("a target that was down for a moment has %q first, want the opening", got)
	}
	s.tells("acme", incidents.TopicCompleted, said[incidents.TopicCompleted])
	s.tells("acme", incidents.TopicOpened, said[incidents.TopicOpened])
	if err := s.sends.Elapse(); err != nil { // the window that folds the notices of one incident
		t.Fatal(err)
	}
	all := mail.sent()
	if len(all) != 2 || !strings.HasPrefix(all[1].Title, "2 ") || strings.Index(all[1].Body, "The analysis of") < 0 || strings.Index(all[1].Body, "The analysis of") > strings.Index(all[1].Body, "Resolved: ") {
		t.Fatalf("after the opening the target has %+v, want the analysis and then the end", all[1:])
	}
	// What becomes of a page comes behind what the incident told before it.
	in, e = s.opens("service:prod/shop/till")
	s.tells("acme", oncallproviders.TopicAcked, oncallproviders.PageEvent{Incident: in.ID, Key: in.Key, Pillar: "incident", Priority: "P2", Provider: "probe", By: "amy", Via: oncallproviders.ViaAPI})
	if got := kinds(); len(got) != 3 || got[2] != incidents.TopicOpened {
		t.Errorf("of an incident whose page is acknowledged at once the notices are %q, want its opening", got)
	}
	// A target that never takes one notice has the later ones, a minute late.
	in, _ = s.opens("service:prod/shop/shelf")
	s.cases.Resolve("acme", in.ID)
	mail.refuses(incidents.TopicOpened)
	e.Incident, e.Key, e.Entry = in.ID, in.Key, 2
	s.tells("acme", incidents.TopicResolved, e)
	if got := len(kinds()); got != 3 {
		t.Errorf("with an opening that the target does not take %d notices are out, want none more yet", got)
	}
	for range 5 {
		s.later(time.Minute)
	}
	if got := kinds(); len(got) != 4 || got[3] != incidents.TopicResolved {
		t.Errorf("behind a notice that the target never takes there are %q, want the end", got)
	}
}

// An earlier notice that the target does not take holds the later ones up for a minute, and not
// longer: the owed ones behind it still leave before the current notice.
func TestAFailedOwedNoticeHoldsUpTheLaterOnesOnlyForPatience(t *testing.T) {
	s := newSite(t)
	s.clk.Advance(time.Since(clockfake.Epoch) + time.Hour) // the fake of incidents has the clock of the machine
	mail := s.receives("mail", notifiers.Incident)
	in, e := s.opens("service:prod/shop/cart")
	if _, err := s.inc.Investigate(s.as("acme"), identitiesfake.Caller("acme", "amy", true), in.ID); err != nil {
		t.Fatal(err)
	}
	s.cases.Finish("acme", in.ID, incidents.Run{State: incidents.RunComplete, Text: "It is the disk."})
	s.cases.Resolve("acme", in.ID)
	lines, err := s.inc.Timeline(s.as("acme"), in.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines {
		if l.Kind == incidents.TopicResolved {
			e.Entry = l.Seq
		}
	}
	mail.refuses(incidents.TopicOpened)
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.InTx(s.as("acme"), func(tx sql.Tx) error {
		return s.out.EmitTx(tx, events.Event{Topic: incidents.TopicResolved, Payload: b})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.outbox.RunDue(s.Context()); err != nil {
		t.Fatal(err)
	}
	s.clk.Advance(2 * time.Minute)
	s.works()
	got := mail.sent()
	if len(got) != 1 || got[0].Kind != incidents.TopicCompleted {
		t.Fatalf("the messages are %+v, want the analysis before the end", got)
	}
	if err := s.sends.Elapse(); err != nil {
		t.Fatal(err)
	}
	if got = mail.sent(); len(got) != 2 || !strings.Contains(got[1].Title+"\n"+got[1].Body, "Resolved: ") {
		t.Errorf("the messages are %+v, want the analysis and then the end", got)
	}
}

// What becomes of a page comes behind every notice of its incident that the timeline holds before
// it, also when there are more lines than one read of the timeline returns.
func TestAPagingNoticeComesBehindAllEarlierLines(t *testing.T) {
	s := newSite(t)
	s.clk.Advance(time.Since(clockfake.Epoch) + time.Hour) // the fake of incidents has the clock of the machine
	mail := s.receives("mail", notifiers.Incident)
	in, _ := s.opens("service:prod/shop/cart")
	if _, err := s.inc.Investigate(s.as("acme"), identitiesfake.Caller("acme", "amy", true), in.ID); err != nil {
		t.Fatal(err)
	}
	for range 1500 {
		s.cases.Finish("acme", in.ID, incidents.Run{State: incidents.RunComplete, Text: "It is the disk."})
	}
	s.tells("acme", oncallproviders.TopicAcked, oncallproviders.PageEvent{Incident: in.ID, Key: in.Key, Pillar: "incident", Priority: "P2", Provider: "probe", By: "amy", Via: oncallproviders.ViaAPI})
	if err := s.sends.Elapse(); err != nil {
		t.Fatal(err)
	}
	got := mail.sent()
	if len(got) != 2 || !strings.HasPrefix(got[1].Title, "1501 more notices") || !strings.Contains(got[1].Body, "Acknowledged: P2: "+in.Key.String()) {
		t.Errorf("%d messages, the last %+v; want the opening, then a digest of all 1501 notices before the acknowledgement", len(got), got)
	}
}

// kit is an executor that writes nothing. It restarts and scales a workload of the cluster prod, and drains a
// node.
type kit struct{ executors.Executor }

func (kit) Describe(context.Context) (*executors.Spec, error) {
	action := func(name, title, params string, on changes.TargetKind) executors.ActionSpec {
		return executors.ActionSpec{Name: name, Title: title, Tier: 1, Params: json.RawMessage(params), Targets: []changes.TargetKind{on}, Effects: executors.Write, Rollback: changes.Noop, Deadline: time.Minute, Window: time.Minute}
	}
	return &executors.Spec{Actions: []executors.ActionSpec{action("rollout-restart", "Restart the rollout", `{"type":"object"}`, "workload"),
		action("scale", "Scale the workload", `{"type":"object","properties":{"replicas":{"type":"integer"}},"required":["replicas"]}`, "workload"), action("drain-node", "Drain the node", `{"type":"object"}`, "host:k8s")}}, nil
}

func (kit) Plan(_ context.Context, req *executors.PlanRequest) (*executors.Plan, error) {
	switch {
	case !strings.HasPrefix(req.Target.String(), "workload:prod/"):
		return nil, fmt.Errorf("%w: it has no credential for the cluster", executors.ErrTarget)
	case req.Action == "scale":
		return nil, executors.ErrParams
	}
	return &executors.Plan{Resolved: json.RawMessage(`{}`), PreState: json.RawMessage(`{}`)}, nil
}

// The end of an investigation offers the actions of the catalogue that the entities of the incident allow, as
// steps and in words, and none that the executor refuses. An opening waits for no executor, and an incident on
// which a change is under way, or that is over, offers nothing.
func TestTheActionsOfANotice(t *testing.T) {
	s := newSite(t)
	mail := s.receives("mail", notifiers.Incident)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/kit", Inject: []kernel.Dep{kernel.Need(executors.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return executors.Key.Of(c).Register(c, "kubernetes", kit{})
	}}))
	of := func(key string, state incidents.State) []notifiers.Notification {
		t.Helper()
		before := len(mail.sent())
		in, e := s.opens(key)
		s.tells("acme", incidents.TopicOpened, e)
		run, err := s.inc.Investigate(s.as("acme"), identitiesfake.Caller("acme", "amy", true), in.ID)
		if err != nil {
			t.Fatal(err)
		}
		s.cases.Finish("acme", in.ID, incidents.Run{State: incidents.RunComplete, Text: "It is the disk."})
		if state == incidents.Resolved {
			s.cases.Resolve("acme", in.ID)
		}
		e.Entry, e.Run = 3, run.ID
		s.tells("acme", incidents.TopicCompleted, e)
		if err := s.sends.Elapse(); err != nil {
			t.Fatal(err)
		}
		got := mail.sent()[before:]
		if len(got) != 2 || len(got[0].Actions) != 1 && !strings.HasPrefix(key, "unmapped:") {
			t.Fatalf("the notices on %s are %+v", key, got)
		}
		return got
	}
	const web = "workload:prod/shop/Deployment/web"
	n := of(web, incidents.Open)[1]
	if want := []notifiers.Action{{Kind: notifiers.Catalogue, Name: "rollout-restart", Ref: web}, {Kind: notifiers.Catalogue, Name: "scale", Ref: web}}; !slices.Equal(n.Actions, want) {
		t.Errorf("the steps behind an analysis are %+v, want %+v", n.Actions, want)
	}
	for _, want := range []string{"It is the disk.", "once a second person approves it", "\n- Restart the rollout: aiopsctl change request rollout-restart --target " + web + "\n", "aiopsctl change request scale --target " + web + ` --params '{"replicas": <integer>}'`} {
		if !strings.Contains(n.Body+"\n", want) {
			t.Errorf("the notice says %q, want %q in it", n.Body, want)
		}
	}
	for key, state := range map[string]incidents.State{"workload:prod/shop/Deployment/over": incidents.Resolved, "workload:other/shop/Deployment/web": incidents.Open, "host:k8s/other/n1": incidents.Open, "service:prod/shop/cart": incidents.Open} {
		if n := of(key, state)[1]; len(n.Actions) != 0 || strings.Contains(n.Body, "aiopsctl change request") {
			t.Errorf("the notice on %s, which is %s, offers %+v and says %q", key, state, n.Actions, n.Body)
		}
	}
}

// The line on what an analysis does not cover takes the place of its steps, and keeps them.
func TestTheActionsOfTheMarker(t *testing.T) {
	s := newSite(t)
	mail := s.receives("mail", notifiers.Incident)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/kit", Inject: []kernel.Dep{kernel.Need(executors.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return executors.Key.Of(c).Register(c, "kubernetes", kit{})
	}}))
	_, e := s.opens("workload:prod/shop/Deployment/web")
	e.Was, e.Uncovered = "P2", true
	s.tells("acme", incidents.TopicJoined, e)
	if got := mail.sent(); len(got) != 1 || len(got[0].Actions) != 2 || strings.Contains(got[0].Body, "aiopsctl change request") {
		t.Errorf("the notice of the marker is %+v, want one with both steps and without their commands", got)
	}
}

// A service token that ends is told of to who receives incidents: auth says so 30 days before.
func TestTheNoticeOfAServiceTokenThatEnds(t *testing.T) {
	s := newSite(t)
	mail, pages := s.receives("mail", notifiers.Incident), s.receives("pages", notifiers.Page)
	s.tells("acme", tokens.ExpiringTopic, map[string]any{"object": "jti-1", "detail": map[string]string{"name": "metrics-query-http", "expires": "2027-01-02T03:04:05Z"}})
	got := mail.sent()
	if len(got) != 1 || len(pages.sent()) != 0 || !strings.Contains(got[0].Title, "metrics-query-http ends at 2027-01-02T03:04:05Z") || !strings.Contains(got[0].Body, "connect.sh --renew") {
		t.Errorf("of a service token that ends the notices are %+v", got)
	}
}

// The time to the first notice is that of the opening alone, once for each target, and says when it was held back.
func TestTheTimeToTheFirstNotice(t *testing.T) {
	s := newSite(t)
	s.clk.Advance(time.Since(clockfake.Epoch) + 3*time.Second) // the fake of incidents has the clock of the machine
	s.receives("mail", notifiers.Incident)
	_, e := s.opens("service:prod/shop/cart")
	next := e
	next.Entry, next.Was, next.Priority = 2, "P2", "P1"
	s.tells("acme", incidents.TopicJoined, next)
	s.tells("acme", incidents.TopicOpened, e)
	var got []metrics.Series
	for _, x := range s.meters.Series() {
		if x.Name == "aiops_notify_first_seconds" {
			got = append(got, x)
		}
	}
	if len(got) != 1 || got[0].Count != 1 || got[0].Value < 2 || got[0].Value > 10 || got[0].Labels[len(got[0].Labels)-1].Value != "sent" {
		t.Errorf("the times to the first notice are %+v, want one of some three seconds", got)
	}
}
