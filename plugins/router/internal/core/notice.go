// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	routing "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// classOf is the class of the notice of an event, "" for an event that has none: a vote that ends no
// ticket, and an alert or a change that joins and neither raises the incident nor sets the marker on its
// answer. The storm and the overflow incident are digests from the start (06-c3-chatops-oncall.md
// section 1.4).
func classOf(topic string, payload []byte) (notifiers.Class, error) {
	if topic == approval.TopicRequested || topic == approval.TopicDecided {
		var e approval.Event
		if err := json.Unmarshal(payload, &e); err != nil || topic == approval.TopicDecided && e.State == approval.Open {
			return "", err
		}
		return notifiers.Approval, nil
	}
	if topic == tokens.ExpiringTopic || slices.Contains(oncallproviders.Notices(), topic) {
		return notifiers.Incident, nil
	}
	var e incidents.Event
	if err := json.Unmarshal(payload, &e); err != nil || topic == incidents.TopicJoined && !e.Raised() && !e.Uncovered {
		return "", err
	}
	if e.Key.Kind() == entity.Storm {
		return notifiers.Digest, nil
	}
	return notifiers.Incident, nil
}

// maxBody bounds the text of a notice, in bytes.
const maxBody = 16 << 10

// notice writes what the event of w says, or nil where there is nothing to say any more. The words are
// ours, and what a sender or a model wrote is quoted in them; the dispatcher scrubs it all.
func (r *row) notice(ctx context.Context, w work) (*notifiers.Notification, error) {
	class, err := classOf(w.Topic, w.Payload)
	if err != nil {
		return nil, err
	}
	n := &notifiers.Notification{Class: class, Kind: w.Topic}
	if class == notifiers.Approval {
		var e approval.Event
		if err := json.Unmarshal(w.Payload, &e); err != nil {
			return nil, err
		}
		n.DedupeKey = strings.Join([]string{e.ApprovalID, w.Target, w.Topic, w.ID}, "/")
		n.Title = fmt.Sprintf("The approval %s is %s", e.ApprovalID, e.State)
		if w.Topic == approval.TopicRequested {
			n.Title = fmt.Sprintf("An approval at the tier %d is asked for", e.Tier)
			n.Body = "What it is for, and who decided so far: aiopsctl approvals show " + e.ApprovalID + ", or GET /v1/approvals/" + e.ApprovalID + ". Decide with aiopsctl approvals approve or deny, or with POST /v1/approvals/" + e.ApprovalID + ":decide."
		}
		if e.Reason != "" {
			n.Body = e.Reason
		}
		n.Fields = []notifiers.Field{{Name: "approval", Value: e.ApprovalID}, {Name: "tier", Value: fmt.Sprint(e.Tier)}, {Name: "digest", Value: e.Digest}}
		return n, nil
	}
	if slices.Contains(oncallproviders.Notices(), w.Topic) {
		return n, r.paging(n, w)
	}
	if w.Topic == tokens.ExpiringTopic {
		return n, expiring(n, w)
	}
	cases := r.cases.Load()
	if cases == nil {
		return nil, jobs.SnoozeFor(again)
	}
	var e incidents.Event
	if err := json.Unmarshal(w.Payload, &e); err != nil {
		return nil, err
	}
	in, err := (*cases).Get(ctx, e.Incident)
	if errors.Is(err, incidents.ErrNotFound) {
		return nil, nil // purged
	}
	if err != nil {
		return nil, err
	}
	lines, err := (*cases).Timeline(ctx, e.Incident, e.Entry-1)
	if err != nil || len(lines) == 0 {
		return nil, err
	}
	// The label of an alert may name a pillar that the composition does not have, and the run goes to
	// another one.
	route, err := view{r}.Pillar(ctx, routing.Ask{Hint: e.Pillar})
	if err != nil {
		return nil, err
	}
	// Two incidents may follow each other on one key, and each has a thread and a window of its own.
	n.Pillar, n.IncidentKey, n.Severity = route.Pillar, e.Key.String()+"#"+e.Incident, e.Priority
	n.DedupeKey = strings.Join([]string{e.Incident, w.Target, w.Topic, strconv.Itoa(e.Entry)}, "/") // whichever job sends it
	n.Fields = r.about(e.Incident, e.Key, e.Priority)
	if !says(n, w.Topic, e, in, lines[0].Text) {
		return nil, nil
	}
	if len(n.Body) > maxBody {
		n.Body = strings.ToValidUTF8(n.Body[:maxBody], "") + "\n[cut: aiopsctl incident show " + e.Incident + " has the whole of it]"
	}
	if offered(w.Topic, e, in) {
		steps, said := r.offers(ctx, in)
		if n.Actions = append(n.Actions, steps...); said != "" && w.Topic != incidents.TopicJoined { // the analysis has said it, and stands above the line
			n.Body = strings.TrimSpace(n.Body + "\n\n" + said)
		}
	}
	return n, nil
}

// about names the incident of a notice, with its address where the site says a public one. The row of the pages has
// the role api alone, so the worker reads of the composition that they are on (ADR-072, step 3).
func (r *row) about(incident string, key entity.Ref, priority string) []notifiers.Field {
	out := []notifiers.Field{{Name: "incident", Value: incident}, {Name: "key", Value: key.String()}, {Name: "priority", Value: priority}}
	if r.site == "" {
		return out
	}
	at := "/v1/incidents/"
	g, _ := r.comp.Committed(composition.ScopeProcess)
	pages := func(x composition.Row) bool { return x.Plugin == "aiops/web" }
	if slices.ContainsFunc(g.Rows, pages) || slices.ContainsFunc(g.Unmounted, func(x composition.Row) bool { return pages(x) && x.Elsewhere }) {
		at = "/ui/incidents/"
	}
	return append(out, notifiers.Field{Name: "link", Value: strings.TrimRight(r.site, "/") + at + url.PathEscape(incident)})
}

// expiring fills n with a service token that ends within tokens.Warn. The rows that query the stores and the
// dashboards go blank with theirs (ADR-002 decision 4).
func expiring(n *notifiers.Notification, w work) error {
	var e struct {
		Object string                         `json:"object"`
		Detail struct{ Name, Expires string } `json:"detail"`
	}
	if err := json.Unmarshal(w.Payload, &e); err != nil {
		return err
	}
	n.Pillar, n.Severity, n.DedupeKey = "incident", "P3", strings.Join([]string{e.Object, w.Target, w.Topic}, "/")
	n.Title = "The service token of " + e.Detail.Name + " ends at " + e.Detail.Expires
	n.Body = "From then on the stores refuse what is read or written by it. connect.sh --renew makes every token of the site again and puts each in its place. For a token that somebody made by hand: aiopsctl service-token create. Where a newer one is in its place already, nothing is to be done."
	n.Fields = []notifiers.Field{{Name: "token", Value: e.Object}}
	return nil
}

// paging fills n with what the dispatcher of the on-call providers tells: how a page ended, and that the
// beat of the alerting path stopped or is back (ADR-021 decision 4). It is a notice and no page: nobody is
// chosen, and nothing waits for an answer.
func (r *row) paging(n *notifiers.Notification, w work) error {
	n.Pillar = "incident"
	if w.Topic == oncallproviders.TopicMissed || w.Topic == oncallproviders.TopicRecovered {
		var e oncallproviders.WatchEvent
		if err := json.Unmarshal(w.Payload, &e); err != nil {
			return err
		}
		n.Severity, n.DedupeKey = "P1", strings.Join([]string{"watchdog", w.Target, w.Topic, w.ID}, "/")
		since := e.Since.UTC().Format(time.RFC3339)
		if w.Topic == oncallproviders.TopicRecovered {
			n.Title, n.Body = "The alerting path is back", "A beat of the dead-man watch came again, after none since "+since+". An alert that fired meanwhile comes again with the next repeat of the alert router."
			return nil
		}
		n.Title = "The alerting path is silent"
		n.Body = "No beat of the dead-man watch came since " + since + ". The ruler, the alert router or its way to the platform is down, so an alert that fires now reaches nobody. Nobody is paged for this: no on-call provider keeps this watch. Where it stands is at GET /v1/oncall."
		return nil
	}
	var e oncallproviders.PageEvent
	if err := json.Unmarshal(w.Payload, &e); err != nil {
		return err
	}
	n.Pillar, n.IncidentKey, n.Severity = cmp.Or(e.Pillar, n.Pillar), e.Key.String()+"#"+e.Incident, e.Priority
	n.DedupeKey = strings.Join([]string{e.Incident, w.Target, w.Topic, w.ID}, "/")
	n.Fields = r.about(e.Incident, e.Key, e.Priority)
	at := e.Priority + ": " + e.Key.String()
	switch w.Topic {
	case oncallproviders.TopicAcked:
		n.Title, n.Body = "Acknowledged: "+at, "The page is acknowledged by "+cmp.Or(e.By, "somebody")+", by the way of "+string(e.Via)+"."
	case oncallproviders.TopicUnacknowledged:
		n.Title, n.Body = "Nobody answers: "+at, "Nobody acknowledged the page, and the on-call provider "+e.Provider+" asks nobody any more."
	case oncallproviders.TopicFailed:
		n.Title, n.Body = "Nobody was paged: "+at, "The on-call provider "+e.Provider+" did not accept the page."
	}
	if w.Topic != oncallproviders.TopicAcked && e.Key.Kind() != entity.Storm {
		n.Actions = []notifiers.Action{{Kind: notifiers.Investigate, Ref: e.Incident}}
	}
	return nil
}

// says fills the title, the body and the steps that a person can start, and reports whether there is
// anything to say.
func says(n *notifiers.Notification, topic string, e incidents.Event, in incidents.Record, text string) bool {
	investigate := notifiers.Action{Kind: notifiers.Investigate, Ref: in.ID}
	paragraphs := func(list ...string) string {
		return strings.Join(slices.DeleteFunc(list, func(s string) bool { return s == "" }), "\n\n")
	}
	at := e.Priority + ": " + in.Title
	switch topic {
	case incidents.TopicOpened:
		n.Title = at
		why := map[entity.Kind]string{
			entity.Unmapped: "No investigation starts by itself, since no label placed the alert on a service or an entity. The label map of the tenant is the cure. To have it investigated now: aiopsctl incident investigate " + in.ID,
			entity.Control:  "No investigation starts by itself on a control. To have it investigated now: aiopsctl incident investigate " + in.ID,
			entity.Storm:    "The alerts that follow join this incident, and nobody investigates it.",
		}[e.Key.Kind()]
		n.Body = paragraphs(in.Summary, "The priority is that of: "+in.Basis+".", why)
		n.Actions = []notifiers.Action{{Kind: notifiers.Ack, Ref: in.ID}}
		if e.Key.KeyOnly() && e.Key.Kind() != entity.Storm {
			n.Actions = append(n.Actions, investigate)
		}
	case incidents.TopicJoined:
		if e.Raised() {
			n.Title = fmt.Sprintf("%s, from %s before", at, e.Was)
		} else {
			n.Title = "The analysis is behind: " + in.Title
		}
		n.Body = text
		if i := slices.IndexFunc(in.Runs, func(r incidents.Run) bool { return r.ID == e.Run }); e.Uncovered && i >= 0 {
			n.Body = paragraphs(text, in.Runs[i].Uncovered(), "To investigate again: aiopsctl incident investigate "+in.ID)
			n.Actions = []notifiers.Action{investigate}
		}
	case incidents.TopicMoved:
		n.Title, n.Body = "A change on "+in.Title, text
	case incidents.TopicEscalated:
		n.Title, n.Body = "Somebody has to look: "+in.Title, text
	case incidents.TopicResolved:
		n.Title, n.Body = "Resolved: "+in.Title, text
	case incidents.TopicMerged:
		n.Title, n.Body = "Merged: "+in.Title, text
	case incidents.TopicFinding:
		n.Title, n.Body = "A finding on "+in.Title, text
	case incidents.TopicCompleted:
		i := slices.IndexFunc(in.Runs, func(r incidents.Run) bool { return r.ID == e.Run })
		if i < 0 || in.Runs[i].State == incidents.RunCancelled {
			return false
		}
		run := in.Runs[i]
		n.Title, n.Body = "The analysis of "+in.Title, paragraphs(append(marks(run), run.Answer(), run.Uncovered())...)
		if run.Uncovered() != "" {
			n.Body += "\n\nTo investigate again: aiopsctl incident investigate " + in.ID
			n.Actions = []notifiers.Action{investigate}
		}
	default:
		return false
	}
	return true
}

// marks says what each flag on an answer means (06-c3-chatops-oncall.md section 3.1).
func marks(r incidents.Run) (out []string) {
	for _, f := range r.Flags {
		switch f {
		case "degraded":
			out = append(out, "This is no structured analysis: the answer does not have the form that was asked for, and stands here as it was given.")
		case "incomplete":
			out = append(out, fmt.Sprintf("The analysis is incomplete: it was stopped by %s after %d steps.", r.StoppedBy, r.Steps))
		case "unresolved":
			out = append(out, "The cause is named as the model spelled it: no one entity goes by that name.")
		default:
			out = append(out, "The answer is marked "+f+".")
		}
	}
	return out
}
