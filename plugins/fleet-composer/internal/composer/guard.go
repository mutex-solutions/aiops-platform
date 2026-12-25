// SPDX-License-Identifier: Apache-2.0

package composer

import (
	"context"
	"fmt"
	"sync"
	"time"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// guardKey names a guard: a row, which is the activation that registered its templates, for the
// tenant of a call, or for none, as in aiopsctl.
type guardKey struct {
	row    context.Context
	tenant string
}

// guard is the cap and the breaker of one row for one tenant.
type guard struct {
	places chan struct{} // one per call in flight

	mu     sync.Mutex
	failed int       // the calls that failed in a row
	until  time.Time // with the breaker open: when it lets the next trial through
	opened int       // how often the breaker opened: what a call was admitted under
}

func (r *registry) guard(ctx context.Context, w *row) *guard {
	k := guardKey{row: w.c.Std()}
	if h, ok := tenants.FromContext(ctx); ok {
		k.tenant = h.Tenant()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.guards[k] == nil {
		r.guards[k] = &guard{places: make(chan struct{}, r.cfg.InFlight)}
	}
	return r.guards[k]
}

// admit reports whether the breaker lets a call through, and how often it had opened then.
func (g *guard) admit(cfg Limits) (opened int, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failed >= cfg.BreakAfter {
		now := time.Now()
		if now.Before(g.until) {
			return 0, false
		}
		g.until = now.Add(cfg.Rest)
	}
	return g.opened, true
}

// settle counts a call that was admitted when the breaker had opened admitted times. A call from
// before the breaker opened says nothing of the row since, so a trial alone closes it. settle
// reports whether this call opened the breaker or closed it.
func (g *guard) settle(cfg Limits, admitted int, failed bool) (opened, closed bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if admitted != g.opened {
		return false, false
	}
	if !failed {
		closed, g.failed = g.failed >= cfg.BreakAfter, 0
		return false, closed
	}
	if g.failed++; g.failed >= cfg.BreakAfter {
		g.until = time.Now().Add(cfg.Rest)
	}
	if g.failed == cfg.BreakAfter {
		g.opened++
		return true, false
	}
	return false, false
}

// body calls the template of w under the guard of its row: a place under the cap, a closed
// breaker, a lease on the row's fiber and the deadline. A body that does not parse alone is a
// failure of the template: it could close the block around it.
//
// ponytail: the deadline is the end of the context that the template has. One that ignores it
// holds its caller and a place, which the cap contains; to leave it needs a tracked goroutine per
// call, when a row may run code that breaks the contract.
func (r *registry) body(ctx context.Context, w *row, v fleettemplates.Values) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	g := r.guard(ctx, w)
	within, cancel := context.WithTimeout(ctx, r.cfg.Deadline)
	defer cancel()
	select {
	case g.places <- struct{}{}:
		defer func() { <-g.places }()
	case <-within.Done():
		return "", fmt.Errorf("%w: no place: %w", fleettemplates.ErrWithheld, within.Err())
	}
	admitted, ok := g.admit(r.cfg)
	if !ok {
		return "", fmt.Errorf("%w: its calls failed in a row", fleettemplates.ErrWithheld)
	}
	leave, ok := w.c.Enter()
	if !ok {
		return "", fleettemplates.ErrStale
	}
	defer leave()
	out, err := contained(func() (string, error) { return w.t.Body(within, v) })
	if err == nil {
		err = Parse(out)
	}
	if err != nil && ctx.Err() != nil {
		return "", err // the caller's own context ended: the call says nothing of the row
	}
	switch opened, closed := g.settle(r.cfg, admitted, err != nil); {
	case opened:
		r.log.Warn("the breaker of a template row opened: nothing is composed with it until a trial succeeds", "template", w.spec.Name, "error", err)
	case closed:
		r.log.Info("the breaker of a template row closed", "template", w.spec.Name)
	}
	return out, err
}

// contained makes a panic of the template the error of its call.
func contained(call func() (string, error)) (out string, err error) {
	defer func() {
		if p := recover(); p != nil {
			out, err = "", fmt.Errorf("it panicked: %v", p)
		}
	}()
	return call()
}
