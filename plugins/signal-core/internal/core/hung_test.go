// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/guard"
)

// site is a row under a clock of the test, which withholds it after calls of three tenants.
type site struct {
	*testing.T
	*hung
	at time.Time
}

func newSite(t *testing.T) *site {
	s := &site{T: t, at: time.Now()}
	s.hung = &hung{lim: Guard{InFlight: 2, BreakAfter: 3, Rest: time.Minute}, now: func() time.Time { return s.at }, log: slog.New(slog.DiscardHandler), rows: map[string]*hangs{}}
	return s
}

// calls makes a call that ends as end, a second after the last one, and wants it to be let through or refused.
func (s *site) calls(tenant string, end, want error) {
	s.Helper()
	s.at = s.at.Add(time.Second)
	leave, err := s.enter(s.Context(), tenant, "sender")
	if !errors.Is(err, want) {
		s.Fatalf("a call for %s: %v, want %v", tenant, err, want)
	}
	if err == nil {
		leave(end)
	}
}

var late = context.DeadlineExceeded

// A row that hangs for several tenants is asked once for each rest, until it answers. One that hangs for
// the payloads of fewer goes on for the others, and a call that the guard withheld says nothing.
func TestARowThatHangsForSeveralTenants(t *testing.T) {
	s := newSite(t)
	for range 5 {
		s.calls("acme", late, nil)
	}
	s.calls("globex", nil, nil) // it answers
	for range 5 {
		s.calls("acme", late, nil)
	}
	s.calls("globex", late, nil) // once, as one that is busy with acme may
	s.calls("globex", guard.ErrOpen, nil)
	s.calls("globex", late, nil)
	s.calls("initech", late, nil)
	s.calls("umbrella", nil, guard.ErrOpen)
	s.at = s.at.Add(time.Minute)
	s.calls("umbrella", late, nil) // the trial
	s.calls("umbrella", nil, guard.ErrOpen)
	s.at = s.at.Add(time.Minute)
	s.calls("umbrella", errors.New("it answers that it cannot"), nil)
	s.calls("acme", nil, nil)
	if len(s.rows) != 0 {
		t.Errorf("%d rows are kept that are well", len(s.rows))
	}
	for range 2 {
		if _, err := s.enter(t.Context(), "acme", "sender"); err != nil {
			t.Fatal(err)
		}
	}
	s.calls("globex", nil, guard.ErrBusy)
	if _, err := s.enter(t.Context(), "globex", "another"); err != nil {
		t.Errorf("a call of another row: %v", err)
	}
}

// The tenants that wait for a row take turns, so one with many payloads that hang does not take the trial
// from the others at each rest. A turn is not kept for a tenant that asks no more, and one of which nothing
// came is the next one's.
func TestTheTenantsOfARowThatHangsTakeTurns(t *testing.T) {
	s := newSite(t)
	shut := func() {
		t.Helper()
		for _, tenant := range []string{"acme", "globex", "evil"} {
			s.calls(tenant, late, nil)
		}
		s.at = s.at.Add(time.Minute - 5*time.Second)
		s.calls("acme", nil, guard.ErrOpen)
		s.calls("globex", nil, guard.ErrOpen)
		s.at = s.at.Add(5 * time.Second)
	}
	shut()
	s.calls("evil", late, guard.ErrOpen)
	s.calls("globex", late, guard.ErrOpen) // acme has waited for longer
	s.calls("acme", guard.ErrOpen, nil)    // its own breaker withholds the call
	s.calls("evil", late, guard.ErrOpen)
	s.calls("globex", nil, nil)
	s.calls("evil", late, nil)
	s.calls("globex", nil, nil)

	shut()
	s.at = s.at.Add(waits)
	s.calls("evil", late, nil)
}

// A tenant that finds every place of the row taken has the next one that is free before each tenant with
// more calls in flight, for as long as its job looks for one.
func TestATenantHoldsNotEveryPlaceOfARow(t *testing.T) {
	s := newSite(t)
	s.lim.InFlight = 3
	var leaves []func(error)
	enter := func() {
		t.Helper()
		leave, err := s.enter(t.Context(), "acme", "sender")
		if err != nil {
			t.Fatal(err)
		}
		leaves = append(leaves, leave)
	}
	for range 3 {
		enter()
	}
	s.calls("globex", nil, guard.ErrBusy)
	leaves[0](nil) // the row answers acme
	s.calls("acme", nil, guard.ErrBusy)
	s.calls("initech", nil, nil) // it has no more calls in flight than globex
	s.calls("globex", nil, nil)
	enter() // nobody waits
	s.calls("globex", nil, guard.ErrBusy)
	leaves[1](nil)
	leaves[2](nil)
	enter() // of two places, one is for globex
	s.calls("acme", nil, guard.ErrBusy)
	s.at = s.at.Add(waits)
	enter() // globex asks no more
}
