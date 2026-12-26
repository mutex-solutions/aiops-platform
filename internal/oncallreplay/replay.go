// SPDX-License-Identifier: Apache-2.0

package oncallreplay

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Exchange is a line of a cassette of the kind http (ADR-054 decision 15): one request and its answer, of the
// case that it belongs to. A body is JSON, or, where it is a JSON text, that text as it stands.
type Exchange struct {
	Case     string   `json:"case"`
	Request  Request  `json:"request"`
	Response Response `json:"response"`
}

// Request is what the plugin sends.
type Request struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   any    `json:"body,omitempty"`
}

// Response is what the engine answers.
type Response struct {
	Status int               `json:"status"`
	Header map[string]string `json:"header,omitempty"`
	Body   any               `json:"body,omitempty"`
}

// Record hands over each exchange that the engine answers from now on, but for those that a test has fail.
func (e *Engine) Record(to func(Exchange)) {
	defer e.lock()()
	e.record = func(x Exchange) {
		b, err := json.Marshal(x)
		if err == nil {
			err = json.Unmarshal(b, &x) // as a reader has it
		}
		if err != nil {
			e.t.Errorf("oncallreplay: an exchange does not record: %v", err)
		}
		to(x)
	}
}

// Header is the first line of a cassette with a note.
func Header(note string) string {
	b, _ := json.Marshal(struct {
		Cassette int    `json:"cassette"`
		Kind     string `json:"kind"`
		Upstream string `json:"upstream"`
		Note     string `json:"note"`
	}{1, "http", "", note})
	return string(b)
}

// Load reads a cassette.
func Load(t testing.TB, file string) (out []Exchange) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	head, rest, _ := bytes.Cut(b, []byte("\n"))
	if !bytes.HasPrefix(head, []byte(`{"cassette":1,"kind":"http",`)) {
		t.Fatalf("%s is no HTTP cassette: %s", file, head)
	}
	for dec := json.NewDecoder(bytes.NewReader(rest)); dec.More(); {
		var x Exchange
		if err := dec.Decode(&x); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		out = append(out, x)
	}
	return out
}

// Replay answers one case of a cassette: the requests have to come as they were recorded, in their order,
// each with the key, and all of them.
type Replay struct {
	t      testing.TB
	server *httptest.Server

	mu   sync.Mutex
	list []Exchange
	at   int
}

// Play starts the replay of the exchanges of a case, until the test ends.
func Play(t testing.TB, cassette []Exchange, of string) *Replay {
	r := &Replay{t: t}
	for _, x := range cassette {
		if x.Case == of {
			r.list = append(r.list, x)
		}
	}
	r.server = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(func() {
		r.server.Close()
		if !t.Failed() && r.at != len(r.list) {
			t.Errorf("oncallreplay: %d of the %d exchanges of %q were asked for", r.at, len(r.list), of)
		}
	})
	return r
}

// URL is the address of the replay.
func (r *Replay) URL() string { return r.server.URL }

func (r *Replay) serve(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, _ := io.ReadAll(q.Body)
	var body any
	if len(b) > 0 && json.Unmarshal(b, &body) != nil {
		r.t.Errorf("oncallreplay: the body of %s is no JSON: %s", q.URL.Path, b)
	}
	if r.at == len(r.list) {
		r.t.Errorf("oncallreplay: a request after the last one of the case: %s %s", q.URL.Path, b)
		w.WriteHeader(http.StatusTeapot)
		return
	}
	x := r.list[r.at]
	r.at++
	want := ""
	if strings.HasPrefix(x.Request.Path, "/api/graphql") {
		want = "Bearer " + Key
	}
	if q.Method != x.Request.Method || q.URL.RequestURI() != x.Request.Path || !reflect.DeepEqual(body, x.Request.Body) || q.Header.Get("Authorization") != want {
		r.t.Errorf("oncallreplay: request %d is %s %s %s, want %+v with its key", r.at, q.Method, q.URL.RequestURI(), b, x.Request)
	}
	for k, v := range x.Response.Header {
		w.Header().Set(k, v)
	}
	w.WriteHeader(x.Response.Status)
	if text, is := x.Response.Body.(string); is {
		_, _ = io.WriteString(w, text)
	} else if x.Response.Body != nil {
		_ = json.NewEncoder(w).Encode(x.Response.Body)
	}
}

// Rang returns whom the engine had asked for the mark, by the step that the recording has for its alert at
// this place: the one that the next look at it answers, or else the last one before.
func (r *Replay) Rang(mark string, steps []string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, step := -1.0, 0
	for i, x := range r.list {
		variables, _ := dig(x.Request.Body, "variables").(map[string]any)
		switch dig(x.Request.Body, "operationName") {
		case "AiopsPage":
			meta, _ := dig(variables, "input", "meta").([]any)
			if slices.ContainsFunc(meta, func(m any) bool { return dig(m, "value") == mark }) {
				if n, err := json.Number(text(dig(x.Response.Body, "data", "createAlert", "id"))).Float64(); err == nil {
					id = n
				}
			}
		case "AiopsLook":
			if variables["page"] != id {
				continue
			}
			if n, ok := dig(x.Response.Body, "data", "alert", "state", "stepNumber").(float64); ok {
				step = int(n)
			}
			if i >= r.at {
				return steps[:step+1]
			}
		}
	}
	return steps[:step+1]
}

func text(v any) string { s, _ := v.(string); return s }

func dig(v any, path ...string) any {
	for _, p := range path {
		m, _ := v.(map[string]any)
		v = m[p]
	}
	return v
}
