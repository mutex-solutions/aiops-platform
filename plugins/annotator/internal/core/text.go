// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	annotations "github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// again is how long a job waits for a provider that is away.
const again = 30 * time.Second

// of is the page with the id in it.
func of(page, id string) string { return strings.ReplaceAll(page, "{id}", url.QueryEscape(id)) }

// says returns the annotation of an event, or nil where there is nothing to mark.
func (r *row) says(ctx context.Context, w work) (*annotations.Annotation, error) {
	r.mu.Lock()
	cases, book := r.cases, r.book
	r.mu.Unlock()
	switch w.Topic {
	case changes.TopicTold:
		var c changes.Candidate
		if err := json.Unmarshal(w.Payload, &c); err != nil {
			return nil, err
		}
		if book == nil {
			return nil, jobs.SnoozeFor(again)
		}
		c, err := book.Told(ctx, c.ID) // which may have been told again since
		if errors.Is(err, changes.ErrUnknown) {
			return nil, nil // purged
		}
		if err != nil {
			return nil, err
		}
		return r.change(c, ""), nil
	case changes.TopicApplied, changes.TopicVerdict:
		var e changes.Event
		if err := json.Unmarshal(w.Payload, &e); err != nil {
			return nil, err
		}
		if book == nil {
			return nil, jobs.SnoozeFor(again)
		}
		c, err := book.Get(ctx, e.ChangeID)
		if errors.Is(err, changes.ErrUnknown) || err == nil && !c.State.Wrote() {
			return nil, nil // purged, or it lapsed before anything was written
		}
		if err != nil {
			return nil, err
		}
		at := c.Applied
		if at.IsZero() {
			at = c.Updated
		}
		return r.change(c.Candidate(at), c.Reason), nil
	}
	var e incidents.Event
	if err := json.Unmarshal(w.Payload, &e); err != nil {
		return nil, err
	}
	if cases == nil {
		return nil, jobs.SnoozeFor(again)
	}
	in, err := cases.Get(ctx, e.Incident)
	if errors.Is(err, incidents.ErrNotFound) {
		return nil, nil // purged
	}
	if err != nil {
		return nil, err
	}
	return r.incident(w.Topic, e, in), nil
}

// change marks a change at the time of its write. One that this platform made is marked when it is applied and
// gets its verdict later, and one of a sender whenever the sender tells of it, each under one key.
func (r *row) change(c changes.Candidate, reason string) *annotations.Annotation {
	on := make([]string, len(c.Targets))
	for i, t := range c.Targets {
		on[i] = t.String()
	}
	return &annotations.Annotation{Key: "change:" + c.ID, At: c.Start, Tags: []string{"change"}, Entities: c.Targets, Link: of(r.cfg.Pages.Change, c.ID),
		Text: lines(cmp.Or(c.Summary, "A change")+": "+c.Outcome, reason, strings.Join(on, " "), "by "+cmp.Or(c.Source, "an unnamed source")+" ("+string(c.Actor)+")")}
}

// incident marks the opening of an incident, the answer of an investigation and the end, over the time
// that the incident was open.
func (r *row) incident(topic string, e incidents.Event, in incidents.Record) *annotations.Annotation {
	a := &annotations.Annotation{Tags: []string{"incident", "id:" + in.ID}, Entities: append([]entity.Ref{in.Key}, in.Entities...), Link: of(r.cfg.Pages.Incident, in.ID)}
	title := in.Priority + ": " + in.Title
	switch topic {
	case incidents.TopicOpened:
		a.Key, a.At, a.Text = "opened:"+in.ID, in.Opened, lines("Opened: "+title, in.Summary, in.Key.String())
	case incidents.TopicResolved, incidents.TopicMerged:
		if in.Closed.IsZero() {
			return nil
		}
		said := "Resolved: " + title
		if in.Into != "" {
			said = "Merged into the incident " + in.Into + ": " + title
		}
		a.Key, a.At, a.Until, a.Text = "ended:"+in.ID, in.Opened, in.Closed, lines(said, in.Key.String())
	case incidents.TopicCompleted:
		i := slices.IndexFunc(in.Runs, func(x incidents.Run) bool { return x.ID == e.Run })
		if i < 0 || in.Runs[i].State != incidents.RunComplete && in.Runs[i].State != incidents.RunIncomplete {
			return nil // it was denied, cancelled or failed, and there is no analysis
		}
		run := in.Runs[i]
		a.Key, a.At, a.Tags = "analysis:"+run.ID, run.Ended, append(a.Tags, "analysis")
		a.Text = lines("The analysis of "+title, strings.Join(run.Flags, ", "), run.Answer(), run.Uncovered())
	}
	return a
}

// lines joins the texts that are not empty.
func lines(all ...string) string {
	return strings.Join(slices.DeleteFunc(all, func(s string) bool { return strings.TrimSpace(s) == "" }), "\n")
}
