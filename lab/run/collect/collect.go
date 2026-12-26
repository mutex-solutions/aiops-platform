// SPDX-License-Identifier: Apache-2.0

// Package collect makes the record of a case-run, which the grader reads, out of a run as the
// product keeps it: its record, its steps and the checked answer (ADR-027 decisions 8 and 27). It
// opens no truth file and decides no outcome.
package collect

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// Run is a run of the product with what the runner knows of it beside.
type Run struct {
	Record *harnesses.Record
	Steps  []*harnesses.Written
	Tools  []tools.ToolSpec // that the run was offered, for the signal that each reads
	// Harness is the plugin id of the harness, whose name in the record is that of its row.
	Harness string
	// Alerting are the entities that the alerts of the incident name.
	Alerting []entity.Ref
}

// Offered are the first-party read tools with the signal that each reads, for a run whose specs nobody kept.
func Offered() []tools.ToolSpec {
	return []tools.ToolSpec{{Name: "tool-kubernetes-read", Signal: tools.Platform}, {Name: "tool-logs-query", Signal: tools.Logs},
		{Name: "tool-metrics-query", Signal: tools.Metrics}, {Name: "tool-traces-query", Signal: tools.Traces}}
}

// The doubt signals (09-c3-estate-and-troubleshooting.md section 5.1). The product computes them when
// an answer is read and keeps none, and so does this.
const (
	SuspectNotListed = "suspect-not-listed"
	NoReference      = "unresolved"
	NotAlerting      = "not-alerting"
	NoEvidence       = "no-evidence"
	NoConfidence     = "no-confidence"
)

// Into fills rec with the answer, the transcript, the harness and what the run used. The rest of
// rec is of the runner: which case-run it is, the alerts, the agents and the signals. The steps of
// an attempt that did not end are none of the run.
func (r Run) Into(rec *eval.Record) error {
	res := &r.Record.Result
	if res.StoppedBy == "" {
		return fmt.Errorf("the run %s has not ended", res.Run)
	}
	rec.Harness = eval.Harness{ID: r.Harness, Version: res.Version}
	rec.Transcript = []eval.Step{{Kind: "first-message", Text: harnesses.Text(r.Record.First)}}
	rec.Usage = eval.Usage{Seconds: r.Record.Closed.Sub(r.Record.Started).Seconds()}
	signals := map[string]tools.Signal{}
	for _, t := range r.Tools {
		signals[t.Name] = t.Signal
	}
	results := map[string]bool{}
	for _, s := range r.Steps {
		if s.Attempt != r.Record.Attempt {
			continue
		}
		switch {
		case s.ModelCall != nil:
			rec.Usage.Steps++
			if u := s.ModelCall.Usage; u != nil {
				rec.Usage.TokensIn += int(u.InputTokens)
				rec.Usage.TokensOut += int(u.OutputTokens)
			}
			continue // it has no text
		case s.ToolCall != nil:
			rec.Usage.ToolCalls++
		case s.ToolResult != nil:
			results[s.ToolResult.Result] = true
		}
		rec.Transcript = append(rec.Transcript, step(&s.Step, signals))
	}
	answer, err := r.answer(results)
	rec.Answer = answer
	return err
}

// step is one stored step with a text. What the model wrote is of the kind model: an answer, a message,
// the arguments of a call, and a call that the loop refused, whose note repeats its name and its fields.
func step(s *harnesses.Step, signals map[string]tools.Signal) eval.Step {
	switch {
	case s.ToolCall != nil:
		return eval.Step{Kind: "model", Tool: s.ToolCall.Name, Text: string(s.ToolCall.Args)}
	case s.ToolResult != nil:
		r := s.ToolResult
		out := eval.Step{Kind: "tool-result", Tool: r.Tool, Text: r.Body}
		if r.Seen != "" { // the model saw another text
			out.Text += "\n" + r.Seen
		}
		if ref := r.Reference; ref != nil {
			out.Text += "\n" + strings.Join([]string{ref.Operation, ref.Query, ref.Link}, " ")
		}
		if how, of := read(r), signals[r.Tool]; how != "" && of != "" {
			out.Read, out.Signal = how, string(of)
		}
		return out
	case s.Message != nil:
		return eval.Step{Kind: "model", Text: s.Message.Text}
	case s.Note != nil:
		kind := "note"
		if s.Note.Kind == harnesses.Notice && s.Note.Tool != "" { // a call that the loop did not make, by the name that the model wrote
			kind = "model"
		}
		return eval.Step{Kind: kind, Tool: s.Note.Tool, Text: strings.TrimSpace(string(s.Note.Kind) + " " + s.Note.By + "\n" + s.Note.Text)}
	}
	return eval.Step{Kind: "model", Text: s.Answer.Text}
}

// read says how the read of a signal ended. A call that was refused read none.
func read(r *harnesses.ToolResult) string {
	switch {
	case r.Status.Failure():
		return "failed"
	case r.Status != tools.OK:
		return ""
	}
	_, body, _ := strings.Cut(r.Body, "\n") // behind the id of the result
	if strings.TrimSpace(body) == "" || slices.Contains(strings.Split(body, "\n"), tools.Nothing) {
		return "empty"
	}
	return "ok"
}

// answer is the stored answer: nil where the run was cancelled, and the digest where it gave none.
func (r Run) answer(results map[string]bool) (*eval.Answer, error) {
	res := &r.Record.Result
	if res.Answer == nil {
		if res.Digest == "" {
			return nil, nil
		}
		return &eval.Answer{Text: res.Digest, Digest: true, Flags: []string{incidents.Incomplete}, StoppedBy: string(res.StoppedBy), Doubt: []string{}}, nil
	}
	checked := res.Checked
	if checked == nil || checked.Contract != incidents.RCAv1 {
		return nil, fmt.Errorf("the answer of the run %s is not of the contract %s: no row checked it", res.Run, incidents.RCAv1)
	}
	rca := &incidents.RCA{}
	if checked.Parsed != nil {
		if err := json.Unmarshal(checked.Parsed, rca); err != nil {
			return nil, fmt.Errorf("the checked answer of the run %s: %w", res.Run, err)
		}
	}
	return &eval.Answer{Text: res.Answer.Text, Kind: rca.RootCause.Kind, Reference: rca.Reference, Flags: checked.Flags,
		SuspectChange: rca.SuspectChangeID, SuspectListed: rca.SuspectListed, StoppedBy: string(res.StoppedBy), Doubt: r.doubt(rca, results)}, nil
}

func (r Run) doubt(a *incidents.RCA, results map[string]bool) []string {
	out := []string{}
	if a.SuspectChangeID != "" && !a.SuspectListed {
		out = append(out, SuspectNotListed)
	}
	if a.Reference == (entity.Ref{}) {
		out = append(out, NoReference)
	} else if !slices.Contains(r.Alerting, a.Reference) {
		out = append(out, NotAlerting)
	}
	if !slices.ContainsFunc(a.Evidence, func(e incidents.Evidence) bool { return results[e.Result] }) {
		out = append(out, NoEvidence)
	}
	if a.Confidence == nil {
		out = append(out, NoConfidence)
	}
	return out
}
