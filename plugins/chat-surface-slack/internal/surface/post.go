// SPDX-License-Identifier: Apache-2.0

package surface

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/chat-surface-slack/internal/slackapi"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

const (
	patience = 3 * time.Second  // that a call waits for its turn in a channel; for longer the job comes again
	rearm    = 45 * time.Minute // after which a conversation is shown to go on again: Slack gives up after an hour
	refresh  = 2 * time.Second  // between two edits of a message that grows where Slack has no stream
	piece    = 3000             // characters of one call that adds to a stream
	stream   = 11000            // characters of one stream, of which Slack ends one at 12000 or ten minutes
	edits    = 5                // of a message that grows by edits
	maxTitle = 200              // characters that Slack takes for a name
)

// noStream are the words of Slack for a workspace, a plan or a channel with no streams.
func noStream() []string {
	return []string{"feature_disabled", "messages_tab_disabled", "message_limit_exceeded", "enterprise_is_restricted", "channel_type_not_supported", "invalid_thread_ts", "not_allowed_token_type", "missing_scope", "unknown_method"}
}

// noChannel are those for a channel that the app cannot write to.
func noChannel() []string {
	return []string{"not_in_channel", "channel_not_found", "user_not_in_channel", "is_archived", "restricted_action"}
}

// turn waits until the channel takes one more message, and keeps when the next one may come. The time is in
// kv, so every process heeds it.
//
// ponytail: kv has no compare and set, so two processes at the same moment may take one turn. Slack then
// answers 429, which puts the later one off. A lock per channel is the cure where that shows.
func (s *surface) turn(ctx context.Context, at chatsurfaces.Place) error {
	key := paceKey(at)
	done, err := s.turns.Take(ctx, key)
	if err != nil {
		return err
	}
	defer done()
	now, next := s.clk.Now(), time.Time{}
	raw, found, err := s.kv.Get(ctx, key)
	if err != nil {
		return err
	}
	if found {
		if err := next.UnmarshalText(raw); err != nil {
			next = now
		}
	}
	wait := next.Sub(now)
	if wait > patience {
		return &chatsurfaces.Later{After: wait}
	}
	if wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
		now = next
	}
	return s.holds(ctx, at, now.Add(s.cfg.Pace))
}

func paceKey(at chatsurfaces.Place) string { return "pace/" + at.Installation + "/" + at.Channel }

// holds keeps until when a channel takes no message.
func (s *surface) holds(ctx context.Context, at chatsurfaces.Place, until time.Time) error {
	raw, err := until.UTC().MarshalText()
	if err != nil {
		return err
	}
	return s.kv.Set(ctx, paceKey(at), raw, max(until.Sub(s.clk.Now()), 0)+time.Minute)
}

// says makes one call that puts a message into the channel at, in its turn.
func (s *surface) says(ctx context.Context, at chatsurfaces.Place, method string, call func() error) error {
	if err := s.turn(ctx, at); err != nil {
		return err
	}
	err := call()
	s.count(ctx, method, err)
	if l := (*slackapi.Limited)(nil); errors.As(err, &l) {
		if kept := s.holds(ctx, at, s.clk.Now().Add(l.After)); kept != nil {
			s.log.WarnContext(ctx, "how long Slack wants a channel left alone is not kept", "error", kept)
		}
	}
	return later(err)
}

// Post implements chatsurfaces.Surface.
func (s *surface) Post(ctx context.Context, m *chatsurfaces.OutboundMessage) (ref *chatsurfaces.MessageRef, err error) {
	err = s.within(ctx, func(ctx context.Context) error {
		at, person, err := s.place(ctx, m)
		if err != nil {
			return err
		}
		in, api, err := s.api(ctx, at)
		if err != nil {
			return err
		}
		if person != "" {
			if at.Channel, err = api.Direct(ctx, person); err != nil {
				s.count(ctx, "conversations.open", err)
				return later(err)
			}
		}
		out, err := s.shown(ctx, in, m)
		if err != nil {
			return err
		}
		to, err := s.at(ctx, api, in, at, m.To)
		if err != nil {
			return err
		}
		back := at.Back
		at.Back = ""
		ref = &chatsurfaces.MessageRef{At: at}
		switch {
		case len(m.Only) > 0 && !direct(at.Channel):
			for _, user := range m.Only {
				err := s.says(ctx, at, "chat.postEphemeral", func() (err error) { ref.ID, err = api.Whisper(ctx, to, user, out); return err })
				if slackapi.Is(err, noChannel()...) && back != "" {
					ref.ID, err = "answer", s.answers(ctx, api, back, true, out)
				}
				if err != nil {
					return err
				}
			}
			return nil
		case m.Look == chatsurfaces.Answer && at.Thread != "" && m.To != "" && len(m.Actions) == 0:
			ref.ID, err = s.grows(ctx, api, in, at, to, m, out)
			return err
		}
		err = s.says(ctx, at, "chat.postMessage", func() (err error) { ref.ID, err = api.Post(ctx, to, out); return err })
		if slackapi.Is(err, noChannel()...) && back != "" {
			ref.ID, err = "answer", s.answers(ctx, api, back, false, out)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return ref, nil
}

func (s *surface) answers(ctx context.Context, api *slackapi.Client, back string, alone bool, m *slackapi.Message) error {
	err := api.Answer(ctx, back, alone, m)
	s.count(ctx, "response_url", err)
	return later(err)
}

// place returns where m goes: where it says, else to the one person whom it is for, or to the channel that
// the tenant binds to its pillar.
func (s *surface) place(ctx context.Context, m *chatsurfaces.OutboundMessage) (at chatsurfaces.Place, person string, err error) {
	if m.At.Channel != "" {
		return m.At, "", nil
	}
	err = s.db.InTx(ctx, func(tx sql.Tx) error {
		bound, err := sql.ExecList(ctx, tx, listPlaces, ofPillar{m.Pillar})
		if err != nil {
			return err
		}
		if len(m.Only) != 1 {
			if len(bound) == 0 {
				return fmt.Errorf("%w: %s", chatsurfaces.ErrNoPlace, m.Pillar)
			}
			at = chatsurfaces.Place{Installation: bound[0].ID, Channel: bound[0].Channel}
			return nil
		}
		person = m.Only[0]
		held, err := s.held(ctx, tx)
		if err != nil {
			return err
		}
		for _, id := range held { // the id of a person is one of a workspace
			if at.Installation == "" {
				at.Installation = id
			}
			if _, found, err := find(ctx, tx, getLink, ofUser{id, person}); err != nil {
				return err
			} else if found {
				at.Installation = id
				return nil
			}
		}
		if at.Installation == "" {
			return fmt.Errorf("%w: the tenant has no workspace", chatsurfaces.ErrNoPlace)
		}
		return nil
	})
	return at, person, err
}

// at is a place in the words of the API. An app of an organisation says which workspace it means: that of
// the person whom the message is for.
func (s *surface) at(ctx context.Context, api *slackapi.Client, in installation, at chatsurfaces.Place, user string) (slackapi.At, error) {
	out := slackapi.At{Channel: at.Channel, Thread: at.Thread}
	if !in.Org || user == "" {
		return out, nil
	}
	p, err := api.Person(ctx, user)
	s.count(ctx, "users.info", err)
	out.Team = p.Team
	return out, later(err)
}

// shown is what a reader sees of m. The name that it is posted under says whose agent speaks, so that a
// person can choose another one.
func (s *surface) shown(ctx context.Context, in installation, m *chatsurfaces.OutboundMessage) (*slackapi.Message, error) {
	out := &slackapi.Message{Title: m.Title, Text: m.Text, Aside: m.Look == chatsurfaces.Finding}
	if m.Pillar != "" {
		out.As = "AIOps " + m.Pillar
		if m.Look == chatsurfaces.Answer {
			out.Title = strings.TrimSpace("[" + m.Pillar + "] " + m.Title)
		}
	}
	for _, f := range m.Fields {
		out.Lines = append(out.Lines, slackapi.Line(f))
	}
	for _, a := range m.Actions {
		step := slackapi.Step{Verb: a.Verb, Ref: a.Ref, Label: a.Label, URL: a.URL, Confirm: a.Confirm}
		for _, f := range a.Form {
			step.Form = append(step.Form, slackapi.Input(f))
		}
		if a.Permission != "" {
			var err error
			if step.Only, err = s.may(ctx, in, a); err != nil {
				return nil, err
			}
		}
		out.Steps = append(out.Steps, step)
	}
	return out, nil
}

// may returns the persons with a verified link who hold what a step asks for, but for the one who may not
// take it. With none everybody sees the step, and who takes it is told what is missing.
func (s *surface) may(ctx context.Context, in installation, a chatsurfaces.Action) (out []string, err error) {
	var held []userLink
	if err := s.db.InTx(ctx, func(tx sql.Tx) (err error) {
		held, err = sql.ExecList(ctx, tx, listLinks, ofVerified{in.ID, true})
		return err
	}); err != nil {
		return nil, err
	}
	for _, l := range held {
		if l.Account != a.Except && s.authz.Check(ctx, l.Account, a.Permission) == nil {
			out = append(out, l.User)
		}
	}
	return out, nil
}

// grows posts an answer piece by piece: as a stream and, where the workspace has none, as a message that is
// edited. An attempt that ended in the middle left its stream on record, which is closed first.
func (s *surface) grows(ctx context.Context, api *slackapi.Client, in installation, at chatsurfaces.Place, to slackapi.At, m *chatsurfaces.OutboundMessage, whole *slackapi.Message) (first string, err error) {
	if err := s.closes(ctx, api, at); err != nil {
		return "", err
	}
	text := "**" + whole.Title + "**\n\n" + whole.Text
	for _, l := range whole.Lines {
		text += "\n\n" + l.Name + ": " + l.Value
	}
	for _, part := range slackapi.Pieces(text, stream) {
		pieces, ts := slackapi.Pieces(part, piece), ""
		err := s.says(ctx, at, "chat.startStream", func() (err error) {
			ts, err = api.Start(ctx, to, m.To, cmp.Or(to.Team, in.Team), whole.As, pieces[0])
			return err
		})
		if first == "" && slackapi.Is(err, noStream()...) {
			s.log.InfoContext(ctx, "the workspace has no streams, and the answer is a message that is edited", "installation", in.ID, "error", err)
			return s.edited(ctx, api, at, to, whole)
		}
		if err != nil {
			return "", err
		}
		first = cmp.Or(first, ts)
		if err := s.streams(ctx, at, ts); err != nil {
			return "", err
		}
		for _, p := range pieces[1:] {
			err := api.Grow(ctx, to.Channel, ts, p)
			s.count(ctx, "chat.appendStream", err)
			if err != nil {
				return "", later(err)
			}
		}
		if err := s.closes(ctx, api, at); err != nil {
			return "", err
		}
	}
	return first, nil
}

// edited is grows with a message that Slack does not stream.
func (s *surface) edited(ctx context.Context, api *slackapi.Client, at chatsurfaces.Place, to slackapi.At, whole *slackapi.Message) (ts string, err error) {
	pieces := slackapi.Pieces(whole.Text, max(piece, len([]rune(whole.Text))/edits+1))
	if len(pieces) == 0 {
		pieces = []string{""}
	}
	part := *whole
	part.Text, part.Lines = "", nil
	for i, p := range pieces {
		if part.Text += p; i == len(pieces)-1 {
			part.Lines = whole.Lines
		}
		if i == 0 {
			err = s.says(ctx, at, "chat.postMessage", func() (err error) { ts, err = api.Post(ctx, to, &part); return err })
		} else {
			select {
			case <-time.After(refresh):
			case <-ctx.Done():
				return "", ctx.Err()
			}
			err = s.says(ctx, at, "chat.update", func() error { return api.Update(ctx, to, ts, &part) })
		}
		if err != nil {
			return "", err
		}
	}
	return ts, nil
}

// threadOf changes the row of a conversation, and makes it where there is none.
func (s *surface) threadOf(ctx context.Context, at chatsurfaces.Place, do func(t *thread, found bool)) (out thread, found bool, err error) {
	err = s.db.InTx(ctx, func(tx sql.Tx) (err error) {
		if out, found, err = find(ctx, tx, getThread, ofThread{at.Installation, at.Channel, at.Thread}); err != nil {
			return err
		}
		out.ID, out.Channel, out.Thread = at.Installation, at.Channel, at.Thread
		do(&out, found)
		return change(ctx, tx, putThread, out)
	})
	return out, found, err
}

// streams keeps the stream that is open in a conversation, "" for none.
func (s *surface) streams(ctx context.Context, at chatsurfaces.Place, ts string) error {
	_, _, err := s.threadOf(ctx, at, func(t *thread, _ bool) { t.Stream = ts })
	return err
}

// closes ends the stream that is open in a conversation.
func (s *surface) closes(ctx context.Context, api *slackapi.Client, at chatsurfaces.Place) error {
	var open string
	if err := s.db.InTx(ctx, func(tx sql.Tx) error {
		t, _, err := find(ctx, tx, getThread, ofThread{at.Installation, at.Channel, at.Thread})
		open = t.Stream
		return err
	}); err != nil || open == "" {
		return err
	}
	err := api.Stop(ctx, at.Channel, open)
	s.count(ctx, "chat.stopStream", err)
	if err != nil && !slackapi.Is(err, "message_not_in_streaming_state", "message_not_found", "channel_not_found") {
		return later(err)
	}
	return s.streams(ctx, at, "")
}

// UpdateMessage implements chatsurfaces.Surface.
func (s *surface) UpdateMessage(ctx context.Context, ref *chatsurfaces.MessageRef, m *chatsurfaces.OutboundMessage) error {
	return s.within(ctx, func(ctx context.Context) error {
		in, api, err := s.api(ctx, ref.At)
		if err != nil {
			return err
		}
		out, err := s.shown(ctx, in, m)
		if err != nil {
			return err
		}
		to, err := s.at(ctx, api, in, ref.At, m.To)
		if err != nil {
			return err
		}
		return s.says(ctx, ref.At, "chat.update", func() error { return api.Update(ctx, to, ref.ID, out) })
	})
}

// SetSession implements chatsurfaces.Surface. Slack hears of a state when it changes and, while a turn goes
// on, before it would take the turn for dead: one call each. A workspace with no agent sessions shows none,
// and the conversation goes on without.
func (s *surface) SetSession(ctx context.Context, at chatsurfaces.Place, person string, t chatsurfaces.Thread) error {
	at.Back = ""
	return s.within(ctx, func(ctx context.Context) error {
		_, api, err := s.api(ctx, at)
		if err != nil || !talk(at) {
			return err
		}
		now := stored(s.clk.Now())
		shows, open := false, ""
		row, _, err := s.threadOf(ctx, at, func(r *thread, _ bool) {
			shows = t.State != "" && (string(t.State) != r.State || r.Rearm != nil && !now.Before(*r.Rearm))
			r.State, r.Pillar = cmp.Or(string(t.State), r.State), cmp.Or(t.Pillar, r.Pillar)
			r.Incident, r.Run = cmp.Or(t.Subject, r.Incident), cmp.Or(t.Run, r.Run)
			if open = r.Stream; shows {
				r.Rearm = nil
				if t.State == chatsurfaces.Processing {
					next := now.Add(rearm)
					r.Rearm = &next
				}
			}
		})
		if err != nil {
			return err
		}
		if t.Pillar != "" && direct(at.Channel) && person != "" {
			if err := s.db.InTx(ctx, func(tx sql.Tx) error {
				return change(ctx, tx, keepPillar, userPillar{at.Installation, person, t.Pillar})
			}); err != nil {
				return err
			}
		}
		if open != "" && t.State == chatsurfaces.Active {
			if err := s.closes(ctx, api, at); err != nil {
				return err
			}
		}
		if !shows || at.Thread == "" {
			return nil
		}
		to, title := slackapi.At{Channel: at.Channel, Thread: at.Thread}, ""
		if t.Title != "" && row.Run == "" { // a new conversation: the name that a person gives it later stays
			title = "[" + row.Pillar + "] " + t.Title
			if r := []rune(title); len(r) > maxTitle {
				title = string(r[:maxTitle])
			}
		}
		err = api.Status(ctx, to, string(t.State), person, title)
		s.count(ctx, "agents.sessions.setStatus", err)
		if err == nil && title != "" {
			err = api.Rename(ctx, to, title)
			s.count(ctx, "agents.sessions.rename", err)
		}
		if err != nil {
			s.log.DebugContext(ctx, "Slack does not show the state of a conversation", "installation", at.Installation, "state", t.State, "error", err)
		}
		return ctx.Err()
	})
}

// held returns the installations that the tenant of ctx has: its own first, and those of a grant.
func (s *surface) held(ctx context.Context, tx sql.Tx) (out []string, err error) {
	tenant := tenantOf(ctx)
	own, err := sql.ExecList(ctx, tx, listOwned, ofOwner{tenant})
	if err != nil {
		return nil, err
	}
	granted, err := sql.ExecList(ctx, tx, listGranted, ofStatus{approved})
	for _, in := range own {
		out = append(out, in.ID)
	}
	for _, g := range granted { // no operation takes a tenant from its caller, so this one picks its own
		if g.Tenant == tenant && !slices.Contains(out, g.ID) {
			out = append(out, g.ID)
		}
	}
	return out, err
}
