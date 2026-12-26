// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// amy and bob are people of acme, and eve is one of globex.
var (
	amy = identitiesfake.Caller("acme", "amy", true)
	bob = identitiesfake.Caller("acme", "bob", true)
	eve = identitiesfake.Caller("globex", "eve", true)
)

// record is the case of what is read of an incident: whole by its id, in a list, line by line, and by
// its tenant alone.
func record(t *testing.T, v incidents.Incidents) {
	acme, globex := tenantsfake.As(t.Context(), "acme"), tenantsfake.As(t.Context(), "globex")
	on, err := v.On(acme, ref(t, "service:prod/shop/cart"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := v.Get(acme, on.ID)
	if err != nil || r.Incident != on || r.State != incidents.Open || r.Title == "" || r.Pillar == "" || r.Total != 2 || r.Firing != 2 || len(r.Members) != 2 || r.Opened.IsZero() || !r.Closed.IsZero() {
		t.Errorf("incidents/record: the incident is %+v, %v", r, err)
	}
	lines, err := v.Timeline(acme, on.ID, 0)
	if err != nil || len(lines) == 0 || lines[0].Seq != 1 || lines[0].Kind != incidents.TopicOpened || lines[0].Rule == "" || lines[0].Text == "" {
		t.Fatalf("incidents/record: the timeline is %+v, %v; want the opening first, with its rule", lines, err)
	}
	if e, ok := r.Tells(lines[0]); !ok || e.Incident != on.ID || e.Key != on.Key || e.Pillar != r.Pillar || e.Priority != r.Priority || e.Raised() || e.Entry != 1 {
		t.Errorf("incidents/record: the line of the opening tells %+v, %t", e, ok)
	}
	if err := v.Note(acme, on.ID, "nobody is on call"); err != nil {
		t.Fatal(err)
	}
	if more, err := v.Timeline(acme, on.ID, len(lines)); err != nil || len(more) != 1 || more[0].Kind != incidents.KindNote || more[0].Text != "nobody is on call" || more[0].Seq != len(lines)+1 {
		t.Errorf("incidents/record: after a note the timeline goes on with %+v, %v", more, err)
	} else if _, ok := r.Tells(more[0]); ok {
		t.Error("incidents/record: a note tells an event")
	}
	ids := func(ctx context.Context, f incidents.Filter) (out []string) {
		t.Helper()
		all, err := v.List(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range all {
			out = append(out, r.Key.String())
		}
		return out
	}
	const cart, a, b = "service:prod/shop/cart", "unmapped:a", "unmapped:b"
	all := ids(acme, incidents.Filter{})
	if want := []string{b, a, cart, cart}; !slices.Equal(all, want) {
		t.Errorf("incidents/record: the incidents are %v, want %v", all, want)
	}
	if got := ids(acme, incidents.Filter{Open: true}); !slices.Equal(got, []string{a, cart}) {
		t.Errorf("incidents/record: the open ones are %v", got)
	}
	if got := ids(acme, incidents.Filter{State: incidents.Resolved, Limit: 1}); !slices.Equal(got, []string{b}) {
		t.Errorf("incidents/record: the last one that is resolved is %v", got)
	}
	first, err := v.List(acme, incidents.Filter{Limit: 2})
	if err != nil || len(first) != 2 {
		t.Fatalf("incidents/record: a page of two has %d, %v", len(first), err)
	}
	if got := ids(acme, incidents.Filter{After: first[1].ID}); !slices.Equal(got, all[2:]) {
		t.Errorf("incidents/record: the page after the first is %v, want %v", got, all[2:])
	}
	_, err = v.Get(globex, on.ID)
	_, err2 := v.Timeline(globex, on.ID, 0)
	for _, err := range []error{err, err2, v.Note(globex, on.ID, "x"), v.Close(globex, eve, on.ID, ""), v.Rate(globex, eve, on.ID, incidents.Feedback{Rating: incidents.Wrong})} {
		if !errors.Is(err, incidents.ErrNotFound) {
			t.Errorf("incidents/record: the incident of another tenant: %v, want ErrNotFound", err)
		}
	}
	if got := ids(globex, incidents.Filter{}); !slices.Equal(got, []string{b}) {
		t.Errorf("incidents/record: another tenant sees %v", got)
	}
}

// people is the case of what a person does to one incident.
func people(t *testing.T, v incidents.Incidents) {
	acme := tenantsfake.As(t.Context(), "acme")
	on, err := v.On(acme, ref(t, "unmapped:a"))
	if err != nil {
		t.Fatal(err)
	}
	for what, by := range map[string]identities.Caller{"nobody": {}, "a caller of another tenant": eve} {
		_, err := v.Investigate(acme, by, on.ID)
		for _, err := range []error{err, v.Close(acme, by, on.ID, ""), v.Rate(acme, by, on.ID, incidents.Feedback{Rating: incidents.Wrong}), v.Merge(acme, by, on.ID, "x")} {
			if !errors.Is(err, incidents.ErrCaller) {
				t.Errorf("incidents/people: a request of %s: %v, want ErrCaller", what, err)
			}
		}
	}
	// An incident that is investigated on demand has no run before somebody asks, and one run then.
	if r, err := v.Get(acme, on.ID); err != nil || len(r.Runs) != 0 {
		t.Errorf("incidents/people: before anybody asks the runs are %+v, %v", r.Runs, err)
	}
	run, err := v.Investigate(acme, amy, on.ID)
	if err != nil || run.ID == "" || run.By != amy.Subject() || run.State != incidents.RunWaiting {
		t.Fatalf("incidents/people: a run that is asked for is %+v, %v", run, err)
	}
	if again, err := v.Investigate(acme, bob, on.ID); err != nil || again.ID != run.ID {
		t.Errorf("incidents/people: the second request gives %+v, %v; want the run that waits", again, err)
	}
	for what, f := range map[string]incidents.Feedback{"nothing": {}, "another word": {Rating: "good"}, "a long text": {Fix: strings.Repeat("x", incidents.MaxNote+1)}} {
		if err := v.Rate(acme, amy, on.ID, f); !errors.Is(err, incidents.ErrRequest) {
			t.Errorf("incidents/people: feedback that is %s: %v, want ErrRequest", what, err)
		}
	}
	for _, x := range []struct {
		by identities.Caller
		f  incidents.Feedback
	}{{amy, incidents.Feedback{Rating: incidents.Helpful}}, {bob, incidents.Feedback{Rating: incidents.Helpful}}, {amy, incidents.Feedback{Rating: incidents.Wrong, Fix: "it was the cache"}}} {
		if err := v.Rate(acme, x.by, on.ID, x.f); err != nil {
			t.Fatal(err)
		}
	}
	if err := v.Close(acme, amy, on.ID, "the cache was emptied"); err != nil {
		t.Fatal(err)
	}
	r, err := v.Get(acme, on.ID)
	if err != nil || r.State != incidents.Resolved || r.Closed.IsZero() || len(r.Runs) != 1 || r.Runs[0].State != incidents.RunCancelled {
		t.Errorf("incidents/people: the incident that a person closed is %+v, %v; want it resolved, and its run cancelled", r, err)
	}
	last := map[string]string{}
	for _, f := range r.Feedback {
		last[f.By] += string(f.Rating) + "/" + f.Fix
	}
	if len(last) != 2 || last[amy.Subject()] != "/the cache was emptied" || last[bob.Subject()] != "helpful/" {
		t.Errorf("incidents/people: the feedback is %+v; want the last of each person", r.Feedback)
	}
	if _, err := v.On(acme, on.Key); !errors.Is(err, incidents.ErrNotFound) {
		t.Errorf("incidents/people: the key of the closed incident: %v, want ErrNotFound", err)
	}
	_, err = v.Investigate(acme, amy, on.ID)
	if err2 := v.Close(acme, amy, on.ID, ""); !errors.Is(err, incidents.ErrState) || !errors.Is(err2, incidents.ErrState) {
		t.Errorf("incidents/people: a run and an end of an incident that has ended: %v and %v, want ErrState", err, err2)
	}
	if err := v.Rate(acme, bob, on.ID, incidents.Feedback{Rating: incidents.Wrong}); err != nil {
		t.Errorf("incidents/people: feedback on an incident that has ended: %v", err)
	}
	// Nobody investigates a storm.
	id, err := v.Open(acme, incidents.Opening{Key: ref(t, "storm:now"), Pillar: "incident", Title: "A storm", Priority: "P2", Basis: "the rate"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Investigate(acme, amy, id); !errors.Is(err, incidents.ErrState) {
		t.Errorf("incidents/people: a run on a storm: %v, want ErrState", err)
	}
}

// merge is the case of two incidents that a person makes one.
func merge(t *testing.T, e *Env, v incidents.Incidents) {
	acme := tenantsfake.As(t.Context(), "acme")
	cart, err := v.On(acme, ref(t, "service:prod/shop/cart"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := v.On(acme, ref(t, "unmapped:a"))
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Merge(acme, amy, a.ID, a.ID); !errors.Is(err, incidents.ErrState) {
		t.Errorf("incidents/merge: into itself: %v, want ErrState", err)
	}
	if err := v.Merge(acme, amy, a.ID, "none"); !errors.Is(err, incidents.ErrNotFound) {
		t.Errorf("incidents/merge: into none: %v, want ErrNotFound", err)
	}
	if err := v.Merge(acme, amy, a.ID, cart.ID); err != nil {
		t.Fatal(err)
	}
	if r, err := v.Get(acme, a.ID); err != nil || r.State != incidents.Merged || r.Into != cart.ID {
		t.Errorf("incidents/merge: the merged incident is %+v, %v", r, err)
	}
	if in, err := v.Holding(acme, "a"); err != nil || in != cart {
		t.Errorf("incidents/merge: its alert is with %+v, %v; want the incident that survives", in, err)
	}
	if r, err := v.Get(acme, cart.ID); err != nil || r.Total != 3 || r.Firing != 3 || len(r.Members) != 3 {
		t.Errorf("incidents/merge: the incident that survives is %+v, %v; want the three alerts", r, err)
	}
	if got, err := e.behind(acme, v, "change-3"); err != nil || !slices.Equal(got, []string{"ingest one", "other two"}) {
		t.Errorf("incidents/merge: behind a change of the merged incident are %v, %v; want the alerts of the one that survives", got, err)
	}
	if err := v.Merge(acme, amy, cart.ID, a.ID); !errors.Is(err, incidents.ErrNotFound) {
		t.Errorf("incidents/merge: into an incident that has ended: %v, want ErrNotFound", err)
	}

	// A condition goes with its incident as an alert does, and its end is its own.
	one, two := ref(t, "control:one"), ref(t, "control:two")
	opens := func(key entity.Ref) string {
		t.Helper()
		id, err := v.Open(acme, incidents.Opening{Key: key, Pillar: "compliance", Title: "A control fails", Priority: "P3", Basis: "a finding"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	after := func(what, id string, state incidents.State, firing int) {
		t.Helper()
		if r, err := v.Get(acme, id); err != nil || r.State != state || r.Firing != firing {
			t.Errorf("incidents/merge: %s the incident is %s, and %d of it fire, %v; want %s and %d", what, r.State, r.Firing, err, state, firing)
		}
	}
	over := func(key entity.Ref) {
		t.Helper()
		if err := v.Resolve(acme, key, "it passes"); err != nil {
			t.Fatal(err)
		}
	}
	first, second := opens(one), opens(two)
	if err := v.Merge(acme, amy, first, second); err != nil {
		t.Fatal(err)
	}
	after("with two conditions", second, incidents.Open, 2)
	over(two)
	after("while the merged condition is there", second, incidents.Open, 1)
	if id := opens(one); id != second {
		t.Errorf("incidents/merge: the merged condition that is there still has the incident %s, want %s", id, second)
	}
	if err := v.Merge(acme, amy, second, cart.ID); err != nil {
		t.Fatal(err)
	}
	after("with a condition beside its alerts", cart.ID, incidents.Open, 4)
	over(one)
	after("once the condition is over", cart.ID, incidents.Open, 3)
}
