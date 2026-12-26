// SPDX-License-Identifier: Apache-2.0

package cassettes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// upstream stands in for the chat endpoint, written from its documentation. It proves the recorder
// and says nothing of the real one. fault is the number of the point at which it behaves badly.
type upstream struct {
	model   string
	fault   int
	version string
	enabled bool
}

func (u *upstream) ask(ctx context.Context, slot string, messages []any, tools []any, format any) (message, error) {
	key := "key-of-" + slot
	if u.fault == 5 && slot == "slot-b" {
		key = "key-of-slot-a"
	}
	b, _ := json.Marshal(map[string]any{"model": slot, "messages": messages, "tools": tools, "response_format": format})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u.model+"/v1/chat/completions", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return message{}, err
	}
	defer resp.Body.Close()
	var a struct{ Choices []struct{ Message message } }
	if err := json.NewDecoder(resp.Body).Decode(&a); err != nil || len(a.Choices) == 0 {
		return message{}, fmt.Errorf("no answer: %v", err)
	}
	return a.Choices[0].Message, nil
}

func (u *upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/info" {
		_ = json.NewEncoder(w).Encode(map[string]any{"version": u.version, "toolsets": []any{map[string]any{"name": "bash", "enabled": u.enabled, "status": map[bool]string{true: "enabled", false: "disabled"}[u.enabled]}}})
		return
	}
	var req struct {
		Ask     string           `json:"ask"`
		Model   string           `json:"model"`
		System  string           `json:"additional_system_prompt"`
		History []any            `json:"conversation_history"`
		Tools   []map[string]any `json:"frontend_tools"`
		Results []map[string]any `json:"frontend_tool_results"`
		Format  any              `json:"response_format"`
	}
	body, _ := io.ReadAll(r.Body) // to its end, so that the server sees the client leave
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "bad", http.StatusUnprocessableEntity)
		return
	}
	say := func(name string, data any) {
		b, _ := json.Marshal(data)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
		w.(http.Flusher).Flush()
	}
	ctx := r.Context()
	if u.fault == 3 {
		ctx = context.WithoutCancel(ctx)
	}
	messages := req.History
	if len(req.Results) == 0 {
		if req.System != "" {
			messages = append(messages, map[string]any{"role": "system", "content": req.System})
		}
		if u.fault == 6 {
			req.Ask += "\nThe current time is noon."
		}
		messages = append(messages, map[string]any{"role": "user", "content": req.Ask})
	}
	for i, x := range req.Results {
		if u.fault == 1 && i > 0 {
			break
		}
		messages = append(messages, map[string]any{"role": "tool", "tool_call_id": x["tool_call_id"], "content": x["result"]})
	}
	var tools []any
	pauses := false
	for _, t := range req.Tools {
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": t["name"]}})
		pauses = pauses || t["mode"] == "pause"
	}
	if u.fault == 2 {
		req.Format = nil
	}
	if len(messages) > 40 {
		if u.fault != 4 {
			if _, err := u.ask(ctx, req.Model, []any{map[string]any{"role": "user", "content": "Summarise."}}, nil, nil); err != nil {
				return
			}
		}
		messages = messages[len(messages)-1:]
		say("conversation_history_compacted", map[string]any{})
	}
	for {
		m, err := u.ask(ctx, req.Model, messages, tools, req.Format)
		if err != nil {
			return
		}
		if len(m.ToolCalls) == 0 {
			say("ai_answer_end", map[string]any{"analysis": m.text(), "conversation_history": messages})
			return
		}
		messages = append(messages, map[string]any{"role": "assistant", "content": nil, "tool_calls": m.ToolCalls})
		var pending []any
		for _, c := range m.ToolCalls {
			pending = append(pending, map[string]any{"tool_call_id": c.ID, "tool_name": c.Function.Name, "arguments": map[string]any{}})
			if !pauses {
				messages = append(messages, map[string]any{"role": "tool", "tool_call_id": c.ID, "content": "ok"})
			}
		}
		if pauses {
			say("approval_required", map[string]any{"conversation_history": messages, "pending_frontend_tool_calls": pending})
			return
		}
	}
}

func recordOf(t *testing.T, u *upstream) ([]verdict, string, error) {
	t.Helper()
	r := &recorder{wait: waits{answer: 400 * time.Millisecond, leave: 100 * time.Millisecond, grace: 150 * time.Millisecond, after: 200 * time.Millisecond, run: 10 * time.Second}}
	model, chat := httptest.NewServer(r), httptest.NewServer(u)
	defer model.Close()
	defer chat.Close()
	u.model, r.url = model.URL, chat.URL
	dir := filepath.Join(t.TempDir(), "x", "cassettes")
	got, err := record(t.Context(), r, dir)
	return got, dir, err
}

// Each point agrees with an upstream that does as documented, and not with one that errs there.
func TestThePointsTellAnUpstreamFromAFaultyOne(t *testing.T) {
	for fault := 0; fault <= len(points); fault++ {
		got, dir, err := recordOf(t, &upstream{fault: fault, version: upstreamVersion})
		if err != nil || len(got) != len(points) {
			t.Fatalf("fault %d: %d verdicts, %v", fault, len(got), err)
		}
		for i, v := range got {
			if v.Agrees != (i+1 != fault) {
				t.Errorf("fault %d: %+v", fault, v)
			}
			b, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("point-%d.cassette.jsonl", i+1)))
			if err != nil || !strings.HasPrefix(string(b), `{"cassette":1,"kind":"http",`) || !strings.Contains(string(b), `"side":"model"`) || !strings.Contains(string(b), `"side":"chat"`) {
				t.Errorf("point %d: %v, or the cassette lacks a side", i+1, err)
			}
			for line := range strings.Lines(string(b)) {
				if !json.Valid([]byte(line)) {
					t.Errorf("point %d: a line is no JSON", i+1)
				}
			}
		}
	}
}

func TestAnotherUpstreamIsRefused(t *testing.T) {
	for _, u := range []*upstream{{version: "0.47.0"}, {version: upstreamVersion, enabled: true}} {
		if _, dir, err := recordOf(t, u); err == nil {
			t.Errorf("%+v is recorded", u)
		} else if _, err := os.Stat(dir); err == nil {
			t.Errorf("%+v left a directory", u)
		}
	}
}
