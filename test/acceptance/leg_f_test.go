// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
)

// The scripts of leg F3 (docs/architecture/00-decisions.md section 7.1): the steps of leg A that an optional
// provider serves. They name roles, as leg_a_test.go does, and the map says which provider has the role.

// said is a message of the conversation of a site. thread is that of the message which it answers, and only
// the one who sees it, "" for everybody.
type said struct {
	at, thread, only, text string
	buttons                []string
}

// conversation is the far end of a chat surface.
type conversation interface {
	says() []said
	// signsIn proves that a person of the chat is the one of the site, and presses is a press of a button.
	signsIn(t *testing.T, who string)
	presses(t *testing.T, who string, in said, button string)
}

// finds waits for a message that has each part and is none of but.
func (x *leg) finds(t *testing.T, chat conversation, d time.Duration, parts ...string) (out said) {
	t.Helper()
	x.await(t, fmt.Sprintf("a message with %q", parts), d, func() (bool, any) {
		all := chat.says()
		i := slices.IndexFunc(all, func(m said) bool {
			return !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(m.text, p) })
		})
		if i >= 0 {
			out = all[i]
		}
		return i >= 0, all
	})
	return out
}

// inAThread is steps 2 to 4 of leg A in a thread: the incident opens one, the analysis comes to it, and the
// restart is approved there by a second person, who has proved who he is.
func inAThread(x *leg, chat conversation) {
	if x.m.Rows[Chat] == "" {
		x.Fatalf("the map %s binds no chat surface", x.m.Name)
	}
	x.took = map[string][]time.Duration{}
	defer x.record()
	x.deploys(x.T)

	var r incidents.Record
	var root said
	x.part("step 2 in a thread, one incident is one message in the channel", func(t *testing.T) {
		r = x.opens(t, workload)
		root = x.finds(t, chat, 5*time.Minute, r.Title)
		if root.thread != "" || root.only != "" {
			t.Errorf("the first message on the incident is %+v, want one that begins a thread", root)
		}
		n := 0
		for _, m := range chat.says() {
			if m.thread == "" && strings.Contains(m.text, r.Title) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("the incident begins %d threads", n)
		}
	})
	x.part("step 3 in a thread, the analysis comes to it", func(t *testing.T) {
		x.explains(t, workload, r.ID)
		var rca incidents.RCA
		if runs := x.incident(t, r.ID).Runs; json.Unmarshal(runs[len(runs)-1].RCA, &rca) != nil || rca.Summary == "" {
			t.Fatalf("the incident has no analysis: %+v", runs)
		}
		if m := x.finds(t, chat, 5*time.Minute, rca.Summary); m.thread != root.at {
			t.Errorf("the analysis stands at %+v, want the thread %s", m, root.at)
		}
	})
	x.part("step 4 in a thread, a second person approves the restart by the button of its card", func(t *testing.T) {
		target := x.broken(workload)
		var offer said
		var button string
		x.await(t, "a button for the restart in the thread of the incident", 5*time.Minute, func() (bool, any) {
			all := chat.says()
			for _, m := range all {
				i := slices.IndexFunc(m.buttons, func(b string) bool { return strings.Contains(strings.ToLower(b), "restart") })
				if m.thread == root.at && i >= 0 {
					offer, button = m, m.buttons[i]
				}
			}
			return button != "", all
		})
		chat.presses(t, operator, offer, button)
		card := x.finds(t, chat, 2*time.Minute, "Approval needed", target)
		if card.only != "" || !slices.Contains(card.buttons, "Approve") {
			t.Fatalf("the card is %+v", card)
		}
		before, _, _ := x.written(t)
		chat.presses(t, approver, card, "Approve")
		x.finds(t, chat, time.Minute, "Sign in to link your account first")
		if n, _, _ := x.written(t); n != before {
			t.Fatalf("%d writes by the click of somebody who has not signed in", n-before)
		}
		chat.signsIn(t, approver)
		chat.presses(t, approver, card, "Approve")
		x.await(t, "the write", 5*time.Minute, func() (bool, any) { n, _, _ := x.written(t); return n == before+1, n - before })
		x.heals(t, workload)
		done := x.finds(t, chat, 20*time.Minute, "Approved: ", "1 of 1", "the condition is gone")
		if done.at != card.at || len(done.buttons) != 0 {
			t.Errorf("the end is told by %+v, want the card %s with no button", done, card.at)
		}
		if n, _, _ := x.written(t); n != before+1 {
			t.Errorf("one approval made %d writes", n-before)
		}
		x.await(t, "the end of the incident", 2*time.Minute, func() (bool, any) { r = x.incident(t, r.ID); return r.State == incidents.Resolved, r })
		if m := x.finds(t, chat, 5*time.Minute, "Resolved: "+r.Title); m.thread != root.at {
			t.Errorf("the end of the incident stands at %+v, want the thread %s", m, root.at)
		}
	})
}

// onDuty are the people of the policy, in the order in which it asks them.
var onDuty = []string{"amy", "ben"}

// alert is what the engine of a provider has for an incident.
type alert struct {
	asked          []string // whom, in their order
	answered, over bool
}

// pager is the far end of an on-call provider.
type pager interface {
	policy() string
	alerts(incident string) []alert
	// lapses has the time of the step pass in which nobody answered, and answers is somebody who does.
	lapses(incident string)
	answers(incident, who string)
}

// onCall is step 2 of leg A with a provider bound: the first person of the policy is asked once and
// acknowledges by aiopsctl, and in a second run the first step lapses and the page reaches the second one.
// beside gives the workload that breaks another name.
func onCall(x *leg, far pager, beside func(string)) {
	provider := x.m.Rows[OnCall]
	if provider == "" {
		x.Fatalf("the map %s binds no on-call provider", x.m.Name)
	}
	x.took = map[string][]time.Duration{}
	defer x.record()
	x.puts(x.T, admin, "PUT /v1/oncall/bindings", fmt.Sprintf(`{"match": %q, "provider": %q, "policy": %q}`, oncallproviders.Every, provider, far.policy()))

	page := func(t *testing.T, id string) (p oncallproviders.Page) {
		t.Helper()
		var list struct{ Pages []oncallproviders.Page }
		if x.get(t, operator, "/v1/incidents/"+id+"/pages", &list); len(list.Pages) > 1 {
			t.Fatalf("the incident has the pages %+v, want one", list.Pages)
		} else if len(list.Pages) == 1 {
			p = list.Pages[0]
		}
		return p
	}
	// breaks is a burst on the workload, which is one incident and asks the first person of the policy once.
	breaks := func(t *testing.T) string {
		t.Helper()
		x.breaks(t, workload)
		all := x.on(t, x.broken(workload))
		if len(all) != 1 {
			t.Fatalf("the burst made %d incidents, want one", len(all))
		}
		id := all[0].ID
		x.await(t, "the page", time.Minute, func() (bool, any) { p := page(t, id); return p.Status == oncallproviders.Sent, p })
		if got := far.alerts(id); len(got) != 1 || !slices.Equal(got[0].asked, onDuty[:1]) || got[0].answered {
			t.Fatalf("the engine has %+v for the incident, want one alert that asks %s", got, onDuty[0])
		}
		if lines := texts(x.timeline(t, id)); slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, oncallproviders.SaysNoProvider) }) {
			t.Errorf("the timeline says that nobody is bound: %q", lines)
		}
		return id
	}
	x.part("step 2 with a provider, the first person is asked once and acknowledges", func(t *testing.T) {
		id := breaks(t)
		x.must(t, operator, "incident", "ack", id)
		x.await(t, "the acknowledgement at the engine", 2*time.Minute, func() (bool, any) { got := far.alerts(id); return got[0].answered, got })
		if p := page(t, id); p.Status != oncallproviders.Acked || p.AckedBy == "" {
			t.Errorf("the page is %+v, want one that somebody acknowledged", p)
		}
		far.lapses(id)
		if got := far.alerts(id); len(got) != 1 || len(got[0].asked) != 1 {
			t.Errorf("behind the acknowledgement the engine has %+v, want nobody more asked", got)
		}
		x.heals(t, workload)
		x.await(t, "the end of the alert", 3*time.Minute, func() (bool, any) { got := far.alerts(id); return got[0].over, got })
	})
	x.part("step 2 with a provider, the first step lapses and the page reaches the second", func(t *testing.T) {
		beside("basket")
		id := breaks(t)
		far.lapses(id)
		if got := far.alerts(id); len(got) != 1 || !slices.Equal(got[0].asked, onDuty) {
			t.Fatalf("behind the first step the engine has %+v, want one alert that asked %q", got, onDuty)
		}
		far.answers(id, "Ben")
		x.await(t, "the answer of the second person", 3*time.Minute, func() (bool, any) {
			p := page(t, id)
			return p.Status == oncallproviders.Acked && p.AckedBy == "Ben" && p.AckedVia == oncallproviders.ViaProvider, p
		})
		x.heals(t, workload)
		x.await(t, "the end of the alert", 3*time.Minute, func() (bool, any) { got := far.alerts(id); return got[0].over, got })
	})
}
