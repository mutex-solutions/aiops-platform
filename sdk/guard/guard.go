// SPDX-License-Identifier: Apache-2.0

// Package guard is the owner-side guard that a dispatcher keeps around each call of a
// contribution (07-c4-plugin-sdk.md section 4.1, M2): a cap on the calls in flight and a
// breaker, both per tenant and row, a lease on the contribution's fiber and a deadline. It
// imports the standard library only.
//
// A breaker opens after a run of failed calls and withholds every call. Once each rest it
// lets one through as a trial, and only a trial closes it: a call that was admitted before
// the breaker opened says nothing of the row since. A call that ends with its caller's own
// context is no failure. A panic of the contribution is one, and ends in Do.
package guard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// The refusals of Do. A contribution whose own dispatcher has a guard may return one too, so
// who must tell a call that was withheld from one that failed looks at whether call ran.
var (
	// ErrBusy reports that the calls of the row for the tenant are at their cap.
	ErrBusy = errors.New("guard: the calls of the row are at their cap")
	// ErrOpen reports that the breaker of the row for the tenant is open.
	ErrOpen = errors.New("guard: the breaker of the row is open")
	// ErrLeaving reports that the fiber of the contribution is unloading.
	ErrLeaving = errors.New("guard: the row is leaving")
	// ErrPanic is in the error of a call that panicked.
	ErrPanic = errors.New("guard: the call panicked")
)

// Limits are the limits of each row for each tenant, all positive.
type Limits struct {
	Deadline             time.Duration // of one call: its context ends then
	InFlight, BreakAfter int           // the calls in flight, and the failures in a row that open the breaker
	Rest                 time.Duration // how long an open breaker withholds every call before a trial
}

// Guard holds the rows of one activation of a dispatcher.
type Guard struct {
	lim Limits
	now func() time.Time
	log *slog.Logger

	mu   sync.Mutex
	rows map[key]*row // the rows with a call in flight or a failure behind them
}

type key struct{ tenant, row string }

type row struct {
	flying int       // the calls in flight
	failed int       // the calls that failed in a row
	until  time.Time // with the breaker open: when it lets the next trial through
	opened int       // how often the breaker opened: what a call was admitted under
}

// New returns a guard that has seen no call. It says in log when a breaker opens or closes.
func New(l Limits, now func() time.Time, log *slog.Logger) *Guard {
	return &Guard{lim: l, now: now, log: log, rows: map[key]*row{}}
}

// Do runs call for the tenant on the contribution of row, "" being the tenant of a call that
// has none, and returns its error unchanged. It makes no call where the cap or the breaker
// withholds it, or where enter, the lease on the fiber of the contribution
// (kernel.Context.Enter), is refused. attrs join the record of a breaker that this call opens
// or closes.
//
// ponytail: the deadline reaches a contribution as the end of its context, which it owes
// heed. One that does not holds its caller and a place of its row, so the cap contains it.
// Leaving such a call at the deadline needs a goroutine per call that the kernel tracks: add
// it when a row may run code that breaks that contract.
func (g *Guard) Do(ctx context.Context, tenant, row string, enter func() (leave func(), ok bool), call func(context.Context) error, attrs ...any) (err error) {
	k := key{tenant, row}
	w, admitted, err := g.admit(k)
	if err != nil {
		return err
	}
	counts := false
	defer func() { g.settle(k, w, admitted, err, counts, attrs) }()
	leave, ok := enter()
	if !ok {
		return ErrLeaving
	}
	defer leave()
	within, cancel := context.WithTimeout(ctx, g.lim.Deadline)
	defer cancel()
	err = contained(func() error { return call(within) })
	counts = err == nil || ctx.Err() == nil // the end of the caller's own context says nothing of the row
	if err != nil && context.Cause(ctx) == ErrLeaving {
		err = fmt.Errorf("%w: %w", ErrLeaving, err)
	}
	return err
}

// unloadGrace is how long a call goes on once the fiber of its contribution or of its dispatcher begins
// to unload. A drain deadline is longer (dist/limits.yaml).
const unloadGrace = 3 * time.Second

// While returns ctx, which also ends a grace after one of fibers does: the contexts of the contribution
// and of its dispatcher (kernel.Context.Std), on which a call holds a lease each, that would else
// outlast a drain deadline. Do counts such an end as no failure and returns ErrLeaving. stop follows Do.
func While(ctx context.Context, fibers ...context.Context) (_ context.Context, stop func()) {
	ctx, end := context.WithCancelCause(ctx)
	var stops []func() bool
	for _, f := range fibers {
		stops = append(stops, context.AfterFunc(f, func() {
			select {
			case <-ctx.Done():
			case <-time.After(unloadGrace):
				end(ErrLeaving)
			}
		}))
	}
	return ctx, func() {
		for _, s := range stops {
			s()
		}
		end(nil)
	}
}

// admit takes a place for one call and reports how often the breaker had opened then.
func (g *Guard) admit(k key) (w *row, opened int, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.rows[k] == nil {
		g.rows[k] = &row{}
	}
	w = g.rows[k]
	if w.flying >= g.lim.InFlight {
		return nil, 0, ErrBusy
	}
	if w.failed >= g.lim.BreakAfter {
		now := g.now()
		if now.Before(w.until) {
			return nil, 0, ErrOpen
		}
		w.until = now.Add(g.lim.Rest)
	}
	w.flying++
	return w, w.opened, nil
}

// settle gives back the place of a call and, where it counts, its outcome.
func (g *Guard) settle(k key, w *row, admitted int, err error, counts bool, attrs []any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	w.flying--
	say := func(level slog.Level, msg string, more ...any) {
		g.log.Log(context.Background(), level, msg, slices.Concat([]any{"tenant", k.tenant, "row", k.row}, attrs, more)...)
	}
	switch {
	case !counts || admitted != w.opened:
	case err == nil:
		if w.failed >= g.lim.BreakAfter {
			say(slog.LevelInfo, "the breaker of a row closed: a trial call succeeded")
		}
		w.failed = 0
	default:
		if w.failed++; w.failed >= g.lim.BreakAfter {
			w.until = g.now().Add(g.lim.Rest)
		}
		if w.failed == g.lim.BreakAfter {
			w.opened++
			say(slog.LevelWarn, "the breaker of a row opened: its calls are withheld until a trial call succeeds", "error", err)
		}
	}
	if w.flying == 0 && w.failed == 0 {
		delete(g.rows, k) // as good as new
	}
}

// contained turns a panic of call into its error. That names the type of the value and the place
// in the code, and not the value, which may be text that the contribution built from what the
// tenant gave, and reaches the caller and the log of the process.
func contained(call func() error) (err error) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		pcs := make([]uintptr, 16)
		frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
		at, more := frames.Next()
		for more && strings.HasPrefix(at.Function, "runtime.") {
			at, more = frames.Next()
		}
		err = fmt.Errorf("%w with a %T at %s:%d", ErrPanic, p, path.Base(at.File), at.Line)
	}()
	return call()
}
