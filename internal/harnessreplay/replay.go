// SPDX-License-Identifier: Apache-2.0

package harnessreplay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"sync"
	"testing"
)

// Exchange is a line of a cassette. Side is "chat" for a request of the adapter, "model" for one of the
// process to its model and "tools" for a call of its MCP server, whose tool Path is. The lines of the second
// and third kind stand before the chat that they belong to. Ended says that the client of the chat left
// before the answer was whole. No line has a key.
type Exchange struct {
	Case     string          `json:"case"`
	Side     string          `json:"side"`
	Path     string          `json:"path"`
	Entry    string          `json:"entry"` // of the model list
	Request  json.RawMessage `json:"request"`
	Status   int             `json:"status"`
	Response json.RawMessage `json:"response,omitempty"` // of a stream, a text
	Ended    bool            `json:"ended,omitempty"`
}

// Header is the first line of a cassette of the process in memory.
func Header(note string) string {
	b, _ := json.Marshal(map[string]any{"cassette": 1, "kind": "http", "upstream": "", "note": note})
	return string(b)
}

// Load reads the cassette at path.
func Load(t testing.TB, path string) (out []Exchange) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	in := bufio.NewScanner(bytes.NewReader(raw))
	in.Buffer(nil, 16<<20)
	for first := true; in.Scan(); first = false {
		if first {
			continue
		}
		var x Exchange
		if err := json.Unmarshal(in.Bytes(), &x); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		out = append(out, x)
	}
	return out
}

// Replay has p answer the chats of the case name from the cassette in the place of its loop. The next
// request for an entry has to be the next recorded one, and what the process asked of its model and of its
// tools for it is asked again and has to come out the same.
func (p *Process) Replay(tape []Exchange, name string) {
	left := map[string][]Exchange{}
	for _, x := range tape {
		if x.Case == name {
			left[x.Entry] = append(left[x.Entry], x)
		}
	}
	var mu sync.Mutex
	loop := p.server.Config.Handler
	p.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			loop.ServeHTTP(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var b struct{ Model string }
		_ = json.Unmarshal(raw, &b)
		var turn []Exchange
		mu.Lock()
		for len(left[b.Model]) > 0 && (len(turn) == 0 || turn[len(turn)-1].Side != "chat") {
			turn, left[b.Model] = append(turn, left[b.Model][0]), left[b.Model][1:]
		}
		mu.Unlock()
		fail := func(format string, a ...any) {
			p.t.Errorf("the replay of "+name+": "+format, a...)
			http.Error(w, "this request is not in the cassette", http.StatusTeapot)
		}
		if len(turn) == 0 || !same(turn[len(turn)-1].Request, raw) {
			fail("the request %s is not the recorded one of %d", raw, len(turn))
			return
		}
		chat := turn[len(turn)-1]
		for _, x := range turn[:len(turn)-1] {
			status, answer, err := http.StatusOK, []byte(nil), error(nil)
			p.mu.Lock()
			key, call := p.Entries[x.Entry].Key, p.Call
			p.mu.Unlock()
			if x.Side == "tools" {
				text, bad := call(context.WithoutCancel(r.Context()), key, r.Header.Get(RunHeader), x.Path, x.Request)
				if bad != nil {
					status, text = http.StatusForbidden, bad.Error()
				}
				answer, _ = json.Marshal(text)
			} else {
				status, answer, err = post(context.WithoutCancel(r.Context()), p.Client, p.Models+x.Path, key, x.Request)
			}
			if chat.Ended { // the client has left by now, and with it the run
				return
			}
			if err != nil || status != x.Status || !same(x.Response, answer) {
				fail("the %s answers %d %s, %v; recorded is %d %s", x.Side, status, answer, err, x.Status, x.Response)
				return
			}
		}
		var stream string
		_ = json.Unmarshal(chat.Response, &stream)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(chat.Status)
		_, _ = fmt.Fprint(w, stream)
	})
	p.t.Cleanup(func() {
		for entry, x := range left {
			if len(x) > 0 && !p.t.Failed() {
				p.t.Errorf("the replay of %s: %d recorded exchanges of %s were not asked for", name, len(x), entry)
			}
		}
	})
}

func same(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}
