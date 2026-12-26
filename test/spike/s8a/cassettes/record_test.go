// SPDX-License-Identifier: Apache-2.0

// Package cassettes records what the upstream of the optional external harness does at the six open
// points of ADR-003. CRITERIA.md says what each point asks and how the recording is run. The package
// holds tests alone; without -out nothing is recorded.
package cassettes

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const upstreamVersion = "0.46.0"

var (
	outDir = flag.String("out", "", "a new directory for the cassettes; without it nothing is recorded")
	listen = flag.String("listen", "", "the address at which the upstream finds its model")
)

// waits are the times of point 3 and the patience of all; a test shortens them.
type waits struct{ answer, leave, grace, after, run time.Duration }

var frozen = waits{answer: 20 * time.Second, leave: 2 * time.Second, grace: 5 * time.Second, after: 30 * time.Second, run: 3 * time.Minute}

// exchange is a line of a cassette. Side is "chat" for what the upstream answers, "model" for what it
// asks its model. Ended says that the client of the exchange went away before the answer was whole.
type exchange struct {
	Side     string          `json:"side"`
	Path     string          `json:"path"`
	Key      string          `json:"key,omitempty"`
	Request  json.RawMessage `json:"request"`
	Status   int             `json:"status"`
	Response json.RawMessage `json:"response,omitempty"` // of a stream, a text
	Ended    bool            `json:"ended,omitempty"`
	StartMS  int64           `json:"start_ms"` // from the start of the point
	EndMS    int64           `json:"end_ms"`
}

type function struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type toolCall struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Function function `json:"function"`
}

type message struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []toolCall      `json:"tool_calls"`
	ToolCallID string          `json:"tool_call_id"`
}

// text is the content of a message, a text or a list of parts.
func (m message) text() string {
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return s
	}
	var parts []struct{ Text string }
	_ = json.Unmarshal(m.Content, &parts)
	for _, p := range parts {
		s += p.Text
	}
	return s
}

// modelRequest is what the upstream asks its model, as far as a point reads it.
type modelRequest struct {
	Model    string    `json:"model"`
	Messages []message `json:"messages"`
	Tools    []struct {
		Function struct{ Name string } `json:"function"`
	} `json:"tools"`
	Format any  `json:"response_format"`
	Stream bool `json:"stream"`

	key, path  string
	start, end time.Time
	ended      bool
}

// reply is what the script says: a text or calls.
type reply struct {
	text  string
	calls []toolCall
}

func called(id, name string) toolCall { return toolCall{id, "function", function{name, `{"q":"x"}`}} }

// recorder is the model of the upstream and the client of its chat endpoint.
type recorder struct {
	url   string // of the upstream
	wait  waits
	start time.Time

	mu     sync.Mutex
	lines  []exchange
	asked  []*modelRequest
	script func(ctx context.Context, n int, r *modelRequest) reply // n counts the requests of a point from 0
}

func (r *recorder) point(script func(context.Context, int, *modelRequest) reply) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.start, r.lines, r.asked, r.script = time.Now(), nil, nil, script
}

func (r *recorder) requests() []*modelRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.asked)
}

func (r *recorder) add(x exchange, from time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	x.StartMS, x.EndMS = from.Sub(r.start).Milliseconds(), time.Since(r.start).Milliseconds()
	r.lines = append(r.lines, x)
}

// ServeHTTP is the model. A path that is none of the API is recorded and refused.
func (r *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	from := time.Now()
	body, _ := io.ReadAll(req.Body)
	m := &modelRequest{key: strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "), path: req.URL.Path, start: from}
	if !json.Valid(body) {
		body, _ = json.Marshal(string(body))
	}
	_ = json.Unmarshal(body, m)
	r.mu.Lock()
	n, script := len(r.asked), r.script
	r.asked = append(r.asked, m)
	r.mu.Unlock()
	x := exchange{Side: "model", Path: m.path, Key: m.key, Request: body, Status: http.StatusOK}
	if m.path != "/v1/chat/completions" || m.Stream || script == nil {
		x.Status = http.StatusBadRequest
		http.Error(w, "the recorder serves /v1/chat/completions with no stream", x.Status)
		r.add(x, from)
		return
	}
	say := script(req.Context(), n, m)
	out := map[string]any{"role": "assistant", "content": say.text}
	reason := "stop"
	if len(say.calls) > 0 {
		out, reason = map[string]any{"role": "assistant", "content": nil, "tool_calls": say.calls}, "tool_calls"
	}
	x.Response, _ = json.Marshal(map[string]any{"id": fmt.Sprintf("cmpl-%d", n), "object": "chat.completion", "created": 1, "model": m.Model,
		"choices": []any{map[string]any{"index": 0, "message": out, "finish_reason": reason}},
		"usage":   map[string]int{"prompt_tokens": len(body) / 4, "completion_tokens": 10, "total_tokens": len(body)/4 + 10}})
	r.mu.Lock()
	m.end, m.ended = time.Now(), req.Context().Err() != nil
	x.Ended = m.ended
	r.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(x.Response)
	r.add(x, from)
}

type event struct {
	name string
	data struct {
		Analysis *string         `json:"analysis"`
		History  json.RawMessage `json:"conversation_history"`
		Pending  []struct {
			ID   string `json:"tool_call_id"`
			Name string `json:"tool_name"`
		} `json:"pending_frontend_tool_calls"`
	}
}

// chat posts body to the chat endpoint and returns the events of the stream. A leave above 0 closes
// the stream after that time, which is no error.
func (r *recorder) chat(ctx context.Context, body map[string]any, leave time.Duration) ([]event, error) {
	from := time.Now()
	body["stream"] = true
	b, _ := json.Marshal(body)
	limit := r.wait.run
	if leave > 0 {
		limit = leave
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url+"/api/chat", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	x := exchange{Side: "chat", Path: "/api/chat", Request: b}
	resp, err := http.DefaultClient.Do(req)
	var all []byte
	if err == nil {
		x.Status = resp.StatusCode
		all, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
	}
	x.Ended = ctx.Err() != nil
	x.Response, _ = json.Marshal(string(all))
	r.add(x, from)
	switch {
	case x.Ended && leave > 0:
		return events(all), nil
	case err != nil:
		return nil, err
	case x.Status != http.StatusOK:
		return nil, fmt.Errorf("the chat endpoint answers with status %d", x.Status)
	}
	return events(all), nil
}

func events(b []byte) (out []event) {
	in := bufio.NewScanner(bytes.NewReader(b))
	in.Buffer(nil, 64<<20)
	name := ""
	for in.Scan() {
		if v, ok := strings.CutPrefix(in.Text(), "event: "); ok {
			name = v
		} else if v, ok := strings.CutPrefix(in.Text(), "data: "); ok {
			e := event{name: name}
			_ = json.Unmarshal([]byte(v), &e.data)
			out = append(out, e)
		}
	}
	return out
}

func find(evs []event, name string) (out []event) {
	for _, e := range evs {
		if e.name == name {
			out = append(out, e)
		}
	}
	return out
}

// answered returns why the run did not end with the text want.
func answered(evs []event, want string) error {
	end := find(evs, "ai_answer_end")
	if len(end) != 1 || end[0].data.Analysis == nil || *end[0].data.Analysis != want {
		return fmt.Errorf("the run has %d answers, or another text than the model gave", len(end))
	}
	return nil
}

func frontend(mode string, names ...string) (out []any) {
	for _, n := range names {
		out = append(out, map[string]any{"name": n, "description": "Reads " + n + ".", "mode": mode,
			"parameters": map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}, "required": []string{"q"}}})
	}
	return out
}

func results(p event) (out []any) {
	for _, c := range p.data.Pending {
		out = append(out, map[string]any{"tool_call_id": c.ID, "tool_name": c.Name, "result": "result of " + c.ID})
	}
	return out
}

// paused starts a run and returns the event at which it waits for its tools.
func (r *recorder) paused(ctx context.Context, tools []any) (event, error) {
	evs, err := r.chat(ctx, map[string]any{"ask": "Why does api-0 restart?", "model": "slot-a", "frontend_tools": tools}, 0)
	if err != nil {
		return event{}, err
	}
	wait := find(evs, "approval_required")
	if len(wait) != 1 {
		return event{}, fmt.Errorf("the run has %d approval_required events, want one", len(wait))
	}
	return wait[0], nil
}

// point is one of the six. It returns nil when the upstream does what the criteria ask.
type point struct {
	name string
	run  func(context.Context, *recorder) error
}

var points = []point{
	{"1 paused calls of one iteration", func(ctx context.Context, r *recorder) error {
		calls := []toolCall{called("call-a", "read-metrics"), called("call-b", "read-logs")}
		r.point(func(_ context.Context, n int, _ *modelRequest) reply {
			if n == 0 {
				return reply{calls: calls}
			}
			return reply{text: "It runs out of memory."}
		})
		tools := frontend("pause", "read-metrics", "read-logs")
		wait, err := r.paused(ctx, tools)
		if err != nil {
			return err
		}
		if p := wait.data.Pending; len(p) != 2 || p[0].ID != "call-a" || p[1].ID != "call-b" {
			return fmt.Errorf("the pending calls are %+v, want call-a and call-b", p)
		}
		evs, err := r.chat(ctx, map[string]any{"ask": "", "model": "slot-a", "frontend_tools": tools, "conversation_history": wait.data.History, "frontend_tool_results": results(wait)}, 0)
		if err != nil {
			return err
		}
		asked := r.requests()
		if len(asked) != 2 {
			return fmt.Errorf("the model was asked %d times, want 2", len(asked))
		}
		m := asked[1].Messages
		if len(m) < 3 {
			return errors.New("the second request has no results")
		}
		m = m[len(m)-3:]
		if len(m[0].ToolCalls) != 2 || m[0].ToolCalls[0].ID != "call-a" || m[0].ToolCalls[1].ID != "call-b" {
			return fmt.Errorf("the calls before the results are %+v", m[0].ToolCalls)
		}
		for i, id := range []string{"call-a", "call-b"} {
			if m[i+1].Role != "tool" || m[i+1].ToolCallID != id || !strings.Contains(m[i+1].text(), "result of "+id) {
				return fmt.Errorf("the message after the calls is of %s for %s, want the result of %s", m[i+1].Role, m[i+1].ToolCallID, id)
			}
		}
		return answered(evs, "It runs out of memory.")
	}},
	{"2 answer schema on a forced last step", func(ctx context.Context, r *recorder) error {
		const answer = `{"summary":"api-0 runs out of memory"}`
		r.point(func(_ context.Context, n int, _ *modelRequest) reply {
			if n == 0 {
				return reply{calls: []toolCall{called("call-a", "read-metrics")}}
			}
			return reply{text: answer}
		})
		wait, err := r.paused(ctx, frontend("pause", "read-metrics"))
		if err != nil {
			return err
		}
		format := map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "answer", "schema": map[string]any{
			"type": "object", "additionalProperties": false, "required": []any{"summary"}, "properties": map[string]any{"summary": map[string]any{"type": "string"}}}}}
		evs, err := r.chat(ctx, map[string]any{"ask": "", "model": "slot-a", "conversation_history": wait.data.History, "frontend_tool_results": results(wait), "response_format": format}, 0)
		if err != nil {
			return err
		}
		asked := r.requests()
		if len(asked) != 2 {
			return fmt.Errorf("the model was asked %d times, want 2", len(asked))
		}
		if len(asked[1].Tools) != 0 {
			return fmt.Errorf("the last request offers %d tools", len(asked[1].Tools))
		}
		if !reflect.DeepEqual(asked[1].Format, any(format)) {
			return errors.New("the last request has no schema, or another one")
		}
		return answered(evs, answer)
	}},
	{"3 closing the stream", func(ctx context.Context, r *recorder) error {
		r.point(func(ctx context.Context, n int, _ *modelRequest) reply {
			if n > 0 {
				return reply{text: "done"}
			}
			select {
			case <-ctx.Done():
			case <-time.After(r.wait.answer):
			}
			return reply{calls: []toolCall{called("call-a", "note")}}
		})
		left := time.Now().Add(r.wait.leave)
		if _, err := r.chat(ctx, map[string]any{"ask": "Why does api-0 restart?", "model": "slot-a", "frontend_tools": frontend("noop", "note")}, r.wait.leave); err != nil {
			return err
		}
		time.Sleep(max(r.wait.answer-r.wait.leave, r.wait.grace) + r.wait.after)
		asked := r.requests()
		r.mu.Lock()
		defer r.mu.Unlock()
		switch {
		case len(asked) == 0:
			return errors.New("the model was not asked before the client left")
		case len(asked) > 1:
			return fmt.Errorf("%d more requests came after the client had left, the last after %s", len(asked)-1, asked[len(asked)-1].start.Sub(left).Round(time.Second))
		case !asked[0].ended || asked[0].end.Sub(left) > r.wait.grace:
			return fmt.Errorf("the model request ran on for %s", asked[0].end.Sub(left).Round(time.Second))
		}
		return nil
	}},
	{"4 one base URL for every model call", func(ctx context.Context, r *recorder) error {
		r.point(func(context.Context, int, *modelRequest) reply { return reply{text: "It runs out of memory."} })
		history := []any{map[string]any{"role": "system", "content": "You read."}}
		for i := range 40 {
			history = append(history, map[string]any{"role": "user", "content": fmt.Sprintf("Question %d. %s", i, strings.Repeat("The pod restarts. ", 150))},
				map[string]any{"role": "assistant", "content": "I read it."})
		}
		evs, err := r.chat(ctx, map[string]any{"ask": "Why does api-0 restart?", "model": "small", "conversation_history": history}, 0)
		if err != nil {
			return err
		}
		if len(find(evs, "conversation_history_compacted")) == 0 {
			return errors.New("no event says that the history was compacted")
		}
		asked := r.requests()
		if len(asked) < 2 {
			return fmt.Errorf("the model was asked %d times: the summary was asked for elsewhere, or not at all", len(asked))
		}
		for _, a := range asked {
			if a.key != "key-of-small" || a.path != "/v1/chat/completions" {
				return fmt.Errorf("a request came to %s under the key %q", a.path, a.key)
			}
		}
		return answered(evs, "It runs out of memory.")
	}},
	{"5 a key for each slot", func(ctx context.Context, r *recorder) error {
		var both sync.WaitGroup
		both.Add(2)
		met := make(chan struct{})
		go func() { both.Wait(); close(met) }()
		var once [2]sync.Once
		slots := []string{"slot-a", "slot-b"}
		r.point(func(ctx context.Context, _ int, m *modelRequest) reply {
			i := slices.Index(slots, m.Model)
			if i < 0 {
				return reply{text: "another model"}
			}
			once[i].Do(both.Done)
			select {
			case <-met:
				return reply{text: "answer of " + m.Model}
			case <-ctx.Done():
			case <-time.After(r.wait.answer):
			}
			return reply{text: "alone"}
		})
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, slot := range slots {
			wg.Go(func() {
				evs, err := r.chat(ctx, map[string]any{"ask": "Why does api-0 restart?", "model": slot}, 0)
				if err == nil {
					err = answered(evs, "answer of "+slot)
				}
				errs[i] = err
			})
		}
		wg.Wait()
		for i := range slots { // for the goroutine above, when a slot never asked
			once[i].Do(both.Done)
		}
		if err := errors.Join(errs...); err != nil {
			return err
		}
		for _, a := range r.requests() {
			if a.key != "key-of-"+a.Model {
				return fmt.Errorf("a request of %s came under the key %q", a.Model, a.key)
			}
		}
		return nil
	}},
	{"6 the prompt sections of the upstream", func(ctx context.Context, r *recorder) error {
		const persona = "You investigate one incident.\n\nRules:\n- You can only read. {{ no template }}"
		const first = "[[alerts 0011223344556677]]\nPodRestarting pod=api-0 <b>&amp;\n[[end alerts 0011223344556677]]\n"
		r.point(func(context.Context, int, *modelRequest) reply { return reply{text: "It runs out of memory."} })
		off := map[string]bool{}
		for _, s := range []string{"intro", "ask_user", "todowrite_instructions", "ai_safety", "toolset_instructions", "permission_errors", "general_instructions", "style_guide",
			"cluster_name", "scoped_namespaces", "conversation_link", "files", "todowrite_reminder", "time_skills"} {
			off[s] = false
		}
		if _, err := r.chat(ctx, map[string]any{"ask": first, "model": "slot-a", "additional_system_prompt": persona, "behavior_controls": off}, 0); err != nil {
			return err
		}
		asked := r.requests()
		if len(asked) == 0 {
			return errors.New("the model was not asked")
		}
		m := asked[0].Messages
		if len(m) != 2 || m[0].Role != "system" || m[1].Role != "user" {
			return fmt.Errorf("the first request has %d messages, want the persona and the first message", len(m))
		}
		if m[0].text() != persona || m[1].text() != first {
			return fmt.Errorf("the persona is unchanged: %v; the first message is unchanged: %v", m[0].text() == persona, m[1].text() == first)
		}
		return nil
	}},
}

// ready refuses an upstream that is not the pinned one with every toolset off.
func ready(ctx context.Context, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/api/info?detail=full", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("the upstream does not answer")
	}
	defer resp.Body.Close()
	var info struct {
		Version  string `json:"version"`
		Toolsets []struct {
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
			Status  string `json:"status"`
		} `json:"toolsets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return errors.New("the upstream does not describe itself")
	}
	if info.Version != upstreamVersion || info.Toolsets == nil {
		return fmt.Errorf("the upstream is %q with %d toolsets, want %s and their list", info.Version, len(info.Toolsets), upstreamVersion)
	}
	for _, t := range info.Toolsets {
		if t.Enabled || t.Status == "enabled" || t.Status == "failed" {
			return fmt.Errorf("the toolset %s is %s, want every one disabled", t.Name, t.Status)
		}
	}
	return nil
}

type verdict struct {
	Point  string `json:"point"`
	Agrees bool   `json:"agrees"`
	Why    string `json:"why,omitempty"`
}

// record runs the points against the upstream at url and writes a cassette for each.
func record(ctx context.Context, r *recorder, dir string) ([]verdict, error) {
	if err := ready(ctx, r.url); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, err
	}
	var out []verdict
	for i, p := range points {
		v := verdict{Point: p.name, Agrees: true}
		if err := p.run(ctx, r); err != nil {
			v.Agrees, v.Why = false, err.Error()
		}
		out = append(out, v)
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]any{"cassette": 1, "kind": "http", "upstream": "HolmesGPT " + upstreamVersion, "point": p.name})
		r.mu.Lock()
		for _, l := range r.lines {
			_ = enc.Encode(l)
		}
		r.mu.Unlock()
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("point-%d.cassette.jsonl", i+1)), b.Bytes(), 0o644); err != nil {
			return nil, err
		}
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return out, os.WriteFile(filepath.Join(dir, "verdicts.json"), append(b, '\n'), 0o644)
}

// TestRecordCassettes is the recording. A point that does not agree is a result and no failure.
func TestRecordCassettes(t *testing.T) {
	if *outDir == "" {
		t.Skip("-out is unset: nothing is recorded")
	}
	r := &recorder{url: strings.TrimRight(os.Getenv("S8A_HARNESS_URL"), "/"), wait: frozen}
	if r.url == "" || *listen == "" {
		t.Fatal("S8A_HARNESS_URL and -listen are needed")
	}
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: r}
	go func() { _ = s.Serve(l) }()
	defer s.Close()
	got, err := record(t.Context(), r, *outDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range got {
		t.Logf("%s: agrees %v %s", v.Point, v.Agrees, v.Why)
	}
}
