// SPDX-License-Identifier: Apache-2.0

package fleetsweeper_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	fleetsweeper "github.com/mutex-solutions/aiops-platform/plugins/fleet-sweeper"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleetfake "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	metricsquery "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	tokensfake "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const acme = "acme"

// site is the row with fakes around it, on one time.
type site struct {
	testing.TB
	root    *kernel.Root
	row     *kernel.Fiber
	clock   *clockfake.Clock
	jobs    *jobsfake.Fake
	fakes   *fleetfake.Fake
	tenants *tenantsfake.Fake
	rows    *compositionfake.Reader // the committed composition, with no row of a store at first
	fleet   fleet.Fleet
	tokens  tokens.Tokens
}

func newSite(t testing.TB) *site {
	t.Helper()
	s := &site{TB: t, root: kerneltest.New(t)}
	var p [8]kernel.Plugin
	s.fakes, p[0] = fleetfake.New()
	s.clock, p[1] = clockfake.NewAt(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) // where that of the fleet stands
	s.jobs, p[2] = jobsfake.NewWith(s.clock.Now)
	s.tenants, p[3] = tenantsfake.New()
	_, p[4] = tokensfake.New()
	p[5] = kernel.Define(kernel.Plugin{ID: "test/platform", Provides: []kernel.AnyKey{sql.PlatformKey}, // whose methods the row never calls
		Apply: func(c *kernel.Context, _ any) error { return sql.PlatformKey.Provide(c, struct{ sql.Platform }{}) }})
	s.rows, p[6] = compositionfake.New()
	s.commits()
	table, launcher := launchfake.New()
	table.Modules = []launch.CatalogEntry{{ID: "test/metrics-store", Provides: []string{"metricsQuery"}}, {ID: "test/other", Provides: []string{"logsQuery"}}}
	p[7] = launcher
	kerneltest.Mount(s.root, append(p[:], kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(fleet.Key), kernel.Need(tokens.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			s.fleet, s.tokens = fleet.Key.Of(c), tokens.Key.Of(c)
			return nil
		}}))...)
	s.row = s.root.Plugin(fleetsweeper.Plugin, nil)
	if err := s.row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

// commits makes rows, and those that run nowhere here, the committed composition.
func (s *site) commits(rows ...composition.Row) {
	g := composition.Generation{Scope: composition.ScopeProcess}
	for _, r := range rows {
		if r.Denied || r.Scoped || r.State == kernel.Disposed {
			g.Unmounted = append(g.Unmounted, r)
		} else {
			g.Rows = append(g.Rows, r)
		}
	}
	s.rows.Commit(g)
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

// pass lets the time go by, minute by minute, with what the row does in each.
func (s *site) pass(d time.Duration) {
	s.Helper()
	for ; d > 0; d -= time.Minute {
		s.fakes.Advance(time.Minute)
		s.clock.Advance(time.Minute)
		if _, err := s.jobs.RunDue(s.Context()); err != nil {
			s.Fatal(err)
		}
	}
}

// jump is pass with nothing done but in the last minute.
func (s *site) jump(d time.Duration) {
	s.Helper()
	s.fakes.Advance(d - time.Minute)
	s.clock.Advance(d - time.Minute)
	s.pass(time.Minute)
}

func (s *site) enrol(tenant string, f fleet.EnrolFacts) string {
	s.Helper()
	got, err := s.fleet.Enrol(s.as(tenant), f)
	if err != nil {
		s.Fatal(err)
	}
	return got.AgentID
}

func (s *site) poll(tenant, id string) {
	s.Helper()
	if _, err := s.fleet.Serve(s.as(tenant), fleet.ServeRequest{AgentID: id, LocalAttributes: map[string]string{"collector.os": "linux"}}); err != nil {
		s.Fatal(err)
	}
}

// host enrols a host that polls once.
func (s *site) host(tenant, name string) string {
	s.Helper()
	id := s.enrol(tenant, fleet.EnrolFacts{Kind: fleet.Host, Hostname: name, MachineID: "m-" + name})
	s.poll(tenant, id)
	return id
}

// client gives the agent a client in auth.
func (s *site) client(tenant, id string, kind tokens.Kind, pods int) {
	s.Helper()
	_, raw, err := s.tokens.CreateBootstrap(s.as(tenant), tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 1})
	if err != nil {
		s.Fatal(err)
	}
	grant, err := s.tokens.CheckBootstrap(s.Context(), raw, netip.MustParseAddr("192.0.2.1"))
	if err == nil {
		_, err = s.tokens.Issue(s.Context(), grant, tokens.Agent{ID: id, Kind: kind, Pods: pods})
	}
	if err != nil {
		s.Fatal(err)
	}
}

// told are the transitions of the agent, in order.
func (s *site) told(tenant, id string) (out []string) {
	for _, e := range s.fakes.Events(tenant) {
		if e.Object == id && slices.Contains([]string{fleet.Lapsed, fleet.Deaf, fleet.Recovered, fleet.Removed}, e.Topic) {
			out = append(out, e.Topic)
		}
	}
	return out
}

func (s *site) wants(what, tenant, id string, topics ...string) {
	s.Helper()
	if got := s.told(tenant, id); !slices.Equal(got, topics) {
		s.Errorf("%s: %s was told %q, want %q", what, id, got, topics)
	}
}

// store is a metrics store of the dialect: the newest sample of each agent and its pods.
type store struct {
	mu     sync.Mutex
	newest map[string]time.Time
	pods   map[string]int
	more   string // beside data in each answer
	down   bool
	asked  []string // the tenant and the query of each call
}

func (m *store) with(fn func()) { m.mu.Lock(); defer m.mu.Unlock(); fn() }

func (m *store) ask(ctx context.Context, c metricsquery.Call) (int, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, _ := tenants.FromContext(ctx)
	q := c.Params.Get("query")
	m.asked = append(m.asked, h.Tenant()+" "+q)
	if m.down {
		return 0, nil, errors.New("the store does not answer")
	}
	var series []any
	add := func(id string, v any) {
		series = append(series, map[string]any{"metric": map[string]string{"fleet_collector_id": id}, "value": []any{0, fmt.Sprint(v)}})
	}
	if strings.Contains(q, "timestamp(") {
		for id, at := range m.newest {
			add(id, fmt.Sprintf("%.3f", float64(at.UnixMilli())/1000))
		}
	} else {
		for id, n := range m.pods {
			add(id, n)
		}
	}
	b, err := json.Marshal(map[string]any{"resultType": "vector", "result": append([]any{}, series...)})
	return 200, []byte(`{"status":"success"` + m.more + `,"data":` + string(b) + `}`), err
}

// mount puts m into the site as the provider of metricsQuery.
func (s *site) mount(m *store) *kernel.Fiber {
	s.Helper()
	f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/metrics-store", Provides: []kernel.AnyKey{metricsquery.Key},
		Apply: func(c *kernel.Context, _ any) error { return metricsquery.Key.Provide(c, metricsquery.Client(m.ask)) }}), nil)
	s.settle()
	return f
}

func (s *site) settle() {
	s.Helper()
	if err := s.root.Settle(s.Context()); err != nil {
		s.Fatal(err)
	}
	if st, err := s.row.State(s.Context()); st != kernel.Active {
		s.Fatalf("the row is %s: %v", st, err)
	}
}

// An agent that falls silent has lapsed once, however many rounds follow, and is told once that it
// is heard again. Each tenant is swept under its own handle, and one that is not active is not.
func TestATransitionIsEmittedOnce(t *testing.T) {
	s := newSite(t)
	s.tenants.Put(tenants.Record{ID: "gone", Status: "suspended"}, tenants.Limits{})
	ours, theirs, gone := s.host(acme, "web-1"), s.host("globex", "web-1"), s.host("gone", "web-1")
	s.pass(3 * time.Minute)
	s.wants("three polls missed", acme, ours)
	s.pass(5 * time.Minute)
	s.wants("silent", acme, ours, fleet.Lapsed)
	s.wants("silent", "globex", theirs, fleet.Lapsed)
	s.wants("suspended", "gone", gone)
	s.poll(acme, ours)
	s.pass(2 * time.Minute)
	s.wants("heard again", acme, ours, fleet.Lapsed, fleet.Recovered)
	s.wants("still silent", "globex", theirs, fleet.Lapsed)
	for _, h := range s.jobs.Held() {
		if h.State != jobsfake.Completed || h.Job.Kind == "round" != (h.Tenant == "") {
			t.Errorf("the job %+v", h)
		}
	}
}

// With no provider of metricsQuery the row is ACTIVE and a silent agent has lapsed. The day one is
// there, an agent that ships on without a poll is deaf, and when it goes they lapse again.
func TestDeafWaitsForMetricsQuery(t *testing.T) {
	s := newSite(t)
	s.settle()
	m := &store{newest: map[string]time.Time{}}
	ships := func(id string) {
		for range 5 {
			m.with(func() { m.newest[id] = s.clock.Now() })
			s.pass(time.Minute)
		}
	}
	first := s.host(acme, "web-1")
	ships(first)
	s.wants("with no store", acme, first, fleet.Lapsed)

	provider := s.mount(m)
	second := s.host(acme, "web-2")
	ships(second)
	s.wants("with a store", acme, second, fleet.Deaf)
	s.wants("told before", acme, first, fleet.Lapsed)
	s.poll(acme, second)
	s.pass(time.Minute)
	s.wants("heard again", acme, second, fleet.Deaf, fleet.Recovered)
	m.with(func() {
		for _, q := range m.asked {
			if tenant, _, _ := strings.Cut(q, " "); tenant != acme && tenant != "globex" && tenant != "default" {
				t.Errorf("the store was asked %q", q)
			}
		}
	})

	if err := errors.Join(provider.Dispose(t.Context()), provider.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	s.settle()
	third := s.host(acme, "web-3")
	ships(third)
	s.wants("the store went", acme, third, fleet.Lapsed)
}

// The row is ACTIVE before the fiber that takes metricsQuery up is. A sweep in between waits for that
// one, since an agent that it calls lapsed is never found to be deaf.
func TestASweepWaitsForTheStoreThatItTakesUp(t *testing.T) {
	s, begun, held := newSite(t), make(chan struct{}), make(chan struct{})
	id := s.host(acme, "web-1")
	m := &store{newest: map[string]time.Time{id: s.clock.Now().Add(3 * time.Minute)}}
	s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/metrics-store", Provides: []kernel.AnyKey{metricsquery.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return metricsquery.Key.ProvideFor(c, func(*kernel.Context) metricsquery.Querier { close(begun); <-held; return metricsquery.Client(m.ask) })
		}}), nil)
	<-begun
	s.fakes.Advance(4 * time.Minute)
	s.clock.Advance(4 * time.Minute)
	brief, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, _ = s.jobs.RunDue(brief)
	s.wants("while the store is taken up", acme, id)
	close(held)
	s.settle()
	s.pass(time.Minute)
	s.wants("in the sweep after", acme, id, fleet.Deaf)
}

// At the start of a process a sweep may come before the store that the composition has is ACTIVE. An
// agent that lapsed then would never be found to be deaf, so the sweep judges nobody.
func TestASweepWaitsForTheStoreOfTheComposition(t *testing.T) {
	row := composition.Row{ID: "metrics", Plugin: "test/metrics-store"}
	for _, state := range []kernel.State{kernel.Pending, kernel.Loading, kernel.Failed, kernel.Unloading} {
		s := newSite(t)
		id := s.host(acme, "web-1")
		row.State = state
		s.commits(row)
		m := &store{newest: map[string]time.Time{id: s.clock.Now().Add(4 * time.Minute)}}
		s.pass(4 * time.Minute)
		s.wants(fmt.Sprint("while the store is ", state), acme, id)
		s.mount(m)
		s.pass(time.Minute)
		s.wants("once the store is there", acme, id, fleet.Deaf)
	}
	row.State, row.Denied = kernel.Pending, true
	s := newSite(t)
	id := s.host(acme, "web-1")
	s.commits(row)
	s.pass(4 * time.Minute)
	s.wants("while admission keeps the store out", acme, id)
	s.rows.Uncommit(composition.ScopeProcess)
	s.pass(time.Minute)
	s.wants("before the first commit, when nobody can tell", acme, id)
	s.commits()
	s.pass(time.Minute)
	s.wants("with no store in the composition", acme, id, fleet.Lapsed)
}

// An installed artifact whose bundle did not compose has its rows in the composition with their ids
// alone. One of them may be the store.
func TestASweepWaitsForARowThatNothingDescribes(t *testing.T) {
	s := newSite(t)
	id := s.host(acme, "web-1")
	s.commits(composition.Row{ID: "metrics", State: kernel.Pending, Denied: true})
	m := &store{newest: map[string]time.Time{id: s.clock.Now().Add(4 * time.Minute)}}
	s.pass(4 * time.Minute)
	s.wants("while the row is lost", acme, id)
	s.mount(m)
	s.pass(time.Minute)
	s.wants("once the store is there", acme, id, fleet.Deaf)
}

// No provider is waited for that this process does not have: one of another role, one that is off, and
// one that is ACTIVE where the row cannot reach it.
func TestAStoreThatIsNotHereHoldsNoSweep(t *testing.T) {
	for name, row := range map[string]composition.Row{
		"another key":             {ID: "logs", Plugin: "test/other"},
		"denied, and another key": {ID: "logs", Plugin: "test/other", Denied: true},
		"not here":                {ID: "metrics", Plugin: "test/metrics-store", State: kernel.Disposed},
		"isolated":                {ID: "metrics", Plugin: "test/metrics-store", State: kernel.Active},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			id := s.host(acme, "web-1")
			s.commits(row)
			s.pass(4 * time.Minute)
			s.wants(name, acme, id, fleet.Lapsed)
		})
	}
}

// Only an agent that ships after its polls ended is deaf: a host that lost its power shipped until
// then, and one whose samples ended long ago does not ship. What the store cannot tell is no
// telemetry, and it is asked once in a sweep.
func TestAHostThatStoppedIsNotDeaf(t *testing.T) {
	for name, c := range map[string]struct {
		store func(polled time.Time, id string) *store
		want  string
	}{
		"the power went": {func(at time.Time, id string) *store {
			return &store{newest: map[string]time.Time{id: at.Add(50 * time.Second)}}
		}, fleet.Lapsed},
		"it ships": {func(at time.Time, id string) *store {
			return &store{newest: map[string]time.Time{id: at.Add(3 * time.Minute)}}
		}, fleet.Deaf},
		"it ships late": {func(at time.Time, id string) *store {
			return &store{newest: map[string]time.Time{id: at.Add(-3 * time.Minute)}}
		}, fleet.Lapsed},
		"another ships": {func(at time.Time, _ string) *store {
			return &store{newest: map[string]time.Time{"acme.other": at.Add(3 * time.Minute)}}
		}, fleet.Lapsed},
		"no number": {func(_ time.Time, id string) *store { return &store{pods: map[string]int{id: 1}} }, fleet.Lapsed},
		"the store is down": {func(at time.Time, id string) *store {
			return &store{down: true, newest: map[string]time.Time{id: at.Add(3 * time.Minute)}}
		}, fleet.Lapsed},
		"a part is missing": {func(time.Time, string) *store { return &store{more: `,"warnings":["a shard did not answer"]`} }, fleet.Lapsed},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			id, other := s.host(acme, "web-1"), s.host(acme, "web-2")
			m := c.store(s.clock.Now(), id)
			s.mount(m)
			s.pass(4 * time.Minute)
			s.wants(name, acme, id, c.want)
			s.wants(name, acme, other, fleet.Lapsed)
			asked := 0
			m.with(func() {
				for _, q := range m.asked {
					if strings.HasPrefix(q, acme+" ") && strings.Contains(q, "timestamp(") {
						asked++
					}
				}
			})
			if asked != 1 {
				t.Errorf("the store was asked %d times for the newest samples of two agents, want once", asked)
			}
		})
	}
}

// A host whose clock is ahead looks deaf when its power goes: its last sample seems to be from after its
// last poll. Its telemetry has ended, so within minutes it has lapsed after all, and stays so.
func TestADeafHostLapsesWithItsTelemetry(t *testing.T) {
	s := newSite(t)
	id := s.host(acme, "web-1")
	s.mount(&store{newest: map[string]time.Time{id: s.clock.Now().Add(150 * time.Second)}})
	s.pass(4 * time.Minute)
	s.wants("just gone", acme, id, fleet.Deaf)
	s.pass(5 * time.Minute)
	s.wants("minutes later", acme, id, fleet.Deaf, fleet.Lapsed)
	s.pass(5 * time.Minute)
	s.wants("for good", acme, id, fleet.Deaf, fleet.Lapsed)
}

// An enrolment that was cut off before auth wrote its client is removed after a day, and one that
// has a client is not, though it was never heard: a cluster never polls.
func TestAnAgentWithNoClientIsRemovedAfterADay(t *testing.T) {
	s := newSite(t)
	cut := s.enrol(acme, fleet.EnrolFacts{Kind: fleet.Host, Hostname: "web-1", MachineID: "m-1"})
	cluster := s.enrol(acme, fleet.EnrolFacts{Kind: fleet.Cluster, ClusterName: "prod", PodCount: 3})
	s.client(acme, cluster, tokens.Cluster, 3)
	s.jump(23 * time.Hour)
	s.wants("a young one", acme, cut)
	s.jump(2 * time.Hour)
	s.wants("cut off", acme, cut, fleet.Removed)
	s.wants("a cluster", acme, cluster)
}

// The budget of a cluster follows the pods whose series arrive. A label is what a writer of the
// tenant says, so it reaches no agent of another tenant and makes no cluster of a host.
func TestThePodsOfAClusterFollowTheSeries(t *testing.T) {
	s := newSite(t)
	cluster := s.enrol(acme, fleet.EnrolFacts{Kind: fleet.Cluster, ClusterName: "prod", PodCount: 3})
	s.client(acme, cluster, tokens.Cluster, 3)
	theirs := s.enrol("globex", fleet.EnrolFacts{Kind: fleet.Cluster, ClusterName: "prod", PodCount: 3})
	s.client("globex", theirs, tokens.Cluster, 5)
	host := s.host(acme, "web-1")
	s.client(acme, host, tokens.Host, 0)
	pods := func(tenant, id string) int {
		t.Helper()
		c, err := s.tokens.Client(s.as(tenant), id)
		if err != nil {
			t.Fatal(err)
		}
		return c.Pods
	}
	m := &store{pods: map[string]int{cluster: 12, host: 4, "acme.nobody": 7}}
	s.mount(m)
	s.pass(time.Minute)
	if got := pods(acme, cluster); got != 12 {
		t.Errorf("%d pods, want 12", got)
	}
	if got := pods(acme, host); got != 0 {
		t.Errorf("a host has %d pods", got)
	}
	m.with(func() { m.pods = map[string]int{theirs: 1} })
	s.pass(time.Minute)
	if ours, others := pods(acme, cluster), pods("globex", theirs); ours != 12 || others != 1 {
		t.Errorf("%d and %d pods, want 12 for the one with no series and 1", ours, others)
	}
	m.with(func() { m.pods, m.more = map[string]int{cluster: 2}, `,"warnings":["a shard did not answer"]` })
	s.pass(time.Minute)
	if got := pods(acme, cluster); got != 12 {
		t.Errorf("%d pods after an answer with a part missing, want 12", got)
	}
}
