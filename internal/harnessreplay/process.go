// SPDX-License-Identifier: Apache-2.0

// Package harnessreplay is the far end of the tests of harness-external: the process of the upstream
// harness, played by a loop in memory that was written from the source of HolmesGPT 0.46.0, and a replay of
// recorded exchanges. It proves the adapter and says nothing of the real process: no output of that is
// here. What the real one does at the six open points of ADR-003 is for the cassettes that
// test/spike/s8a/cassettes records.
//
// This file has the process, surface.go a surface of the models over the fakes, replay.go the cassettes.
package harnessreplay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Version is the release of the upstream that the process is written from.
const Version = "0.46.0"

// RunHeader is the header of a request that names its run, which the process hands on to an MCP server.
const RunHeader = "X-Aiops-Run"

// FacadeToolset is the toolset of the MCP server in the settings of the process.
const FacadeToolset = "aiops-tools"

// Entry is one of the model list.
type Entry struct{ Tier, Key string }

// Toolset is one of the process. Its tools answer with their name.
type Toolset struct {
	Name, Status string // enabled, disabled or failed
	Tools        []string
}

// Tool is a tool of the MCP server.
type Tool struct {
	Name, Description string
	Params            json.RawMessage
}

// Process is one process. The fields are its settings; a test changes them with Set.
type Process struct {
	Version  string
	Entries  map[string]Entry
	Toolsets []Toolset
	// Hidden are toolsets that the process has and does not tell of.
	Hidden   []Toolset
	MaxSteps int          // for each request of the client, as there
	Models   string       // the base address of the models
	Client   *http.Client // for the models
	// List and Call reach the MCP server under the key of an entry, for the run that the header named.
	// With nil ones there is no such server.
	List func(ctx context.Context, key, run string) ([]Tool, error)
	Call func(ctx context.Context, key, run, tool string, args json.RawMessage) (string, error)
	// Compact has the process summarise the history before its next request, with one more to the model.
	Compact bool
	// Cut ends the next stream before its last event.
	Cut bool

	t      testing.TB
	server *httptest.Server
	mu     sync.Mutex
	asked  []Asked
	record func(Exchange)
}

// Asked is a request of the client.
type Asked struct {
	Run  string
	Body map[string]any
}

// New starts a process with every native toolset off.
func New(t testing.TB, models string, entries map[string]Entry) *Process {
	p := &Process{t: t, Version: Version, Entries: entries, MaxSteps: 20, Models: models, Client: http.DefaultClient,
		Toolsets: []Toolset{{Name: "bash", Status: "disabled"}, {Name: "kubernetes/core", Status: "disabled", Tools: []string{"kubectl_get"}}}}
	p.server = httptest.NewServer(p)
	t.Cleanup(p.server.Close)
	return p
}

// Address is where the process listens.
func (p *Process) Address() string { return strings.TrimPrefix(p.server.URL, "http://") }

// Set changes the process.
func (p *Process) Set(change func(*Process)) { p.mu.Lock(); defer p.mu.Unlock(); change(p) }

// Asked returns the requests for a chat, in order.
func (p *Process) Asked() []Asked {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asked)
}

// Record has every exchange of the process handed to f, one at a time, in the order in which they ended.
func (p *Process) Record(f func(Exchange)) { p.Set(func(p *Process) { p.record = f }) }

func (p *Process) kept(x Exchange) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.record != nil {
		p.record(x)
	}
}

func (p *Process) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method + " " + r.URL.Path {
	case "GET /api/info":
		p.info(w, r)
	case "POST /api/chat":
		p.chat(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (p *Process) info(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[string]any{"version": p.Version, "uptime_seconds": 1, "auth_enabled": false, "models": slices.Sorted(maps.Keys(p.Entries)), "toolsets_summary": map[string]int{}}
	if r.URL.Query().Get("detail") == "full" {
		list := []any{}
		for _, s := range p.Toolsets {
			list = append(list, map[string]any{"name": s.Name, "enabled": s.Status != "disabled", "status": s.Status, "tool_count": len(s.Tools)})
		}
		out["toolsets"] = list
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

type definition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	Mode        string          `json:"mode"`
}

type result struct {
	ID     string `json:"tool_call_id"`
	Name   string `json:"tool_name"`
	Result string `json:"result"`
}

type body struct {
	Ask     string           `json:"ask"`
	Stream  bool             `json:"stream"`
	Model   string           `json:"model"`
	System  string           `json:"additional_system_prompt"`
	History []map[string]any `json:"conversation_history"`
	Tools   []definition     `json:"frontend_tools"`
	Results []result         `json:"frontend_tool_results"`
	Format  map[string]any   `json:"response_format"`
}

type toolCall struct {
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// chat is the loop of call_stream in holmes/core/tool_calling_llm.py, as far as a client sees it.
func (p *Process) chat(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var b body
	asked := Asked{Run: r.Header.Get(RunHeader)}
	if json.Unmarshal(raw, &b) != nil || json.Unmarshal(raw, &asked.Body) != nil || !b.Stream || len(b.History) > 0 && b.History[0]["role"] != "system" {
		http.Error(w, `{"detail":"unprocessable"}`, http.StatusUnprocessableEntity)
		return
	}
	p.mu.Lock()
	p.asked = append(p.asked, asked)
	entry, ok := p.Entries[b.Model]
	if !ok { // the first of the list serves a name that is not in it
		b.Model = slices.Sorted(maps.Keys(p.Entries))[0]
		entry = p.Entries[b.Model]
	}
	steps, compact, cut, native := p.MaxSteps, p.Compact, p.Cut, append(slices.Clone(p.Toolsets), p.Hidden...)
	list, call := p.List, p.Call
	p.Compact, p.Cut = false, false
	p.mu.Unlock()

	x := Exchange{Side: "chat", Path: r.URL.Path, Entry: b.Model, Request: raw, Status: http.StatusOK}
	var sent bytes.Buffer
	gone := r.Context()
	w.Header().Set("Content-Type", "text/event-stream")
	events := []func(){}
	flush := func() {
		for _, e := range events {
			e()
		}
		events = nil
	}
	say := func(name string, data any) {
		flush()
		d, _ := json.Marshal(data)
		events = append(events, func() {
			fmt.Fprintf(&sent, "event: %s\ndata: %s\n\n", name, d)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, d)
			w.(http.Flusher).Flush()
		})
		if name != "ai_answer_end" && name != "approval_required" && name != "error" {
			flush()
		}
	}
	defer func() {
		x.Ended = gone.Err() != nil // before the client has the last event, and leaves
		if !cut {
			flush()
		}
		x.Response, _ = json.Marshal(sent.String())
		p.kept(x)
	}()

	messages := b.History
	if b.Ask != "" || len(b.Results) == 0 {
		if b.System != "" { // the one section that is on
			if len(messages) > 0 {
				messages[0]["content"] = b.System
			} else {
				messages = append(messages, map[string]any{"role": "system", "content": b.System})
			}
		}
		messages = append(messages, map[string]any{"role": "user", "content": b.Ask})
	}
	messages = resume(messages, b.Results)
	for _, x := range b.Results {
		say("tool_calling_result", map[string]any{"tool_call_id": x.ID, "tool_name": x.Name, "name": x.Name, "role": "tool", "description": "Frontend tool: " + x.Name,
			"result": map[string]any{"status": "success", "data": x.Result}})
	}

	offered := []any{}
	kinds := map[string]string{} // of each tool: pause, or the name of its toolset
	add := func(kind, name, description string, params json.RawMessage) {
		if params == nil {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		kinds[name] = kind
		offered = append(offered, map[string]any{"type": "function", "function": map[string]any{"name": name, "description": description, "parameters": params}})
	}
	for _, s := range native {
		if s.Status == "enabled" && s.Name != FacadeToolset {
			for _, n := range s.Tools {
				add(s.Name, n, "Reads.", nil)
			}
		}
	}
	if list != nil { // as after its refresh, which the process makes every five minutes
		tools, err := list(context.WithoutCancel(gone), entry.Key, asked.Run)
		if err != nil {
			say("error", map[string]any{"description": err.Error(), "error_code": 1, "msg": err.Error(), "success": false})
			return
		}
		for _, t := range tools {
			add(FacadeToolset, t.Name, t.Description, t.Params)
		}
	}
	for _, t := range b.Tools {
		add("pause", t.Name, t.Description, t.Parameters)
	}

	metadata := map[string]any{}
	for i := 1; i <= steps; i++ {
		if i == steps {
			offered = nil
		}
		if compact {
			compact = false
			say("conversation_history_compaction_start", map[string]any{"content": "Compacting."})
			if _, _, err := p.ask(gone, entry, b.Model, []map[string]any{{"role": "user", "content": "Summarise the conversation."}}, nil, nil); err != nil {
				say("error", failure(err))
				return
			}
			messages = []map[string]any{messages[0], messages[len(messages)-1]}
			say("conversation_history_compacted", map[string]any{"content": "The history was compacted.", "messages": messages})
			say("ai_message", map[string]any{"content": "The history was compacted."})
			say("token_count", map[string]any{"metadata": map[string]any{"max_tokens": 1000}})
		}
		m, usage, err := p.ask(gone, entry, b.Model, messages, offered, b.Format)
		if gone.Err() != nil { // it learns of it at its next event
			return
		}
		if err != nil {
			say("error", failure(err))
			return
		}
		messages = append(messages, m.raw)
		metadata["usage"] = usage
		say("token_count", map[string]any{"metadata": metadata})
		if len(m.ToolCalls) == 0 {
			metadata["finish_reason"] = m.finish
			say("ai_answer_end", map[string]any{"analysis": m.Content, "conversation_history": messages, "metadata": metadata})
			return
		}
		if m.Content != "" {
			say("ai_message", map[string]any{"content": m.Content, "reasoning": nil, "metadata": metadata})
		}
		var pending []any
		for _, c := range m.ToolCalls {
			say("start_tool_calling", map[string]any{"tool_name": c.Function.Name, "id": c.ID})
		}
		for _, c := range m.ToolCalls {
			args := json.RawMessage(c.Function.Arguments)
			var params map[string]any
			if json.Unmarshal(args, &params) != nil {
				args, params = json.RawMessage(`{}`), map[string]any{}
			}
			status, text := "success", ""
			switch kind := kinds[c.Function.Name]; kind {
			case "pause":
				pending = append(pending, map[string]any{"tool_call_id": c.ID, "tool_name": c.Function.Name, "arguments": params})
				continue
			case "":
				status, text = "error", "Failed to find tool "+c.Function.Name
			case FacadeToolset:
				got, err := call(context.WithoutCancel(gone), entry.Key, asked.Run, c.Function.Name, args)
				t := Exchange{Side: "tools", Path: c.Function.Name, Entry: b.Model, Request: args, Status: http.StatusOK}
				if text = got; err != nil {
					status, text, t.Status = "error", err.Error(), http.StatusForbidden
				}
				t.Response, _ = json.Marshal(text)
				p.kept(t)
			default:
				text = c.Function.Name + " of " + kind
			}
			messages = append(messages, map[string]any{"role": "tool", "tool_call_id": c.ID, "name": c.Function.Name, "content": text})
			say("tool_calling_result", map[string]any{"tool_call_id": c.ID, "tool_name": c.Function.Name, "name": c.Function.Name, "role": "tool", "description": "",
				"toolset_name": kinds[c.Function.Name], "result": map[string]any{"status": status, "data": text}})
		}
		say("token_count", map[string]any{"metadata": metadata})
		if len(pending) > 0 {
			slices.Reverse(pending) // they are listed as they end, in no order of the model
			for _, c := range calls(m.raw) {
				if kinds[c["function"].(map[string]any)["name"].(string)] == "pause" {
					c["pending_frontend"] = true
				}
			}
			say("approval_required", map[string]any{"analysis": nil, "conversation_history": messages, "requires_approval": true, "pending_approvals": []any{}, "pending_frontend_tool_calls": pending})
			return
		}
	}
	say("error", failure(fmt.Errorf("Too many LLM calls - exceeded max_steps: %d/%d", steps, steps)))
}

func calls(message map[string]any) (out []map[string]any) {
	list, _ := message["tool_calls"].([]any)
	for _, c := range list {
		out = append(out, c.(map[string]any))
	}
	return out
}

// resume puts the results behind the message whose calls they are of, each right behind it, and so the last
// one first, as _process_frontend_tool_results does. A call with no result gets an error.
func resume(messages []map[string]any, results []result) []map[string]any {
	if len(results) == 0 {
		return messages
	}
	for i := len(messages) - 1; i >= 0; i-- {
		for _, c := range calls(messages[i]) {
			if c["pending_frontend"] != true {
				continue
			}
			delete(c, "pending_frontend")
			id, _ := c["id"].(string)
			m := map[string]any{"role": "tool", "tool_call_id": id, "name": c["function"].(map[string]any)["name"], "content": "Error: frontend did not return a result for this tool call."}
			for _, r := range results {
				if r.ID == id {
					m["content"] = r.Result
				}
			}
			messages = slices.Insert(messages, i+1, m)
		}
	}
	return messages
}

func failure(err error) map[string]any {
	code := 1
	if strings.Contains(err.Error(), "status 429") {
		code = 5204
	}
	return map[string]any{"description": err.Error(), "error_code": code, "msg": cmp.Or(map[int]string{5204: "Rate limit exceeded"}[code], err.Error()), "success": false}
}

type message struct {
	Content   string     `json:"content"`
	ToolCalls []toolCall `json:"tool_calls"`

	raw    map[string]any
	finish string
}

// ask makes one request to the model. The end of the client does not end it.
func (p *Process) ask(ctx context.Context, e Entry, name string, messages []map[string]any, tools []any, format map[string]any) (*message, map[string]any, error) {
	sent := []any{}
	for _, m := range messages {
		m = maps.Clone(m)
		delete(m, "name") // by the setting LLM_EXTRA_STRIP_MESSAGE_FIELDS
		sent = append(sent, m)
	}
	q := map[string]any{"model": e.Tier, "messages": sent, "temperature": 1e-8, "max_tokens": 100}
	if len(tools) > 0 {
		q["tools"], q["tool_choice"] = tools, "auto"
	}
	if format != nil {
		q["response_format"] = format
	}
	b, _ := json.Marshal(q)
	x := Exchange{Side: "model", Path: "/chat/completions", Entry: name, Request: b}
	defer func() { p.kept(x) }()
	status, answer, err := post(context.WithoutCancel(ctx), p.Client, p.Models+"/chat/completions", e.Key, b)
	if err != nil {
		return nil, nil, err
	}
	if x.Status, x.Response = status, answer; !json.Valid(answer) {
		x.Response, _ = json.Marshal(string(answer))
	}
	if status != http.StatusOK {
		return nil, nil, fmt.Errorf("litellm.APIError: status %d: %s", status, answer)
	}
	var got struct {
		Choices []struct {
			Message json.RawMessage
			Finish  string `json:"finish_reason"`
		}
		Usage map[string]any
	}
	m := &message{}
	if err := json.Unmarshal(answer, &got); err != nil || len(got.Choices) == 0 {
		return nil, nil, fmt.Errorf("the model answers with no choice: %v", err)
	}
	if err := json.Unmarshal(got.Choices[0].Message, m); err != nil {
		return nil, nil, err
	}
	_ = json.Unmarshal(got.Choices[0].Message, &m.raw)
	m.finish = got.Choices[0].Finish
	return m, got.Usage, nil
}

func post(ctx context.Context, c *http.Client, url, key string, body []byte) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("Content-Type", "application/json")
	got, err := c.Do(r)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = got.Body.Close() }()
	b, err := io.ReadAll(got.Body)
	return got.StatusCode, bytes.TrimSpace(b), err
}
