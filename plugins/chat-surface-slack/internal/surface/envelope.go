// SPDX-License-Identifier: Apache-2.0

package surface

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"slices"
	"strings"

	"github.com/mutex-solutions/aiops-platform/plugins/chat-surface-slack/internal/slackapi"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// arrival is what one envelope of Slack comes to: something that a person did, a form to show, a word on the
// app itself, or nothing.
type arrival struct {
	in     *chatsurfaces.InboundEnvelope
	shared *bool  // the channel is shared with another organisation; nil where Slack does not say it
	team   string // of the person, where Slack says it

	form    *slackapi.Asked
	trigger string
	back    noted

	life         string // the type of an event on the app
	installation string
	names        []string // of the event: workspaces, or users whose token is revoked
}

// outer is the envelope of an event. The installation is the first of authorizations: team_id is where it
// happened, which in a channel that two organisations share may be the other one.
type outer struct {
	Type           string `json:"type"`
	App            string `json:"api_app_id"`
	Event          inner  `json:"event"`
	ID             string `json:"event_id"`
	Shared         bool   `json:"is_ext_shared_channel"`
	Authorizations []struct {
		Enterprise string `json:"enterprise_id"`
		Team       string `json:"team_id"`
		User       string `json:"user_id"`
		Org        bool   `json:"is_enterprise_install"`
	} `json:"authorizations"`
}

type inner struct {
	Type    string   `json:"type"`
	Subtype string   `json:"subtype"`
	Bot     string   `json:"bot_id"`
	User    string   `json:"user"`
	Team    string   `json:"user_team"`
	Source  string   `json:"source_team"`
	Text    string   `json:"text"`
	TS      string   `json:"ts"`
	Thread  string   `json:"thread_ts"`
	Channel string   `json:"channel"`
	Kind    string   `json:"channel_type"`
	Teams   []string `json:"team_ids"`
	Tokens  struct {
		Bot []string `json:"bot"`
	} `json:"tokens"`
}

// command is the payload of a slash command.
type command struct {
	App        string `json:"api_app_id"`
	Enterprise string `json:"enterprise_id"`
	Team       string `json:"team_id"`
	Org        any    `json:"is_enterprise_install"` // "true" in a command, true elsewhere
	User       string `json:"user_id"`
	Channel    string `json:"channel_id"`
	Thread     string `json:"thread_ts"` // which Slack does not promise
	Text       string `json:"text"`
	Back       string `json:"response_url"`
}

type of struct {
	ID         string `json:"id"`
	Team       string `json:"team_id"`
	Enterprise string `json:"enterprise_id"`
}

// interaction is the payload of a click and of a form that was sent.
type interaction struct {
	Type       string `json:"type"`
	App        string `json:"api_app_id"`
	Org        any    `json:"is_enterprise_install"`
	Enterprise of     `json:"enterprise"`
	Team       of     `json:"team"`
	User       of     `json:"user"`
	Trigger    string `json:"trigger_id"`
	Back       string `json:"response_url"`
	Channel    of     `json:"channel"`
	Container  struct {
		Message string `json:"message_ts"`
		Thread  string `json:"thread_ts"`
		Channel string `json:"channel_id"`
	} `json:"container"`
	Actions []struct {
		ID    string `json:"action_id"`
		Value string `json:"value"`
		At    string `json:"action_ts"`
	} `json:"actions"`
	View struct {
		ID    string `json:"id"`
		Note  string `json:"private_metadata"`
		State struct {
			Values map[string]map[string]struct {
				Value string `json:"value"`
			} `json:"values"`
		} `json:"state"`
	} `json:"view"`
}

// noted is what a form brings back of the click that opened it.
type noted struct {
	Verb         string `json:"v"`
	Ref          string `json:"r"`
	Installation string `json:"i"`
	Channel      string `json:"c"`
	Thread       string `json:"t"`
	Message      string `json:"m"`
	Back         string `json:"b,omitempty"`
}

// maxBack bounds what an envelope keeps of an address to answer at (chatsurfaces.InboundEnvelope.Check).
const maxBack = 512

func yes(v any) bool { return v == true || v == "true" }

// installed names the installation of a command or a click.
func installed(app, enterprise, team string, org any) string {
	if yes(org) {
		team = ""
	}
	return installationID(app, enterprise, team)
}

// read puts what Slack sent into the one form. The zero arrival is for what nobody waits for.
func (s *surface) read(e slackapi.Envelope) (a arrival, err error) {
	switch e.Kind {
	case slackapi.Event:
		var o outer
		if err := json.Unmarshal(e.Payload, &o); err != nil {
			return a, errors.New("the event does not parse")
		}
		return s.event(o)
	case slackapi.Command:
		var c command
		if err := json.Unmarshal(e.Payload, &c); err != nil {
			return a, errors.New("the command does not parse")
		}
		verb, text, _ := strings.Cut(strings.TrimSpace(c.Text), " ")
		a.in = &chatsurfaces.InboundEnvelope{Key: e.ID, Kind: chatsurfaces.Typed, Person: chatsurfaces.Person{ID: c.User}, Verb: strings.ToLower(cmp.Or(verb, "help")), Text: html.UnescapeString(strings.TrimSpace(text)),
			At: chatsurfaces.Place{Installation: installed(c.App, c.Enterprise, c.Team, c.Org), Channel: c.Channel, Thread: c.Thread, Back: back(c.Back)}}
	case slackapi.Interaction:
		var i interaction
		if err := json.Unmarshal(e.Payload, &i); err != nil {
			return a, errors.New("the click does not parse")
		}
		if a, err = click(i); err != nil {
			return a, err
		}
	}
	if a.in != nil {
		err = a.in.Check()
	}
	return a, err
}

func back(address string) string {
	if len(address) > maxBack || !strings.HasPrefix(address, "http") {
		return ""
	}
	return address
}

func (s *surface) event(o outer) (a arrival, err error) {
	if o.Type == "app_rate_limited" {
		return a, errors.New("Slack withholds events, since the workspace has more than 30000 in an hour")
	}
	if len(o.Authorizations) == 0 {
		return a, errors.New("the event names no installation")
	}
	by, ev := o.Authorizations[0], o.Event
	a.installation, a.shared = installed(o.App, by.Enterprise, by.Team, by.Org), &o.Shared
	at := chatsurfaces.Place{Installation: a.installation, Channel: ev.Channel, Thread: cmp.Or(ev.Thread, ev.TS)}
	switch {
	case ev.Type == "app_uninstalled", ev.Type == "tokens_revoked", ev.Type == "team_access_granted", ev.Type == "team_access_revoked":
		a.life, a.names = ev.Type, append(ev.Teams, ev.Tokens.Bot...)
		return a, nil
	case ev.Type == "agent_session_stopped":
		a.in = &chatsurfaces.InboundEnvelope{Key: o.ID, Kind: chatsurfaces.Stop, At: at, Person: chatsurfaces.Person{ID: ev.User}}
	case ev.Bot != "" || ev.Subtype != "" || ev.User == "" || ev.User == by.User:
		return a, nil // nobody asked: a bot, this one too, or an edit
	case ev.Type == "app_mention", ev.Type == "message" && ev.Kind == "im":
		mention := regexp.MustCompile(`<@` + regexp.QuoteMeta(by.User) + `(\|[^>]*)?>`) // of this app
		text := strings.TrimSpace(html.UnescapeString(mention.ReplaceAllString(ev.Text, "")))
		a.in = &chatsurfaces.InboundEnvelope{Key: o.ID, Kind: chatsurfaces.Question, At: at, Person: chatsurfaces.Person{ID: ev.User}, Text: text}
		if first, rest, _ := strings.Cut(text, " "); s.pillar(strings.ToLower(first)) && strings.TrimSpace(rest) != "" {
			a.in.Pillar, a.in.Text = strings.ToLower(first), strings.TrimSpace(rest)
		}
		if text == "" {
			a.in.Kind, a.in.Verb = chatsurfaces.Typed, "help"
		}
	default:
		return a, nil
	}
	a.team = cmp.Or(ev.Team, ev.Source)
	return a, a.in.Check()
}

// pillar reports whether the composition has the group of a pillar of that name.
func (s *surface) pillar(word string) bool {
	g, _ := s.comp.Committed(composition.ScopeProcess)
	return slices.ContainsFunc(g.Rows, func(r composition.Row) bool { return r.ID == harnesses.PillarRow(word) })
}

// click reads a click on a button of a message, and a form that was sent. The key of a click is what it is
// on and its time, so one that Slack sends again is one.
func click(i interaction) (a arrival, err error) {
	a.installation, a.team = installed(i.App, cmp.Or(i.Enterprise.ID, i.Team.Enterprise), i.Team.ID, i.Org), i.User.Team
	if i.Type == "view_submission" {
		var n noted
		if err := json.Unmarshal([]byte(i.View.Note), &n); err != nil || n.Installation != a.installation || i.View.ID == "" {
			return a, errors.New("the form is not one of this installation")
		}
		typed := map[string]string{}
		for _, line := range i.View.State.Values {
			for name, v := range line {
				typed[name] = v.Value
			}
		}
		text, err := json.Marshal(typed)
		if err != nil {
			return a, err
		}
		at := chatsurfaces.Place{Installation: n.Installation, Channel: n.Channel, Thread: n.Thread}
		a.in = &chatsurfaces.InboundEnvelope{Key: "view:" + i.View.ID, Kind: chatsurfaces.Click, Person: chatsurfaces.Person{ID: i.User.ID}, Verb: n.Verb, Ref: n.Ref, Text: string(text), Message: &chatsurfaces.MessageRef{At: at, ID: n.Message}}
		at.Back = n.Back
		a.in.At = at
		return a, nil
	}
	if i.Type != "block_actions" || len(i.Actions) == 0 {
		return a, nil
	}
	act := i.Actions[0]
	verb, form, opens, err := slackapi.Clicked(act.ID, act.Value)
	if err != nil || opens {
		return a, err // the browser of the person is on its way
	}
	at := chatsurfaces.Place{Installation: a.installation, Channel: cmp.Or(i.Container.Channel, i.Channel.ID), Thread: cmp.Or(i.Container.Thread, i.Container.Message)}
	if form != nil {
		a.form, a.trigger = form, i.Trigger
		a.back = noted{Verb: verb, Ref: form.Ref, Installation: at.Installation, Channel: at.Channel, Thread: at.Thread, Message: i.Container.Message, Back: back(i.Back)}
		return a, nil
	}
	id, _, _ := strings.Cut(act.Value, ".")
	a.in = &chatsurfaces.InboundEnvelope{Key: id + ":" + act.At, Kind: chatsurfaces.Click, Person: chatsurfaces.Person{ID: i.User.ID}, Verb: verb, Ref: act.Value, Message: &chatsurfaces.MessageRef{At: at, ID: i.Container.Message}}
	at.Back = back(i.Back)
	a.in.At = at
	return a, nil
}

// form shows the form of a button. The person is asked who that is when the form comes back.
func (s *surface) form(ctx context.Context, a arrival) error {
	note, err := json.Marshal(a.back)
	if err != nil {
		return err
	}
	return s.within(ctx, func(ctx context.Context) error {
		var held installation
		if err := s.cell.InTx(ctx, func(tx sql.Tx) (err error) {
			var found bool
			if held, found, err = find(ctx, tx, getInstall, ofInstallation{a.installation}); err == nil && (!found || held.Revoked != nil) {
				err = errForeign
			}
			return err
		}); err != nil {
			return err
		}
		token, err := s.open(ctx, held)
		if err != nil {
			return err
		}
		err = s.client(token).OpenForm(ctx, a.trigger, a.form.Label, string(note), a.form.Form)
		s.count(ctx, "views.open", err)
		return err
	})
}

// external says whether the person of a is of another organisation.
func (s *surface) external(ctx context.Context, a arrival) (is bool, err error) {
	if a.team == "" || strings.HasSuffix(a.in.At.Installation, "."+a.team) {
		return false, nil
	}
	err = s.within(ctx, func(ctx context.Context) error {
		var in installation
		if err := s.cell.InTx(ctx, func(tx sql.Tx) (err error) {
			in, _, err = find(ctx, tx, getInstall, ofInstallation{a.in.At.Installation})
			return err
		}); err != nil {
			return err
		}
		ours, err := s.ours(ctx, in, a.team)
		is = !ours
		return err
	})
	if err != nil {
		return false, fmt.Errorf("whose person sent it: %w", err)
	}
	return is, nil
}
