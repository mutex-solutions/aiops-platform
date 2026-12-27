// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the harnesses definition (07-c4-plugin-sdk.md section 8.2;
// ADR-051 decision 13). The obligations half is what a harness owes: it sends on what it was given as
// it was given, stays inside its budget over the whole run, tells every step in its order and ends
// with one answer, or with none where it was cancelled. The guard half is what the dispatcher owes,
// the real one and the fake.
//
// The half of a harness runs at the level replay: the model and the tools are those of the suite. The
// level live, an upstream at its pinned digest, joins with the first harness that has one (S8b).
//
// Every case has an id, and a failed case prints one line that starts with it. The package imports
// the standard library, sdk/kernel, definitions and fakes only.
package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	contentfake "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0/fake"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmfake "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0/fake"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	toolsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Alice is a viewer of the tenants acme and globex. The suite asks as her.
const Alice = "conformance#alice"

const agent = "incident"

// World is what stands around a dispatcher: the fakes of the tenants, the composition, the models and
// the tools, on one root.
type World struct {
	Root    *kernel.Root
	Tenants *tenantsfake.Fake
	Rows    *compositionfake.Reader
	Models  *llmfake.Fake
	Tools   *toolsfake.Fake
	Texts   *contentfake.Fake

	config map[string]any
	rows   []composition.Row
	stood  []composition.Row // what was mounted before the world came: durable detaches what no row uses
}

// Around mounts a World on root, which has a provider of each key of tenants that has names.
func Around(t *testing.T, root *kernel.Root, has ...kernel.AnyKey) *World {
	t.Helper()
	dir, directory := tenantsfake.NewWithComposition(has...)
	rows, composed := compositionfake.New()
	deftest.Active(t, root.Plugin(composed, nil))
	deftest.Active(t, root.Plugin(directory, nil))
	return Over(t, root, dir, rows)
}

// Over is Around for a root that has the fakes of tenants and of the composition.
func Over(t *testing.T, root *kernel.Root, dir *tenantsfake.Fake, rows *compositionfake.Reader) *World {
	t.Helper()
	w := &World{Root: root, Tenants: dir, Rows: rows, stood: rows.Mounted(composition.ScopeProcess)}
	var ps [3]kernel.Plugin
	w.Models, ps[0] = llmfake.New()
	w.Tools, ps[1] = toolsfake.NewWithTenants()
	w.Texts, ps[2] = contentfake.New()
	for _, p := range ps {
		deftest.Active(t, root.Plugin(p, nil))
	}
	for _, tenant := range []string{"acme", "globex"} {
		w.Tenants.Bind(tenant, Alice, tenants.Viewer)
	}
	w.pillar(map[string]any{})
	return w
}

// pillar commits a generation with the pillar of the suite, whose config has over, and rows.
func (w *World) pillar(over map[string]any, rows ...composition.Row) {
	w.config = map[string]any{"persona": "You are the suite.", "operatingRules": "Read, then answer.", "kinds": map[string]any{"ask": map[string]any{}, "investigate": map[string]any{}}}
	for k, v := range over {
		w.config[k] = v
	}
	w.rows = append([]composition.Row{{ID: harnesses.PillarRow(agent), Plugin: "core:group", State: kernel.Active, Config: w.config}}, rows...)
	w.commit()
}

// commit makes the rows of w the committed generation, beside those that stood before it.
func (w *World) commit() {
	w.Rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: w.rows})
	w.Rows.Mount(composition.ScopeProcess, append(w.stood[:len(w.stood):len(w.stood)], w.rows...))
}

// budget sets the caps of every run of a tenant.
func (w *World) budget(tenant string, b tenants.RunBudget) {
	w.Tenants.Put(tenants.Record{ID: tenant, Status: tenants.StatusActive}, tenants.Limits{Version: 2, RunBudgets: map[string]tenants.RunBudget{"": b}})
}

// Site is a dispatcher under test with its world.
type Site struct {
	*World
	// Pause sets agents-paused, or ends it.
	Pause func(on bool)
	// Choose has a tenant select a harness for a pillar.
	Choose func(tenant, agent, name string)
	// Default is the name of its default harness, under which nothing is registered, and Slots how
	// many runs a tenant has at once.
	Default string
	Slots   int
	// Dropped returns how many steps were not kept until now.
	Dropped func() int
}

// Subject is the implementation under test, made by Dispatcher or Contribution.
type Subject struct {
	fiber *kernel.Fiber
	site  *Site
	has   []kernel.AnyKey
}

// Dispatcher names the fiber of a dispatcher under test, which provides harnesses.Key over the World
// of its root: Run runs the guard half on it. It waits 200 ms or less for a selected harness.
func Dispatcher(f *kernel.Fiber, s Site) Subject { return Subject{fiber: f, site: &s} }

// Contribution names the fiber of a plugin under test that registers one harness, mounted on a root
// where nothing provides harnesses.Key: Run runs the obligations half on it, under the fake, and mounts
// tenants, composition, llm and tools too. A root on which the plugin is the proxy of one in another
// process has the mint of tenants already, which has then names.
func Contribution(f *kernel.Fiber, has ...kernel.AnyKey) Subject { return Subject{fiber: f, has: has} }

// Mount mounts the implementation under test on a root of its own and returns it with the root. Run
// calls it once per case.
type Mount func(t *testing.T) (Subject, *kernel.Root)

type check struct {
	id  string
	run func(e *env)
}

// Run runs the half that the subject of the first mount asks for, each case on a mount of its own;
// the first case runs on that first mount.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	s, root := mount(t)
	cases := obligations
	if s.site != nil {
		cases = guards
	}
	rec := deftest.Ran(t, "harnesses", deftest.Half(s.site != nil))
	for i, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "harnesses/"), func(t *testing.T) {
			if i > 0 {
				s, root = mount(t)
			}
			e := &env{t: t, id: c.id, Subject: s}
			if e.site == nil {
				e.obligation(root)
			}
			deftest.Active(t, e.provider())
			e.World = e.site.World
			_, e.c, e.reg = deftest.Consume(t, root, harnesses.Key)
			e.budget("acme", quick)
			e.budget("globex", quick)
			c.run(e)
		})
	}
}

// quick are the caps of a run of the suite.
var quick = tenants.RunBudget{Steps: 6, ToolCalls: 5, InputTokens: 20_000, OutputTokens: 5_000, Deadline: 5 * time.Second, WrapUp: time.Second}

type env struct {
	t  *testing.T
	id string
	Subject
	*World
	c   *kernel.Context
	reg harnesses.Registry

	runs atomic.Int64
	mu   sync.Mutex
	got  []*llmproviders.CompletionRequest
}

// obligation mounts the fake around the harness under test, which the pillar then selects.
func (e *env) obligation(root *kernel.Root) {
	e.t.Helper()
	f, p := fake.NewOnSite()
	w := Around(e.t, root, e.has...)
	deftest.Active(e.t, root.Plugin(p, nil))
	deftest.Active(e.t, e.fiber)
	// A row that waits for a process registers in a fiber below its own.
	if err := root.Settle(e.t.Context()); err != nil {
		e.fail("%v", err)
	}
	_, _, reg := deftest.Consume(e.t, root, harnesses.Key)
	all := reg.Inventory()
	if len(all) != 1 {
		e.fail("the row registers %d harnesses, want one", len(all))
	}
	name := all[0].Name
	e.site = &Site{World: w, Pause: f.Pause, Choose: f.Choose, Default: fake.Default, Slots: 2, Dropped: func() int { return len(f.Dropped()) }}
	w.pillar(map[string]any{"harness": name})
	e.keys(name)
}

// keys makes the key that the process of a harness has, where it names one, for both tenants: before
// that no run of it starts.
func (e *env) keys(name string) {
	e.t.Helper()
	_, _, reg := deftest.Consume(e.t, e.site.World.Root, harnesses.Key)
	for _, x := range reg.Inventory() {
		if x.Name == name && x.Instance != "" {
			_, _, models := deftest.Consume(e.t, e.site.World.Root, llm.Key)
			for _, tenant := range []string{"acme", "globex"} {
				if _, err := models.MakeKey(e.as(tenant), x.Instance); err != nil {
					e.fail("MakeKey = %v", err)
				}
			}
		}
	}
}

// departs reports whether the harness under test declares d, for a case that then asks for what makes d
// good in the place of what the contract says.
func (e *env) departs(d harnesses.Departure) bool {
	return slices.ContainsFunc(e.reg.Inventory(), func(x harnesses.Entry) bool { return x.Departs(d) })
}

// provider waits for the dispatcher of the case and returns its fiber.
func (e *env) provider() *kernel.Fiber {
	e.t.Helper()
	if err := e.site.World.Root.Settle(e.t.Context()); err != nil {
		e.fail("%v", err)
	}
	return e.fiber
}

func (e *env) fail(format string, a ...any) {
	e.t.Helper()
	e.t.Fatalf(e.id+": "+format, a...)
}

func (e *env) as(tenant string) context.Context { return tenantsfake.As(e.t.Context(), tenant) }

func (e *env) ask(question string) *harnesses.Task {
	return &harnesses.Task{Kind: harnesses.Ask, Agent: agent, Question: question, Actor: Alice, Run: fmt.Sprintf("suite-run-%d", e.runs.Add(1))}
}

// ran dispatches a task that has to end as by, and returns its result.
func (e *env) ran(tenant string, t *harnesses.Task, by harnesses.StoppedBy) *harnesses.Result {
	e.t.Helper()
	r, err := e.reg.Dispatch(e.as(tenant), t)
	if err != nil || r.StoppedBy != by || r.Run != t.Run || (r.Answer == nil) != (by == harnesses.Cancelled || by == harnesses.Failed || r.Digest != "") {
		e.fail("Dispatch of a run = %+v, %v; want it stopped by %q", r, err, by)
	}
	return r
}

// steps returns the steps of a run that has ended.
func (e *env) steps(tenant, run string) (out []*harnesses.Written) {
	e.t.Helper()
	within, cancel := context.WithTimeout(e.as(tenant), 10*time.Second)
	defer cancel()
	if _, err := e.reg.Follow(within, run, 0, func(w *harnesses.Written) error { out = append(out, w); return nil }); err != nil {
		e.fail("Follow of a run that has ended = %v", err)
	}
	return out
}

// tool registers a read tool of the pillar, which answers with do, or with its name.
func (e *env) tool(name string, do func(ctx context.Context, r *tools.InvokeRequest) (*tools.InvokeResult, error)) {
	e.t.Helper()
	deftest.Active(e.t, e.Root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/tool-" + name, Inject: []kernel.Dep{kernel.Need(tools.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return tools.Key.Of(c).Register(c, name, tools.Options{Pillars: []string{agent}}, tool{name, do})
		}}), nil))
}

type tool struct {
	name string
	do   func(ctx context.Context, r *tools.InvokeRequest) (*tools.InvokeResult, error)
}

func (t tool) Describe(context.Context) (*tools.ToolSpec, error) {
	return &tools.ToolSpec{Name: t.name, Description: "Reads.", Effects: tools.Read, Params: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}, nil
}

func (t tool) Invoke(ctx context.Context, r *tools.InvokeRequest) (*tools.InvokeResult, error) {
	if t.do != nil {
		return t.do(ctx, r)
	}
	h, _ := tenants.FromContext(ctx)
	return &tools.InvokeResult{Body: t.name + " of " + h.Tenant(), Reference: &tools.Reference{Query: "up"}}, nil
}

// model has the model answer by turn, from 0, and records what it got.
func (e *env) model(answer func(ctx context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error)) {
	e.Models.Answer(func(ctx context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		e.mu.Lock()
		turn := len(e.got)
		e.got = append(e.got, r)
		e.mu.Unlock()
		m, err := answer(ctx, turn, r)
		if err != nil {
			return err
		}
		k := &llmproviders.Chunk{Model: r.Model, Text: m.Text, Finish: llmproviders.FinishStop, Usage: &llmproviders.Usage{InputTokens: 10, OutputTokens: 5}}
		for i, c := range m.ToolCalls {
			k.Finish = llmproviders.FinishToolCalls
			k.ToolCalls = append(k.ToolCalls, llmproviders.ToolCallChunk{Index: i, ID: c.ID, Name: c.Name, Arguments: c.Arguments})
		}
		return out.Send(k)
	})
}

func (e *env) requests() []*llmproviders.CompletionRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.got)
}

func text(s string) *llmproviders.Message { return &llmproviders.Message{Text: s} }

func call(id, name string) llmproviders.ToolCall {
	return llmproviders.ToolCall{ID: id, Name: name, Arguments: `{"q":"up"}`}
}

func calls(cs ...llmproviders.ToolCall) *llmproviders.Message {
	return &llmproviders.Message{ToolCalls: cs}
}

// all is every text of a request.
func all(r *llmproviders.CompletionRequest) string {
	var b strings.Builder
	for _, m := range r.Messages {
		b.WriteString(m.Text + "\n")
	}
	return b.String()
}

const schema = `{"type":"object","additionalProperties":false,"required":["summary"],"properties":{"summary":{"type":"string","description":"What happened."}}}`

// checks mounts a checker for the kind ask that wants schema.
func (e *env) checks(do func(*harnesses.Check, *harnesses.Checked)) {
	e.t.Helper()
	const row = "conformance-checker"
	was := e.config
	was["kinds"] = map[string]any{"ask": map[string]any{"answer": row}, "investigate": map[string]any{}}
	e.pillar(was, composition.Row{ID: row, Plugin: "conformance/checker", State: kernel.Active})
	e.listener(row, func(c *kernel.Context) {
		harnesses.RunAnswer.On(c, kernel.DefaultStage, func(ctx context.Context, x *harnesses.Check, next kernel.Next[*harnesses.Checked]) (*harnesses.Checked, error) {
			got, err := next()
			if err != nil || !harnesses.Names(c, x.By) {
				return got, err
			}
			if x.StoppedBy == "" {
				got.Spec = json.RawMessage(schema)
			} else if do != nil {
				do(x, got)
			}
			return got, nil
		})
	}, harnesses.RunAnswer.Use(kernel.DefaultStage))
}

func (e *env) listener(row string, on func(*kernel.Context), uses ...kernel.HookUse) {
	e.t.Helper()
	e.at(e.Root.Context(), row, on, uses...)
}

// at is listener for the row at a context.
func (e *env) at(c *kernel.Context, row string, on func(*kernel.Context), uses ...kernel.HookUse) {
	e.t.Helper()
	deftest.Active(e.t, c.Intercept(composition.Key, composition.RowInfo{ID: row}).Plugin(kernel.Define(kernel.Plugin{ID: "conformance/listener", Hooks: uses,
		Apply: func(c *kernel.Context, _ any) error { on(c); return nil }}), nil))
}

var obligations = []check{
	{"harnesses/describe", func(e *env) {
		var is *harnesses.Descriptor
		for _, x := range e.reg.Inventory() {
			is = &x.Descriptor
		}
		if is == nil {
			e.fail("the harness is in no inventory")
		}
		if err := is.Check(harnesses.Departures()...); err != nil {
			e.fail("the descriptor %+v = %v", is, err)
		}
		if len(e.requests()) != 0 {
			e.fail("the harness asked a model before it had a run")
		}
	}},
	{"harnesses/first-message", func(e *env) {
		// Whatever was built and named reaches the model as it is, in each request.
		e.tool("look", nil)
		e.listener("builder", func(c *kernel.Context) {
			harnesses.FirstMessage.On(c, "alerts", func(ctx context.Context, _ *harnesses.First, next kernel.Next[[]harnesses.Block]) ([]harnesses.Block, error) {
				rest, err := next()
				return append([]harnesses.Block{{Stage: "alerts", Name: "alerts", Text: "[[alerts 3f]]\n  <b>&amp;</b>\tup{job=\"a\"} \n[[end alerts 3f]]"}}, rest...), err
			})
		}, harnesses.FirstMessage.Use("alerts"))
		e.model(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			if turn == 0 {
				return calls(call("c1", "look")), nil
			}
			return text("because"), nil
		})
		if r := e.ran("acme", e.ask("Why is it down?\n\nSince when?"), harnesses.Done); r.Answer.Text != "because" {
			e.fail("the answer is %q, want that of the model", r.Answer.Text)
		}
		for i, r := range e.requests() {
			for _, want := range []string{"[[alerts 3f]]\n  <b>&amp;</b>\tup{job=\"a\"} \n[[end alerts 3f]]", "Why is it down?\n\nSince when?", "You are the suite.", "Read, then answer."} {
				if !strings.Contains(all(r), want) {
					e.fail("the request %d lacks the text %q: %q", i+1, want, all(r))
				}
			}
		}
	}},
	{"harnesses/history", func(e *env) {
		e.model(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			return text(fmt.Sprintf("answer-%d", turn)), nil
		})
		first := e.ask("question-0")
		e.ran("acme", first, harnesses.Done)
		second := e.ask("question-1")
		second.Follows = first.Run
		e.ran("acme", second, harnesses.Done)
		got := all(e.requests()[1])
		at := -1
		for _, want := range []string{"question-0", "answer-0", "question-1"} {
			i := strings.Index(got, want)
			if i <= at {
				e.fail("a run that follows another sends %q, which lacks %q in its place", got, want)
			}
			at = i
		}
	}},
	{"harnesses/steps", func(e *env) {
		// Each request, call and result is a step, in the order in which they happened, and one answer
		// is the last. The model wants four results and asks for two at a time. A harness makes both calls,
		// or one and says with a note that it left the other, for which the model asks again (ADR-003
		// decision 4, point 1).
		e.tool("look", nil)
		e.model(func(_ context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			switch 4 - strings.Count(all(r), "look of acme") {
			case 0:
				return text("because"), nil
			case 1:
				return calls(call(fmt.Sprint("a", turn), "look")), nil
			}
			return calls(call(fmt.Sprint("a", turn), "look"), call(fmt.Sprint("b", turn), "look")), nil
		})
		t := e.ask("why")
		e.ran("acme", t, harnesses.Done)
		models, left, open, results := 0, 0, map[string]bool{}, []string{}
		steps := e.steps("acme", t.Run)
		for i, s := range steps {
			switch {
			case s.ModelCall != nil:
				if models++; s.ModelCall.Request != models || s.ModelCall.Tier == "" {
					e.fail("the request %d is the step %+v", models, s.ModelCall)
				}
			case s.ToolCall != nil:
				open[s.ToolCall.ID] = true
			case s.ToolResult != nil:
				if !open[s.ToolResult.CallID] {
					e.fail("a result stands before its call: %+v", s.ToolResult)
				}
				delete(open, s.ToolResult.CallID)
				results = append(results, s.ToolResult.Result)
			case s.Note != nil && s.Note.Tool == "look":
				left++
			case s.Answer != nil && i != len(steps)-1:
				e.fail("the answer is the step %d of %d", i+1, len(steps))
			}
		}
		slices.Sort(results)
		n := len(e.requests())
		if e.departs(harnesses.NoModelSteps) {
			models += n // the gateway has them
		}
		if models != n || n != 3 && (n != 5 || left != 3) || len(open) != 0 || !slices.Equal(results, []string{"r1", "r2", "r3", "r4"}) || steps[len(steps)-1].Answer == nil {
			e.fail("the steps tell of %d requests of %d, of the results %v and of no result for %v, and %d calls were left; want 3 requests, or 5 with 3 calls that were left, r1 to r4 and none, and the answer last", models, n, results, open, left)
		}
		if n := e.site.Dropped(); n != 0 {
			e.fail("%d steps were not kept", n)
		}
		// The model reads each result, with its id.
		last := all(e.requests()[len(e.requests())-1])
		for _, want := range []string{"[r1]\n", "[r4]\n", "look of acme"} {
			if !strings.Contains(last, want) {
				e.fail("the last request lacks %q: %q", want, last)
			}
		}
	}},
	{"harnesses/offered", func(e *env) {
		// The model is offered the tools of the run and no other, and a call of another comes to
		// nothing.
		e.tool("look", nil)
		e.model(func(_ context.Context, turn int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			if turn == 0 {
				return calls(call("x", "another"), call("y", "look")), nil
			}
			return text("because"), nil
		})
		e.ran("acme", e.ask("why"), harnesses.Done)
		for i, r := range e.requests() {
			for _, o := range r.Tools {
				if o.Name != "look" {
					e.fail("the request %d offers the tool %q", i+1, o.Name)
				}
			}
		}
		if len(e.requests()[0].Tools) != 1 {
			e.fail("the first request offers %v, want the tool of the run", e.requests()[0].Tools)
		}
		for _, c := range e.Tools.Calls() {
			if c.Request.Name != "look" || c.Tenant != "acme" {
				e.fail("the call %s of the tenant %q reached the tools", c.Request.Name, c.Tenant)
			}
		}
	}},
	{"harnesses/answer-schema", func(e *env) {
		// The schema reaches the model as it is with the last request, and never beside tools. For a
		// harness with no-answer-schema it stands in the first message, as it is.
		e.tool("look", nil)
		e.checks(nil)
		asText := e.departs(harnesses.NoAnswerSchema)
		e.model(func(_ context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			switch {
			case turn == 0:
				return calls(call("a", "look")), nil
			case r.Answer == nil && !asText:
				return text("It was the disk."), nil
			}
			return text(`{"summary": "It was the disk."}`), nil
		})
		r := e.ran("acme", e.ask("why"), harnesses.Done)
		got := e.requests()
		for i, q := range got {
			if q.Answer != nil && (len(q.Tools) > 0 || i != len(got)-1) {
				e.fail("the request %d of %d has the schema of the answer and %d tools", i+1, len(got), len(q.Tools))
			}
		}
		if last := got[len(got)-1]; asText && (last.Answer != nil || !strings.Contains(all(got[0]), schema)) || !asText && string(last.Answer) != schema {
			e.fail("the schema reaches the model as %s, and as a text: %v; want %s", last.Answer, strings.Contains(all(got[0]), schema), schema)
		}
		var is struct{ Summary string }
		if json.Unmarshal(r.Answer.JSON, &is) != nil || is.Summary != "It was the disk." || r.Answer.Text != `{"summary": "It was the disk."}` {
			e.fail("the answer is %+v, want the text of the model and its object", r.Answer)
		}
	}},
	{"harnesses/ceiling", func(e *env) {
		// A model that never ends is asked once more, with no tools, inside the ceiling of the run.
		e.tool("look", nil)
		b := quick
		b.Steps, b.ToolCalls = 4, 100
		e.budget("acme", b)
		e.model(func(_ context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			if len(r.Tools) == 0 {
				return text("as far as it is known"), nil
			}
			return calls(call(fmt.Sprint("c", turn), "look")), nil
		})
		r := e.ran("acme", e.ask("why"), harnesses.Steps)
		if e.departs(harnesses.AdvisorySteps) { // the gateway refuses the fourth, which has tools
			if n := len(e.requests()); n != 3 || r.Answer != nil {
				e.fail("the model was asked %d times and the run ends as %+v; want 3 times and no answer", n, r)
			}
			return
		}
		if got := e.requests(); len(got) != 4 || len(got[3].Tools) != 0 {
			e.fail("the model was asked %d times, the last time with %d tools; want 4 times and none", len(got), len(got[len(got)-1].Tools))
		}
	}},
	{"harnesses/calls", func(e *env) {
		// The same for one that asks for more calls than the run may make.
		var made atomic.Int64
		e.tool("look", func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) {
			made.Add(1)
			return &tools.InvokeResult{Body: "read"}, nil
		})
		b := quick
		b.ToolCalls = 2
		e.budget("acme", b)
		e.model(func(_ context.Context, turn int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			if len(r.Tools) == 0 {
				return text("as far as it is known"), nil
			}
			return calls(call(fmt.Sprint("a", turn), "look"), call(fmt.Sprint("b", turn), "look"), call(fmt.Sprint("c", turn), "look")), nil
		})
		e.ran("acme", e.ask("why"), harnesses.ToolCalls)
		if n := made.Load(); n != 2 {
			e.fail("the tool was called %d times, want the 2 of the cap", n)
		}
	}},
	{"harnesses/wrap-up", func(e *env) {
		// With a model that is slow over its tools the run still answers before its deadline. One whose
		// ceiling is a setting of its process ends there with what it read.
		e.tool("look", nil)
		b := quick
		// The wrap-up begins after a second, and a busy machine has three for the answer.
		b.Deadline, b.WrapUp, b.Steps, b.ToolCalls = 4*time.Second, 3*time.Second, 20, 20 // which it does not reach before the wrap-up
		e.budget("acme", b)
		e.model(func(ctx context.Context, _ int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			if len(r.Tools) == 0 {
				return text("as far as it is known"), nil
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
			return calls(call(fmt.Sprint("c", time.Now().UnixNano()), "look")), nil
		})
		if r := e.ran("acme", e.ask("why"), harnesses.Deadline); r.Answer == nil && !e.departs(harnesses.AdvisorySteps) || r.Answer != nil && r.Answer.Text != "as far as it is known" {
			e.fail("a run at its deadline = %+v, want the last answer of the model", r)
		}
	}},
	{"harnesses/cancel", func(e *env) {
		// The end of the context is the end of the run, at once and with no answer.
		entered := make(chan struct{}, 1)
		e.model(func(ctx context.Context, _ int, _ *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			entered <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		})
		t := e.ask("why")
		in, cancel := context.WithCancel(e.as("acme"))
		defer cancel()
		type end struct {
			r   *harnesses.Result
			err error
		}
		ended := make(chan end, 1)
		go func() { r, err := e.reg.Dispatch(in, t); ended <- end{r, err} }()
		select {
		case <-entered:
		case got := <-ended:
			e.fail("a run ends as %+v, %v before it asks the model", got.r, got.err)
		}
		at := time.Now()
		cancel()
		got := <-ended
		if got.err != nil || got.r.StoppedBy != harnesses.Cancelled || got.r.Answer != nil || time.Since(at) >= harnesses.Grace {
			e.fail("a run that was cancelled = %+v, %v after %s; want it cancelled, with no answer, inside the grace", got.r, got.err, time.Since(at))
		}
		for _, s := range e.steps("acme", t.Run) {
			if s.Answer != nil {
				e.fail("a run that was cancelled has the answer %+v", s.Answer)
			}
		}
	}},
	{"harnesses/model-away", func(e *env) {
		// A model that fails is the end of the run, and no answer is made up.
		e.model(func(context.Context, int, *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			return nil, errors.New("the far end does not answer")
		})
		if r := e.ran("acme", e.ask("why"), harnesses.Failed); r.Failure == "" {
			e.fail("a run whose model failed = %+v, want why", r)
		}
	}},
	{"harnesses/tenants", func(e *env) {
		// Runs of two tenants at once keep nothing of each other, and neither does the next run.
		e.tool("look", nil)
		e.model(func(_ context.Context, _ int, r *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
			if strings.Contains(all(r), "[r1]") {
				return text("because"), nil
			}
			return calls(call("a", "look")), nil
		})
		var g sync.WaitGroup
		for _, tenant := range []string{"acme", "globex"} {
			g.Go(func() {
				if _, err := e.reg.Dispatch(e.as(tenant), e.ask("the word of "+tenant)); err != nil {
					e.t.Errorf("%s: a run of %s = %v", e.id, tenant, err)
				}
			})
		}
		g.Wait()
		e.ran("acme", e.ask("the next one"), harnesses.Done)
		for _, r := range e.requests() {
			said := all(r)
			if strings.Contains(said, "of acme") && strings.Contains(said, "of globex") || strings.Contains(said, "the next one") && strings.Contains(said, "the word of") {
				e.fail("a request holds the texts of two runs: %q", said)
			}
		}
	}},
	{"harnesses/dispose", func(e *env) {
		deftest.Dispose(e.t, e.Root, e.fiber)
		if got := e.reg.Inventory(); len(got) != 0 {
			e.fail("after the release of the harness the inventory is %v", got)
		}
		var w *harnesses.Wait
		if r, err := e.reg.Dispatch(e.as("acme"), e.ask("why")); !errors.As(err, &w) || w.Why != harnesses.NoHarness {
			e.fail("a run after the release of the harness = %+v, %v; want it to wait for the default one", r, err)
		}
	}},
}
