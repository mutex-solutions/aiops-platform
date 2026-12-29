// SPDX-License-Identifier: Apache-2.0

package paging_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/paging"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	healthfake "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/conformance"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// casebook is the provider of incidents of these tests: it has the incidents that a test tells of, and
// keeps the lines that the row writes.
type casebook struct {
	incidents.Incidents
	mu   sync.Mutex
	kept map[string]*incidents.Record // by tenant and id
	said map[string][]incidents.Entry
	fail error
	then func() // runs once, behind the next Get
}

func (b *casebook) at(ctx context.Context, id string) (string, *incidents.Record, error) {
	h, _ := tenants.FromContext(ctx)
	k := h.Tenant() + " " + id
	if b.fail != nil {
		return k, nil, b.fail
	}
	if b.kept[k] == nil {
		return k, nil, incidents.ErrNotFound
	}
	return k, b.kept[k], nil
}

func (b *casebook) Get(ctx context.Context, id string) (incidents.Record, error) {
	b.mu.Lock()
	_, in, err := b.at(ctx, id)
	var got incidents.Record
	if err == nil {
		got = *in
	}
	then := b.then
	b.then = nil
	b.mu.Unlock()
	if then != nil {
		then()
	}
	return got, err
}

func (b *casebook) Note(ctx context.Context, id, text string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	k, _, err := b.at(ctx, id)
	if err == nil {
		b.said[k] = append(b.said[k], incidents.Entry{Seq: len(b.said[k]) + 1, Kind: incidents.KindNote, Text: text})
	}
	return err
}

func (b *casebook) Timeline(ctx context.Context, id string, after int) ([]incidents.Entry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	k, _, err := b.at(ctx, id)
	if err != nil {
		return nil, err
	}
	return slices.Clone(b.said[k][min(after, len(b.said[k])):]), nil
}

func (b *casebook) fails(err error) { b.mu.Lock(); defer b.mu.Unlock(); b.fail = err }

func (b *casebook) lines(tenant, id string) (out []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, l := range b.said[tenant+" "+id] {
		out = append(out, l.Text)
	}
	return out
}

// board is the provider of signals of these tests.
type board struct {
	signals.Registry
	mu     sync.Mutex
	groups map[string]signals.Group // by tenant and id
}

func (b *board) Group(ctx context.Context, id string) (signals.Group, error) {
	h, _ := tenants.FromContext(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	g, ok := b.groups[h.Tenant()+" "+id]
	if !ok {
		return g, signals.ErrUnknown
	}
	return g, nil
}

type told struct {
	tenant, topic string
	payload       json.RawMessage
}

// site is one process with the row over the fakes of what it needs, and a database.
type site struct {
	*testing.T
	root    *kernel.Root
	fiber   *kernel.Fiber
	tenants *tenantsfake.Fake
	clk     *clockfake.Clock
	comp    *compositionfake.Reader
	jobs    *jobsfake.Fake
	http    *httpfake.Fake
	outbox  *eventsfake.Fake
	cases   *casebook
	board   *board
	beside  map[string]*kernel.Fiber
	db      sql.DB
	raw     driver.Driver
	out     events.Events
	reg     oncallproviders.Registry
	health  health.Registry

	mu   sync.Mutex
	told []told
	n    int
}

// quick is the config of the tests, with changes: a call that hangs costs little of the real time, and a
// breaker lets a trial through after a second of the time of the site.
func quick(with ...map[string]any) map[string]any {
	cfg := map[string]any{"attempts": int64(3), "guard": map[string]any{"deadline": "2s", "inFlight": int64(4), "breakAfter": int64(3), "rest": "1s"}}
	for _, m := range with {
		maps.Copy(cfg, m)
	}
	return cfg
}

func newSite(t *testing.T, cfg map[string]any) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t), cases: &casebook{kept: map[string]*incidents.Record{}, said: map[string][]incidents.Entry{}}, board: &board{groups: map[string]signals.Group{}}, beside: map[string]*kernel.Fiber{}}
	db := sqlfake.For(t, paging.Plugin)
	var clk, work, web, dir, outbox kernel.Plugin
	s.clk, clk = clockfake.New()
	s.jobs, work = jobsfake.NewWith(s.clk.Now)
	s.http, web = httpfake.New()
	s.tenants, dir = tenantsfake.New()
	s.outbox, outbox = eventsfake.New()
	var comp kernel.Plugin
	s.comp, comp = compositionfake.New()
	_, store := kvfake.NewWith(s.clk.Now)
	_, well := healthfake.New()
	kerneltest.Mount(s.root, clk, work, dir, outbox, comp, store, well, db.Plugin)
	for name, p := range map[string]kernel.Plugin{"http": web,
		"incidents": kernel.Define(kernel.Plugin{ID: "test/casebook", Provides: []kernel.AnyKey{incidents.Key}, Apply: func(c *kernel.Context, _ any) error {
			return incidents.Key.Provide(c, incidents.Incidents(s.cases))
		}}),
		"signals": kernel.Define(kernel.Plugin{ID: "test/board", Provides: []kernel.AnyKey{signals.Key}, Apply: func(c *kernel.Context, _ any) error {
			return signals.Key.Provide(c, signals.Registry(s.board))
		}})} {
		s.beside[name] = s.root.Plugin(p, nil)
	}
	s.fiber = s.root.Plugin(paging.Plugin, cfg)
	if err := s.fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(oncallproviders.Key), kernel.Need(events.Key), kernel.Need(sql.Key), kernel.Need(driver.DriverKey), kernel.Need(health.Key)}, Apply: func(c *kernel.Context, _ any) error {
		s.mu.Lock()
		s.reg, s.out, s.db, s.raw, s.health = oncallproviders.Key.Of(c), events.Key.Of(c), sql.Key.Of(c), driver.DriverKey.Of(c), health.Key.Of(c)
		s.mu.Unlock()
		for _, topic := range oncallproviders.Notices() {
			if err := s.out.Subscribe(c, topic, func(ctx context.Context, e events.Event) error {
				h, _ := tenants.FromContext(ctx)
				s.mu.Lock()
				defer s.mu.Unlock()
				s.told = append(s.told, told{h.Tenant(), e.Topic, e.Payload})
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	}}))
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// emits writes an event of the tenant and has all that is due done.
func (s *site) emits(ctx context.Context, topic string, payload any, about ...string) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if err := s.db.InTx(ctx, func(tx sql.Tx) error { return s.out.EmitTx(tx, events.Event{Topic: topic, Payload: b}) }); err != nil {
		return err
	}
	return s.works(ctx, about...)
}

// heard reports whether no event waits: another call may be at the one of the incident of about.
func (s *site) heard(about []string) bool {
	if len(about) == 0 {
		return true
	}
	drained, err := s.outbox.Drained(s.Context())
	return err != nil || drained
}

// works runs what is due, until nothing of the tenant of ctx is left, or nothing of the incident of about:
// another call of a test may be at a job of this one.
func (s *site) works(ctx context.Context, about ...string) error {
	h, _ := tenants.FromContext(ctx)
	for {
		if _, err := s.outbox.RunDue(ctx); err != nil {
			return err
		}
		if _, err := s.jobs.RunDue(ctx); err != nil {
			return err
		}
		if _, err := s.outbox.RunDue(ctx); err != nil {
			return err
		}
		if !slices.ContainsFunc(s.jobs.Held(), func(j jobsfake.Held) bool {
			return j.Tenant == h.Tenant() && (len(about) == 0 || strings.Contains(string(j.Job.Payload), strconv.Quote(about[0]))) && (j.State == jobsfake.Running || j.State == jobsfake.Waiting && !j.Job.RunAt.After(s.clk.Now()))
		}) && s.heard(about) {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
}

// tell is an event of an incident of the tenant of ctx, which the casebook then has.
func (s *site) tell(ctx context.Context, topic string, e incidents.Event) error {
	h, _ := tenants.FromContext(ctx)
	state := map[string]incidents.State{incidents.TopicResolved: incidents.Resolved, incidents.TopicMerged: incidents.Merged}[topic]
	if state == "" {
		state = incidents.Open
	}
	s.cases.mu.Lock()
	s.cases.kept[h.Tenant()+" "+e.Incident] = &incidents.Record{Incident: incidents.Incident{ID: e.Incident, Key: e.Key}, State: state, Title: "SENDER TEXT", Pillar: e.Pillar, Priority: e.Priority}
	s.cases.mu.Unlock()
	return s.emits(ctx, topic, e, e.Incident)
}

// passes lets d pass, and returns once a round that it was the time for is made.
func (s *site) passes(d time.Duration) {
	s.clk.Advance(d)
	for s.clk.Pending() == 0 {
		time.Sleep(100 * time.Microsecond)
	}
}

// later lets d pass in steps of half a minute, as the row makes a round for each minute.
func (s *site) later(ctx context.Context, d time.Duration) error {
	for d > 0 {
		step := min(d, 30*time.Second)
		d -= step
		s.passes(step)
		if err := s.works(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// beat is a payload of the alert router with the beat of the tenant of ctx, and an alert beside it.
func (s *site) beat(ctx context.Context) error {
	h, _ := tenants.FromContext(ctx)
	s.passes(time.Second)
	s.mu.Lock()
	s.n++
	id := fmt.Sprint("g", s.n)
	s.mu.Unlock()
	s.board.mu.Lock()
	s.board.groups[h.Tenant()+" "+id] = signals.Group{ID: id, Received: s.clk.Now(), Signals: []signals.Stored{
		{Signal: signals.Signal{Kind: signals.Alert, State: signals.Firing, Labels: map[string]string{"alertname": "Other"}}},
		{Signal: signals.Signal{Kind: signals.Alert, State: signals.Firing, Labels: map[string]string{"alertname": "Watchdog"}}}}}
	s.board.mu.Unlock()
	return s.emits(ctx, signals.TopicReceived, signals.Received{Group: id, Alerts: 2})
}

func (s *site) toldOf(tenant, topic string) (out []json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.told {
		if e.tenant == tenant && e.topic == topic {
			out = append(out, e.payload)
		}
	}
	return out
}

// away disposes of a provider that the row does without.
func (s *site) away(name string) {
	s.Helper()
	must(s, s.beside[name].Dispose(s.Context()))
	must(s, s.root.Settle(s.Context()))
}

func (s *site) request(method, path, body string) (int, string) {
	s.Helper()
	res := s.http.Do(httpdef.Public, httptest.NewRequest(method, path, strings.NewReader(body)))
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	must(s, err)
	return res.StatusCode, string(raw)
}

// The guard half of the suite of the definition runs on the row: page once, acknowledge, escalate, the
// cache of who is on call, the dead-man watch, and "no provider is bound", on PostgreSQL.
func TestConformance(t *testing.T) { conformance.Run(t, MountOncallproviders) }

// MountOncallproviders is the mount that step 5 of plugin check looks up by its name.
func MountOncallproviders(t *testing.T) (conformance.Subject, *kernel.Root) {
	// A call that ends with its row goes on for the grace of the guard first, so the deadline is longer.
	s := newSite(t, quick(map[string]any{"guard": map[string]any{"deadline": "5s", "inFlight": int64(4), "breakAfter": int64(3), "rest": "1s"}}))
	return conformance.Dispatcher(s.fiber, conformance.Site{Tenants: s.tenants, Later: s.later, Beat: s.beat, Lines: s.cases.lines,
		Tell: func(ctx context.Context, topic string, e incidents.Event) error {
			s.passes(200 * time.Millisecond) // so the breaker of a provider that is well again gets its trial
			return s.tell(ctx, topic, e)
		},
		Told: func(tenant, topic string) int { return len(s.toldOf(tenant, topic)) }}), s.root
}
