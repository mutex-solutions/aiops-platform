// SPDX-License-Identifier: Apache-2.0

package chatsurfaceslack_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/slackreplay"
	chatsurfaceslack "github.com/mutex-solutions/aiops-platform/plugins/chat-surface-slack"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// running is a process whose installation globex shares, with what the tests call.
type running struct {
	*site
	rec     *fake.Fake
	surface chatsurfaces.Surface
	links   chatsurfaces.Links
	n       int
}

func runs(t *testing.T, change map[string]any) *running {
	t.Helper()
	r := &running{site: newSite(t)}
	r.rec = dispatched(r.site, change)
	r.shares()
	r.surface, r.links, _ = r.rec.Surface(chatsurfaceslack.Name)
	return r
}

func (r *running) as(tenant string) context.Context { return tenantsfake.As(r.Context(), tenant) }

func at(channel, thread string) chatsurfaces.Place {
	return chatsurfaces.Place{Installation: slackreplay.Installation, Channel: channel, Thread: thread}
}

func (r *running) sends(kind string, payload any) bool {
	r.Helper()
	r.n++
	return r.slack.Send(kind, fmt.Sprint("e-", r.n), payload, 2*time.Second)
}

// asks sends a mention, or a direct message for a channel of one person.
func (r *running) asks(id, channel, user, text string, more map[string]any) bool {
	r.Helper()
	ev := map[string]any{"type": "app_mention", "channel": channel, "ts": "1760000002.000100", "user": user, "text": text}
	if strings.HasPrefix(channel, "D") {
		ev["type"], ev["channel_type"] = "message", "im"
	}
	for k, v := range more {
		ev[k] = v
	}
	p := slackreplay.Event(id, ev)
	if ev["shared"] == true {
		p["is_ext_shared_channel"] = true
	}
	return r.sends("events_api", p)
}

func methods(calls []slackreplay.Call) (out []string) {
	for _, c := range calls {
		out = append(out, c.Method)
	}
	return out
}

func (r *running) called(want ...string) []slackreplay.Call {
	r.Helper()
	got := r.slack.Calls()
	if !slices.Equal(methods(got), want) {
		r.Fatalf("the calls are %v, want %v", methods(got), want)
	}
	return got
}

func (r *running) posts(tenant string, m *chatsurfaces.OutboundMessage) *chatsurfaces.MessageRef {
	r.Helper()
	ref, err := r.surface.Post(r.as(tenant), m)
	if err != nil {
		r.Fatalf("Post = %v", err)
	}
	return ref
}

func note(channel, thread, text string) *chatsurfaces.OutboundMessage {
	return &chatsurfaces.OutboundMessage{Key: "k", At: at(channel, thread), Look: chatsurfaces.Notice, Text: text}
}

func TestConfig(t *testing.T) {
	good := map[string]any{"appToken": slackreplay.AppToken, "botToken": slackreplay.BotToken}
	for what, change := range map[string]map[string]any{
		"":                    nil,
		"no app token":        {"appToken": ""},
		"a bot as the app":    {"appToken": "xoxb-1-secret"},
		"no bot token":        {"botToken": ""},
		"a person as the bot": {"botToken": "xoxp-1-secret"},
		"the hosted mode":     {"mode": "events"},
		"an unknown mode":     {"mode": "carrier"},
		"the platform":        {"tenant": tenants.Platform},
		"http":                {"url": "http://slack.example"},
		"a pace of nothing":   {"pace": "0s"},
		"a name of a channel": {"channels": []any{map[string]any{"id": "#alarms", "pillar": "incident"}}},
		"a channel twice":     {"channels": []any{map[string]any{"id": "C012", "pillar": "incident"}, map[string]any{"id": "C012", "pillar": "change"}}},
		"no pillar":           {"channels": []any{map[string]any{"id": "C012"}}},
	} {
		cfg := map[string]any{}
		for _, m := range []map[string]any{good, change} {
			for k, v := range m {
				cfg[k] = v
			}
		}
		_, err := chatsurfaceslack.Plugin.Decode(cfg)
		if (err == nil) != (what == "") || err != nil && strings.Contains(err.Error(), "secret") && !strings.Contains(err.Error(), "the secret that") {
			t.Errorf("a config with %q: %v", what, err)
		}
	}
}

// The token is in the database under the key of the platform alone, an installation keeps its owner over a
// restart, and a channel that leaves the config is bound no more.
func TestTheInstallation(t *testing.T) {
	r := runs(t, nil)
	r.exec("acme", `UPDATE chat_surface_slack.installation SET updated_at = '2020-01-01'`)
	kept := func() string {
		return r.column("acme", `SELECT owner_tenant_id || ' ' || app_id || ' ' || team_id || ' ' || bot_user_id || ' ' || default_pillar FROM chat_surface_slack.installation`)
	}
	want := "acme " + slackreplay.App + " " + slackreplay.Team + " " + slackreplay.Bot + " incident"
	if got := kept(); got != want {
		t.Errorf("the installation is %q, want %q", got, want)
	}
	for _, table := range []string{"installation", "installation_grant", "channel_binding"} {
		if all := r.column("acme", `SELECT t::text FROM chat_surface_slack.`+table+` t`); strings.Contains(all, "xoxb") || strings.Contains(all, fmt.Sprintf("%x", "xoxb")) {
			t.Errorf("the table %s holds a token: %s", table, all)
		}
	}
	r.ends()
	dispatched(r.site, map[string]any{"channels": []any{map[string]any{"id": "C0OTHER", "pillar": "change"}}})
	r.until("the channels of the new config", func() bool {
		return r.column("acme", `SELECT channel_id || ' ' || default_pillar FROM chat_surface_slack.channel_binding`) == "C0OTHER change"
	})
	if kept() != want || r.column("globex", `SELECT count(*)::text FROM chat_surface_slack.channel_binding`) != "2" {
		t.Error("a restart changed the installation or what another tenant bound")
	}
	r.ends()
	dispatched(r.site, nil)
	r.ends()
	// An owner stays: a row that names another one receives nothing.
	before := r.slack.Opened()
	r.starts(map[string]any{"tenant": "globex"})
	_, p := fake.New()
	kerneltest.Mount(r.root, p)
	time.Sleep(200 * time.Millisecond)
	if kept() != want || r.slack.Opened() != before {
		t.Error("another tenant took the installation")
	}
}

// Slack closes a connection every few hours, and an envelope that nobody acknowledged comes again.
func TestTheConnectionComesBack(t *testing.T) {
	r := runs(t, nil)
	before := r.slack.Opened()
	r.slack.Drop()
	r.until("a new connection", func() bool { return r.slack.Opened() > before && r.slack.Connected() })
	if !r.asks("Ev1", ofAcme, "UALICE", "<@U0BOT> why?", nil) || len(r.rec.Taken()) != 1 {
		t.Errorf("after a new connection %+v is taken", r.rec.Taken())
	}
}

// Whose an envelope is.
func TestWhoseItIs(t *testing.T) {
	r := runs(t, map[string]any{"channels": []any{map[string]any{"id": acmeAlarm, "pillar": "incident"}, map[string]any{"id": "C0OPEN", "pillar": "incident", "allowExternal": true}}})
	ask := func(id, channel, user string, more map[string]any) (tenant string, in chatsurfaces.InboundEnvelope) {
		t.Helper()
		before := len(r.rec.Taken())
		if !r.asks(id, channel, user, "<@U0BOT> why is it &lt;slow&gt;?", more) {
			t.Fatalf("%s is not acknowledged", id)
		}
		got := r.rec.Taken()
		if len(got) == before {
			return "", in
		}
		return got[before].Tenant, got[before].Envelope
	}
	shared := map[string]any{"shared": true}
	for _, c := range []struct {
		id, channel string
		more        map[string]any
		tenant      string
	}{
		{"bound", ofGlobex, nil, "globex"}, {"unbound", ofAcme, nil, "acme"}, {"direct", "D0ALICE", nil, "acme"},
		{"shared", ofAcme, shared, ""}, {"shared-and-closed", acmeAlarm, shared, ""}, {"shared-and-open", "C0OPEN", shared, "acme"},
		{"of-a-bot", ofAcme, map[string]any{"bot_id": "B1"}, ""}, {"an-edit", "D0ALICE", map[string]any{"subtype": "message_changed"}, ""}, {"of-its-own", "D0ALICE", map[string]any{"user": slackreplay.Bot}, ""},
	} {
		if tenant, in := ask(c.id, c.channel, "UALICE", c.more); tenant != c.tenant || tenant != "" && in.Text != "why is it <slow>?" {
			t.Errorf("%s: an envelope for %q: %+v, want %q", c.id, tenant, in, c.tenant)
		}
	}
	if _, in := ask("outside", "C0OPEN", "USTRANGE", map[string]any{"shared": true, "user_team": "T0OTHER"}); !in.Person.External {
		t.Errorf("a person of another organisation arrives as %+v", in)
	}
	// Alice chooses globex for her direct messages, and nobody else's change.
	if err := r.links.SetLink(r.as("acme"), slackreplay.Installation, "UALICE", chatsurfaces.Link{Issuer: "idp", Subject: "alice"}); err != nil {
		t.Fatal(err)
	}
	x, _ := r.rec.Command("tenant")
	choose := func(text string) string {
		t.Helper()
		reply, err := x.Run(r.as("acme"), &chatsurfaces.Invocation{At: at("D0ALICE", ""), Person: chatsurfaces.Person{ID: "UALICE"}, By: identitiesfake.Caller("acme", "alice", false), Text: text})
		if no := (*chatsurfaces.Refusal)(nil); errors.As(err, &no) {
			return no.Text
		} else if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(reply.Message.Only, []string{"UALICE"}) {
			t.Errorf("everybody sees %q", reply.Message.Text)
		}
		return reply.Message.Text
	}
	if got := choose(""); !strings.Contains(got, "acme") {
		t.Errorf("the choice of nobody is %q", got)
	}
	if got := choose("initech"); !strings.Contains(got, "no such tenant") {
		t.Errorf("a tenant without the installation is %q", got)
	}
	choose("globex")
	if a, _ := ask("chosen", "D0ALICE", "UALICE", nil); a != "globex" {
		t.Errorf("a direct message is for %q, want globex", a)
	}
	if b, _ := ask("of-bob", "D0BOB", "UBOB", nil); b != "acme" {
		t.Errorf("the direct message of another person is for %q", b)
	}
	r.exec("acme", `UPDATE chat_surface_slack.installation_grant SET status = 'revoked'`)
	if a, _ := ask("after-the-grant", "D0ALICE", "UALICE", nil); a != "acme" {
		t.Errorf("with its grant revoked globex has a direct message: %q", a)
	}
	if a, _ := ask("after-the-grant-2", ofGlobex, "UALICE", nil); a != "" { // it is still the channel of globex
		t.Errorf("with the grant of globex revoked its channel is of %q, want nobody", a)
	}
}

// What a person types and clicks beside a question.
func TestWordsAndClicks(t *testing.T) {
	r := runs(t, nil)
	last := func() chatsurfaces.InboundEnvelope {
		t.Helper()
		all := r.rec.Taken()
		if len(all) == 0 {
			t.Fatal("nothing is taken")
		}
		return all[len(all)-1].Envelope
	}
	slash := func(text string) chatsurfaces.InboundEnvelope {
		t.Helper()
		if !r.sends("slash_commands", map[string]any{"command": "/aiops", "api_app_id": slackreplay.App, "team_id": slackreplay.Team, "user_id": "UALICE", "channel_id": ofAcme, "text": text, "is_enterprise_install": "false",
			"response_url": r.slack.Back(ofAcme, "UALICE")}) {
			t.Fatal("not acknowledged")
		}
		return last()
	}
	if in := slash("  Incident   why now "); in.Verb != "incident" || in.Text != "why now" || in.At.Back == "" {
		t.Errorf("a command arrives as %+v", in)
	}
	if in := slash(""); in.Verb != "help" {
		t.Errorf("a command with nothing behind it arrives as %+v", in)
	}
	r.asks("Ev-empty", ofAcme, "UALICE", "<@U0BOT>", nil)
	if in := last(); in.Kind != chatsurfaces.Typed || in.Verb != "help" {
		t.Errorf("a mention with nothing behind it arrives as %+v", in)
	}
	r.asks("Ev-no-pillar", ofAcme, "UALICE", "<@U0BOT> billing is slow", nil)
	if in := last(); in.Pillar != "" || in.Text != "billing is slow" || in.At.Thread != "1760000002.000100" {
		t.Errorf("a question of no pillar arrives as %+v", in)
	}

	// A step that asks for something first shows its form at once, and comes back with what was typed.
	r.slack.Calls()
	m := note(ofAcme, "", "scale it")
	m.Actions = []chatsurfaces.Action{{Verb: "request", Ref: "scale|workload:a/b/c/d", Label: "Scale", Form: []chatsurfaces.Input{{Name: "replicas", Label: "Replicas"}, {Name: "why", Label: "Reason", Optional: true}}}, {URL: "https://aiops.example.com/slack/link?t=1", Label: "Sign in"}}
	r.posts("acme", m)
	r.called("chat.postMessage")
	shown := r.slack.Messages()[0]
	taken := len(r.rec.Taken())
	if !r.sends("interactive", slackreplay.Click("UALICE", "17.1", shown, shown.Buttons[0])) || len(r.rec.Taken()) != taken {
		t.Error("the click that opens a form is not acknowledged, or is taken for the step")
	}
	open := r.called("views.open")[0]
	var view struct {
		Note   string `json:"private_metadata"`
		Blocks []struct {
			ID       string `json:"block_id"`
			Optional bool   `json:"optional"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(open.With["view"]), &view); err != nil || open.With["trigger_id"] != "trigger-17.1" || len(view.Blocks) != 2 || view.Blocks[0].ID != "replicas" || view.Blocks[0].Optional || !view.Blocks[1].Optional {
		t.Errorf("the form is %+v, %v", open, err)
	}
	form := map[string]any{"type": "view_submission", "api_app_id": slackreplay.App, "team": map[string]any{"id": slackreplay.Team}, "user": map[string]any{"id": "UALICE", "team_id": slackreplay.Team},
		"view": map[string]any{"id": "V1", "private_metadata": view.Note, "state": map[string]any{"values": map[string]any{"replicas": map[string]any{"replicas": map[string]any{"value": "3"}}, "why": map[string]any{"why": map[string]any{"value": nil}}}}}}
	r.sends("interactive", form)
	in := last()
	if in.Kind != chatsurfaces.Click || in.Verb != "request" || in.Ref != "scale|workload:a/b/c/d" || in.Text != `{"replicas":"3","why":""}` || in.At.Thread != shown.TS || in.Message.ID != shown.TS {
		t.Errorf("a form that was sent arrives as %+v", in)
	}
	form["team"] = map[string]any{"id": "T0OTHER"} // of another installation than its note
	taken = len(r.rec.Taken())
	if r.sends("interactive", form); len(r.rec.Taken()) != taken {
		t.Error("the form of one installation is taken from another one")
	}
	if !r.sends("interactive", slackreplay.Click("UALICE", "18.1", shown, shown.Buttons[1])) || len(r.rec.Taken()) != taken {
		t.Error("a click that opens an address is taken for a step")
	}
}

// The answer of an agent is a stream, or several where it is long. Where the workspace has none it is one
// message that is edited, and a stream that an attempt left open is closed.
func TestAnswer(t *testing.T) {
	r := runs(t, nil)
	r.slack.Calls()
	answer := func(text string) *chatsurfaces.OutboundMessage {
		return &chatsurfaces.OutboundMessage{Key: "a", At: at(ofAcme, "17.5"), Look: chatsurfaces.Answer, Pillar: "incident", To: "UALICE", Text: text, Fields: []chatsurfaces.Field{{Name: "run", Value: "run-1"}}}
	}
	ref := r.posts("acme", answer("because <!channel> of a rollout"))
	start := r.called("chat.startStream", "chat.stopStream")[0]
	m := r.slack.Messages()[0]
	if start.With["thread_ts"] != "17.5" || start.With["recipient_user_id"] != "UALICE" || start.With["recipient_team_id"] != slackreplay.Team || m.TS != ref.ID || m.Streaming || m.As != "AIOps incident" ||
		!strings.Contains(m.Text, "[incident]") || !strings.Contains(m.Text, "run: run-1") || strings.Contains(m.Text, "<!channel>") {
		t.Errorf("the answer is %+v, by %+v", m, start)
	}
	// What comes up on the way is a task that is done, in a message of its own.
	r.posts("acme", &chatsurfaces.OutboundMessage{Key: "f", At: at(ofAcme, "17.5"), Look: chatsurfaces.Finding, Pillar: "incident", To: "UALICE", Text: "the pods restart <!here>\nsince noon"})
	found, blocks := r.slack.Messages()[1], r.called("chat.postMessage")[0].With["blocks"]
	if found.Thread != "17.5" || found.Text != "the pods restart <!here>\nsince noon\n" || !strings.Contains(blocks, `"type":"task_card"`) || !strings.Contains(blocks, `"title":"the pods restart`) || !strings.Contains(blocks, `"status":"complete"`) || strings.Contains(blocks, "mrkdwn") {
		t.Errorf("a finding is %+v, by %s", found, blocks)
	}
	long := strings.Repeat("one line of an answer that is long\n", 800) // 28000 characters
	r.posts("acme", answer(long))
	var whole string
	for _, m := range r.slack.Messages()[2:] {
		if len([]rune(m.Text)) > 12000 || m.Streaming {
			t.Errorf("a stream of %d characters, open: %v", len([]rune(m.Text)), m.Streaming)
		}
		whole += m.Text
	}
	if strings.Count(whole, "one line of an answer") != 800 || len(r.slack.Messages()) != 5 {
		t.Errorf("the long answer has %d lines in %d messages", strings.Count(whole, "one line of an answer"), len(r.slack.Messages())-2)
	}
	r.slack.Calls()

	r.slack.Fails("chat.appendStream", "internal_error")
	if _, err := r.surface.Post(r.as("acme"), answer(long)); err == nil {
		t.Error("a stream that breaks is an answer")
	}
	r.slack.Calls()
	r.posts("acme", answer("short"))
	r.called("chat.stopStream", "chat.startStream", "chat.stopStream")
	for _, m := range r.slack.Messages() {
		if m.Streaming {
			t.Errorf("a stream is left open: %.40q", m.Text)
		}
	}

	r.slack.Fails("chat.startStream", "feature_disabled")
	n := len(r.slack.Messages())
	ref = r.posts("acme", answer(strings.Repeat("word ", 1000)))
	r.called("chat.startStream", "chat.postMessage", "chat.update")
	if all := r.slack.Messages(); len(all) != n+1 || all[n].TS != ref.ID || strings.Count(all[n].Text, "word") != 1000 || !strings.Contains(all[n].Text, "run-1") {
		t.Errorf("with no stream the answer is %+v", all[n:])
	}
}

// One message a second for each channel, and Slack is left alone when it says so.
func TestPace(t *testing.T) {
	r := runs(t, map[string]any{"pace": "1m"})
	r.posts("acme", note(ofAcme, "", "one"))
	r.posts("acme", note(acmeAlarm, "", "another channel"))
	var later *chatsurfaces.Later
	if _, err := r.surface.Post(r.as("acme"), note(ofAcme, "", "two")); !errors.As(err, &later) || later.After != time.Minute {
		t.Errorf("the second message in a minute: %v", err)
	}
	r.clock.Advance(time.Minute)
	r.slack.Fails("chat.postMessage", "429")
	if _, err := r.surface.Post(r.as("acme"), note(ofAcme, "", "two")); !errors.As(err, &later) || later.After != 30*time.Second {
		t.Errorf("a message that Slack puts off: %v", err)
	}
	r.slack.Calls()
	if _, err := r.surface.Post(r.as("acme"), note(ofAcme, "", "two")); !errors.As(err, &later) || len(r.slack.Calls()) != 0 {
		t.Errorf("Slack is asked again before its time: %v", err)
	}
	r.clock.Advance(30 * time.Second)
	r.posts("acme", note(ofAcme, "", "two"))
}

// Where a message goes that names no channel, or one that the app is not in.
func TestPlaces(t *testing.T) {
	r := runs(t, nil)
	r.slack.Calls()
	page := &chatsurfaces.OutboundMessage{Key: "p", Look: chatsurfaces.Notice, Pillar: "incident", Only: []string{"UALICE"}, Text: "wake up"}
	if ref := r.posts("globex", page); ref.At.Channel != "DALICE" {
		t.Errorf("a message to one person stands at %+v", ref)
	}
	r.called("conversations.open", "chat.postMessage")
	if _, err := r.surface.Post(r.as("initech"), page); !errors.Is(err, chatsurfaces.ErrNoPlace) {
		t.Errorf("a page of a tenant with no workspace: %v", err)
	}
	for what, m := range map[string]*chatsurfaces.OutboundMessage{"to a channel": note(ofAcme, "", "x"), "to the thread of another tenant": note(ofGlobex, "1.1", "x")} {
		if ref, err := r.surface.Post(r.as("initech"), m); err == nil || ref != nil {
			t.Errorf("a tenant with no grant posts %s: %+v", what, ref)
		}
	}
	r.called()

	// A command works in a channel that the app is not in: its answer goes by the way back.
	r.slack.Fails("chat.postEphemeral", "not_in_channel")
	m := note("C0FAR", "", "here is help")
	m.Only, m.At.Back = []string{"UALICE"}, r.slack.Back("C0FAR", "UALICE")
	if ref := r.posts("acme", m); ref.At.Back != "" {
		t.Errorf("the way back is kept in %+v", ref)
	}
	r.called("chat.postEphemeral", "response_url")
	all := r.slack.Messages()
	if got := all[len(all)-1]; got.Only != "UALICE" || !strings.Contains(got.Text, "here is help") {
		t.Errorf("the answer is %+v", got)
	}
	r.slack.Fails("chat.postMessage", "not_in_channel")
	if _, err := r.surface.Post(r.as("acme"), note("C0FAR", "", "x")); err == nil || strings.Contains(err.Error(), "http") {
		t.Errorf("a message to a channel that the app is not in: %v", err)
	}
}

// The step that decides is shown to who may decide, and not to who asked.
func TestWhoSeesAStep(t *testing.T) {
	r := runs(t, nil)
	for user, subject := range map[string]string{"UALICE": "alice", "UBOB": "bob", "UCAROL": "carol", "UDAVE": "dave"} {
		if err := r.links.SetLink(r.as("acme"), slackreplay.Installation, user, chatsurfaces.Link{Issuer: "idp", Subject: subject, Verified: subject != "dave"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{"alice", "bob", "dave"} {
		r.tenants.Bind("acme", "idp#"+s, tenants.Approver)
	}
	r.tenants.Bind("acme", "idp#carol", tenants.Viewer)
	m := note(ofAcme, "", "approve this?")
	m.Actions = []chatsurfaces.Action{{Verb: "approve", Ref: "t1.nonce", Label: "Approve", Confirm: true, Permission: tenants.ApprovalsDecide, Except: "idp#bob"}}
	ref := r.posts("acme", m)
	b := r.slack.Messages()[0].Buttons[0]
	if !slices.Equal(b.Only, []string{"UALICE"}) || !b.Confirm || b.Value != "t1.nonce" || strings.Contains(b.ID+b.Label, "t1") {
		t.Errorf("the button is %+v; want it for alice alone", b)
	}
	m.Actions = nil
	if err := r.surface.UpdateMessage(r.as("acme"), ref, m); err != nil || len(r.slack.Messages()[0].Buttons) != 0 {
		t.Errorf("an update leaves %+v, %v", r.slack.Messages()[0], err)
	}
}

// An unverified link of a person does not replace one that a sign-in verified.
func TestAnUnverifiedLinkKeepsAVerifiedOne(t *testing.T) {
	r := runs(t, nil)
	id, user := slackreplay.Installation, "UALICE"
	first := chatsurfaces.Link{Issuer: "idp", Subject: "alice"}
	proved := chatsurfaces.Link{Issuer: "idp", Subject: "alice", Verified: true}
	if err := r.links.SetLink(r.as("acme"), id, user, first); err != nil {
		t.Fatal(err)
	}
	if err := r.links.SetLink(r.as("acme"), id, user, proved); err != nil {
		t.Fatalf("a sign-in in place of an unverified link: %v", err)
	}
	if err := r.links.SetLink(r.as("acme"), id, user, first); !errors.Is(err, chatsurfaces.ErrLinked) {
		t.Errorf("an unverified link in place of a verified one = %v, want ErrLinked", err)
	}
	if got, err := r.links.Link(r.as("acme"), id, user); err != nil || *got != proved {
		t.Errorf("the link is %+v, %v; want the verified one %+v", got, err, proved)
	}
	again := chatsurfaces.Link{Issuer: "idp", Subject: "alice2", Verified: true}
	if err := r.links.SetLink(r.as("acme"), id, user, again); err != nil {
		t.Errorf("a sign-in in place of a verified link: %v", err)
	}
	if got, err := r.links.Link(r.as("acme"), id, user); err != nil || *got != again {
		t.Errorf("after a sign-in the link is %+v, %v; want %+v", got, err, again)
	}
}

func TestALinkByAddressWaitsForASignIn(t *testing.T) {
	r := runs(t, nil)
	id, user := slackreplay.Installation, "UALICE"
	as := r.as("acme")
	linked := make(chan error, 1)
	err := r.driver.InTx(as, func(tx sql.Tx) error {
		return r.driver.As(tx, func(ctx context.Context) error {
			q := r.driver.Pgx(tx)
			if _, err := q.Exec(ctx, `UPDATE chat_surface_slack.installation SET owner_tenant_id = owner_tenant_id WHERE installation_id = $1`, id); err != nil {
				return err
			}
			if _, err := q.Exec(ctx, `INSERT INTO chat_surface_slack.user_link VALUES ($1, $2, 'idp#alice', 'oidc', true, '', '', now())`, id, user); err != nil {
				return err
			}
			go func() { linked <- r.links.SetLink(as, id, user, chatsurfaces.Link{Issuer: "idp", Subject: "alice"}) }()
			// Commit only once the other writer is waiting on this transaction.
			r.until("the link by address to wait for the sign-in", func() bool {
				var waits bool
				if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_locks WHERE NOT granted AND transactionid = pg_current_xact_id()::xid)`).Scan(&waits); err != nil {
					t.Fatal(err)
				}
				return waits
			})
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-linked; !errors.Is(err, chatsurfaces.ErrLinked) {
		t.Errorf("the link by address = %v, want ErrLinked", err)
	}
	want := chatsurfaces.Link{Issuer: "idp", Subject: "alice", Verified: true}
	if got, err := r.links.Link(as, id, user); err != nil || got == nil || *got != want {
		t.Errorf("after the sign-in the link is %+v, %v; want %+v", got, err, want)
	}
}

// Who has an address in Slack: a member of the workspace, and no bot, stranger or person who left.
func TestMail(t *testing.T) {
	r := runs(t, nil)
	r.slack.Knows("UALICE", slackreplay.User{Mail: "alice@example.com"})
	r.slack.Knows("UBOT", slackreplay.User{Mail: "bot@example.com", Bot: true})
	r.slack.Knows("USTRANGE", slackreplay.User{Mail: "eve@example.com", Stranger: true})
	r.slack.Knows("UOTHER", slackreplay.User{Mail: "eve@example.com", Team: "T0OTHER"})
	for user, want := range map[string]string{"UALICE": "alice@example.com", "UBOT": "", "USTRANGE": "", "UOTHER": "", "UNOBODY": ""} {
		if got, err := r.links.Mail(r.as("acme"), slackreplay.Installation, user); err != nil || got != want {
			t.Errorf("the address of %s is %q, %v; want %q", user, got, err, want)
		}
	}
	if _, err := r.links.Mail(r.as("initech"), slackreplay.Installation, "UALICE"); err == nil {
		t.Error("a tenant with no grant reads an address")
	}
}

// Slack hears of each change of a conversation once, and of one that goes on before it gives it up.
func TestSession(t *testing.T) {
	r := runs(t, nil)
	r.slack.Calls()
	set := func(th chatsurfaces.Thread) {
		t.Helper()
		if err := r.surface.SetSession(r.as("acme"), at(ofAcme, "17.5"), "UALICE", th); err != nil {
			t.Fatal(err)
		}
	}
	set(chatsurfaces.Thread{Pillar: "incident", Subject: "incident:i-1"}) // a notice makes the thread, and nobody works there
	r.called()
	set(chatsurfaces.Thread{State: chatsurfaces.Processing, Pillar: "incident", Title: "why is billing slow"})
	calls := r.called("agents.sessions.setStatus", "agents.sessions.rename")
	if w := calls[0].With; w["status"] != "processing" || w["channel_id"] != ofAcme || w["thread_ts"] != "17.5" || calls[1].With["title"] != "[incident] why is billing slow" {
		t.Errorf("the conversation is shown by %+v", calls)
	}
	set(chatsurfaces.Thread{State: chatsurfaces.Processing})
	r.called()
	r.clock.Advance(46 * time.Minute)
	set(chatsurfaces.Thread{State: chatsurfaces.Processing})
	r.called("agents.sessions.setStatus")
	set(chatsurfaces.Thread{State: chatsurfaces.Active, Run: "run-1"})
	r.called("agents.sessions.setStatus")
	r.slack.Fails("agents.sessions.setStatus", "feature_disabled")
	set(chatsurfaces.Thread{State: chatsurfaces.Processing, Title: "and now"}) // a person may have named it by now
	r.called("agents.sessions.setStatus")
	if s, err := r.surface.Session(r.as("acme"), at(ofAcme, "17.5"), "UALICE"); err != nil || s.Subject != "incident:i-1" || s.Run != "run-1" || s.Installation != "incident" {
		t.Errorf("the session is %+v, %v", s, err)
	}
	if s, err := r.surface.Session(r.as("globex"), at(ofGlobex, ""), "UALICE"); err != nil || s.Channel != "change" {
		t.Errorf("the session of a bound channel is %+v, %v", s, err)
	}
	// The last pillar of a person counts in direct messages alone.
	if err := r.links.SetLink(r.as("acme"), slackreplay.Installation, "UALICE", chatsurfaces.Link{Issuer: "idp", Subject: "alice"}); err != nil {
		t.Fatal(err)
	}
	if err := r.surface.SetSession(r.as("acme"), at("D0ALICE", "1.1"), "UALICE", chatsurfaces.Thread{Pillar: "change"}); err != nil {
		t.Fatal(err)
	}
	for channel, want := range map[string]string{"D0ALICE": "change", ofAcme: ""} {
		if s, err := r.surface.Session(r.as("acme"), at(channel, "9.9"), "UALICE"); err != nil || s.Last != want {
			t.Errorf("the last pillar in %s is %+v, %v; want %q", channel, s, err, want)
		}
	}
}

// The log has who did what and no word of a person.
func TestLog(t *testing.T) {
	r := runs(t, nil)
	for _, o := range []chatsurfaces.Outcome{chatsurfaces.Failed, chatsurfaces.Done} {
		if err := r.surface.Record(r.as("acme"), &chatsurfaces.Interaction{Key: "t1:17.1", Kind: chatsurfaces.Click, At: at(ofAcme, "1.1"), Person: "UALICE", Subject: "idp#alice", Verb: "approve", Ref: "t1.the-nonce", Outcome: o, Received: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	got := r.column("acme", `SELECT tenant_id || ' ' || envelope_key || ' ' || kind || ' ' || slack_user_id || ' ' || platform_user_id || ' ' || approval_id || ' ' || verdict || ' ' || outcome FROM chat_surface_slack.interaction_log`)
	if got != "acme t1:17.1 click UALICE idp#alice t1 approve done" {
		t.Errorf("the log has %q", got)
	}
}

// An app that is removed from its workspace has no token here, and nothing comes or goes.
func TestTheAppIsRemoved(t *testing.T) {
	r := runs(t, nil)
	if !r.sends("events_api", slackreplay.Event("Ev-person", map[string]any{"type": "tokens_revoked", "tokens": map[string]any{"oauth": []string{"UALICE"}, "bot": []string{"U0OTHERBOT"}}})) {
		t.Fatal("not acknowledged")
	}
	r.posts("acme", note(ofAcme, "", "still there"))
	if !r.sends("events_api", slackreplay.Event("Ev-gone", map[string]any{"type": "app_uninstalled"})) {
		t.Fatal("not acknowledged")
	}
	if got := r.column("acme", `SELECT length(bot_token)::text || ' ' || (revoked_at IS NOT NULL)::text FROM chat_surface_slack.installation`); got != "0 true" {
		t.Errorf("the installation has %q, want no token and an end", got)
	}
	for _, tenant := range []string{"acme", "globex"} {
		if _, err := r.surface.Post(r.as(tenant), note(ofAcme, "", "x")); err == nil {
			t.Errorf("%s posts by an app that is gone", tenant)
		}
	}
	if !r.asks("Ev-late", ofAcme, "UALICE", "<@U0BOT> why?", nil) || len(r.rec.Taken()) != 0 {
		t.Error("an envelope of an app that is gone is taken, or comes again")
	}
	r.ends()
	dispatched(r.site, nil) // it is installed again
	if got := r.column("acme", `SELECT (revoked_at IS NULL)::text FROM chat_surface_slack.installation`); got != "true" {
		t.Errorf("after a new installation: %q", got)
	}
}

// A token that Slack does not take fails the row, which says so and holds no token in its words.
func TestATokenThatIsRefused(t *testing.T) {
	s := newSite(t)
	s.starts(map[string]any{"botToken": "xoxb-of-nobody"})
	_, p := fake.New()
	kerneltest.Mount(s.root, p)
	s.until("the end of the row", func() bool { st, _ := s.row.State(t.Context()); return st == kernel.Failed })
	if err := s.row.Await(t.Context()); err == nil || !strings.Contains(err.Error(), "does not take the token") || strings.Contains(err.Error(), "xoxb-of-nobody") {
		t.Errorf("the row fails with %v", err)
	}
}
