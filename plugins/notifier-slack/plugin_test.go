// SPDX-License-Identifier: Apache-2.0

package notifierslack_test

import (
	"errors"
	"strings"
	"testing"

	notifierslack "github.com/mutex-solutions/aiops-platform/plugins/notifier-slack"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	notifiersfake "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The thread of an incident as a person sees it (06-c3-chatops-oncall.md section 3.1).
func TestTheThreadOfAnIncident(t *testing.T) {
	root, row, w := mounted(t)
	reg, p := notifiersfake.New()
	kerneltest.Mount(root, p)
	if err := row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	n, _ := reg.Contribution(notifierslack.Name)
	ctx := tenantsfake.As(t.Context(), "acme")
	key := 0
	send := func(kind string, x notifiers.Notification) string {
		t.Helper()
		key++
		x.Kind, x.Target, x.DedupeKey = kind, notifierslack.Name, strings.Repeat("k", key)
		if x.Class == "" {
			x.Class, x.Pillar, x.IncidentKey, x.Severity = notifiers.Incident, "incident", "service:billing#i-1", "P1"
		}
		id, err := n.Send(ctx, x)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		return id
	}
	investigate := []notifiers.Action{{Kind: notifiers.Investigate, Ref: "i-1"}}

	// The root message opens the thread, which knows its incident.
	first := send("incident.opened", notifiers.Notification{Title: "billing is down", Actions: append([]notifiers.Action{{Kind: notifiers.Ack, Ref: "i-1"}}, investigate...)})
	posts := w.seen()
	if len(posts) != 1 || posts[0].ref.At.Channel != "of-incident" || posts[0].m.Actions[0].Verb != "ack" || posts[0].m.Actions[1].Label != "Investigate" {
		t.Fatalf("the root message is %+v", posts)
	}
	if want := (chatsurfaces.Thread{Pillar: "incident", Subject: "incident:i-1"}); len(w.sessions) != 1 || w.sessions[0] != want || w.places[0].Thread != posts[0].ref.ID {
		t.Errorf("the thread is %+v at %+v, want %+v", w.sessions, w.places, want)
	}

	// Nothing to edit yet: the word that alerts came is a message of the thread.
	send("incident.joined", notifiers.Notification{Title: "behind", Body: "1 alert", ReplyTo: first, Actions: investigate})
	// The analysis, and then what it does not cover: one line in it, which the next one replaces.
	rca := send("investigation.completed", notifiers.Notification{Title: "the analysis", Body: "a rollout did it", ReplyTo: first})
	for _, line := range []string{"2 alerts came after it", "3 alerts came after it"} {
		if id := send("incident.joined", notifiers.Notification{Title: "behind", Body: line, ReplyTo: first, Actions: investigate}); id != rca {
			t.Errorf("the line on what is not covered is the message %q, want the analysis %q", id, rca)
		}
	}
	posts = w.seen()
	last := posts[len(posts)-1]
	if len(posts) != 3 || last.m.Title != "the analysis" || !strings.Contains(last.m.Text, "a rollout did it") || !strings.Contains(last.m.Text, "3 alerts") || strings.Contains(last.m.Text, "2 alerts") ||
		len(last.m.Actions) != 1 || last.m.Actions[0].Label != "Investigate again" || last.ref.At.Thread != posts[0].ref.ID {
		t.Errorf("%d messages, and the analysis is %+v", len(posts), last)
	}
	// An alert that raises the incident and needs nothing is a message.
	send("incident.joined", notifiers.Notification{Title: "P1 from P2", ReplyTo: first})

	// The request of an approval is the card of the approval surface, and how it ended is a notice.
	before := len(w.seen())
	send("approval.requested", notifiers.Notification{Class: notifiers.Approval, Title: "asked"})
	if len(w.seen()) != before {
		t.Error("the request of an approval is posted beside its card")
	}
	send("approval.decided", notifiers.Notification{Class: notifiers.Approval, Title: "decided"})
	if posts = w.seen(); len(posts) != before+1 || len(w.sessions) != 1 {
		t.Errorf("the end of an approval: %d messages, %+v", len(posts)-before, w.sessions)
	}

	// A step of the catalogue says the action and its target.
	send("incident.opened", notifiers.Notification{Title: "x", Actions: []notifiers.Action{{Kind: notifiers.Catalogue, Name: "rollout-restart", Ref: "workload:eu-1/billing/Deployment/api"}}})
	posts = w.seen()
	if a := posts[len(posts)-1].m.Actions[0]; a.Verb != "request" || a.Ref != "rollout-restart|workload:eu-1/billing/Deployment/api" || a.Label != "Rollout restart" || !a.Confirm {
		t.Errorf("a step of the catalogue is %+v", a)
	}
	restart := func(name string) notifiers.Action {
		return notifiers.Action{Kind: notifiers.Catalogue, Name: "rollout-restart", Ref: "workload:eu-1/billing/Deployment/" + name}
	}
	send("investigation.finding", notifiers.Notification{Title: "x", Actions: []notifiers.Action{restart("api"), restart("web")}})
	posts = w.seen()
	if a := posts[len(posts)-1].m.Actions; a[0].Label != "Rollout restart on api" || a[1].Label != "Rollout restart on web" {
		t.Errorf("one step on two targets is %+v", a)
	}

	for what, x := range map[string]notifiers.Notification{"a reply to a mail": {ReplyTo: "<mail@example.com>"}, "an update of a mail": {ReplyTo: "{}", Update: true}} {
		x.Class, x.Kind, x.DedupeKey, x.Title, x.Pillar = notifiers.Incident, "k", what, "x", "incident"
		if id, err := n.Send(ctx, x); err == nil || id != "" {
			t.Errorf("%s = %q, %v", what, id, err)
		}
	}
}

func notifier(t *testing.T) (notifiers.Notifier, *wall) {
	t.Helper()
	root, row, w := mounted(t)
	reg, p := notifiersfake.New()
	kerneltest.Mount(root, p)
	if err := row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	n, _ := reg.Contribution(notifierslack.Name)
	return n, w
}

func verbsOf(actions []chatsurfaces.Action) string {
	var out []string
	for _, a := range actions {
		out = append(out, a.Verb)
	}
	return strings.Join(out, ",")
}

// The root message after an acknowledgement and after the end of its incident, and the notices in its
// thread (06-c3-chatops-oncall.md section 3.1).
func TestTheRootOnAcknowledgementAndResolve(t *testing.T) {
	n, w := notifier(t)
	ctx := tenantsfake.As(t.Context(), "acme")
	key := 0
	send := func(kind string, x notifiers.Notification) string {
		t.Helper()
		if x.DedupeKey == "" {
			key++
			x.DedupeKey = strings.Repeat("k", key)
		}
		x.Kind, x.Target = kind, notifierslack.Name
		if x.Class == "" {
			x.Class, x.Pillar, x.IncidentKey, x.Severity = notifiers.Incident, "incident", "service:billing#i-1", "P1"
		}
		id, err := n.Send(ctx, x)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		return id
	}
	actions := []notifiers.Action{
		{Kind: notifiers.Ack, Ref: "i-1"},
		{Kind: notifiers.Investigate, Ref: "i-1"},
		{Kind: notifiers.Catalogue, Name: "rollout-restart", Ref: "workload:eu-1/billing/Deployment/api"},
	}
	root := send("incident.opened", notifiers.Notification{Title: "P1: billing is down", Body: "the first text", Actions: actions})
	send("paging.acked", notifiers.Notification{DedupeKey: "ack", Title: "Acknowledged: P1: billing", Body: "by amy", ReplyTo: root})
	posts := w.seen()
	if len(posts) != 2 || posts[0].m.Title != "Acknowledged: P1: billing is down" || posts[0].m.Text != "the first text" ||
		strings.Count(posts[0].m.Title, "Acknowledged:") != 1 || verbsOf(posts[0].m.Actions) != "investigate,request" {
		t.Fatalf("after the acknowledgement: %d messages, root %+v", len(posts), posts[0].m)
	}
	if posts[1].m.Title != "Acknowledged: P1: billing" || posts[1].ref.At.Thread != posts[0].ref.ID {
		t.Errorf("the acknowledgement is %+v, want it under the root %s", posts[1], posts[0].ref.ID)
	}
	send("incident.resolved", notifiers.Notification{DedupeKey: "resolve", Title: "Resolved: P1: billing is down", Body: "all clear", ReplyTo: root})
	posts = w.seen()
	if len(posts) != 3 {
		t.Fatalf("after the end there are %d messages", len(posts))
	}
	if r := posts[0]; r.m.Title != "Resolved: P1: billing is down" || strings.Contains(r.m.Title, "Acknowledged") ||
		strings.Count(r.m.Title, "Resolved:") != 1 || r.m.Text != "the first text" || len(r.m.Actions) != 0 {
		t.Errorf("after the end the root is %+v", r.m)
	}
	if posts[1].ref.At.Thread != posts[0].ref.ID || posts[2].ref.At.Thread != posts[0].ref.ID ||
		!strings.Contains(posts[1].m.Title, "Acknowledged") || !strings.Contains(posts[2].m.Title, "Resolved") ||
		!strings.Contains(posts[1].m.Text, "by amy") || !strings.Contains(posts[2].m.Text, "all clear") {
		t.Errorf("the thread is %+v", posts)
	}
	before := w.seen()
	send("incident.resolved", notifiers.Notification{DedupeKey: "resolve", Title: "Resolved: P1: billing is down", Body: "all clear", ReplyTo: root})
	after := w.seen()
	if len(after) != len(before) || after[0].m.Title != before[0].m.Title || after[0].m.Text != before[0].m.Text ||
		len(after[0].m.Actions) != len(before[0].m.Actions) {
		t.Errorf("a redelivered resolve changed the thread: %d to %d, root %+v", len(before), len(after), after[0].m)
	}
	send("paging.acked", notifiers.Notification{DedupeKey: "ack", Title: "Acknowledged: P1: billing", Body: "by amy", ReplyTo: root})
	after = w.seen()
	if len(after) != 3 || after[0].m.Title != "Resolved: P1: billing is down" || strings.Contains(after[0].m.Title, "Acknowledged") {
		t.Errorf("a redelivered acknowledgement changed the root to %+v", after[0].m)
	}
}

func TestADigestEditsTheRoot(t *testing.T) {
	for _, c := range []struct{ kind, title, verbs string }{
		{"investigation.completed", "Acknowledged: billing is down", "investigate"},
		{"incident.resolved", "Resolved: billing is down", ""},
		{"incident.merged", "Merged: billing is down", ""},
	} {
		t.Run(c.kind, func(t *testing.T) {
			root, row, w := mounted(t)
			reg, p := notifiersfake.New()
			kerneltest.Mount(root, p)
			if err := row.Await(t.Context()); err != nil {
				t.Fatal(err)
			}
			ctx := tenantsfake.As(t.Context(), "acme")
			n := notifiers.Notification{Class: notifiers.Incident, Target: notifierslack.Name, Pillar: "incident", IncidentKey: "service:billing#i-1",
				Title: "billing is down", Actions: []notifiers.Action{{Kind: notifiers.Ack, Ref: "i-1"}, {Kind: notifiers.Investigate, Ref: "i-1"}}}
			for _, kind := range []string{"incident.opened", "paging.acked", c.kind} {
				n.Kind, n.DedupeKey = kind, kind
				if _, err := reg.Notify(ctx, n); err != nil {
					t.Fatalf("%s: %v", kind, err)
				}
				n.Title, n.Actions = "update", nil
			}
			if err := reg.Elapse(); err != nil {
				t.Fatal(err)
			}
			posts := w.seen()
			if len(posts) != 2 || posts[1].ref.At.Thread != posts[0].ref.ID {
				t.Fatalf("want the root and a digest under it, got %+v", posts)
			}
			if m := posts[0].m; m.Title != c.title || verbsOf(m.Actions) != c.verbs {
				t.Errorf("the root is %q with %q, want %q with %q", m.Title, verbsOf(m.Actions), c.title, c.verbs)
			}
		})
	}
}

// A failed edit of the root does not fail the notice, and a redelivery edits the root without posting the
// notice again.
func TestAFailedRootEditIsRetriedByARedelivery(t *testing.T) {
	n, w := notifier(t)
	ctx := tenantsfake.As(t.Context(), "acme")
	rootN := notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Target: notifierslack.Name,
		Pillar: "incident", IncidentKey: "service:billing#i-1", Severity: "P1", DedupeKey: "root",
		Title: "P1: billing is down", Body: "the first text",
		Actions: []notifiers.Action{{Kind: notifiers.Ack, Ref: "i-1"}, {Kind: notifiers.Investigate, Ref: "i-1"}}}
	root, err := n.Send(ctx, rootN)
	if err != nil {
		t.Fatal(err)
	}
	w.updateErr = errors.New("the root is away")
	ackN := notifiers.Notification{Class: notifiers.Incident, Kind: "paging.acked", Target: notifierslack.Name,
		Pillar: "incident", IncidentKey: "service:billing#i-1", Severity: "P1", DedupeKey: "ack",
		Title: "Acknowledged: P1: billing", Body: "by amy", ReplyTo: root}
	sent, err := n.Send(ctx, ackN)
	if err != nil || sent == "" {
		t.Fatalf("a failed root edit failed the notice: %q, %v", sent, err)
	}
	posts := w.seen()
	if len(posts) != 2 || posts[0].m.Title != "P1: billing is down" || len(posts[0].m.Actions) != 2 ||
		id(t, posts[1].ref) != sent || posts[1].ref.At.Thread != posts[0].ref.ID {
		t.Fatalf("with the edit failed: %d messages, root %+v", len(posts), posts[0].m)
	}
	w.updateErr = nil
	if again, err := n.Send(ctx, ackN); err != nil || again != sent {
		t.Fatalf("the redelivery is %q, %v, want %q", again, err, sent)
	}
	posts = w.seen()
	if len(posts) != 2 || posts[0].m.Title != "Acknowledged: P1: billing is down" ||
		verbsOf(posts[0].m.Actions) != "investigate" {
		t.Errorf("after the redelivery: %d messages, root %+v", len(posts), posts[0].m)
	}
}

// The end of an incident edits the root that its notice is a reply to, and not that of the next incident on
// the same entity, which is on record by then.
func TestALateEndLeavesTheNextRootAlone(t *testing.T) {
	n, w := notifier(t)
	ctx := tenantsfake.As(t.Context(), "acme")
	open := notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Target: notifierslack.Name, Pillar: "incident", IncidentKey: "service:billing", DedupeKey: "one", Title: "first"}
	first, err := n.Send(ctx, open)
	if err != nil {
		t.Fatal(err)
	}
	open.DedupeKey, open.Title = "two", "second"
	if _, err := n.Send(ctx, open); err != nil {
		t.Fatal(err)
	}
	end := open
	end.Kind, end.DedupeKey, end.Title, end.ReplyTo = "incident.resolved", "end", "Resolved: first", first
	if _, err := n.Send(ctx, end); err != nil {
		t.Fatal(err)
	}
	if posts := w.seen(); posts[1].m.Title != "second" {
		t.Errorf("the root of the next incident is %q", posts[1].m.Title)
	}
}

// A root that was not kept, such as one from an older process or expired, is left as it is.
func TestAnUnknownRootIsLeftAlone(t *testing.T) {
	n, w := notifier(t)
	ctx := tenantsfake.As(t.Context(), "acme")
	old, err := w.Post(ctx, &chatsurfaces.OutboundMessage{Key: "older", Look: chatsurfaces.Notice, Pillar: "incident",
		Title: "old root", Text: "old text", Actions: []chatsurfaces.Action{{Verb: "ack", Ref: "i-1", Label: "Ack"}}})
	if err != nil {
		t.Fatal(err)
	}
	ackN := notifiers.Notification{Class: notifiers.Incident, Kind: "paging.acked", Target: notifierslack.Name,
		Pillar: "incident", IncidentKey: "service:billing#i-1", Severity: "P1", DedupeKey: "ack",
		Title: "Acknowledged: P1: billing", Body: "by amy", ReplyTo: id(t, *old)}
	if _, err := n.Send(ctx, ackN); err != nil {
		t.Fatal(err)
	}
	posts := w.seen()
	if len(posts) != 2 || posts[0].m.Title != "old root" || posts[0].m.Text != "old text" ||
		len(posts[0].m.Actions) != 1 || posts[0].m.Actions[0].Verb != "ack" {
		t.Errorf("the unknown root was changed: %+v", posts[0].m)
	}
	if posts[1].ref.At.Thread != old.ID {
		t.Errorf("the acknowledgement is under %q, want %q", posts[1].ref.At.Thread, old.ID)
	}
}

// What is kept for a root is of its tenant: an acknowledgement of one tenant does not edit the root of
// another with the same incident key.
func TestTheKeptRootIsOfItsTenant(t *testing.T) {
	n, w := notifier(t)
	send := func(tenant, title string, x notifiers.Notification) string {
		t.Helper()
		x.Class, x.Kind, x.Target, x.Pillar, x.IncidentKey, x.Severity = notifiers.Incident, "incident.opened", notifierslack.Name, "incident", "service:billing#i-1", "P1"
		if x.DedupeKey == "" {
			x.DedupeKey = strings.ReplaceAll(title, " ", "-")
		}
		id, err := n.Send(tenantsfake.As(t.Context(), tenant), x)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	acme := send("acme", "acme root", notifiers.Notification{Title: "acme root", Actions: []notifiers.Action{{Kind: notifiers.Ack, Ref: "i-1"}}})
	globex := send("globex", "globex root", notifiers.Notification{Title: "globex root", Actions: []notifiers.Action{{Kind: notifiers.Ack, Ref: "i-1"}}})
	ackN := notifiers.Notification{Class: notifiers.Incident, Kind: "paging.acked", Target: notifierslack.Name,
		Pillar: "incident", IncidentKey: "service:billing#i-1", Severity: "P1", DedupeKey: "ack",
		Title: "Acknowledged: P1: billing", Body: "by amy", ReplyTo: globex}
	if _, err := n.Send(tenantsfake.As(t.Context(), "globex"), ackN); err != nil {
		t.Fatal(err)
	}
	posts := w.seen()
	if len(posts) != 3 || posts[0].m.Title != "acme root" || len(posts[0].m.Actions) != 1 ||
		posts[1].m.Title != "Acknowledged: globex root" || len(posts[1].m.Actions) != 0 || acme == globex ||
		posts[2].ref.At.Thread != posts[1].ref.ID {
		t.Errorf("the roots of the two tenants are %+v", posts)
	}
}
