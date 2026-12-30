// SPDX-License-Identifier: Apache-2.0

// Package notifierslack is the row notifier-slack of aiops-chatops-slack on the worker role: notices to the
// pillar channel, pages as direct messages, each through chat, which scrubs it once more and has the surface
// post it in the pace of the channel (06-c3-chatops-oncall.md sections 1.4, 3 and 3.1).
package notifierslack

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, Name what the row registers under, and the rest are its names and limits.
const (
	ID        = "aiops/notifier-slack"
	Name      = "slack"
	surface   = "slack"                  // the name of the surface that posts
	fallback  = "incident"               // the pillar of a notification that names none, such as one on an approval
	remember  = 30 * 24 * time.Hour      // how long an incident message can be edited
	maxBody   = 24 << 10                 // bytes of a body, below chatsurfaces.MaxText
	requested = approval.TopicRequested  // whose message is the card of the approval surface
	completed = incidents.TopicCompleted // the analysis of an incident
	joined    = incidents.TopicJoined    // alerts or changes that came after it
)

// Config is the row config.
type Config struct {
	Receives []string `json:"receives" title:"Notification classes" description:"Choose incidents, approvals, digests, or pages to send; an empty list sends none."`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(notifiers.Key), kernel.Need(chatsurfaces.Key), kernel.Need(kv.Key), kernel.Need(kernel.LoggerKey)},
	Registers: []kernel.AnyKey{notifiers.Key},
	Durable:   durable.Spec{KV: true},
	Validate:  func(cfg *Config) error { _, err := notifiers.Receives(cfg.Receives); return err },
	Apply: func(c *kernel.Context, cfg *Config) error {
		o, err := notifiers.Receives(cfg.Receives)
		if err != nil {
			return err
		}
		return notifiers.Key.Of(c).Register(c, Name, o, &sender{act: c, chat: chatsurfaces.Key.Of(c), kv: kv.Key.Of(c), log: kernel.LoggerKey.Of(c).For(c)})
	},
})

type sender struct {
	act  *kernel.Context
	chat chatsurfaces.Registry
	kv   kv.KV
	log  *slog.Logger
}

// Capabilities: Slack has threads, edits and buttons, and a person has a channel of direct messages.
func (*sender) Capabilities() notifiers.Capabilities {
	return notifiers.Capabilities{Threads: true, Updates: true, Actions: true, Direct: true}
}

// Send posts n once: chat knows a message by its key.
func (s *sender) Send(ctx context.Context, n notifiers.Notification) (id string, err error) {
	leave, ok := s.act.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			id, err = "", cmp.Or(ctx.Err(), err)
		}
	}()
	h, _ := tenants.FromContext(ctx)
	m := message(n)
	m.Key = digest(h.Tenant(), n.Target, n.DedupeKey)
	if n.Class == notifiers.Approval && n.Kind == requested {
		return "card/" + m.Key, nil // the approval surface asks, with its card (06-c3-chatops-oncall.md section 1.4)
	}
	if n.ReplyTo != "" {
		root, err := place(n.ReplyTo)
		if err != nil {
			return "", err
		}
		if n.Update {
			return n.ReplyTo, s.chat.UpdateMessage(ctx, surface, root, m)
		}
		m.At = root.At
		m.At.Thread = cmp.Or(root.At.Thread, root.ID)
	}
	if n.Recipient != nil {
		m.Only = []string{n.Recipient.Address}
	}
	if n.Kind == joined && len(n.Actions) > 0 {
		if at, edited, err := s.uncovered(ctx, n, m); err != nil || edited {
			return at, err
		}
	}
	ref, err := s.chat.Post(ctx, surface, m)
	if errors.Is(err, tenants.ErrUnknown) || errors.Is(err, tenants.ErrDisabled) {
		return "", fmt.Errorf("notifier-slack: the row chat-surface-slack is not there for the tenant: %w", err)
	}
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(ref)
	if err != nil {
		return "", err
	}
	id = string(raw)
	if n.Recipient == nil && n.ReplyTo == "" && n.Class != notifiers.Approval {
		s.opens(ctx, n, ref, id, m)
	}
	if n.Kind == completed && n.IncidentKey != "" {
		s.keep(ctx, "analysis/"+digest(n.IncidentKey), id, m, "an analysis is posted and will not be edited: what comes after it is a message of its own")
	}
	s.edits(ctx, n)
	return id, nil
}

// message is n in the form of chat.
func message(n notifiers.Notification) *chatsurfaces.OutboundMessage {
	m := &chatsurfaces.OutboundMessage{Look: chatsurfaces.Notice, Pillar: cmp.Or(n.Pillar, fallback), Title: n.Title, Text: n.Body}
	if len(m.Text) > maxBody {
		m.Text = strings.ToValidUTF8(m.Text[:maxBody], "") + "\n[cut]"
	}
	if n.IncidentKey != "" {
		m.Fields = append(m.Fields, chatsurfaces.Field{Name: "incident", Value: n.IncidentKey})
	}
	if n.Severity != "" {
		m.Fields = append(m.Fields, chatsurfaces.Field{Name: "severity", Value: n.Severity})
	}
	for _, f := range n.Fields {
		if !slices.ContainsFunc(m.Fields, func(o chatsurfaces.Field) bool { return o.Name == f.Name && o.Value == f.Value }) {
			m.Fields = append(m.Fields, chatsurfaces.Field(f))
		}
	}
	for _, a := range n.Actions {
		x := action(a, n.Kind)
		if slices.ContainsFunc(n.Actions, func(b notifiers.Action) bool {
			return a.Kind == notifiers.Catalogue && b.Name == a.Name && b.Ref != a.Ref
		}) {
			x.Label += " on " + a.Ref[strings.LastIndex(a.Ref, "/")+1:] // which of the two the button is for
		}
		m.Actions = append(m.Actions, x)
	}
	return m
}

// action is the button of a step: ack is paging, investigate the incidents, and request the approval surface.
func action(a notifiers.Action, kind string) chatsurfaces.Action {
	switch a.Kind {
	case notifiers.Ack:
		return chatsurfaces.Action{Verb: "ack", Ref: a.Ref, Label: "Ack"}
	case notifiers.Investigate:
		if kind == completed || kind == joined {
			return chatsurfaces.Action{Verb: "investigate", Ref: a.Ref, Label: "Investigate again"}
		}
		return chatsurfaces.Action{Verb: "investigate", Ref: a.Ref, Label: "Investigate"}
	}
	label := []rune(strings.ReplaceAll(a.Name, "-", " "))
	return chatsurfaces.Action{Verb: "request", Ref: a.Name + "|" + a.Ref, Label: strings.ToUpper(string(label[:1])) + string(label[1:]), Confirm: true}
}

// kept is a message and where it stands, kept so that a later notice can edit it in place.
type kept struct {
	ID      string                       `json:"id"`
	Message chatsurfaces.OutboundMessage `json:"message"`
}

func (s *sender) keep(ctx context.Context, k, id string, m *chatsurfaces.OutboundMessage, why string) {
	raw, err := json.Marshal(kept{id, *m})
	if err == nil {
		err = s.kv.Set(ctx, k, raw, remember)
	}
	if err != nil {
		s.log.WarnContext(ctx, why, "error", err)
	}
}

// uncovered writes the line on what came after the analysis into its message (06-c3-chatops-oncall.md 3.1).
func (s *sender) uncovered(ctx context.Context, n notifiers.Notification, m *chatsurfaces.OutboundMessage) (id string, edited bool, err error) {
	raw, found, err := s.kv.Get(ctx, "analysis/"+digest(n.IncidentKey))
	if err != nil || !found {
		return "", false, err
	}
	var a kept
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", false, nil
	}
	ref, err := place(a.ID)
	if err != nil {
		return "", false, nil
	}
	whole := a.Message.Clone()
	whole.Key, whole.Text, whole.Actions = m.Key, whole.Text+"\n\n"+m.Text, m.Actions
	if len(whole.Text) > chatsurfaces.MaxText {
		return "", false, nil
	}
	return a.ID, true, s.chat.UpdateMessage(ctx, surface, ref, whole)
}

// edits writes the state and buttons of an acknowledged page or a finished incident into its root.
func (s *sender) edits(ctx context.Context, n notifiers.Notification) {
	has := func(kind string) bool { return n.Kind == kind || slices.Contains(n.Folded, kind) }
	var state string
	switch {
	case has(incidents.TopicMerged):
		state = "Merged: "
	case has(incidents.TopicResolved):
		state = "Resolved: "
	case has(oncallproviders.TopicAcked):
		state = "Acknowledged: "
	}
	if state == "" || n.IncidentKey == "" || n.ReplyTo == "" {
		return
	}
	end := state == "Resolved: " || state == "Merged: "
	raw, found, err := s.kv.Get(ctx, "root/"+digest(n.IncidentKey))
	if err != nil || !found {
		if err != nil {
			s.log.WarnContext(ctx, "a root is not read and its state is not edited", "error", err)
		}
		return
	}
	var r kept
	if json.Unmarshal(raw, &r) != nil || r.ID != n.ReplyTo { // the root of a later incident on the entity
		return
	}
	ref, _ := place(r.ID) // which Send has read
	m := r.Message.Clone()
	was := strings.HasPrefix(m.Title, "Resolved: ") || strings.HasPrefix(m.Title, "Merged: ")
	m.Title = state + strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(m.Title, "Acknowledged: "), "Resolved: "), "Merged: ")
	if was && !end {
		return // a redelivered acknowledgement does not undo the end
	}
	m.Actions = slices.DeleteFunc(m.Actions, func(a chatsurfaces.Action) bool {
		return a.Verb == "ack" || end && (a.Verb == "investigate" || a.Verb == "request")
	})
	if err := s.chat.UpdateMessage(ctx, surface, ref, m); err != nil {
		s.log.WarnContext(ctx, "the notice is posted and the root is not edited", "error", err)
		return
	}
	s.keep(ctx, "root/"+digest(n.IncidentKey), r.ID, m, "the root is edited and its message is not kept")
}

// opens writes the thread that the first message of an incident begins, so that a question there is one on it.
func (s *sender) opens(ctx context.Context, n notifiers.Notification, ref *chatsurfaces.MessageRef, id string, m *chatsurfaces.OutboundMessage) {
	at := ref.At
	at.Thread = cmp.Or(at.Thread, ref.ID)
	t := chatsurfaces.Thread{Pillar: n.Pillar}
	for _, a := range n.Actions {
		if a.Kind != notifiers.Catalogue {
			t.Subject = incidents.Subject(a.Ref)
		}
	}
	if n.IncidentKey != "" {
		s.keep(ctx, "root/"+digest(n.IncidentKey), id, m, "a root is posted and its state will not be edited")
	}
	if err := s.chat.SetSession(ctx, surface, at, "", t); err != nil {
		s.log.WarnContext(ctx, "a question under a notice will not know its incident", "error", err)
	}
}

func place(id string) (*chatsurfaces.MessageRef, error) {
	var ref chatsurfaces.MessageRef
	if err := json.Unmarshal([]byte(id), &ref); err != nil || ref.ID == "" || ref.At.Channel == "" {
		return nil, errors.New("notifier-slack: the message that this one belongs to has an id of another notifier")
	}
	return &ref, nil
}

func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}
