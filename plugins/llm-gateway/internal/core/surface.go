// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"time"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	maxBody  = 16 << 20         // of a request, in bytes
	bodyWait = 30 * time.Second // for the whole of it
	sendWait = 30 * time.Second // for a client to take one part of an answer
)

// serve opens the surface: the verifier of the keys, the two routes of their holders and the two by which
// an administrator makes and deletes one, on the internal listener.
// Its one wire format is that of chat completions (ADR-012 decision 13).
func (g *gateway) serve(c *kernel.Context, mint tenants.Mint, ids identities.Registry, routes httpdef.Routes) error {
	if err := ids.Register(c, issuer, verifier{g, c, mint}); err != nil {
		return err
	}
	for _, r := range []struct {
		pattern string
		asks    tenants.Permission
		do      http.HandlerFunc
	}{{"POST /v1/llm/chat/completions", tenants.ModelsUse, g.chat}, {"GET /v1/llm/models", tenants.ModelsUse, g.models},
		{"PUT /v1/admin/harness-keys/{instance}", tenants.SecretsWrite, g.makeKey}, {"DELETE /v1/admin/harness-keys/{instance}", tenants.SecretsWrite, g.dropKey}} {
		if err := routes.Handle(c, httpdef.Route{Listener: httpdef.Internal, Pattern: r.pattern, Permission: r.asks, Handler: r.do}); err != nil && !errors.Is(err, httpdef.ErrListener) {
			return err // a process of a role with no such listener serves the view alone
		}
	}
	return nil
}

// fault is an answer that refuses, in the form of the API.
type fault struct {
	status  int
	code    string
	message string
	after   time.Duration
}

func (f *fault) Error() string { return f.message }

// faultOf maps an error of a request. What another try of a client cannot cure is 403, since
// clients try a 429 and a 5xx again.
func faultOf(err error) *fault {
	var own *fault
	var c *llm.Cap
	var b *llm.Budget
	var full *llmproviders.Overloaded
	refused := func(code string) *fault { return &fault{http.StatusForbidden, code, err.Error(), 0} }
	switch {
	case errors.As(err, &own):
		return own
	case errors.Is(err, llm.ErrNoRun):
		return refused("no_run")
	case errors.Is(err, llm.ErrPaused):
		return refused("paused")
	case errors.Is(err, llm.ErrSuspended):
		return refused("suspended")
	case errors.Is(err, llm.ErrTier):
		return refused("tier")
	case errors.As(err, &c):
		return refused("cap")
	case errors.As(err, &b):
		return refused("budget")
	case errors.Is(err, llm.ErrDenied):
		return refused("denied")
	case errors.As(err, &full):
		return &fault{http.StatusTooManyRequests, "overloaded", "the model is overloaded", full.RetryAfter}
	case errors.Is(err, llmproviders.ErrRequest):
		return &fault{http.StatusBadRequest, "request", err.Error(), 0}
	case errors.Is(err, tenanttrees.ErrNoTree):
		return &fault{http.StatusServiceUnavailable, "starting", "the rows of the tenant start: try again", time.Second}
	}
	// The error may name what is behind the gateway.
	return &fault{http.StatusBadGateway, "failed", "the model did not answer", 0}
}

func (f *fault) body() any {
	return map[string]any{"error": map[string]any{"message": f.message, "type": "llm_gateway", "code": f.code}}
}

func (f *fault) write(w http.ResponseWriter) {
	if f.status == http.StatusTooManyRequests || f.status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(f.after.Seconds())))))
	}
	answer(w, f.status, f.body())
}

func answer(w http.ResponseWriter, status int, body any) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(sendWait))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(body)
}

// visit returns the run that is open for the instance whose key the request carried, for the life
// of one call here, and what ends that. It ends with the run on whichever replica that ends.
func (g *gateway) visit(ctx context.Context) (*run, func(), error) {
	h, leave, err := g.enter(ctx)
	if errors.Is(err, tenants.ErrNoTenant) {
		err = &fault{http.StatusUnauthorized, "key", "the request carries no key of an instance", 0}
	}
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (*run, func(), error) { leave(); return nil, nil, err }
	caller, _ := identities.FromContext(ctx)
	instance, ours := llm.InstanceOf(caller.Subject())
	if !ours || caller.Tenant() != h.Tenant() {
		return fail(&fault{http.StatusUnauthorized, "key", "the request carries no key of an instance", 0})
	}
	now := g.clk.Now()
	s, err := exec(ctx, g, getKey, instanceKey{instance})
	if err != nil {
		return fail(err)
	}
	if !s.open(now) {
		return fail(llm.ErrNoRun)
	}
	g.mu.Lock()
	for r := range g.open {
		if r.id.Opening == s.Opening && r.scope != nil {
			g.mu.Unlock()
			if cause, _ := r.ended(); cause != nil {
				return fail(cause)
			}
			return r, leave, nil // it was opened here
		}
	}
	g.mu.Unlock()
	r := &run{g: g, c: g.act, tenant: h, tiers: llm.Between(llm.Tier(s.Lowest), llm.Tier(s.Highest)), id: s}
	r.begin(s.Ends.Sub(now))
	return r, func() { g.forget(r); leave() }, nil
}

// models lists the tiers of the run, as models.
func (g *gateway) models(w http.ResponseWriter, req *http.Request) {
	r, leave, err := g.visit(req.Context())
	if err != nil {
		faultOf(err).write(w)
		return
	}
	defer leave()
	list := []any{}
	for _, t := range r.tiers {
		list = append(list, map[string]any{"id": t, "object": "model", "created": 0, "owned_by": issuer})
	}
	answer(w, http.StatusOK, map[string]any{"object": "list", "data": list})
}

func (g *gateway) chat(w http.ResponseWriter, req *http.Request) {
	r, leave, err := g.visit(req.Context())
	if err != nil {
		faultOf(err).write(w)
		return
	}
	defer leave()
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyWait))
	raw, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxBody))
	if err != nil {
		(&fault{http.StatusBadRequest, "request", "the body does not read, or is too long", 0}).write(w)
		return
	}
	body, asked, err := readChat(raw)
	if err != nil {
		faultOf(err).write(w)
		return
	}
	sse := &events{w: w, id: "chatcmpl-" + strconv.FormatInt(g.clk.Now().UnixNano(), 36), model: body.Model, created: g.clk.Now().Unix(), usage: body.StreamOptions.IncludeUsage}
	var whole llmproviders.Collector
	var out llmproviders.ChunkSink = &whole
	if body.Stream {
		out = sse
	}
	err = r.stream(req.Context(), llm.Tier(body.Model), asked, out)
	var resp *llmproviders.CompletionResponse
	if err == nil && !body.Stream {
		resp, err = whole.Response()
	}
	if err != nil {
		f := faultOf(err)
		if f.status == http.StatusBadGateway { // with no text of the error, which may repeat the request
			g.log.WarnContext(req.Context(), "a request on the surface failed", "run", r.id.Run)
		}
		if sse.begun {
			sse.send(f.body())
			return
		}
		f.write(w)
		return
	}
	if body.Stream {
		sse.end()
		return
	}
	m := map[string]any{"role": "assistant", "content": resp.Message.Text}
	if calls := resp.Message.ToolCalls; len(calls) > 0 {
		var list []any
		for _, c := range calls {
			list = append(list, map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": c.Arguments}})
		}
		if m["tool_calls"] = list; resp.Message.Text == "" {
			m["content"] = nil
		}
	}
	reply := map[string]any{"id": sse.id, "object": "chat.completion", "created": sse.created, "model": body.Model,
		"choices": []any{map[string]any{"index": 0, "message": m, "finish_reason": reason(resp.Finish)}}}
	if resp.Usage != nil {
		reply["usage"] = usageBody(resp.Usage)
	}
	answer(w, http.StatusOK, reply)
}

func usageBody(u *llmproviders.Usage) any {
	return map[string]any{"prompt_tokens": u.InputTokens, "completion_tokens": u.OutputTokens, "total_tokens": u.InputTokens + u.OutputTokens,
		"prompt_tokens_details": map[string]any{"cached_tokens": u.CachedTokens}}
}

func reason(f llmproviders.Finish) string {
	switch f {
	case llmproviders.FinishToolCalls:
		return "tool_calls"
	case llmproviders.FinishLength:
		return "length"
	case llmproviders.FinishFiltered:
		return "content_filter"
	}
	return "stop"
}

// events is the ChunkSink that writes an answer as server-sent events.
type events struct {
	w         http.ResponseWriter
	id, model string
	created   int64
	usage     bool // the client asked for it
	begun     bool
	last      *llmproviders.Usage
}

func (e *events) Send(k *llmproviders.Chunk) error {
	delta := map[string]any{}
	if !e.begun {
		delta["role"] = "assistant"
	}
	if k.Text != "" {
		delta["content"] = k.Text
	}
	var calls []any
	for _, t := range k.ToolCalls {
		c := map[string]any{"index": t.Index, "function": map[string]any{"arguments": t.Arguments}}
		if t.ID != "" {
			c["id"], c["type"], c["function"] = t.ID, "function", map[string]any{"name": t.Name, "arguments": t.Arguments}
		}
		calls = append(calls, c)
	}
	if calls != nil {
		delta["tool_calls"] = calls
	}
	choice := map[string]any{"index": 0, "delta": delta, "finish_reason": nil}
	if k.Finish != "" {
		choice["finish_reason"] = reason(k.Finish)
	}
	if k.Usage != nil {
		u := *k.Usage
		e.last = &u
	}
	return e.send(e.event([]any{choice}, nil))
}

func (e *events) event(choices []any, usage any) any {
	out := map[string]any{"id": e.id, "object": "chat.completion.chunk", "created": e.created, "model": e.model, "choices": choices}
	if usage != nil {
		out["usage"] = usage
	}
	return out
}

func (e *events) send(v any) error {
	if !e.begun {
		e.begun = true
		e.w.Header().Set("Content-Type", "text/event-stream")
		e.w.Header().Set("Cache-Control", "no-store")
		e.w.WriteHeader(http.StatusOK)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return e.write(b)
}

func (e *events) write(b []byte) error {
	rc := http.NewResponseController(e.w)
	_ = rc.SetWriteDeadline(time.Now().Add(sendWait))
	if _, err := fmt.Fprintf(e.w, "data: %s\n\n", b); err != nil {
		return fmt.Errorf("the client left: %w", err)
	}
	if err := rc.Flush(); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		return fmt.Errorf("the client left: %w", err)
	}
	return nil
}

func (e *events) end() {
	if e.usage && e.last != nil {
		_ = e.send(e.event([]any{}, usageBody(e.last)))
	}
	_ = e.write([]byte("[DONE]"))
}

// The body of a request, with the fields that the gateway knows and no other: one that it passed
// on unknown would be the one part that nobody scrubbed.
type chatBody struct {
	Model          string          `json:"model"`
	Messages       []chatMessage   `json:"messages"`
	Tools          []chatTool      `json:"tools"`
	ToolChoice     json.RawMessage `json:"tool_choice"`
	ResponseFormat *struct {
		Type       string `json:"type"`
		JSONSchema *struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Schema      json.RawMessage `json:"schema"`
			Strict      *bool           `json:"strict"`
		} `json:"json_schema"`
	} `json:"response_format"`
	MaxTokens           int             `json:"max_tokens"`
	MaxCompletionTokens int             `json:"max_completion_tokens"`
	Temperature         *float64        `json:"temperature"`
	Stop                json.RawMessage `json:"stop"`
	N                   *int            `json:"n"`
	Stream              bool            `json:"stream"`
	StreamOptions       struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
}

type chatMessage struct {
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	ToolCalls []struct {
		Index    *int   `json:"index"`
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
	ToolCallID string `json:"tool_call_id"`
}

type chatTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

func bad(format string, a ...any) error {
	return &fault{http.StatusBadRequest, "request", fmt.Sprintf(format, a...), 0}
}

func readChat(raw []byte) (*chatBody, *llm.Request, error) {
	b, d := &chatBody{}, json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(b); err != nil {
		if m := regexp.MustCompile(`unknown field "([^"]{1,64})"`).FindStringSubmatch(err.Error()); m != nil {
			return nil, nil, bad("the field %q is not one that the gateway knows, and nothing would scrub it", m[1])
		}
		return nil, nil, bad("the body is no request for a chat completion")
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, nil, bad("something follows the request in the body")
	}
	r := &llm.Request{MaxTokens: b.MaxCompletionTokens, Temperature: b.Temperature}
	switch {
	case b.N != nil && *b.N != 1:
		return nil, nil, bad("n is 1: a request has one answer")
	case b.MaxTokens < 0 || b.MaxCompletionTokens < 0 || b.MaxTokens > 0 && b.MaxCompletionTokens > 0:
		return nil, nil, bad("one of max_tokens and max_completion_tokens may be given, and is not negative")
	case b.MaxTokens > 0:
		r.MaxTokens = b.MaxTokens
	}
	for i, m := range b.Messages {
		text, err := textOf(m.Content)
		if err != nil {
			return nil, nil, bad("the content of messages[%d] is no text and no list of parts of the type text", i)
		}
		out := llmproviders.Message{Role: llmproviders.Role(m.Role), Text: text, ToolCallID: m.ToolCallID}
		for j, c := range m.ToolCalls {
			if c.Type != "function" && c.Type != "" {
				return nil, nil, bad("tool_calls[%d] of messages[%d] is no function", j, i)
			}
			out.ToolCalls = append(out.ToolCalls, llmproviders.ToolCall{ID: c.ID, Name: c.Function.Name, Arguments: c.Function.Arguments})
		}
		r.Messages = append(r.Messages, out)
	}
	for i, t := range b.Tools {
		if t.Type != "function" {
			return nil, nil, bad("tools[%d] is no function", i)
		}
		params := t.Function.Parameters
		if absent(params) {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		r.Tools = append(r.Tools, llmproviders.ToolSpec{Name: t.Function.Name, Description: t.Function.Description, Params: params})
	}
	if !absent(b.ToolChoice) {
		var choice string
		if err := json.Unmarshal(b.ToolChoice, &choice); err != nil || choice != "auto" && choice != "none" && choice != "required" {
			return nil, nil, bad("tool_choice is auto, none or required")
		}
		if choice != "auto" {
			r.ToolChoice = llmproviders.ToolChoice(choice)
		}
	}
	if !absent(b.Stop) {
		var one string
		if err := json.Unmarshal(b.Stop, &one); err == nil {
			r.Stop = []string{one}
		} else if err := json.Unmarshal(b.Stop, &r.Stop); err != nil {
			return nil, nil, bad("stop is a text or a list of texts")
		}
	}
	if f := b.ResponseFormat; f != nil {
		switch {
		case f.Type == "text" && f.JSONSchema == nil:
		case f.Type == "json_schema" && f.JSONSchema != nil && !absent(f.JSONSchema.Schema) && f.JSONSchema.Description == "":
			r.Answer = f.JSONSchema.Schema // which has the one name that the provider gives it
		default:
			return nil, nil, bad("response_format is text, or json_schema with a schema and no description beside it")
		}
	}
	return b, r, nil
}

func absent(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }

// textOf reads the content of a message: a text, nothing, or parts that are texts.
func textOf(raw json.RawMessage) (string, error) {
	if absent(raw) {
		return "", nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text, nil
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&parts); err != nil {
		return "", err
	}
	for _, p := range parts {
		if p.Type != "text" {
			return "", errors.New("another type")
		}
		text += p.Text
	}
	return text, nil
}
