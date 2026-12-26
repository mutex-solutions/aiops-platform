// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	routing "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	look     = time.Second      // between two looks for a stop, while a run goes on
	beat     = 10 * time.Minute // between two signs of life of a conversation: a service may give up after an hour
	maxTitle = 80               // characters
)

// questions has the runs of agents, on the sub-fiber c that needs harnesses and routing.
type questions struct {
	*dispatcher
	c      *kernel.Context
	runs   harnesses.Registry
	routes routing.Routing
}

// stopKey is the entry that has the time of the last stop of a conversation.
//
// A stop ends the turns by this entry, and not by a cancel of their jobs: kv lists no jobs of a place, and a
// job that is cancelled writes no line and leaves the conversation as it is.
func stopKey(h *held) string {
	at := h.Envelope.At
	return "stop/" + mark(h.Surface, at.Installation, at.Channel, at.Thread)
}

// stopped reports whether a person stopped the conversation since h came.
func (d *dispatcher) stopped(ctx context.Context, h *held) (bool, error) {
	at, found, err := read[time.Time](ctx, d.kv, stopKey(h))
	return found && !at.Before(h.Received), err
}

// turn is one attempt of a question: one run of the kind ask, whose findings and answer go back to the
// conversation. The run has an id that the envelope gives, so an attempt after the end of a process goes on
// with the run and not with another one.
func (q questions) turn(ctx context.Context, h *held, line *chatsurfaces.Interaction) error {
	in, r := &h.Envelope, registry{q.dispatcher}
	sum := sha256.Sum256([]byte(in.Text))
	line.Question = hex.EncodeToString(sum[:])
	over := func() error {
		line.Outcome = chatsurfaces.Stopped
		return r.SetSession(ctx, h.Surface, in.At, in.Person.ID, chatsurfaces.Thread{State: chatsurfaces.Active})
	}
	by, no, err := q.who(ctx, h, tenants.ChatAsk, false)
	line.Subject = by.Subject()
	if err != nil {
		return err
	}
	if no != "" {
		return q.refuses(ctx, h, line, no)
	}
	if stopped, err := q.stopped(ctx, h); err != nil {
		return err
	} else if stopped {
		return over()
	}
	task, err := q.task(ctx, h, by.Subject())
	if errors.Is(err, routing.ErrPillar) {
		return q.refuses(ctx, h, line, fmt.Sprintf("There is no agent %q for questions. %s", in.Pillar, sayNotEnabled))
	}
	if err != nil {
		return err
	}
	g, _ := q.comp.Committed(composition.ScopeProcess)
	if _, _, err := harnesses.PillarOf(g, task.Agent, task.Kind); errors.Is(err, harnesses.ErrTask) {
		return q.refuses(ctx, h, line, fmt.Sprintf("There is no agent %q for questions. %s", task.Agent, sayNotEnabled))
	}
	title, err := q.title(ctx, in.Text)
	if err != nil {
		return err
	}
	if err := r.SetSession(ctx, h.Surface, in.At, in.Person.ID, chatsurfaces.Thread{State: chatsurfaces.Processing, Pillar: task.Agent, Title: title}); err != nil {
		return err
	}
	res, cites, stopped, err := q.play(ctx, h, task)
	var w *harnesses.Wait
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case stopped:
		return over()
	case errors.As(err, &w):
		return q.waits(ctx, h, w, task.Subject)
	case errors.Is(err, harnesses.ErrTask) || errors.Is(err, harnesses.ErrNotFound):
		q.log.ErrorContext(ctx, "a question is no task", "run", task.Run, "error", err)
		line.Outcome = chatsurfaces.Failed
		err = q.tells(ctx, h, "failed", sayFailed)
		return errors.Join(err, r.SetSession(ctx, h.Surface, in.At, in.Person.ID, chatsurfaces.Thread{State: chatsurfaces.Active}))
	case err != nil:
		return err
	case res.StoppedBy == harnesses.Cancelled:
		return errors.New("the run was cut, as by a restart of its provider")
	}
	m := answer(res, cites)
	m.Key, m.At, m.Pillar, m.To = h.base()+"/answer", in.At, task.Agent, in.Person.ID
	if _, err := r.Post(ctx, h.Surface, m); err != nil {
		return err
	}
	line.Outcome = chatsurfaces.Incomplete
	end := chatsurfaces.Thread{State: chatsurfaces.Active}
	if res.Answer != nil {
		end.Run = res.Run
		if !res.StoppedBy.Partial() {
			line.Outcome = chatsurfaces.Answered
		}
	}
	return r.SetSession(ctx, h.Surface, in.At, in.Person.ID, end)
}

// task returns the task of h: that of the run which an earlier attempt began, or a new one. The pillar is the
// first that the person, the conversation, the channel or the installation gives and that the composition
// has, as routing says (06-c3-chatops-oncall.md section 5.3).
func (q questions) task(ctx context.Context, h *held, actor string) (*harnesses.Task, error) {
	run := ""
	for n := 0; ; n++ { // one that was cut is asked anew, under another id
		run = fmt.Sprintf("run-%s-%d", h.base(), n)
		rec, err := q.runs.Get(ctx, run)
		if errors.Is(err, harnesses.ErrNotFound) {
			break
		}
		if err != nil {
			return nil, err
		}
		if rec.Result.StoppedBy != harnesses.Cancelled {
			return &rec.Task, nil
		}
	}
	in := &h.Envelope
	s, err := registry{q.dispatcher}.Session(ctx, h.Surface, in.At, in.Person.ID)
	if err != nil {
		return nil, err
	}
	to, err := q.routes.Pillar(ctx, routing.Ask{Explicit: in.Pillar, Thread: s.Pillar, Channel: s.Channel, Last: s.Last, Default: cmp.Or(s.Installation, q.pillar)})
	if err != nil {
		return nil, err
	}
	t := &harnesses.Task{Kind: harnesses.Ask, Agent: to.Pillar, Subject: s.Subject, Question: in.Text, Trigger: "chat", Actor: actor, Run: run}
	if s.Run == "" {
		return t, nil
	}
	// A run goes on from one of the same person alone, since what that one read is what that person may.
	last, err := q.runs.Get(ctx, s.Run)
	switch {
	case errors.Is(err, harnesses.ErrNotFound):
	case err != nil:
		return nil, err
	case last.Task.Kind == t.Kind && last.Task.Agent == t.Agent && last.Task.Actor == t.Actor && last.Result.Answer != nil:
		t.Follows = s.Run
	}
	return t, nil
}

// title names a conversation by its question: scrubbed first, so that no identifier is cut in two.
func (q questions) title(ctx context.Context, text string) (string, error) {
	if err := pii.ScrubAll(ctx, q.pii, &text); err != nil {
		return "", err
	}
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > maxTitle {
		text = string(r[:maxTitle-3]) + "..."
	}
	return text, nil
}

// play dispatches the task and posts each finding as it is written. It returns the end of the run and what
// it read, by the id of the result, and stopped where a person ended it.
func (q questions) play(ctx context.Context, h *held, t *harnesses.Task) (res *harnesses.Result, cites map[string]*harnesses.ToolResult, stopped bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cites = map[string]*harnesses.ToolResult{}
	dispatched, followed, watched, ended := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	var rec *harnesses.Record
	var lost error
	q.c.Go("the steps of a question", func(context.Context) error { // ctx ends with the row
		defer close(followed)
		rec, lost = harnesses.FollowOn(ctx, q.runs, t.Run, 0, dispatched, func(s *harnesses.Written) error {
			switch {
			case s.ToolResult != nil:
				cites[s.ToolResult.Result] = s.ToolResult
			case s.Message != nil:
				q.finds(ctx, h, t, s)
			}
			return ctx.Err()
		})
		return nil
	})
	q.c.Go("the stop of a question", func(context.Context) error {
		defer close(watched)
		tick, alive := time.NewTicker(look), time.NewTicker(beat)
		defer tick.Stop()
		defer alive.Stop()
		for {
			select {
			case <-ended:
				return nil
			case <-ctx.Done():
				return nil
			case <-alive.C:
				if err := (registry{q.dispatcher}).SetSession(ctx, h.Surface, h.Envelope.At, h.Envelope.Person.ID, chatsurfaces.Thread{State: chatsurfaces.Processing}); err != nil {
					q.log.WarnContext(ctx, "a conversation shows no sign of life", "surface", h.Surface, "error", err)
				}
			case <-tick.C:
				if on, err := q.stopped(ctx, h); err != nil {
					q.log.WarnContext(ctx, "whether a question was stopped is not known", "error", err)
				} else if on {
					stopped = true
					cancel()
					return nil
				}
			}
		}
	})
	res, err = q.runs.Dispatch(ctx, t)
	if err != nil || res.StoppedBy == harnesses.Cancelled {
		cancel()
	}
	close(dispatched)
	// The end of a run is written after its last step. One of another process ends there.
	<-followed
	close(ended)
	<-watched
	switch {
	case stopped || err != nil || res.StoppedBy == harnesses.Cancelled:
	case lost != nil && res.StoppedBy == "":
		err = lost
	case lost == nil:
		res = &rec.Result
	}
	return res, cites, stopped, err
}

// finds posts one finding. One that cannot be posted stops no run: the answer is still to come.
func (q questions) finds(ctx context.Context, h *held, t *harnesses.Task, s *harnesses.Written) {
	if strings.TrimSpace(s.Message.Text) == "" {
		return
	}
	if _, err := (registry{q.dispatcher}).Post(ctx, h.Surface, &chatsurfaces.OutboundMessage{Key: fmt.Sprintf("%s/%d", t.Run, s.Seq), At: h.Envelope.At, Look: chatsurfaces.Finding,
		Pillar: t.Agent, To: h.Envelope.Person.ID, Text: s.Message.Text}); err != nil && ctx.Err() == nil {
		q.log.WarnContext(ctx, "a finding is not posted", "run", t.Run, "error", err)
	}
}

// waits says once for each reason that the question waits, why, and until when, on the timeline too where
// it is about an incident, and has the job come again.
func (q questions) waits(ctx context.Context, h *held, w *harnesses.Wait, subject string) error {
	after := max(w.After, time.Second)
	if w.Why != harnesses.Going {
		why := string(w.Why)
		if w.Why == harnesses.NoSlot {
			why += ", and incidents go first: your question is queued behind them"
		}
		if err := q.tells(ctx, h, "waits/"+mark(string(w.Why)), fmt.Sprintf("Your question waits: %s. It goes on by itself, not before %s.", why, q.clk.Now().Add(after).UTC().Format("2 Jan 15:04 UTC"))); err != nil {
			return err
		}
		if id, ok := incidents.OfSubject(subject); ok {
			q.notes(ctx, id, "noted/"+h.base()+"/"+mark(string(w.Why)), "A question of the chat waits: "+string(w.Why))
		}
		if err := (registry{q.dispatcher}).SetSession(ctx, h.Surface, h.Envelope.At, h.Envelope.Person.ID, chatsurfaces.Thread{State: chatsurfaces.Active}); err != nil {
			return err
		}
	}
	return jobs.SnoozeFor(after)
}

// notes writes a line on the timeline of the incident, once under its key. The question goes on without
// it: the person was told.
func (d *dispatcher) notes(ctx context.Context, id, key, text string) {
	in := d.cases.Load()
	if in == nil {
		return
	}
	_, known, err := read[bool](ctx, d.kv, key)
	if err == nil && !known {
		err = (*in).Note(ctx, id, text)
	}
	if err == nil && !known {
		err = write(ctx, d.kv, key, true, remember)
	}
	if err != nil {
		d.log.WarnContext(ctx, "a timeline does not say that a question waits", "incident", id, "error", err)
	}
}

// answer is what a person sees of the end of a run. Where there is no answer it is the digest that code
// built from the steps, and never a text that nobody wrote.
func answer(res *harnesses.Result, cites map[string]*harnesses.ToolResult) *chatsurfaces.OutboundMessage {
	m := &chatsurfaces.OutboundMessage{Look: chatsurfaces.Answer}
	var notes []string
	switch {
	case res.Answer == nil:
		m.Text = cmp.Or(res.Digest, "The run gave no answer.")
		notes = append(notes, fmt.Sprintf("This is incomplete: the run gave no answer and ended as %s.", res.StoppedBy))
	default:
		m.Text = cmp.Or(res.Answer.Text, "The answer is empty.")
		if res.StoppedBy.Partial() {
			notes = append(notes, fmt.Sprintf("This is incomplete: the run was stopped by %s.", res.StoppedBy))
		}
	}
	if res.Instead != "" {
		notes = append(notes, fmt.Sprintf("The harness %s answered, in place of %s, which is not active or has no questions.", res.Harness, res.Instead))
	}
	if len(notes) > 0 {
		m.Text += "\n\n" + strings.Join(notes, "\n")
	}
	cited, said := regexp.MustCompile(`\[(r[0-9]+)\]`), map[string]bool{}
	for _, c := range cited.FindAllStringSubmatch(m.Text, -1) {
		r := cites[c[1]]
		if r == nil || said[c[1]] {
			continue
		}
		said[c[1]] = true
		parts := []string{r.Tool}
		if ref := r.Reference; ref != nil {
			if parts = append(parts, ref.Query); !ref.From.IsZero() && !ref.To.IsZero() {
				parts = append(parts, ref.From.UTC().Format(time.RFC3339)+" to "+ref.To.UTC().Format(time.RFC3339))
			}
			parts = append(parts, ref.Link)
		}
		line := ""
		for _, p := range parts {
			if p != "" {
				line += ", " + strings.ReplaceAll(p, "\n", " ")
			}
		}
		m.Fields = append(m.Fields, chatsurfaces.Field{Name: c[1], Value: strings.TrimPrefix(line, ", ")})
	}
	m.Fields = append(m.Fields, chatsurfaces.Field{Name: "run", Value: res.Run})
	return m
}
