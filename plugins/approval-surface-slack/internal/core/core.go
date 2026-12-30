// SPDX-License-Identifier: Apache-2.0

// Package core is what the row approval-surface-slack does (06-c3-chatops-oncall.md sections 3 and 7). This
// file has the row and the clicks, and card.go the card of a ticket.
package core

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	surface = "slack"             // the name of the surface that shows the cards
	keep    = 30 * 24 * time.Hour // how long a card is known, above the life of a ticket
)

// Config is the row config.
type Config struct {
	// Pillar is the one whose channel gets the card of a ticket that nobody asked for in Slack.
	Pillar string `json:"pillar" default:"incident" title:"Approval pillar" description:"Pillar whose channel receives cards for approval requests started outside the chat."`
}

// Validate refuses a config with which no card would have a place.
func Validate(cfg *Config) error {
	if cfg.Pillar == "" {
		return errors.New("pillar is empty")
	}
	return nil
}

// Apply registers the three commands, and hears of each ticket and of what becomes of its change.
func Apply(c *kernel.Context, cfg *Config) error {
	entry, _ := composition.RowOf(c)
	r := &row{act: c, pillar: cfg.Pillar, source: cmp.Or(tenants.RowID(entry), "approval-surface-slack"), floor: approval.Key.Of(c), ledger: changes.Key.Of(c), actions: executors.Key.Of(c), kv: kv.Key.Of(c),
		chat: chatsurfaces.Key.Of(c), log: kernel.LoggerKey.Of(c).For(c)}
	x := chatsurfaces.CommandsKey.Of(c)
	errs := []error{
		x.Register(c, chatsurfaces.Command{Verb: "approve", Summary: "Approve a change, by the button of its card.", Permission: tenants.ApprovalsDecide, Verified: true, Run: r.held(r.vote(approval.VoteApprove))}),
		x.Register(c, chatsurfaces.Command{Verb: "deny", Summary: "Deny a change, by the button of its card.", Permission: tenants.ApprovalsDecide, Verified: true, Run: r.held(r.vote(approval.VoteDeny))}),
		x.Register(c, chatsurfaces.Command{Verb: "request", Summary: "Ask for an action, by its button in an incident.", Permission: tenants.IncidentsAct, Run: r.held(r.request)})}
	for topic, h := range map[string]events.Handler{approval.TopicRequested: r.ticket, approval.TopicDecided: r.ticket, changes.TopicApplied: r.change, changes.TopicVerdict: r.change, changes.TopicReturned: r.change} {
		errs = append(errs, events.Key.Of(c).Subscribe(c, topic, h))
	}
	return errors.Join(errs...)
}

type row struct {
	act            *kernel.Context
	pillar, source string
	floor          approval.Approval
	ledger         changes.Changes
	actions        executors.Registry
	kv             kv.KV
	chat           chatsurfaces.Registry
	log            *slog.Logger
	turns          notifiers.Turns
}

type run = func(context.Context, *chatsurfaces.Invocation) (*chatsurfaces.Reply, error)

func (r *row) enter(ctx context.Context) (leave func(), err error) {
	leave, ok := r.act.Enter()
	if !ok {
		return nil, fmt.Errorf("approval-surface-slack after release: %w", kernel.ErrInactive)
	}
	if err := ctx.Err(); err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

// held runs do under the lease of the row.
func (r *row) held(do run) run {
	return func(ctx context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
		leave, err := r.enter(ctx)
		if err != nil {
			return nil, err
		}
		defer leave()
		return do(ctx, inv)
	}
}

func no(format string, a ...any) error {
	return &chatsurfaces.Refusal{Text: fmt.Sprintf(format, a...)}
}

func alone(inv *chatsurfaces.Invocation, text string, steps ...chatsurfaces.Action) *chatsurfaces.Reply {
	return &chatsurfaces.Reply{Message: &chatsurfaces.OutboundMessage{Look: chatsurfaces.Notice, To: inv.Person.ID, Only: []string{inv.Person.ID}, Text: text, Actions: steps}}
}

// vote hands the vote of a person on. The reference of the button has the ticket and the nonce of its card.
// The digest is that of the plan which the card shows, so nobody votes on what nobody saw. chat has checked
// the link and the permission, and approval checks both again.
func (r *row) vote(v approval.Vote) run {
	return func(ctx context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
		id, nonce, _ := strings.Cut(inv.Ref, ".")
		if id == "" {
			return nil, no("Use the button of the card, or aiopsctl and the API: a vote is on the plan that you see.")
		}
		c, found, err := read[card](ctx, r.kv, cardKey(id))
		if err != nil {
			return nil, err
		}
		digest, wrong := hex.DecodeString(c.Digest)
		if !found || wrong != nil || len(digest) != 32 || subtle.ConstantTimeCompare([]byte(nonce), []byte(c.Nonce)) != 1 {
			return nil, no("This card is not known here any more. Decide with aiopsctl or the API.")
		}
		t, err := r.floor.Decide(ctx, id, inv.By, v, [32]byte(digest), r.source, "")
		for _, x := range []struct {
			err  error
			says string
		}{
			{approval.ErrRequester, "You asked for this change, and who asks has no vote."},
			{approval.ErrVoted, "You have voted already."},
			{approval.ErrClosed, "This is decided, or its time is over."},
			{approval.ErrDigest, "The plan has changed since this card was made. Look at the new card."},
			{approval.ErrCaller, "Link your Slack account first: /aiops link"},
			{tenants.ErrDenied, "You do not have the role that this change asks for."},
			{approval.ErrUnknown, "There is no such approval."},
		} {
			if errors.Is(err, x.err) {
				return nil, no("%s", x.says)
			}
		}
		if err != nil {
			return nil, err
		}
		switch {
		case v == approval.VoteDeny || t.State == approval.Denied:
			return alone(inv, "The change is denied."), nil
		case t.State == approval.Open:
			return alone(inv, fmt.Sprintf("Your approval counts. It takes %d more.", t.Quorum-votes(t))), nil
		}
		return alone(inv, "Your approval counts, and the change goes on."), nil
	}
}

// votes counts the approvals of t that hold.
func votes(t approval.Ticket) (n int) {
	for _, d := range t.Decisions {
		if d.Vote == approval.VoteApprove && !d.Void {
			n++
		}
	}
	return n
}

// asked is where a person asked for a change, so that the card of each ticket for it comes there. It is kept
// under the id of the change. Until the ledger has answered with that id it is kept for the person and the
// plan, since the card may be faster.
type asked struct {
	At chatsurfaces.Place `json:"at"`
}

// request turns a click on an action of the catalogue into a change that waits for its approval. The button
// says the action and the target, both of code: the dispatcher of executors plans, and refuses what the
// catalogue does not have. An action with parameters that have to be there asks for them first.
func (r *row) request(ctx context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
	name, on, ok := strings.Cut(inv.Ref, "|")
	target, err := entity.Parse(on)
	if !ok || err != nil {
		return nil, no("An action starts from its button in an incident.")
	}
	made := "made/" + mark(inv.Key)
	id, again, err := read[string](ctx, r.kv, made)
	if err != nil {
		return nil, err
	}
	if id != "" { // the process ended behind the proposal
		return alone(inv, "The change "+id+" is asked for, and waits for its approval."), nil
	}
	spec, err := r.action(ctx, name)
	if err != nil {
		return nil, err
	}
	params, form, err := parameters(spec, inv.Text)
	if err != nil {
		return nil, err
	}
	if len(form) > 0 {
		return alone(inv, spec.Title+" on "+target.String()+" needs a value.", chatsurfaces.Action{Verb: "request", Ref: inv.Ref, Label: "Fill in", Form: form}), nil
	}
	p, err := r.actions.Plan(ctx, &executors.PlanRequest{Executor: spec.Executor, Action: spec.Name, Target: target, Params: params})
	switch {
	case errors.Is(err, executors.ErrParams):
		return nil, no("The values do not fit the action%s.", why(err, executors.ErrParams))
	case errors.Is(err, executors.ErrTarget), errors.Is(err, executors.ErrAction):
		return nil, no("The action does not take this target%s.", why(err, executors.ErrTarget))
	case err != nil:
		return nil, err
	}
	digest := p.Digest()
	// An empty id marks a click that may have got as far as the ledger. Only then look for
	// a change that still waits: a second click on the same plan is a request of its own.
	var c changes.Change
	if again {
		waiting, err := r.ledger.List(ctx, changes.Filter{States: []changes.State{changes.Planned, changes.PendingApproval}})
		if err != nil {
			return nil, err
		}
		for _, ch := range waiting {
			if ch.Requester == inv.By.Subject() && ch.Plan.Digest() == digest {
				c = ch
				break
			}
		}
	} else if err := write(ctx, r.kv, made, ""); err != nil {
		return nil, err
	}
	at := inv.At
	at.Back = ""
	here := askedKey(hex.EncodeToString(digest[:]), inv.By.Subject())
	if c.ID == "" {
		if err := write(ctx, r.kv, here, asked{at}); err != nil {
			return nil, err
		}
		c, err = r.ledger.Propose(ctx, inv.By, p)
	}
	if err == nil && !over(c.State) {
		if err := write(ctx, r.kv, atKey(c.ID), asked{at}); err != nil {
			r.log.WarnContext(ctx, "where a change was asked for is not on record: its card comes to the channel of the pillar", "change", c.ID, "error", err)
		}
	}
	if err := r.kv.Delete(ctx, here); err != nil { // one that stays would have a later card for the same person and plan
		r.log.WarnContext(ctx, "where a person asked for a change is not forgotten", "error", err)
	}
	switch {
	case errors.Is(err, approval.ErrTaken):
		return nil, no("Another person asks for this change already.")
	case errors.Is(err, changes.ErrCaller):
		return nil, no("You cannot ask for changes here.")
	case err != nil:
		return nil, err
	}
	if err := write(ctx, r.kv, made, c.ID); err != nil {
		r.log.WarnContext(ctx, "a change is asked for and not on record: the same click may ask again", "change", c.ID, "error", err)
	}
	if c.State != changes.PendingApproval && c.State != changes.Approved {
		return nil, no("The change %s is %s. %s", c.ID, c.State, c.Reason)
	}
	return alone(inv, "The change "+c.ID+" is asked for, and waits for its approval."), nil
}

// why is what the executor says behind the refusal is, "" for nothing. The dispatcher of chat scrubs it, and the
// surface cuts it after that: half of a credential would not look like one.
func why(err, is error) string {
	if _, says, ok := strings.Cut(err.Error(), is.Error()+": "); ok {
		return ": " + says
	}
	return ""
}

// action finds an action of the catalogue by its name, with its executor before a slash where two have it.
func (r *row) action(ctx context.Context, name string) (executors.ActionSpec, error) {
	all, err := r.actions.Catalogue(ctx)
	var is []executors.ActionSpec
	for _, a := range all {
		if a.Name == name || a.Executor+"/"+a.Name == name {
			is = append(is, a)
		}
	}
	switch {
	case len(is) == 1:
		return is[0], nil
	case len(is) > 1:
		return executors.ActionSpec{}, no("Two executors have this action. Ask with the API, which names the executor.")
	case err != nil: // one that did not answer may have it
		return executors.ActionSpec{}, err
	}
	return executors.ActionSpec{}, no("This action is not enabled in this profile.")
}

// parameters reads what a form was filled with into the types of the schema of the action. form is what is
// to be asked, where something has to be there and nothing was asked yet. What the values may be is for the
// executor, which refuses others.
func parameters(spec executors.ActionSpec, typed string) (params json.RawMessage, form []chatsurfaces.Input, err error) {
	var schema struct {
		Properties map[string]struct {
			Type, Title, Description string
		}
		Required []string
	}
	if err := json.Unmarshal(spec.Params, &schema); err != nil {
		return nil, nil, fmt.Errorf("the parameters of the action %q: %w", spec.Name, err)
	}
	if typed == "" {
		if len(schema.Required) == 0 {
			return json.RawMessage(`{}`), nil, nil
		}
		for name, p := range schema.Properties {
			form = append(form, chatsurfaces.Input{Name: name, Label: cmp.Or(p.Title, p.Description, name), Optional: !slices.Contains(schema.Required, name)})
		}
		slices.SortFunc(form, func(a, b chatsurfaces.Input) int {
			return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.Name, b.Name))
		})
		return nil, form, nil
	}
	var values map[string]string
	if err := json.Unmarshal([]byte(typed), &values); err != nil {
		return nil, nil, no("An action starts from its button in an incident.")
	}
	out := map[string]any{}
	for name, v := range values {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		var wrong error
		switch schema.Properties[name].Type {
		case "integer":
			out[name], wrong = strconv.ParseInt(v, 10, 64)
		case "number":
			out[name], wrong = strconv.ParseFloat(v, 64)
		case "boolean":
			out[name], wrong = strconv.ParseBool(v)
		default:
			out[name] = v
		}
		if wrong != nil {
			return nil, nil, no("The value of %s is no %s.", name, schema.Properties[name].Type)
		}
	}
	params, err = json.Marshal(out)
	return params, nil, err
}

func rank(i chatsurfaces.Input) int {
	if i.Optional {
		return 1
	}
	return 0
}

func mark(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:16])
}

func cardKey(ticket string) string       { return "card/" + ticket }
func askedKey(digest, who string) string { return "asked/" + digest + "/" + mark(who) }
func atKey(change string) string         { return "at/" + change }
func ofKey(change string) string         { return "of/" + change }

// read returns the value of an entry, and false where there is none.
func read[T any](ctx context.Context, store kv.KV, key string) (v T, found bool, err error) {
	raw, found, err := store.Get(ctx, key)
	if err == nil && found {
		err = json.Unmarshal(raw, &v)
	}
	return v, found && err == nil, err
}

func write(ctx context.Context, store kv.KV, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return store.Set(ctx, key, raw, keep)
}
