// SPDX-License-Identifier: Apache-2.0

// Package chatcommandsslack is the row chat-commands-slack of the optional bundle aiops-chatops-slack, on
// the worker role: the verbs of /aiops that ask, start and tell (06-c3-chatops-oncall.md sections 2 and
// 3.1). It reaches the incidents by the same calls as the API and aiopsctl, for the person whom chat has
// verified and whose permission it has checked.
//
// A verb belongs to the row that owns what it changes. So link is one of identity-link-slack, tenant of
// chat-surface-slack, approve, deny and request of approval-surface-slack, and ack and oncall are of the
// row that pages. A verb that no row has is answered by chat: it is not enabled in the profile.
package chatcommandsslack

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/chat-commands-slack"

// slash is the one command of the app (06-c3-chatops-oncall.md section 5.2).
const slash = "/aiops"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the row. Without a provider of the incidents the verb investigate is not there.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(chatsurfaces.Key), kernel.Need(chatsurfaces.CommandsKey), kernel.Want(incidents.Key)},
	Registers: []kernel.AnyKey{chatsurfaces.CommandsKey},
	Apply: func(c *kernel.Context, _ *Config) error {
		r := &row{act: c, chat: chatsurfaces.Key.Of(c), commands: chatsurfaces.CommandsKey.Of(c)}
		all := []chatsurfaces.Command{
			{Verb: "ask", Args: "<question>", Summary: "Ask the agent of this conversation.", Permission: tenants.ChatAsk, Run: r.ask("")},
			{Verb: "status", Summary: "Show who you are here, and what this conversation is about.", Run: r.held(r.status)},
			{Verb: "help", Summary: "Show the commands.", Unlinked: true, Run: r.held(r.help)},
		}
		for _, pillar := range []string{"incident", "change", "compliance"} {
			all = append(all, chatsurfaces.Command{Verb: pillar, Args: "<question>", Summary: "Ask the agent of the pillar " + pillar + ".", Permission: tenants.ChatAsk, Run: r.ask(pillar)})
		}
		for _, x := range all {
			if err := r.commands.Register(c, x); err != nil {
				return err
			}
		}
		c.When([]kernel.Dep{kernel.Need(incidents.Key)}, func(w *kernel.Context) error {
			return r.commands.Register(w, chatsurfaces.Command{Verb: "investigate", Args: "<incident>", Summary: "Start an investigation of an incident, or another one.", Permission: tenants.IncidentsAct,
				Run: (&row{act: w}).held(investigate(incidents.Key.Of(w)))})
		})
		return nil
	},
})

type row struct {
	act      *kernel.Context
	chat     chatsurfaces.Registry
	commands chatsurfaces.Commands
}

type run = func(context.Context, *chatsurfaces.Invocation) (*chatsurfaces.Reply, error)

// held runs do under the lease of the row.
func (r *row) held(do run) run {
	return func(ctx context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
		leave, ok := r.act.Enter()
		if !ok {
			return nil, fmt.Errorf("chat-commands-slack after release: %w", kernel.ErrInactive)
		}
		defer leave()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return do(ctx, inv)
	}
}

// alone is a word that the person of inv alone sees.
func alone(inv *chatsurfaces.Invocation, title, text string, fields ...chatsurfaces.Field) *chatsurfaces.Reply {
	return &chatsurfaces.Reply{Message: &chatsurfaces.OutboundMessage{Look: chatsurfaces.Notice, To: inv.Person.ID, Only: []string{inv.Person.ID}, Title: title, Text: text, Fields: fields}}
}

// ask hands a question to the agent of pillar, or of the conversation.
func (r *row) ask(pillar string) run {
	return r.held(func(_ context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
		text := strings.TrimSpace(inv.Text)
		if text == "" {
			return nil, &chatsurfaces.Refusal{Text: "Say what you want to know: " + slash + " " + cmp.Or(pillar, "ask") + " why is checkout slow?"}
		}
		return &chatsurfaces.Reply{Ask: &chatsurfaces.Asked{Pillar: pillar, Text: text}}, nil
	})
}

// help lists what the tenant has now. Everybody may read it, and what a person may do is asked at each verb.
func (r *row) help(ctx context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
	var lines []string
	for _, x := range r.commands.List(ctx) {
		lines = append(lines, strings.Join(strings.Fields(slash+" "+x.Verb+" "+x.Args), " ")+" - "+x.Summary)
	}
	return alone(inv, "The commands", strings.Join(lines, "\n")+"\n\nOr mention the app with a question. Begin with a pillar, such as incident, to choose whose agent answers."), nil
}

// status tells a person who that is here, and what the conversation is about.
func (r *row) status(ctx context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
	s, err := r.chat.Session(ctx, inv.Surface, inv.At, inv.Person.ID)
	if err != nil {
		return nil, err
	}
	link := "by your address. To decide on approvals, sign in: " + slash + " link"
	if inv.By.Verified() {
		link = "by signing in, which approvals ask for"
	}
	fields := []chatsurfaces.Field{{Name: "tenant", Value: inv.By.Tenant()}, {Name: "linked", Value: link}, {Name: "agent", Value: cmp.Or(s.Choose(""), "that of the site")}}
	if s.State != "" {
		fields = append(fields, chatsurfaces.Field{Name: "conversation", Value: string(s.State)})
	}
	if id, ok := incidents.OfSubject(s.Subject); ok {
		fields = append(fields, chatsurfaces.Field{Name: "incident", Value: id})
	}
	return alone(inv, "", "You are "+inv.By.Subject()+".", fields...), nil
}

// investigate starts a run on the incident that a person names or clicks: the one entry of the API, of
// aiopsctl and of both buttons.
func investigate(in incidents.Incidents) run {
	return func(ctx context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
		id := cmp.Or(inv.Ref, strings.TrimSpace(inv.Text))
		if id == "" {
			return nil, &chatsurfaces.Refusal{Text: "Name the incident: " + slash + " investigate <incident>"}
		}
		got, err := in.Investigate(ctx, inv.By, id)
		switch {
		case errors.Is(err, incidents.ErrNotFound):
			return nil, &chatsurfaces.Refusal{Text: "There is no such incident."}
		case errors.Is(err, incidents.ErrState):
			return nil, &chatsurfaces.Refusal{Text: "This incident cannot be investigated now: a run or a change is under way, it is a storm, or it has ended."}
		case errors.Is(err, incidents.ErrCaller), errors.Is(err, incidents.ErrRequest):
			return nil, &chatsurfaces.Refusal{Text: "You cannot act on this incident."}
		case err != nil:
			return nil, err
		}
		text := "The investigation is asked for. Its analysis comes to the thread of the incident."
		if got.Waits != "" {
			text += " It waits: " + got.Waits + "."
		}
		return alone(inv, "", text, chatsurfaces.Field{Name: "incident", Value: id}, chatsurfaces.Field{Name: "run", Value: got.ID}), nil
	}
}
