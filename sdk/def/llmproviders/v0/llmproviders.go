// SPDX-License-Identifier: Apache-2.0

package llmproviders

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the llmProviders registry, class `-` (open) on both sides, at major 0.
var Key = kernel.NewKey[Registry]("llmProviders", 0)

var (
	// ErrName refuses a registration under an empty name or a name already registered.
	ErrName = errors.New("llmproviders: the name is empty or already registered")
	// ErrRequest refuses a request that no upstream takes (Check), or that this one does not: an
	// unknown model, a prompt over its context. The same request fails again.
	ErrRequest = errors.New("llmproviders: the request is refused")
	// ErrUntaken is in the error of a call that no model worked on, so that nobody bills for it: the
	// request did not leave, or the upstream refused it before any work, as for its key. A provider
	// that cannot tell, as after a timeout of the answer or a failure of the upstream, leaves it out.
	ErrUntaken = errors.New("llmproviders: no model took the request")
)

// Overloaded is the refusal of an upstream that has no room for the call now: a rate limit, a
// full queue, a server that sheds load. The call may succeed later. Read it with errors.As.
type Overloaded struct {
	// RetryAfter is how long the upstream asks to wait, 0 where it does not say.
	RetryAfter time.Duration
	// Reason is the text of the upstream, to be logged as data.
	Reason string
}

func (o *Overloaded) Error() string {
	return fmt.Sprintf("llmproviders: the upstream is overloaded (retry after %s): %s", o.RetryAfter, o.Reason)
}

// Role says who a message is from.
type Role string

// The roles.
const (
	System    Role = "system"
	User      Role = "user"
	Assistant Role = "assistant"
	Tool      Role = "tool"
)

// Message is one message of a conversation.
type Message struct {
	Role Role   `json:"role"`
	Text string `json:"text,omitempty"`
	// ToolCalls are the calls that a message of the assistant asks for.
	ToolCalls []ToolCall `json:"toolCalls,omitempty"`
	// ToolCallID is the call that a message of a tool answers.
	ToolCallID string `json:"toolCallId,omitempty"`
}

// ToolCall is a call that the model asks for. Arguments is the text that the model wrote, unread:
// it is meant to be a JSON object in the schema of the tool, and a model may miss that.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolSpec describes a tool that the model may call. Params is a JSON Schema of an object.
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Params      json.RawMessage `json:"params"`
}

// ToolChoice says whether the model may, must not or must call a tool.
type ToolChoice string

// The choices. The zero value leaves it to the model.
const (
	ToolAuto     ToolChoice = ""
	ToolNone     ToolChoice = "none"
	ToolRequired ToolChoice = "required"
)

// CompletionRequest asks for the next message of a conversation.
type CompletionRequest struct {
	Model      string     `json:"model"` // the id of a Model of the provider
	Messages   []Message  `json:"messages"`
	Tools      []ToolSpec `json:"tools,omitempty"`
	ToolChoice ToolChoice `json:"toolChoice,omitempty"`
	// Answer is the JSON Schema that the text of the answer is to satisfy; nil for free text. An
	// upstream may ignore it, so the caller checks what it gets.
	Answer      json.RawMessage `json:"answer,omitempty"`
	MaxTokens   int             `json:"maxTokens,omitempty"`   // of the answer; 0 leaves it to the upstream
	Temperature *float64        `json:"temperature,omitempty"` // 0 to 2; nil leaves it to the upstream
	Stop        []string        `json:"stop,omitempty"`        // texts that end the answer
}

// Finish says why an answer ended.
type Finish string

// The ends of an answer.
const (
	FinishStop      Finish = "stop"      // the model was done
	FinishToolCalls Finish = "toolCalls" // the answer asks for the calls of its message
	FinishLength    Finish = "length"    // cut at MaxTokens or at the context of the model
	FinishFiltered  Finish = "filtered"  // cut by a filter of the upstream
	FinishOther     Finish = "other"     // a reason of the upstream's own
)

// Usage is what a call cost in tokens, as the upstream counted it. CachedTokens are those of
// InputTokens that the upstream had in its cache.
type Usage struct {
	InputTokens  int64 `json:"inputTokens"`
	CachedTokens int64 `json:"cachedTokens,omitempty"`
	OutputTokens int64 `json:"outputTokens,omitempty"`
}

// Counted reports whether u is a count, by which a request is charged and not by its estimate: it is there,
// none of it is negative or absurd, and a request has a token at least.
func (u *Usage) Counted() bool {
	const absurd = 1 << 40
	return u != nil && u.CachedTokens >= 0 && u.InputTokens > 0 && u.InputTokens >= u.CachedTokens && u.OutputTokens >= 0 && u.InputTokens < absurd && u.OutputTokens < absurd
}

// CompletionResponse is a whole answer.
type CompletionResponse struct {
	Model   string  `json:"model"`   // the model that answered, by the name the upstream gives it
	Message Message `json:"message"` // of the Assistant
	Finish  Finish  `json:"finish"`
	// Usage is nil where the upstream reports none, and the dispatcher then meters by its
	// fallback (03-c3-kernel.md section 8.7). A provider never makes one up.
	Usage *Usage `json:"usage,omitempty"`
}

// Chunk is a part of an answer that is streamed. The last one, and no other, has a Finish, with
// the Model and the Usage of the whole answer; it may hold text too.
type Chunk struct {
	Text      string          `json:"text,omitempty"`
	ToolCalls []ToolCallChunk `json:"toolCalls,omitempty"`
	Model     string          `json:"model,omitempty"`
	Finish    Finish          `json:"finish,omitempty"`
	Usage     *Usage          `json:"usage,omitempty"`
}

// ToolCallChunk is a part of the tool call at Index, from 0. The first part of a call has its ID
// and its Name; the Arguments of all its parts, joined, are its arguments.
type ToolCallChunk struct {
	Index     int    `json:"index"`
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

// ChunkSink takes the chunks of one answer, in order and one at a time. An error of Send ends the
// stream. A sink keeps no chunk past its Send.
type ChunkSink interface{ Send(*Chunk) error }

// EmbedRequest asks for the vector of each text of Input.
type EmbedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

// EmbedResponse holds one vector for each text, in the order of the request.
type EmbedResponse struct {
	Model   string      `json:"model"`
	Vectors [][]float32 `json:"vectors"`
	Usage   *Usage      `json:"usage,omitempty"` // as that of a CompletionResponse
}

// Model is a model that an upstream serves. Its limits are values of the operator, on the entry
// of the model in the dispatcher (08-profiles-roadmap-adrs.md section 2.2, BM-1b).
type Model struct {
	ID string `json:"id"`
}

// Provider is the contribution: one upstream. Its methods may be called at once, under a ctx that
// carries the tenant handle. Each returns ctx's error once ctx ends, *Overloaded, ErrRequest and
// ErrUntaken as those say, kernel.ErrInactive once its row is released, a call in flight included, and any
// other error for an upstream that fails. No error holds a credential. It keeps nothing of a call
// after it.
type Provider interface {
	Complete(ctx context.Context, req *CompletionRequest) (*CompletionResponse, error)
	// Stream sends the answer to out as it comes, and returns nil once the last chunk is sent. An
	// answer that breaks off is an error, after the chunks that came; so is an error of out,
	// which Stream returns. A refusal comes before any chunk.
	Stream(ctx context.Context, req *CompletionRequest, out ChunkSink) error
	Embed(ctx context.Context, req *EmbedRequest) (*EmbedResponse, error)
	// Models lists what the upstream serves now.
	Models(ctx context.Context) ([]Model, error)
}

// Registry is what Key serves.
type Registry interface {
	// Register adds p under name as an effect of c's fiber, labelled Label(name), so that the
	// registration leaves when that fiber unloads. It returns ErrName for an empty or taken name,
	// and an error that matches kernel.ErrInactiveEffect when c's fiber is unloading.
	Register(c *kernel.Context, name string, p Provider) error
	// Inventory lists the registered names, sorted; none once the registry is released.
	Inventory() []string
}

// Label is the ledger label of the registration of name.
func Label(name string) string { return "llmProviders:" + name }

func refuse(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrRequest, fmt.Sprintf(format, a...))
}

// Check holds a request to the rules above, which every provider applies before it asks its
// upstream. It returns an error that matches ErrRequest, or nil, and never what a message says.
func (r *CompletionRequest) Check() error {
	switch {
	case r.Model == "" || len(r.Messages) == 0:
		return refuse("it needs a model and a message")
	case r.MaxTokens < 0 || r.Temperature != nil && !(*r.Temperature >= 0 && *r.Temperature <= 2):
		return refuse("maxTokens is not negative, and temperature is from 0 to 2")
	case r.Answer != nil && !object(r.Answer):
		return refuse("answer is a JSON Schema, an object")
	case slices.Contains(r.Stop, ""):
		return refuse("a stop text is empty")
	}
	for i, m := range r.Messages {
		switch m.Role {
		case System, User:
			if len(m.ToolCalls) > 0 || m.ToolCallID != "" {
				return refuse("messages[%d], of the %s, holds a tool call or answers one", i, m.Role)
			}
		case Assistant:
			if m.ToolCallID != "" || slices.ContainsFunc(m.ToolCalls, func(c ToolCall) bool { return c.ID == "" || c.Name == "" }) {
				return refuse("messages[%d], of the assistant, answers a tool call or holds one with no id or no name", i)
			}
		case Tool:
			if len(m.ToolCalls) > 0 || m.ToolCallID == "" {
				return refuse("messages[%d], of a tool, has to name the one call it answers", i)
			}
		default:
			return refuse("messages[%d] has the role %q", i, m.Role)
		}
	}
	names := map[string]bool{"": true}
	for i, t := range r.Tools {
		if names[t.Name] || !object(t.Params) {
			return refuse("tools[%d] needs a name of its own, and params that are a JSON Schema, an object", i)
		}
		names[t.Name] = true
	}
	switch r.ToolChoice {
	case ToolAuto, ToolNone:
	case ToolRequired:
		if len(r.Tools) == 0 {
			return refuse("toolChoice is required, with no tool")
		}
	default:
		return refuse("toolChoice is %q", r.ToolChoice)
	}
	return nil
}

// Check is as that of a CompletionRequest.
func (r *EmbedRequest) Check() error {
	if r.Model == "" || len(r.Input) == 0 || slices.Contains(r.Input, "") {
		return refuse("it needs a model and a text, and no text is empty")
	}
	return nil
}

// object reports whether b is one JSON object.
func object(b json.RawMessage) bool {
	return json.Valid(b) && strings.HasPrefix(strings.TrimLeft(string(b), " \t\r\n"), "{")
}

// Collector is the ChunkSink that joins the chunks of one answer. Its zero value is ready.
type Collector struct {
	resp CompletionResponse
	text strings.Builder
}

// Send adds a chunk. It refuses one after the last, and a tool call that begins out of order.
func (c *Collector) Send(k *Chunk) error {
	if c.resp.Finish != "" {
		return errors.New("llmproviders: a chunk came after the last")
	}
	c.text.WriteString(k.Text)
	calls := &c.resp.Message.ToolCalls
	for _, t := range k.ToolCalls {
		if t.Index < 0 || t.Index > len(*calls) {
			return fmt.Errorf("llmproviders: a part of the tool call %d came after %d calls", t.Index, len(*calls))
		}
		if t.Index == len(*calls) {
			*calls = append(*calls, ToolCall{})
		}
		call := &(*calls)[t.Index]
		call.ID, call.Name, call.Arguments = cmp.Or(call.ID, t.ID), cmp.Or(call.Name, t.Name), call.Arguments+t.Arguments
	}
	c.resp.Finish = k.Finish
	if k.Finish != "" {
		c.resp.Model, c.resp.Usage = k.Model, k.Usage
	}
	return nil
}

// Response returns the whole answer, or an error while its last chunk has not come.
func (c *Collector) Response() (*CompletionResponse, error) {
	if c.resp.Finish == "" {
		return nil, errors.New("llmproviders: the answer broke off before its last chunk")
	}
	r := c.resp
	r.Message.Role, r.Message.Text = Assistant, c.text.String()
	return &r, nil
}
