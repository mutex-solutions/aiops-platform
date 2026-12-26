// SPDX-License-Identifier: Apache-2.0

package chat_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/chat"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/conformance"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	harnessesfake "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidentsfake "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	routingfake "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// site is one process with the row over the fakes of what it needs. Its clock stands still but where the
// test moves it.
type site struct {
	*testing.T
	root    *kernel.Root
	clk     *clockfake.Clock
	jobs    *jobsfake.Fake
	tenants *tenantsfake.Fake
	pii     *piifake.Fake
	meters  *metricsfake.Fake
	runs    *harnessesfake.Fake
	agents  *agents
	fiber   *kernel.Fiber
	harness *kernel.Fiber // of the provider of harnesses
	routes  *kernel.Fiber // of the provider of routing
	cases   *incidentsfake.Fake
	reg     chatsurfaces.Registry
	cmds    chatsurfaces.Commands
}

// agents is the fake of harnesses with the tasks that reached it. Dispatch goes to do where a test sets it.
type agents struct {
	harnesses.Registry
	mu    sync.Mutex
	tasks []string // of whom and what, once for each run
	asked []conformance.Question
	do    func(context.Context, *harnesses.Task) (*harnesses.Result, error)
}

func (a *agents) set(do func(context.Context, *harnesses.Task) (*harnesses.Result, error)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.do = do
}

func (a *agents) questions() []conformance.Question {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]conformance.Question(nil), a.asked...)
}

func (a *agents) Dispatch(ctx context.Context, t *harnesses.Task) (*harnesses.Result, error) {
	h, _ := tenants.FromContext(ctx)
	a.mu.Lock()
	do := a.do
	a.mu.Unlock()
	if do != nil {
		if res, err := do(ctx, t); res != nil || err != nil {
			return res, err
		}
	}
	res, err := a.Registry.Dispatch(ctx, t)
	if err == nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.tasks = append(a.tasks, fmt.Sprintf("%s %+v", h.Tenant(), *t))
		a.asked = append(a.asked, conformance.Question{Tenant: h.Tenant(), Pillar: t.Agent, Subject: t.Subject, Actor: t.Actor, Text: t.Question})
	}
	return res, err
}

// pillars is a generation with the groups of three pillars.
func pillars() (g composition.Generation) {
	g.Scope = composition.ScopeProcess
	for _, id := range []string{"incident", "change", "compliance"} {
		g.Rows = append(g.Rows, composition.Row{ID: harnesses.PillarRow(id), State: kernel.Active, Config: map[string]any{"persona": "You help.", "kinds": map[string]any{"ask": map[string]any{}}}})
	}
	return g
}

func newSite(t *testing.T, cfg map[string]any) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t), agents: &agents{}}
	var clk, queue, dir, scrub, rows, meters, runs kernel.Plugin
	s.clk, clk = clockfake.New()
	s.jobs, queue = jobsfake.NewWith(s.clk.Now)
	s.tenants, dir = tenantsfake.New()
	s.pii, scrub = piifake.New()
	s.meters, meters = metricsfake.New()
	comp, rows := compositionfake.New()
	comp.Commit(pillars())
	_, ids := identitiesfake.New()
	_, store := kvfake.NewWith(s.clk.Now)
	s.runs, runs = harnessesfake.New()
	var cases kernel.Plugin
	s.cases, cases = incidentsfake.New()
	kerneltest.Mount(s.root, clk, queue, dir, scrub, meters, rows, ids, store, cases)
	router, routes := routingfake.New()
	router.Compose(map[string]string{"incident": "", "change": "", "compliance": ""})
	s.routes = s.root.Plugin(routes, nil)
	inner := s.root.Context().Isolate(harnesses.Key)
	for _, p := range []kernel.Plugin{runs, kernel.Define(kernel.Plugin{ID: "test/inner", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.agents.Registry = harnesses.Key.Of(c); return nil }})} {
		if err := inner.Plugin(p, nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	s.harnesses()
	s.fiber = s.root.Plugin(chat.Plugin, cfg)
	if err := errors.Join(s.fiber.Await(t.Context()), s.root.Settle(t.Context())); err != nil { // the child that binds its metrics too, or a count of a busy moment is lost
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key), kernel.Need(chatsurfaces.CommandsKey)},
		Apply: func(c *kernel.Context, _ any) error {
			s.reg, s.cmds = chatsurfaces.Key.Of(c), chatsurfaces.CommandsKey.Of(c)
			return nil
		}}))
	return s
}

// harnesses mounts the provider of harnesses.
func (s *site) harnesses() {
	s.Helper()
	s.harness = s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/agents", Provides: []kernel.AnyKey{harnesses.Key},
		Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Provide(c, harnesses.Registry(s.agents)) }}), nil)
	if err := s.harness.Await(s.Context()); err != nil {
		s.Fatal(err)
	}
}

// settles moves the clock by d and runs each job that is due, and what that leaves.
func (s *site) settles(d time.Duration) {
	s.Helper()
	s.clk.Advance(d)
	if err := s.root.Settle(s.Context()); err != nil {
		s.Fatal(err)
	}
	for range 10 {
		if n, err := s.jobs.RunDue(s.Context()); err != nil {
			s.Fatal(err)
		} else if n == 0 {
			return
		}
	}
}

func (s *site) waiting() (n int) {
	for _, j := range s.jobs.Held() {
		if j.State == jobsfake.Waiting {
			n++
		}
	}
	return n
}

func (s *site) answers(text string) {
	s.runs.Script(&harnesses.Step{Answer: &harnesses.Answer{Text: text, StoppedBy: harnesses.Done}})
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

// The guard half of the suite runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountChatsurfaces) }

// MountChatsurfaces is the mount that step 5 of plugin check looks up by its name.
func MountChatsurfaces(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newSite(t, map[string]any{"guard": map[string]any{"deadline": "5s", "rest": "50ms"}})
	ctx, done := t.Context(), make(chan struct{})
	go func() { // the clock runs with the real one, for the breaker
		defer close(done)
		for last := time.Now(); ctx.Err() == nil; time.Sleep(time.Millisecond) {
			now := time.Now()
			s.clk.Advance(now.Sub(last))
			last = now
		}
	}()
	t.Cleanup(func() { <-done })
	return conformance.Dispatcher(s.fiber, conformance.Site{Tenants: s.tenants, Settle: func(*testing.T) { s.settles(3 * time.Second) }, Waiting: s.waiting,
		Questions: s.agents.questions, Answer: s.answers}), s.root
}

// Of the tests below: a chat service of two installations in memory, whose people have an account under
// their own name. bob's is not verified.
type service struct {
	*site
	fiber *kernel.Fiber

	mu     sync.Mutex
	out    chatsurfaces.EnvelopeSink
	fail   error // of each Post
	posts  []*chatsurfaces.OutboundMessage
	thread chatsurfaces.Session
	states []chatsurfaces.State
	lines  map[string]chatsurfaces.Interaction
	logs   int
	unlog  error // of each Record
}

func (v *service) lock() func() { v.mu.Lock(); return v.mu.Unlock }

func (v *service) Serve(ctx context.Context, out chatsurfaces.EnvelopeSink) error {
	unlock := v.lock()
	v.out = out
	unlock()
	<-ctx.Done()
	return ctx.Err()
}

func (v *service) ResolveTenant(_ context.Context, in *chatsurfaces.InboundEnvelope, _ chatsurfaces.As) (string, error) {
	return strings.TrimPrefix(in.At.Installation, "of-"), nil
}

func (v *service) Post(_ context.Context, m *chatsurfaces.OutboundMessage) (*chatsurfaces.MessageRef, error) {
	defer v.lock()()
	if v.fail != nil {
		return nil, v.fail
	}
	v.posts = append(v.posts, m)
	return &chatsurfaces.MessageRef{At: m.At, ID: fmt.Sprint(len(v.posts))}, nil
}

func (v *service) UpdateMessage(context.Context, *chatsurfaces.MessageRef, *chatsurfaces.OutboundMessage) error {
	return nil
}

func (v *service) Session(context.Context, chatsurfaces.Place, string) (*chatsurfaces.Session, error) {
	defer v.lock()()
	s := v.thread
	return &s, nil
}

func (v *service) SetSession(_ context.Context, _ chatsurfaces.Place, _ string, t chatsurfaces.Thread) error {
	defer v.lock()()
	v.states = append(v.states, t.State)
	if t.Pillar != "" {
		v.thread.Pillar = t.Pillar
	}
	if t.Run != "" {
		v.thread.Run = t.Run
	}
	if t.Title != "" {
		v.thread.Title = t.Title
	}
	return nil
}

func (v *service) Record(_ context.Context, i *chatsurfaces.Interaction) error {
	defer v.lock()()
	if v.logs++; v.unlog != nil {
		return v.unlog
	}
	v.lines[i.Key] = *i
	return nil
}

// Mine and Verify are those of the people.
func (v *service) Mine(ctx context.Context, _ *httpRequest) bool {
	_, ok := v.reg.Sender(ctx)
	return ok
}

func (v *service) Verify(ctx context.Context, _ *httpRequest) (identities.Claim, error) {
	s, _ := v.reg.Sender(ctx)
	h, _ := tenants.FromContext(ctx)
	return identities.Claim{Tenant: h.Tenant(), Issuer: identitiesfake.Issuer, Subject: s.Person.ID, Verified: s.Person.ID != "bob"}, nil
}

func newService(t *testing.T, s *site) *service {
	t.Helper()
	v := &service{site: s, lines: map[string]chatsurfaces.Interaction{}}
	v.fiber = s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/service", Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key), kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			if err := identities.Key.Of(c).Register(c, "people", v); err != nil {
				return err
			}
			return chatsurfaces.Key.Of(c).Register(c, "service", chatsurfaces.Options{}, v)
		}}), nil)
	if err := v.fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	for v.sink() == nil {
		time.Sleep(time.Millisecond)
	}
	for _, p := range []string{"alice", "bob"} {
		s.tenants.Bind("acme", identitiesfake.Issuer+"#"+p, tenants.Operator)
	}
	return v
}

func (v *service) sink() chatsurfaces.EnvelopeSink { defer v.lock()(); return v.out }

func (v *service) set(do func()) { defer v.lock()(); do() }

// texts returns what was posted, one line for each message: its look, whom it is for, and the text.
func (v *service) texts() (out []string) {
	defer v.lock()()
	for _, m := range v.posts {
		out = append(out, fmt.Sprint(m.Look, " ", m.Only, " ", m.Text))
	}
	return out
}

func (v *service) line(key string) chatsurfaces.Interaction { defer v.lock()(); return v.lines[key] }

func (v *service) sends(in chatsurfaces.InboundEnvelope) {
	v.Helper()
	if err := v.sink().Send(v.Context(), &in); err != nil {
		v.Fatal(err)
	}
}

func question(person, key, text string) chatsurfaces.InboundEnvelope {
	return chatsurfaces.InboundEnvelope{Key: key, Kind: chatsurfaces.Question, At: chatsurfaces.Place{Installation: "of-acme", Channel: "c", Thread: "t"}, Person: chatsurfaces.Person{ID: person}, Text: text}
}

func does(in chatsurfaces.InboundEnvelope, k chatsurfaces.Kind, verb string) chatsurfaces.InboundEnvelope {
	in.Kind, in.Verb, in.Text = k, verb, ""
	return in
}

// command registers x and returns how often it ran.
func (v *service) command(x chatsurfaces.Command) func() int {
	v.Helper()
	var mu sync.Mutex
	n, run := 0, x.Run
	x.Summary = "of a test"
	x.Run = func(ctx context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
		mu.Lock()
		n++
		mu.Unlock()
		return run(ctx, inv)
	}
	if err := v.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/" + x.Verb, Inject: []kernel.Dep{kernel.Need(chatsurfaces.CommandsKey)},
		Apply: func(c *kernel.Context, _ any) error { return chatsurfaces.CommandsKey.Of(c).Register(c, x) }}), nil).Await(v.Context()); err != nil {
		v.Fatal(err)
	}
	return func() int { mu.Lock(); defer mu.Unlock(); return n }
}

// count is the sum of a metric over the series whose values hold all of want.
func (s *site) count(name string, want ...string) (n int) {
	for _, x := range s.meters.Series() {
		has := x.Name == name
		for _, w := range want {
			has = has && strings.Contains(fmt.Sprint(x), w)
		}
		if has {
			n += int(x.Value)
		}
	}
	return n
}
