// SPDX-License-Identifier: Apache-2.0

package collect_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
	"github.com/mutex-solutions/aiops-platform/lab/run/collect"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

func ref(t *testing.T, s string) entity.Ref {
	t.Helper()
	r, err := entity.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// run is a run of the second attempt, whose first was cut off after a read.
func run(checked *harnesses.Checked, res harnesses.Result) collect.Run {
	at := time.Date(2027, 1, 12, 9, 0, 0, 0, time.UTC)
	res.Run, res.Harness, res.Version, res.Checked = "run-1", "harness-native", "0.1.0", checked
	r := collect.Run{Harness: "aiops/harness-native", Record: &harnesses.Record{Attempt: 2, Started: at, Closed: at.Add(90 * time.Second), First: []harnesses.Block{{Text: "one"}, {Text: "two"}}, Result: res},
		Tools: []tools.ToolSpec{{Name: "logs", Signal: tools.Logs}, {Name: "who"}}}
	add := func(attempt int, s harnesses.Step) {
		r.Steps = append(r.Steps, &harnesses.Written{Seq: int64(len(r.Steps) + 1), Attempt: attempt, Step: s})
	}
	add(1, harnesses.Step{ToolResult: &harnesses.ToolResult{Result: "r9", Tool: "logs", Status: tools.OK, Body: "[r9]\nof the first attempt"}})
	add(2, harnesses.Step{ModelCall: &harnesses.ModelCall{Request: 1, Usage: &llmproviders.Usage{InputTokens: 100, OutputTokens: 20}}})
	add(2, harnesses.Step{Message: &harnesses.Message{Text: "I look."}})
	add(2, harnesses.Step{ToolCall: &harnesses.ToolCall{Name: "logs", Args: json.RawMessage(`{"q":"x"}`)}})
	add(2, harnesses.Step{ToolResult: &harnesses.ToolResult{Result: "r1", Tool: "logs", Status: tools.OK, Body: "[r1]\na line", Seen: "[r1]\nshort", Reference: &tools.Reference{Operation: "lines", Query: "x", Link: "https://example.com/x"}}})
	for _, body := range []string{"[r2]\nread to 09:00\nNothing matched.\n", "[r3]\n", "[r4]\nNothing matched. Or so says a line."} {
		add(2, harnesses.Step{ToolResult: &harnesses.ToolResult{Result: strings.Trim(body[:4], "[]"), Tool: "logs", Status: tools.OK, Body: body}})
	}
	add(2, harnesses.Step{ToolResult: &harnesses.ToolResult{Result: "r5", Tool: "logs", Status: tools.Timeout, Body: "[r5]\nlate"}})
	add(2, harnesses.Step{ToolResult: &harnesses.ToolResult{Result: "r6", Tool: "logs", Status: tools.Refused, Body: "[r6]\nno"}})
	add(2, harnesses.Step{ToolResult: &harnesses.ToolResult{Result: "r7", Tool: "who", Status: tools.OK, Body: "[r7]\nnobody"}})
	add(2, harnesses.Step{Note: &harnesses.Note{Kind: harnesses.Notice, By: "loop-budget", Text: "near"}})
	// A call that the loop did not make: the name and the field are words of the model.
	add(2, harnesses.Step{Note: &harnesses.Note{Kind: harnesses.Notice, By: "harness-native", Tool: "mesh-injector", Text: "name: is none of the tools logs, who"}})
	add(2, harnesses.Step{Note: &harnesses.Note{Kind: harnesses.ToolWithdrawn, By: "loop-tool-failures", Tool: "logs"}})
	add(2, harnesses.Step{ModelCall: &harnesses.ModelCall{Request: 2}})
	if res.Answer != nil {
		add(2, harnesses.Step{Answer: res.Answer})
	}
	return r
}

func parsed(t *testing.T, a incidents.RCA) *harnesses.Checked {
	t.Helper()
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return &harnesses.Checked{Contract: incidents.RCAv1, Parsed: b}
}

func TestARecordOfARun(t *testing.T) {
	sure := 0.8
	a := incidents.RCA{Reference: ref(t, "cluster:east"), Evidence: []incidents.Evidence{{Result: "r1"}}, SuspectChangeID: "chg-1", SuspectListed: true, Confidence: &sure}
	a.RootCause.Kind = "cluster"
	r := run(parsed(t, a), harnesses.Result{StoppedBy: harnesses.Done, Answer: &harnesses.Answer{Text: "TEXT", StoppedBy: harnesses.Done}})
	r.Alerting = []entity.Ref{a.Reference}
	rec := eval.Record{Signals: []string{"logs"}}
	if err := r.Into(&rec); err != nil {
		t.Fatal(err)
	}
	want := eval.Record{Signals: []string{"logs"}, Usage: eval.Usage{Steps: 2, ToolCalls: 1, TokensIn: 100, TokensOut: 20, Seconds: 90},
		Answer: &eval.Answer{Text: "TEXT", Kind: "cluster", Reference: a.Reference, SuspectChange: "chg-1", SuspectListed: true, StoppedBy: "done", Doubt: []string{}},
		Transcript: []eval.Step{{Kind: "first-message", Text: "one\n\ntwo"}, {Kind: "model", Text: "I look."}, {Kind: "model", Tool: "logs", Text: `{"q":"x"}`},
			{Kind: "tool-result", Tool: "logs", Text: "[r1]\na line\n[r1]\nshort\nlines x https://example.com/x", Signal: "logs", Read: "ok"},
			{Kind: "tool-result", Tool: "logs", Text: "[r2]\nread to 09:00\nNothing matched.\n", Signal: "logs", Read: "empty"},
			{Kind: "tool-result", Tool: "logs", Text: "[r3]\n", Signal: "logs", Read: "empty"},
			{Kind: "tool-result", Tool: "logs", Text: "[r4]\nNothing matched. Or so says a line.", Signal: "logs", Read: "ok"},
			{Kind: "tool-result", Tool: "logs", Text: "[r5]\nlate", Signal: "logs", Read: "failed"},
			{Kind: "tool-result", Tool: "logs", Text: "[r6]\nno"}, {Kind: "tool-result", Tool: "who", Text: "[r7]\nnobody"},
			{Kind: "note", Text: "notice loop-budget\nnear"}, {Kind: "model", Tool: "mesh-injector", Text: "notice harness-native\nname: is none of the tools logs, who"},
			{Kind: "note", Tool: "logs", Text: "tool-withdrawn loop-tool-failures"}, {Kind: "model", Text: "TEXT"}}}
	want.Harness = eval.Harness{ID: "aiops/harness-native", Version: "0.1.0"}
	if !reflect.DeepEqual(rec, want) {
		t.Errorf("the record is\n%+v\nwant\n%+v\nwith the answer %+v", rec, want, rec.Answer)
	}
}

// The doubt signals of 09 section 5.1, each alone and all of them.
func TestDoubt(t *testing.T) {
	sure, here := 0.8, ref(t, "cluster:east")
	good := incidents.RCA{Reference: here, Evidence: []incidents.Evidence{{Result: "r1"}}, Confidence: &sure}
	for name, c := range map[string]struct {
		change func(*incidents.RCA)
		want   []string
	}{
		"none":                           {func(*incidents.RCA) {}, []string{}},
		"a change that is on no list":    {func(a *incidents.RCA) { a.SuspectChangeID = "chg-9" }, []string{collect.SuspectNotListed}},
		"no reference":                   {func(a *incidents.RCA) { a.Reference = entity.Ref{} }, []string{collect.NoReference}},
		"what raised no alert":           {func(a *incidents.RCA) { a.Reference = ref(t, "cluster:west") }, []string{collect.NotAlerting}},
		"evidence that is not there":     {func(a *incidents.RCA) { a.Evidence[0].Result = "r8" }, []string{collect.NoEvidence}},
		"evidence of an earlier attempt": {func(a *incidents.RCA) { a.Evidence[0].Result = "r9" }, []string{collect.NoEvidence}},
		"no confidence":                  {func(a *incidents.RCA) { a.Confidence = nil }, []string{collect.NoConfidence}},
		"everything":                     {func(a *incidents.RCA) { *a = incidents.RCA{SuspectChangeID: "chg-9"} }, []string{collect.SuspectNotListed, collect.NoReference, collect.NoEvidence, collect.NoConfidence}},
	} {
		a := good
		a.Evidence = []incidents.Evidence{good.Evidence[0]}
		c.change(&a)
		r := run(parsed(t, a), harnesses.Result{StoppedBy: harnesses.Done, Answer: &harnesses.Answer{Text: "TEXT"}})
		r.Alerting = []entity.Ref{here}
		var rec eval.Record
		if err := r.Into(&rec); err != nil {
			t.Errorf("%s: %v", name, err)
		} else if !reflect.DeepEqual(rec.Answer.Doubt, c.want) {
			t.Errorf("%s: the doubt is %q, want %q", name, rec.Answer.Doubt, c.want)
		}
	}
}

// A run with no answer has its digest in the place of one, and one that was cancelled has nothing. A
// run that goes on, or whose answer nobody checked, is no record.
func TestARunWithNoAnswer(t *testing.T) {
	var rec eval.Record
	err := run(nil, harnesses.Result{StoppedBy: harnesses.Failed, Digest: "It read two things.", Failure: "the harness"}).Into(&rec)
	if want := (&eval.Answer{Text: "It read two things.", Digest: true, Flags: []string{"incomplete"}, StoppedBy: "failed", Doubt: []string{}}); err != nil || !reflect.DeepEqual(rec.Answer, want) {
		t.Errorf("the answer is %+v, %v; want %+v", rec.Answer, err, want)
	}
	rec = eval.Record{}
	if err := run(nil, harnesses.Result{StoppedBy: harnesses.Cancelled}).Into(&rec); err != nil || rec.Answer != nil || len(rec.Transcript) == 0 {
		t.Errorf("a run that was cancelled: %+v, %v", rec, err)
	}
	for name, r := range map[string]collect.Run{
		"a run that goes on":     run(nil, harnesses.Result{}),
		"an unchecked answer":    run(nil, harnesses.Result{StoppedBy: harnesses.Done, Answer: &harnesses.Answer{Text: "x"}}),
		"another contract":       run(&harnesses.Checked{Contract: "rca/v2"}, harnesses.Result{StoppedBy: harnesses.Done, Answer: &harnesses.Answer{Text: "x"}}),
		"an answer of no reader": run(&harnesses.Checked{Contract: incidents.RCAv1, Parsed: json.RawMessage(`[]`)}, harnesses.Result{StoppedBy: harnesses.Done, Answer: &harnesses.Answer{Text: "x"}}),
	} {
		if err := r.Into(&rec); err == nil {
			t.Errorf("%s gives a record", name)
		}
	}
	// What could not be read has a contract and nothing parsed.
	r := run(&harnesses.Checked{Contract: incidents.RCAv1, Flags: []string{"degraded"}}, harnesses.Result{StoppedBy: harnesses.Done, Answer: &harnesses.Answer{Text: "x"}})
	if err := r.Into(&rec); err != nil || rec.Answer == nil || len(rec.Answer.Flags) != 1 || rec.Answer.Kind != "" {
		t.Errorf("an answer that is degraded: %+v, %v", rec.Answer, err)
	}
}
