// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// card is what the row keeps of the message on a ticket. Nonce is in its buttons, so a click is one on this
// message, and Digest is that of the plan which it shows.
type card struct {
	Nonce   string                   `json:"nonce"`
	Digest  string                   `json:"digest"`
	Change  string                   `json:"change,omitempty"`
	Message *chatsurfaces.MessageRef `json:"message,omitempty"`
}

// ticket shows the ticket that an event is on.
func (r *row) ticket(ctx context.Context, e events.Event) error {
	leave, err := r.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	var of approval.Event
	if err := json.Unmarshal(e.Payload, &of); err != nil || of.ApprovalID == "" {
		r.log.ErrorContext(ctx, "an event is on no ticket, and is dropped", "topic", e.Topic, "error", err)
		return nil
	}
	return r.show(ctx, of.ApprovalID)
}

// change shows the ticket of the change that an event is on.
func (r *row) change(ctx context.Context, e events.Event) error {
	leave, err := r.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	var of changes.Event
	if err := json.Unmarshal(e.Payload, &of); err != nil || of.ChangeID == "" {
		r.log.ErrorContext(ctx, "an event is on no change, and is dropped", "topic", e.Topic, "error", err)
		return nil
	}
	id, found, err := read[string](ctx, r.kv, ofKey(of.ChangeID))
	if err != nil || !found {
		return err // nobody saw a card of it
	}
	return r.show(ctx, id)
}

// show posts the card of a ticket, or edits it to what the ticket and its change are now. It reads both
// anew, so events that come late or twice do no harm.
func (r *row) show(ctx context.Context, id string) error {
	h, _ := tenants.FromContext(ctx)
	done, err := r.turns.Take(ctx, h.Tenant()+"/"+id)
	if err != nil {
		return err
	}
	defer done()
	t, err := r.floor.Get(ctx, id)
	if errors.Is(err, approval.ErrUnknown) {
		return nil
	}
	if err != nil {
		return err
	}
	c, found, err := read[card](ctx, r.kv, cardKey(id))
	if err != nil {
		return err
	}
	if !found {
		if t.State != approval.Open { // it ended before anybody was asked here
			return nil
		}
		c = card{Nonce: rand.Text(), Digest: hex.EncodeToString(t.Digest[:])}
	}
	ch, err := r.of(ctx, &c, t)
	if err != nil {
		return err
	}
	if err := write(ctx, r.kv, cardKey(id), c); err != nil {
		return err
	}
	if c.Change != "" {
		if err := write(ctx, r.kv, ofKey(c.Change), id); err != nil {
			return err
		}
	}
	m := face(t, c, ch)
	m.Key, m.Pillar = "card/"+id, r.pillar
	if c.Message == nil {
		// In this order, since the second is there before the first goes.
		early, _, err := read[asked](ctx, r.kv, askedKey(c.Digest, t.Requester))
		if err != nil {
			return err
		}
		to, found, err := read[asked](ctx, r.kv, atKey(c.Change))
		if err != nil {
			return err
		}
		if !found {
			to = early
		}
		m.At = to.At
		c.Message, err = r.chat.Post(ctx, surface, m)
		if errors.Is(err, chatsurfaces.ErrNoPlace) || errors.Is(err, tenants.ErrUnknown) || errors.Is(err, tenants.ErrDisabled) {
			r.log.WarnContext(ctx, "an approval is asked for, and no channel shows it: bind one to the pillar in the config of chat-surface-slack. The API and aiopsctl have it", "approval", id, "pillar", r.pillar, "error", err)
			return nil
		}
		if err != nil {
			return err
		}
		if err := write(ctx, r.kv, cardKey(id), c); err != nil {
			return err
		}
	} else if err := r.chat.UpdateMessage(ctx, surface, c.Message, m); err != nil {
		return err
	}
	if c.Message.At.Thread == "" {
		return nil
	}
	return r.chat.SetSession(ctx, surface, c.Message.At, "", chatsurfaces.Thread{State: state(t, ch)})
}

// state is what the conversation shows: it waits for a person, goes on, or is done.
func state(t approval.Ticket, c *changes.Change) chatsurfaces.State {
	switch {
	case t.State == approval.Open:
		return chatsurfaces.Suspended
	case t.State == approval.Approved && c != nil && !over(c.State):
		return chatsurfaces.Processing
	}
	return chatsurfaces.Active
}

func over(s changes.State) bool {
	switch s {
	case changes.Completed, changes.Denied, changes.Expired, changes.Uncertain, changes.Failed, changes.RolledBack:
		return true
	}
	return false
}

// of returns the change that a ticket is on, nil for a ticket on something else, such as a purge. Several
// changes may wait on one ticket, which then is for the oldest of them, and later ones may have the same plan
// as one that ended.
func (r *row) of(ctx context.Context, c *card, t approval.Ticket) (*changes.Change, error) {
	if c.Change != "" {
		ch, err := r.ledger.Get(ctx, c.Change)
		if errors.Is(err, changes.ErrUnknown) {
			return nil, nil
		}
		return &ch, err
	}
	var found *changes.Change
	for after := ""; ; {
		waiting, err := r.ledger.List(ctx, changes.Filter{States: []changes.State{changes.Planned, changes.PendingApproval}, Limit: 100, After: after})
		if err != nil {
			return nil, err
		}
		for i := range waiting {
			if waiting[i].Plan.Digest() == t.Digest && waiting[i].Requester == t.Requester {
				found = &waiting[i]
			}
		}
		if len(waiting) < 100 {
			break
		}
		after = waiting[len(waiting)-1].ID
	}
	if found != nil {
		c.Change = found.ID
		return found, nil
	}
	all, err := r.ledger.List(ctx, changes.Filter{}) // the newest first, where the vote was faster
	for _, ch := range all {
		if ch.Plan.Digest() == t.Digest && ch.Requester == t.Requester {
			c.Change = ch.ID
			return &ch, err
		}
	}
	return nil, err
}

// face is what a person sees of a ticket. It says what the plan writes, since a vote is on that.
func face(t approval.Ticket, c card, ch *changes.Change) *chatsurfaces.OutboundMessage {
	what := map[approval.State]string{approval.Open: "Approval needed", approval.Approved: "Approved", approval.Denied: "Denied", approval.Expired: "Not approved in time"}[t.State]
	name := t.ActionClass
	if ch != nil {
		name = ch.Plan.Name()
	}
	m := &chatsurfaces.OutboundMessage{Look: chatsurfaces.Notice, Title: what + ": " + name}
	add := func(name, value string) {
		if value != "" {
			m.Fields = append(m.Fields, chatsurfaces.Field{Name: name, Value: value})
		}
	}
	for i, target := range t.Targets {
		if i == 0 {
			m.Text = name + " on " + target.String()
			continue
		}
		add("touches", target.String())
	}
	if ch != nil {
		for _, x := range ch.Plan.Says() {
			add(x[0], x[1])
		}
	}
	add("warning", t.Warning)
	add("tier", fmt.Sprintf("L%d", t.Tier))
	add("asked by", t.Requester)
	add("approvals", fmt.Sprintf("%d of %d", votes(t), t.Quorum))
	for _, d := range t.Decisions {
		said := map[approval.Vote]string{approval.VoteApprove: "approved by", approval.VoteDeny: "denied by"}[d.Vote]
		if d.Void {
			said += " (does not count any more)"
		}
		add(said, d.Subject)
	}
	add("reason", t.Reason)
	if ch != nil {
		add("change", ch.ID+": "+outcome(ch))
	}
	add("plan", c.Digest[:min(12, len(c.Digest))])
	if t.State == approval.Open {
		add("until", t.Expires.UTC().Format(time.RFC1123))
		ref := t.ID + "." + c.Nonce
		m.Actions = []chatsurfaces.Action{{Verb: "approve", Ref: ref, Label: "Approve", Confirm: true, Permission: tenants.ApprovalsDecide, Except: t.Requester},
			{Verb: "deny", Ref: ref, Label: "Deny", Permission: tenants.ApprovalsDecide, Except: t.Requester}}
	}
	if m.Text == "" {
		m.Text = name
	}
	return m
}

// outcome says how a change stands. One whose executor was lost is uncertain, and never said to be applied.
func outcome(c *changes.Change) string {
	says := strings.ReplaceAll(string(c.State), "_", " ")
	switch c.Verdict {
	case changes.VerdictCleared:
		says = "applied, verified, and the condition is gone"
	case changes.VerdictStillPresent:
		says = "applied and verified, and the condition is still there"
	case changes.VerdictUncertain:
		says = "uncertain: somebody has to look"
	}
	if c.Reason != "" {
		says += " (" + strings.ReplaceAll(c.Reason, "_", " ") + ")"
	}
	return says
}
