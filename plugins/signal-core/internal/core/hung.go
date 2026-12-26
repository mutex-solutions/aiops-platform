// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/guard"
)

// hung is what one row takes of the workers of this process over all tenants, beside the guard, which
// knows each tenant by itself: a parser of another process that answers nothing holds a worker for its
// whole deadline, for as many tenants as send to it. So the calls of a row in flight have the cap that
// they have for one tenant, and once the deadline ended calls of as many tenants as Guard.BreakAfter
// says, with no answer between them, one call for each rest finds out whether the row answers again.
// The tenants that wait take turns at it. A tenant that finds every place taken has the next one before
// each tenant with more calls in flight. So the payloads of one tenant neither shut a row nor keep it shut
// for another one, and hold it up for no longer than a deadline and away.
type hung struct {
	lim Guard
	now func() time.Time
	log *slog.Logger

	mu   sync.Mutex
	rows map[string]*hangs
}

type hangs struct {
	flying map[string]int       // the calls of each tenant that are in flight
	full   map[string]time.Time // when each tenant that waits for a place found none last
	late   map[string]time.Time // since the row last answered: when each tenant whose call the deadline ended had its last one
	asked  map[string]time.Time // when each tenant was withheld last
	until  time.Time            // where it is open: the next call is let through then
}

// waits is how long a tenant that was withheld has its turn or its place kept: its job looks again after away, and
// then has to find a worker.
const waits = 3 * away

func (h *hung) open(r *hangs) bool { return len(r.late) >= max(h.lim.BreakAfter, 2) }

// place reports whether one is free for the tenant, beside those of the tenants that wait with fewer calls
// in flight.
func (r *hangs) place(tenant string, places int, now time.Time) bool {
	for _, n := range r.flying {
		places -= n
	}
	if places > 0 {
		for other, at := range r.full {
			if now.Sub(at) < waits && r.flying[other] < r.flying[tenant] {
				places--
			}
		}
	}
	return places > 0
}

// turn reports whether no other tenant that waits has gone without a call for longer than this one.
func (r *hangs) turn(tenant string, now time.Time) bool {
	for other, at := range r.asked {
		if now.Sub(at) < waits && r.late[other].Before(r.late[tenant]) {
			return false
		}
	}
	return true
}

// enter takes a place for a call of the row, or refuses it with an error of the guard. leave gives the place
// back and hears how the call ended.
func (h *hung) enter(ctx context.Context, tenant, row string) (leave func(error), err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, now := h.rows[row], h.now()
	if r == nil {
		r = &hangs{flying: map[string]int{}, full: map[string]time.Time{}, late: map[string]time.Time{}, asked: map[string]time.Time{}}
		h.rows[row] = r
	}
	trial := h.open(r)
	switch {
	case !r.place(tenant, h.lim.InFlight, now):
		r.full[tenant] = now
		return nil, guard.ErrBusy
	case trial && (now.Before(r.until) || !r.turn(tenant, now)):
		r.asked[tenant] = now
		return nil, guard.ErrOpen
	case trial:
		delete(r.asked, tenant)
		r.until = now.Add(h.lim.Rest)
	}
	delete(r.full, tenant)
	r.flying[tenant]++
	return func(err error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if r.flying[tenant]--; r.flying[tenant] == 0 {
			delete(r.flying, tenant)
		}
		switch {
		case ctx.Err() != nil, errors.Is(err, guard.ErrBusy), errors.Is(err, guard.ErrOpen), errors.Is(err, guard.ErrLeaving): // nobody asked the row, or nobody waited for it
			if trial && h.open(r) { // it had its turn, and the next one need not wait for that
				r.late[tenant], r.until = h.now(), time.Time{}
			}
		case errors.Is(err, context.DeadlineExceeded):
			r.late[tenant] = h.now()
			if h.open(r) {
				r.until = h.now().Add(h.lim.Rest)
				h.log.WarnContext(ctx, "a row answers nothing for several tenants, and is asked once for each rest", "row", row, "tenants", len(r.late))
			}
		default:
			clear(r.late)
			clear(r.asked)
		}
		if len(r.flying) == 0 && len(r.late) == 0 {
			delete(h.rows, row)
		}
	}, nil
}
