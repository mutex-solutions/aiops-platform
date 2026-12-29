// SPDX-License-Identifier: Apache-2.0

// Package wire speaks the OpenAI-compatible API as a client: chat completions, whole and as
// server-sent events, embeddings and the list of models. It imports the standard library and the
// definition, whose types it maps to the ones of the API.
package wire

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
)

const (
	// maxAnswer is what is read of one answer, in bytes, and maxEvent of one event of a stream.
	maxAnswer = 64 << 20
	maxEvent  = 8 << 20
	// maxFault is what is read of the text of a refusal, and maxReason what an error keeps of it.
	maxFault  = 64 << 10
	maxReason = 500
	// maxWait is the longest wait that a refusal may ask for.
	maxWait = 24 * time.Hour
)

// Config is how one upstream is reached.
type Config struct {
	BaseURL string // with no slash at its end
	// LimitField is the field of a request that holds MaxTokens.
	LimitField string
	// AnswerFormat is json_object for an upstream that takes no schema, which then stands in the text of the
	// request. Every other value is json_schema.
	AnswerFormat string
	// Extra are more fields of a chat request, none of which Writes names.
	Extra map[string]json.RawMessage
	// Key returns the key of the upstream for a call, "" for none.
	Key func(context.Context) (string, error)
}

// Client is the llmproviders.Provider of one upstream.
type Client struct {
	http *http.Client
	cfg  Config
	most int64 // maxAnswer, which a test lowers
}

// New returns a client that calls through hc. It follows no redirect: one would carry the prompt,
// and to the same host the key, to where no row config points.
func New(hc *http.Client, cfg Config) *Client {
	own := *hc
	own.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{&own, cfg, maxAnswer}
}

type function struct {
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type tool struct {
	Type     string   `json:"type"`
	Function function `json:"function"`
}

type called struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type toolCall struct {
	Index    *int   `json:"index,omitempty"` // of a stream
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function called `json:"function"`
}

type message struct {
	Role       string     `json:"role,omitempty"`
	Content    *string    `json:"content"` // null beside tool calls
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type usage struct {
	Prompt     int64 `json:"prompt_tokens"`
	Completion int64 `json:"completion_tokens"`
	Details    *struct {
		Cached int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

func (u *usage) model() *llmproviders.Usage {
	if u == nil {
		return nil
	}
	out := &llmproviders.Usage{InputTokens: u.Prompt, OutputTokens: u.Completion}
	if u.Details != nil {
		out.CachedTokens = u.Details.Cached
	}
	return out
}

// answer is a whole completion, with the Message of each choice, or an event of one, with the
// Delta. A stream may report a fault in place of an event.
type answer struct {
	Model   string `json:"model"`
	Choices []struct {
		Index   int     `json:"index"`
		Message message `json:"message"`
		Delta   message `json:"delta"`
		Finish  string  `json:"finish_reason"`
	} `json:"choices"`
	Usage *usage          `json:"usage"`
	Error json.RawMessage `json:"error"`
}

// faulty reports whether e, the error of an answer, is a failure that came under the status of a
// success.
func faulty(e json.RawMessage) bool { return len(e) > 0 && string(e) != "null" }

// written are the fields of a chat request that a config does not set by Extra: those of body, and n, since one
// choice is read.
//
//kernelcheck:allow-var a list, which nothing writes
var written = []string{"model", "messages", "tools", "tool_choice", "response_format", "max_tokens", "max_completion_tokens", "temperature", "stop", "stream", "stream_options", "n"}

// Writes reports whether field is one of them, in any case: some servers read a name without regard to it.
func Writes(field string) bool { return slices.Contains(written, strings.ToLower(field)) }

// body is req in the terms of the API.
func (c *Client) body(req *llmproviders.CompletionRequest, stream bool) map[string]any {
	messages := make([]message, len(req.Messages))
	for i, m := range req.Messages {
		out := message{Role: string(m.Role), Content: &m.Text, ToolCallID: m.ToolCallID}
		for _, t := range m.ToolCalls {
			out.ToolCalls = append(out.ToolCalls, toolCall{ID: t.ID, Type: "function", Function: called{t.Name, t.Arguments}})
		}
		if len(out.ToolCalls) > 0 && m.Text == "" {
			out.Content = nil
		}
		messages[i] = out
	}
	var format any
	switch {
	case req.Answer == nil:
	case c.cfg.AnswerFormat == "json_object":
		format = map[string]any{"type": "json_object"}
		text := "Answer with one JSON object of this JSON Schema and nothing else:\n" + string(req.Answer)
		if last := &messages[len(messages)-1]; last.Role == string(llmproviders.User) {
			text = *last.Content + "\n\n" + text
			last.Content = &text // another text, since the one that is there is of req
		} else {
			messages = append(messages, message{Role: string(llmproviders.User), Content: &text})
		}
	default:
		format = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "answer", "schema": req.Answer}}
	}
	b := map[string]any{"model": req.Model, "messages": messages}
	if len(req.Tools) > 0 {
		tools := make([]tool, len(req.Tools))
		for i, t := range req.Tools {
			tools[i] = tool{"function", function{t.Name, t.Description, t.Params}}
		}
		b["tools"] = tools
		if req.ToolChoice != llmproviders.ToolAuto {
			b["tool_choice"] = req.ToolChoice
		}
	}
	if format != nil {
		b["response_format"] = format
	}
	if req.MaxTokens > 0 {
		b[c.cfg.LimitField] = req.MaxTokens
	}
	if req.Temperature != nil {
		b["temperature"] = *req.Temperature
	}
	if len(req.Stop) > 0 {
		b["stop"] = req.Stop
	}
	if stream {
		b["stream"], b["stream_options"] = true, map[string]any{"include_usage": true}
	}
	for field, v := range c.cfg.Extra {
		b[field] = v
	}
	return b
}

// Complete asks for a whole answer.
func (c *Client) Complete(ctx context.Context, req *llmproviders.CompletionRequest) (*llmproviders.CompletionResponse, error) {
	if err := req.Check(); err != nil {
		return nil, err
	}
	var a answer
	err := c.whole(ctx, http.MethodPost, "/chat/completions", c.body(req, false), &a)
	switch {
	case err != nil:
		return nil, err
	case len(a.Choices) == 0:
		return nil, errors.New("the upstream answered with no choice")
	}
	ch := a.Choices[0]
	out := &llmproviders.CompletionResponse{Model: a.Model, Message: llmproviders.Message{Role: llmproviders.Assistant}, Usage: a.Usage.model()}
	if ch.Message.Content != nil {
		out.Message.Text = *ch.Message.Content
	}
	for i, t := range ch.Message.ToolCalls {
		out.Message.ToolCalls = append(out.Message.ToolCalls, llmproviders.ToolCall{ID: cmp.Or(t.ID, madeID(i)), Name: t.Function.Name, Arguments: t.Function.Arguments})
	}
	out.Finish = finish(cmp.Or(ch.Finish, "stop"), len(out.Message.ToolCalls) > 0)
	return out, nil
}

// madeID is the id of the tool call i of an answer whose upstream gives none.
func madeID(i int) string { return "call-" + strconv.Itoa(i) }

// finish maps the reason of the API. Some servers say stop beside the calls that they ask for.
func finish(reason string, calls bool) llmproviders.Finish {
	switch reason {
	case "stop", "tool_calls":
		if calls {
			return llmproviders.FinishToolCalls
		}
		return llmproviders.FinishStop
	case "length":
		return llmproviders.FinishLength
	case "content_filter":
		return llmproviders.FinishFiltered
	}
	return llmproviders.FinishOther
}

// Stream asks for an answer as server-sent events and sends their parts as they come. The usage
// arrives after the reason of the end, so the last chunk waits for the end of the events.
func (c *Client) Stream(ctx context.Context, req *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
	if err := req.Check(); err != nil {
		return err
	}
	resp, key, err := c.do(ctx, http.MethodPost, "/chat/completions", c.body(req, true))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	last, reason, calls, begun := llmproviders.Chunk{}, "", callIndex{at: map[int]int{}}, false
	err = events(io.LimitReader(resp.Body, c.most), func(data []byte) error {
		var a answer
		if err := json.Unmarshal(data, &a); err != nil {
			return fmt.Errorf("an event of the upstream is no JSON: %w", err)
		}
		if faulty(a.Error) {
			err := refusal(0, 0, a.Error, key)
			if begun { // Work may have started before the first visible chunk. Never retry it.
				return errors.New(strings.TrimPrefix(err.Error(), llmproviders.ErrUntaken.Error()+": "))
			}
			return err
		}
		begun = true
		last.Model = cmp.Or(a.Model, last.Model)
		if a.Usage != nil {
			last.Usage = a.Usage.model()
		}
		for _, ch := range a.Choices {
			if ch.Index != 0 {
				continue
			}
			k := llmproviders.Chunk{ToolCalls: calls.parts(ch.Delta.ToolCalls)}
			if ch.Delta.Content != nil {
				k.Text = *ch.Delta.Content
			}
			reason = cmp.Or(ch.Finish, reason)
			if k.Text != "" || k.ToolCalls != nil {
				if err := out.Send(&k); err != nil {
					return err
				}
			}
		}
		return nil
	})
	switch {
	case err != nil:
		return cmp.Or(ctx.Err(), err)
	case reason == "":
		return errors.New("the upstream ended the stream before the answer")
	}
	last.Finish = finish(reason, len(calls.ids) > 0)
	return out.Send(&last)
}

// callIndex numbers the tool calls of one stream from 0, as they begin. An upstream names the call
// of a part by its index, by its id, by both, or by neither for the call that it is at; a part with
// neither that names a function begins a call.
type callIndex struct {
	ids []string
	at  map[int]int // the index of the upstream to that of the call
}

func (x *callIndex) parts(from []toolCall) (out []llmproviders.ToolCallChunk) {
	for _, t := range from {
		i, known := len(x.ids)-1, len(x.ids) > 0
		if t.Index != nil {
			i, known = x.at[*t.Index], x.has(*t.Index)
		} else if t.ID == "" && t.Function.Name != "" {
			known = false
		}
		if known && t.ID != "" && t.ID != x.ids[i] { // a second call at one index
			known = false
		}
		part := llmproviders.ToolCallChunk{Index: i, Arguments: t.Function.Arguments}
		if !known {
			part.Index = len(x.ids)
			part.ID, part.Name = cmp.Or(t.ID, madeID(part.Index)), t.Function.Name
			x.ids = append(x.ids, part.ID)
			if t.Index != nil {
				x.at[*t.Index] = part.Index
			}
		}
		out = append(out, part)
	}
	return out
}

func (x *callIndex) has(index int) bool { _, ok := x.at[index]; return ok }

// Embed asks for the vectors of req.
func (c *Client) Embed(ctx context.Context, req *llmproviders.EmbedRequest) (*llmproviders.EmbedResponse, error) {
	if err := req.Check(); err != nil {
		return nil, err
	}
	var a struct {
		Model string `json:"model"`
		Data  []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Usage *usage `json:"usage"`
	}
	if err := c.whole(ctx, http.MethodPost, "/embeddings", map[string]any{"model": req.Model, "input": req.Input}, &a); err != nil {
		return nil, err
	}
	out := &llmproviders.EmbedResponse{Model: a.Model, Vectors: make([][]float32, len(req.Input)), Usage: a.Usage.model()}
	for _, d := range a.Data {
		if d.Index < 0 || d.Index >= len(out.Vectors) || out.Vectors[d.Index] != nil || len(d.Embedding) == 0 {
			return nil, fmt.Errorf("the upstream answered with a vector at %d that is empty, is there twice or that no text asked for", d.Index)
		}
		out.Vectors[d.Index] = d.Embedding
	}
	if len(a.Data) != len(req.Input) {
		return nil, fmt.Errorf("the upstream answered with %d vectors for %d texts", len(a.Data), len(req.Input))
	}
	return out, nil
}

// Models lists the models of the upstream.
func (c *Client) Models(ctx context.Context) ([]llmproviders.Model, error) {
	var a struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := c.whole(ctx, http.MethodGet, "/models", nil, &a); err != nil {
		return nil, err
	}
	if a.Data == nil {
		return nil, errors.New("the upstream answered with no list of models")
	}
	out := make([]llmproviders.Model, len(a.Data))
	for i, m := range a.Data {
		out[i].ID = m.ID
	}
	return out, nil
}

// whole makes a call and reads its whole answer into v. An answer that reports a failure is one,
// whatever its status.
func (c *Client) whole(ctx context.Context, method, path string, body, v any) error {
	resp, key, err := c.do(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, c.most+1))
	switch {
	case err != nil:
		return fmt.Errorf("read the answer of the upstream: %w", cmp.Or(ctx.Err(), err))
	case int64(len(b)) > c.most:
		return fmt.Errorf("the answer of the upstream is over %d bytes", c.most)
	}
	var top struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(b, &top) == nil && faulty(top.Error) {
		return refusal(0, 0, top.Error, key)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("the answer of the upstream does not read: %w", err)
	}
	return nil
}

// do makes a call and returns the answer, whose status is 200, and the key that it carried.
func (c *Client) do(ctx context.Context, method, path string, body any) (*http.Response, string, error) {
	key, err := c.cfg.Key(ctx)
	if err != nil {
		return nil, "", untaken(err)
	}
	var in io.Reader
	if body != nil {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(body); err != nil {
			return nil, "", err
		}
		in = &b
	}
	// With no connection nothing was written. With one the upstream may have the whole request.
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.BaseURL+path, in)
	if err != nil {
		return nil, "", err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if err = fmt.Errorf("call the upstream: %w", cmp.Or(ctx.Err(), err)); !connected.Load() {
			err = untaken(err)
		}
		return nil, "", err
	}
	if resp.StatusCode == http.StatusOK {
		return resp, key, nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxFault))
	return nil, "", refusal(resp.StatusCode, retryAfter(resp.Header.Get("Retry-After"), time.Now()), b, key)
}

func untaken(err error) error { return fmt.Errorf("%w: %w", llmproviders.ErrUntaken, err) }

// refusal maps a status of the API, or the fault of a stream, where status is 0 and the fault may
// carry one, to the errors of the definition.
func refusal(status int, wait time.Duration, body []byte, key string) error {
	code, text := fault(body)
	if status == 0 {
		status = code
	}
	if key != "" { // some servers repeat the key that they refuse
		text = hide(text, key)
	}
	if r := []rune(text); len(r) > maxReason {
		text = string(r[:maxReason]) + "..."
	}
	switch status {
	case http.StatusTooManyRequests, http.StatusServiceUnavailable, 529: // 529: a site is overloaded, by custom
		return &llmproviders.Overloaded{RetryAfter: wait, Reason: fmt.Sprintf("status %d: %q", status, text)}
	case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return fmt.Errorf("%w by the upstream, status %d: %q", llmproviders.ErrRequest, status, text)
	case http.StatusUnauthorized, http.StatusForbidden:
		if key == "" {
			return untaken(fmt.Errorf("the upstream asks for a key, and the tenant has no secret with one, status %d: %q", status, text))
		}
		return untaken(fmt.Errorf("the upstream refuses the key, status %d: %q", status, text))
	case http.StatusPaymentRequired:
		return untaken(fmt.Errorf("the upstream asks for a payment, status %d: %q", status, text))
	}
	if status >= 300 && status < 400 {
		return untaken(fmt.Errorf("the upstream answers with a redirect, status %d, which is not followed", status))
	}
	return fmt.Errorf("the upstream failed, status %d: %q", status, text)
}

// hide takes key, which is printable ASCII, out of text, with each of its characters as it is or
// as JSON escapes it: fault returns some of a body as it came.
func hide(text, key string) string {
	var p strings.Builder
	for _, c := range key {
		fmt.Fprintf(&p, `(?:\\*%s|\\+u00(?i:%02x))`, regexp.QuoteMeta(string(c)), c)
	}
	return regexp.MustCompile(p.String()).ReplaceAllLiteralString(text, "[key]")
}

// fault reads the forms in which servers of the API describe a failure: an object or a text under
// error, or its fields at the top. The code is 0 where it is no number.
func fault(body []byte) (code int, text string) {
	type fields struct {
		Message string          `json:"message"`
		Detail  json.RawMessage `json:"detail"`
		Code    any             `json:"code"`
		Error   json.RawMessage `json:"error"`
	}
	var top fields
	_ = json.Unmarshal(body, &top)
	if len(top.Error) > 0 {
		body = top.Error
	}
	if top = (fields{}); json.Unmarshal(body, &top) != nil {
		_ = json.Unmarshal(body, &top.Message) // a text
	}
	switch v := top.Code.(type) {
	case float64:
		code = int(v)
	case string:
		if code, _ = strconv.Atoi(v); v == "rate_limit_exceeded" {
			code = http.StatusTooManyRequests
		}
	}
	return code, strings.TrimSpace(cmp.Or(top.Message, string(top.Detail), string(body)))
}

// retryAfter reads the header: seconds, or a date.
func retryAfter(v string, now time.Time) time.Duration {
	if s, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(s) {
		return time.Duration(max(0, min(s, maxWait.Seconds())) * float64(time.Second))
	}
	if at, err := http.ParseTime(v); err == nil {
		return max(0, min(at.Sub(now), maxWait))
	}
	return 0
}
