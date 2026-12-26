// SPDX-License-Identifier: Apache-2.0

package loop

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
)

// request makes the next request out of the plan. It and read are all that knows how a call is written:
// both are for the native calls of a model server. A text format, which ADR-052 decision 3 leaves
// open, is another pair of the two.
//
// What stands before the steps has the same bytes in each request of a run, so that a server can keep
// it: the rules, the persona, the turns before this one, the first message and the tools by their
// names. The schema of the answer goes with the last request, which has no tools, and with no other.
func (r *run) request(last bool) *llm.Request {
	p := &r.course.Plan
	q := &llm.Request{}
	if system := strings.TrimSpace(r.req.Rules + "\n\n" + r.req.Persona); system != "" {
		q.Messages = append(q.Messages, llmproviders.Message{Role: llmproviders.System, Text: system})
	}
	user := func(text string) { // two texts in a row are one message, since not every model takes two
		if n := len(q.Messages); n > 0 && q.Messages[n-1].Role == llmproviders.User {
			q.Messages[n-1].Text += "\n\n" + text
			return
		}
		q.Messages = append(q.Messages, llmproviders.Message{Role: llmproviders.User, Text: text})
	}
	for _, t := range r.req.History.Turns {
		user(harnesses.Text(t.FirstMessage))
		q.Messages = append(q.Messages, llmproviders.Message{Role: llmproviders.Assistant, Text: t.Answer})
	}
	user(harnesses.Text(p.History.First))
	notices := func(after int) {
		for _, n := range p.Notices {
			if n.After == after {
				user(n.Text)
			}
		}
	}
	notices(0)
	for i, s := range p.History.Steps {
		m := llmproviders.Message{Role: llmproviders.Assistant, Text: s.Text}
		var results []llmproviders.Message
		for _, c := range s.Calls {
			m.ToolCalls = append(m.ToolCalls, llmproviders.ToolCall{ID: c.ID, Name: c.Tool, Arguments: string(c.Args)})
			results = append(results, llmproviders.Message{Role: llmproviders.Tool, ToolCallID: c.ID, Text: c.Seen})
		}
		if m.Text != "" || len(results) > 0 { // else Fit has left the step out
			q.Messages = append(append(q.Messages, m), results...)
		}
		notices(i + 1)
	}
	_, out := p.Usable()
	out -= p.Spent.OutputTokens // the rest is of the last answer
	if last {
		q.Answer, out = r.req.Answer, p.LastTokens()
	}
	for _, t := range r.offered {
		if !last && slices.Contains(p.Tools, t.Name) {
			q.Tools = append(q.Tools, llmproviders.ToolSpec{Name: t.Name, Description: t.Description, Params: t.Params})
		}
	}
	q.MaxTokens = int(max(min(out, p.Limits.ContextTokens-q.Estimate()), 1)) // a server refuses more than both have room for
	return q
}

const noFields = "{}"

// plain is s with "_" for each character that a server may refuse in the name of a tool, or, with
// more, in the id of a call.
func plain(s, more string) string {
	return strings.Map(func(r rune) rune {
		if 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '_' || r == '-' || strings.ContainsRune(more, r) {
			return r
		}
		return '_'
	}, s)
}

// read refuses bad names and arguments with the field and rule, in a form every server takes.
// Even a refused call takes its place before any of the others can run.
func (r *run) read(m *llmproviders.Message) []agentloop.Call {
	var out []agentloop.Call
	p := &r.course.Plan
	for i, asked := range m.ToolCalls {
		c := agentloop.Call{ID: asked.ID, Tool: asked.Name, Args: json.RawMessage(cmp.Or(strings.TrimSpace(asked.Arguments), noFields))}
		if c.ID == "" || len(c.ID) > 64 || c.ID != plain(c.ID, ".:") || r.ids[c.ID] { // an id names one call of the run
			r.made++
			c.ID = fmt.Sprintf("call%05d", r.made)
		}
		r.ids[c.ID] = true
		if err := r.fault(&c); err != nil {
			c.Refused, c.Seen = true, err.Error()
			var fields map[string]json.RawMessage
			if json.Unmarshal(c.Args, &fields) != nil || fields == nil {
				c.Args = json.RawMessage(noFields)
			}
			c.Tool = cmp.Or(plain(c.Tool[:min(len(c.Tool), 64)], ""), "_")
		} else if i >= p.Budget.ToolCalls-p.Spent.ToolCalls {
			c.Refused, c.Seen = true, fmt.Sprintf("calls: limit %d", p.Budget.ToolCalls)
		}
		out = append(out, c)
	}
	return out
}

// fault says why the loop does not make a call, or nil.
func (r *run) fault(c *agentloop.Call) error {
	names := r.course.Plan.Tools
	at := slices.IndexFunc(r.offered, func(t tools.ToolSpec) bool { return t.Name == c.Tool })
	if at < 0 || !slices.Contains(names, c.Tool) {
		return fmt.Errorf("name: is none of the tools %s", strings.Join(names, ", "))
	}
	return r.offered[at].CheckArgs(c.Args)
}

// satisfied reports whether text is an answer as it stands: a text where the run has no schema, and
// else one JSON object that the schema allows. A schema with a rule that CheckArgs does not know
// admits none, and the model is then asked with the schema.
func (r *run) satisfied(text string) bool {
	if r.req.Answer == nil {
		return strings.TrimSpace(text) != ""
	}
	return (&tools.ToolSpec{Name: "answer", Params: r.req.Answer}).CheckArgs(json.RawMessage(text)) == nil
}

// answer is the last step of the run.
func (r *run) answer(text string, by harnesses.StoppedBy) harnesses.Step {
	a := &harnesses.Answer{Text: text, StoppedBy: by}
	var fields map[string]json.RawMessage
	if r.req.Answer != nil && json.Unmarshal([]byte(text), &fields) == nil && fields != nil {
		a.JSON = json.RawMessage(text)
	}
	return harnesses.Step{Answer: a}
}
