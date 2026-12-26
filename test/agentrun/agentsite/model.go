// SPDX-License-Identifier: Apache-2.0

package agentsite

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
)

// Model is a server of the OpenAI-compatible API on this host whose answers a test writes: what stands
// behind the row llm-provider-openai-compatible where no model is called.
type Model struct {
	URL string // the base of the API

	mu     sync.Mutex
	answer func(*http.Request, *llmproviders.CompletionRequest) llmproviders.Message
	asked  []*llmproviders.CompletionRequest
}

// NewModel starts the server, which ends with the test. It answers "nothing" until Answer says more.
func NewModel(tb testing.TB) *Model {
	m := &Model{}
	m.Answer(func(*http.Request, *llmproviders.CompletionRequest) llmproviders.Message {
		return llmproviders.Message{Text: "nothing"}
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := m.serve(w, r); err != nil {
			tb.Errorf("a request of a model that nobody can read: %v", err)
			http.Error(w, "unreadable", http.StatusBadRequest)
		}
	}))
	tb.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	m.URL = srv.URL + "/v1"
	return m
}

// Answer has f answer every request from now on. The context of r ends when the caller gives up.
func (m *Model) Answer(f func(r *http.Request, q *llmproviders.CompletionRequest) llmproviders.Message) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.answer = f
}

// Asked are the requests until now.
func (m *Model) Asked() []*llmproviders.CompletionRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.asked)
}

// Call is an answer that asks for one tool.
func Call(tool, args string) llmproviders.Message {
	return llmproviders.Message{ToolCalls: []llmproviders.ToolCall{{ID: "call-1", Name: tool, Arguments: args}}}
}

func (m *Model) serve(w http.ResponseWriter, r *http.Request) error {
	q, err := read(r)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.asked = append(m.asked, q)
	answer := m.answer
	m.mu.Unlock()
	is := answer(r, q)
	delta, finish := map[string]any{"role": "assistant", "content": is.Text}, "stop"
	if len(is.ToolCalls) > 0 {
		finish = "tool_calls"
		var calls []any
		for i, c := range is.ToolCalls {
			calls = append(calls, map[string]any{"index": i, "id": c.ID, "type": "function", "function": map[string]string{"name": c.Name, "arguments": c.Arguments}})
		}
		delta["tool_calls"] = calls
	}
	b, err := json.Marshal(map[string]any{"model": q.Model, "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
		"usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 5}})
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", b)
	return nil
}

// read is the request of the definition that the row made r of.
func read(r *http.Request) (*llmproviders.CompletionRequest, error) {
	var in struct {
		Model    string
		Messages []struct {
			Role, Content string
			ToolCallID    string `json:"tool_call_id"`
			ToolCalls     []struct {
				ID       string
				Function struct{ Name, Arguments string }
			} `json:"tool_calls"`
		}
		Tools []struct {
			Function struct {
				Name, Description string
				Parameters        json.RawMessage
			}
		}
		ToolChoice string `json:"tool_choice"`
		Format     *struct {
			Schema struct{ Schema json.RawMessage } `json:"json_schema"`
		} `json:"response_format"`
		MaxTokens   int `json:"max_tokens"`
		Temperature *float64
		Stop        []string
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return nil, err
	}
	q := &llmproviders.CompletionRequest{Model: in.Model, ToolChoice: llmproviders.ToolChoice(in.ToolChoice), MaxTokens: in.MaxTokens, Temperature: in.Temperature, Stop: in.Stop}
	for _, m := range in.Messages {
		k := llmproviders.Message{Role: llmproviders.Role(m.Role), Text: m.Content, ToolCallID: m.ToolCallID}
		for _, c := range m.ToolCalls {
			k.ToolCalls = append(k.ToolCalls, llmproviders.ToolCall{ID: c.ID, Name: c.Function.Name, Arguments: c.Function.Arguments})
		}
		q.Messages = append(q.Messages, k)
	}
	for _, t := range in.Tools {
		q.Tools = append(q.Tools, llmproviders.ToolSpec{Name: t.Function.Name, Description: t.Function.Description, Params: t.Function.Parameters})
	}
	if in.Format != nil {
		q.Answer = in.Format.Schema.Schema
	}
	return q, nil
}
