// SPDX-License-Identifier: Apache-2.0

package agentruns_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	agentruns "github.com/mutex-solutions/aiops-platform/plugins/agent-runs"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	limiterfake "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/fake"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	treesfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConfig(t *testing.T) {
	for what, c := range map[string]struct {
		cfg  map[string]any
		want string // "" for none
	}{
		"nothing": {nil, ""}, "no default": {map[string]any{"defaultHarness": ""}, "defaultHarness"}, "no parallel": {map[string]any{"modelParallel": int64(0)}, "modelParallel"},
		"no range": {map[string]any{"tiers": map[string]any{"lowest": "deep", "highest": "fast"}}, "tiers"}, "no guard": {map[string]any{"guard": map[string]any{"breakAfter": int64(0)}}, "breakAfter"},
	} {
		_, err := agentruns.Plugin.Decode(c.cfg)
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: Decode = %v, want an error with %q", what, err, c.want)
		}
	}
}

// loop is a harness that a test scripts.
type loop struct {
	run func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error
}

func (loop) Describe() *harnesses.Descriptor {
	return &harnesses.Descriptor{ID: "test/loop", Version: "1.0.0", Upstream: "far 2", Kinds: harnesses.Kinds()}
}

func (l loop) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	return l.run(ctx, req, out)
}

func answers(req *harnesses.Request, out harnesses.Sink, text string) error {
	return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: text, StoppedBy: harnesses.Done}})
}

func (s *site) harness(name string, run func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error) *kernel.Fiber {
	s.Helper()
	f := s.Root.Context().Intercept(composition.Key, composition.RowInfo{ID: name}).Plugin(kernel.Define(kernel.Plugin{ID: "test/loop", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
		Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Of(c).Register(c, name, loop{run}) }}), nil)
	if err := f.Await(s.Context()); err != nil {
		s.Fatal(err)
	}
	return f
}

// reads registers a read tool of the pillar that answers with body.
func (s *site) reads(body string) {
	s.Helper()
	kerneltest.Mount(s.Root, kernel.Define(kernel.Plugin{ID: "test/tool", Inject: []kernel.Dep{kernel.Need(tools.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return tools.Key.Of(c).Register(c, "look", tools.Options{Pillars: []string{"incident"}}, tool(body))
	}}))
}

type tool string

func (tool) Describe(context.Context) (*tools.ToolSpec, error) {
	return &tools.ToolSpec{Name: "look", Description: "Reads.", Effects: tools.Read, Params: json.RawMessage(`{"type":"object"}`)}, nil
}

func (b tool) Invoke(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) {
	return &tools.InvokeResult{Body: string(b), Reference: &tools.Reference{Query: "up"}}, nil
}

// works runs the one job that is due. The processes of the fake take turns, and one with no handler puts
// it back for a moment.
func (s *site) works() {
	s.Helper()
	for range 4 {
		if n, err := s.jobs.RunDue(s.Context()); err != nil || n == 1 {
			if err != nil {
				s.Fatal(err)
			}
			return
		}
		s.jobs.Advance(time.Minute)
	}
	s.Fatalf("no process works the jobs %+v", s.jobs.Held())
}

func asked(run string) *harnesses.Task {
	return &harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Question: "why", Actor: conformance.Alice, Run: run}
}

// What the row keeps of a run: who asked what, what ran under which caps, each step as it was, and the
// whole text of a result that the model saw a part of.
func TestTheTranscript(t *testing.T) {
	s := newSite(t, "all", nil, nil)
	whole := strings.Repeat("a line of the log\n", 3000)
	s.reads(whole)
	s.harness(defaultHarness, func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
		for _, step := range []*harnesses.Step{{ModelCall: &harnesses.ModelCall{Request: 1, Tier: llm.Fast}}, {ToolCall: &harnesses.ToolCall{ID: "a", Name: "look", Args: json.RawMessage(`{"q":"\u0000"}`)}}} {
			step.Run = req.Run.ID
			if err := out.Send(step); err != nil {
				return err
			}
		}
		if _, err := req.Tools.Invoke(ctx, &tools.InvokeRequest{ID: "a", Name: "look", Args: json.RawMessage(`{"q":"\u0000"}`)}); err != nil {
			return err
		}
		if err := out.Send(&harnesses.Step{Run: req.Run.ID, ToolResult: &harnesses.ToolResult{CallID: "a", Seen: "shorter"}}); err != nil {
			return err
		}
		return answers(req, out, "because\x00 [r1]")
	})
	task := asked("run-00000001")
	task.Subject, task.Trigger = "service:a", "incident-7"
	r, err := s.reg.Dispatch(s.as("acme"), task)
	if err != nil || r.StoppedBy != harnesses.Done || r.Harness != defaultHarness || r.Upstream != "far 2" {
		t.Fatalf("Dispatch = %+v, %v", r, err)
	}
	for query, want := range map[string][]string{
		`SELECT concat_ws(' ', kind, pillar, subject, question, trigger_ref, actor, state, attempt, harness, harness_version, upstream_version, models, stopped_by) FROM run`: {
			`ask incident service:a why incident-7 conformance#alice ended 1 harness-native 1.0.0 far 2 ["default"] done`},
		`SELECT kind FROM run_step ORDER BY seq`:                                                            {"model-call", "tool-call", "tool-result", "answer"},
		`SELECT concat_ws(' ', seq, name, length(content)) FROM run_artifact`:                               {fmt.Sprintf("3 r1 %d", len(whole))},
		`SELECT step::json->'toolResult'->>'seen' FROM run_step WHERE kind = 'tool-result'`:                 {"shorter"},
		`SELECT (step::json->'toolResult'->'reference'->>'query') FROM run_step WHERE kind = 'tool-result'`: {"up"},
		`SELECT caps::json->>'Steps' FROM run`:                                                              {"12"},
	} {
		if got := s.held("acme", query); !slices.Equal(got, want) {
			t.Errorf("%s = %q, want %q", query, got, want)
		}
	}
	if got := s.held("globex", `SELECT id FROM run UNION SELECT run_id FROM run_step UNION SELECT run_id FROM run_artifact`); len(got) != 0 {
		t.Errorf("another tenant sees the rows of %q", got)
	}
	for _, name := range []string{"agent-runs/slots", "agent-runs/run/" + task.Run} {
		if n := s.leases.Held("acme", name); n != 0 {
			t.Errorf("after the run %d units of %s are held", n, name)
		}
	}
	bad := asked("run-00000002")
	bad.Question = "why\x00"
	if _, err := s.reg.Dispatch(s.as("acme"), bad); !errors.Is(err, harnesses.ErrTask) {
		t.Errorf("a question that no database takes = %v, want ErrTask", err)
	}
}

// The time of an investigation is measured once, from its start to its end, and that of a question is not
// (03-c3-kernel.md section 6).
func TestTheTimeOfAnInvestigation(t *testing.T) {
	s := newSite(t, "all", nil, nil)
	s.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		s.clk.Advance(40 * time.Second)
		return answers(req, out, "because")
	})
	for _, task := range []*harnesses.Task{asked("run-00000001"), {Kind: harnesses.Investigate, Agent: "incident", Subject: "incident:i-1", Run: "run-00000002"}} {
		if r, err := s.reg.Dispatch(s.as("acme"), task); err != nil || r.StoppedBy != harnesses.Done {
			t.Fatalf("Dispatch = %+v, %v", r, err)
		}
	}
	n := 0
	for _, x := range s.meters.Series() {
		if x.Name == "aiops_investigation_run_seconds" {
			n++
			if got := x.Labels[len(x.Labels)-2:]; x.Count != 1 || x.Value < 40 || x.Value > 45 || got[0].Value != defaultHarness || got[1].Value != string(harnesses.Done) {
				t.Errorf("the time of the investigation is %+v", x)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d series of the time of an investigation, want one", n)
	}
}

// A run that a process of the api role records is worked by the job of a process with the worker role,
// and whoever follows it in the first has its steps.
func TestARunOfTheAPIRole(t *testing.T) {
	api := newSite(t, "api", nil, nil)
	worker := newSite(t, "worker", nil, api)
	api.harness(defaultHarness, func(context.Context, *harnesses.Request, harnesses.Sink) error {
		t.Error("the harness of the api role ran")
		return nil
	})
	worker.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		if err := out.Send(&harnesses.Step{Run: req.Run.ID, Message: &harnesses.Message{Text: "so far"}}); err != nil {
			return err
		}
		return answers(req, out, "because")
	})
	task := asked("run-00000001")
	for range 2 { // the second one records nothing
		if r, err := api.reg.Dispatch(api.as("acme"), task); err != nil || r.StoppedBy != "" || r.Run != task.Run || r.Answer != nil {
			t.Fatalf("Dispatch on the api role = %+v, %v; want the id alone", r, err)
		}
	}
	if held := api.jobs.Held(); len(held) != 1 || held[0].Job.Kind != "run" || held[0].Tenant != "acme" {
		t.Fatalf("the jobs are %+v, want one of the run", held)
	}
	if rec, err := api.reg.Get(api.as("acme"), task.Run); err != nil || rec.Result.StoppedBy != "" || rec.Task != *task {
		t.Errorf("the record of a run that waits is %+v, %v", rec, err)
	}
	type end struct {
		rec *harnesses.Record
		err error
	}
	var steps []*harnesses.Written
	followed := make(chan end, 1)
	go func() {
		rec, err := api.reg.Follow(api.as("acme"), task.Run, 0, func(w *harnesses.Written) error { steps = append(steps, w); return nil })
		followed <- end{rec, err}
	}()
	worker.works()
	if got := <-followed; got.err != nil || got.rec.Result.Answer == nil || got.rec.Result.Answer.Text != "because" || len(steps) != 2 || steps[0].Message == nil {
		t.Errorf("Follow = %+v, %v with %d steps; want the answer of the other process", got.rec, got.err, len(steps))
	}
	if r, err := api.reg.Dispatch(api.as("acme"), task); err != nil || r.StoppedBy != harnesses.Done || r.Answer.Text != "because" {
		t.Errorf("a second Dispatch = %+v, %v; want the result", r, err)
	}
	for what, bad := range map[string]func(*harnesses.Task){"an unknown pillar": func(t *harnesses.Task) { t.Agent = "nothing" }, "the id of another task": func(t *harnesses.Task) { t.Run, t.Question = task.Run, "else" }} {
		next := asked("run-00000002")
		bad(next)
		if _, err := api.reg.Dispatch(api.as("acme"), next); !errors.Is(err, harnesses.ErrTask) {
			t.Errorf("%s on the api role = %v, want ErrTask", what, err)
		}
	}
	if held := api.jobs.Held(); len(held) != 0 && slices.ContainsFunc(held, func(h jobsfake.Held) bool { return h.State == jobsfake.Waiting }) {
		t.Errorf("a refused task left the jobs %+v", held)
	}
}

// The job of a run tries again what fails, says what it waits for, and ends a run that cannot start.
func TestTheJobOfARun(t *testing.T) {
	s := newSite(t, "worker", nil, nil)
	api := newSite(t, "api", nil, s)
	var made atomic.Int64
	s.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		if made.Add(1); req.Task.Question == "fail" {
			return errors.New("the far end does not answer")
		}
		return answers(req, out, "because")
	})
	hand := func(run, question string) *harnesses.Task {
		t.Helper()
		task := asked(run)
		task.Question = question
		if _, err := api.reg.Dispatch(api.as("acme"), task); err != nil {
			t.Fatal(err)
		}
		return task
	}
	work := func() { t.Helper(); s.jobs.Advance(time.Hour); s.works() }
	record := func(run string) *harnesses.Record {
		t.Helper()
		rec, err := s.reg.Get(s.as("acme"), run)
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	s.paused.Store(true)
	hand("run-00000001", "why")
	work()
	if rec := record("run-00000001"); !strings.Contains(rec.Waits, string(harnesses.Paused)) || rec.Attempt != 0 || made.Load() != 0 {
		t.Errorf("while the agents are paused the run is %+v, want it to say what it waits for", rec)
	}
	s.paused.Store(false)
	work()
	if rec := record("run-00000001"); rec.Result.StoppedBy != harnesses.Done || rec.Waits != "" || rec.Attempt != 1 {
		t.Errorf("after the pause the run is %+v, want its answer", rec)
	}
	made.Store(0)
	hand("run-00000002", "fail")
	work()
	if rec := record("run-00000002"); rec.Result.StoppedBy != "" || !strings.Contains(rec.Waits, "the far end does not answer") {
		t.Errorf("after an attempt that failed the run is %+v, want it to go on with why", rec)
	}
	for range 2 {
		work()
	}
	if held := s.jobs.Held(); slices.ContainsFunc(held, func(h jobsfake.Held) bool { return h.State == jobsfake.Waiting }) {
		t.Errorf("a run that failed for good left the jobs %+v", held)
	}
	if rec := record("run-00000002"); rec.Result.StoppedBy != harnesses.Failed || rec.Attempt != 3 || made.Load() != 3 || rec.Result.Failure == "" {
		t.Errorf("after three attempts the run is %+v with %d calls of the harness, want it failed", rec, made.Load())
	}
	// A run that failed for good and that somebody asks for again has no end before it has one.
	hand("run-00000002", "fail")
	if rec := record("run-00000002"); rec.Result.StoppedBy != "" || rec.Result.Failure != "" {
		t.Errorf("a run that is asked for again is %+v, want no result of the attempt before", rec)
	}
	work()
	hand("run-00000003", "why")
	s.Rows.Commit(composition.Generation{Scope: composition.ScopeProcess}) // the pillar leaves
	work()
	if rec := record("run-00000003"); rec.Result.StoppedBy != harnesses.Failed || !strings.Contains(rec.Result.Failure, "incident") {
		t.Errorf("a run whose pillar left is %+v, want it failed with why", rec)
	}
}

// A tenant whose tree is not mounted: the job of its run snoozes and no attempt counts, until the tree
// is there and the run goes on.
func TestTheJobOfARunSnoozesOnNoTree(t *testing.T) {
	worker := newSite(t, "worker", nil, nil)
	api := newSite(t, "api", nil, worker)
	trees, tp := treesfake.New()
	kerneltest.Mount(worker.Root, tp)
	trees.Set("acme", false)
	worker.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		return answers(req, out, "because")
	})
	if _, err := api.reg.Dispatch(api.as("acme"), asked("run-00000001")); err != nil {
		t.Fatal(err)
	}
	worker.jobs.Advance(time.Hour)
	worker.works()
	if held := worker.jobs.Held(); len(held) != 1 || held[0].Job.Kind != "run" || held[0].State != jobsfake.Waiting || held[0].Attempts != 0 {
		t.Fatalf("the jobs are %+v, want one run waiting with no attempt", held)
	}
	trees.Set("acme", true)
	worker.jobs.Advance(time.Hour)
	worker.works()
	if rec, err := worker.reg.Get(worker.as("acme"), "run-00000001"); err != nil || rec.Result.StoppedBy != harnesses.Done || rec.Attempt != 1 {
		t.Errorf("with the tree there the run is %+v, %v; want its answer at the first attempt", rec, err)
	}
}

// A run whose process died starts again from its first message, under the same id, once the lease of the
// dead process has ended; and one that nobody starts again shows as failed. A process that was only slow
// changes nothing of the run any more, however its own attempt goes on.
func TestAProcessThatDied(t *testing.T) {
	for what, late := range map[string]func(*harnesses.Request, harnesses.Sink) error{
		"and returns nothing": func(*harnesses.Request, harnesses.Sink) error { return nil },
		"and fails late":      func(*harnesses.Request, harnesses.Sink) error { return errors.New("late") },
		"and sends a step late": func(req *harnesses.Request, out harnesses.Sink) error {
			return out.Send(&harnesses.Step{Run: req.Run.ID, Message: &harnesses.Message{Text: "late"}})
		},
		"and answers late": func(req *harnesses.Request, out harnesses.Sink) error { return answers(req, out, "late") },
	} {
		t.Run(what, func(t *testing.T) { diedProcess(t, late, false) })
		t.Run(what+", before the first step of the other", func(t *testing.T) { diedProcess(t, late, true) })
	}
	for what, history := range map[string]string{"the new answer has no history": "", "the new answer has its own history": "new"} {
		t.Run(what, func(t *testing.T) { historyAfterRestart(t, history) })
	}
}

func historyAfterRestart(t *testing.T, history string) {
	one := newSite(t, "all", nil, nil)
	two := newSite(t, "all", nil, one)
	task := asked("run-00000001")
	one.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		if err := out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: "first", StoppedBy: harnesses.Done, Opaque: []byte("old")}}); err != nil {
			return err
		}
		// The lease ends after the answer was written but before the run was closed.
		two.leases.Advance(2 * limiterfake.Term)
		if r, err := two.reg.Dispatch(two.as("acme"), task); err != nil || r.Answer == nil || r.Answer.Text != "second" {
			t.Errorf("the replacement attempt = %+v, %v; want its answer", r, err)
		}
		return nil
	})
	two.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		if req.Task.Follows == "" {
			return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: "second", StoppedBy: harnesses.Done, Opaque: []byte(history)}})
		}
		h := req.History
		if len(h.Turns) != 1 || h.Turns[0].Answer != "second" || string(h.Opaque) != history {
			t.Errorf("history = %+v, want the second answer with history %q", h, history)
		}
		return answers(req, out, "next")
	})
	if _, err := one.reg.Dispatch(one.as("acme"), task); !errors.Is(err, harnesses.ErrEnded) {
		t.Fatalf("the first attempt ends with %v, want ErrEnded", err)
	}
	next := asked("run-00000002")
	next.Follows = task.Run
	if r, err := two.reg.Dispatch(two.as("acme"), next); err != nil || r.Answer == nil || r.Answer.Text != "next" {
		t.Fatalf("the next run = %+v, %v; want its answer", r, err)
	}
}

func diedProcess(t *testing.T, late func(*harnesses.Request, harnesses.Sink) error, before bool) {
	one := newSite(t, "all", nil, nil)
	two := newSite(t, "all", nil, one)
	entered, release := make(chan struct{}), make(chan struct{})
	one.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		_ = out.Send(&harnesses.Step{Run: req.Run.ID, Message: &harnesses.Message{Text: "of the first"}})
		entered <- struct{}{}
		<-release
		return late(req, out)
	})
	dead := make(chan error, 1)
	two.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		if before {
			close(release)
			dead <- <-dead
		}
		return answers(req, out, "because")
	})
	task := asked("run-00000001")
	in, kill := context.WithCancel(one.as("acme"))
	defer kill()
	go func() { _, err := one.reg.Dispatch(in, task); dead <- err }()
	<-entered
	var w *harnesses.Wait
	if _, err := two.reg.Dispatch(two.as("acme"), task); !errors.As(err, &w) || w.Why != harnesses.Going {
		t.Fatalf("a run that goes on elsewhere = %v, want it to wait", err)
	}
	two.clk.Advance(time.Hour) // far past the deadline of the run
	if rec, err := two.reg.Get(two.as("acme"), task.Run); err != nil || rec.Result.StoppedBy != harnesses.Failed || rec.Result.Failure == "" {
		t.Errorf("a run whose process died = %+v, %v; want it to show as failed", rec, err)
	}
	two.leases.Advance(2 * limiterfake.Term) // and one renews nothing
	r, err := two.reg.Dispatch(two.as("acme"), task)
	if err != nil || r.Answer == nil || r.Answer.Text != "because" {
		t.Fatalf("the run in the second process = %+v, %v; want its answer", r, err)
	}
	if !before {
		close(release)
	}
	if err := <-dead; !errors.Is(err, harnesses.ErrEnded) {
		t.Errorf("the attempt of the first process ends with %v, want ErrEnded", err)
	}
	var at []string
	within, cancel := context.WithTimeout(two.as("acme"), 5*time.Second)
	defer cancel()
	rec, err := two.reg.Follow(within, task.Run, 0, func(w *harnesses.Written) error {
		at = append(at, fmt.Sprintf("%d of %d", w.Seq, w.Attempt))
		return nil
	})
	if err != nil || !slices.Equal(at, []string{"1 of 1", "2 of 2"}) {
		t.Errorf("the steps are %q, %v; want those of both attempts", at, err)
	}
	if rec == nil || rec.Result.StoppedBy != harnesses.Done || rec.Result.Answer == nil || rec.Result.Answer.Text != "because" || rec.Attempt != 2 || rec.Waits != "" {
		t.Errorf("behind the first process the run is %+v, want the answer of the second", rec)
	}
}

// A run that waits, and that no job starts again, ends with what it waited for once its time is over, so
// that whoever follows it is not held for ever.
func TestARunThatNobodyStartsAgain(t *testing.T) {
	s := newSite(t, "all", nil, nil)
	s.harness(defaultHarness, func(context.Context, *harnesses.Request, harnesses.Sink) error {
		return &llmproviders.Overloaded{Reason: "busy"}
	})
	task := asked("run-00000001")
	var w *harnesses.Wait
	if _, err := s.reg.Dispatch(s.as("acme"), task); !errors.As(err, &w) || w.Why != harnesses.NoModel || len(s.jobs.Held()) != 0 {
		t.Fatalf("Dispatch = %v with the jobs %+v, want a wait and no job", err, s.jobs.Held())
	}
	if rec, err := s.reg.Get(s.as("acme"), task.Run); err != nil || rec.Result.StoppedBy != "" || rec.Waits == "" {
		t.Errorf("a run that may start again is %+v, %v; want what it waits for", rec, err)
	}
	s.clk.Advance(time.Hour)
	within, cancel := context.WithTimeout(s.as("acme"), 10*time.Second)
	defer cancel()
	rec, err := s.reg.Follow(within, task.Run, 0, func(*harnesses.Written) error { return nil })
	if err != nil || rec.Result.StoppedBy != harnesses.Failed || !strings.Contains(rec.Result.Failure, string(harnesses.NoModel)) || rec.Closed.IsZero() {
		t.Errorf("Follow past the time of the run = %+v, %v; want it failed with what it waited for", rec, err)
	}
}

// With one slot the order is the whole policy (09-c3-estate-and-troubleshooting.md): of the runs that wait the
// graver incident goes first, whichever job wakes first, then who has waited longest, and a question comes behind
// all of them. A free slot is taken within a moment while runs wait, and a run that nobody dispatches again holds
// up nobody.
func TestTheOrderOfTheRunsThatWait(t *testing.T) {
	s := newSite(t, "all", map[string]any{"modelParallel": int64(1)}, nil)
	entered, release := make(chan string), make(chan struct{})
	s.harness(defaultHarness, func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
		select {
		case entered <- req.Run.ID:
		case <-ctx.Done(): // it began where it had to wait
			return ctx.Err()
		}
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return answers(req, out, "because")
	})
	tasks, ended := map[string]*harnesses.Task{}, make(chan error, 1)
	names := []string{"first", "p3-a", "p3-b", "p3-c", "question", "p2", "p1-gone"}
	for i, name := range names {
		x := asked(fmt.Sprintf("run-%s-0000%d", name, i))
		if name != "question" {
			x.Kind, x.Question, x.Subject = harnesses.Investigate, "", "incident:"+name
			x.Priority = map[string]int{"p2": 2, "p1-gone": 3}[name]
		}
		tasks[name] = x
	}
	waits := func(name string) time.Duration {
		t.Helper()
		var w *harnesses.Wait
		within, cancel := context.WithTimeout(s.as("acme"), 5*time.Second)
		defer cancel()
		if _, err := s.reg.Dispatch(within, tasks[name]); !errors.As(err, &w) || w.Why != harnesses.NoSlot {
			t.Fatalf("the run %s = %v, want it to wait for a slot", name, err)
		}
		return w.After
	}
	runs := func(name string) {
		t.Helper()
		go func() { _, err := s.reg.Dispatch(s.as("acme"), tasks[name]); ended <- err }()
		select {
		case got := <-entered:
			if got != tasks[name].Run {
				t.Fatalf("the run %s began, want %s", got, name)
			}
		case err := <-ended:
			t.Fatalf("the run %s does not begin: %v", name, err)
		}
	}
	over := func() {
		t.Helper()
		release <- struct{}{}
		if err := <-ended; err != nil {
			t.Fatal(err)
		}
	}
	runs("first")
	for _, name := range names[1:] {
		waits(name)
		s.clk.Advance(time.Second)
	}
	if after := waits("p1-gone"); after > 2*time.Second {
		t.Errorf("the first of the runs that wait looks again after %s, and the slot is idle meanwhile", after)
	}
	over()
	for _, name := range []string{"p3-a", "question", "p2"} { // the slot is free, and one before them is there
		waits(name)
	}
	s.clk.Advance(20 * time.Second) // that one was cancelled, and does not come
	for _, name := range []string{"question", "p3-b", "p3-a"} {
		tasks[name].Priority = 0
	}
	runs("p2")
	for _, name := range []string{"question", "p3-c", "p3-b", "p3-a"} {
		waits(name)
	}
	over()
	for i, name := range []string{"p3-a", "p3-b", "p3-c", "question"} {
		for _, later := range []string{"question", "p3-c", "p3-b"}[:3-min(i, 3)] {
			waits(later)
		}
		runs(name)
		over()
	}
	if left := s.held("acme", `SELECT run_id FROM run_waiting WHERE run_id NOT LIKE '%gone%'`); len(left) != 0 {
		t.Errorf("runs that had their slot are waiting still: %q", left)
	}
}

// While the breaker of a harness is open no harness is asked, so a run waits and is not worked: it has no
// attempt, and nothing of the budget. An overload of the model opens no breaker.
func TestAnOpenBreaker(t *testing.T) {
	s := newSite(t, "all", map[string]any{"guard": map[string]any{"breakAfter": int64(2), "rest": "10m"}}, nil)
	api := newSite(t, "api", nil, s)
	s.Models.Budget("acme", 6) // runs
	var how atomic.Value
	var made atomic.Int64
	s.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		made.Add(1)
		switch how.Load() {
		case "overloaded":
			return &llmproviders.Overloaded{Reason: "busy"}
		case "fails":
			return errors.New("the far end does not answer")
		}
		return answers(req, out, "because")
	})
	next := 0
	dispatch := func(want harnesses.Reason) {
		t.Helper()
		next++
		r, err := s.reg.Dispatch(s.as("acme"), asked(fmt.Sprintf("run-1000000%d", next)))
		var w *harnesses.Wait
		if want == "" && (err != nil || r.StoppedBy != harnesses.Failed) || want != "" && (!errors.As(err, &w) || w.Why != want || w.After <= 0 || w.After > 10*time.Minute) {
			t.Errorf("the run %d = %+v, %v; want %q", next, r, err, want)
		}
	}
	how.Store("overloaded")
	for range 3 {
		dispatch(harnesses.NoModel)
	}
	how.Store("fails")
	for range 2 {
		dispatch("")
	}
	how.Store("")
	for range 3 {
		dispatch(harnesses.Resting)
	}
	if n := made.Load(); n != 5 {
		t.Errorf("the harness was asked %d times, want 5: an open breaker asks it nothing", n)
	}
	task := asked("run-00000001")
	if _, err := api.reg.Dispatch(api.as("acme"), task); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		s.works()
		if rec, err := s.reg.Get(s.as("acme"), task.Run); err != nil || rec.Result.StoppedBy != "" || rec.Attempt != 0 || !strings.Contains(rec.Waits, string(harnesses.Resting)) {
			t.Fatalf("the run of a job is %+v, %v; want it to wait with no attempt", rec, err)
		}
		s.jobs.Advance(11 * time.Minute)
	}
	s.clk.Advance(11 * time.Minute)
	s.works()
	if rec, err := s.reg.Get(s.as("acme"), task.Run); err != nil || rec.Result.StoppedBy != harnesses.Done || rec.Attempt != 1 {
		t.Errorf("after the rest the run is %+v, %v; want its answer", rec, err)
	}
}

// A cap that ends a run says something of the question and nothing of the harness: the long questions of
// one person withhold no run of anybody else.
func TestACapOpensNoBreaker(t *testing.T) {
	s := newSite(t, "all", map[string]any{"guard": map[string]any{"breakAfter": int64(2), "rest": "10m"}}, nil)
	s.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		if req.Task.Question == "why" {
			return answers(req, out, "because")
		}
		return fmt.Errorf("the request: %w", &llm.Cap{Name: req.Task.Question, Limit: "6"})
	})
	for i, name := range []string{llm.CapContext, llm.CapContext, llm.CapContext, llm.CapInputTokens, llm.CapSteps} {
		long := asked(fmt.Sprint("run-2000000", i))
		long.Question = name
		if r, err := s.reg.Dispatch(s.as("acme"), long); err != nil || r.Answer != nil || !strings.Contains(r.Failure, name) {
			t.Fatalf("the question %d = %+v, %v; want it ended by the cap on %s", i, r, err, name)
		}
	}
	if r, err := s.reg.Dispatch(s.as("acme"), asked("run-00000001")); err != nil || r.StoppedBy != harnesses.Done {
		t.Errorf("the next question = %+v, %v; want its answer", r, err)
	}
}

// What an upstream says of a request may repeat a part of it, and the harness hands it on: the breaker
// that opens logs that the harness failed, and the run keeps the words (ADR-012 decision 10).
func TestTheLogHoldsNoWordOfTheUpstream(t *testing.T) {
	var log logged
	s := newSite(t, "all", map[string]any{"guard": map[string]any{"breakAfter": int64(1), "rest": "10m"}}, nil, kerneltest.WithConfig(func(c *kernel.Config) {
		c.LogHandler = slog.NewTextHandler(&log, nil)
	}))
	s.harness(defaultHarness, func(context.Context, *harnesses.Request, harnesses.Sink) error {
		return errors.New("the upstream failed, status 500: cannot parse THE-PROMPT-TEXT")
	})
	r, err := s.reg.Dispatch(s.as("acme"), asked("run-00000001"))
	if err != nil || !strings.Contains(r.Failure, "THE-PROMPT-TEXT") {
		t.Fatalf("Dispatch = %+v, %v; want the run failed with what the harness said", r, err)
	}
	if text := log.String(); !strings.Contains(text, "the breaker of a row opened") || strings.Contains(text, "THE-PROMPT-TEXT") {
		t.Errorf("the log is %s", text)
	}
}

// logged is a log that several goroutines write.
type logged struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logged) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logged) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// Whoever follows a run leaves nothing behind in the process, also of a run that had ended before, of one
// that is not there, and where he goes away first.
func TestFollowingLeavesNothing(t *testing.T) {
	s := newSite(t, "all", nil, nil)
	s.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		return answers(req, out, "because")
	})
	none := func(*harnesses.Written) error { return nil }
	for i := range 5 {
		task := asked(fmt.Sprint("run-3000000", i))
		if _, err := s.reg.Dispatch(s.as("acme"), task); err != nil {
			t.Fatal(err)
		}
		if _, err := s.reg.Follow(s.as("acme"), task.Run, 0, none); err != nil {
			t.Fatal(err)
		}
	}
	within, cancel := context.WithTimeout(s.as("acme"), 50*time.Millisecond)
	defer cancel()
	if _, err := s.reg.Follow(within, "run-of-nobody", 0, none); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Follow of a run that is not there = %v", err)
	}
	if n := reflect.ValueOf(s.reg).Field(0).Elem().FieldByName("change").Len(); n != 0 {
		t.Errorf("the row still waits for the changes of %d runs", n)
	}
}

// Two runs that wait for the same breaker start together when its rest is over. One is the trial, and the
// other waits again before anything is taken or counted for it.
func TestTwoRunsAfterARest(t *testing.T) {
	s := newSite(t, "all", map[string]any{"guard": map[string]any{"breakAfter": int64(2), "rest": "10m"}}, nil)
	s.harness(defaultHarness, func(context.Context, *harnesses.Request, harnesses.Sink) error {
		return errors.New("the far end does not answer")
	})
	for i := range 2 {
		if r, err := s.reg.Dispatch(s.as("acme"), asked(fmt.Sprintf("run-1000000%d", i))); err != nil || r.StoppedBy != harnesses.Failed {
			t.Fatalf("the run %d = %+v, %v; want it failed", i, r, err)
		}
	}
	// What each run asks behind its slot and its budget: the first one stays there until the other is
	// there too or was told to wait.
	var came atomic.Int64
	both := make(chan struct{})
	once := sync.OnceFunc(func() { close(both) })
	kerneltest.Mount(s.Root, kernel.Define(kernel.Plugin{ID: "test/tool", Inject: []kernel.Dep{kernel.Need(tools.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return tools.Key.Of(c).Register(c, "look", tools.Options{Pillars: []string{"incident"}}, lookedAt(func(ctx context.Context) {
			if h, _ := tenants.FromContext(ctx); h.Tenant() == "" { // the registration
				return
			}
			if came.Add(1) == 2 {
				once()
			}
			<-both
		}))
	}}))
	s.clk.Advance(11 * time.Minute)
	waits := make(chan *harnesses.Wait, 2)
	for _, run := range []string{"run-00000001", "run-00000002"} {
		go func() {
			_, err := s.reg.Dispatch(s.as("acme"), asked(run))
			var w *harnesses.Wait
			if errors.As(err, &w) {
				once()
			}
			waits <- w
		}()
	}
	a, b := <-waits, <-waits
	if w := cmp.Or(a, b); w == nil || a != nil && b != nil || w.Why != harnesses.Resting || w.After <= 0 || w.After > 10*time.Minute {
		t.Errorf("the two runs wait for %+v and %+v; want one of them, for the breaker", a, b)
	}
	if n := came.Load(); n != 1 {
		t.Errorf("%d runs took a slot and the budget, want the trial alone", n)
	}
	if got := s.held("acme", `SELECT concat_ws(' ', state, attempt) FROM run WHERE id LIKE 'run-0%'`); !slices.Equal(got, []string{"ended 1"}) {
		t.Errorf("the attempts of the two are %q, want one", got)
	}
}

// lookedAt is a read tool that calls f before it says what it is.
type lookedAt func(context.Context)

func (f lookedAt) Describe(ctx context.Context) (*tools.ToolSpec, error) {
	f(ctx)
	s, err := tool("").Describe(ctx)
	s.Prerequisites = []string{"a look"} // of a tenant: Specs asks for it
	return s, err
}

func (lookedAt) Invoke(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) {
	return &tools.InvokeResult{}, nil
}

// A slow reading of a tool leaves time for the last request of the wrap-up: the tools are asked before
// the models open, so the clock of the run does not start until the tools have answered.
func TestTheWrapUpHasTimeOfItsOwn(t *testing.T) {
	s := newSite(t, "all", nil, nil)
	s.Tenants.Put(tenants.Record{ID: "acme", Status: tenants.StatusActive},
		tenants.Limits{Version: 2, RunBudgets: map[string]tenants.RunBudget{"": {Deadline: 2 * time.Second, WrapUp: 500 * time.Millisecond}}})
	kerneltest.Mount(s.Root, kernel.Define(kernel.Plugin{ID: "test/tool", Inject: []kernel.Dep{kernel.Need(tools.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return tools.Key.Of(c).Register(c, "look", tools.Options{Pillars: []string{"incident"}}, lookedAt(func(ctx context.Context) {
			if h, _ := tenants.FromContext(ctx); h.Tenant() == "" { // the registration
				return
			}
			time.Sleep(700 * time.Millisecond) // the reading of Specs
		}))
	}}))
	s.Models.Answer(func(_ context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		return out.Send(&llmproviders.Chunk{Model: r.Model, Text: "because", Finish: llmproviders.FinishStop, Usage: &llmproviders.Usage{InputTokens: 10, OutputTokens: 5}})
	})
	s.harness(defaultHarness, func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
		if ends, ok := ctx.Deadline(); ok { // the harness reaches its wrap-up
			if wait := time.Until(ends) - req.Budget.WrapUp; wait > 0 {
				timer := time.NewTimer(wait)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		if err := req.Model.Stream(ctx, llm.Standard, &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "why"}}}, &llmproviders.Collector{}); err != nil {
			return err
		}
		return answers(req, out, "because")
	})
	r, err := s.reg.Dispatch(s.as("acme"), asked("run-00000001"))
	if err != nil || r.Answer == nil {
		t.Fatalf("Dispatch = %+v, %v; want an answer", r, err)
	}
}

// A harness whose places are all held by runs that did not return is not asked, and nor is one that is
// leaving: what waits for it has no attempt, and nothing of the budget.
func TestAHarnessWithNoPlaceLeft(t *testing.T) {
	const places = 8
	s := newHanging(t, places+1) // the runs that hang, and the one that is answered
	in, leave := context.WithCancel(s.as("acme"))
	defer leave()
	ends := make(chan *harnesses.Result, places)
	for i := range places {
		s.hangs(in, i, ends)
		s.api.leases.Advance(2 * limiterfake.Term)
		s.api.leases.Held("acme", "agent-runs/slots") // the slots of a process that renews nothing are free
	}
	leave()
	for range places {
		if r := <-ends; r == nil || r.StoppedBy != harnesses.Cancelled {
			t.Fatalf("a run whose harness hangs = %+v, want it cancelled", r)
		}
	}
	s.waits(harnesses.Busy)
	close(s.release)
	var rec *harnesses.Record
	for end := time.Now().Add(20 * time.Second); (rec == nil || rec.Result.StoppedBy == "") && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		s.jobs.Advance(time.Minute)
		_, err := s.jobs.RunDue(s.Context())
		if err == nil {
			rec, err = s.reg.Get(s.as("acme"), "run-00000001")
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if rec == nil || rec.Result.StoppedBy != harnesses.Done || rec.Attempt != 1 {
		t.Errorf("with the places free the run is %+v, want its answer at the first attempt", rec)
	}
}

func TestAHarnessThatIsLeaving(t *testing.T) {
	s := newHanging(t, 2)
	ends, left := make(chan *harnesses.Result, 1), make(chan error, 1)
	s.hangs(s.as("acme"), 0, ends)
	go func() { left <- s.row.Dispose(s.Context()) }()
	for st := kernel.Active; st == kernel.Active; time.Sleep(time.Millisecond) {
		var err error
		if st, err = s.row.State(s.Context()); err != nil {
			t.Fatal(err)
		}
	}
	s.waits(harnesses.NoHarness)
	close(s.release)
	<-ends
	if err := <-left; err != nil {
		t.Error(err)
	}
}

// hanging is a process whose harness does not return from a run with the question "hang" before release
// is closed, beside one of the api role.
type hanging struct {
	*site
	api              *site
	row              *kernel.Fiber
	entered, release chan struct{}
}

func newHanging(t *testing.T, budget int64) *hanging {
	s := &hanging{site: newSite(t, "all", nil, nil), entered: make(chan struct{}), release: make(chan struct{})}
	s.api = newSite(t, "api", nil, s.site)
	s.Models.Budget("acme", budget) // runs
	s.row = s.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		if req.Task.Question == "hang" {
			s.entered <- struct{}{}
			<-s.release
		}
		return answers(req, out, "because")
	})
	return s
}

// hangs starts a run that hangs, and gives its result to ends.
func (s *hanging) hangs(ctx context.Context, i int, ends chan<- *harnesses.Result) {
	task := asked(fmt.Sprintf("run-2000000%d", i))
	task.Question = "hang"
	go func() { r, _ := s.reg.Dispatch(ctx, task); ends <- r }()
	<-s.entered
}

// waits hands a run to its job, which works it each second for half a minute, and wants it to wait.
func (s *hanging) waits(why harnesses.Reason) {
	s.Helper()
	const run = "run-00000001"
	if _, err := s.api.reg.Dispatch(s.api.as("acme"), asked(run)); err != nil {
		s.Fatal(err)
	}
	for range 30 {
		s.clk.Advance(time.Second)
		s.jobs.Advance(time.Second)
		if _, err := s.jobs.RunDue(s.Context()); err != nil {
			s.Fatal(err)
		}
	}
	if rec, err := s.reg.Get(s.as("acme"), run); err != nil || rec.Attempt != 0 || rec.Result.StoppedBy != "" || !strings.Contains(rec.Waits, string(why)) {
		s.Errorf("the run of a job is %+v, %v; want it to wait with no attempt: %s", rec, err, why)
	}
	var w *harnesses.Wait
	if _, err := s.reg.Dispatch(s.as("acme"), asked("run-00000002")); !errors.As(err, &w) || w.Why != why || w.After < time.Minute {
		s.Errorf("Dispatch = %v, want a wait of a minute: %s", err, why)
	}
}

// A Dispatch of the api role that meets the end of the run in the worker role leaves it ended.
func TestADispatchThatMeetsTheEnd(t *testing.T) {
	api := newSite(t, "api", nil, nil)
	worker := newSite(t, "worker", nil, api)
	worker.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		return answers(req, out, "because")
	})
	for i := range 20 {
		task := asked(fmt.Sprintf("run-%08d", i))
		if _, err := api.reg.Dispatch(api.as("acme"), task); err != nil {
			t.Fatal(err)
		}
		over, stopped := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(stopped)
			for {
				select {
				case <-over:
					return
				default:
				}
				if _, err := api.reg.Dispatch(api.as("acme"), task); err != nil {
					t.Error(err)
					return
				}
			}
		}()
		r, err := worker.reg.Dispatch(worker.as("acme"), task)
		close(over)
		<-stopped
		if err != nil || r.StoppedBy != harnesses.Done {
			t.Fatalf("the run in the worker = %+v, %v", r, err)
		}
		if rec, err := api.reg.Get(api.as("acme"), task.Run); err != nil || rec.Result.StoppedBy != harnesses.Done {
			t.Fatalf("the run %d that has ended is %+v, %v", i, rec, err)
		}
	}
}

// A tenant selects only what an operator lets tenants select.
func TestATenantSelectsWhatItMay(t *testing.T) {
	s := newSite(t, "all", map[string]any{"tenantSelectable": []any{"theirs"}}, nil)
	for _, name := range []string{defaultHarness, "theirs", "ours"} {
		s.harness(name, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
			return answers(req, out, name)
		})
	}
	for i, c := range [][2]string{{"theirs", "theirs"}, {"ours", defaultHarness}} {
		s.Tenants.Config("agent-runs", "acme", `{"harnessFor": {"incident": "`+c[0]+`"}}`)
		if r, err := s.reg.Dispatch(s.as("acme"), asked(fmt.Sprintf("run-0000000%d", i))); err != nil || r.Harness != c[1] {
			t.Errorf("with %s selected the run is %+v, %v; want %s", c[0], r, err, c[1])
		}
	}
}

// offers is a dispatcher of tools that offers what a test says.
type offers struct {
	tools.Registry
	specs func() []tools.ToolSpec
}

func (o offers) Specs(context.Context, tools.Run) ([]tools.ToolSpec, error) { return o.specs(), nil }

// over mounts the row of s once more, over a dispatcher of tools that offers specs, with the harness run.
func (s *site) over(specs func() []tools.ToolSpec, run func(context.Context, *harnesses.Request, harnesses.Sink) error) {
	s.Helper()
	if err := errors.Join(s.fiber.Dispose(s.Context()), s.Root.Settle(s.Context())); err != nil { // one row has the kind of the job
		s.Fatal(err)
	}
	within := s.Root.Context().Isolate(tools.Key).Isolate(harnesses.Key)
	for _, p := range []kernel.Plugin{kernel.Define(kernel.Plugin{ID: "test/offers", Provides: []kernel.AnyKey{tools.Key}, Apply: func(c *kernel.Context, _ any) error {
		return tools.Key.Provide(c, tools.Registry(offers{specs: specs}))
	}}),
		agentruns.Plugin, kernel.Define(kernel.Plugin{ID: "test/loop", Inject: []kernel.Dep{kernel.Need(harnesses.Key)}, Apply: func(c *kernel.Context, _ any) error {
			s.reg = harnesses.Key.Of(c)
			return s.reg.Register(c, defaultHarness, loop{run})
		}})} {
		if err := within.Plugin(p, nil).Await(s.Context()); err != nil {
			s.Fatal(err)
		}
	}
}

// A process that hangs between the read of a run and the start of its attempt starts none once another
// process has had the run.
func TestAnAttemptThatStartsLate(t *testing.T) {
	one := newSite(t, "all", nil, nil)
	two := newSite(t, "all", nil, one)
	fails := true
	two.harness(defaultHarness, func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		if fails {
			return errors.New("the far end does not answer")
		}
		return answers(req, out, "because")
	})
	task := asked("run-00000001")
	dispatch := func(want harnesses.StoppedBy) {
		t.Helper()
		if r, err := two.reg.Dispatch(two.as("acme"), task); err != nil || r.StoppedBy != want {
			t.Fatalf("the run in the second process = %+v, %v; want %s", r, err, want)
		}
	}
	dispatch(harnesses.Failed)         // so that there is a run to read
	one.over(func() []tools.ToolSpec { // which is asked for behind the read
		fails = false
		two.leases.Advance(2 * limiterfake.Term)
		dispatch(harnesses.Done)
		return nil
	}, func(context.Context, *harnesses.Request, harnesses.Sink) error {
		t.Error("the late attempt asked the harness")
		return nil
	})
	if r, err := one.reg.Dispatch(one.as("acme"), task); !errors.Is(err, harnesses.ErrEnded) {
		t.Errorf("the late attempt = %+v, %v; want ErrEnded", r, err)
	}
	if rec, err := two.reg.Get(two.as("acme"), task.Run); err != nil || rec.Result.StoppedBy != harnesses.Done || rec.Attempt != 2 {
		t.Errorf("behind it the run is %+v, %v; want the answer of the second attempt", rec, err)
	}
}

// A run starts again since its tools read, and the row looks before it does so.
func TestNoRunThatWritesStartsAgain(t *testing.T) {
	s := newSite(t, "all", nil, nil)
	var made atomic.Int64
	s.over(func() []tools.ToolSpec { return []tools.ToolSpec{{Name: "drop", Effects: tools.Write}} }, func(context.Context, *harnesses.Request, harnesses.Sink) error { // which no real dispatcher offers
		made.Add(1)
		return errors.New("the far end does not answer")
	})
	task := asked("run-00000001")
	for i := range 2 {
		r, err := s.reg.Dispatch(s.as("acme"), task)
		if err != nil || r.StoppedBy != harnesses.Failed {
			t.Fatalf("the attempt %d = %+v, %v; want it failed", i+1, r, err)
		}
		if i == 1 && !strings.Contains(r.Failure, "read") {
			t.Errorf("the second attempt says %q, want that a tool does more than read", r.Failure)
		}
	}
	if n := made.Load(); n != 1 {
		t.Errorf("the harness ran %d times, want once", n)
	}
}
