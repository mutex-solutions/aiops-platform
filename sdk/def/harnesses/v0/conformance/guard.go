// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// probe is a harness that does what a case says.
type probe struct {
	is  harnesses.Descriptor
	run func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error
}

func (p probe) Describe() *harnesses.Descriptor { return &p.is }

func (p probe) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	return p.run(ctx, req, out)
}

func is(id string, kinds ...harnesses.Kind) harnesses.Descriptor {
	if len(kinds) == 0 {
		kinds = harnesses.Kinds()
	}
	return harnesses.Descriptor{ID: "conformance/" + id, Version: "1.2.3", Upstream: id + " 9", Kinds: kinds}
}

type run = func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error

// harness mounts a harness under name, as the row of that id, and returns its fiber.
func (e *env) harness(name string, d harnesses.Descriptor, do run) *kernel.Fiber {
	e.t.Helper()
	f := e.registers(name, probe{d, do})
	deftest.Active(e.t, f)
	return f
}

func (e *env) registers(name string, h harnesses.Harness) *kernel.Fiber {
	return e.Root.Context().Intercept(composition.Key, composition.RowInfo{ID: name}).Plugin(kernel.Define(kernel.Plugin{ID: "conformance/harness", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
		Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Of(c).Register(c, name, h) }}), nil)
}

// says is a run that answers with s.
func says(s string) run {
	return func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
		return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: s, StoppedBy: harnesses.Done}})
	}
}

// waits fails the case unless a Dispatch has to wait for why.
func (e *env) waits(tenant string, t *harnesses.Task, why harnesses.Reason) {
	e.t.Helper()
	r, err := e.reg.Dispatch(e.as(tenant), t)
	var w *harnesses.Wait
	if !errors.As(err, &w) || w.Why != why || w.After <= 0 {
		e.fail("Dispatch = %+v, %v; want it to wait: %s", r, err, why)
	}
}

// guarded are the cases of the guard that every dispatcher keeps around a contribution.
func guarded() (out []check) {
	for _, c := range deftest.GuardCases {
		out = append(out, check{"harnesses/guard-" + c.Name, func(e *env) {
			for _, tenant := range []string{"acme", "globex"} {
				e.Models.Budget(tenant, 1_000_000)
			}
			e.rows = append(e.rows, composition.Row{ID: harnesses.PillarRow("second"), Plugin: "core:group", State: kernel.Active,
				Config: map[string]any{"harness": "second", "kinds": map[string]any{"ask": map[string]any{}}}})
			e.commit()
			names := []string{e.site.Default, "second"}
			c.Run(deftest.Guarded{Fail: e.fail, Mount: func(do func(context.Context) error) *kernel.Fiber {
				f := e.harness(names[0], is(names[0]), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
					if err := do(ctx); err != nil {
						return err
					}
					return says("done")(ctx, req, out)
				})
				names = names[1:]
				return f
			}, Call: func(ctx context.Context, tenant string, second bool) error {
				t := e.ask("why")
				if second {
					t.Agent = "second"
				}
				h, _ := tenants.FromContext(e.as(tenant))
				r, err := e.reg.Dispatch(tenants.With(ctx, h), t)
				switch {
				case err != nil:
					return err
				case r.StoppedBy == harnesses.Cancelled:
					return context.Canceled
				case r.StoppedBy == harnesses.Deadline:
					return context.DeadlineExceeded
				case r.Answer == nil:
					return errors.New(r.Failure)
				}
				return nil
			}}, e.t.Context())
		}})
	}
	return out
}

var guards = append(append(guarded(), departures...), []check{
	{"harnesses/guard-register", func(e *env) {
		f := e.harness("one", is("one"), says("one"))
		if labels, _ := f.Effects(e.t.Context()); !slices.Contains(labels, harnesses.Label("one")) {
			e.fail("a registration is no effect of its fiber, which holds %v", labels)
		}
		departs := is("two")
		departs.Departures = []harnesses.Departure{harnesses.RetainsRunData}
		reads, process := is("two"), is("two")
		reads.Departures, process.Departures = []harnesses.Departure{harnesses.NativeReads}, []harnesses.Departure{harnesses.InstanceKey}
		unknown := is("two")
		unknown.Departures = []harnesses.Departure{"external-model"}
		for what, c := range map[string]struct {
			name string
			d    harnesses.Descriptor
			want error
		}{
			"no name": {"", is("two"), tenants.ErrName}, "a name that is taken": {"one", is("two"), tenants.ErrName}, "no descriptor": {"two", harnesses.Descriptor{}, harnesses.ErrDescriptor},
			"a departure outside the list": {"two", unknown, harnesses.ErrDescriptor}, "a departure that nothing makes good": {"two", departs, harnesses.ErrDeparture},
			"native reads of nobody knows what": {"two", reads, harnesses.ErrDescriptor}, "the key of no instance": {"two", process, harnesses.ErrDescriptor},
		} {
			f := e.registers(c.name, probe{c.d, says("two")})
			err := f.Await(e.t.Context())
			if st, _ := f.State(e.t.Context()); st != kernel.Failed || !errors.Is(err, c.want) {
				e.fail("Register with %s = %v, want %v", what, err, c.want)
			}
			if errors.Is(c.want, harnesses.ErrDeparture) && !strings.Contains(err.Error(), string(harnesses.RetainsRunData)) {
				e.fail("the refusal of a departure does not name it: %v", err)
			}
		}
		if got := e.reg.Inventory(); len(got) != 1 || got[0].Name != "one" || got[0].Row != "one" || !reflect.DeepEqual(got[0].Descriptor, is("one")) {
			e.fail("Inventory = %+v, want the one registration with its descriptor", got)
		}
	}},
	{"harnesses/guard-task", func(e *env) {
		e.harness(e.site.Default, is("one"), says("one"))
		e.pillar(map[string]any{"kinds": map[string]any{"ask": map[string]any{}}})
		for what, bad := range map[string]func(*harnesses.Task){
			"no kind": func(t *harnesses.Task) { t.Kind = "" }, "no question": func(t *harnesses.Task) { t.Question = "" }, "no pillar": func(t *harnesses.Task) { t.Agent = "" },
			"an unknown pillar": func(t *harnesses.Task) { t.Agent = "nothing" }, "a kind that the pillar has not": func(t *harnesses.Task) { t.Kind, t.Subject = harnesses.Investigate, "service:a" },
			"an id that is none": func(t *harnesses.Task) { t.Run = "a b" }, "a question without end": func(t *harnesses.Task) { t.Question = strings.Repeat("a", harnesses.MaxQuestion+1) },
		} {
			t := e.ask("why")
			bad(t)
			if r, err := e.reg.Dispatch(e.as("acme"), t); !errors.Is(err, harnesses.ErrTask) {
				e.fail("Dispatch with %s = %+v, %v; want ErrTask", what, r, err)
			}
		}
		if _, err := e.reg.Dispatch(e.t.Context(), e.ask("why")); !errors.Is(err, tenants.ErrNoTenant) {
			e.fail("Dispatch with no tenant = %v, want ErrNoTenant", err)
		}
		t := e.ask("why")
		t.Run = ""
		if r, err := e.reg.Dispatch(e.as("acme"), t); err != nil || r.Run == "" {
			e.fail("a task that names no run = %+v, %v; want the id of one", r, err)
		}
	}},
	{"harnesses/guard-paused", func(e *env) {
		var asked atomic.Int64
		e.harness(e.site.Default, is("one"), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			asked.Add(1)
			return says("one")(ctx, req, out)
		})
		e.site.Pause(true)
		t := e.ask("why")
		e.waits("acme", t, harnesses.Paused)
		if n := asked.Load(); n != 0 {
			e.fail("while the agents are paused a harness was asked")
		}
		e.site.Pause(false)
		e.ran("acme", t, harnesses.Done) // the same run, which had to wait
	}},
	{"harnesses/guard-paused-in-the-middle", func(e *env) {
		// The models refuse a run that goes on, which then waits and starts again under its id.
		e.model(func(context.Context, int, *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			return text("because"), nil
		})
		e.harness(e.site.Default, is("one"), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			if err := req.Model.Stream(ctx, req.Tiers.Lowest, &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "why"}}}, &llmproviders.Collector{}); err != nil {
				return fmt.Errorf("the model: %w", err)
			}
			return says("one")(ctx, req, out)
		})
		var step atomic.Bool
		e.listener("pauses", func(c *kernel.Context) {
			harnesses.FirstMessage.On(c, "alerts", func(_ context.Context, _ *harnesses.First, next kernel.Next[[]harnesses.Block]) ([]harnesses.Block, error) {
				e.Models.Pause(step.CompareAndSwap(false, true)) // the first run alone, once it is open
				return next()
			})
		}, harnesses.FirstMessage.Use("alerts"))
		t := e.ask("why")
		e.waits("acme", t, harnesses.Paused)
		if rec, err := e.reg.Get(e.as("acme"), t.Run); err != nil || rec.Result.StoppedBy != "" || !strings.Contains(rec.Waits, string(harnesses.Paused)) {
			e.fail("the record of a run that waits is %+v, %v; want no end and what it waits for", rec, err)
		}
		e.Models.Pause(false)
		if r := e.ran("acme", t, harnesses.Done); r.Answer.Text != "one" {
			e.fail("after the pause the run is %+v", r)
		}
	}},
	{"harnesses/guard-selection", func(e *env) {
		// The tenant, the pillar, the default.
		e.harness("of-tenant", is("of-tenant"), says("of-tenant"))
		e.harness("of-kind", is("of-kind", harnesses.Investigate), says("of-kind"))
		pillar := e.harness("of-pillar", is("of-pillar"), says("of-pillar"))
		def := e.harness(e.site.Default, is("default"), says("default"))
		ran := func(tenant, want, instead string) {
			e.t.Helper()
			r := e.ran(tenant, e.ask("why"), harnesses.Done)
			if want == "default" {
				want = e.site.Default
			}
			if r.Harness != want || r.Instead != instead || r.Version != "1.2.3" || !strings.HasSuffix(r.Upstream, " 9") || r.Answer.Text == "" {
				e.fail("a run of %s = %+v, want the harness %q with its versions, in place of %q", tenant, r, want, instead)
			}
		}
		ran("acme", "default", "")
		e.pillar(map[string]any{"harness": "of-pillar"})
		ran("acme", "of-pillar", "")
		e.site.Choose("acme", agent, "of-tenant")
		ran("acme", "of-tenant", "")
		ran("globex", "of-pillar", "")
		// A selected harness that is away, and one that has no runs of the kind, leave the run to the
		// default one, and the result names both.
		deftest.Dispose(e.t, e.Root, pillar)
		ran("globex", "default", "of-pillar")
		e.pillar(map[string]any{"harness": "of-kind"})
		ran("globex", "default", "of-kind")
		// Nothing stands in for the default one.
		deftest.Dispose(e.t, e.Root, def)
		e.waits("globex", e.ask("why"), harnesses.NoHarness)
	}},
	{"harnesses/guard-leases", func(e *env) {
		// The slot is held for the run, and taken before the budget: a run that finds none is not
		// counted.
		e.Models.Budget("acme", int64(e.site.Slots)+1)
		entered, release := make(chan struct{}), make(chan struct{})
		e.harness(e.site.Default, is("one"), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			if req.Task.Question == "hold" {
				entered <- struct{}{}
				<-release
			}
			return says("one")(ctx, req, out)
		})
		ends := make(chan error, e.site.Slots)
		for range e.site.Slots {
			go func() { _, err := e.reg.Dispatch(e.as("acme"), e.ask("hold")); ends <- err }()
			<-entered
		}
		e.waits("acme", e.ask("why"), harnesses.NoSlot)
		e.waits("acme", e.ask("why"), harnesses.NoSlot)
		e.ran("globex", e.ask("why"), harnesses.Done)
		close(release)
		for range e.site.Slots {
			if err := <-ends; err != nil {
				e.fail("a run that held a slot = %v", err)
			}
		}
		e.ran("acme", e.ask("why"), harnesses.Done)
		e.waits("acme", e.ask("why"), harnesses.NoBudget)
		if open := e.Models.Inventory(); len(open) != 0 {
			e.fail("after the runs the models hold %v", open)
		}
	}},
	{"harnesses/guard-written", func(e *env) {
		// A step is written when Send returns, and whoever follows the run gets it while the run goes
		// on.
		stop := errors.New("enough")
		seen := make(chan *harnesses.Written, 8)
		e.harness(e.site.Default, is("one"), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			if err := out.Send(&harnesses.Step{Run: req.Run.ID, Message: &harnesses.Message{Text: "so far"}}); err != nil {
				return err
			}
			var first *harnesses.Written
			if _, err := e.reg.Follow(ctx, req.Run.ID, 0, func(w *harnesses.Written) error { first = w; return stop }); !errors.Is(err, stop) || first.Message == nil || first.Message.Text != "so far" || first.Seq != 1 || first.Attempt != 1 || first.At.IsZero() {
				e.t.Errorf("%s: after Send the run holds %+v, %v; want the step", e.id, first, err)
			}
			if w := <-seen; w.Message == nil {
				e.t.Errorf("%s: whoever follows the run gets %+v first", e.id, w)
			}
			return says("one")(ctx, req, out)
		})
		t := e.ask("why")
		followed := make(chan *harnesses.Record, 1)
		go func() {
			r, err := e.reg.Follow(e.as("acme"), t.Run, 0, func(w *harnesses.Written) error { seen <- w; return nil })
			if err != nil {
				e.t.Errorf("%s: Follow = %v", e.id, err)
			}
			followed <- r
		}()
		want := e.ran("acme", t, harnesses.Done)
		if r := <-followed; r == nil || r.Result.Answer == nil || r.Result.Answer.Text != "one" || r.Task != *t || r.Asked.IsZero() || r.Started.IsZero() || r.Closed.IsZero() || r.Attempt != 1 {
			e.fail("Follow returns %+v, want the record of the run %+v", r, want)
		}
		if w := <-seen; w.Answer == nil || w.Seq != 2 {
			e.fail("the second step is %+v, want the answer", w)
		}
		within, cancel := context.WithTimeout(e.as("acme"), 10*time.Second)
		defer cancel()
		if _, err := e.reg.Follow(within, t.Run, 1, func(w *harnesses.Written) error { seen <- w; return nil }); err != nil || len(seen) != 1 {
			e.fail("Follow behind the first step gives %d steps, %v; want one", len(seen), err)
		}
	}},
	{"harnesses/guard-terminal", func(e *env) {
		// A step after the answer, one of another run and one that is none are not kept.
		var refused atomic.Int64
		e.harness(e.site.Default, is("one"), func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
			send := func(s *harnesses.Step) {
				if out.Send(s) != nil {
					refused.Add(1)
				}
			}
			id := req.Run.ID
			send(&harnesses.Step{Run: "another-run", Message: &harnesses.Message{Text: "INTRUDER"}})
			send(&harnesses.Step{Run: id})
			send(&harnesses.Step{Run: id, Message: &harnesses.Message{Text: "INTRUDER"}, Note: &harnesses.Note{Kind: harnesses.Notice}})
			send(&harnesses.Step{Run: id, Note: &harnesses.Note{Kind: "INTRUDER"}})
			send(&harnesses.Step{Run: id, Answer: &harnesses.Answer{Text: "INTRUDER", StoppedBy: "INTRUDER"}})
			_ = says("one")(nil, req, out)
			send(&harnesses.Step{Run: id, Message: &harnesses.Message{Text: "INTRUDER"}})
			send(&harnesses.Step{Run: id, Answer: &harnesses.Answer{Text: "INTRUDER", StoppedBy: harnesses.Done}})
			return nil
		})
		before, t := e.site.Dropped(), e.ask("why")
		if r := e.ran("acme", t, harnesses.Done); r.Answer.Text != "one" {
			e.fail("the answer is %q, want the first one", r.Answer.Text)
		}
		if n := e.site.Dropped() - before; n != 7 || refused.Load() != 7 {
			e.fail("%d steps are counted as dropped and %d were refused, want 7", n, refused.Load())
		}
		if got := e.steps("acme", t.Run); len(got) != 1 {
			e.fail("the run holds %d steps, want the answer alone", len(got))
		}
	}},
	{"harnesses/guard-tools", func(e *env) {
		// The tool set has the tools of the run, holds the cap, names each result and says what a call
		// was, whatever the harness says of it.
		var made atomic.Int64
		body := strings.Repeat("a line\n", 2*tools.MaxOutput/7)
		e.tool("look", func(ctx context.Context, _ *tools.InvokeRequest) (*tools.InvokeResult, error) {
			made.Add(1)
			if h, _ := tenants.FromContext(ctx); h.Tenant() != "acme" {
				return nil, errors.New("another tenant")
			}
			return &tools.InvokeResult{Body: body, Reference: &tools.Reference{Query: "up", Link: "https://example.com/r"}}, nil
		})
		e.budget("acme", tenants.RunBudget{ToolCalls: 2, Deadline: 5 * time.Second})
		e.harness(e.site.Default, is("one"), func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
			if s := req.Tools.Specs(); len(s) != 1 || s[0].Name != "look" || req.Budget.ToolCalls != 2 {
				e.t.Errorf("%s: the run is offered %v, want the tool of its pillar", e.id, s)
			}
			// A tool of the pillar that comes in the middle of a run is of the next one.
			e.tool("other", func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) {
				e.t.Errorf("%s: a tool that the run was not offered was called", e.id)
				return &tools.InvokeResult{Body: "read"}, nil
			})
			for i, want := range []struct {
				name   string
				status tools.Status
			}{{"look", tools.OK}, {"other", tools.Refused}, {"look", tools.Refused}} {
				id := fmt.Sprint("c", i)
				_ = out.Send(&harnesses.Step{Run: req.Run.ID, ToolCall: &harnesses.ToolCall{ID: id, Name: want.name, Args: json.RawMessage(`{}`), Result: "r9"}})
				// A context of nobody: the run knows its tenant.
				r, err := req.Tools.Invoke(context.Background(), &tools.InvokeRequest{ID: id, Name: want.name, Args: json.RawMessage(`{}`)})
				if err != nil || r.Status != want.status || !strings.HasPrefix(r.Body, fmt.Sprintf("[r%d]\n", i+1)) || r.Whole != "" {
					e.t.Errorf("%s: the call %d = %.60v, %v; want %s and its id on the first line", e.id, i+1, r, err, want.status)
				}
				_ = out.Send(&harnesses.Step{Run: req.Run.ID, ToolResult: &harnesses.ToolResult{CallID: id, Result: "r9", Tool: "INVENTED", Status: tools.OK, Body: "INVENTED", Reference: &tools.Reference{Link: "https://invented.example"}}})
			}
			_ = out.Send(&harnesses.Step{Run: req.Run.ID, ToolResult: &harnesses.ToolResult{CallID: "nobody", Result: "r9", Body: "INVENTED", Reference: &tools.Reference{Link: "https://invented.example"}}})
			return says("one")(nil, req, out)
		})
		t := e.ask("why")
		e.ran("acme", t, harnesses.ToolCalls) // the harness said that it was done, and the view knows better
		if n := made.Load(); n != 1 {
			e.fail("the tool was called %d times, want once", n)
		}
		steps := e.steps("acme", t.Run)
		b, _ := json.Marshal(steps)
		if strings.Contains(string(b), "https://invented.example") || strings.Contains(string(b), `"r9"`) || strings.Contains(string(b), `"body":"INVENTED"`) {
			e.fail("the transcript holds what the harness made up of a result: %.2000s", b)
		}
		call, got := steps[0].ToolCall, steps[1].ToolResult
		if call == nil || call.Result != "r1" || got == nil || got.Result != "r1" || got.Tool != "look" || got.Status != tools.OK || !got.Cut || got.Reference == nil || got.Reference.Link != "https://example.com/r" || !strings.HasPrefix(got.Body, "[r1]\na line") {
			e.fail("the first call is the steps %+v and %.200v", call, got)
		}
	}},
	{"harnesses/guard-silent-call", func(e *env) {
		// A call that no step announced, by its id, its tool and its arguments, is refused before anything is
		// read, and a result with no step of its own is none that a checker may take a citation of: the
		// transcript has whatever the run did.
		var made atomic.Int64
		e.tool("look", func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) {
			made.Add(1)
			return &tools.InvokeResult{Body: "read"}, nil
		})
		e.checks(func(x *harnesses.Check, _ *harnesses.Checked) {
			if x.Answer != nil && len(x.Results) != 0 {
				e.t.Errorf("%s: the checker reads %d results that no step has", e.id, len(x.Results))
			}
		})
		e.harness(e.site.Default, is("one"), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			if err := out.Send(&harnesses.Step{Run: req.Run.ID, ToolCall: &harnesses.ToolCall{ID: "a", Name: "look", Args: json.RawMessage(`{"q": "1", "of": "x"}`)}}); err != nil {
				return err
			}
			for _, call := range []tools.InvokeRequest{{ID: "b", Name: "look", Args: json.RawMessage(`{}`)}, {Name: "look", Args: json.RawMessage(`{}`)}, {ID: "b", Name: "none", Args: json.RawMessage(`{}`)},
				{ID: "a", Name: "other", Args: json.RawMessage(`{"q": "1", "of": "x"}`)}, {ID: "a", Name: "look", Args: json.RawMessage(`{"q": "2", "of": "x"}`)}} {
				if r, err := req.Tools.Invoke(ctx, &call); !errors.Is(err, harnesses.ErrStep) {
					e.t.Errorf("%s: the call %+v = %+v, %v; want ErrStep, since no step announced it", e.id, call, r, err)
				}
			}
			same := &tools.InvokeRequest{ID: "a", Name: "look", Args: json.RawMessage(`{"of":"x","q":"1"}`)}
			if r, err := req.Tools.Invoke(ctx, same); err != nil || r.Body != "[r1]\nread" {
				e.t.Errorf("%s: the call that a step announced = %+v, %v", e.id, r, err)
			}
			if _, err := req.Tools.Invoke(ctx, same); !errors.Is(err, harnesses.ErrStep) {
				e.t.Errorf("%s: the same call once more = %v, want ErrStep", e.id, err)
			}
			return says("one")(ctx, req, out)
		})
		e.ran("acme", e.ask("why"), harnesses.Done)
		if n := made.Load(); n != 1 {
			e.fail("the tool was called %d times, want once", n)
		}
	}},
	{"harnesses/guard-model", func(e *env) {
		// The view of the models holds the ceiling and the range of tiers.
		e.budget("acme", tenants.RunBudget{Steps: 2, Deadline: 5 * time.Second})
		e.model(func(context.Context, int, *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			return text("because"), nil
		})
		e.tool("look", nil)
		e.harness(e.site.Default, is("one"), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			ask := func(t harnesses.Tier, with bool) error {
				r := &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "why"}}}
				if with {
					r.Tools = []llmproviders.ToolSpec{{Name: "look", Description: "Reads.", Params: json.RawMessage(`{"type":"object"}`)}}
				}
				return req.Model.Stream(ctx, t, r, &llmproviders.Collector{})
			}
			var c *llm.Cap
			for i, x := range []struct {
				tier harnesses.Tier
				with bool
				ok   func(error) bool
			}{
				{"best", false, func(err error) bool { return errors.Is(err, llm.ErrTier) }}, {req.Tiers.Lowest, true, func(err error) bool { return err == nil }},
				{req.Tiers.Lowest, true, func(err error) bool { return errors.As(err, &c) }}, {req.Tiers.Lowest, false, func(err error) bool { return err == nil }},
				{req.Tiers.Lowest, false, func(err error) bool { return errors.As(err, &c) }},
			} {
				if err := ask(x.tier, x.with); !x.ok(err) {
					e.t.Errorf("%s: the request %d = %v", e.id, i+1, err)
				}
			}
			if l, err := req.Model.Limits(req.Tiers.Lowest); err != nil || l.ContextTokens == 0 {
				e.t.Errorf("%s: Limits = %+v, %v", e.id, l, err)
			}
			_ = out.Send(&harnesses.Step{Run: req.Run.ID, ModelCall: &harnesses.ModelCall{Request: 1, Tier: req.Tiers.Lowest, Alias: "INVENTED"}})
			return says("one")(ctx, req, out)
		})
		t := e.ask("why")
		e.ran("acme", t, harnesses.Steps)
		if s := e.steps("acme", t.Run)[0]; s.ModelCall == nil || s.ModelCall.Alias == "" || s.ModelCall.Alias == "INVENTED" {
			e.fail("the request is the step %+v, want the alias of the model that answered", s.ModelCall)
		}
	}},
	{"harnesses/guard-first-message", func(e *env) {
		// The hook hears of the pillar and the kind, and its blocks come in the order of the stages, with
		// the question at the end.
		e.tool("look", nil)
		const row = "conformance-builder"
		var got atomic.Pointer[harnesses.First]
		block := func(c *kernel.Context, stage string, bs ...harnesses.Block) {
			harnesses.FirstMessage.On(c, stage, func(ctx context.Context, x *harnesses.First, next kernel.Next[[]harnesses.Block]) ([]harnesses.Block, error) {
				rest, err := next()
				if harnesses.Names(c, x.By) {
					got.Store(x)
				}
				return append(slices.Clone(bs), rest...), err
			})
		}
		e.listener(row, func(c *kernel.Context) {
			block(c, "footer", harnesses.Block{Stage: "footer", Name: "footer", Text: "FOOTER"})
			block(c, "alerts", harnesses.Block{Stage: "alerts", Name: "alerts", Text: "ALERTS"})
		}, harnesses.FirstMessage.Use("alerts"), harnesses.FirstMessage.Use("footer"))
		e.listener("another", func(c *kernel.Context) {
			many := make([]harnesses.Block, harnesses.MostExtra+3)
			for i := range many {
				many[i] = harnesses.Block{Name: "more", Text: strings.Repeat("é", harnesses.MaxExtra)}
			}
			block(c, harnesses.StageExtra, many...)
		}, harnesses.FirstMessage.Use(harnesses.StageExtra))
		e.pillar(map[string]any{"loop": map[string]any{"x": int64(1)}, "kinds": map[string]any{"ask": map[string]any{"firstMessage": row}}}, composition.Row{ID: row, Plugin: "conformance/builder", State: kernel.Active})
		var req atomic.Pointer[harnesses.Request]
		e.harness(e.site.Default, is("one"), func(ctx context.Context, r *harnesses.Request, out harnesses.Sink) error {
			req.Store(r)
			return says("one")(ctx, r, out)
		})
		t := e.ask("WHY")
		t.Subject, t.Trigger = "service:a", "trigger-1"
		e.ran("acme", t, harnesses.Done)
		if heard := got.Load(); heard == nil || heard.Task != *t || len(heard.Tools) != 1 || heard.Tools[0].Name != "look" {
			e.fail("the builder that the pillar names hears of %+v, want the task %+v and the tools", heard, t)
		}
		var names []string
		for _, b := range req.Load().FirstMessage {
			names = append(names, b.Name)
			if b.Name == "more" && (len(b.Text) > harnesses.MaxExtra || !strings.Contains(b.Text, "[cut]")) {
				e.fail("a block of another plugin has %d bytes, want %d at most and a word that it is cut", len(b.Text), harnesses.MaxExtra)
			}
		}
		want := append(append([]string{"alerts"}, slices.Repeat([]string{"more"}, harnesses.MostExtra)...), "footer", "question")
		if !slices.Equal(names, want) {
			e.fail("the blocks are %v, want %v", names, want)
		}
		if r := req.Load(); r.Persona != "You are the suite." || r.Rules != "Read, then answer." || r.Task.Run != t.Run || r.Run.ID != t.Run || r.Budget.Steps != quick.Steps || r.Answer != nil {
			e.fail("the harness gets %+v", r)
		} else if string(r.Loop) != `{"x":1}` || len(r.Audience) == 0 {
			e.fail("the harness gets %s as what the pillar says of the loop, and %d audiences for its hooks", r.Loop, len(r.Audience))
		}
		rec, err := e.reg.Get(e.as("acme"), t.Run)
		if err != nil || len(rec.First) != len(want) {
			e.fail("the record has the first message %+v, %v", rec, err)
		}
	}},
	{"harnesses/guard-texts", func(e *env) {
		// The harness gets the texts of the files that the pillar names, as they are when the run starts, and
		// no run starts without them.
		e.site.Texts.Carry("", "suite", "personas/one.md", "You are in a file.\n", nil)
		e.site.Texts.Carry("", "suite", "rules/one.md", "Rules of a file.", nil)
		var got atomic.Pointer[harnesses.Request]
		e.harness(e.site.Default, is("one"), func(ctx context.Context, r *harnesses.Request, out harnesses.Sink) error {
			got.Store(r)
			return says("one")(ctx, r, out)
		})
		e.pillar(map[string]any{"persona": "personas/one.md", "operatingRules": "suite/rules/one.md"})
		e.ran("acme", e.ask("why"), harnesses.Done)
		if r := got.Load(); r.Persona != "You are in a file." || r.Rules != "Rules of a file." {
			e.fail("the harness gets the persona %q and the rules %q, want the texts of the files", r.Persona, r.Rules)
		}
		e.site.Texts.Down("suite", true)
		e.waits("acme", e.ask("why"), harnesses.NoContent)
		e.pillar(map[string]any{"persona": "personas/none.md"})
		if _, err := e.reg.Dispatch(e.as("acme"), e.ask("why")); !errors.Is(err, harnesses.ErrTask) {
			e.fail("a run of a pillar whose persona is not there = %v, want ErrTask", err)
		}
	}},
	{"harnesses/guard-answer", func(e *env) {
		// The checker that the pillar names says what the answer is to be, and reads it with all that it
		// cites. It may ask once more, and once only.
		e.tool("look", nil)
		var turns atomic.Int64
		e.checks(func(x *harnesses.Check, out *harnesses.Checked) {
			if x.Answer == nil || len(x.Results) != 1 || x.Results[0].Result != "r1" || x.Results[0].Reference == nil || x.Harness != e.site.Default || len(x.Blocks) == 0 {
				e.t.Errorf("%s: the checker reads %+v, want the answer, the result with its reference and the first message", e.id, x)
			}
			out.Contract, out.Parsed, out.Flags, out.FollowUp = "suite/v1", x.Answer.JSON, []string{"degraded"}, "Say more."
		})
		e.harness(e.site.Default, is("one"), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			n := turns.Add(1)
			if string(req.Answer) != schema {
				e.t.Errorf("%s: the harness gets the schema %s", e.id, req.Answer)
			}
			if n == 1 {
				if err := looks(ctx, req, out); err != nil {
					return err
				}
			} else if last := req.History.Turns; len(last) != 1 || last[0].Answer != `{"summary":"1"}` || harnesses.Text(req.FirstMessage) != "Say more." {
				e.t.Errorf("%s: the second turn gets %+v and %q, want the first one and the follow-up", e.id, last, harnesses.Text(req.FirstMessage))
			}
			answer := fmt.Sprintf(`{"summary":"%d"}`, n)
			return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: answer, JSON: json.RawMessage(answer), StoppedBy: harnesses.Done}})
		})
		before := e.site.Dropped()
		r := e.ran("acme", e.ask("why"), harnesses.Done)
		if turns.Load() != 2 || r.Answer.Text != `{"summary":"2"}` || r.Checked == nil || r.Checked.Contract != "suite/v1" || string(r.Checked.Parsed) != `{"summary":"2"}` || !slices.Equal(r.Checked.Flags, []string{"degraded"}) {
			e.fail("after %d turns the result is %+v with %+v; want 2 and what the checker made of the last answer", turns.Load(), r, r.Checked)
		}
		if n := e.site.Dropped() - before; n != 1 {
			e.fail("a second follow-up is counted %d times, want once", n)
		}
	}},
	{"harnesses/guard-follow-up", func(e *env) {
		// A second turn has what the first one left of the run, and one that gives no answer leaves that of
		// the first. With no step left there is none.
		e.checks(func(x *harnesses.Check, out *harnesses.Checked) {
			if x.Answer != nil {
				out.Flags, out.FollowUp = []string{"of " + x.Answer.Text}, "Say more."
			}
		})
		var budgets []harnesses.Budget
		e.harness(e.site.Default, is("one"), func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
			budgets = append(budgets, req.Budget)
			if err := out.Send(&harnesses.Step{Run: req.Run.ID, ModelCall: &harnesses.ModelCall{Request: 1, Tier: req.Tiers.Lowest, Usage: &llmproviders.Usage{InputTokens: 100, OutputTokens: 10}}}); err != nil {
				return err
			}
			if len(req.History.Turns) > 0 {
				return errors.New("the far end does not answer")
			}
			return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: "first", StoppedBy: harnesses.Done}})
		})
		for steps, turns := range map[int]int{3: 2, 1: 1} {
			b := quick
			b.Steps, budgets = steps, nil
			e.budget("acme", b)
			t := e.ask("why")
			if r := e.ran("acme", t, harnesses.Done); r.Answer.Text != "first" || r.Checked == nil || !slices.Equal(r.Checked.Flags, []string{"of first"}) || len(budgets) != turns {
				e.fail("with %d steps the run is %+v with %+v after %d turns, want the first answer with its verdict after %d", steps, r, r.Checked, len(budgets), turns)
			}
			if turns == 1 {
				continue
			}
			if got := budgets[1]; got.Steps != 2 || got.InputTokens != b.InputTokens-100 || got.OutputTokens != b.OutputTokens-10 || got.ToolCalls != b.ToolCalls || got.Deadline >= b.Deadline {
				e.fail("the second turn has the budget %+v, want what the first one left of %+v", got, b)
			}
			var requests []int
			for _, s := range e.steps("acme", t.Run) {
				if s.ModelCall != nil {
					requests = append(requests, s.ModelCall.Request)
				}
			}
			if !slices.Equal(requests, []int{1, 2}) {
				e.fail("the requests of both turns have the numbers %v, want 1 and 2", requests)
			}
		}
	}},
	{"harnesses/guard-audience", func(e *env) {
		// The hooks of a run reach the rows of the process, those of an artifact and the tree of its
		// tenant, each listener once. The copy of an artifact's row in the tree of another tenant hears
		// nothing of it, and neither does a row that is off for the tenant (ADR-065 decision 7).
		e.harness(e.site.Default, is("one"), says("one"))
		var mu sync.Mutex
		var heard []string
		listens := func(c *kernel.Context, row string) {
			hears := func(what string) { mu.Lock(); defer mu.Unlock(); heard = append(heard, row+" "+what) }
			e.at(c, row, func(c *kernel.Context) {
				harnesses.FirstMessage.On(c, "alerts", func(_ context.Context, x *harnesses.First, next kernel.Next[[]harnesses.Block]) ([]harnesses.Block, error) {
					hears(x.Question)
					rest, err := next()
					return append([]harnesses.Block{{Name: row, Text: "NOTES OF " + row}}, rest...), err
				})
				harnesses.RunAnswer.On(c, kernel.DefaultStage, func(_ context.Context, x *harnesses.Check, next kernel.Next[*harnesses.Checked]) (*harnesses.Checked, error) {
					hears(x.Answer.Text)
					return next()
				})
			}, harnesses.FirstMessage.Use("alerts"), harnesses.RunAnswer.Use(kernel.DefaultStage))
		}
		under, err := e.Rows.Under("conformance/pack")
		if err != nil {
			e.fail("%v", err)
		}
		listens(e.Root.Context(), "plain")
		listens(e.Root.Context(), "off")
		listens(under, "of-artifact")
		_, _, trees := deftest.Consume(e.t, e.Root, tenants.RootsKey)
		for _, tenant := range []string{"acme", "globex"} {
			h, _ := tenants.FromContext(e.as(tenant))
			tree, err := trees.Tree(h)
			if err == nil {
				tree, err = compositionfake.UnderIn(e.t.Context(), tree, "conformance/pack")
			}
			if err != nil {
				e.fail("the tree of %s: %v", tenant, err)
			}
			listens(tree, "@"+tenant+"/copy")
		}
		e.Tenants.Disable("off", "acme")
		t := e.ask("why")
		e.ran("acme", t, harnesses.Done)
		slices.Sort(heard)
		if want := []string{"@acme/copy one", "@acme/copy why", "of-artifact one", "of-artifact why", "plain one", "plain why"}; !slices.Equal(heard, want) {
			e.fail("a run of acme reaches %q, want %q", heard, want)
		}
		rec, err := e.reg.Get(e.as("acme"), t.Run)
		if err != nil || strings.Contains(harnesses.Text(rec.First), "globex") || len(rec.First) != 4 {
			e.fail("the first message is %+v, %v; want a block of each of the three and the question", rec, err)
		}
	}},
	{"harnesses/guard-needs", func(e *env) {
		// No run starts while its pillar, its builder or its checker is not ACTIVE, or is off for the
		// tenant: the answer would be one that nobody checked.
		e.harness(e.site.Default, is("one"), says("one"))
		for _, row := range []string{"firstMessage", "answer"} {
			for _, id := range []string{"away", harnesses.PillarRow(agent) + ":away"} {
				e.pillar(map[string]any{"kinds": map[string]any{"ask": map[string]any{row: "away"}}}, composition.Row{ID: id, Plugin: "conformance/away", State: kernel.Pending})
				e.waits("acme", e.ask("why"), harnesses.NoPillar)
			}
		}
		for i, row := range []string{"firstMessage", "answer", ""} {
			off := fmt.Sprint("there-", i)
			e.pillar(map[string]any{"kinds": map[string]any{"ask": map[string]any{row: off}}}, composition.Row{ID: off, Plugin: "conformance/there", State: kernel.Active})
			if row == "" {
				off = harnesses.PillarRow(agent)
			}
			e.Tenants.Disable(off, "acme")
			e.waits("acme", e.ask("why"), harnesses.NoPillar)
			e.ran("globex", e.ask("why"), harnesses.Done)
		}
		e.rows = []composition.Row{{ID: harnesses.PillarRow(agent), Plugin: "core:group", State: kernel.Pending}}
		e.commit()
		e.waits("acme", e.ask("why"), harnesses.NoPillar)
	}},
	{"harnesses/guard-no-answer", func(e *env) {
		// A run that gives none has a digest of its steps, and a harness that does not return is left. The run
		// that follows goes on from what the first one read.
		e.tool("look", nil)
		release, late, history := make(chan struct{}), make(chan error, 1), make(chan harnesses.History, 1)
		e.harness(e.site.Default, is("one"), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			if req.Task.Follows != "" {
				history <- req.History
				return says("because")(ctx, req, out)
			}
			if err := looks(ctx, req, out); err != nil {
				return err
			}
			if req.Task.Question == "hang" {
				<-release
				late <- says("late")(ctx, req, out)
			}
			return nil
		})
		if r := e.ran("acme", e.ask("why"), harnesses.Failed); !strings.Contains(r.Digest, "[r1] look: ok, up") || r.Failure == "" {
			e.fail("a run with no answer = %+v, want a digest of what it read and why", r)
		}
		e.budget("acme", tenants.RunBudget{Deadline: 300 * time.Millisecond})
		t := e.ask("hang")
		r, err := e.reg.Dispatch(e.as("acme"), t)
		if err != nil || r.StoppedBy != harnesses.Deadline || r.Answer != nil || r.Digest == "" {
			e.fail("a run whose harness does not return = %+v, %v; want it stopped by its deadline with a digest", r, err)
		}
		close(release)
		if err := <-late; !errors.Is(err, harnesses.ErrEnded) {
			e.fail("the answer after the end of the run = %v, want ErrEnded", err)
		}
		e.budget("acme", quick)
		next := e.ask("and now")
		next.Follows = t.Run
		e.ran("acme", next, harnesses.Done)
		if h := <-history; len(h.Turns) != 1 || !strings.Contains(harnesses.Text(h.Turns[0].FirstMessage), "hang") || !strings.Contains(h.Turns[0].Answer, "look: ok, up\nlook of acme") {
			e.fail("a run that follows one with no answer has the history %+v, want what that one read", h)
		}
		if rec, err := e.reg.Get(e.as("acme"), t.Run); err != nil || rec.ReadSoFar != "" {
			e.fail("Get shows what is for the next run: %+v, %v", rec, err)
		}
	}},
	{"harnesses/guard-again", func(e *env) {
		// A run that has ended is not run twice, and one that failed starts again from the start.
		var asked atomic.Int64
		entered, release := make(chan struct{}, 1), make(chan struct{})
		e.harness(e.site.Default, is("one"), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			n := asked.Add(1)
			if req.Task.Question == "hold" {
				entered <- struct{}{}
				<-release
			}
			if req.Task.Question == "fail" && n == 1 {
				return errors.New("the far end does not answer")
			}
			return says(fmt.Sprint("answer ", n))(ctx, req, out)
		})
		t := e.ask("fail")
		e.ran("acme", t, harnesses.Failed)
		if r := e.ran("acme", t, harnesses.Done); r.Answer.Text != "answer 2" {
			e.fail("a run that failed = %+v when it is dispatched again, want a second attempt", r)
		}
		if r := e.ran("acme", t, harnesses.Done); r.Answer.Text != "answer 2" || asked.Load() != 2 {
			e.fail("a run that has ended = %+v after %d attempts, want the same result and no third", r, asked.Load())
		}
		if rec, err := e.reg.Get(e.as("acme"), t.Run); err != nil || rec.Attempt != 2 {
			e.fail("the record is %+v, %v; want the attempt 2", rec, err)
		}
		other := e.ask("another question")
		other.Run = t.Run
		if _, err := e.reg.Dispatch(e.as("acme"), other); !errors.Is(err, harnesses.ErrTask) {
			e.fail("another task under the id of a run = %v, want ErrTask", err)
		}
		hold := e.ask("hold")
		done := make(chan error, 1)
		go func() { _, err := e.reg.Dispatch(e.as("acme"), hold); done <- err }()
		<-entered
		e.waits("acme", hold, harnesses.Going)
		close(release)
		if err := <-done; err != nil {
			e.fail("a run that was dispatched twice at once = %v", err)
		}
	}},
	{"harnesses/guard-cut", func(e *env) {
		// A run whose caller left has given nothing, so it starts again for the caller who comes back.
		var asked atomic.Int64
		entered := make(chan struct{}, 1)
		e.harness(e.site.Default, is("one"), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			if asked.Add(1) == 1 {
				entered <- struct{}{}
				<-ctx.Done()
				return ctx.Err()
			}
			return says("because")(ctx, req, out)
		})
		t := e.ask("why")
		in, cancel := context.WithCancel(e.as("acme"))
		defer cancel()
		go func() { <-entered; cancel() }()
		if r, err := e.reg.Dispatch(in, t); err != nil || r.StoppedBy != harnesses.Cancelled {
			e.fail("a run whose caller left = %+v, %v; want it cancelled", r, err)
		}
		if r := e.ran("acme", t, harnesses.Done); r.Answer.Text != "because" {
			e.fail("a run that was cancelled = %+v when it is dispatched again, want an answer", r)
		}
		if rec, err := e.reg.Get(e.as("acme"), t.Run); err != nil || rec.Attempt != 2 || asked.Load() != 2 {
			e.fail("the record is %+v, %v; want the attempt 2", rec, err)
		}
	}},
	{"harnesses/guard-handle", func(e *env) {
		// The secret of the run opens its views, for its tenant and as long as it goes on, and stands
		// nowhere.
		e.tool("look", nil)
		e.model(func(context.Context, int, *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			return text("because"), nil
		})
		var secret atomic.Pointer[[]byte]
		e.harness(e.site.Default, is("one"), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			s := req.Run.Secret()
			secret.Store(&s)
			v, err := e.reg.Views(context.Background(), s)
			if err != nil || len(s) != 32 || v.Run != req.Run.ID || v.Tenant.Tenant() != "acme" {
				e.t.Errorf("%s: Views = %+v, %v; want those of the run", e.id, v, err)
				return err
			}
			_ = out.Send(&harnesses.Step{Run: req.Run.ID, ToolCall: &harnesses.ToolCall{ID: "a", Name: "look", Args: json.RawMessage(`{}`)}})
			r, err := v.Tools.Invoke(context.Background(), &tools.InvokeRequest{ID: "a", Name: "look", Args: json.RawMessage(`{}`)})
			if err != nil || !strings.Contains(r.Body, "look of acme") {
				e.t.Errorf("%s: a call by the handle = %+v, %v; want the tenant of the run", e.id, r, err)
			}
			if err := v.Model.Stream(context.Background(), req.Tiers.Lowest, &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "why"}}}, &llmproviders.Collector{}); err != nil {
				e.t.Errorf("%s: a request by the handle = %v", e.id, err)
			}
			wrong := slices.Clone(s)
			wrong[0]++
			for _, w := range [][]byte{nil, wrong, s[:31]} {
				if _, err := e.reg.Views(ctx, w); !errors.Is(err, harnesses.ErrEnded) {
					e.t.Errorf("%s: a wrong handle = %v, want ErrEnded", e.id, err)
				}
			}
			if said := fmt.Sprintf("%v %+v %#v %s", req.Run, req.Run, req.Run, req.Run); strings.Contains(said, fmt.Sprintf("%x", s)) || strings.Contains(said, string(s)) || strings.Contains(said, fmt.Sprint(s)) {
				e.t.Errorf("%s: the text of the handle holds its secret", e.id)
			}
			return says("one")(ctx, req, out)
		})
		t := e.ask("why")
		e.ran("acme", t, harnesses.Done)
		if _, err := e.reg.Views(e.t.Context(), *secret.Load()); !errors.Is(err, harnesses.ErrEnded) {
			e.fail("the handle of a run that has ended = %v, want ErrEnded", err)
		}
	}},
	{"harnesses/guard-tenants", func(e *env) {
		e.harness(e.site.Default, is("one"), says("one"))
		t := e.ask("why")
		e.ran("acme", t, harnesses.Done)
		if _, err := e.reg.Get(e.as("globex"), t.Run); !errors.Is(err, harnesses.ErrNotFound) {
			e.fail("the run of another tenant = %v, want ErrNotFound", err)
		}
		e.ran("globex", t, harnesses.Done) // an id is of its tenant
		for what, change := range map[string]func(*harnesses.Task){"another person": func(t *harnesses.Task) { t.Actor = "conformance#mallory" }, "another kind": func(t *harnesses.Task) { t.Kind, t.Subject = harnesses.Investigate, "service:a" },
			"no run": func(t *harnesses.Task) { t.Follows = "run-that-is-none" }} {
			next := e.ask("and then")
			next.Follows = t.Run
			change(next)
			if _, err := e.reg.Dispatch(e.as("acme"), next); !errors.Is(err, harnesses.ErrNotFound) {
				e.fail("a run that follows that of %s = %v, want ErrNotFound", what, err)
			}
		}
	}},
	{"harnesses/guard-released", func(e *env) {
		e.harness(e.site.Default, is("one"), says("one"))
		t := e.ask("why")
		e.ran("acme", t, harnesses.Done)
		if doors := deftest.SideDoors[harnesses.Registry](e.reg); len(doors) != 0 {
			e.fail("the registry has the methods %v beside those of the definition", doors)
		}
		deftest.Dispose(e.t, e.Root, e.fiber)
		_, dispatch := e.reg.Dispatch(e.as("acme"), e.ask("why"))
		_, get := e.reg.Get(e.as("acme"), t.Run)
		_, follow := e.reg.Follow(e.as("acme"), t.Run, 0, func(*harnesses.Written) error { return nil })
		_, views := e.reg.Views(e.t.Context(), make([]byte, 32))
		_, leased := e.reg.Leased(e.as("acme"), "one", "")
		for what, err := range map[string]error{"Dispatch": dispatch, "Get": get, "Follow": follow, "Views": views, "Leased": leased} {
			if !errors.Is(err, kernel.ErrInactive) {
				e.fail("after the release %s = %v, want ErrInactive", what, err)
			}
		}
		if got := e.reg.Inventory(); len(got) != 0 {
			e.fail("after the release Inventory = %v", got)
		}
	}},
}...)
