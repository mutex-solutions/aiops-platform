// SPDX-License-Identifier: Apache-2.0

package incidents_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// The moves are those of the table of 05-c3-pillars.md section 5.3: what has ended moves no more, and
// nobody merges or closes an incident while a write is under way.
func TestTheMoves(t *testing.T) {
	want := map[incidents.State]string{
		incidents.Open: "investigating awaiting_approval escalated resolved merged", incidents.Investigating: "open awaiting_approval resolved merged",
		incidents.AwaitingApproval: "open remediating escalated resolved merged", incidents.Remediating: "awaiting_approval verifying",
		incidents.Verifying: "open awaiting_approval escalated resolved", incidents.Escalated: "resolved merged",
	}
	for _, from := range incidents.States() {
		var got []string
		for _, to := range incidents.States() {
			if from.To(to) {
				got = append(got, string(to))
			}
		}
		if strings.Join(got, " ") != want[from] || from.Ended() != (want[from] == "") {
			t.Errorf("%s goes to %v, want %q", from, got, want[from])
		}
	}
	for _, c := range []struct {
		from, to incidents.State
		want     string
	}{{incidents.Open, incidents.Verifying, "[awaiting_approval remediating verifying] true"}, {incidents.Remediating, incidents.Open, "[verifying open] true"},
		{incidents.Investigating, incidents.Remediating, "[awaiting_approval remediating] true"}, {incidents.Open, incidents.Open, "[] true"}, {incidents.Escalated, incidents.Open, "[] false"}} {
		if way, ok := c.from.Way(c.to); fmt.Sprint(way, ok) != c.want {
			t.Errorf("from %s to %s by %v %v, want %s", c.from, c.to, way, ok, c.want)
		}
	}
}

// Of the events of an incident, whose priority only rises, one meets each threshold (row 3 of the P1
// list): at the opening, or at the join that lifts it there.
func TestOneEventMeetsAThreshold(t *testing.T) {
	events := []incidents.Event{{Priority: "P4"}, {Was: "P4", Priority: "P4"}, {Was: "P4", Priority: "P3"}, {Was: "P3", Priority: "P1"}, {Was: "P1", Priority: "P1"}}
	for threshold, want := range map[string]int{"P1": 3, "P2": 3, "P3": 2, "P4": 0} {
		for i, e := range events {
			if e.Meets(threshold) != (i == want) {
				t.Errorf("the event %d, %+v, meets %s: %t", i, e, threshold, e.Meets(threshold))
			}
		}
	}
}

func TestUncovered(t *testing.T) {
	r := incidents.Run{ID: "r", State: incidents.RunComplete}
	if r.Uncovered() != "" {
		t.Errorf("an answer that covers all says %q", r.Uncovered())
	}
	r.AlertsAfter, r.ChangesAfter = 3, 1
	const want = "3 alerts and 1 change arrived after this analysis started and are not accounted for."
	if b, err := json.Marshal(r); err != nil || r.Uncovered() != want || !strings.Contains(string(b), `"uncovered":"`+want) || !strings.Contains(string(b), `"id":"r"`) {
		t.Errorf("the line is %q and the JSON %s, %v", r.Uncovered(), b, err)
	}
	if r.State = incidents.RunRunning; r.Uncovered() != "" {
		t.Error("a run with no answer yet has the marker")
	}
}

func TestEntitiesOf(t *testing.T) {
	s := signals.Stored{Canonical: map[string]string{"cluster": "c1", "namespace": "shop", "workload_kind": "Deployment", "workload": "web", "node": "n1", "env": "prod", "service": "cart"}}
	if got := fmt.Sprint(incidents.EntitiesOf(s)); got != "[service:prod/shop/cart workload:c1/shop/Deployment/web host:"+entity.HostForms()[2]+"/c1/n1 namespace:c1/shop]" {
		t.Errorf("the entities are %s", got)
	}
	if got := incidents.EntitiesOf(signals.Stored{Canonical: map[string]string{"cluster": "c1"}}); len(got) != 0 {
		t.Errorf("an alert that names its cluster alone has %v", got)
	}
}
