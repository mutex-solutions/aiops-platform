// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
)

const token = "the-token-of-the-server"

// server is an MCP server with sessions, which asks for the token, lists its tools in two pages, answers
// one call as an event stream and repeats in it what it was sent.
func server(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "who are you", http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var q struct {
			ID     int
			Method string
			Params struct{ Cursor, Name string }
		}
		if err := json.Unmarshal(b, &q); err != nil {
			t.Error(err)
		}
		if q.Method != "initialize" && r.Header.Get("Mcp-Session-Id") != "s-1" {
			http.Error(w, "no session", http.StatusNotFound)
			return
		}
		result := ""
		switch {
		case q.Method == "initialize":
			w.Header().Set("Mcp-Session-Id", "s-1")
			result = `{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"tickets","version":"2.4"}}`
		case q.Method == "tools/list" && q.Params.Cursor == "":
			result = `{"tools":[{"name":"find","description":"Finds <all>","inputSchema":{"type":"object"}}],"nextCursor":"2"}`
		case q.Method == "tools/list":
			result = `{"tools":[{"name":"close_ticket","description":"Closes one","inputSchema":{"type":"object"}}]}`
		case q.Method == "tools/call" && q.Params.Name == "find":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\"}\n\ndata: {\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"for %s\"}]}}\n\n", q.ID, token)
			return
		case q.Method == "tools/call":
			result = `{"isError":true,"content":[{"type":"text","text":"not found"}]}`
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, q.ID, result)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/mcp"
}

func put(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		f := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func packed(allow string) map[string]string {
	return map[string]string{"plugin.yaml": "id: acme/connector-tickets\n",
		"bundle.yaml":                            "- insert: [{id: find, plugin: aiops/tool-mcp, config: {allow: [" + allow + "]}}]\n",
		"fixtures/tickets-2.4/scenario.yaml":     "alert: {family: alert-router}\nentity: host:ext/a\nsignals: [platform]\ncalls: {" + allow + ": [{words: a & b, limit: 5}]}\n",
		"fixtures/tickets-2.4/alert-firing.json": "{}", "fixtures/tickets-2.4/alert-resolved.json": "{}"}
}

// What the recorder writes is what the scenario reads, no file has the credential, and what an author
// wrote stays: his turns of the model, his attribution, and a list that he keeps to the names.
func TestARecordingIsReplayed(t *testing.T) {
	at, dir := server(t), t.TempDir()
	put(t, dir, packed("find"))
	now := time.Date(2026, 12, 24, 1, 2, 3, 0, time.UTC)
	digest, err := Record(t.Context(), dir, at, token, now)
	if err != nil {
		t.Fatal(err)
	}
	p, faults := read(dir)
	if len(faults) > 0 {
		t.Fatalf("the recording does not read: %q", faults)
	}
	fixtures := filepath.Join(dir, "fixtures", "tickets-2.4")
	bundle := "- insert: [{id: find, plugin: aiops/tool-mcp, config: {allow: [find], toolListDigest: \"" + digest + "\"}}]\n"
	put(t, dir, map[string]string{"bundle.yaml": bundle})
	if ds := Lint(dir); len(ds) != 1 || !strings.Contains(ds[0].Text, "LICENSE") || ds[0].File != "fixtures/tickets-2.4/tool-list.json" {
		t.Errorf("with the texts of the server and not its licence the lint says %+v", ds)
	}
	put(t, dir, map[string]string{"fixtures/tickets-2.4/LICENSE": "Apache License"})
	if ds := Lint(dir); len(ds) > 0 {
		t.Errorf("the digest that it returned is not that of the list: %+v", ds)
	}
	call := (&far{p: p}).answer("find", map[string]any{"words": "a & b", "limit": 5.0})
	if call == nil || !strings.Contains(string(call.Answer), "for [credential]") {
		t.Errorf("the recorded call is %+v", call)
	}
	list, err := os.ReadFile(filepath.Join(fixtures, ListFile))
	if err != nil || !strings.Contains(string(list), "tickets 2.4, as it answered on 2026-12-24") || !strings.Contains(string(list), "Finds <all>") || !strings.Contains(string(list), "close_ticket") {
		t.Errorf("the recorded list is %s, %v", list, err)
	}
	f, err := os.Open(filepath.Join(fixtures, CassetteFile))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tape, err := llmproviders.ReadCassette(f)
	if err != nil || len(tape.Interactions) != 2 || !reflect.DeepEqual(tape.Interactions[0].Completion.Response.Message.ToolCalls,
		[]llmproviders.ToolCall{{ID: "call-1", Name: "find", Arguments: `{"limit":5,"words":"a & b"}`}}) {
		t.Errorf("the turns are %+v, %v", tape, err)
	}

	own := map[string]string{"fixtures/tickets-2.4/tool-list.json": `{"names": ["find"]}`, "fixtures/tickets-2.4/model.cassette.jsonl": "mine"}
	put(t, dir, own)
	if _, err := Record(t.Context(), dir, at, token, now); err != nil {
		t.Fatal(err)
	}
	list, _ = os.ReadFile(filepath.Join(fixtures, ListFile))
	turns, _ := os.ReadFile(filepath.Join(fixtures, CassetteFile))
	if strings.Contains(string(list), "Finds") || !strings.Contains(string(list), "close_ticket") || string(turns) != "mine" {
		t.Errorf("a second recording leaves the list %s and the turns %q", list, turns)
	}
}

// many is an MCP server of so many tools, each of which answers with so many bytes.
func many(t *testing.T, size int, names ...string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ID     int
			Method string
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		result := `{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"many","version":"1"}}`
		switch q.Method {
		case "tools/list":
			var list []string
			for _, name := range names {
				list = append(list, `{"name":"`+name+`","description":"Reads","inputSchema":{"type":"object"}}`)
			}
			result = `{"tools":[` + strings.Join(list, ",") + `]}`
		case "tools/call":
			result = `{"content":[{"type":"text","text":"` + strings.Repeat("a line of it ", size/13) + `"}]}`
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, q.ID, result)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func ofTools(names ...string) map[string]string {
	files := packed(strings.Join(names, ", "))
	script := "alert: {family: alert-router}\nentity: host:ext/a\nsignals: [platform]\ncalls:\n"
	for _, name := range names {
		script += "  " + name + ": [{limit: 5}]\n"
	}
	files["fixtures/tickets-2.4/scenario.yaml"] = script
	return files
}

func turnsOf(t *testing.T, dir string) (out [][]string) {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "fixtures", "tickets-2.4", CassetteFile))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tape, err := llmproviders.ReadCassette(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range tape.Interactions[:len(tape.Interactions)-1] {
		var names []string
		for _, c := range x.Completion.Response.Message.ToolCalls {
			names = append(names, c.Name)
		}
		out = append(out, names)
	}
	return out
}

// A model gets the answers of one turn at once, so the turns that the recorder writes ask for no more than it
// takes, whatever the size of the answers.
func TestTheWrittenTurnsAreNoLargerThanAModelTakes(t *testing.T) {
	names := []string{"a", "b", "c", "d", "e"}
	for size, want := range map[int][][]string{100: {names}, 20_000: {{"a", "b"}, {"c", "d"}, {"e"}}, 200_000: {{"a"}, {"b"}, {"c"}, {"d"}, {"e"}}} {
		dir := t.TempDir()
		put(t, dir, ofTools(names...))
		if _, err := Record(t.Context(), dir, many(t, size, names...), "", time.Now()); err != nil {
			t.Fatal(err)
		}
		if got := turnsOf(t, dir); !reflect.DeepEqual(got, want) {
			t.Errorf("answers of %d bytes are asked for in the turns %q, want %q", size, got, want)
		}
	}
}

// A second recording has what the pack allows now: turns that the recorder wrote are written again, and the
// calls of a tool that left are dropped.
func TestARecordingFollowsThePack(t *testing.T) {
	dir, at := t.TempDir(), many(t, 100, "a", "b", "c")
	for _, names := range [][]string{{"a", "b"}, {"b", "c"}} {
		put(t, dir, ofTools(names...))
		if _, err := Record(t.Context(), dir, at, "", time.Now()); err != nil {
			t.Fatal(err)
		}
		if got := turnsOf(t, dir); !reflect.DeepEqual(got, [][]string{names}) {
			t.Errorf("a pack of %q has the turns %q", names, got)
		}
		kept, _ := filepath.Glob(filepath.Join(dir, "fixtures", "tickets-2.4", CallsDir, "*.json"))
		if len(kept) != 2 || !strings.HasSuffix(kept[0], names[0]+".json") || !strings.HasSuffix(kept[1], names[1]+".json") {
			t.Errorf("a pack of %q has the calls %q", names, kept)
		}
	}
}

// The rules of a pack are held to one entity each, and what no recorded alert proves is said.
func TestTheRulesOfAPack(t *testing.T) {
	const labels = "rule_id: a, rule_pack: x, signal_type: down"
	one := func(more string) string {
		return "groups: [{rules: [{alert: A, labels: {" + labels + more + "}}]}]"
	}
	for what, c := range map[string]struct {
		rules, alert, says string
		warning            bool
	}{
		"a rule with its alert":        {one(""), `{"alerts":[{"labels":{"rule_id":"a","rule_pack":"x"}}]}`, "", false},
		"a rule on one host":           {one(", host_id: h, host_name: n"), `{"labels":{"rule_id":"a","rule_pack":"x"}}`, "", false},
		"a rule on two things":         {one(", service: s, host_id: h"), `{"labels":{"rule_id":"a","rule_pack":"x"}}`, "names more than one entity, by the labels service and host_id", false},
		"an alert of another rule":     {one(""), `{"alerts":[{"labels":{"rule_id":"b","rule_pack":"x"}}]}`, "no recorded alert is of the rule A", true},
		"an alert of no rule":          {one(""), `{"signals":[{"labels":{"ci":"billing"}}]}`, "no recorded alert is of the rule A", true},
		"a file of another form":       {"rules: [{alert: A}]", `{}`, "it has no rule in the form that is read here", true},
		"a rule that records a series": {"groups: [{rules: [{record: a}]}]", `{}`, "", false},
	} {
		dir := t.TempDir()
		put(t, dir, map[string]string{"content/rules/x.yaml": c.rules, "fixtures/x-1/" + FiringFile: c.alert})
		ds := Lint(dir)
		if c.says == "" && len(ds) != 0 || c.says != "" && (len(ds) != 1 || !strings.Contains(ds[0].Text, c.says) || ds[0].Warning != c.warning) {
			t.Errorf("%s: %+v, want %q", what, ds, c.says)
		}
	}
}

func TestWhatIsNotRecorded(t *testing.T) {
	at := server(t)
	for name, c := range map[string]struct {
		pack        map[string]string
		token, says string
	}{
		"a server that lets nobody in": {packed("find"), "wrong", "401"},
		"a call that fails":            {packed("close_ticket"), token, "no successful call"},
		"a pack with no script":        {map[string]string{"plugin.yaml": "id: acme/x\n", "bundle.yaml": "[]\n"}, token, "a recording needs"},
	} {
		dir := t.TempDir()
		put(t, dir, c.pack)
		if _, err := Record(t.Context(), dir, at, c.token, time.Now()); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want an error that says %q", name, err, c.says)
		}
		if _, err := os.Stat(filepath.Join(dir, "fixtures", "tickets-2.4", ListFile)); err == nil {
			t.Errorf("%s: it wrote a part of a recording", name)
		}
	}
}

// Each form of a credential is found, and no text of a query or a description is one.
func TestWhatLooksLikeACredential(t *testing.T) {
	for text, want := range map[string]bool{
		"-----BEGIN EC PRIVATE KEY-----": true, "AKIAIOSFODNN7EXAMPLE": true, "ghp_" + strings.Repeat("a1", 18): true, "xoxb-1234567890-abc": true,
		"aiops-in.default." + strings.Repeat("Az", 16): true, "eyJhbGciOiJIUzI1.eyJzdWIiOiIxMjM0.sig": true, "Authorization: Basic " + strings.Repeat("QWxh", 6): true,
		"https://ann:hunter22@logs.example.com": true,
		"a bearer token is sent":                false, "http://localhost:9428/insert": false, "basic authentication": false, "token: [credential]": false,
		"2026-12-20T08:58:00Z": false, `{host_id="4c1f9a7be2d04f1c9a55d2e70b8c6310"}`: false, "sha256:" + strings.Repeat("ab", 32): false,
	} {
		dir := t.TempDir()
		put(t, dir, map[string]string{"fixtures/x/calls/a.json": "first\n" + text})
		got := Credentials(dir)
		if (len(got) == 1) != want || want && (!strings.HasPrefix(got[0], "fixtures/x/calls/a.json:2: ") || strings.Contains(got[0], text)) {
			t.Errorf("%q: %q, want one: %t", text, got, want)
		}
	}
}
