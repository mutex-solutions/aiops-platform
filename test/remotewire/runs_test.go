// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteharnesses "github.com/mutex-solutions/aiops-platform/sdk/remote/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/def/harnesses/v0/runs"
	remotellm "github.com/mutex-solutions/aiops-platform/sdk/remote/def/llm/v0"
	remotetools "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
)

const id = "acme/loop"

var manifest = []byte("manifestVersion: \"1.0\"\nid: " + id + "\nversion: 1.2.3\nconfigSchema: {}\n")

// loop is a harness of a plugin process, which a case writes.
type loop func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error

func (loop) Describe() *harnesses.Descriptor {
	return &harnesses.Descriptor{ID: id, Version: "1.2.3", Upstream: "none 0", Kinds: harnesses.Kinds()}
}

func (l loop) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	return l(ctx, req, out)
}

// spy is the adapter of llm with the session that it was given, by which code of the plugin that goes past
// the SDK speaks the protocol itself.
type spy struct {
	remote.Adapter
	s *atomic.Pointer[remote.Session]
}

func (a spy) Provide(c *kernel.Context, s remote.Session) error {
	a.s.Store(&s)
	return a.Adapter.Provide(c, s)
}

// runner is a process of a plugin with a harness, as the kernel side has it.
type runner struct {
	t       testing.TB
	harness harnesses.Harness // its kernel half
	session remote.Session    // the plugin's end
	table   *runs.Table
	site    *site
}

// site is the kernel process: the runs that go on in it, as the dispatcher of harnesses knows them.
type site struct {
	mu   sync.Mutex
	live []*harnesses.Live
}

func (s *site) views(_ context.Context, secret []byte) (*harnesses.Views, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.live {
		if l.Handle.Opens(secret) {
			return l.Views(), nil
		}
	}
	return nil, harnesses.ErrEnded
}

// harnessProcess starts a process that serves h, on a socket, and activates it: the two ends of the protocol, whose
// callbacks the table of the instance answers.
func harnessProcess(t testing.TB, s *site, h harnesses.Harness) *runner {
	t.Helper()
	dir, err := os.MkdirTemp("", "runs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "plugin.sock")
	t.Setenv("AIOPS_REMOTE_LISTEN", sock)
	t.Setenv("AIOPS_REMOTE_CREDENTIALS", "")
	in := &runner{t: t, table: new(runs.Table), site: s}
	var got atomic.Pointer[remote.Session]
	p := kernel.Define(kernel.Plugin{ID: id, Inject: []kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(llm.Key), kernel.Need(tools.Key)},
		Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Of(c).Register(c, "loop", h) }})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- remotehost.Serve(ctx, p, "1.2.3", manifest, remoteharnesses.Adapter, spy{remotellm.Adapter, &got}, remotetools.Adapter)
	}()
	t.Cleanup(func() { cancel(); <-done })
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if c, err := net.Dial("unix", sock); err == nil {
			c.Close()
			break
		}
		if time.Now().After(end) {
			t.Fatal("the plugin process does not listen")
		}
	}
	cc, err := grpc.NewClient("unix://"+sock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	conn := kernelside.Over(cc, kernelside.Timings{})
	t.Cleanup(func() { conn.Close() })
	servers := map[string]remote.CallbackServer{remotellm.Definition: in.table.Models(), remotetools.Definition: in.table.Tools()}
	within, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	registered := make(chan error, 1)
	if err := conn.Handshake(within, kernelside.Peer{Activation: remote.ID{Epoch: 1}, Plugin: id, Version: "1.2.3", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		ValidID: func(string) error { return nil }, Verdict: func(context.Context, kernelside.Identity) error { return nil },
		Register: func(_ context.Context, r *remotev0.Register) (err error) {
			in.harness, err = remoteharnesses.NewHarness(conn, r.EffectId, r.GetContribution().GetSpec(), in.table, s.views)
			registered <- err
			return err
		},
		Callback: func(ctx context.Context, cb *remotev0.Callback) ([]byte, error) { // for the tenant of the connection, as the proxy has it
			return servers[cb.Definition].ServeCallback(tenantsfake.As(ctx, "default"), cb.Method, cb.Payload, cb.Handle)
		}}); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(conn.Activate(within, "g", []byte("{}")), <-registered); err != nil {
		t.Fatal(err)
	}
	in.session = *got.Load()
	return in
}

// models is the view of the models of a run, which a case writes.
type models func(ctx context.Context, t llm.Tier, r *llm.Request, out llmproviders.ChunkSink) error

func (m models) Stream(ctx context.Context, t llm.Tier, r *llm.Request, out llmproviders.ChunkSink) error {
	return m(ctx, t, r, out)
}
func (models) Limits(t llm.Tier) (llm.Limits, error) {
	if t != llm.Fast {
		return llm.Limits{}, llm.ErrTier
	}
	return llm.Limits{Alias: "small", ContextTokens: 1000, OutputTokens: 100}, nil
}
func (models) Report(context.Context, int, llmproviders.Usage) error { return nil }
func (models) Close(context.Context) (llm.Totals, error)             { return llm.Totals{}, nil }

// registry is the registry of the tools, whose one tool answers with the tenant that it is asked for.
type registry struct {
	tools.Registry
	made atomic.Int64
	fail atomic.Pointer[error]
}

func (r *registry) Invoke(ctx context.Context, run tools.Run, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	r.made.Add(1)
	if err := r.fail.Load(); err != nil {
		return nil, *err
	}
	h, _ := tenants.FromContext(ctx)
	return &tools.InvokeResult{Status: tools.OK, Body: "of " + h.Tenant() + ": " + string(req.Args), Whole: "SECRET-WHOLE", Reference: &tools.Reference{Tool: req.Name, From: time.Unix(60, 0).UTC()}}, nil
}

var spec = tools.ToolSpec{Name: "look", Description: "Looks.", Effects: tools.Read, Permission: tenants.IncidentsView, Params: json.RawMessage(`{"type":"object"}`),
	Operations: []tools.Operation{{Name: "a", Needs: []string{"b"}}}}

// run is one run of a dispatcher: Live with what the case gives it.
type run struct {
	*harnesses.Live
	tools   *registry
	kept    []*harnesses.Step
	dropped atomic.Int64
}

func (s *site) begin(ctx context.Context, tenant string, m models) *run {
	h, _ := tenants.FromContext(tenantsfake.As(ctx, tenant))
	r := &run{tools: &registry{}}
	b := harnesses.BudgetOf(tenants.Limits{}, "incident", harnesses.Ask)
	b.Deadline = 20 * time.Second
	r.Live = harnesses.Start(ctx, harnesses.LiveRun{Leaves: context.Background(), Handle: harnesses.NewRunHandle(harnesses.NewRunID()), Tenant: h, Budget: b,
		Model: m, Tools: r.tools, As: tools.Run{ID: "r", Pillar: "incident", Kind: "ask", Actor: "someone"}, Offered: []tools.ToolSpec{spec},
		Keep: func(_ context.Context, st *harnesses.Step, _ string) error {
			r.kept = append(r.kept, st.Clone())
			return nil
		},
		Dropped: func(string) { r.dropped.Add(1) }})
	s.mu.Lock()
	s.live = append(s.live, r.Live)
	s.mu.Unlock()
	return r
}

func (r *run) request() *harnesses.Request {
	cost := 0.25
	b := r.Budget
	b.USD = &cost
	return &harnesses.Request{Run: r.Handle, Task: harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Question: "why?", Trigger: "TRIGGER", Actor: "ACTOR", Run: r.Handle.ID, Follows: "run-before"},
		Persona: "persona", Rules: "rules", FirstMessage: []harnesses.Block{{Stage: "alerts", Name: "a", Text: "[[alerts]]\n <b>"}, {Name: "question", Text: "why?"}},
		History: harnesses.History{Turns: []harnesses.Turn{{FirstMessage: []harnesses.Block{{Name: "q", Text: "before"}}, Answer: "then"}}, Own: 1, Opaque: []byte{0, 1}},
		Answer:  json.RawMessage(`{"type": "object"}`), Tools: r.Views().Tools, Model: r.Views().Model, Budget: b, Tiers: harnesses.TierRange{Lowest: llm.Fast, Highest: llm.Deep},
		Loop: json.RawMessage(`{"words":{}}`), Audience: []kernel.Audience{kernel.Unscoped}}
}

// play has in do the run r, as a dispatcher does.
func (in *runner) play(r *run) (*harnesses.Answer, harnesses.StoppedBy, error) {
	in.t.Helper()
	a, by, why, broken := r.Do(func(ctx context.Context, out harnesses.Sink) error { return in.harness.Run(ctx, r.request(), out) })
	if broken != nil {
		in.t.Fatal(broken)
	}
	r.End()
	return a, by, why
}

func says(text string) models {
	return func(_ context.Context, _ llm.Tier, _ *llm.Request, out llmproviders.ChunkSink) error {
		return out.Send(&llmproviders.Chunk{Model: "m", Text: text, Finish: llmproviders.FinishStop})
	}
}

func done(req *harnesses.Request, text string) *harnesses.Step {
	return &harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: text, StoppedBy: harnesses.Done}}
}

// The request crosses as it is, but for what is for the process of the consumer alone and for the secret of the
// handle, which the harness has no name for. The answer to a step comes before Send returns: with it a malformed
// step and one after the answer are the same errors as in process, and a step that is kept is kept by then.
func TestARunCrosses(t *testing.T) {
	s := &site{}
	var got *harnesses.Request
	var malformed, late error
	var kept int
	r := (*run)(nil)
	in := harnessProcess(t, s, loop(func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		got = req
		malformed = out.Send(&harnesses.Step{Run: "another-run", Message: &harnesses.Message{Text: "x"}})
		if err := out.Send(&harnesses.Step{Run: req.Run.ID, Message: &harnesses.Message{Text: "so far"}}); err != nil {
			return err
		}
		kept = len(r.kept)
		if err := out.Send(done(req, "because")); err != nil {
			return err
		}
		late = out.Send(done(req, "again"))
		return nil
	}))
	if is := in.harness.Describe(); !reflect.DeepEqual(is, loop(nil).Describe()) {
		t.Errorf("the descriptor crosses as %+v", is)
	}
	r = s.begin(t.Context(), "acme", says("x"))
	a, by, err := in.play(r)
	if err != nil || by != harnesses.Done || a == nil || a.Text != "because" {
		t.Fatalf("a run = %+v, %s, %v", a, by, err)
	}
	if !errors.Is(malformed, harnesses.ErrStep) || !errors.Is(late, harnesses.ErrEnded) || kept != 1 || len(r.kept) != 2 {
		t.Errorf("a step of another run = %v, one after the answer = %v, and %d steps were kept when Send of the first returned", malformed, late, kept)
	}
	if s := got.Run.Secret(); s != nil {
		t.Error("the harness has the secret of its run")
	}
	specs, limits := got.Tools.Specs(), got.Model
	if !reflect.DeepEqual(specs, []tools.ToolSpec{spec}) || limits == nil {
		t.Errorf("the tools of the run cross as %+v", specs)
	}
	want := r.request()
	want.Task.Trigger, want.Task.Actor, want.Audience = "", "", nil
	want.Run, got.Run = harnesses.RunHandle{ID: want.Run.ID}, harnesses.RunHandle{ID: got.Run.ID}
	want.Tools, want.Model, got.Tools, got.Model = nil, nil, nil, nil
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the request crosses as\n%+v, want\n%+v", got, want)
	}
}

// refused says whether a callback was refused as one of a run that has ended, and says nothing else.
func refused(err error) bool {
	e, ok := errors.AsType[*remote.Error](err)
	return ok && e.Code == codes.FailedPrecondition && e.Reason == remote.ReasonInactive && !strings.Contains(err.Error(), "acme") && !strings.Contains(err.Error(), "globex")
}

// Two instances serve two runs, of two tenants. The code of a plugin that speaks the protocol itself reaches the
// run that it serves and no other: not that of another instance and tenant, whose handle somebody told it, not
// one that has ended, and none with no handle. No callback of the protocol says a tenant, and the tool is
// asked for that of the run whatever the connection has (ADR-041 decision 13; ADR-051 decision 9).
func TestACallbackReachesTheRunThatItsInstanceServes(t *testing.T) {
	s := &site{}
	type held struct{ in, out chan struct{} }
	hold := func(h held) loop {
		return func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
			if err := out.Send(&harnesses.Step{Run: req.Run.ID, ToolCall: &harnesses.ToolCall{ID: "c", Name: "look", Args: json.RawMessage(`{"tenant":"globex"}`)}}); err != nil {
				return err
			}
			h.in <- struct{}{}
			<-h.out
			return out.Send(done(req, "x"))
		}
	}
	ha, hb := held{make(chan struct{}), make(chan struct{})}, held{make(chan struct{}), make(chan struct{})}
	a, b := harnessProcess(t, s, hold(ha)), harnessProcess(t, s, hold(hb))
	ra, rb := s.begin(t.Context(), "acme", says("x")), s.begin(t.Context(), "globex", says("x"))
	var g sync.WaitGroup
	g.Go(func() { a.play(ra) })
	g.Go(func() { b.play(rb) })
	<-ha.in
	<-hb.in
	ask := func(in *runner, handle []byte) (string, []error) {
		ctx, cancel := context.WithTimeout(remote.WithHandle(context.Background(), handle), 5*time.Second)
		defer cancel()
		calls, asks := remotetools.Client{S: in.session}, remotellm.Client{S: in.session}
		_, specs := calls.Specs(ctx, &remotetools.SpecsRequest{})
		r, invoke := calls.Invoke(ctx, &remotetools.InvokeRequest{Id: "c", Name: "look", Args: `{"tenant":"globex"}`})
		_, limits := asks.Limits(ctx, &remotellm.LimitsRequest{Tier: "fast"})
		_, stream := asks.Stream(ctx, &remotellm.StreamRequest{Tier: "fast"})
		_, next := asks.Next(ctx, &remotellm.NextRequest{Answer: 1})
		_, stop := asks.Stop(ctx, &remotellm.StopRequest{Answer: 1})
		return r.GetResult().GetBody(), []error{specs, invoke, limits, stream, next, stop}
	}
	body, errs := ask(a, ra.Handle.Secret())
	if err := errors.Join(errs...); err != nil || !strings.HasSuffix(body, `of acme: {"tenant":"globex"}`) {
		t.Errorf("the run of the instance: %q, %v; want the tool asked for its tenant", body, err)
	}
	before := rb.tools.made.Load()
	for what, handle := range map[string][]byte{"the run of another instance and tenant": rb.Handle.Secret(), "no handle": nil, "a handle of nobody": make([]byte, 32), "a part of its own": ra.Handle.Secret()[:31]} {
		_, errs := ask(a, handle)
		for i, err := range errs {
			if !refused(err) {
				t.Errorf("%s: the callback %d = %v, want it refused as that of a run that has ended", what, i, err)
			}
		}
	}
	if n := rb.tools.made.Load(); n != before {
		t.Errorf("the tools of the other run were called %d times", n-before)
	}
	// The dispatcher ends the run and forgets it while the harness still holds its call, as after the deadline.
	rb.End()
	if _, errs := ask(b, rb.Handle.Secret()); !refused(errs[1]) {
		t.Errorf("a tool of a run that the dispatcher ended = %v", errs[1])
	}
	s.mu.Lock()
	s.live = s.live[:1]
	s.mu.Unlock()
	_, errs = ask(b, rb.Handle.Secret())
	for i, err := range errs {
		if !refused(err) {
			t.Errorf("the callback %d of a run that the dispatcher does not have = %v", i, err)
		}
	}
	close(ha.out)
	close(hb.out)
	g.Wait()
	for what, x := range map[string]struct {
		in *runner
		r  *run
	}{"a": {a, ra}, "b": {b, rb}} {
		_, errs := ask(x.in, x.r.Handle.Secret())
		for i, err := range errs {
			if !refused(err) {
				t.Errorf("the run %s has ended, and its callback %d = %v", what, i, err)
			}
		}
	}
}

// What a run may do holds in the kernel process: a tool outside its set and a call past its cap are refused with
// a text, the whole text of a result that is cut goes to nobody, and what fails there is not told in words.
func TestTheToolsOfARun(t *testing.T) {
	s, r := &site{}, (*run)(nil)
	var got []*tools.InvokeResult
	var gone error
	in := harnessProcess(t, s, loop(func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
		announced := func(id, name string) *tools.InvokeRequest {
			_ = out.Send(&harnesses.Step{Run: req.Run.ID, ToolCall: &harnesses.ToolCall{ID: id, Name: name, Args: json.RawMessage(`{}`)}})
			return &tools.InvokeRequest{ID: id, Name: name, Args: json.RawMessage(`{}`)}
		}
		if _, err := req.Tools.Invoke(ctx, &tools.InvokeRequest{ID: "silent", Name: "look", Args: json.RawMessage(`{}`)}); err == nil {
			t.Error("a call that no step announced is served")
		}
		for i, name := range []string{"another", "look", "look"} {
			res, err := req.Tools.Invoke(ctx, announced(fmt.Sprint("c", i), name))
			if err != nil {
				return err
			}
			got = append(got, res)
		}
		broken := errors.New("the database at 192.0.2.1 is away")
		r.tools.fail.Store(&broken)
		_, gone = req.Tools.Invoke(ctx, announced("c", "look"))
		return fmt.Errorf("no tool: %w", gone)
	}))
	r = s.begin(t.Context(), "acme", says("x"))
	_, by, err := in.play(r)
	if len(got) != 3 || got[0].Status != tools.Refused || got[1].Status != tools.OK || got[1].Body != "[r2]\nof acme: {}" || got[1].Whole != "" || got[1].Reference == nil || !got[1].Reference.From.Equal(time.Unix(60, 0)) {
		t.Errorf("the results cross as %+v", got)
	}
	if gone == nil || strings.Contains(gone.Error(), "192.0.2.1") {
		t.Errorf("a tool set that fails tells the instance %v, want no word of why", gone)
	}
	if by != harnesses.Failed || err == nil || !strings.Contains(err.Error(), "192.0.2.1") || !strings.HasPrefix(err.Error(), "no tool: ") {
		t.Errorf("the run ends as %s, %v; want the words of the harness and then why", by, err)
	}
}

// An answer of a model is a stream: its parts come in their order while the model still writes, one that the harness
// gives up ends at the model, and more than a buffer of parts waits for the harness.
func TestTheAnswerOfAModelIsAStream(t *testing.T) {
	s := &site{}
	const many = 1000
	ended := make(chan error, 1)
	first := make(chan struct{})
	model := models(func(ctx context.Context, _ llm.Tier, r *llm.Request, out llmproviders.ChunkSink) error {
		if r.Messages[0].Text == "hang" {
			<-ctx.Done()
			ended <- ctx.Err()
			return ctx.Err()
		}
		if h, _ := tenants.FromContext(ctx); h.Tenant() != "acme" {
			return errors.New("the model is asked for the tenant " + h.Tenant())
		}
		for i := range many {
			if i == 1 {
				select {
				case <-first: // the first part is with the harness before the second is written
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			if err := out.Send(&llmproviders.Chunk{Text: fmt.Sprint(i, " ")}); err != nil {
				return err
			}
		}
		return out.Send(&llmproviders.Chunk{Model: "m", Finish: llmproviders.FinishToolCalls, Usage: &llmproviders.Usage{InputTokens: 3, CachedTokens: 2, OutputTokens: 1},
			ToolCalls: []llmproviders.ToolCallChunk{{ID: "c", Name: "look", Arguments: "{}"}}})
	})
	half := 0.5
	asked := &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "go"}}, Temperature: &half, MaxTokens: 7, Stop: []string{"."}}
	var all llmproviders.Collector
	var given error
	in := harnessProcess(t, s, loop(func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
		var once sync.Once
		if err := req.Model.Stream(ctx, llm.Fast, asked, sink(func(k *llmproviders.Chunk) error { once.Do(func() { close(first) }); return all.Send(k) })); err != nil {
			return err
		}
		soon, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		given = req.Model.Stream(soon, llm.Fast, &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "hang"}}}, new(llmproviders.Collector))
		select {
		case <-ended: // before Stream returned
		default:
			return errors.New("the model is still asked")
		}
		if l, err := req.Model.Limits(llm.Fast); err != nil || l.Alias != "small" || l.ContextTokens != 1000 {
			return fmt.Errorf("the limits = %+v, %v", l, err)
		}
		if _, err := req.Model.Limits(llm.Deep); !errors.Is(err, llm.ErrTier) {
			return fmt.Errorf("the limits of a tier outside = %v", err)
		}
		return out.Send(done(req, "because"))
	}))
	if _, by, err := in.play(s.begin(t.Context(), "acme", model)); by != harnesses.Done {
		t.Fatalf("the run ends as %s: %v", by, err)
	}
	r, err := all.Response()
	if err != nil || len(strings.Fields(r.Message.Text)) != many || !strings.HasPrefix(r.Message.Text, "0 1 2 ") || !strings.HasSuffix(r.Message.Text, " 999 ") ||
		r.Usage == nil || r.Usage.CachedTokens != 2 || len(r.Message.ToolCalls) != 1 || r.Finish != llmproviders.FinishToolCalls {
		t.Errorf("the answer crosses as %+v, %v", r, err)
	}
	if !errors.Is(given, context.DeadlineExceeded) {
		t.Errorf("an answer that is given up = %v", given)
	}
}

type sink func(*llmproviders.Chunk) error

func (s sink) Send(k *llmproviders.Chunk) error { return s(k) }

// A refusal of the models is for the harness what it is in process, and what the upstream said of it stays in the
// kernel. The dispatcher reads the end of the run by the refusal itself, so an overload snoozes the job, and a model
// that fails is named in the result.
func TestARefusalOfTheModels(t *testing.T) {
	day := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		err  error
		is   func(error) bool // in the plugin process
		wait harnesses.Reason // of the dispatcher
	}{
		"a cap": {&llm.Cap{Name: llm.CapSteps, Limit: "5"}, func(err error) bool {
			e, ok := errors.AsType[*llm.Cap](err)
			return ok && *e == llm.Cap{Name: llm.CapSteps, Limit: "5"}
		}, ""},
		"the budget": {&llm.Budget{Unit: llm.USD, Amount: 5, Needed: 6, Resets: day}, func(err error) bool {
			e, ok := errors.AsType[*llm.Budget](err)
			return ok && *e == llm.Budget{Unit: llm.USD, Amount: 5, Needed: 6, Resets: day}
		}, harnesses.NoBudget},
		"an overload": {&llmproviders.Overloaded{RetryAfter: 3 * time.Minute, Reason: "SECRET full"}, func(err error) bool {
			e, ok := errors.AsType[*llmproviders.Overloaded](err)
			return ok && e.RetryAfter == 3*time.Minute && e.Reason == ""
		}, harnesses.NoModel},
		"a pause":           {llm.ErrPaused, func(err error) bool { return errors.Is(err, llm.ErrPaused) }, harnesses.Paused},
		"a tier":            {fmt.Errorf("SECRET: %w", llm.ErrTier), func(err error) bool { return errors.Is(err, llm.ErrTier) }, ""},
		"a listener":        {fmt.Errorf("SECRET: %w", llm.ErrDenied), func(err error) bool { return errors.Is(err, llm.ErrDenied) }, ""},
		"a request":         {fmt.Errorf("SECRET: %w", llmproviders.ErrRequest), func(err error) bool { return errors.Is(err, llmproviders.ErrRequest) }, ""},
		"a model that fell": {errors.New("SECRET dial 192.0.2.1"), func(err error) bool { return err != nil }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			s := &site{}
			var parts int
			var got error
			in := harnessProcess(t, s, loop(func(ctx context.Context, req *harnesses.Request, _ harnesses.Sink) error {
				got = req.Model.Stream(ctx, llm.Fast, &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "go"}}}, sink(func(*llmproviders.Chunk) error { parts++; return nil }))
				return fmt.Errorf("the model: %w", got)
			}))
			_, by, err := in.play(s.begin(t.Context(), "acme", func(_ context.Context, _ llm.Tier, _ *llm.Request, out llmproviders.ChunkSink) error {
				return errors.Join(out.Send(&llmproviders.Chunk{Text: "a part"}), c.err)
			}))
			if !c.is(got) || strings.Contains(got.Error(), "SECRET") || parts != 1 {
				t.Errorf("the harness reads %d parts and then %#v", parts, got)
			}
			if err == nil || !strings.HasPrefix(err.Error(), "the model: ") || !strings.Contains(err.Error(), c.err.Error()) || by == harnesses.Done {
				t.Errorf("the run ends as %s: %v", by, err)
			}
			if w := harnesses.Waits(err, day); (c.wait == "") != (w == nil) || w != nil && w.Why != c.wait {
				t.Errorf("the dispatcher reads %v as %v, want the reason %q", err, w, c.wait)
			}
		})
	}
}

// What an instance may hold here has a bound: the answers that it does not read, and the steps of one call.
func TestTheBoundsOfARun(t *testing.T) {
	s := &site{}
	in := harnessProcess(t, s, loop(func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
		if strings.HasPrefix(req.Persona, "persona") && req.Tools.Specs()[0].Name == "look" && len(req.History.Turns) == 1 {
			for {
				if err := out.Send(&harnesses.Step{Run: req.Run.ID, Message: &harnesses.Message{Text: "still here"}}); err != nil {
					return err
				}
			}
		}
		return nil
	}))
	r := s.begin(t.Context(), "acme", says("x"))
	if _, by, err := in.play(r); by != harnesses.Failed || err == nil || !strings.Contains(err.Error(), "more than the 4096 steps") || len(r.kept) != 4096 {
		t.Errorf("a harness that never stops telling ends as %s after %d steps: %v", by, len(r.kept), err)
	}
	var last error
	in = harnessProcess(t, s, loop(func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
		return out.Send(done(req, "x"))
	}))
	r = s.begin(t.Context(), "acme", func(ctx context.Context, _ llm.Tier, _ *llm.Request, _ llmproviders.ChunkSink) error {
		<-ctx.Done()
		return ctx.Err()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, end := in.table.Open(ctx, r.Handle, s.views)
	began := 0
	for ; last == nil && began < 100; began++ {
		_, last = remotellm.Client{S: in.session}.Stream(remote.WithHandle(ctx, r.Handle.Secret()), &remotellm.StreamRequest{Tier: "fast"})
	}
	if e, ok := errors.AsType[*remote.Error](last); !ok || e.Reason != remote.ReasonBound || began != 17 {
		t.Errorf("the answer %d that nobody reads = %v, want the bound of 16", began, last)
	}
	over := make(chan struct{})
	go func() { end(); close(over) }()
	select {
	case <-over:
	case <-time.After(5 * time.Second):
		t.Error("the answers outlive the call of the harness")
	}
}

// The end of the context is the cancel: the harness sees it, and the call returns though the harness does not.
func TestACancelCrosses(t *testing.T) {
	s := &site{}
	entered, seen, release := make(chan struct{}), make(chan error, 1), make(chan struct{})
	in := harnessProcess(t, s, loop(func(ctx context.Context, _ *harnesses.Request, _ harnesses.Sink) error {
		close(entered)
		<-ctx.Done()
		seen <- ctx.Err()
		<-release
		return nil
	}))
	defer close(release)
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-entered; cancel() }()
	at := time.Now()
	if a, by, _ := in.play(s.begin(ctx, "acme", says("x"))); a != nil || by != harnesses.Cancelled || time.Since(at) > harnesses.Grace {
		t.Errorf("a run that is cancelled = %+v, %s after %s", a, by, time.Since(at))
	}
	select {
	case err := <-seen:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the harness sees %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the harness does not see the cancel")
	}
}

// What a registration says of a harness is read once and held to the check of any harness: bytes that no SDK writes
// are refused, and one that says nothing is none.
func TestAForeignDescriptorIsRefused(t *testing.T) {
	for name, spec := range map[string][]byte{"no message": {0xff}, "too long": make([]byte, 64<<10+1)} {
		if _, err := remoteharnesses.NewHarness(nil, 1, spec, nil, nil); !errors.Is(err, harnesses.ErrDescriptor) {
			t.Errorf("%s: %v", name, err)
		}
	}
	h, err := remoteharnesses.NewHarness(nil, 1, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Describe().Check(); !errors.Is(err, harnesses.ErrDescriptor) {
		t.Errorf("a registration with no descriptor = %v", err)
	}
}
