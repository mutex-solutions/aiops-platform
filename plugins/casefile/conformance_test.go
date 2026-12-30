// SPDX-License-Identifier: Apache-2.0

package casefile_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/casefile"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	changesfake "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	harnessesfake "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/conformance"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	routingfake "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// amy and bob are people of acme.
var amy, bob = identitiesfake.Caller("acme", "amy", true), identitiesfake.Caller("acme", "bob", true)

// board is the provider of signals of these tests: it has the groups that a test stores, placed as the
// test says.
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

// Latest is the signal of the source id that came last, of whichever payload.
func (b *board) Latest(ctx context.Context, row, sourceID string) (last signals.Stored, err error) {
	h, _ := tenants.FromContext(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	err = signals.ErrUnknown
	for of, g := range b.groups {
		for _, s := range g.Signals {
			if strings.HasPrefix(of, h.Tenant()+" ") && s.Row == row && s.SourceID == sourceID && s.Seen.After(last.Seen) {
				last, err = s, nil
			}
		}
	}
	return last, err
}

type switches struct{ paused *atomic.Bool }

func (s switches) On(name string) bool { return name == launch.AgentsPaused && s.paused.Load() }

// site is one process with the row over the fakes of what it needs, and a database.
type site struct {
	*testing.T
	root     *kernel.Root
	fiber    *kernel.Fiber
	http     *httpfake.Fake
	clk      *clockfake.Clock
	jobs     *jobsfake.Fake
	runs     *harnessesfake.Fake
	meters   *metricsfake.Fake
	reg      harnesses.Registry
	ledgerOf changes.Changes
	audit    audit.Audit
	ledger   *changesfake.Fake
	routes   *routingfake.Fake
	comp     *compositionfake.Reader
	paused   atomic.Bool
	board    *board
	db       driver.Driver
	out      events.Events
	inc      incidents.Incidents
	relay    func() error
	groups   int

	mu     sync.Mutex
	events []told
	beside map[string]*kernel.Fiber // the providers that the row does without
}

// told is an event as a subscriber of another plugin gets it.
type told struct {
	tenant, topic string
	incidents.Event
}

func newSite(t *testing.T) *site {
	t.Helper()
	return newSiteWith(t, sqlfake.For(t, casefile.Plugin))
}

func newSiteWith(t *testing.T, db *sqlfake.Bundle) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t), board: &board{groups: map[string]signals.Group{}}, beside: map[string]*kernel.Fiber{}}
	var web, clk, work, runs, ledger, routes, comp, chain, meters kernel.Plugin
	s.http, web = httpfake.New()
	s.clk, clk = clockfake.New()
	s.jobs, work = jobsfake.NewWith(s.clk.Now)
	s.runs, runs = harnessesfake.New()
	s.ledger, ledger = changesfake.New()
	s.routes, routes = routingfake.New()
	s.meters, meters = metricsfake.New()
	s.comp, comp = compositionfake.New()
	_, chain = auditfake.New()
	_, dir := tenantsfake.New()
	outbox, relay := eventsfake.New()
	kerneltest.Mount(s.root, clk, work, relay, chain, dir, comp, meters, db.Plugin,
		kernel.Define(kernel.Plugin{ID: "test/launcher", Provides: []kernel.AnyKey{launch.KillSwitchesKey}, Apply: func(c *kernel.Context, _ any) error {
			return launch.KillSwitchesKey.Provide(c, launch.KillSwitches(switches{&s.paused}))
		}}))
	for name, p := range map[string]kernel.Plugin{"http": web, "harnesses": runs, "changes": ledger, "routing": routes, "signals": kernel.Define(kernel.Plugin{ID: "test/board", Provides: []kernel.AnyKey{signals.Key},
		Apply: func(c *kernel.Context, _ any) error { return signals.Key.Provide(c, signals.Registry(s.board)) }})} {
		s.beside[name] = s.root.Plugin(p, nil)
	}
	s.expects()
	s.fiber = s.root.Plugin(casefile.Plugin, nil)
	if err := errors.Join(s.fiber.Await(t.Context()), s.root.Settle(t.Context())); err != nil { // the readers below need what is beside it
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(incidents.Key), kernel.Need(events.Key), kernel.Need(driver.DriverKey)}, Apply: func(c *kernel.Context, _ any) error {
		s.inc, s.out, s.db = incidents.Key.Of(c), events.Key.Of(c), driver.DriverKey.Of(c)
		for _, topic := range incidents.Topics() {
			if err := s.out.Subscribe(c, topic, func(ctx context.Context, e events.Event) error {
				h, _ := tenants.FromContext(ctx)
				x := told{tenant: h.Tenant(), topic: topic}
				if err := json.Unmarshal(e.Payload, &x.Event); err != nil {
					return err
				}
				s.mu.Lock()
				defer s.mu.Unlock()
				s.events = append(s.events, x)
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	}}))
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/peek", Inject: []kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(changes.Key), kernel.Need(audit.Key)}, Apply: func(c *kernel.Context, _ any) error {
		s.reg, s.ledgerOf, s.audit = harnesses.Key.Of(c), changes.Key.Of(c), audit.Key.Of(c)
		return nil
	}}))
	s.relay = func() error { _, err := outbox.RunDue(t.Context()); return err }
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

func ref(t testing.TB, s string) entity.Ref {
	t.Helper()
	r, err := entity.Parse(s)
	must(t, err)
	return r
}

// alert is an alert that fires, placed on key at the priority P3, and as with changes it.
func (s *site) alert(key, name string, with ...func(*signals.Stored)) signals.Stored {
	k := ref(s, key)
	a := signals.Stored{Signal: signals.Signal{Kind: signals.Alert, State: signals.Firing, SourceID: name, IdempotencyKey: name, Labels: map[string]string{"alertname": name}, Annotations: map[string]string{"summary": "It is " + name}},
		Row: "sender", Pillar: "incident", Severity: "warning", Canonical: map[string]string{},
		Placement: signals.Placement{Key: k, Fingerprint: name, Rule: correlator.Open, Priority: "P3", Basis: "severity warning of the sender", Policy: correlator.Policy(k)}}
	for _, fn := range with {
		fn(&a)
	}
	a.ID = fmt.Sprintf("%s-%s-%s", a.IdempotencyKey, a.State, a.Kind)
	return a
}

func over(a *signals.Stored) { a.State = signals.Resolved }

func at(priority string) func(*signals.Stored) {
	return func(a *signals.Stored) { a.Placement.Priority, a.Placement.Basis = priority, "a basis for "+priority }
}

func by(rule string) func(*signals.Stored) {
	return func(a *signals.Stored) { a.Placement.Rule = rule }
}

// stores keeps a payload of the tenant, which came a second after the last one, and returns the event.
func (s *site) stores(tenant string, list ...signals.Stored) events.Event {
	s.groups++
	s.clk.Advance(time.Second)
	g := signals.Group{ID: fmt.Sprint("g", s.groups), Row: "sender", Received: s.clk.Now()}
	said := signals.Received{Group: g.ID, Row: "sender"}
	for _, a := range list {
		a.Group, a.Seen = g.ID, g.Received
		g.Signals = append(g.Signals, a)
		if a.Kind == signals.Change {
			said.Changes++
		} else {
			said.Alerts++
		}
	}
	s.board.mu.Lock()
	s.board.groups[tenant+" "+g.ID] = g
	s.board.mu.Unlock()
	payload, err := json.Marshal(said)
	must(s, err)
	return events.Event{Topic: signals.TopicReceived, Payload: payload}
}

// emits writes an event in a transaction of the tenant, and has all that is due delivered.
func (s *site) emits(tenant string, e events.Event) {
	s.Helper()
	must(s, s.db.InTx(s.as(tenant), func(tx sql.Tx) error { return s.out.EmitTx(tx, e) }))
	s.settles()
}

func (s *site) settles() {
	s.Helper()
	for range 3 { // what a subscriber writes is delivered too
		must(s, s.relay())
	}
}

// sends is a payload of the tenant from its sender to the incidents.
func (s *site) sends(tenant string, list ...signals.Stored) {
	s.Helper()
	s.emits(tenant, s.stores(tenant, list...))
}

// works runs the jobs that are due.
func (s *site) works() {
	s.Helper()
	_, err := s.jobs.RunDue(s.Context())
	must(s, err)
	s.settles()
}

// later is works after the time for which a job waits.
func (s *site) later(d time.Duration) { s.Helper(); s.clk.Advance(d); s.works() }

// on is the open incident of acme on key, whole.
func (s *site) on(key string) incidents.Record {
	s.Helper()
	in, err := s.inc.On(s.as("acme"), ref(s, key))
	must(s, err)
	return s.get(in.ID)
}

func (s *site) get(id string) incidents.Record {
	s.Helper()
	r, err := s.inc.Get(s.as("acme"), id)
	must(s, err)
	return r
}

// lines is the timeline of an incident of acme, each line as "<kind> <rule>: <text>".
func (s *site) lines(id string) (out []string) {
	s.Helper()
	list, err := s.inc.Timeline(s.as("acme"), id, 0)
	must(s, err)
	for _, l := range list {
		out = append(out, strings.TrimSpace(l.Kind+" "+l.Rule)+": "+l.Text)
	}
	return out
}

// says reports how many lines of the timeline hold part.
func (s *site) says(id, part string) (n int) {
	s.Helper()
	for _, l := range s.lines(id) {
		if strings.Contains(l, part) {
			n++
		}
	}
	return n
}

// heard is the topics of the events of an incident, in order.
func (s *site) heard(id string) (out []string) {
	for _, e := range s.told(id) {
		out = append(out, e.topic)
	}
	return out
}

func (s *site) told(id string) (out []told) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.events {
		if e.Incident == id {
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, b told) int { return a.Entry - b.Entry }) // each topic has an order of its own
	return out
}

// retells holds each line of a topic to the event that said it, which a reader of the timeline has from it.
func (s *site) retells(id string) {
	s.Helper()
	r := s.get(id)
	lines, err := s.inc.Timeline(s.as("acme"), id, 0)
	must(s, err)
	for _, e := range s.told(id) {
		want := e.Event
		want.State, want.Policy, want.Into = "", "", ""
		if got, ok := r.Tells(lines[e.Entry-1]); !ok || got != want || lines[e.Entry-1].Kind != e.topic {
			s.Errorf("the line %+v tells %+v, want %+v", lines[e.Entry-1], got, want)
		}
	}
}

// takes away or brings back a provider that the row does without.
func (s *site) unloads(name string) {
	s.Helper()
	must(s, s.beside[name].Dispose(s.Context()))
	must(s, s.root.Settle(s.Context()))
}

// answers makes the runs of the default harness.
func (s *site) answers(steps ...*harnesses.Step) { s.runs.Script(steps...) }

func (s *site) request(method, path, body string) (int, string) {
	s.Helper()
	res := s.http.Do(httpdef.Public, httptest.NewRequest(method, path, strings.NewReader(body)))
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	must(s, err)
	return res.StatusCode, string(raw)
}

// dispatched counts the calls that ask for a run.
func (s *site) dispatched() (n int) {
	for _, c := range s.runs.TenantCalls() {
		if c.Method == "Dispatch" {
			n++
		}
	}
	return n
}

// The suite of the definition runs on the row.
func TestConformance(t *testing.T) {
	conformance.Run(t, MountIncidents)
}

// MountIncidents is the mount that step 5 of plugin check looks up by its name.
func MountIncidents(t *testing.T, seeds []conformance.Seed) *conformance.Env {
	s := newSite(t)
	ids := map[string]string{}
	for n, x := range seeds {
		target := ref(t, fmt.Sprintf("workload:prod/shop/Deployment/seed-%d", n))
		var fire, clear []signals.Stored
		for i, fp := range x.Fingerprints {
			told := func(a *signals.Stored) {
				a.Row, a.SourceID, a.Entities = "", "", []entity.Ref{target}
				if i < len(x.Alerts) {
					a.Row, a.SourceID = x.Alerts[i].Row, x.Alerts[i].SourceID
				}
			}
			fire, clear = append(fire, s.alert(x.Key.String(), fp, told)), append(clear, s.alert(x.Key.String(), fp, told, over))
		}
		s.sends(x.Tenant, fire...)
		for _, id := range x.Changes {
			c, err := s.changes().Propose(s.as(x.Tenant), amy, changes.Plan{Executor: "kubernetes", Action: id, Target: target, Tier: 1, Rollback: changes.Noop})
			must(t, err)
			s.tells(approval.TopicRequested, c)
			must(t, s.ledger.Deny(x.Tenant, c.ID))
			s.ends(c, approval.Denied)
			ids[id] = c.ID
		}
		if x.Resolved {
			s.sends(x.Tenant, clear...)
		}
	}
	return &conformance.Env{Root: s.root, Provider: s.fiber, Composition: s.comp, Changes: ids,
		// A run that starts is one that the gate allows, whether it waited for its first turn or is asked
		// for now.
		Investigate: func(ctx context.Context, in incidents.Incident) incidents.Verdict {
			if _, err := s.inc.Investigate(ctx, amy, in.ID); err != nil {
				s.Errorf("a run is asked for: %v", err)
			}
			before := s.dispatched()
			s.later(time.Minute)
			if s.dispatched() > before {
				return incidents.Allow
			}
			return incidents.Deny
		}}
}

// expects commits a generation of these rows, whose listeners the gate then expects.
func (s *site) expects(rows ...composition.Row) {
	s.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: rows})
}

// chainOf is the audit chain of the tenant, each record as "<action> <object> <detail>".
func (s *site) chainOf(tenant string) (out []string, err error) {
	page, err := s.audit.Export(s.as(tenant), 0, audit.MaxPage)
	for _, e := range page.Events {
		out = append(out, fmt.Sprint(e.Action, " ", e.Object, " ", e.Detail))
	}
	return out, err
}

// record is a run as the provider of harnesses keeps it.
func (s *site) record(id string) (*harnesses.Record, error) { return s.reg.Get(s.as("acme"), id) }

// subject is what the run of the id is about.
func (s *site) subject(id string) string {
	r, err := s.record(id)
	if err != nil {
		return err.Error()
	}
	return r.Task.Subject
}

// register has run do the runs of the default harness.
func (s *site) register(run func(context.Context, *harnesses.Request, harnesses.Sink) error) {
	s.Helper()
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/harness", Inject: []kernel.Dep{kernel.Need(harnesses.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return harnesses.Key.Of(c).Register(c, harnessesfake.Default, harness(run))
	}}))
	must(s, s.root.Settle(s.Context()))
}

type harness func(context.Context, *harnesses.Request, harnesses.Sink) error

func (harness) Describe() *harnesses.Descriptor {
	return &harnesses.Descriptor{ID: "test/harness", Version: "0.1.0", Kinds: harnesses.Kinds()}
}

func (h harness) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	return h(ctx, req, out)
}

// held is the one column of query, for acme.
func (s *site) held(query string) (out []string) {
	s.Helper()
	must(s, s.db.InTx(s.as("acme"), func(tx sql.Tx) error {
		rows, err := s.db.Pgx(tx).Query(s.Context(), query)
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

func (s *site) changes() changes.Changes { return s.ledgerOf }

// tells emits the event of the topic on c, as change-hub or approval does.
func (s *site) tells(topic string, c changes.Change) {
	s.Helper()
	var payload []byte
	var err error
	if topic == approval.TopicRequested {
		digest := c.Plan.Digest()
		payload, err = json.Marshal(approval.Event{ApprovalID: "t-" + c.ID, Digest: hex.EncodeToString(digest[:]), State: approval.Open, Tier: c.Tier})
	} else {
		payload, err = json.Marshal(c.Event())
	}
	must(s, err)
	s.emits("acme", events.Event{Topic: topic, Payload: payload})
}

// ends emits the end of the ticket of c.
func (s *site) ends(c changes.Change, state approval.State) {
	s.Helper()
	digest := c.Plan.Digest()
	payload, err := json.Marshal(approval.Event{ApprovalID: "t-" + c.ID, Digest: hex.EncodeToString(digest[:]), State: state, Tier: c.Tier})
	must(s, err)
	s.emits("acme", events.Event{Topic: approval.TopicDecided, Payload: payload})
}

// applies takes an approved change to applied, as the dispatcher of executors does.
func (s *site) applies(id string) {
	s.Helper()
	c, err := s.ledgerOf.Get(s.as("acme"), id)
	must(s, err)
	token, err := s.ledgerOf.Dispatch(s.as("acme"), id, c.Plan)
	must(s, err)
	must(s, s.ledgerOf.Report(s.as("acme"), token, changes.Outcome{Result: changes.ResultApplied, Receipt: &changes.Receipt{Ref: "r"}}))
}

// change is a change that a sender tells of, on the targets.
func (s *site) change(app string, targets ...string) signals.Stored {
	c := signals.Stored{Signal: signals.Signal{Kind: signals.Change, State: signals.Firing, SourceID: app, IdempotencyKey: app, Change: &signals.ChangeDetail{Source: "pipeline", App: app, Revision: "r1", Outcome: signals.Synced}}, ID: "change-" + app, Row: "sender"}
	for _, x := range targets {
		c.Targets = append(c.Targets, ref(s, x))
	}
	return c
}
