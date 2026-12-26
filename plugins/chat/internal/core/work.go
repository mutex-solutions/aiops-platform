// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
)

// What a person is told where nothing is done.
const (
	sayExternal   = "This is not permitted for external members."
	sayLink       = "I do not know your account. Link it first, then try again."
	sayVerify     = "This decides something. Sign in to link your account first, then try again."
	sayDenied     = "You do not have the role for this."
	sayNotEnabled = "This is not enabled in this profile."
	sayFailed     = "This did not work. Try again, or use the API or aiopsctl."
	sayTooLate    = "This waited for two days and is given up. Try again."
)

// patience is how long a command that fails runs again before the person hears of it.
const patience = 10 * time.Minute

// work is one attempt of the job of an envelope. What do made of it is written before the job ends, so an
// envelope that comes again, and an attempt that could not write its line, does nothing a second time.
func (d *dispatcher) work(ctx context.Context, j jobs.Job, do func(context.Context, *held, *chatsurfaces.Interaction) error) error {
	leave, ok := d.act.Enter()
	if !ok {
		return errors.New("chat: the row unloads")
	}
	defer leave()
	var h held
	err := json.Unmarshal(j.Payload, &h)
	if err == nil {
		err = h.Envelope.Check()
	}
	if err != nil {
		d.log.ErrorContext(ctx, "a job holds no envelope, and is dropped", "kind", j.Kind, "error", err)
		return nil
	}
	in := &h.Envelope
	ctx = context.WithValue(ctx, senderKey{}, sender{d, chatsurfaces.Sender{Surface: h.Surface, At: in.At, Person: in.Person}})
	age := d.clk.Now().Sub(h.Received)
	line := chatsurfaces.Interaction{Key: in.Key, Kind: in.Kind, At: in.At, Person: in.Person.ID, Verb: in.Verb, Ref: in.Ref, Received: h.Received}
	line.At.Back = "" // it answers this one envelope, and the line is kept
	ran := "ran/" + mark(h.Surface, in.Key)
	was, done, err := read[chatsurfaces.Interaction](ctx, d.kv, ran)
	switch {
	case err != nil:
	case done:
		line = was
	case age > keep:
		d.log.WarnContext(ctx, "an envelope is given up", "surface", h.Surface, "kind", in.Kind, "age", age)
		line.Outcome = chatsurfaces.Failed
		d.ended.Record(ctx, 1, h.Surface, string(in.Kind), string(line.Outcome))
		err = d.tells(ctx, &h, "late", sayTooLate)
	default:
		if err = do(ctx, &h, &line); err == nil {
			err = write(ctx, d.kv, ran, line, remember)
		}
		if err == nil {
			d.ended.Record(ctx, 1, h.Surface, string(in.Kind), string(line.Outcome))
		}
	}
	if err == nil {
		err = d.call(ctx, h.Surface, func(ctx context.Context, s surface) error { return s.Record(ctx, &line) })
	}
	if err != nil && age > keep {
		d.log.WarnContext(ctx, "nobody hears of an envelope", "surface", h.Surface, "error", err)
		return nil
	}
	return d.again(ctx, &h, age, err)
}

// again is what a job answers for err: it runs again soon and, the older the envelope, the less often. An
// attempt that its own end stopped is not counted by the provider.
func (d *dispatcher) again(ctx context.Context, h *held, age time.Duration, err error) error {
	if _, snoozed := jobs.Snoozed(err); err == nil || snoozed || ctx.Err() != nil || d.act.Std().Err() != nil {
		return err
	}
	wait := min(max(age/4, 2*time.Second), time.Minute)
	if later := (*chatsurfaces.Later)(nil); errors.As(err, &later) {
		wait = max(later.After, time.Second)
	}
	d.log.WarnContext(ctx, "the work on an envelope failed and runs again", "surface", h.Surface, "kind", h.Envelope.Kind, "in", wait, "error", err)
	return jobs.SnoozeFor(wait)
}

// base is the prefix of the keys of what is posted for an envelope.
func (h *held) base() string { return mark(h.Surface, h.Envelope.Key) }

// tells posts a word that the person alone sees.
func (d *dispatcher) tells(ctx context.Context, h *held, suffix, text string) error {
	in := &h.Envelope
	_, err := registry{d}.Post(ctx, h.Surface, &chatsurfaces.OutboundMessage{Key: h.base() + "/" + suffix, At: in.At, Look: chatsurfaces.Notice, To: in.Person.ID, Only: []string{in.Person.ID}, Text: text})
	return err
}

// refuses ends the work with a word on why.
func (d *dispatcher) refuses(ctx context.Context, h *held, line *chatsurfaces.Interaction, text string) error {
	line.Outcome = chatsurfaces.Refused
	return d.tells(ctx, h, "refused", text)
}

// who asks the provider of identities who sent the envelope of ctx, and authz whether that person has p in
// the tenant now. no is why not, in a word for the person. An error is no answer: the job asks again.
func (d *dispatcher) who(ctx context.Context, h *held, p tenants.Permission, verified bool) (by identities.Caller, no string, err error) {
	if h.Envelope.Person.External {
		d.log.InfoContext(ctx, "an external person is refused", "surface", h.Surface, "kind", h.Envelope.Kind, "verb", h.Envelope.Verb)
		return by, sayExternal, nil
	}
	// The request says nothing: a verifier reads the sender from ctx, by Registry.Sender.
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if err != nil {
		return by, "", err
	}
	by, err = d.ids.Verify(ctx, r)
	switch {
	case ctx.Err() != nil:
		return by, "", ctx.Err()
	case errors.Is(err, identities.ErrRejected) || err == nil && by.Tenant() != tenantOf(ctx):
		return identities.Caller{}, sayLink, nil
	case err != nil:
		return by, "", err
	case verified && !by.Verified():
		return by, sayVerify, nil
	case p == "":
		return by, "", nil
	}
	if err := d.authz.Check(ctx, by.Subject(), p); errors.Is(err, tenants.ErrDenied) {
		return by, sayDenied, nil
	} else if err != nil {
		return by, "", err
	}
	return by, "", nil
}

// event does what a command, a click or a stop asks for.
func (d *dispatcher) event(ctx context.Context, h *held, line *chatsurfaces.Interaction) error {
	in := &h.Envelope
	if in.Kind == chatsurfaces.Stop {
		by, no, err := d.who(ctx, h, tenants.ChatAsk, false)
		line.Subject = by.Subject()
		if err != nil {
			return err
		}
		if no != "" {
			return d.refuses(ctx, h, line, no)
		}
		// The turns read it, those that wait and those that run in another process.
		if err := write(ctx, d.kv, stopKey(h), h.Received, keep+time.Hour); err != nil {
			return err
		}
		line.Outcome = chatsurfaces.Done
		return registry{d}.SetSession(ctx, h.Surface, in.At, in.Person.ID, chatsurfaces.Thread{State: chatsurfaces.Active})
	}
	if err := d.trees(ctx); err != nil {
		return err
	}
	e, err := d.commands.Lookup(ctx, in.Verb)
	if errors.Is(err, tenants.ErrUnknown) || errors.Is(err, tenants.ErrDisabled) || errors.Is(err, tenants.ErrNotMounted) {
		return d.refuses(ctx, h, line, sayNotEnabled)
	}
	if err != nil {
		return err
	}
	by, no, err := d.who(ctx, h, e.Value.Permission, e.Value.Verified)
	line.Subject = by.Subject()
	if err != nil {
		return err
	}
	if no == sayLink && e.Value.Unlinked {
		no = ""
	}
	if no != "" {
		return d.refuses(ctx, h, line, no)
	}
	inv := &chatsurfaces.Invocation{Key: in.Key, Surface: h.Surface, Kind: in.Kind, At: in.At, Person: in.Person, By: by, Verb: in.Verb, Ref: in.Ref, Text: in.Text, Message: in.Message, Received: h.Received}
	var reply *chatsurfaces.Reply
	var refused *chatsurfaces.Refusal
	within, stop := guard.While(ctx, e.Std, d.act.Std())
	defer stop()
	if err := d.runs.Do(within, tenantOf(ctx), cmp.Or(e.Row, e.Name), e.Enter, func(ctx context.Context) (err error) {
		if reply, err = e.Value.Run(ctx, inv); errors.As(err, &refused) {
			return nil
		}
		return err
	}, "verb", in.Verb); err != nil {
		if ctx.Err() != nil || d.clk.Now().Sub(h.Received) < patience {
			return fmt.Errorf("the command %q: %w", in.Verb, err)
		}
		d.log.ErrorContext(ctx, "a command is given up", "verb", in.Verb, "error", err)
		line.Outcome = chatsurfaces.Failed
		return d.tells(ctx, h, "failed", sayFailed)
	}
	if refused != nil {
		return d.refuses(ctx, h, line, cmp.Or(refused.Text, sayDenied))
	}
	line.Outcome = chatsurfaces.Done
	if reply == nil {
		return nil
	}
	if reply.Message != nil {
		m := reply.Message.Clone()
		m.Key = cmp.Or(m.Key, h.base()+"/reply")
		if m.At == (chatsurfaces.Place{}) && m.Pillar == "" {
			m.At = in.At
		}
		if _, err := (registry{d}).Post(ctx, h.Surface, m); err != nil {
			return d.odd(ctx, h, line, err)
		}
	}
	if reply.Ask != nil {
		if _, no, err := d.who(ctx, h, tenants.ChatAsk, false); err != nil {
			return err
		} else if no != "" {
			return d.refuses(ctx, h, line, no)
		}
		q := held{h.Surface, chatsurfaces.InboundEnvelope{Key: "ask-" + h.base(), Kind: chatsurfaces.Question, At: in.At, Person: in.Person, Pillar: reply.Ask.Pillar, Text: reply.Ask.Text}, h.Received}
		if err := q.Envelope.Check(); err != nil {
			return d.odd(ctx, h, line, err)
		}
		return d.enqueue(ctx, q)
	}
	return nil
}

// odd ends the work where a command replied with what cannot be sent, which no other attempt cures.
func (d *dispatcher) odd(ctx context.Context, h *held, line *chatsurfaces.Interaction, err error) error {
	if !errors.Is(err, chatsurfaces.ErrMessage) && !errors.Is(err, chatsurfaces.ErrEnvelope) {
		return err
	}
	d.log.ErrorContext(ctx, "a command replied with what is no message", "verb", h.Envelope.Verb, "error", err)
	line.Outcome = chatsurfaces.Failed
	return d.tells(ctx, h, "failed", sayFailed)
}
