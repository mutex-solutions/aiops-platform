// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
)

// answering returns a client of a server that answers every call with status and body.
func answering(t *testing.T, key string, status int, header http.Header, body string) *Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for k := range header {
			w.Header().Set(k, header.Get(k))
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return New(s.Client(), Config{BaseURL: s.URL, LimitField: "max_tokens", Key: func(context.Context) (string, error) { return key, nil }})
}

func ask() *llmproviders.CompletionRequest {
	return &llmproviders.CompletionRequest{Model: "m", Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "a"}}}
}

// An upstream that takes no schema reads it as text behind what is there, and the request of the caller, which
// another provider may get next, stays as it was.
func TestTheFormatOfTheAnswer(t *testing.T) {
	const schema = `{"type":"object"}`
	const text = "Answer with one JSON object of this JSON Schema and nothing else:\n" + schema
	first := llmproviders.Message{Role: llmproviders.User, Text: "a"}
	call := llmproviders.Message{Role: llmproviders.Assistant, ToolCalls: []llmproviders.ToolCall{{ID: "x", Name: "f", Arguments: "{}"}}}
	result := llmproviders.Message{Role: llmproviders.Tool, ToolCallID: "x", Text: "b"}
	const whole = `{"json_schema":{"name":"answer","schema":{"type":"object"}},"type":"json_schema"}`
	for name, c := range map[string]struct {
		format   string
		messages []llmproviders.Message
		answer   string
		want     []string // the role and the text of each message
		as       string
	}{
		"no word of it":              {"", []llmproviders.Message{first}, schema, []string{"user a"}, whole},
		"json_schema":                {"json_schema", []llmproviders.Message{first}, schema, []string{"user a"}, whole},
		"json_object":                {"json_object", []llmproviders.Message{first}, schema, []string{"user a\n\n" + text}, `{"type":"json_object"}`},
		"json_object after a result": {"json_object", []llmproviders.Message{first, call, result}, schema, []string{"user a", "assistant ", "tool b", "user " + text}, `{"type":"json_object"}`},
		"json_object, a free answer": {"json_object", []llmproviders.Message{first}, "", []string{"user a"}, ""},
	} {
		for _, stream := range []bool{false, true} {
			req := &llmproviders.CompletionRequest{Model: "m", Messages: c.messages}
			if c.answer != "" {
				req.Answer = json.RawMessage(c.answer)
			}
			before, _ := json.Marshal(req)
			raw, err := json.Marshal(New(http.DefaultClient, Config{LimitField: "max_tokens", AnswerFormat: c.format}).body(req, stream))
			var sent struct {
				Messages []struct{ Role, Content string }
				Format   json.RawMessage `json:"response_format"`
				Stream   bool
			}
			if err = errors.Join(err, json.Unmarshal(raw, &sent)); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, m := range sent.Messages {
				got = append(got, m.Role+" "+m.Content)
			}
			if !reflect.DeepEqual(got, c.want) || string(sent.Format) != c.as || sent.Stream != stream {
				t.Errorf("%s, streamed %t: %s", name, stream, raw)
			}
			if after, _ := json.Marshal(req); string(after) != string(before) {
				t.Errorf("%s: the request of the caller is now %s", name, after)
			}
		}
	}
}

// Every form in which a server says that it has no room is an *Overloaded, with the wait that it
// asks for; a request that it does not take is ErrRequest; and no other failure is either.
func TestRefusals(t *testing.T) {
	const key = "sk/hidden=="
	for _, c := range []struct {
		status     int
		wait, body string
		want       string // overloaded <wait>, refused or failed
		says       string
	}{
		{429, "7", `{"error":{"message":"slow down","type":"x","code":"rate_limit_exceeded"}}`, "overloaded 7s", "slow down"},
		{503, "", "busy", "overloaded 0s", "busy"},
		{529, "0.5", `{"error":"no room"}`, "overloaded 500ms", "no room"},
		{400, "", `{"object":"error","message":"the prompt is too long","code":400}`, "refused", "the prompt is too long"},
		{404, "", `{"error":{"message":"no model"}}`, "refused", "no model"},
		{422, "", `{"detail":[{"msg":"field required"}]}`, "refused", "field required"},
		{401, "", `{"error":{"message":"the key ` + key + ` is wrong"}}`, "failed", "the key [key] is wrong"},
		{401, "", `{"detail":"bad sk\/hidden=="}`, "failed", "bad [key]"},
		{401, "", `{"error":{"reason":"bad sk/hidden\u003d\u003D"}}`, "failed", "bad [key]"},
		{403, "", "", "failed", "refuses the key"},
		{500, "9", "", "failed", "status 500"},
		{502, "", "<html>" + strings.Repeat("x", 9000), "failed", "..."},
		{302, "", "", "failed", "redirect"},
		{204, "", "", "failed", "status 204"},
		{200, "", `{"error":{"message":"full","code":"429"}}`, "overloaded 0s", "full"},
		{200, "", `{"error":{"message":"bad","code":400}}`, "refused", "bad"},
		{200, "", `{"error":"broken ` + key + `"}`, "failed", "broken [key]"},
	} {
		p := answering(t, key, c.status, http.Header{"Retry-After": {c.wait}}, c.body)
		_, whole := p.Complete(t.Context(), ask())
		_, vectors := p.Embed(t.Context(), &llmproviders.EmbedRequest{Model: "m", Input: []string{"a"}})
		_, models := p.Models(t.Context())
		stream := p.Stream(t.Context(), ask(), &llmproviders.Collector{})
		if c.status == 200 { // the fault as an event
			stream = answering(t, key, 200, nil, "data: "+c.body+"\n\n").Stream(t.Context(), ask(), &llmproviders.Collector{})
		}
		for method, err := range map[string]error{"Complete": whole, "Stream": stream, "Embed": vectors, "Models": models} {
			var full *llmproviders.Overloaded
			got := "failed"
			if errors.As(err, &full) {
				got = "overloaded " + full.RetryAfter.String()
			} else if errors.Is(err, llmproviders.ErrRequest) {
				got = "refused"
			}
			if err == nil || got != c.want || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), key) || len(err.Error()) > 2*maxReason {
				t.Errorf("%s with the status %d and %.80s = %s, %v; want %s that says %q, without the key", method, c.status, c.body, got, err, c.want, c.says)
			}
		}
	}
	if _, err := answering(t, "", 401, nil, "").Complete(t.Context(), ask()); err == nil || !strings.Contains(err.Error(), "no secret") {
		t.Errorf("a server that asks for a key which the tenant has not = %v, want an error that says so", err)
	}
}

// Work can begin before there is a chunk to send.
func TestOnlyTheFirstEventCanRefuseAStream(t *testing.T) {
	const begun = `data: {"model":"m","choices":[{"index":0,"delta":{"reasoning_content":"hm"}}]}` + "\n\n"
	for code, first := range map[int]string{
		401: "untaken", 402: "untaken", 403: "untaken",
		400: "refused", 422: "refused",
		429: "overloaded", 503: "overloaded", 529: "overloaded",
	} {
		fault := fmt.Sprintf(`data: {"error":{"message":"no more","code":%d}}`+"\n\n", code)
		for before, want := range map[string]string{"": first, begun: "failed"} {
			err := answering(t, "", 200, nil, before+fault).Stream(t.Context(), ask(), &llmproviders.Collector{})
			var full *llmproviders.Overloaded
			if err == nil || !strings.Contains(err.Error(), "no more") || errors.Is(err, llmproviders.ErrUntaken) != (want == "untaken") ||
				errors.Is(err, llmproviders.ErrRequest) != (want == "refused") || errors.As(err, &full) != (want == "overloaded") {
				t.Errorf("a fault %d behind %q = %v; want %s with the reason", code, before, err, want)
			}
		}
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{"": 0, "x": 0, "7": 7 * time.Second, "-1": 0, "NaN": 0, "1e300": maxWait, "Inf": maxWait,
		"Wed, 23 Dec 2026 10:01:00 GMT": time.Minute, "Wed, 23 Dec 2026 09:00:00 GMT": 0, "Wed, 23 Dec 2099 09:00:00 GMT": maxWait} {
		if got := retryAfter(v, now); got != want {
			t.Errorf("retryAfter(%q) = %s, want %s", v, got, want)
		}
	}
}

// The servers of the API differ in how they name the tool calls of a stream, in where the usage is
// and in how the stream ends.
func TestStreamForms(t *testing.T) {
	delta := func(rest string) string {
		return `data: {"model":"m","choices":[{"index":0,"delta":` + rest + `}]}` + "\n\n"
	}
	end := func(reason, rest string) string {
		return fmt.Sprintf(`data: {"model":"m","choices":[{"index":0,"delta":{},"finish_reason":%q}]%s}`+"\n\n", reason, rest)
	}
	const usage = `,"usage":{"prompt_tokens":1,"completion_tokens":2}`
	const calls = `"toolCalls":[{"id":"%s","name":"f","arguments":"{}"},{"id":"%s","name":"g","arguments":"[]"}]`
	for name, c := range map[string]struct{ events, want string }{
		"no usage and no [DONE]":         {delta(`{"content":"a"}`) + end("stop", ""), `{"model":"m","message":{"role":"assistant","text":"a"},"finish":"stop"}`},
		"a last event with no end":       {delta(`{"content":"a"}`) + strings.TrimSpace(end("stop", usage)), `{"model":"m","message":{"role":"assistant","text":"a"},"finish":"stop","usage":{"inputTokens":1,"outputTokens":2}}`},
		"lines of an event":              {"event: message\nid: 1\ndata: {\"model\":\"m\",\ndata:\"choices\":[{\"delta\":{\"content\":\"a\"},\"finish_reason\":\"stop\"}]}\n\n", `{"model":"m","message":{"role":"assistant","text":"a"},"finish":"stop"}`},
		"another choice":                 {`data: {"model":"m","choices":[{"index":1,"delta":{"content":"z"}}]}` + "\n\n" + end("length", ""), `{"model":"m","message":{"role":"assistant"},"finish":"length"}`},
		"a filter":                       {end("content_filter", ""), `{"model":"m","message":{"role":"assistant"},"finish":"filtered"}`},
		"a reason of its own":            {end("abort", ""), `{"model":"m","message":{"role":"assistant"},"finish":"other"}`},
		"after the end":                  {end("stop", "") + "data: [DONE]\n\n" + delta(`{"content":"z"}`), `{"model":"m","message":{"role":"assistant"},"finish":"stop"}`},
		"calls by index":                 {delta(`{"tool_calls":[{"index":0,"id":"x","function":{"name":"f","arguments":"{"}},{"index":1,"id":"y","function":{"name":"g","arguments":"["}}]}`) + delta(`{"tool_calls":[{"index":1,"function":{"arguments":"]"}},{"index":0,"function":{"arguments":"}"}}]}`) + end("tool_calls", ""), `{"model":"m","message":{"role":"assistant",` + fmt.Sprintf(calls, "x", "y") + `},"finish":"toolCalls"}`},
		"calls at one index, and a stop": {delta(`{"tool_calls":[{"index":0,"id":"x","function":{"name":"f","arguments":"{}"}}]}`) + delta(`{"tool_calls":[{"index":0,"id":"y","function":{"name":"g","arguments":"[]"}}]}`) + end("stop", ""), `{"model":"m","message":{"role":"assistant",` + fmt.Sprintf(calls, "x", "y") + `},"finish":"toolCalls"}`},
		"calls by id alone":              {delta(`{"tool_calls":[{"id":"x","function":{"name":"f","arguments":"{"}}]}`) + delta(`{"tool_calls":[{"function":{"arguments":"}"}}]}`) + delta(`{"tool_calls":[{"id":"y","function":{"name":"g","arguments":"[]"}}]}`) + end("tool_calls", ""), `{"model":"m","message":{"role":"assistant",` + fmt.Sprintf(calls, "x", "y") + `},"finish":"toolCalls"}`},
		"whole calls with neither":       {delta(`{"tool_calls":[{"function":{"name":"f","arguments":"{}"}},{"function":{"name":"g","arguments":"["}}]}`) + delta(`{"tool_calls":[{"function":{"arguments":"]"}}]}`) + end("tool_calls", ""), `{"model":"m","message":{"role":"assistant",` + fmt.Sprintf(calls, "call-0", "call-1") + `},"finish":"toolCalls"}`},
		"an id that repeats, and none":   {delta(`{"tool_calls":[{"index":0,"function":{"name":"f","arguments":"{"}}]}`) + delta(`{"tool_calls":[{"index":0,"function":{"arguments":"}"}},{"index":1,"id":"y","function":{"name":"g","arguments":"["}}]}`) + delta(`{"tool_calls":[{"index":1,"id":"y","function":{"name":"g","arguments":"]"}}]}`) + end("tool_calls", ""), `{"model":"m","message":{"role":"assistant",` + fmt.Sprintf(calls, "call-0", "y") + `},"finish":"toolCalls"}`},
	} {
		var all llmproviders.Collector
		err := answering(t, "", 200, nil, c.events).Stream(t.Context(), ask(), &all)
		got, end := all.Response()
		b, _ := json.Marshal(got)
		if err = errors.Join(err, end); err != nil || string(b) != c.want {
			t.Errorf("%s: %s, %v; want %s", name, b, err, c.want)
		}
	}
	for name, events := range map[string]string{"empty": "", "no events": `{"model":"m"}`, "no reason": delta(`{"content":"a"}`) + "data: [DONE]\n\n", "no JSON": "data: x\n\n",
		"a line too long": "data: " + strings.Repeat("x", maxEvent+1) + "\n\n", "lines too long": strings.Repeat("data: "+strings.Repeat("x", 1<<20)+"\n", 9) + "\n"} {
		var all llmproviders.Collector
		if err := answering(t, "", 200, nil, events).Stream(t.Context(), ask(), &all); err == nil {
			t.Errorf("a stream that is %s passed", name)
		}
	}
}

// What an answer lacks or has too much of is an error, and never a half answer.
func TestWholeForms(t *testing.T) {
	embed := &llmproviders.EmbedRequest{Model: "m", Input: []string{"a", "b"}}
	for _, body := range []string{"", "[]", `{"data":[]}`, `{"data":[{"index":0,"embedding":[1]}]}`, `{"data":[{"index":0,"embedding":[1]},{"index":0,"embedding":[2]}]}`,
		`{"data":[{"index":0,"embedding":[1]},{"index":2,"embedding":[2]}]}`, `{"data":[{"index":0,"embedding":[1]},{"index":1,"embedding":[]}]}`, `{"data":[{"index":0,"embedding":"AAAA"}]}`} {
		if got, err := answering(t, "", 200, nil, body).Embed(t.Context(), embed); err == nil {
			t.Errorf("Embed of %s = %+v, want an error", body, got)
		}
	}
	for body, want := range map[string]int{`{"data":[]}`: 0, `{"data":[{"id":"m"}]}`: 1, `{}`: -1, `{"data":null}`: -1, `{"object":"error","message":"no"}`: -1} {
		if got, err := answering(t, "", 200, nil, body).Models(t.Context()); (err != nil) != (want < 0) || err == nil && len(got) != want {
			t.Errorf("Models of %s = %+v, %v; want %d", body, got, err, want)
		}
	}
	for body, want := range map[string]string{`{"choices":[]}`: "", `{}`: "", "x": "",
		`{"model":"m","choices":[{"message":{"content":"a"}}]}`:                                                                    `{"model":"m","message":{"role":"assistant","text":"a"},"finish":"stop"}`,
		`{"model":"m","choices":[{"message":{"tool_calls":[{"function":{"name":"f","arguments":"{}"}}]},"finish_reason":"stop"}]}`: `{"model":"m","message":{"role":"assistant","toolCalls":[{"id":"call-0","name":"f","arguments":"{}"}]},"finish":"toolCalls"}`} {
		got, err := answering(t, "", 200, nil, body).Complete(t.Context(), ask())
		if b, _ := json.Marshal(got); (err != nil) != (want == "") || err == nil && string(b) != want {
			t.Errorf("Complete of %s = %s, %v; want %s", body, b, err, want)
		}
	}
}

// An answer past the bound is an error, whole and as a stream, and one at the bound is not.
func TestTheBoundOfAnAnswer(t *testing.T) {
	const whole = `{"choices":[{"message":{"content":"a"}}]}`
	const stream = `data: {"choices":[{"delta":{"content":"a"},"finish_reason":"stop"}]}` + "\n\n"
	for over, short := range map[bool]int{false: 0, true: 1} {
		p := answering(t, "", 200, nil, whole)
		p.most = int64(len(whole) - short)
		if _, err := p.Complete(t.Context(), ask()); (err != nil) != over {
			t.Errorf("an answer of %d bytes under a bound of %d: %v", len(whole), p.most, err)
		}
		long := strings.Repeat(": a comment\n", 9) + stream
		p = answering(t, "", 200, nil, long)
		p.most = int64(len(long) - short*len(stream))
		if err := p.Stream(t.Context(), ask(), &llmproviders.Collector{}); (err != nil) != over {
			t.Errorf("a stream of %d bytes under a bound of %d: %v", len(long), p.most, err)
		}
	}
	if New(http.DefaultClient, Config{}).most != maxAnswer {
		t.Error("a client has another bound than maxAnswer")
	}
}
