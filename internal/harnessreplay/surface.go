// SPDX-License-Identifier: Apache-2.0

package harnessreplay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
)

// Leased finds the open run of the instance that a key is of, by the id of the run or "".
type Leased func(key, run string) (*harnesses.Views, error)

// Surface serves the models of the runs that of finds, as the surface of the gateway does, for tests on the
// fake of llm, which has none. It returns its base address.
func Surface(t testing.TB, of Leased) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refuse := func(status int, code string, err error) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": err.Error(), "type": "llm_gateway"}})
		}
		v, err := of(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "")
		if err != nil {
			refuse(http.StatusForbidden, "no_run", err)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var q struct {
			Model    string
			Messages []struct {
				Role, Content string
				ToolCalls     []toolCall `json:"tool_calls"`
				ToolCallID    string     `json:"tool_call_id"`
			}
			Tools []struct {
				Function struct {
					Name, Description string
					Parameters        json.RawMessage
				}
			}
			MaxTokens int `json:"max_tokens"`
		}
		if err := json.Unmarshal(raw, &q); err != nil {
			refuse(http.StatusBadRequest, "request", err)
			return
		}
		req := &llm.Request{MaxTokens: q.MaxTokens}
		for _, m := range q.Messages {
			out := llmproviders.Message{Role: llmproviders.Role(m.Role), Text: m.Content, ToolCallID: m.ToolCallID}
			for _, c := range m.ToolCalls {
				out.ToolCalls = append(out.ToolCalls, llmproviders.ToolCall{ID: c.ID, Name: c.Function.Name, Arguments: c.Function.Arguments})
			}
			req.Messages = append(req.Messages, out)
		}
		for _, d := range q.Tools {
			req.Tools = append(req.Tools, llmproviders.ToolSpec{Name: d.Function.Name, Description: d.Function.Description, Params: d.Function.Parameters})
		}
		var all llmproviders.Collector
		var c *llm.Cap
		var b *llm.Budget
		var full *llmproviders.Overloaded
		err = v.Model.Stream(r.Context(), llm.Tier(q.Model), req, &all)
		switch {
		case errors.As(err, &c):
			refuse(http.StatusForbidden, "cap", err)
			return
		case errors.As(err, &b):
			refuse(http.StatusForbidden, "budget", err)
			return
		case errors.Is(err, llm.ErrPaused):
			refuse(http.StatusForbidden, "paused", err)
			return
		case errors.As(err, &full):
			refuse(http.StatusTooManyRequests, "overloaded", errors.New("the model is overloaded"))
			return
		case err != nil:
			refuse(http.StatusBadGateway, "failed", errors.New("the model did not answer"))
			return
		}
		got, err := all.Response()
		if err != nil {
			refuse(http.StatusBadGateway, "failed", err)
			return
		}
		m := map[string]any{"role": "assistant", "content": got.Message.Text}
		finish := map[llmproviders.Finish]string{llmproviders.FinishToolCalls: "tool_calls", llmproviders.FinishLength: "length", llmproviders.FinishFiltered: "content_filter"}[got.Finish]
		if finish == "" {
			finish = "stop"
		}
		var list []any
		for _, c := range got.Message.ToolCalls {
			list = append(list, map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": c.Arguments}})
		}
		if list != nil {
			m["tool_calls"] = list
		}
		reply := map[string]any{"object": "chat.completion", "model": q.Model, "choices": []any{map[string]any{"index": 0, "message": m, "finish_reason": finish}}}
		if u := got.Usage; u != nil {
			reply["usage"] = map[string]any{"prompt_tokens": u.InputTokens, "completion_tokens": u.OutputTokens, "total_tokens": u.InputTokens + u.OutputTokens}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

// Facade gives the process the tools of the runs that of finds, as tools-mcp-facade does over MCP.
func (p *Process) Facade(of Leased) {
	p.List = func(_ context.Context, key, run string) (out []Tool, _ error) {
		v, err := of(key, run)
		if err != nil {
			return nil, err
		}
		for _, s := range v.Tools.Specs() {
			out = append(out, Tool{s.Name, s.Description, s.Params})
		}
		return out, nil
	}
	p.Call = func(ctx context.Context, key, run, name string, args json.RawMessage) (string, error) {
		v, err := of(key, run)
		if err != nil {
			return "", err
		}
		r, err := v.Tools.Invoke(ctx, &tools.InvokeRequest{Name: name, Args: args})
		if err != nil {
			return "", fmt.Errorf("the call: %w", err)
		}
		return r.Body, nil
	}
	p.Toolsets = append(p.Toolsets, Toolset{Name: FacadeToolset, Status: "enabled"})
}
