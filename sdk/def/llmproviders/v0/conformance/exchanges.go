// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"encoding/json"
	"time"

	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
)

// The models that the recorded upstream of the obligations half serves. ModelLost is not in its
// list, and it refuses a call that names it; ModelFull has no room; ModelCut breaks an answer
// off; and ModelStalled stops in the middle of one and says nothing more.
const (
	ModelChat    = "suite-chat"
	ModelEmbed   = "suite-embed"
	ModelFull    = "suite-full"
	ModelCut     = "suite-cut"
	ModelStalled = "suite-stalled"
	ModelLost    = "suite-lost"
)

// RetryAfter is what ModelFull asks for.
const RetryAfter = 7 * time.Second

func ask(model string, m ...llmproviders.Message) *llmproviders.CompletionRequest {
	return &llmproviders.CompletionRequest{Model: model, Messages: append([]llmproviders.Message{
		{Role: llmproviders.System, Text: "Answer in one sentence."}, {Role: llmproviders.User, Text: "Why does the pod \"api-0\" restart?"}}, m...)}
}

func zero() *float64 { return new(float64) }

var tools = []llmproviders.ToolSpec{
	{Name: "metrics-query", Description: "Run a query.", Params: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`)},
	{Name: "events", Params: json.RawMessage(`{"type":"object","properties":{}}`)},
}

// The arguments are what a model wrote, spaces and all, and the second are no JSON.
var calls = []llmproviders.ToolCall{
	{ID: "call-1", Name: "metrics-query", Arguments: "{\"query\": \"rate(restarts{pod=\\\"api-0\\\"}[5m]) > 0\"}"},
	{ID: "call-2", Name: "events", Arguments: "{\"since\": "},
}

func plain() *llmproviders.CompletionRequest { return ask(ModelChat) }

func calling() *llmproviders.CompletionRequest {
	r := ask(ModelChat)
	r.Tools, r.ToolChoice = tools, llmproviders.ToolRequired
	return r
}

func answering() *llmproviders.CompletionRequest {
	r := ask(ModelChat, llmproviders.Message{Role: llmproviders.Assistant, ToolCalls: calls},
		llmproviders.Message{Role: llmproviders.Tool, ToolCallID: "call-1", Text: "0.2"},
		llmproviders.Message{Role: llmproviders.Tool, ToolCallID: "call-2", Text: "the arguments are no JSON"})
	r.Tools, r.ToolChoice, r.Temperature = tools, llmproviders.ToolNone, zero()
	r.Answer = json.RawMessage(`{"type":"object","properties":{"cause":{"type":"string"}},"required":["cause"]}`)
	return r
}

func short() *llmproviders.CompletionRequest {
	r := ask(ModelChat)
	r.MaxTokens, r.Stop = 4, []string{"\n\n"}
	return r
}

func embedding() *llmproviders.EmbedRequest {
	return &llmproviders.EmbedRequest{Model: ModelEmbed, Input: []string{"the first text", "the second", "a third"}}
}

func use(in, cached, out int64) *llmproviders.Usage {
	return &llmproviders.Usage{InputTokens: in, CachedTokens: cached, OutputTokens: out}
}

func whole(text string, calls []llmproviders.ToolCall, f llmproviders.Finish, u *llmproviders.Usage) *llmproviders.CompletionResponse {
	return &llmproviders.CompletionResponse{Model: ModelChat, Finish: f, Usage: u,
		Message: llmproviders.Message{Role: llmproviders.Assistant, Text: text, ToolCalls: calls}}
}

// The whole answers of the recorded upstream.
var (
	plainAnswer     = whole("The pod reaches its memory limit \u2014 <1 GiB> \u2014 and is killed.", nil, llmproviders.FinishStop, use(31, 0, 17))
	callingAnswer   = whole("", calls, llmproviders.FinishToolCalls, use(96, 64, 41))
	answeringAnswer = whole(`{"cause": "memory limit"}`, nil, llmproviders.FinishStop, use(152, 128, 9))
	shortAnswer     = whole("The pod reaches its", nil, llmproviders.FinishLength, use(31, 0, 4))
	embedAnswer     = &llmproviders.EmbedResponse{Model: ModelEmbed, Vectors: [][]float32{{0.25, -1, 0.1}, {0, 0.5, -0.125}, {1e-07, 3, 0.7}}, Usage: use(8, 0, 0)}
	models          = []llmproviders.Model{{ID: ModelChat}, {ID: ModelEmbed}, {ID: ModelFull}, {ID: ModelCut}, {ID: ModelStalled}}
)

// Exchanges is all that the obligations half asks of the upstream of the contribution under test,
// with the answers that it wants to see: the caller of Contribution has a recorded upstream give
// them, in the form of that upstream. The answers with Chunks may be cut in other places. Each
// completion is asked for whole and as a stream, and any call may come again.
func Exchanges() []llmproviders.Interaction {
	take := func(req *llmproviders.CompletionRequest, resp *llmproviders.CompletionResponse) llmproviders.Interaction {
		return llmproviders.Interaction{Completion: &llmproviders.CompletionTake{Request: req, Response: resp}}
	}
	broken := func(model string, stalls bool, err *llmproviders.TakeError) llmproviders.Interaction {
		return llmproviders.Interaction{Error: err, Completion: &llmproviders.CompletionTake{Request: ask(model), Stalls: stalls,
			Chunks: []llmproviders.Chunk{{Text: "The pod "}}}}
	}
	none := func(kind string, wait int64) *llmproviders.TakeError {
		return &llmproviders.TakeError{Kind: kind, Text: "a text of the upstream", RetryAfterSeconds: wait}
	}
	full, lost := take(ask(ModelFull), nil), take(ask(ModelLost), nil)
	full.Error, lost.Error = none("overloaded", int64(RetryAfter/time.Second)), none("refused", 0)
	embeds := func(model string, resp *llmproviders.EmbedResponse, err *llmproviders.TakeError) llmproviders.Interaction {
		return llmproviders.Interaction{Error: err, Embedding: &llmproviders.EmbeddingTake{Request: &llmproviders.EmbedRequest{Model: model, Input: embedding().Input}, Response: resp}}
	}
	return []llmproviders.Interaction{
		take(plain(), plainAnswer), take(calling(), callingAnswer), take(answering(), answeringAnswer), take(short(), shortAnswer),
		full, lost, broken(ModelCut, false, none("failed", 0)), broken(ModelStalled, true, nil),
		embeds(ModelEmbed, embedAnswer, nil), embeds(ModelFull, nil, full.Error), embeds(ModelLost, nil, lost.Error),
		{Models: &llmproviders.ModelsTake{List: models}},
	}
}
