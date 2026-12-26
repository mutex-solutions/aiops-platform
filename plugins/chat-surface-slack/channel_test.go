// SPDX-License-Identifier: Apache-2.0

package chatsurfaceslack_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/slackreplay"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
)

// A command, a click and a form come from a channel as a mention does: Slack does not say with them that the
// channel is shared with another organisation, so the row asks. Where Slack cannot say, the person alone
// hears why nothing happens.
func TestWhatIsTypedAndClickedInASharedChannel(t *testing.T) {
	r := runs(t, map[string]any{"channels": []any{map[string]any{"id": acmeAlarm, "pillar": "incident"}, map[string]any{"id": "C0OPEN", "pillar": "incident", "allowExternal": true}}})
	n := 0
	sends := map[string]func(channel string) bool{
		"a command": func(channel string) bool {
			return r.sends("slash_commands", map[string]any{"command": "/aiops", "api_app_id": slackreplay.App, "team_id": slackreplay.Team, "user_id": "UALICE", "channel_id": channel, "text": "ask why?", "is_enterprise_install": "false",
				"response_url": r.slack.Back(channel, "UALICE")})
		},
		"a click": func(channel string) bool {
			n++
			return r.sends("interactive", slackreplay.Click("UALICE", fmt.Sprint("17.", n), slackreplay.Message{Channel: channel, TS: "1.1"}, slackreplay.Button{ID: "investigate#0", Value: "i-1"}))
		},
		"a form": func(channel string) bool {
			n++
			note, err := json.Marshal(map[string]string{"v": "request", "r": "scale|x", "i": slackreplay.Installation, "c": channel, "t": "1.1", "m": "1.1"})
			if err != nil {
				t.Fatal(err)
			}
			return r.sends("interactive", map[string]any{"type": "view_submission", "api_app_id": slackreplay.App, "team": map[string]any{"id": slackreplay.Team}, "user": map[string]any{"id": "UALICE", "team_id": slackreplay.Team},
				"view": map[string]any{"id": fmt.Sprint("V", n), "private_metadata": string(note), "state": map[string]any{"values": map[string]any{}}}})
		},
	}
	is := func(when, what, channel string, taken bool) {
		t.Helper()
		before := len(r.rec.Taken())
		if !sends[what](channel) {
			t.Errorf("%s: %s in %s is not acknowledged", when, what, channel)
		}
		if got := len(r.rec.Taken()) > before; got != taken {
			t.Errorf("%s: %s in %s is taken: %v, want %v", when, what, channel, got, taken)
		}
	}
	for what := range sends {
		is("shared with nobody", what, ofAcme, true)
		is("shared with nobody", what, acmeAlarm, true)
	}
	for _, c := range []string{ofAcme, acmeAlarm, "C0OPEN"} {
		r.slack.Shares(c, true)
	}
	r.clock.Advance(time.Minute) // for which an answer of Slack is good
	for what := range sends {
		is("shared", what, ofAcme, false)
		is("shared", what, acmeAlarm, false)
		is("shared", what, "C0OPEN", true)
	}
	if all := r.slack.Messages(); len(all) != 0 {
		t.Errorf("a channel that is shared sees %+v", all)
	}
	r.clock.Advance(time.Minute)
	r.slack.Calls()
	r.slack.Fails("conversations.info", "channel_not_found")
	is("private, without the app", "a command", "C0FAR", false)
	if all := r.slack.Messages(); len(all) != 1 || all[0].Only != "UALICE" || !strings.Contains(all[0].Text, "/invite") {
		t.Errorf("who asked in a channel that the app cannot see hears %+v", all)
	}
	r.slack.Fails("conversations.info", "internal_error")
	if sends["a command"]("C0LATE") {
		t.Error("a command is acknowledged while Slack does not answer whether its channel is shared")
	}
	is("once it answers", "a command", "C0LATE", true)
}

// A channel is of the tenant that has bound it, and else of the owner of the installation, on the way out as
// on the way in: a place that somebody kept from an earlier binding gets nothing of another tenant.
func TestWhoseAChannelIs(t *testing.T) {
	r := runs(t, nil)
	r.slack.Calls()
	for tenant, places := range map[string]map[string]bool{
		"acme":   {ofAcme: true, acmeAlarm: true, "D0ALICE": true, ofGlobex: false, globAlarm: false},
		"globex": {ofAcme: false, acmeAlarm: false, "D0ALICE": true, ofGlobex: true, globAlarm: true},
	} {
		for channel, may := range places {
			_, post := r.surface.Post(r.as(tenant), note(channel, "1.1", "a word of "+tenant))
			update := r.surface.UpdateMessage(r.as(tenant), &chatsurfaces.MessageRef{At: at(channel, ""), ID: "1.1"}, note(channel, "", "a word of "+tenant))
			session := r.surface.SetSession(r.as(tenant), at(channel, "1.1"), "UALICE", chatsurfaces.Thread{State: chatsurfaces.Processing})
			if calls := methods(r.slack.Calls()); may != (post == nil && session == nil && len(calls) == 3) || !may && (len(calls) != 0 || !errors.Is(post, chatsurfaces.ErrNoPlace) || !errors.Is(update, chatsurfaces.ErrNoPlace) || !errors.Is(session, chatsurfaces.ErrNoPlace)) {
				t.Errorf("%s in %s: %v, %v and %v, with the calls %v; want it to go out: %v", tenant, channel, post, update, session, calls, may)
			}
		}
	}

	// What comes from the channel of a tenant that is suspended, or whose grant has ended, is of nobody.
	resolves := func(channel, away string) (string, error) {
		return r.surface.ResolveTenant(t.Context(), &chatsurfaces.InboundEnvelope{Key: "k", Kind: chatsurfaces.Question, At: at(channel, "1.1"), Person: chatsurfaces.Person{ID: "UALICE"}, Text: "why?"},
			func(ctx context.Context, tenant string) (context.Context, error) {
				if tenant == away {
					return nil, chatsurfaces.ErrDropped
				}
				return r.as(tenant), nil
			})
	}
	is := func(when, channel, away, want string) {
		t.Helper()
		if got, err := resolves(channel, away); got != want || (want == "") != errors.Is(err, chatsurfaces.ErrDropped) {
			t.Errorf("%s: what comes from %s is of %q, %v; want %q", when, channel, got, err, want)
		}
	}
	is("all are there", ofGlobex, "", "globex")
	is("globex is suspended", ofGlobex, "globex", "")
	is("globex is suspended", ofAcme, "globex", "acme")
	r.exec("acme", `UPDATE chat_surface_slack.installation_grant SET status = 'revoked'`)
	is("the grant has ended", ofGlobex, "", "")
	is("the grant has ended", ofAcme, "", "acme")
	is("the grant has ended", "D0ALICE", "", "acme")
	if _, err := r.surface.Post(r.as("acme"), note(ofGlobex, "", "x")); !errors.Is(err, chatsurfaces.ErrNoPlace) {
		t.Errorf("the owner posts into the channel of a tenant whose grant has ended: %v", err)
	}
	r.exec("globex", `DELETE FROM chat_surface_slack.channel_binding`)
	is("nobody binds it any more", ofGlobex, "", "acme")
}

// A command has no thread, and the place of a channel with none is no conversation: what one person asks
// there says nothing of what the next one gets.
func TestAChannelIsNoConversation(t *testing.T) {
	r := runs(t, nil)
	for _, th := range []chatsurfaces.Thread{{State: chatsurfaces.Processing, Pillar: "change", Title: "what was released"}, {State: chatsurfaces.Active, Run: "run-1"}} {
		if err := r.surface.SetSession(r.as("acme"), at(acmeAlarm, ""), "UALICE", th); err != nil {
			t.Fatal(err)
		}
	}
	if s, err := r.surface.Session(r.as("acme"), at(acmeAlarm, ""), "UBOB"); err != nil || s.Choose("") != "incident" || s.Run != "" {
		t.Errorf("what bob asks after alice goes to %+v, %v; want the pillar of the channel", s, err)
	}
}
