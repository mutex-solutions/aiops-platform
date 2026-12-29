// SPDX-License-Identifier: Apache-2.0

package harnesses_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{harnesses.Key}, Signed: []string{"run/answer"},
		Hooks:   []deftest.Hook{deftest.Waterfall(harnesses.FirstMessage.Waterfall, harnesses.Stages()...), deftest.Waterfall(harnesses.RunAnswer.Waterfall)},
		Provide: func(c *kernel.Context) error { return harnesses.Key.Provide(c, nil) }})
}

// The wire form carries every field of the Go types, under its name in snake case, but for what stays in the
// kernel process: the views of a run, which are callbacks, and whom the hooks reach. A duration says its unit,
// and a word that a language of an SDK keeps has a _.
func TestTheProtoCarriesEveryField(t *testing.T) {
	b, err := os.ReadFile("harnesses.proto")
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []any{harnesses.Descriptor{}, harnesses.Task{}, harnesses.Request{}, harnesses.RunHandle{}, harnesses.Block{}, harnesses.History{}, harnesses.Turn{}, harnesses.Budget{},
		harnesses.TierRange{}, harnesses.Step{}, harnesses.ModelCall{}, llmproviders.Usage{}, harnesses.ToolCall{}, harnesses.ToolResult{}, harnesses.Message{}, harnesses.Note{}, harnesses.Answer{}} {
		typ := reflect.TypeOf(x)
		_, body, ok := strings.Cut(string(b), "\nmessage "+typ.Name()+" {\n")
		if !ok {
			t.Errorf("the proto has no message %s", typ.Name())
			continue
		}
		body, _, _ = strings.Cut(body, "\n}")
		var got []string
		for _, l := range strings.Split(body, "\n") {
			if decl, _, ok := strings.Cut(l, " = "); ok && !strings.Contains(decl, "//") {
				got = append(got, strings.TrimSuffix(strings.TrimSuffix(decl[strings.LastIndex(decl, " ")+1:], "_nanos"), "_"))
			}
		}
		want := slices.DeleteFunc(fields(typ), func(f string) bool {
			return typ.Name() == "Request" && slices.Contains([]string{"tools", "model", "audience"}, f)
		})
		if !slices.Equal(got, want) {
			t.Errorf("the message %s has the fields %v, and the Go type %v", typ.Name(), got, want)
		}
	}
}

func fields(typ reflect.Type) (out []string) {
	for i := range typ.NumField() {
		if f := typ.Field(i); f.Anonymous {
			out = append(out, fields(f.Type)...)
		} else {
			out = append(out, snake(f.Name))
		}
	}
	return out
}

func snake(name string) string {
	var b strings.Builder
	for i, r := range name {
		if i > 0 && 'A' <= r && r <= 'Z' && !('A' <= name[i-1] && name[i-1] <= 'Z') {
			b.WriteByte('_')
		}
		b.WriteRune(r)
	}
	return strings.ToLower(b.String())
}

func TestBudgetOf(t *testing.T) {
	of := func(b tenants.RunBudget) harnesses.Budget { return harnesses.Budget{RunBudget: b} }
	asks := tenants.RunBudget{Steps: 12, ToolCalls: 25, InputTokens: 400_000, OutputTokens: 16_000, Deadline: 5 * time.Minute, WrapUp: time.Minute}
	reads := tenants.RunBudget{Steps: 20, ToolCalls: 50, InputTokens: 1_000_000, OutputTokens: 40_000, Deadline: 10 * time.Minute, WrapUp: 2 * time.Minute}
	limits := tenants.Limits{RunBudgets: map[string]tenants.RunBudget{"": {Steps: 7}, "incident/ask": {ToolCalls: 3, Deadline: 30 * time.Second}}}
	for _, c := range []struct {
		l     tenants.Limits
		agent string
		kind  harnesses.Kind
		want  harnesses.Budget
	}{
		{tenants.Limits{}, "incident", harnesses.Ask, of(asks)}, {tenants.Limits{}, "incident", harnesses.Investigate, of(reads)},
		{limits, "incident", harnesses.Investigate, of(tenants.RunBudget{Steps: 7, ToolCalls: 50, InputTokens: 1_000_000, OutputTokens: 40_000, Deadline: 10 * time.Minute, WrapUp: 2 * time.Minute})},
		{limits, "incident", harnesses.Ask, of(tenants.RunBudget{Steps: 12, ToolCalls: 3, InputTokens: 400_000, OutputTokens: 16_000, Deadline: 30 * time.Second, WrapUp: 15 * time.Second})},
	} {
		if got := harnesses.BudgetOf(c.l, c.agent, c.kind); got != c.want {
			t.Errorf("BudgetOf(%v, %s, %s) = %+v, want %+v", c.l.RunBudgets, c.agent, c.kind, got, c.want)
		}
	}
}

// The time that is kept for the last request follows what the requests of the run took, between what the
// budget says and half of the deadline.
func TestTheTimeOfTheLastRequest(t *testing.T) {
	for _, c := range []struct{ deadline, wrapUp, longest, want time.Duration }{
		{5 * time.Minute, time.Minute, 0, time.Minute}, {5 * time.Minute, time.Minute, 20 * time.Second, time.Minute}, {5 * time.Minute, time.Minute, 30 * time.Second, 90 * time.Second},
		{5 * time.Minute, time.Minute, 70 * time.Second, 150 * time.Second}, {4 * time.Second, 3 * time.Second, time.Minute, 3 * time.Second}, {0, 0, time.Minute, 0},
	} {
		if got := (harnesses.Budget{RunBudget: tenants.RunBudget{Deadline: c.deadline, WrapUp: c.wrapUp}}).Kept(c.longest); got != c.want {
			t.Errorf("of %s, with a wrap-up of %s, %s are kept after a request of %s, want %s", c.deadline, c.wrapUp, got, c.longest, c.want)
		}
	}
}

func TestPillarOf(t *testing.T) {
	rows := func(cfg map[string]any) composition.Generation {
		return composition.Generation{Rows: []composition.Row{{ID: "pillar-incident", State: kernel.Active, Config: cfg}, {ID: "pillar-incident:mine", State: kernel.Active}, {ID: "shared", State: kernel.Active}},
			Unmounted: []composition.Row{{ID: "off"}}}
	}
	kinds := func(first, answer string) map[string]any {
		return map[string]any{"signalKinds": []any{"alert"}, "tools": []any{"look"}, "kinds": map[string]any{"ask": map[string]any{"firstMessage": first, "answer": answer}}}
	}
	p, by, err := harnesses.PillarOf(rows(kinds("mine", "shared")), "incident", harnesses.Ask)
	if err != nil || by != (harnesses.KindRows{FirstMessage: "pillar-incident:mine", Answer: "shared"}) || !slices.Equal(p.Tools, []string{"look"}) {
		t.Errorf("PillarOf = %+v, %+v, %v; want the child of the group and the row beside it", p, by, err)
	}
	var w *harnesses.Wait
	if _, _, err := harnesses.PillarOf(rows(kinds("off", "")), "incident", harnesses.Ask); !errors.As(err, &w) || w.What != "off" {
		t.Errorf("a builder that is off = %v, want a Wait that names it", err)
	}
	said := kinds("", "")
	said["loop"] = map[string]any{"notices": map[string]any{"budget": "ENOUGH"}}
	if p, _, err := harnesses.PillarOf(rows(said), "incident", harnesses.Ask); err != nil || string(p.Loop) != `{"notices":{"budget":"ENOUGH"}}` {
		t.Errorf("what a pillar says of the loop is %s, %v", p.Loop, err)
	}
	said["loop"] = nil
	if p, _, err := harnesses.PillarOf(rows(said), "incident", harnesses.Ask); err != nil || p.Loop != nil {
		t.Errorf("a pillar with an empty loop says %s, %v", p.Loop, err)
	}
	for what, cfg := range map[string]map[string]any{"no kinds": {}, "a loop that is no object": {"loop": []any{"a"}, "kinds": map[string]any{"ask": map[string]any{}}}, "a tool that is no text": {"tools": []any{int64(1)}, "kinds": map[string]any{"ask": map[string]any{}}}} {
		if _, _, err := harnesses.PillarOf(rows(cfg), "incident", harnesses.Ask); !errors.Is(err, harnesses.ErrTask) {
			t.Errorf("a pillar with %s = %v, want ErrTask", what, err)
		}
	}
}

type shelf func(name string) (string, error)

func (shelf) Runbooks(context.Context, []map[string]string) (*content.Runbooks, error) {
	return nil, errors.New("nobody asks")
}

func (s shelf) Read(_ context.Context, name string) (*content.File, error) {
	text, err := s(name)
	if err != nil {
		return nil, err
	}
	return &content.File{Name: name, Data: []byte(text)}, nil
}

// The texts of a pillar are those of the files that it names, and a text that names none stays. No run
// has the name of a file for a persona: it waits for a file that cannot be read now, and is refused for
// one that is not there.
func TestTheTextsOfAPillar(t *testing.T) {
	const name = "personas/incident.md"
	load := func(from content.Content) (*harnesses.Pillar, error) {
		p := &harnesses.Pillar{Persona: name, OperatingRules: "Read notes.md, then\nanswer.md"}
		return p, p.Load(t.Context(), from)
	}
	p, err := load(shelf(func(name string) (string, error) { return "You are of " + name + "\n\n", nil }))
	if err != nil || p.Persona != "You are of "+name || p.OperatingRules != "Read notes.md, then\nanswer.md" {
		t.Errorf("Load = %+v, %v", p, err)
	}
	var none content.Content
	for what, from := range map[string]content.Content{"with nothing that serves it": none, "of a provider that leaves": shelf(func(string) (string, error) { return "", kernel.ErrInactive }), "that cannot be read": shelf(func(string) (string, error) { return "", content.ErrUnavailable })} {
		var w *harnesses.Wait
		if _, err := load(from); !errors.As(err, &w) || w.Why != harnesses.NoContent || w.What != name {
			t.Errorf("a file %s = %v, want a Wait that names it", what, err)
		}
	}
	if _, err := load(shelf(func(string) (string, error) { return "", content.ErrNotFound })); !errors.Is(err, harnesses.ErrTask) || !strings.Contains(err.Error(), name) {
		t.Errorf("a file that is not there = %v, want ErrTask", err)
	}
	away := errors.New("the directory of the tenants is away")
	if _, err := load(shelf(func(string) (string, error) { return "", away })); !errors.Is(err, away) {
		t.Errorf("another error = %v", err)
	}
}

func TestDigest(t *testing.T) {
	steps := []*harnesses.Step{{ModelCall: &harnesses.ModelCall{Request: 1}}, {ToolCall: &harnesses.ToolCall{Name: "look"}},
		{ToolResult: &harnesses.ToolResult{Result: "r1", Tool: "look", Status: tools.OK, Body: "SECRET", Reference: &tools.Reference{Query: "up\n== 0"}}},
		{ToolResult: &harnesses.ToolResult{CallID: "nobody"}}, {Message: &harnesses.Message{Text: "the disk is full"}}}
	want := "The run ended with no answer, after 1 requests to a model and 1 calls of tools.\n[r1] look: ok, up == 0\nIt last said: the disk is full\n"
	if got := harnesses.Digest(steps); got != want {
		t.Errorf("Digest = %q, want %q", got, want)
	}
	steps = append(steps, &harnesses.Step{Message: &harnesses.Message{Text: strings.Repeat("é", 9000)}})
	if got := harnesses.Digest(steps); len(got) > 8<<10 || !strings.HasSuffix(got, "[cut]") {
		t.Errorf("a long digest has %d bytes and ends in %q", len(got), got[len(got)-9:])
	}
}

// What a run without an answer hands on has the text of each result, whatever the length of the others, and
// no id that an answer could cite.
func TestReadSoFar(t *testing.T) {
	steps := []*harnesses.Step{{Message: &harnesses.Message{Text: "the disk is full"}}, {ToolResult: &harnesses.ToolResult{CallID: "nobody", Seen: "UNKNOWN"}}}
	for i := 1; i <= 100; i++ {
		body := fmt.Sprintf("[r%d]\nBODY%d ", i, i)
		if i%2 == 0 {
			body += strings.Repeat("é", 9000)
		}
		steps = append(steps, &harnesses.Step{ToolResult: &harnesses.ToolResult{Result: fmt.Sprint("r", i), Tool: "look", Status: tools.OK, Body: body, Reference: &tools.Reference{Query: "up\n== 0"}}})
	}
	got := harnesses.ReadSoFar(steps)
	if len(got) > 16<<10 || !strings.Contains(got, "incomplete") || !strings.Contains(got, "the disk is full") || strings.Contains(got, "[r") || strings.Contains(got, "UNKNOWN") {
		t.Errorf("ReadSoFar has %d bytes and begins with %.400q", len(got), got)
	}
	for i := 37; i <= 100; i++ {
		if !strings.Contains(got, fmt.Sprintf("\nlook: ok, up == 0\nBODY%d ", i)) {
			t.Errorf("ReadSoFar lacks the result %d of the last 64", i)
		}
	}
}

func TestHistoryOf(t *testing.T) {
	first := []harnesses.Block{{Text: "why?"}}
	task := harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Actor: "alice", Follows: "run-1"}
	for name, c := range map[string]struct {
		rec  harnesses.Record
		want string // the answer of the turn, "" for a refusal
	}{
		"an answer":                 {harnesses.Record{First: first, Result: harnesses.Result{StoppedBy: harnesses.Done, Answer: &harnesses.Answer{Text: "because"}}}, "because"},
		"what it read":              {harnesses.Record{First: first, ReadSoFar: "BODY", Result: harnesses.Result{StoppedBy: harnesses.Deadline}}, "BODY"},
		"a run that goes on":        {harnesses.Record{First: first}, ""},
		"a run that never began":    {harnesses.Record{ReadSoFar: "BODY", Result: harnesses.Result{StoppedBy: harnesses.Failed}}, ""},
		"no history of the harness": {harnesses.Record{First: first, ReadSoFar: "BODY", Opaque: []byte("half"), Result: harnesses.Result{StoppedBy: harnesses.Failed}}, "BODY"},
	} {
		c.rec.Task = harnesses.Task{Kind: task.Kind, Agent: task.Agent, Actor: task.Actor, Run: "run-1"}
		h, stays, err := harnesses.HistoryOf(&task, func(string) (*harnesses.Record, error) { return &c.rec, nil })
		if c.want == "" {
			if !errors.Is(err, harnesses.ErrTask) {
				t.Errorf("%s: HistoryOf = %+v, %v; want ErrTask", name, h, err)
			}
			continue
		}
		if err != nil || stays != nil || h.Opaque != nil || len(h.Turns) != 1 || h.Turns[0].Answer != c.want || harnesses.Text(h.Turns[0].FirstMessage) != "why?" {
			t.Errorf("%s: HistoryOf = %+v, %+v, %v; want the turn with %q", name, h, stays, err, c.want)
		}
	}
}

// slow is a registry of tools whose first call ends last.
type slow struct{ tools.Registry }

func (slow) Invoke(_ context.Context, _ tools.Run, r *tools.InvokeRequest) (*tools.InvokeResult, error) {
	if r.ID == "a" {
		time.Sleep(50 * time.Millisecond)
	}
	return &tools.InvokeResult{Status: tools.OK, Body: r.ID}, nil
}

type counted struct {
	tools.Registry
	made chan string
}

func (c counted) Invoke(_ context.Context, _ tools.Run, r *tools.InvokeRequest) (*tools.InvokeResult, error) {
	c.made <- r.ID
	return &tools.InvokeResult{Status: tools.OK, Body: "read"}, nil
}

type open struct{ llm.View }

func (open) Limits(llm.Tier) (llm.Limits, error) { return llm.Limits{}, llm.ErrTier }

// Calls that run side by side have the ids in the order in which their steps announced them, also
// where a harness gives one id twice.
func TestTheIdsOfResultsFollowTheCalls(t *testing.T) {
	var kept []*harnesses.Step
	l := harnesses.Start(t.Context(), harnesses.LiveRun{Leaves: t.Context(), Handle: harnesses.NewRunHandle("run-1"), Budget: harnesses.BudgetOf(tenants.Limits{}, "", harnesses.Ask), Tools: slow{}, Model: open{},
		Offered: []tools.ToolSpec{{Name: "look"}}, Keep: func(_ context.Context, s *harnesses.Step, _ string) error { kept = append(kept, s); return nil }, Dropped: func(string) {}})
	defer l.End()
	set := l.Views().Tools
	a, by, why, broken := l.Do(func(ctx context.Context, out harnesses.Sink) error {
		for round := range 2 {
			bodies := make([]string, 2)
			ended := make(chan error, 2)
			for i, id := range []string{"a", "b"} {
				if err := out.Send(&harnesses.Step{Run: "run-1", ToolCall: &harnesses.ToolCall{ID: id, Name: "look", Args: json.RawMessage(`{}`)}}); err != nil {
					return err
				}
				go func() {
					r, err := set.Invoke(ctx, &tools.InvokeRequest{ID: id, Name: "look", Args: json.RawMessage(`{}`)})
					if err == nil {
						bodies[i] = r.Body
						err = out.Send(&harnesses.Step{Run: "run-1", ToolResult: &harnesses.ToolResult{CallID: id, Seen: r.Body}})
					}
					ended <- err
				}()
			}
			if err := errors.Join(<-ended, <-ended); err != nil {
				return err
			}
			if want := []string{fmt.Sprintf("[r%d]\na", 2*round+1), fmt.Sprintf("[r%d]\nb", 2*round+2)}; !slices.Equal(bodies, want) {
				t.Errorf("the round %d gives %q, want %q", round, bodies, want)
			}
		}
		return out.Send(&harnesses.Step{Run: "run-1", Answer: &harnesses.Answer{Text: "x", StoppedBy: harnesses.Done}})
	})
	if a == nil || by != harnesses.Done || why != nil || broken != nil {
		t.Fatalf("Do = %+v, %s, %v, %v", a, by, why, broken)
	}
	for i, r := range l.Results() {
		if r.Result != fmt.Sprint("r", i+1) || r.Seen != "" {
			t.Errorf("the result %d is %+v", i+1, r)
		}
	}
	if len(l.Results()) != 4 || len(kept) != 9 {
		t.Errorf("the run has %d results and %d steps, want 4 and 9", len(l.Results()), len(kept))
	}
}

// A call is served only once its ToolCall step is written, also when Keep blocks or fails.
func TestACallIsServedOnceItsStepIsWritten(t *testing.T) {
	const run = "run-1"
	call := &tools.InvokeRequest{ID: "a", Name: "look", Args: json.RawMessage(`{}`)}
	step := func() *harnesses.Step {
		return &harnesses.Step{Run: run, ToolCall: &harnesses.ToolCall{ID: "a", Name: "look", Args: json.RawMessage(`{}`)}}
	}
	t.Run("blocked", func(t *testing.T) {
		made := make(chan string, 2)
		entered, release := make(chan struct{}), make(chan error, 1)
		l := harnesses.Start(t.Context(), harnesses.LiveRun{Leaves: t.Context(), Handle: harnesses.NewRunHandle(run), Budget: harnesses.BudgetOf(tenants.Limits{}, "", harnesses.Ask),
			Tools: counted{made: made}, Model: open{}, Offered: []tools.ToolSpec{{Name: "look"}},
			Keep: func(_ context.Context, s *harnesses.Step, _ string) error {
				if s.ToolCall != nil {
					close(entered)
					return <-release
				}
				return nil
			}, Dropped: func(string) {}})
		defer l.End()
		set := l.Views().Tools
		a, by, why, broken := l.Do(func(ctx context.Context, out harnesses.Sink) error {
			_, base := set.Invoke(ctx, &tools.InvokeRequest{ID: "none", Name: "look", Args: json.RawMessage(`{}`)})
			sent := make(chan error, 1)
			go func() { sent <- out.Send(step()) }()
			<-entered
			if r, err := set.Invoke(ctx, call); r != nil || !errors.Is(err, harnesses.ErrStep) || err.Error() != base.Error() {
				t.Errorf("the call before its step is written = %+v, %v; want the refusal of one that no step announced: %v", r, err, base)
			}
			if len(made) != 0 {
				t.Errorf("the tool was called %d times before its step was written", len(made))
			}
			release <- nil
			if err := <-sent; err != nil {
				return err
			}
			if r, err := set.Invoke(ctx, call); err != nil || r.Status != tools.OK || r.Body != "[r1]\nread" {
				t.Errorf("the call after its step was written = %+v, %v", r, err)
			}
			return out.Send(&harnesses.Step{Run: run, Answer: &harnesses.Answer{Text: "done", StoppedBy: harnesses.Done}})
		})
		if a == nil || by != harnesses.Done || why != nil || broken != nil {
			t.Fatalf("Do = %+v, %s, %v, %v", a, by, why, broken)
		}
		if len(made) != 1 {
			t.Errorf("the tool was called %d times, want once", len(made))
		}
	})
	t.Run("failed", func(t *testing.T) {
		away := errors.New("the store is away")
		made := make(chan string, 2)
		var l *harnesses.Live
		var set harnesses.ToolSet
		l = harnesses.Start(t.Context(), harnesses.LiveRun{Leaves: t.Context(), Handle: harnesses.NewRunHandle(run), Budget: harnesses.BudgetOf(tenants.Limits{}, "", harnesses.Ask),
			Tools: counted{made: made}, Model: open{}, Offered: []tools.ToolSpec{{Name: "look"}},
			Keep: func(_ context.Context, s *harnesses.Step, _ string) error {
				if s.ToolCall != nil {
					if r, err := set.Invoke(t.Context(), call); r != nil || !errors.Is(err, harnesses.ErrStep) {
						t.Errorf("the call while its step is not written = %+v, %v; want ErrStep", r, err)
					}
					return away
				}
				return nil
			}, Dropped: func(string) {}})
		set = l.Views().Tools
		a, _, _, broken := l.Do(func(ctx context.Context, out harnesses.Sink) error {
			err := out.Send(step())
			if !errors.Is(err, away) {
				t.Errorf("Send = %v, want the error of the store", err)
			}
			if r, err := set.Invoke(ctx, call); r != nil || !errors.Is(err, harnesses.ErrEnded) {
				t.Errorf("the call after a failed Keep = %+v, %v; want ErrEnded", r, err)
			}
			return err
		})
		if a != nil || !errors.Is(broken, away) {
			t.Fatalf("Do = %+v, %v; want no answer and the error of the store", a, broken)
		}
		if len(made) != 0 {
			t.Errorf("the tool was called %d times after a failed Keep", len(made))
		}
	})
}

// late is a registry of tools whose one call answers when the test lets it.
type late struct {
	tools.Registry
	entered, release chan struct{}
}

func (r late) Invoke(context.Context, tools.Run, *tools.InvokeRequest) (*tools.InvokeResult, error) {
	close(r.entered)
	<-r.release
	return &tools.InvokeResult{Status: tools.OK, Body: "read"}, nil
}

// A result counts for the checker once it has a step: a call that answers while its ToolResult step is
// written leaves that step without a result, and the run keeps no result of it.
func TestAResultCountsOnceItHasAStep(t *testing.T) {
	const run = "run-1"
	r := late{entered: make(chan struct{}), release: make(chan struct{})}
	done := make(chan struct{})
	l := harnesses.Start(t.Context(), harnesses.LiveRun{Leaves: t.Context(), Handle: harnesses.NewRunHandle(run), Budget: harnesses.BudgetOf(tenants.Limits{}, "", harnesses.Ask),
		Tools: r, Model: open{}, Offered: []tools.ToolSpec{{Name: "look"}},
		Keep: func(_ context.Context, s *harnesses.Step, _ string) error {
			if s.ToolResult != nil {
				close(r.release) // the call answers while its step is written
				<-done
			}
			return nil
		}, Dropped: func(string) {}})
	defer l.End()
	set := l.Views().Tools
	a, by, why, broken := l.Do(func(ctx context.Context, out harnesses.Sink) error {
		if err := out.Send(&harnesses.Step{Run: run, ToolCall: &harnesses.ToolCall{ID: "a", Name: "look", Args: json.RawMessage(`{}`)}}); err != nil {
			return err
		}
		go func() {
			_, _ = set.Invoke(ctx, &tools.InvokeRequest{ID: "a", Name: "look", Args: json.RawMessage(`{}`)})
			close(done) // the call has set its result when it returns
		}()
		<-r.entered
		if err := out.Send(&harnesses.Step{Run: run, ToolResult: &harnesses.ToolResult{CallID: "a", Status: tools.Timeout, Seen: "late"}}); err != nil {
			return err
		}
		return out.Send(&harnesses.Step{Run: run, Answer: &harnesses.Answer{Text: "done", StoppedBy: harnesses.Done}})
	})
	if a == nil || by != harnesses.Done || why != nil || broken != nil {
		t.Fatalf("Do = %+v, %s, %v, %v", a, by, why, broken)
	}
	var step *harnesses.ToolResult
	for _, s := range l.Steps() {
		if s.ToolResult != nil {
			step = s.ToolResult
		}
	}
	if step == nil || step.Result != "" {
		t.Errorf("the kept ToolResult step is %+v; want a step with no result of its own", step)
	}
	if got := l.Results(); len(got) != 0 {
		t.Errorf("the run has the results %v, want none: no step holds a result of the late call", got)
	}
}

// Whatever a store cannot write ends the run with the error of the store.
func TestAStoreThatIsAwayEndsTheRun(t *testing.T) {
	away := errors.New("the store is away")
	l := harnesses.Start(t.Context(), harnesses.LiveRun{Leaves: t.Context(), Handle: harnesses.NewRunHandle("run-1"), Budget: harnesses.BudgetOf(tenants.Limits{}, "", harnesses.Ask), Model: open{},
		Keep: func(context.Context, *harnesses.Step, string) error { return away }, Dropped: func(string) {}})
	a, _, _, broken := l.Do(func(ctx context.Context, out harnesses.Sink) error {
		_ = out.Send(&harnesses.Step{Run: "run-1", Message: &harnesses.Message{Text: "so far"}})
		<-ctx.Done()
		return out.Send(&harnesses.Step{Run: "run-1", Answer: &harnesses.Answer{Text: "x", StoppedBy: harnesses.Done}})
	})
	if a != nil || !errors.Is(broken, away) {
		t.Errorf("Do = %+v, %v; want no answer and the error of the store", a, broken)
	}
}

func TestWaits(t *testing.T) {
	now := time.Unix(0, 0)
	for _, c := range []struct {
		err  error
		want harnesses.Wait
	}{
		{fmt.Errorf("run: %w", llm.ErrPaused), harnesses.Wait{Why: harnesses.Paused, After: time.Minute}}, {llm.ErrSuspended, harnesses.Wait{Why: harnesses.Suspended, After: time.Minute}},
		{&llm.Budget{Unit: llm.Runs, Amount: 5, Resets: now.Add(time.Hour)}, harnesses.Wait{Why: harnesses.NoBudget, What: "5 runs", After: time.Hour}},
		{&llmproviders.Overloaded{RetryAfter: 2 * time.Minute}, harnesses.Wait{Why: harnesses.NoModel, After: 2 * time.Minute}},
	} {
		if got := harnesses.Waits(c.err, now); got == nil || *got != c.want {
			t.Errorf("Waits(%v) = %+v, want %+v", c.err, got, c.want)
		}
	}
	if got := harnesses.Waits(errors.New("else"), now); got != nil {
		t.Errorf("Waits of any other error = %+v, want none", got)
	}
}

// A process finds its run by the id, or without one where it has a single run. Of two and no name none is
// guessed (ADR-004 decision 4).
func TestLeasedGuessesNoRun(t *testing.T) {
	h, _ := tenants.FromContext(tenantsfake.As(t.Context(), "acme"))
	run := func(id, instance string) *harnesses.Live {
		l := harnesses.Start(t.Context(), harnesses.LiveRun{Leaves: t.Context(), Handle: harnesses.NewRunHandle(id), Instance: instance, Tenant: h, Budget: harnesses.BudgetOf(tenants.Limits{}, "", harnesses.Ask), Model: open{}})
		t.Cleanup(l.End)
		return l
	}
	one, two, other := run("run-1", "process"), run("run-2", "process"), run("run-3", "")
	lives := []*harnesses.Live{one, two, other}
	if v, err := harnesses.Leased(lives, h, "process", "run-2"); err != nil || v.Run != "run-2" {
		t.Errorf("Leased of a run by its id = %+v, %v", v, err)
	}
	if v, err := harnesses.Leased(lives, h, "process", ""); !errors.Is(err, harnesses.ErrEnded) {
		t.Errorf("Leased of one of two runs = %+v, %v; want ErrEnded", v, err)
	}
	if v, err := harnesses.Leased(lives, h, "", "run-3"); !errors.Is(err, harnesses.ErrEnded) {
		t.Errorf("Leased of a run in this process = %+v, %v; want ErrEnded", v, err)
	}
	two.End()
	if v, err := harnesses.Leased(lives, h, "process", ""); err != nil || v.Run != "run-1" {
		t.Errorf("Leased of the run that is left = %+v, %v", v, err)
	}
}

// A row that nobody could read the switch of is no row that is on: a run of a pillar that the tenant has
// turned off would begin.
func TestARowThatNobodyCanReadIsNotOn(t *testing.T) {
	dir, p := tenantsfake.New()
	var read tenants.Tenants
	kerneltest.Mount(kerneltest.New(t), p, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(tenants.Key)},
		Apply: func(c *kernel.Context, _ any) error { read = tenants.Key.Of(c); return nil }}))
	rows, ctx := harnesses.KindRows{Answer: "pillar-incident:mine"}, tenantsfake.As(t.Context(), "acme")
	if err := rows.On(ctx, read, "incident"); err != nil {
		t.Fatalf("On with every row enabled = %v", err)
	}
	dir.Break()
	if err := rows.On(ctx, read, "incident"); err == nil || harnesses.Waits(err, time.Now()) != nil {
		t.Errorf("On where the directory cannot read = %v, want its error", err)
	}
}

// view is a llm.View whose requests end as a test says.
type view struct {
	open
	stream func(ctx context.Context, out llmproviders.ChunkSink) error
}

func (v view) Stream(ctx context.Context, _ llm.Tier, _ *llm.Request, out llmproviders.ChunkSink) error {
	return v.stream(ctx, out)
}

func (view) Report(context.Context, int, llmproviders.Usage) error { return nil }

// costs is what the first turn of a run has cost its follow-up, in which the harness makes one request of
// 100 tokens that ends as stream does, and says what it counted.
func costs(t testing.TB, stream func(ctx context.Context, out llmproviders.ChunkSink) error, says *llmproviders.Usage) (in, out int64) {
	t.Helper()
	ask := &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: strings.Repeat("a", 300)}}}
	h, _ := tenants.FromContext(tenantsfake.As(t.Context(), "acme"))
	all := harnesses.BudgetOf(tenants.Limits{}, "", harnesses.Ask)
	l := harnesses.Start(t.Context(), harnesses.LiveRun{Leaves: t.Context(), Handle: harnesses.NewRunHandle("run-1"), Tenant: h, Budget: all, Model: view{stream: stream},
		Keep: func(context.Context, *harnesses.Step, string) error { return nil }, Dropped: func(string) {}})
	var got []harnesses.Budget
	_, err := l.Play(harnesses.Play{Task: harnesses.Task{Kind: harnesses.Ask}, Is: &harnesses.Descriptor{}, Pillar: &harnesses.Pillar{},
		First: func(context.Context, *harnesses.First) ([]harnesses.Block, error) { return nil, nil },
		Judge: func(context.Context, *harnesses.Check) (*harnesses.Checked, error) {
			return &harnesses.Checked{FollowUp: "MORE"}, nil
		},
		Told: func(context.Context, []harnesses.Block) error { return nil },
		Call: func(ctx context.Context, r *harnesses.Request, out harnesses.Sink) error {
			if got = append(got, r.Budget); len(got) == 1 {
				soon, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
				_ = r.Model.Stream(soon, llm.Standard, ask, &llmproviders.Collector{})
				if err := out.Send(&harnesses.Step{Run: "run-1", ModelCall: &harnesses.ModelCall{Request: 1, Usage: says, Took: 30 * time.Second}}); err != nil {
					return err
				}
			}
			return out.Send(&harnesses.Step{Run: "run-1", Answer: &harnesses.Answer{Text: "x", StoppedBy: harnesses.Done}})
		}})
	if err != nil || len(got) != 2 {
		t.Fatalf("the run has %d turns, %v; want two", len(got), err)
	}
	if got[1].WrapUp != 90*time.Second {
		t.Errorf("behind a request of 30 s the follow-up keeps %s for its last one, want 90 s", got[1].WrapUp)
	}
	return all.InputTokens - got[1].InputTokens, all.OutputTokens - got[1].OutputTokens
}

// A follow-up has the budget that the gateway still has for its run: a request counts with the figure of
// the provider or of the harness, and with its estimate where there is none, as the gateway charges it. One
// that no model worked on costs nothing.
func TestWhatAFollowUpHasLeft(t *testing.T) {
	whole := &llmproviders.Chunk{Text: strings.Repeat("b", 60), Finish: llmproviders.FinishStop}
	counted := *whole
	counted.Usage = &llmproviders.Usage{InputTokens: 70, OutputTokens: 9}
	for name, c := range map[string]struct {
		stream  func(ctx context.Context, out llmproviders.ChunkSink) error
		says    *llmproviders.Usage // the harness
		in, out int64
	}{
		"counted by the provider": {func(_ context.Context, out llmproviders.ChunkSink) error { return out.Send(&counted) }, counted.Usage, 70, 9},
		"counted, and not told":   {func(_ context.Context, out llmproviders.ChunkSink) error { return out.Send(&counted) }, nil, 70, 9},
		"counted by the harness":  {func(_ context.Context, out llmproviders.ChunkSink) error { return out.Send(whole) }, &llmproviders.Usage{InputTokens: 130, OutputTokens: 30}, 130, 30},
		"counted by nobody":       {func(_ context.Context, out llmproviders.ChunkSink) error { return out.Send(whole) }, nil, 100, 20},
		"given up":                {func(ctx context.Context, _ llmproviders.ChunkSink) error { <-ctx.Done(); return ctx.Err() }, nil, 100, 0},
		"a failure of the model":  {func(context.Context, llmproviders.ChunkSink) error { return errors.New("it broke") }, nil, 100, 0},
		"past a cap":              {func(context.Context, llmproviders.ChunkSink) error { return &llm.Cap{Name: llm.CapContext} }, nil, 0, 0},
		"past the budget":         {func(context.Context, llmproviders.ChunkSink) error { return &llm.Budget{Unit: llm.Runs} }, nil, 0, 0},
		"refused by the model":    {func(context.Context, llmproviders.ChunkSink) error { return llmproviders.ErrRequest }, nil, 0, 0},
		"with no room at a model": {func(context.Context, llmproviders.ChunkSink) error { return &llmproviders.Overloaded{} }, nil, 0, 0},
		"that no model worked on": {func(context.Context, llmproviders.ChunkSink) error { return llmproviders.ErrUntaken }, nil, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			if in, out := costs(t, c.stream, c.says); in != c.in || out != c.out {
				t.Errorf("the first turn has cost the follow-up %d tokens in and %d out, want %d and %d", in, out, c.in, c.out)
			}
		})
	}
}

// A request has a token at least, so a figure of none is no figure.
func TestACountOfZeroIsNone(t *testing.T) {
	in, out := costs(t, func(_ context.Context, out llmproviders.ChunkSink) error {
		return out.Send(&llmproviders.Chunk{Text: strings.Repeat("b", 60), Finish: llmproviders.FinishStop, Usage: &llmproviders.Usage{}})
	}, &llmproviders.Usage{})
	if in != 100 || out != 20 {
		t.Errorf("the first turn has cost the follow-up %d tokens in and %d out, want the estimate, 100 and 20", in, out)
	}
}
