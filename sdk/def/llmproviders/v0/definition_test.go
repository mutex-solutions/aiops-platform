// SPDX-License-Identifier: Apache-2.0

package llmproviders_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{llmproviders.Key}})
}

// Every message of a Provider has a wire form, since the definition is to be contrib
// (00-decisions.md:229): scalars, bytes, lists and structs, and no interface, map or func.
func TestTheMessagesHaveAWireForm(t *testing.T) {
	seen := map[reflect.Type]bool{}
	var walk func(at string, x reflect.Type)
	walk = func(at string, x reflect.Type) {
		switch x.Kind() {
		case reflect.Pointer, reflect.Slice:
			walk(at, x.Elem())
		case reflect.Struct:
			for i := 0; !seen[x] && i < x.NumField(); i++ {
				if f := x.Field(i); !f.IsExported() || f.Tag.Get("json") == "" {
					t.Errorf("%s.%s is not exported or has no name", at, f.Name)
				} else {
					walk(at+"."+f.Name, f.Type)
				}
			}
			seen[x] = true
		case reflect.String, reflect.Bool, reflect.Int, reflect.Int64, reflect.Float64, reflect.Float32, reflect.Uint8:
		default:
			t.Errorf("%s is a %s", at, x)
		}
	}
	ctx, fail := reflect.TypeFor[context.Context](), reflect.TypeFor[error]()
	p := reflect.TypeFor[llmproviders.Provider]()
	for i := range p.NumMethod() {
		m := p.Method(i)
		for _, x := range [][2]any{{m.Type.NumIn(), m.Type.In}, {m.Type.NumOut(), m.Type.Out}} {
			for j := range x[0].(int) {
				if x := x[1].(func(int) reflect.Type)(j); x == reflect.TypeFor[llmproviders.ChunkSink]() {
					walk(m.Name, reflect.TypeFor[llmproviders.Chunk]())
				} else if x != ctx && x != fail {
					walk(m.Name, x)
				}
			}
		}
	}
}

func TestCheck(t *testing.T) {
	object := json.RawMessage(` {"type":"object"}`)
	good := func() *llmproviders.CompletionRequest {
		zero := 0.0
		return &llmproviders.CompletionRequest{Model: "m", Temperature: &zero, Answer: object, ToolChoice: llmproviders.ToolRequired,
			Tools: []llmproviders.ToolSpec{{Name: "a", Params: object}, {Name: "b", Params: object}},
			Messages: []llmproviders.Message{{Role: llmproviders.System}, {Role: llmproviders.User, Text: "SECRET"},
				{Role: llmproviders.Assistant, ToolCalls: []llmproviders.ToolCall{{ID: "1", Name: "a", Arguments: "{"}}}, {Role: llmproviders.Tool, ToolCallID: "1"}}}
	}
	if err := good().Check(); err != nil {
		t.Fatal(err)
	}
	for i, change := range []func(*llmproviders.CompletionRequest){
		func(r *llmproviders.CompletionRequest) { r.Model = "" }, func(r *llmproviders.CompletionRequest) { r.Messages = nil },
		func(r *llmproviders.CompletionRequest) { r.MaxTokens = -1 }, func(r *llmproviders.CompletionRequest) { *r.Temperature = 2.1 },
		func(r *llmproviders.CompletionRequest) { r.Answer = json.RawMessage(`[]`) }, func(r *llmproviders.CompletionRequest) { r.Answer = json.RawMessage(`{`) },
		func(r *llmproviders.CompletionRequest) { r.Stop = []string{""} }, func(r *llmproviders.CompletionRequest) { r.ToolChoice = "a" },
		func(r *llmproviders.CompletionRequest) { r.Tools = nil }, func(r *llmproviders.CompletionRequest) { r.Tools[1].Name = "a" },
		func(r *llmproviders.CompletionRequest) { r.Tools[0].Params = nil }, func(r *llmproviders.CompletionRequest) { r.Tools[0].Name = "" },
		func(r *llmproviders.CompletionRequest) { r.Messages[0].Role = "developer" }, func(r *llmproviders.CompletionRequest) { r.Messages[1].ToolCallID = "1" },
		func(r *llmproviders.CompletionRequest) { r.Messages[2].ToolCalls[0].ID = "" }, func(r *llmproviders.CompletionRequest) { r.Messages[2].ToolCallID = "1" },
		func(r *llmproviders.CompletionRequest) { r.Messages[3].ToolCallID = "" },
	} {
		r := good()
		change(r)
		if err := r.Check(); !errors.Is(err, llmproviders.ErrRequest) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("change %d: Check = %v, want ErrRequest with no text of a message", i, err)
		}
	}
	for _, r := range []llmproviders.EmbedRequest{{}, {Model: "m"}, {Input: []string{"a"}}, {Model: "m", Input: []string{"a", ""}}} {
		if err := r.Check(); !errors.Is(err, llmproviders.ErrRequest) {
			t.Errorf("Check of %+v = %v, want ErrRequest", r, err)
		}
	}
	if err := (&llmproviders.EmbedRequest{Model: "m", Input: []string{"a"}}).Check(); err != nil {
		t.Error(err)
	}
}

func TestCollector(t *testing.T) {
	part := func(i int, id, args string) llmproviders.Chunk {
		return llmproviders.Chunk{ToolCalls: []llmproviders.ToolCallChunk{{Index: i, ID: id, Name: id, Arguments: args}}}
	}
	last := llmproviders.Chunk{Text: "b", Model: "m", Finish: llmproviders.FinishStop, Usage: &llmproviders.Usage{InputTokens: 1}}
	for name, c := range map[string]struct {
		chunks []llmproviders.Chunk
		want   string // of the answer; "" for an error
	}{
		"joined":                  {[]llmproviders.Chunk{{Text: "a"}, part(0, "x", "1"), part(1, "y", "2"), part(0, "", "3"), part(0, "x", "4"), last}, `{"model":"m","message":{"role":"assistant","text":"ab","toolCalls":[{"id":"x","name":"x","arguments":"134"},{"id":"y","name":"y","arguments":"2"}]},"finish":"stop","usage":{"inputTokens":1}}`},
		"no last chunk":           {[]llmproviders.Chunk{{Text: "a"}}, ""},
		"a chunk after the last":  {[]llmproviders.Chunk{last, {Text: "a"}}, ""},
		"a call out of order":     {[]llmproviders.Chunk{part(1, "x", ""), last}, ""},
		"a call before the first": {[]llmproviders.Chunk{part(-1, "x", ""), last}, ""},
	} {
		var all llmproviders.Collector
		var err error
		for i := range c.chunks {
			err = errors.Join(err, all.Send(&c.chunks[i]))
		}
		got, end := all.Response()
		b, _ := json.Marshal(got)
		if err = errors.Join(err, end); (err != nil) != (c.want == "") || err == nil && string(b) != c.want {
			t.Errorf("%s: %s, %v; want %s", name, b, err, c.want)
		}
	}
}
