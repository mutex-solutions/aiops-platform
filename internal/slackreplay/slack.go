// SPDX-License-Identifier: Apache-2.0

// Package slackreplay is the far end of the optional Slack bundle in a test: one workspace in memory, which
// answers the calls of the Web API as Slack does and sends envelopes over Socket Mode. Nothing of it reaches
// Slack, and no token, workspace or person in it is one of the world (08-profiles-roadmap-adrs.md L22).
//
// A cassette is a file of exchanges, written by hand from the reference of the platform: what Slack sends,
// and the calls that have to follow, in their order (00-decisions.md section 7.1, leg F3).
package slackreplay

import (
	"encoding/json"
	"fmt"
	"html"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// The ids and the tokens of the workspace. App.Enterprise.Team is the word that the surface has for the
// installation.
const (
	App, Team, Bot     = "A0SYNTH", "T0SYNTH", "U0BOT"
	Installation       = App + ".." + Team
	AppToken, BotToken = "xapp-synthetic", "xoxb-synthetic"
)

// Button is a step of a message.
type Button struct {
	ID, Value, Label, URL string
	Only                  []string
	Confirm               bool
}

// Message is what is in a channel.
type Message struct {
	Channel, TS, Thread, As, Text string
	Only                          string // the one user who sees it
	Buttons                       []Button
	Streaming                     bool
}

// Call is one call of the Web API, without its token.
type Call struct {
	Method string
	With   map[string]string
}

// User is somebody of the workspace, or a stranger.
type User struct {
	Team, Mail    string
	Bot, Stranger bool
}

// Slack is the workspace.
type Slack struct {
	t      testing.TB
	server *httptest.Server

	mu       sync.Mutex
	messages []*Message
	calls    []Call
	users    map[string]User
	shared   map[string]bool     // the channels that are shared with another organisation
	fails    map[string][]string // by method: the error of each of the next calls; "429" is a limit of 30 s
	conn     *websocket.Conn
	acks     map[string]chan struct{}
	last     int
	opened   int
}

// New opens a workspace that ends with the test.
func New(t testing.TB) *Slack {
	s := &Slack{t: t, users: map[string]User{}, shared: map[string]bool{}, fails: map[string][]string{}, acks: map[string]chan struct{}{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/{method}", s.serve)
	mux.HandleFunc("POST /answer/{channel}/{user}", s.answer)
	mux.HandleFunc("/link", s.link)
	s.server = httptest.NewServer(mux)
	t.Cleanup(func() { s.Drop(); s.server.Close() })
	return s
}

// URL is the address of the workspace.
func (s *Slack) URL() string { return s.server.URL }

// Back is an address at which an app answers one command of a user in a channel.
func (s *Slack) Back(channel, user string) string {
	return s.server.URL + "/answer/" + channel + "/" + user
}

func (s *Slack) lock() func() { s.mu.Lock(); return s.mu.Unlock }

// Knows adds a user.
func (s *Slack) Knows(id string, u User) { defer s.lock()(); s.users[id] = u }

// Shares has a channel be shared with another organisation, or no more.
func (s *Slack) Shares(channel string, is bool) { defer s.lock()(); s.shared[channel] = is }

// Fails has the next calls of a method end with these errors, one each.
func (s *Slack) Fails(method string, codes ...string) {
	defer s.lock()()
	s.fails[method] = append(s.fails[method], codes...)
}

// Messages returns what is there now.
func (s *Slack) Messages() (out []Message) {
	defer s.lock()()
	for _, m := range s.messages {
		c := *m
		c.Buttons = slices.Clone(m.Buttons)
		out = append(out, c)
	}
	return out
}

// Calls returns the calls since the last one, but for those that make the installation and the connection.
func (s *Slack) Calls() []Call {
	defer s.lock()()
	out := s.calls
	s.calls = nil
	return out
}

// Opened returns how often the app opened a connection.
func (s *Slack) Opened() int { defer s.lock()(); return s.opened }

// Drop cuts the connection, as Slack does every few hours.
func (s *Slack) Drop() {
	defer s.lock()()
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

// link is the socket. It takes acknowledgements until it is cut.
func (s *Slack) link(w http.ResponseWriter, r *http.Request) {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	c, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	unlock := s.lock()
	s.conn = c
	s.opened++
	err = c.WriteJSON(map[string]any{"type": "hello", "num_connections": 1, "connection_info": map[string]string{"app_id": App}})
	unlock()
	for err == nil {
		var ack struct {
			ID string `json:"envelope_id"`
		}
		if err = c.ReadJSON(&ack); err == nil {
			unlock := s.lock()
			if done := s.acks[ack.ID]; done != nil {
				close(done)
				delete(s.acks, ack.ID)
			}
			unlock()
		}
	}
	defer s.lock()()
	if s.conn == c {
		s.conn = nil
	}
}

// Connected reports whether a connection of the app stands.
func (s *Slack) Connected() bool { defer s.lock()(); return s.conn != nil }

// Send sends one envelope and returns whether the app acknowledged it within wait. Slack waits three
// seconds.
func (s *Slack) Send(kind, id string, payload any, wait time.Duration) bool {
	s.t.Helper()
	done := make(chan struct{})
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		unlock := s.lock()
		if s.conn != nil {
			s.acks[id] = done
			err := s.conn.WriteJSON(map[string]any{"type": kind, "envelope_id": id, "payload": payload, "accepts_response_payload": kind != "events_api"})
			unlock()
			if err == nil {
				break
			}
		} else {
			unlock()
		}
		if time.Now().After(end) {
			s.t.Fatal("slackreplay: the app opens no connection")
		}
	}
	select {
	case <-done:
		return true
	case <-time.After(wait):
		defer s.lock()()
		delete(s.acks, id)
		return false
	}
}

// Event wraps what happened in the envelope of an event for the installation of the workspace.
func Event(id string, inner map[string]any) map[string]any {
	return map[string]any{"type": "event_callback", "team_id": Team, "api_app_id": App, "event_id": id, "event": inner,
		"authorizations": []any{map[string]any{"enterprise_id": nil, "team_id": Team, "user_id": Bot, "is_bot": true, "is_enterprise_install": false}}}
}

// Click is the payload of a click of a user on the button of a message.
func Click(user, at string, m Message, b Button) map[string]any {
	return map[string]any{"type": "block_actions", "api_app_id": App, "team": map[string]any{"id": Team}, "user": map[string]any{"id": user, "team_id": Team}, "trigger_id": "trigger-" + at,
		"channel": map[string]any{"id": m.Channel}, "container": map[string]any{"type": "message", "message_ts": m.TS, "thread_ts": m.Thread, "channel_id": m.Channel},
		"actions": []any{map[string]any{"type": "button", "action_id": b.ID, "value": b.Value, "action_ts": at}}}
}

func (s *Slack) answer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	defer func() { _, _ = w.Write([]byte("ok")) }()
	var m struct {
		Text   string            `json:"text"`
		Blocks []json.RawMessage `json:"blocks"`
		Kind   string            `json:"response_type"`
	}
	_ = json.NewDecoder(r.Body).Decode(&m)
	raw, _ := json.Marshal(m.Blocks)
	defer s.lock()()
	s.calls = append(s.calls, Call{"response_url", map[string]string{"channel": r.PathValue("channel"), "text": m.Text, "response_type": m.Kind}})
	out := s.add(r.PathValue("channel"), "", "")
	out.Text, out.Buttons = read(m.Text, string(raw))
	if m.Kind == "ephemeral" {
		out.Only = r.PathValue("user")
	}
}

func (s *Slack) add(channel, thread, as string) *Message {
	s.last++
	m := &Message{Channel: channel, TS: fmt.Sprintf("1760000000.%06d", s.last), Thread: thread, As: as}
	s.messages = append(s.messages, m)
	return m
}

func (s *Slack) find(channel, ts string) *Message {
	for _, m := range s.messages {
		if m.Channel == channel && m.TS == ts && m.Only == "" {
			return m
		}
	}
	return nil
}

// serve answers a call.
func (s *Slack) serve(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	method, f := r.PathValue("method"), r.Form
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		for k, v := range body {
			if text, ok := v.(string); ok {
				f.Set(k, text)
			} else {
				raw, _ := json.Marshal(v)
				f.Set(k, string(raw))
			}
		}
	}
	token := f.Get("token")
	if h := r.Header.Get("Authorization"); h != "" {
		token = strings.TrimPrefix(h, "Bearer ")
	}
	f.Del("token")
	defer s.lock()()
	with := map[string]string{}
	for k := range f {
		with[k] = f.Get(k)
	}
	say := func(v map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	no := func(code string) { say(map[string]any{"ok": false, "error": code}) }
	want := BotToken
	if method == "apps.connections.open" {
		want = AppToken
	}
	quiet := []string{"apps.connections.open", "auth.test", "bots.info"}
	if !slices.Contains(quiet, method) {
		s.calls = append(s.calls, Call{method, with})
	}
	if token != want {
		no("invalid_auth")
		return
	}
	if codes := s.fails[method]; len(codes) > 0 {
		s.fails[method] = codes[1:]
		if codes[0] == "429" {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if codes[0] != "" {
			no(codes[0])
			return
		}
	}
	s.does(method, f, say, no)
}

func (s *Slack) does(method string, f url.Values, say func(map[string]any), no func(string)) {
	channel, ts := f.Get("channel"), f.Get("ts")
	posted := func(m *Message) { say(map[string]any{"ok": true, "channel": m.Channel, "ts": m.TS}) }
	switch method {
	case "apps.connections.open":
		say(map[string]any{"ok": true, "url": strings.Replace(s.server.URL, "http", "ws", 1) + "/link"})
	case "auth.test":
		say(map[string]any{"ok": true, "team_id": Team, "user_id": Bot, "bot_id": "B0SYNTH"})
	case "bots.info":
		say(map[string]any{"ok": true, "bot": map[string]any{"id": "B0SYNTH", "app_id": App, "user_id": Bot}})
	case "users.info":
		u, ok := s.users[f.Get("user")]
		if !ok {
			no("user_not_found")
			return
		}
		team := u.Team
		if team == "" {
			team = Team
		}
		say(map[string]any{"ok": true, "user": map[string]any{"id": f.Get("user"), "team_id": team, "is_bot": u.Bot, "is_stranger": u.Stranger, "profile": map[string]any{"email": u.Mail}}})
	case "conversations.info":
		say(map[string]any{"ok": true, "channel": map[string]any{"id": channel, "is_ext_shared": s.shared[channel]}})
	case "conversations.open":
		say(map[string]any{"ok": true, "channel": map[string]any{"id": "D" + strings.TrimPrefix(f.Get("users"), "U")}})
	case "chat.postMessage", "chat.postEphemeral":
		m := s.add(channel, f.Get("thread_ts"), f.Get("username"))
		m.Text, m.Buttons = read(f.Get("text"), f.Get("blocks"))
		if method == "chat.postEphemeral" {
			m.Only = f.Get("user")
			say(map[string]any{"ok": true, "message_ts": m.TS})
			return
		}
		posted(m)
	case "chat.update":
		m := s.find(channel, ts)
		if m == nil {
			no("message_not_found")
			return
		}
		m.Text, m.Buttons = read(f.Get("text"), f.Get("blocks"))
		posted(m)
	case "chat.startStream":
		if f.Get("thread_ts") == "" || f.Get("recipient_user_id") == "" || f.Get("recipient_team_id") == "" {
			no("invalid_arguments")
			return
		}
		m := s.add(channel, f.Get("thread_ts"), f.Get("username"))
		m.Text, m.Streaming = f.Get("markdown_text"), true
		posted(m)
	case "chat.appendStream", "chat.stopStream":
		m := s.find(channel, ts)
		if m == nil || !m.Streaming {
			no("message_not_in_streaming_state")
			return
		}
		m.Text += f.Get("markdown_text")
		m.Streaming = method == "chat.appendStream"
		posted(m)
	case "agents.sessions.setStatus", "agents.sessions.rename", "views.open":
		say(map[string]any{"ok": true})
	default:
		no("unknown_method")
	}
}

// read is what a reader sees of the blocks of a message, and its buttons.
func read(text, blocks string) (seen string, buttons []Button) {
	var list []struct {
		Type string `json:"type"`
		Text *struct {
			Text string `json:"text"`
		} `json:"text"`
		Elements []struct {
			Type string          `json:"type"`
			Text json.RawMessage `json:"text"`
			ID   string          `json:"action_id"`
			URL  string          `json:"url"`
			Val  string          `json:"value"`
			Only []string        `json:"visible_to_user_ids"`
			Conf json.RawMessage `json:"confirm"`
		} `json:"elements"`
		Details struct { // of a task_card
			Elements []struct {
				Elements []struct {
					Text string `json:"text"`
				} `json:"elements"`
			} `json:"elements"`
		} `json:"details"`
	}
	if json.Unmarshal([]byte(blocks), &list) != nil || len(list) == 0 {
		return html.UnescapeString(text), nil
	}
	for _, b := range list {
		if b.Text != nil {
			seen += html.UnescapeString(b.Text.Text) + "\n"
		}
		for _, section := range b.Details.Elements {
			for _, e := range section.Elements {
				seen += e.Text + "\n"
			}
		}
		for _, e := range b.Elements {
			if e.Type != "button" {
				var words string
				_ = json.Unmarshal(e.Text, &words)
				seen += html.UnescapeString(words) + "\n"
				continue
			}
			var label struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(e.Text, &label)
			buttons = append(buttons, Button{ID: e.ID, Value: e.Val, Label: label.Text, URL: e.URL, Only: e.Only, Confirm: len(e.Conf) > 0})
		}
	}
	return seen, buttons
}

// Cassette is a file of exchanges.
type Cassette struct {
	Steps []Step `json:"steps"`
}

// Step is an envelope that Slack sends, and then the calls that follow.
type Step struct {
	Says    string          `json:"says"` // what happens, for a reader
	Kind    string          `json:"kind"`
	ID      string          `json:"id"`
	Payload json.RawMessage `json:"payload"`
	Calls   []Want          `json:"calls"`
}

// Want is a call as a cassette holds it: each field has to be in the call, whole or, behind a "~", as a
// part.
type Want struct {
	Method string            `json:"method"`
	With   map[string]string `json:"with"`
}

// Load reads a cassette.
func Load(t testing.TB, path string) (c Cassette) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err == nil {
		d := json.NewDecoder(strings.NewReader(string(raw)))
		d.DisallowUnknownFields()
		err = d.Decode(&c)
	}
	if err != nil || len(c.Steps) == 0 {
		t.Fatalf("the cassette %s: %v, with %d steps", path, err, len(c.Steps))
	}
	return c
}

// Replay sends each step, has settle run what waits, and fails the test unless the calls are those of the
// step, each in its place.
func (s *Slack) Replay(c Cassette, settle func()) {
	s.t.Helper()
	for _, step := range c.Steps {
		if step.Kind != "" && !s.Send(step.Kind, step.ID, step.Payload, 3*time.Second) {
			s.t.Fatalf("%s: the envelope is not acknowledged within three seconds", step.Says)
		}
		settle()
		got := s.Calls()
		for i := range max(len(got), len(step.Calls)) {
			switch {
			case i >= len(got):
				s.t.Fatalf("%s: the call %d is missing: %+v", step.Says, i, step.Calls[i])
			case i >= len(step.Calls):
				s.t.Fatalf("%s: a call more than the cassette has: %+v", step.Says, got[i])
			}
			if why := step.Calls[i].fits(got[i]); why != "" {
				s.t.Fatalf("%s: the call %d is %+v: %s", step.Says, i, got[i], why)
			}
		}
	}
}

func (w Want) fits(c Call) string {
	if w.Method != c.Method {
		return "want " + w.Method
	}
	for _, k := range slices.Sorted(maps.Keys(w.With)) {
		want, part := strings.CutPrefix(w.With[k], "~")
		if have := c.With[k]; part && !strings.Contains(have, want) || !part && have != want {
			return fmt.Sprintf("%s is %q, want %q", k, have, w.With[k])
		}
	}
	return ""
}
