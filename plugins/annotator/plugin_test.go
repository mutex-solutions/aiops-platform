// SPDX-License-Identifier: Apache-2.0

package annotator_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/annotator"
	annotations "github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0/conformance"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// books are the incidents and the changes of these tests, by tenant and id.
type books struct {
	mu    sync.Mutex
	cases map[string]incidents.Record
	book  map[string]changes.Change
	told  map[string]changes.Candidate
}

type casebook struct {
	incidents.Incidents
	b *books
}

func (c casebook) Get(ctx context.Context, id string) (incidents.Record, error) {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	h, _ := tenants.FromContext(ctx)
	r, ok := c.b.cases[h.Tenant()+"/"+id]
	if !ok {
		return r, incidents.ErrNotFound
	}
	return r, nil
}

type ledger struct {
	changes.Changes
	b *books
}

func (l ledger) Get(ctx context.Context, id string) (changes.Change, error) {
	l.b.mu.Lock()
	defer l.b.mu.Unlock()
	h, _ := tenants.FromContext(ctx)
	c, ok := l.b.book[h.Tenant()+"/"+id]
	if !ok {
		return c, changes.ErrUnknown
	}
	return c, nil
}

func (l ledger) Told(ctx context.Context, id string) (changes.Candidate, error) {
	l.b.mu.Lock()
	defer l.b.mu.Unlock()
	h, _ := tenants.FromContext(ctx)
	c, ok := l.b.told[h.Tenant()+"/"+id]
	if !ok {
		return c, changes.ErrUnknown
	}
	return c, nil
}

// site is one process with the row over the fakes of what it needs, whose one tenant with a token is acme.
type site struct {
	*testing.T
	*books
	root   *kernel.Root
	server *server
	clk    *clockfake.Clock
	pii    *piifake.Fake
	outbox *eventsfake.Fake
	jobs   *jobsfake.Fake
	out    events.Events
	db     sql.DB
}

func newSite(t *testing.T, config map[string]any) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t), server: newServer(t), books: &books{cases: map[string]incidents.Record{}, book: map[string]changes.Change{}, told: map[string]changes.Candidate{}}}
	s.clk, _ = clockfake.New()
	s.pii, _, s.outbox, s.jobs = needs(s.root, s.clk.Now, "acme")
	kerneltest.Mount(s.root, sqlfake.New(t).Plugin)
	all := map[string]any{"url": s.server.URL + "/"}
	for k, v := range config {
		all[k] = v
	}
	if err := s.root.Plugin(annotator.Plugin, all).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(events.Key), kernel.Need(sql.Key)}, Apply: func(c *kernel.Context, _ any) error {
		s.out, s.db = events.Key.Of(c), sql.Key.Of(c)
		return nil
	}}))
	return s
}

func (s *site) provides() {
	s.Helper()
	kerneltest.Mount(s.root,
		kernel.Define(kernel.Plugin{ID: "test/cases", Provides: []kernel.AnyKey{incidents.Key}, Apply: func(c *kernel.Context, _ any) error {
			return incidents.Key.Provide(c, incidents.Incidents(casebook{b: s.books}))
		}}),
		kernel.Define(kernel.Plugin{ID: "test/ledger", Provides: []kernel.AnyKey{changes.Key}, Apply: func(c *kernel.Context, _ any) error {
			return changes.Key.Provide(c, changes.Changes(ledger{b: s.books}))
		}}))
	if err := s.root.Settle(s.Context()); err != nil {
		s.Fatal(err)
	}
}

func (s *site) has(tenant string, in incidents.Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cases[tenant+"/"+in.ID] = in
}

func (s *site) made(tenant string, c changes.Change) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.book[tenant+"/"+c.ID] = c
}

// sent has a sender tell of c, as the ledger does it: the change is on the books with its event.
func (s *site) sent(tenant string, c changes.Candidate) {
	s.Helper()
	s.mu.Lock()
	s.told[tenant+"/"+c.ID] = c
	s.mu.Unlock()
	s.tells(tenant, changes.TopicTold, c)
}

// tells emits an event of the tenant and runs what is due.
func (s *site) tells(tenant, topic string, payload any) {
	s.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		s.Fatal(err)
	}
	if err := s.db.InTx(tenantsfake.As(s.Context(), tenant), func(tx sql.Tx) error { return s.out.EmitTx(tx, events.Event{Topic: topic, Payload: b}) }); err != nil {
		s.Fatal(err)
	}
	s.works()
}

func (s *site) works() {
	s.Helper()
	if _, err := s.outbox.RunDue(s.Context()); err != nil {
		s.Fatal(err)
	}
	if _, err := s.jobs.RunDue(s.Context()); err != nil {
		s.Fatal(err)
	}
}

// waiting counts the jobs that are not final.
func (s *site) waiting() (n int) {
	for _, h := range s.jobs.Held() {
		if h.State == jobsfake.Waiting || h.State == jobsfake.Running {
			n++
		}
	}
	return n
}

// is holds the last annotation of acme, of so many, to what it has to say.
func (s *site) is(what string, n int, at, until time.Time, link string, tags []string, says ...string) {
	s.Helper()
	all := s.server.shown("acme")
	if len(all) != n {
		s.Fatalf("%s: %d annotations are shown, want %d: %+v", what, len(all), n, all)
	}
	a := all[n-1]
	if !a.At.Equal(at) || !a.Until.Equal(until) || a.Link != link {
		s.Errorf("%s: it is from %s to %s with the link %q, want %s to %s and %q", what, a.At, a.Until, a.Link, at, until, link)
	}
	for _, tag := range append(tags, "aiops") {
		if !slices.Contains(a.Tags, tag) {
			s.Errorf("%s: the tags are %v, without %s", what, a.Tags, tag)
		}
	}
	for _, x := range says {
		if !strings.Contains(a.Text, x) {
			s.Errorf("%s: it says %q, without %q", what, a.Text, x)
		}
	}
}

func ref(t testing.TB, s string) entity.Ref {
	t.Helper()
	r, err := entity.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

var start = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// The opening of an incident, its analysis and its end each leave one annotation, with the canonical
// service and cluster and a link to its page (05-c3-pillars.md section 5.3).
func TestTheAnnotationsOfAnIncident(t *testing.T) {
	s := newSite(t, nil)
	s.provides()
	in := incidents.Record{Incident: incidents.Incident{ID: "i-1", Key: ref(t, "service:prod/shop/cart")}, Title: "The cart is <down>", Summary: "Call alice.ng+oncall@mail.example.com", Priority: "P2",
		State: incidents.Open, Opened: start, Entities: []entity.Ref{ref(t, "workload:eu-1/shop/Deployment/cart")}}
	s.has("acme", in)
	e := incidents.Event{Incident: "i-1", Key: in.Key, Priority: "P2"}
	const page = "/d/aiops-incident?var-incident=i-1"
	tags := []string{"incident", "id:i-1", "service:cart", "cluster:eu-1"}
	s.tells("acme", incidents.TopicOpened, e)
	s.is("the opening", 1, start, time.Time{}, page, tags, "Opened: P2: The cart is <down>", "Call email-", "service:prod/shop/cart")
	if text := s.server.shown("acme")[0].Text; strings.Contains(text, "alice") {
		t.Errorf("%q left without the scrub", text)
	}

	run := incidents.Run{ID: "r-1", State: incidents.RunComplete, Ended: start.Add(time.Minute), Flags: []string{"unresolved"}, AlertsAfter: 1,
		RCA: json.RawMessage(`{"summary":"The disk is full.","cause":"A log grew.","followUps":["Rotate it"]}`)}
	denied := incidents.Run{ID: "r-0", State: incidents.RunDenied}
	in.Runs = []incidents.Run{run, denied}
	s.has("acme", in)
	e.Run = "r-0"
	s.tells("acme", incidents.TopicCompleted, e)
	e.Run = "r-1"
	s.tells("acme", incidents.TopicCompleted, e)
	s.is("the analysis", 2, run.Ended, time.Time{}, page, append(tags, "analysis"), "The analysis of P2: The cart is <down>", "unresolved", "The disk is full.", "A log grew.", "- Rotate it", "1 alert and 0 changes")

	in.State, in.Closed = incidents.Resolved, start.Add(time.Hour)
	s.has("acme", in)
	s.tells("acme", incidents.TopicResolved, e)
	s.tells("acme", incidents.TopicResolved, e) // once more, as the outbox may
	s.is("the end", 3, start, in.Closed, page, tags, "Resolved: P2: The cart is <down>")

	in.ID, in.State, in.Into = "i-2", incidents.Merged, "i-1"
	s.has("acme", in)
	e.Incident = "i-2"
	s.tells("acme", incidents.TopicMerged, e)
	s.is("a merge", 4, start, in.Closed, "/d/aiops-incident?var-incident=i-2", nil, "Merged into the incident i-1")

	// What the row does not find is not marked, and no job waits for it.
	e.Incident = "gone"
	s.tells("acme", incidents.TopicOpened, e)
	if n := len(s.server.shown("acme")); n != 4 || s.waiting() != 0 {
		t.Errorf("%d annotations and %d jobs after an incident that is purged", n, s.waiting())
	}
}

// Each change has one annotation, linked to its id in the ledger: one of this platform with its verdict
// once there is one, and one of a sender as it was told last (05-c3-pillars.md section 6). A change that
// wrote nothing has none.
func TestTheAnnotationsOfAChange(t *testing.T) {
	s := newSite(t, map[string]any{"pages": map[string]any{"change": "https://aiops.example.com/changes/{id}"}})
	s.provides()
	c := changes.Change{ID: "c-1", State: changes.Applied, Applied: start, Updated: start,
		Plan: changes.Plan{Executor: "kubernetes", Action: "rollout-restart", Target: ref(t, "workload:eu-1/shop/Deployment/cart"), Rollback: changes.Noop}}
	tags := []string{"change", "key-change:c-1", "cluster:eu-1"}
	const page = "https://aiops.example.com/changes/c-1"
	s.made("acme", c)
	s.tells("acme", changes.TopicApplied, c.Event())
	s.is("an applied change", 1, start, time.Time{}, page, tags, "rollout-restart: applied", "workload:eu-1/shop/Deployment/cart", "by kubernetes (platform)")
	c.State, c.Verdict, c.Updated = changes.Completed, changes.VerdictCleared, start.Add(time.Minute)
	s.made("acme", c)
	s.tells("acme", changes.TopicVerdict, c.Event())
	s.is("its verdict", 1, start, time.Time{}, page, tags, "rollout-restart: completed as cleared")

	lapsed := changes.Change{ID: "c-2", State: changes.Expired, Updated: start, Plan: c.Plan}
	s.made("acme", lapsed)
	s.tells("acme", changes.TopicVerdict, lapsed.Event())
	lost := changes.Change{ID: "c-3", State: changes.Uncertain, Verdict: changes.VerdictUncertain, Reason: changes.ExecutorLost, Updated: start.Add(time.Hour), Plan: c.Plan}
	s.made("acme", lost)
	s.tells("acme", changes.TopicVerdict, lost.Event())
	s.is("a change that nobody can tell of", 2, lost.Updated, time.Time{}, "https://aiops.example.com/changes/c-3", nil, "uncertain", "executor_lost")

	told := changes.Candidate{ID: "ext-1", Source: "gitops", Actor: changes.Automation, Start: start, Outcome: "synced", Summary: "shop at the revision abc", Targets: []entity.Ref{ref(t, "service:prod/shop/cart")}}
	s.sent("acme", told)
	s.is("a change of a sender", 3, start, time.Time{}, "https://aiops.example.com/changes/ext-1", []string{"change", "key-change:ext-1", "service:cart"}, "shop at the revision abc: synced", "by gitops (automation)")
	told.Outcome = "degraded"
	s.sent("acme", told)
	s.is("told again", 3, start, time.Time{}, "https://aiops.example.com/changes/ext-1", nil, "shop at the revision abc: degraded")
}

// A telling that could not be shown when it came does not go over the one that came after it.
func TestAChangeThatIsToldWhileTheServerIsAway(t *testing.T) {
	s := newSite(t, nil)
	s.provides()
	told := changes.Candidate{ID: "ext-1", Source: "gitops", Actor: changes.Automation, Start: start, Outcome: "synced", Summary: "shop"}
	s.server.away(true)
	s.sent("acme", told)
	s.server.away(false)
	told.Outcome = "degraded"
	s.sent("acme", told)
	s.is("told again", 1, start, time.Time{}, "/d/aiops-changes?var-change=ext-1", nil, "shop: degraded")
	for range 5 {
		s.clk.Advance(time.Hour)
		s.works()
	}
	if n := s.waiting(); n != 0 {
		t.Errorf("%d jobs wait after the server came back", n)
	}
	s.is("once each telling is shown", 1, start, time.Time{}, "/d/aiops-changes?var-change=ext-1", nil, "shop: degraded")
}

// The queries of the dashboards of aiops-dashboards, by aiops and the kind, find each mark.
func TestTheQueriesOfTheDashboards(t *testing.T) {
	s := newSite(t, nil)
	s.provides()
	on := ref(t, "workload:eu-1/shop/Deployment/cart")
	s.has("acme", incidents.Record{Incident: incidents.Incident{ID: "i-1", Key: on}, Title: "down", Priority: "P2", State: incidents.Open, Opened: start})
	s.tells("acme", incidents.TopicOpened, incidents.Event{Incident: "i-1", Key: on, Priority: "P2"})
	c := changes.Change{ID: "c-1", State: changes.Applied, Applied: start, Updated: start, Plan: changes.Plan{Executor: "kubernetes", Action: "rollout-restart", Target: on, Rollback: changes.Noop}}
	s.made("acme", c)
	s.tells("acme", changes.TopicApplied, c.Event())
	all := s.server.shown("acme")
	if len(all) != 2 {
		t.Fatalf("%+v are shown, want an incident and a change", all)
	}
	for _, kind := range []string{"incident", "change"} {
		if n := slices.IndexFunc(all, func(a conformance.Shown) bool { return tagged(a.Tags, []string{"aiops", kind}) }); n < 0 {
			t.Errorf("no annotation is found by aiops and %s", kind)
		}
	}
}

// The dashboard server takes no more than 500 bytes of tags. An incident on many things is shown with those
// that fit, and its text names the others; what the server refuses is not sent again.
func TestAnIncidentOnManyThings(t *testing.T) {
	s := newSite(t, nil)
	s.provides()
	in := incidents.Record{Incident: incidents.Incident{ID: "i-1", Key: ref(t, "service:prod/shop/cart")}, Title: "down", Priority: "P1", State: incidents.Open, Opened: start}
	for i := range 40 {
		in.Entities = append(in.Entities, ref(t, fmt.Sprintf("service:prod/shop/checkout-api-%02d", i)))
	}
	s.has("acme", in)
	s.tells("acme", incidents.TopicOpened, incidents.Event{Incident: "i-1", Key: in.Key})
	s.is("an incident on many services", 1, start, time.Time{}, "/d/aiops-incident?var-incident=i-1", []string{"incident", "id:i-1", "key-opened:i-1", "service:cart", "service:checkout-api-00"},
		"Opened: P1: down", "service:checkout-api-39")
	if n := s.waiting(); n != 0 {
		t.Errorf("%d jobs wait", n)
	}

	s.server.refuses(true)
	in.ID = "i-2"
	s.has("acme", in)
	before := len(s.server.called())
	s.tells("acme", incidents.TopicOpened, incidents.Event{Incident: "i-2", Key: in.Key})
	for range 3 {
		s.clk.Advance(time.Hour)
		s.works()
	}
	if n := len(s.server.called()) - before; n != 2 || s.waiting() != 0 { // it looks for the annotation first
		t.Errorf("an annotation that the server refuses is sent with %d calls, and %d jobs wait", n, s.waiting())
	}
}

// A server that is away delays an annotation and loses none, and holds up no event. A tenant that has no
// token gets none and no job of it waits. No log line and no error holds a token.
func TestAServerThatIsAway(t *testing.T) {
	s := newSite(t, nil)
	in := incidents.Record{Incident: incidents.Incident{ID: "i-1", Key: ref(t, "unmapped:x")}, Title: "down", Priority: "P3", State: incidents.Open, Opened: start}
	s.has("acme", in)
	s.has("globex", in)
	e := incidents.Event{Incident: "i-1", Key: in.Key}
	s.tells("acme", incidents.TopicOpened, e) // before there is a provider of incidents
	s.server.away(true)
	s.provides()
	s.works()
	s.tells("globex", incidents.TopicOpened, e)
	if n := s.waiting(); n != 1 || len(s.server.shown("acme")) != 0 {
		t.Fatalf("%d jobs wait and %d annotations are shown, want the job of acme alone", n, len(s.server.shown("acme")))
	}
	s.server.away(false)
	for range 5 {
		s.clk.Advance(time.Hour)
		s.works()
	}
	s.is("once the server is back", 1, start, time.Time{}, "/d/aiops-incident?var-incident=i-1", nil, "Opened: P3: down")
	if n := s.waiting(); n != 0 || len(s.server.shown("globex")) != 0 {
		t.Errorf("%d jobs wait after the server came back", n)
	}

	_, v := writer(s)
	s.server.away(true)
	a := annotations.Annotation{Key: "change:c", At: start, Text: "secret words"}
	_, err := v.Write(tenantsfake.As(t.Context(), "acme"), a)
	if err == nil || strings.Contains(err.Error(), tokenOf) || strings.Contains(err.Error(), "secret words") || !strings.Contains(err.Error(), "503") {
		t.Errorf("the error of a server that is down is %v", err)
	}
	if _, err := v.Write(tenantsfake.As(t.Context(), "globex"), a); err != annotations.ErrNowhere {
		t.Errorf("a tenant with no token gets %v, want ErrNowhere", err)
	}
	s.server.away(false)
	before := len(s.server.called())
	s.pii.Fail(context.DeadlineExceeded)
	if _, err := v.Write(tenantsfake.As(t.Context(), "acme"), a); err == nil || len(s.server.called()) != before {
		t.Errorf("with no scrub something left: %v", err)
	}
}

func writer(s *site) (c *kernel.Context, v annotations.Annotations) {
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/writer", Inject: []kernel.Dep{kernel.Need(annotations.Key)}, Apply: func(w *kernel.Context, _ any) error {
		c, v = w, annotations.Key.Of(w)
		return nil
	}}))
	return c, v
}

// Two writes of one key at the same time leave one annotation.
func TestWritesOfOneKeyAtOnce(t *testing.T) {
	s := newSite(t, nil)
	_, v := writer(s)
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			if _, err := v.Write(tenantsfake.As(t.Context(), "acme"), annotations.Annotation{Key: "change:c", At: start, Text: "x"}); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if got := s.server.shown("acme"); len(got) != 1 {
		t.Errorf("%d annotations of one key: %+v", len(got), got)
	}
}

func TestValidate(t *testing.T) {
	for what, c := range map[string]struct {
		config map[string]any
		says   string
	}{
		"no url":                       {map[string]any{}, "url"},
		"a url of another scheme":      {map[string]any{"url": "file:///etc/passwd"}, "url"},
		"a url with a credential":      {map[string]any{"url": "http://admin:x@dashboards.example.com"}, "url"},
		"no name of a secret":          {map[string]any{"url": "http://d.example.com", "auth": map[string]any{"secret": ""}}, "auth.secret"},
		"no time":                      {map[string]any{"url": "http://d.example.com", "timeout": "0s"}, "timeout"},
		"authorities for plain HTTP":   {map[string]any{"url": "http://d.example.com", "ca": "x"}, "ca"},
		"a page with no place for ids": {map[string]any{"url": "http://d.example.com", "pages": map[string]any{"incident": "/d/one"}}, "pages.incident"},
		"a page that runs":             {map[string]any{"url": "http://d.example.com", "pages": map[string]any{"change": "javascript:{id}"}}, "pages.change"},
	} {
		root := kerneltest.New(t)
		needs(root, time.Now)
		if err := root.Plugin(annotator.Plugin, c.config).Await(t.Context()); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want an error about %s", what, err, c.says)
		}
	}
}
