// SPDX-License-Identifier: Apache-2.0

package toolcall

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type asked struct {
	Messages []struct {
		Role    string  `json:"role"`
		Content *string `json:"content"`
	} `json:"messages"`
	Tools  []any `json:"tools"`
	Format any   `json:"response_format"`
}

// model serves the API; say returns the delta of an answer, or a status. The times of such a server are
// those of this machine under its load, so each request takes a millisecond by the record, and no test
// is stopped by them but one that asks for it.
func model(t *testing.T, key string, say func(asked) (string, int)) string {
	t.Helper()
	took, judgesTimes = func(time.Time) time.Duration { return time.Millisecond }, false
	t.Cleanup(func() { took, judgesTimes = time.Since, true })
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if want := "Bearer " + key; r.Header.Get("Authorization") != want {
			t.Errorf("%s came without its key", r.URL.Path)
		}
		switch r.URL.Path {
		case "/version":
			_, _ = io.WriteString(w, `{"version":"1.2.3"}`)
			return
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"m","owned_by":"test"}]}`)
			return
		}
		var a asked
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
			t.Error(err)
		}
		delta, status := say(a)
		if status != 0 {
			http.Error(w, "no", status)
			return
		}
		reason := "stop"
		if strings.Contains(delta, "tool_calls") {
			reason = "tool_calls"
		}
		_, _ = fmt.Fprintf(w, "data: {\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":%s}]}\n\n", delta)
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":%q}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5}}\n\ndata: [DONE]\n\n", reason)
	}))
	t.Cleanup(s.Close)
	return s.URL + "/v1"
}

func text(s string) string { b, _ := json.Marshal(map[string]string{"content": s}); return string(b) }

func calls(args ...string) string {
	var out []any
	for i, a := range args {
		name, raw, _ := strings.Cut(a, " ")
		out = append(out, map[string]any{"index": i, "id": fmt.Sprint("c", i), "type": "function", "function": map[string]string{"name": name, "arguments": raw}})
	}
	b, _ := json.Marshal(map[string]any{"tool_calls": out})
	return string(b)
}

// A model that calls twice, once badly, and then answers: each request has the tools and the schema
// that the criteria give its part, and the rates are those of the script.
func TestTheRunIsThatOfTheCriteria(t *testing.T) {
	const good = `tool-metrics-query {"operation":"instant","query":"up","at":"2026-12-23T07:00:00Z","limit":5}`
	var mu sync.Mutex
	parts := map[string]int{}
	url := model(t, "k-e-y", func(a asked) (string, int) {
		n := 0
		for _, m := range a.Messages {
			if m.Role == "tool" {
				n++
			}
		}
		mu.Lock()
		parts[fmt.Sprintf("tools=%v schema=%v results=%d", len(a.Tools) > 0, a.Format != nil, n)]++
		mu.Unlock()
		switch {
		case len(a.Tools) == 0 && a.Format != nil:
			return text(goodAnswer), 0
		case len(a.Tools) == 0:
			return text("```json\n" + goodAnswer + "\n```"), 0
		case a.Format != nil:
			return text(goodAnswer), 0
		case n == 0:
			return calls(good, `tool-metrics-query {"operation":"instant"}`), 0
		case n == 2:
			return calls(`tool-metrics-query {"operation":"now"}`), 0
		}
		return text("checkout broke"), 0
	})
	dir := filepath.Join(t.TempDir(), "x", "test")
	s := measureInto(t, dir, url, "k-e-y", 0)
	runs := s.Runs
	if want := 8 * 9; runs != want { // 9 rounds until 200 step answers, three to a run
		t.Fatalf("%d runs, want %d", runs, want)
	}
	for part, each := range map[string]int{"tools=true schema=false results=0": 1, "tools=true schema=false results=2": 1, "tools=true schema=false results=3": 1,
		"tools=false schema=true results=3": 2, "tools=false schema=false results=3": 1, "tools=true schema=true results=0": 1} {
		if parts[part] != each*runs {
			t.Errorf("%d requests with %s, want %d: %v", parts[part], part, each*runs, parts)
		}
	}
	for name, want := range map[string]string{
		"C1 well-formed calls": fmt.Sprint(2*runs, 3*runs, false), "C2 lost turns": fmt.Sprint(0, 3*runs, true), "C3 calls with the schema": fmt.Sprint(0, runs, false),
		"C4 adhering finals": fmt.Sprint(2*runs, 2*runs, true), "C5 readable answers by choice": fmt.Sprint(0, runs, false), "C6 readable finals, schema text": fmt.Sprint(runs, runs, true),
	} {
		if v := s.Criteria[name]; fmt.Sprint(v.Good, v.Of, v.Holds) != want {
			t.Errorf("%s = %+v, want %s", name, v, want)
		}
	}
	if s.Refused.Good != runs || s.BadCalls["enum"] != runs || s.Recovered.Good != 0 || s.Recovered.Of != runs || s.Steps.Max != 3 || s.Calls.Max != 3 || s.Input.Max != 30 {
		t.Errorf("the summary is %+v", s)
	}
	if s.Server != "test 1.2.3" || s.Model != "m" || s.Requests != 7*runs || s.Stopped != "" {
		t.Errorf("the summary is %+v", s)
	}
	for _, f := range []string{"requests.jsonl", "summary.json"} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil || strings.Contains(string(b), "127.0.0.1") || strings.Contains(string(b), "k-e-y") || strings.Contains(string(b), "checkout broke") {
			t.Errorf("%s: %v, or it holds the address, the key or a text", f, err)
		}
	}
}

// A model that never stops is stopped at the ceiling, and its call as text is a lost turn.
func TestTheCeilingAndTheLostTurn(t *testing.T) {
	url := model(t, "k", func(a asked) (string, int) {
		if len(a.Tools) == 0 {
			return text(""), 0
		}
		if strings.Contains(*a.Messages[1].Content, "recommender") {
			return text(`<tool_call>{"name":"tool-runbook-fetch"}</tool_call>`), 0
		}
		return calls(`tool-runbook-fetch {"name":"x"}`), 0
	})
	s := measureInto(t, filepath.Join(t.TempDir(), "x"), url, "k", 0)
	rounds := s.Runs / 8
	if s.Ceiling != 7*rounds || s.Steps.Max != mostSteps || s.Repeats.Max != mostSteps || s.Criteria["C2 lost turns"].Good != rounds || s.Criteria["C4 adhering finals"].Good != 0 {
		t.Errorf("the summary is %+v", s)
	}
	defer func(n int) { *most = n }(*most)
	*most = 200
	s = measureInto(t, filepath.Join(t.TempDir(), "x"), url, "k", 0)
	if s.Requests > *most || s.Stopped != "the bound of requests" {
		t.Errorf("%d requests, stopped %q; want at most %d", s.Requests, s.Stopped, *most)
	}
}

// The times of a test's own server end no measurement, whatever they are.
func TestAFakeServerIsNotJudgedByItsTimes(t *testing.T) {
	defer func(n int) { *most = n }(*most)
	*most = 300
	var n atomic.Int64
	url := model(t, "k", func(asked) (string, int) {
		if n.Add(1) > 100 {
			time.Sleep(20 * time.Millisecond)
		}
		return text(goodAnswer), 0
	})
	if s := measureInto(t, filepath.Join(t.TempDir(), "x"), url, "k", 0); s.Stopped != "the bound of requests" {
		t.Errorf("stopped %q after %d requests; want the bound of %d", s.Stopped, s.Requests, *most)
	}
}

// A measured server is stopped above three times its first median, and by its last twenty times alone.
func TestTheStopForASlowerServer(t *testing.T) {
	for _, x := range []struct {
		first, last int64
		n           int
		want        bool
	}{{100, 301, 40, true}, {100, 300, 40, false}, {100, 301, 39, false}, {100, 301, 60, true}} {
		times := slices.Repeat([]int64{x.first}, x.n)
		for i := x.n - 11; i < x.n; i++ { // more than half of the last twenty
			times[i] = x.last
		}
		if got := slowed(times); got != x.want {
			t.Errorf("%d times of %d ms that end at %d ms: slower %t, want %t", x.n, x.first, x.last, got, x.want)
		}
	}
	if !judgesTimes {
		t.Error("a test before this one left the stop off")
	}
}

func TestItStopsAtErrors(t *testing.T) {
	for status, most := range map[int]int64{http.StatusTooManyRequests: 2, http.StatusInternalServerError: 3} {
		var n atomic.Int64
		url := model(t, "k", func(asked) (string, int) { n.Add(1); return "", status })
		s := measureInto(t, filepath.Join(t.TempDir(), "x"), url, "k", 0)
		// The requests that were under way when the bound was reached still end.
		if s.Stopped != "errors" || n.Load() > most+atOnce || s.Runs != 0 {
			t.Errorf("status %d: %d requests, stopped %q", status, n.Load(), s.Stopped)
		}
	}
}

// The last 20 steps took four times as long as the first 20.
func TestItStopsAtAServerThatGetsSlower(t *testing.T) {
	url := model(t, "k", func(asked) (string, int) { return text(goodAnswer), 0 })
	var n atomic.Int64
	took = func(time.Time) time.Duration { return time.Duration(1+3*(n.Add(1)/100)) * time.Millisecond }
	judgesTimes = true
	if s := measureInto(t, filepath.Join(t.TempDir(), "x"), url, "k", 0); s.Stopped != "slower" {
		t.Errorf("stopped %q after %d requests", s.Stopped, s.Requests)
	}
}

// The arm of the text format offers no tool in a request and reads the same calls from the text.
func TestTheTextFormat(t *testing.T) {
	defer func() { *asText = false }()
	*asText = true
	url := model(t, "k", func(a asked) (string, int) {
		if len(a.Tools) != 0 || a.Format != nil || !strings.Contains(*a.Messages[0].Content, "tool-traces-query: ") {
			t.Error("a request offers tools or a schema, or does not describe the tools")
		}
		switch last := *a.Messages[len(a.Messages)-1].Content; {
		case len(a.Messages) == 2:
			return text(`I look: {"calls":[{"name":"tool-runbook-fetch","arguments":{"name":"x"}},{"name":"tool-runbook-fetch","arguments":"x"}]}`), 0
		case strings.HasPrefix(last, "r1 tool-runbook-fetch\n") && strings.Contains(last, "\n\nr2 tool-runbook-fetch\nerror: "):
			return text(goodAnswer), 0
		}
		return text(`{"name":"tool-runbook-fetch","arguments":{}}`), 0 // no form that was asked for
	})
	s := measureInto(t, filepath.Join(t.TempDir(), "x"), url, "k", 0)
	if c := s.Criteria["C1 well-formed calls"]; s.Format != "text" || c.Good != s.Runs || c.Of != 2*s.Runs || s.Requests != 2*s.Runs || s.Criteria["C2 lost turns"].Good != 0 {
		t.Errorf("the summary is %+v", s)
	}
}
