// SPDX-License-Identifier: Apache-2.0

package toolchangelookup_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	toolchangelookup "github.com/mutex-solutions/aiops-platform/plugins/tool-change-lookup"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	toolsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var began = time.Date(2027, 1, 12, 9, 14, 0, 0, time.UTC)

func ref(t testing.TB, s string) entity.Ref {
	t.Helper()
	r, err := entity.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// stand is the tool over the ledger and the incident i-1 of acme, whose alert started a minute before
// it opened.
type stand struct {
	*testing.T
	root  *kernel.Root
	row   *kernel.Fiber
	tools *toolsfake.Fake

	mu     sync.Mutex
	asked  int
	scope  changes.Scope
	window changes.Window
	found  []changes.Candidate
	more   bool
	broken error
	hold   chan struct{}
}

type (
	ledger struct {
		changes.Changes
		s *stand
	}
	cases struct {
		incidents.Incidents
		s *stand
	}
	board struct {
		signals.Registry
		s *stand
	}
)

func (s *stand) comes(ctx context.Context) error {
	s.mu.Lock()
	s.asked++
	hold, err := s.hold, s.broken
	s.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

func (l ledger) Candidates(ctx context.Context, q changes.Scope) (changes.Candidates, error) {
	if err := l.s.comes(ctx); err != nil {
		return changes.Candidates{}, err
	}
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	l.s.scope = q
	return changes.Candidates{Since: q.Began.Add(-24 * time.Hour), List: l.s.found}, nil
}

func (l ledger) Landed(ctx context.Context, w changes.Window) (changes.Landed, error) {
	if err := l.s.comes(ctx); err != nil {
		return changes.Landed{}, err
	}
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	l.s.window = w
	return changes.Landed{List: l.s.found, More: l.s.more}, w.Check()
}

func (c cases) Get(ctx context.Context, id string) (incidents.Record, error) {
	if h, _ := tenants.FromContext(ctx); h.Tenant() != "acme" || id != "i-1" {
		return incidents.Record{}, incidents.ErrNotFound
	}
	key := ref(c.s, "service:prod/shop/cart")
	return incidents.Record{Incident: incidents.Incident{ID: id, Key: key}, Opened: began, Entities: []entity.Ref{key}, Members: []incidents.Alert{{Row: "hook", SourceID: "a"}}}, nil
}

func (b board) Latest(context.Context, string, string) (signals.Stored, error) {
	return signals.Stored{Signal: signals.Signal{State: signals.Firing, StartsAt: began.Add(-time.Minute)}}, nil
}

func newStand(t *testing.T) *stand {
	s := &stand{T: t, root: kerneltest.New(t), found: []changes.Candidate{{ID: "ext-1", Match: changes.MatchKey, Source: "argocd", Actor: changes.Automation, Start: began.Add(-time.Hour), Outcome: "synced", Targets: []entity.Ref{ref(t, "service:prod/shop/cart")}, Summary: "cart at the revision 2.4.1"}}}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/world", Provides: []kernel.AnyKey{changes.Key, incidents.Key, signals.Key}, Apply: func(c *kernel.Context, _ any) error {
		return errors.Join(changes.Key.Provide(c, changes.Changes(ledger{s: s})), incidents.Key.Provide(c, incidents.Incidents(cases{s: s})), signals.Key.Provide(c, signals.Registry(board{s: s})))
	}}))
	s.row = s.root.Plugin(toolchangelookup.Plugin, nil)
	return s
}

func req(args string) tools.InvokeRequest {
	return tools.InvokeRequest{Name: toolchangelookup.Name, Args: json.RawMessage(args)}
}

const window = `"cluster":"prod","namespace":"shop","from":"2027-01-11T00:00:00Z","to":"2027-01-12T00:00:00Z"`

// The obligations half of the suite of tools runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountTools) }

// MountTools is the mount that step 5 of plugin check looks up by its name.
func MountTools(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newStand(t)
	return conformance.Contribution(s.row, conformance.World{
		Calls: []tools.InvokeRequest{req(`{"operation":"incident","incident":"i-1"}`), req(`{"operation":"namespace",` + window + `,"limit":10}`)},
		Refused: []tools.InvokeRequest{req(`{"operation":"incident"}`), req(`{"operation":"incident","incident":"i-2"}`),
			req(`{"operation":"namespace","cluster":"","namespace":"shop","from":"2027-01-11T00:00:00Z","to":"2027-01-12T00:00:00Z","limit":1}`),
			req(`{"operation":"namespace","cluster":"prod","namespace":"shop","from":"2026-11-11T00:00:00Z","to":"2027-01-12T00:00:00Z","limit":1}`)},
		Traffic: func() (all, writes int) { s.mu.Lock(); defer s.mu.Unlock(); return s.asked, 0 },
		Break:   func() { s.mu.Lock(); defer s.mu.Unlock(); s.broken = errors.New("the database is away") },
		Stall: func() func() {
			hold := make(chan struct{})
			s.mu.Lock()
			defer s.mu.Unlock()
			s.hold = hold
			return func() { close(hold) }
		},
	}), s.root
}

func (s *stand) invoke(subject, args string) *tools.InvokeResult {
	s.Helper()
	if s.tools == nil {
		var p kernel.Plugin
		s.tools, p = toolsfake.New()
		if err := s.root.Plugin(p, nil).Await(s.Context()); err != nil {
			s.Fatal(err)
		}
		if err := s.row.Await(s.Context()); err != nil {
			s.Fatal(err)
		}
	}
	t, ok := s.tools.Contribution(toolchangelookup.Name)
	if !ok {
		s.Fatal("the row registers no tool")
	}
	r := req(args)
	r.Subject = subject
	return tools.Answer(t.Invoke(tenantsfake.As(s.Context(), "acme"), &r))
}

// For an incident the tool asks what context-pack asks, and writes the changes as the first message has
// them: that of the run where the model names none, and none of another tenant or of another subject.
func TestTheChangesOfAnIncident(t *testing.T) {
	s := newStand(t)
	const args = `{"operation":"incident"}`
	r := s.invoke(incidents.Subject("i-1"), args)
	want := "incident, the changes since 2027-01-11T09:13:00Z: incident:i-1\n" + s.found[0].Text() + "\n"
	if r.Status != tools.OK || r.Body != want || !slices.Equal(changes.CandidateIDs(r.Body), []string{"ext-1"}) {
		t.Errorf("the answer is %s %q, want %q", r.Status, r.Body, want)
	}
	if s.scope.Key != ref(t, "service:prod/shop/cart") || !s.scope.Began.Equal(began.Add(-time.Minute)) || len(s.scope.Entities) != 1 {
		t.Errorf("the ledger was asked for %+v; want the scope of the incident", s.scope)
	}
	if named := s.invoke("", `{"operation":"incident","incident":"i-1"}`); named.Body != want {
		t.Errorf("by its id the answer is %q", named.Body)
	}
	for subject, says := range map[string]string{"": "about no incident", "service:prod/shop/cart": "about no incident", incidents.Subject("i-9"): `no incident "i-9"`} {
		if r := s.invoke(subject, args); r.Status != tools.Refused || !strings.Contains(r.Body, says) {
			t.Errorf("for the subject %q: %s %q, want it refused with %q", subject, r.Status, r.Body, says)
		}
	}
	s.found = nil
	if r := s.invoke(incidents.Subject("i-1"), args); r.Status != tools.OK || !strings.Contains(r.Body, "Nothing matched") {
		t.Errorf("with no candidate: %s %q", r.Status, r.Body)
	}
}

// A namespace is read over the range that was asked for, with what is left out.
func TestTheChangesOfANamespace(t *testing.T) {
	s := newStand(t)
	s.found[0].Match, s.more = "", true
	r := s.invoke("", `{"operation":"namespace",`+window+`,"limit":1}`)
	if r.Status != tools.OK || !strings.HasPrefix(r.Body, "namespace from 2027-01-11T00:00:00Z to 2027-01-12T00:00:00Z: namespace:prod/shop\next-1: by argocd (automation) at 2027-01-12T08:14:00Z, synced, on service:prod/shop/cart; cart at the revision 2.4.1\n") ||
		len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "at its limit of 1") {
		t.Errorf("the answer is %+v", r)
	}
	if want := (changes.Window{On: ref(t, "namespace:prod/shop"), From: time.Date(2027, 1, 11, 0, 0, 0, 0, time.UTC), To: time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC), Limit: 1}); s.window != want {
		t.Errorf("the ledger was asked for %+v, want %+v", s.window, want)
	}
	if f := r.Reference; f == nil || f.Query != "namespace:prod/shop" || f.From.IsZero() {
		t.Errorf("the reference is %+v", f)
	}
}
