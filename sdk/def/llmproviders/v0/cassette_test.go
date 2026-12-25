// SPDX-License-Identifier: Apache-2.0

package llmproviders_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
)

const head = `{"cassette":1,"kind":"llmProviders","upstream":"","note":"written by hand"}` + "\n"

// tape holds an answer of each form, with what an encoder is likely to change: the order of the
// members of a schema, the characters that HTML escapes, a control character, a number in float32,
// and the places where the chunks are cut.
const tape = head +
	`{"completion":{"request":{"model":"m","messages":[{"role":"user","text":"<a> & \"b\"\n"}],"tools":[{"name":"t","params":{"type":"object","properties":{"z":{},"a":{}}}}],"temperature":0.2},"chunks":[{"text":"<b"},{"text":"> \u0001"},{"toolCalls":[{"index":0,"id":"c1","name":"t","arguments":"{\"z\": "}]},{"toolCalls":[{"index":0,"arguments":"1}"}]},{"model":"m-1","finish":"toolCalls","usage":{"inputTokens":7,"cachedTokens":4,"outputTokens":3}}]}}
{"completion":{"request":{"model":"m","messages":[{"role":"user","text":"whole"}]},"response":{"model":"m-1","message":{"role":"assistant","text":"ok"},"finish":"stop"}}}
{"completion":{"request":{"model":"m","messages":[{"role":"user","text":"cut"}]},"chunks":[{"text":"The "}]},"error":{"kind":"failed","text":"the line is dead"}}
{"completion":{"request":{"model":"m","messages":[{"role":"user","text":"later"}]}},"error":{"kind":"overloaded","text":"busy","retryAfterSeconds":7}}
{"embedding":{"request":{"model":"e","input":["a","b"]},"response":{"model":"e","vectors":[[0.1,-2.5e-9],[1,0]],"usage":{"inputTokens":2}}}}
{"embedding":{"request":{"model":"none","input":["a"]}},"error":{"kind":"refused","text":"no such model"}}
{"models":{"list":[{"id":"m"},{"id":"e"}]}}
`

func read(t *testing.T, text string) *llmproviders.Cassette {
	t.Helper()
	c, err := llmproviders.ReadCassette(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func write(t *testing.T, c *llmproviders.Cassette) string {
	t.Helper()
	var b bytes.Buffer
	if err := c.Write(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// What was recorded is what a Replay answers, byte for byte: a cassette that is read, replayed and
// recorded again is the same file.
func TestACassetteReplaysByteForByte(t *testing.T) {
	c := read(t, tape)
	if got := write(t, c); got != tape {
		t.Errorf("written as it was read it is\n%s\nwant\n%s", got, tape)
	}
	rec := llmproviders.NewRecorder(llmproviders.NewReplay(c), c.Header)
	for _, i := range c.Interactions {
		switch {
		case i.Completion != nil && i.Completion.Response != nil:
			_, _ = rec.Complete(t.Context(), i.Completion.Request)
		case i.Completion != nil:
			_ = rec.Stream(t.Context(), i.Completion.Request, &llmproviders.Collector{})
		case i.Embedding != nil:
			_, _ = rec.Embed(t.Context(), i.Embedding.Request)
		default:
			_, _ = rec.Models(t.Context())
		}
	}
	if got := write(t, rec.Cassette()); got != tape {
		t.Errorf("recorded from its replay it is\n%s\nwant\n%s", got, tape)
	}
}

func ask(text string) *llmproviders.CompletionRequest {
	return &llmproviders.CompletionRequest{Model: "m", Messages: []llmproviders.Message{{Role: llmproviders.User, Text: text}}}
}

func said(p llmproviders.Provider, text string) string {
	resp, err := p.Complete(context.Background(), ask(text))
	var full *llmproviders.Overloaded
	switch {
	case errors.As(err, &full):
		return "overloaded " + full.RetryAfter.String()
	case errors.Is(err, llmproviders.ErrUnrecorded):
		return "unrecorded"
	case err != nil:
		return err.Error()
	}
	return resp.Message.Text
}

// Calls that are alike take their answers in order, and the last stays; the scripted answers go to
// the calls that no request matches, each once; and any other call fails.
func TestReplayMatches(t *testing.T) {
	take := func(req, text string) string {
		if req != "" {
			req = fmt.Sprintf(`"request":{"messages":[{"text":%q,"role":"user"}],"model":"m"},`, req)
		}
		return `{"completion":{` + req + `"response":{"model":"m","message":{"role":"assistant","text":"` + text + `"},"finish":"stop"}}}` + "\n"
	}
	r := llmproviders.NewReplay(read(t, head+`{"completion":{"request":{"model":"m","messages":[{"role":"user","text":"a"}]}},"error":{"kind":"overloaded","retryAfterSeconds":2}}`+"\n"+take("a", "first")),
		read(t, head+take("", "s1")+take("a", "second")+take("", "s2")))
	for i, c := range [][2]string{{"a", "overloaded 2s"}, {"x", "s1"}, {"a", "first"}, {"a", "second"}, {"a", "second"}, {"y", "s2"}, {"x", "unrecorded"}} {
		if got := said(r, c[0]); got != c[1] {
			t.Errorf("call %d, %q = %q, want %q", i, c[0], got, c[1])
		}
	}
	if _, err := r.Models(t.Context()); !errors.Is(err, llmproviders.ErrUnrecorded) {
		t.Errorf("Models that nothing recorded = %v, want ErrUnrecorded", err)
	}
	if _, err := r.Complete(t.Context(), ask("drifted")); err == nil || !strings.Contains(err.Error(), "drifted") {
		t.Errorf("a request that drifted = %v, want its text in the error", err)
	}
}

// The order of the members of a schema is not in the match.
func TestReplayReadsASchemaByItsMembers(t *testing.T) {
	req := ask("<a> & \"b\"\n")
	low := 0.2
	req.Temperature, req.Tools = &low, []llmproviders.ToolSpec{{Name: "t", Params: []byte(`{ "properties": {"a":{}, "z":{}}, "type":"object" }`)}}
	if resp, err := llmproviders.NewReplay(read(t, tape)).Complete(t.Context(), req); err != nil || resp.Message.ToolCalls[0].Arguments != `{"z": 1}` {
		t.Errorf("Complete = %+v, %v", resp, err)
	}
}

func TestReadCassetteRefuses(t *testing.T) {
	const response = `"response":{"model":"m","message":{"role":"assistant","text":"a"},"finish":"stop"}`
	for _, text := range []string{"", "x", `{"cassette":2,"kind":"llmProviders","upstream":""}`, `{"cassette":1,"kind":"http","upstream":""}`, strings.Replace(head, "note", "nota", 1),
		head + "\n", head + `{}`, head + `{"completion":{}}`, head + `{"embedding":{}}`, head + `{"completion":{` + response + `},"models":{}}`,
		head + `{"completion":{` + response + `}}{"models":{}}`, head + `{"completion":{` + response + `,"stalls":true}}`, head + `{"completion":{` + response + `},"error":{"kind":"failed"}}`,
		head + `{"completion":{"color":1,` + response + `}}`, head + `{"completion":{"chunks":[{"text":"a"}]}}`, head + `{"completion":{"chunks":[{"finish":"stop"},{"text":"a"}]}}`,
		head + `{"completion":{"chunks":[{"finish":"stop"}],"stalls":true}}`, head + `{"models":{},"error":{"kind":"lost","text":"a"}}`, head + `{"models":{},"error":{"kind":"failed"}}`, head + `{"completion":{` + strings.Replace(response, "assistant", "user", 1) + `}}`,
		head + `{"completion":{` + strings.Replace(response, `"stop"`, `""`, 1) + `}}`} {
		if c, err := llmproviders.ReadCassette(strings.NewReader(text)); err == nil {
			t.Errorf("ReadCassette(%q) = %+v, want an error", text, c)
		}
	}
}

// failing is a provider whose calls wait for the end of their context, or fail with err.
type failing struct {
	llmproviders.Provider
	err error
}

func (f failing) Complete(ctx context.Context, _ *llmproviders.CompletionRequest) (*llmproviders.CompletionResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// A Recorder keeps how the upstream ended a call and not how the caller did.
func TestRecorderKeepsTheUpstreamsErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	rec := llmproviders.NewRecorder(failing{}, llmproviders.CassetteHeader{Note: "n"})
	if _, err := rec.Complete(ctx, ask("a")); !errors.Is(err, context.DeadlineExceeded) || len(rec.Cassette().Interactions) != 0 {
		t.Errorf("a call that its caller ended = %v, and is recorded: %+v", err, rec.Cassette().Interactions)
	}
	rec = llmproviders.NewRecorder(failing{err: &llmproviders.Overloaded{RetryAfter: 1200 * time.Millisecond}}, llmproviders.CassetteHeader{})
	_, _ = rec.Complete(t.Context(), ask("a"))
	if got := rec.Cassette(); got.Header.Cassette != 1 || got.Header.Kind != llmproviders.CassetteKind || said(llmproviders.NewReplay(got), "a") != "overloaded 2s" {
		t.Errorf("the overload is recorded as %+v, want 2 s, no less than was asked", got.Interactions)
	}
	stop := errors.New("stop")
	rec = llmproviders.NewRecorder(llmproviders.NewReplay(read(t, tape)), llmproviders.CassetteHeader{})
	if err := rec.Stream(t.Context(), ask("whole"), sink(func(*llmproviders.Chunk) error { return stop })); !errors.Is(err, stop) || len(rec.Cassette().Interactions) != 0 {
		t.Errorf("a stream that its sink ended = %v, and is recorded: %+v", err, rec.Cassette().Interactions)
	}
}

type sink func(*llmproviders.Chunk) error

func (s sink) Send(k *llmproviders.Chunk) error { return s(k) }
