// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
)

// departing is a harness with departures.
func departing(id string, ds ...harnesses.Departure) harnesses.Descriptor {
	d := is(id)
	d.Departures = ds
	return d
}

// asks makes one request to the model of the run.
func asks(ctx context.Context, req *harnesses.Request) error {
	return req.Model.Stream(ctx, req.Tiers.Lowest, &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "why"}}}, &llmproviders.Collector{})
}

// looks calls the tool look as a harness has to, with a step before the call and one with its result.
func looks(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	call := &harnesses.ToolCall{ID: "a", Name: "look", Args: json.RawMessage(`{}`)}
	if err := out.Send(&harnesses.Step{Run: req.Run.ID, ToolCall: call}); err != nil {
		return err
	}
	if _, err := req.Tools.Invoke(ctx, &tools.InvokeRequest{ID: call.ID, Name: call.Name, Args: call.Args}); err != nil {
		return err
	}
	return out.Send(&harnesses.Step{Run: req.Run.ID, ToolResult: &harnesses.ToolResult{CallID: call.ID}})
}

func (e *env) because() {
	e.model(func(context.Context, int, *llmproviders.CompletionRequest) (*llmproviders.Message, error) {
		return text("because"), nil
	})
}

// departures are the cases of what makes each departure good. That of best-effort-cancel is the case of a
// harness that does not return, which holds for every harness.
var departures = []check{
	{"harnesses/guard-instance-key", func(e *env) {
		// With no key no run starts. With one a run at a time does, and a process finds its run by the
		// instance: no other run, no other tenant, and none that is over.
		e.tool("look", nil)
		d := departing("one", harnesses.InstanceKey)
		d.Instance = "process-1"
		entered, release := make(chan string), make(chan struct{})
		e.harness(e.site.Default, d, func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			if req.Task.Question == "hold" {
				entered <- req.Run.ID
				<-release
			}
			return says("one")(ctx, req, out)
		})
		e.waits("acme", e.ask("why"), harnesses.NoKey)
		e.keys(e.site.Default)
		e.ran("acme", e.ask("why"), harnesses.Done)
		t := e.ask("hold")
		ended := make(chan error, 1)
		go func() { _, err := e.reg.Dispatch(e.as("acme"), t); ended <- err }()
		run := <-entered
		e.waits("acme", e.ask("why"), harnesses.Busy)
		e.ran("globex", e.ask("why"), harnesses.Done)
		for what, bad := range map[string][3]string{"another tenant": {"globex", d.Instance, run}, "another instance": {"acme", "process-2", run}, "another run": {"acme", d.Instance, "run-of-nobody"}, "no instance": {"acme", "", run}} {
			if v, err := e.reg.Leased(e.as(bad[0]), bad[1], bad[2]); !errors.Is(err, harnesses.ErrEnded) {
				e.fail("Leased for %s = %+v, %v; want ErrEnded", what, v, err)
			}
		}
		for _, id := range []string{run, ""} {
			v, err := e.reg.Leased(e.as("acme"), d.Instance, id)
			if err != nil || v.Run != run || v.Tenant.Tenant() != "acme" || len(v.Tools.Specs()) != 1 {
				e.fail("Leased for the run %q = %+v, %v", id, v, err)
			}
			r, err := v.Tools.Invoke(e.t.Context(), &tools.InvokeRequest{ID: "chosen", Name: "look", Args: json.RawMessage(`{}`)})
			if err != nil || !strings.Contains(r.Body, "look of acme") {
				e.fail("a call from outside = %+v, %v", r, err)
			}
			if r, err = v.Tools.Invoke(e.t.Context(), &tools.InvokeRequest{Name: "another", Args: json.RawMessage(`{}`)}); err != nil || r.Status != tools.Refused {
				e.fail("a call of a tool outside the set = %+v, %v; want it refused", r, err)
			}
		}
		held, _ := e.reg.Leased(e.as("acme"), d.Instance, "")
		close(release)
		if err := <-ended; err != nil {
			e.fail("the run = %v", err)
		}
		if _, err := held.Tools.Invoke(e.t.Context(), &tools.InvokeRequest{Name: "look", Args: json.RawMessage(`{}`)}); !errors.Is(err, harnesses.ErrEnded) {
			e.fail("a call behind the run = %v, want ErrEnded", err)
		}
		if _, err := e.reg.Leased(e.as("acme"), d.Instance, ""); !errors.Is(err, harnesses.ErrEnded) {
			e.fail("Leased behind the run = %v, want ErrEnded", err)
		}
		var said []string
		for _, s := range e.steps("acme", t.Run) {
			switch {
			case s.ToolCall != nil:
				said = append(said, "call "+s.ToolCall.Name+" "+s.ToolCall.Result)
			case s.ToolResult != nil:
				said = append(said, "result "+string(s.ToolResult.Status)+" "+s.ToolResult.Result)
			}
		}
		if want := []string{"call look r1", "result ok r1", "call another r2", "result refused r2", "call look r3", "result ok r3", "call another r4", "result refused r4"}; !slices.Equal(said, want) {
			e.fail("the calls from outside are the steps %q, want %q", said, want)
		}
	}},
	{"harnesses/guard-opaque-history", func(e *env) {
		// The history in the form of the harness goes into the next turn, of the run and of the
		// conversation, which stays with that harness and that version.
		got := make(chan string, 8)
		do := func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			got <- string(req.History.Opaque)
			return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: "one", StoppedBy: harnesses.Done, Opaque: []byte(string(req.History.Opaque) + "+" + req.Task.Question)}})
		}
		d := departing("one", harnesses.OpaqueHistory)
		f := e.harness("one", d, do)
		e.harness(e.site.Default, is("default"), says("default"))
		e.pillar(map[string]any{"harness": "one"})
		first := e.ask("a")
		e.ran("acme", first, harnesses.Done)
		e.pillar(map[string]any{})
		next := func(want harnesses.StoppedBy) *harnesses.Task {
			t := e.ask("b")
			t.Follows = first.Run
			if want != "" {
				if r := e.ran("acme", t, want); r.Harness != "one" {
					e.fail("the conversation goes on with %s", r.Harness)
				}
			}
			return t
		}
		next(harnesses.Done)
		if a, b := <-got, <-got; a != "" || b != "+a" {
			e.fail("the harness got the histories %q and %q", a, b)
		}
		if rec, err := e.reg.Get(e.as("acme"), first.Run); err != nil || rec.Opaque != nil {
			e.fail("Get shows the history of the harness: %v", err)
		}
		deftest.Dispose(e.t, e.Root, f)
		e.waits("acme", next(""), harnesses.NoHarness)
		d.Version = "2.0.0"
		e.harness("one", d, do)
		if r, err := e.reg.Dispatch(e.as("acme"), next("")); !errors.Is(err, harnesses.ErrTask) {
			e.fail("a conversation of another version of its harness = %+v, %v; want ErrTask", r, err)
		}
	}},
	{"harnesses/guard-wrapped-prompt", func(e *env) {
		// The run has the digest of what a model first got, and says that the texts may have changed.
		e.because()
		e.harness(e.site.Default, departing("one", harnesses.WrappedPrompt), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			return errors.Join(asks(ctx, req), says("one")(ctx, req, out))
		})
		t := e.ask("why")
		r := e.ran("acme", t, harnesses.Done)
		if want := (&llm.Request{Messages: e.requests()[0].Messages}).Digest(); r.FirstRequest != want || !slices.Equal(r.Departures, []harnesses.Departure{harnesses.WrappedPrompt}) {
			e.fail("the run is marked %v with the digest %q, want %q", r.Departures, r.FirstRequest, want)
		}
		if rec, err := e.reg.Get(e.as("acme"), t.Run); err != nil || rec.Result.FirstRequest != r.FirstRequest || len(rec.Result.Departures) != 1 {
			e.fail("the record of the run is %+v, %v", rec, err)
		}
	}},
	{"harnesses/guard-no-model-steps", func(e *env) {
		// What the gateway counted stands for the steps that are not there.
		e.because()
		e.harness(e.site.Default, departing("one", harnesses.NoModelSteps), func(ctx context.Context, req *harnesses.Request, _ harnesses.Sink) error {
			return errors.Join(asks(ctx, req), asks(ctx, req), errors.New("no answer"))
		})
		if r := e.ran("acme", e.ask("why"), harnesses.Failed); r.Requests != 2 || !strings.Contains(r.Digest, "after 2 requests") {
			e.fail("a run with two requests = %+v", r)
		}
	}},
	{"harnesses/guard-advisory-steps", func(e *env) {
		// Where the gateway refuses a harness that goes on past the ceiling, the run is cut there and has
		// not failed.
		e.harness(e.site.Default, departing("one", harnesses.AdvisorySteps), func(context.Context, *harnesses.Request, harnesses.Sink) error {
			return errors.Join(errors.New("the process ended the run"), &llm.Cap{Name: llm.CapSteps, Limit: "6"})
		})
		if r := e.ran("acme", e.ask("why"), harnesses.Steps); !r.StoppedBy.Partial() || r.Digest == "" {
			e.fail("a run past its ceiling = %+v, want it incomplete with its digest", r)
		}
	}},
	{"harnesses/guard-no-answer-schema", func(e *env) {
		// The schema is the last block as a text, an answer that is an object of JSON is read as one, and
		// what the checker asks for once more is the one repair.
		e.checks(func(x *harnesses.Check, got *harnesses.Checked) {
			if x.Answer != nil && x.Answer.JSON == nil {
				got.FollowUp = "Answer as one JSON object."
			}
		})
		turns := make(chan *harnesses.Request, 4)
		e.harness(e.site.Default, departing("one", harnesses.NoAnswerSchema), func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
			turns <- req
			if len(turns) == 1 {
				return says("It was the disk.")(ctx, req, out)
			}
			return says(`{"summary": "It was the disk."}`)(ctx, req, out)
		})
		r := e.ran("acme", e.ask("why"), harnesses.Done)
		first, second := <-turns, <-turns
		if last := first.FirstMessage[len(first.FirstMessage)-1]; first.Answer != nil || !strings.HasSuffix(last.Text, schema) || second.Answer != nil {
			e.fail("the harness got the schema %s and the last block %q", first.Answer, last.Text)
		}
		if string(r.Answer.JSON) != `{"summary": "It was the disk."}` {
			e.fail("the answer is %+v, want its object", r.Answer)
		}
	}},
	{"harnesses/guard-native-reads", func(e *env) {
		// Questions are for a person who may read all that the harness reads. Those of another go to the
		// default one, and a run that no question started stays.
		d := departing("reads", harnesses.NativeReads)
		d.Reads = []tenants.Permission{tenants.IncidentsView, tenants.AuditRead}
		f := e.harness("reads", d, says("reads"))
		e.harness(e.site.Default, is("default"), says("default"))
		e.pillar(map[string]any{"harness": "reads"})
		if r := e.ran("acme", e.ask("why"), harnesses.Done); r.Harness != e.site.Default || r.Instead != "reads" || len(r.Departures) != 0 {
			e.fail("the question of a viewer = %+v, want the default harness", r)
		}
		nobody := e.ask("why")
		nobody.Actor = ""
		if r, err := e.reg.Dispatch(e.as("acme"), nobody); err != nil || r.Harness != e.site.Default {
			e.fail("a question of nobody = %+v, %v; want the default harness", r, err)
		}
		of := e.ask("")
		of.Kind, of.Subject = harnesses.Investigate, "service:a"
		if r := e.ran("acme", of, harnesses.Done); r.Harness != "reads" || !slices.Contains(r.Departures, harnesses.NativeReads) {
			e.fail("a run of the platform = %+v, want it on the harness, and marked", r)
		}
		deftest.Dispose(e.t, e.Root, f)
		d.Reads = d.Reads[:1]
		e.harness("reads", d, says("reads"))
		if r := e.ran("acme", e.ask("why"), harnesses.Done); r.Harness != "reads" {
			e.fail("the question of a person who may read it all = %+v", r)
		}
	}},
}
