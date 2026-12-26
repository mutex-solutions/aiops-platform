// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agentruns "github.com/mutex-solutions/aiops-platform/plugins/agent-runs"
	askapi "github.com/mutex-solutions/aiops-platform/plugins/ask-api"
	auditchain "github.com/mutex-solutions/aiops-platform/plugins/audit-chain"
	"github.com/mutex-solutions/aiops-platform/plugins/chat"
	"github.com/mutex-solutions/aiops-platform/plugins/clock"
	eventsoutbox "github.com/mutex-solutions/aiops-platform/plugins/events-outbox"
	jobsqueue "github.com/mutex-solutions/aiops-platform/plugins/jobs-queue"
	kvpostgres "github.com/mutex-solutions/aiops-platform/plugins/kv-postgres"
	"github.com/mutex-solutions/aiops-platform/plugins/limiter"
	"github.com/mutex-solutions/aiops-platform/plugins/router"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	harnessesfake "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// runStateful are the rows that keep something on the way of a run and of a question from a chat service,
// beside secrets.
var runStateful = []kernel.Plugin{kvpostgres.Plugin, jobsqueue.Plugin, eventsoutbox.Plugin, auditchain.Plugin, limiter.Plugin, agentruns.Plugin, chat.Plugin, router.Plugin}

// runProcess is one process with the dispatcher of the harnesses over the real rows of sql, limiter and
// jobs. The tenants, the composition, the models and the tools are fakes.
type runProcess struct {
	*secretsSite
	world  *conformance.World
	fiber  *kernel.Fiber
	meters *metricsfake.Fake
	paused atomic.Bool
	reg    harnesses.Registry
}

func newRunProcess(t *testing.T, s *secretsSite, role string) *runProcess {
	t.Helper()
	p := &runProcess{secretsSite: s}
	s.launcher.Flags = map[string]string{"role": role}
	s.launcher.ModulesFn = func() (linked []launch.ModuleInfo) { // whose kinds jobs-queue works
		for _, p := range runStateful {
			linked = append(linked, moduleOf(t, p))
		}
		return linked
	}
	var meters kernel.Plugin
	p.meters, meters = metricsfake.New()
	kerneltest.Mount(s.root, clock.Plugin, meters)
	composed := s.rows.Mounted(composition.ScopeProcess)
	p.world = conformance.Over(t, s.root, s.directory, s.rows)
	// The generation of the world leaves these rows out, and durable takes the roles of a row that is nowhere.
	s.rows.Mount(composition.ScopeProcess, composed)
	if err := errors.Join(s.chain.Dispose(t.Context()), s.chain.Await(t.Context())); err != nil { // the row of secrets waits for the real chain
		t.Fatal(err)
	}
	for _, row := range []struct {
		plugin kernel.Plugin
		cfg    map[string]any
	}{{kvpostgres.Plugin, nil}, {jobsqueue.Plugin, nil}, {eventsoutbox.Plugin, nil}, {auditchain.Plugin, map[string]any{"sealEvery": never}}, {limiter.Plugin, nil}} {
		s.mount(row.plugin, row.cfg, moduleOf(t, row.plugin))
	}
	p.start(t)
	return p
}

// start mounts the row, as the loader does.
func (p *runProcess) start(t *testing.T) {
	t.Helper()
	p.mu.Lock()
	p.mounting = moduleOf(t, agentruns.Plugin)
	p.mu.Unlock()
	p.fiber = p.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "agent-runs"}).Plugin(agentruns.Plugin,
		map[string]any{"cold": "200ms", "guard": map[string]any{"rest": "50ms"}, "tenantSelectable": []any{"of-tenant"}, "defaultHarness": harnessesfake.Default})
	p.waitActive(p.fiber, agentruns.ID)
	kerneltest.Mount(p.root, kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
		Apply: func(c *kernel.Context, _ any) error { p.reg = harnesses.Key.Of(c); return nil }}))
}

// harness registers h as the default harness of the process.
func (p *runProcess) harness(t *testing.T, h harnesses.Harness) {
	t.Helper()
	if err := p.root.Context().Intercept(composition.Key, composition.RowInfo{ID: harnessesfake.Default}).Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/harness", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
		Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Of(c).Register(c, harnessesfake.Default, h) }}), nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// peerOf is another process of the site of p.
func peerOf(t *testing.T, p *runProcess, role string) *runProcess {
	t.Helper()
	s := p.peer(t, kekKey('k'))
	comp, rows := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	kerneltest.Mount(s.root, rows)
	s.rows = comp
	return newRunProcess(t, s, role)
}

func runAs(t *testing.T) context.Context { return tenantsfake.As(t.Context(), "acme") }

func question(run string) *harnesses.Task {
	return &harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Question: "why?", Actor: conformance.Alice, Run: run}
}

// TestAgentRunsSuiteOnDSN is the guard half of the suite of harnesses on the row, over the real rows of
// sql, limiter and jobs.
func TestAgentRunsSuiteOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		p := newRunProcess(t, newSecretsSite(t, runStateful...), "all")
		p.launcher.Switches = map[string]bool{}
		return conformance.Dispatcher(p.fiber, conformance.Site{World: p.world, Default: harnessesfake.Default, Slots: 2,
			Pause: func(on bool) { p.launcher.Switches[launch.AgentsPaused] = on },
			Choose: func(tenant, agent, name string) {
				p.directory.Config("agent-runs", tenant, `{"harnessFor": {"`+agent+`": "`+name+`"}}`)
			},
			Dropped: func() (n int) {
				for _, x := range p.meters.Series() {
					if x.Name == "aiops_agent_run_step_dropped_total" {
						n += int(x.Value)
					}
				}
				return n
			}}), p.root
	})
}

// held is a harness that waits at each run until its test lets it answer.
type heldHarness struct{ entered, release chan struct{} }

func (heldHarness) Describe() *harnesses.Descriptor {
	return &harnesses.Descriptor{ID: "test/held", Version: "1", Kinds: harnesses.Kinds()}
}

func (h heldHarness) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	if err := out.Send(&harnesses.Step{Run: req.Run.ID, Message: &harnesses.Message{Text: "so far"}}); err != nil {
		return err
	}
	h.entered <- struct{}{}
	select {
	case <-h.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: "because", StoppedBy: harnesses.Done}})
}

// TestARunOfTheAPIRoleIsHandedToItsJobOnDSN: a process of the api role records a run with its job in one
// transaction and runs nothing. A worker takes the job. Its row leaves in the middle, and another worker
// does the run again from the start, under the same id, while the first process follows it.
func TestARunOfTheAPIRoleIsHandedToItsJobOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	api := newRunProcess(t, newSecretsSite(t, runStateful...), "api")
	api.harness(t, heldHarness{}) // which would hang for good
	task := question("run-of-the-api")
	for range 2 {
		if r, err := api.reg.Dispatch(runAs(t), task); err != nil || r.StoppedBy != "" || r.Run != task.Run {
			t.Fatalf("Dispatch on the api role = %+v, %v; want the id of the run alone", r, err)
		}
	}
	count := func(query string) (n int) {
		t.Helper()
		if err := api.admin.QueryRow(t.Context(), query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if runs, works := count(`SELECT count(*) FROM agent_runs.run WHERE state = 'queued' AND handed`), count(`SELECT count(*) FROM jobs_queue.river_job WHERE kind LIKE '%agent%run%'`); runs != 1 || works != 1 {
		t.Fatalf("the site has %d queued runs and %d jobs, want one of each", runs, works)
	}
	// A run that nobody could record leaves no job.
	bad := question("run-of-nobody")
	bad.Agent = "nothing"
	if _, err := api.reg.Dispatch(runAs(t), bad); !errors.Is(err, harnesses.ErrTask) || count(`SELECT count(*) FROM jobs_queue.river_job WHERE kind LIKE '%agent%run%'`) != 1 {
		t.Errorf("a refused task = %v, want ErrTask and no job", err)
	}

	type end struct {
		rec   *harnesses.Record
		steps []string
		err   error
	}
	followed := make(chan end, 1)
	go func() {
		within, cancel := context.WithTimeout(runAs(t), 90*time.Second)
		defer cancel()
		var e end
		e.rec, e.err = api.reg.Follow(within, task.Run, 0, func(w *harnesses.Written) error {
			e.steps = append(e.steps, fmt.Sprintf("%d of %d", w.Seq, w.Attempt))
			return nil
		})
		followed <- e
	}()
	reached := func(h heldHarness, what string) {
		t.Helper()
		select {
		case <-h.entered:
		case <-time.After(time.Minute):
			t.Fatalf("%s did not get the run", what)
		}
	}
	one := peerOf(t, api, "worker")
	first := heldHarness{make(chan struct{}), make(chan struct{})}
	one.harness(t, first)
	reached(first, "the first worker")
	one.unload(one.fiber) // in the middle of the run
	if n := count(`SELECT count(*) FROM agent_runs.run WHERE state = 'ended'`); n != 0 {
		t.Fatal("a run whose process left has ended")
	}
	two := peerOf(t, api, "worker")
	second := heldHarness{make(chan struct{}), make(chan struct{})}
	two.harness(t, second)
	reached(second, "the second worker")
	close(second.release)
	got := <-followed
	if got.err != nil || got.rec.Result.Answer == nil || got.rec.Result.Answer.Text != "because" || got.rec.Attempt != 2 || got.rec.Task != *task {
		t.Fatalf("the api role follows the run to %+v, %v; want the answer of the second attempt", got.rec, got.err)
	}
	if want := "1 of 1, 2 of 2, 3 of 2"; strings.Join(got.steps, ", ") != want {
		t.Errorf("the steps are %q, want %q", strings.Join(got.steps, ", "), want)
	}
	if r, err := api.reg.Dispatch(runAs(t), task); err != nil || r.StoppedBy != harnesses.Done || r.Answer.Text != "because" {
		t.Errorf("a Dispatch of the run that has ended = %+v, %v; want its result", r, err)
	}
	api.until("no lease of a run is held", func() bool {
		return count(`SELECT coalesce(sum(held), 0) FROM limiter.tenant_lease WHERE name LIKE 'agent-runs/%'`) == 0
	})
}

// InOwnProcess is inOwnProcess for the tests outside the package.
func InOwnProcess(t *testing.T) bool { return inOwnProcess(t) }

// AskSite is a process with the route of ask-api over agent-runs and the smallest harness, at an address
// of this host. A bearer token is the name of its caller, of the tenant acme. The model answers with the
// answers in turn, and asked returns the messages that it got last.
func AskSite(t *testing.T, answers ...string) (url string, asked func() []llmproviders.Message) {
	t.Helper()
	p := newRunProcess(t, newSecretsSite(t, runStateful...), "all")
	p.harness(t, harnessesfake.NewLoop())
	var turn atomic.Int64
	p.world.Models.Answer(func(_ context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		return out.Send(&llmproviders.Chunk{Model: r.Model, Text: answers[int(turn.Add(1)-1)%len(answers)], Finish: llmproviders.FinishStop})
	})
	routes, httpRow := httpfake.New()
	routes.Identify(func(r *http.Request) (context.Context, bool) {
		subject, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		return identities.With(tenantsfake.As(r.Context(), "acme"), identitiesfake.Caller("acme", subject, true)), ok
	})
	routes.Permit(func(_ context.Context, perm tenants.Permission) bool { return perm == tenants.ChatAsk })
	kerneltest.Mount(p.root, httpRow, askapi.Plugin)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := routes.Do(httpdef.Public, r)
		defer func() { _ = got.Body.Close() }()
		for k, v := range got.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(got.StatusCode)
		_, _ = io.Copy(w, got.Body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []llmproviders.Message {
		all := p.world.Models.Requests()
		return all[len(all)-1].Messages
	}
}
