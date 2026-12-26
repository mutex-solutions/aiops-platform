// SPDX-License-Identifier: Apache-2.0

// Package callguard is the guard that the fake of a registry keeps around each call of a
// contribution, with fixed limits for each tenant and row: four calls may be in flight, and three
// failures in a row open the breaker, which lets a trial call through each 100 ms. The fakes do not
// take sdk/guard, so that a suite judges two guards and not one twice. It imports the standard
// library only.
package callguard

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	inFlight   = 4
	breakAfter = 3
	rest       = 100 * time.Millisecond
)

// ErrWithheld reports a call that the guard did not make.
var ErrWithheld = errors.New("fake: the guard makes no call")

// Guard holds the rows of one activation. The zero Guard has seen no call.
type Guard struct {
	// Now is the clock of the breaker, time.Now where it is nil: a fake that lets time pass has its own.
	Now func() time.Time

	mu   sync.Mutex
	rows map[[2]string]*row
}

type row struct {
	flying, failed int       // the calls in flight; the calls that failed in a row
	until          time.Time // with the breaker open: when it lets the next trial through
}

func (g *Guard) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// Do makes one call for the tenant of the contribution of row, within limit and with the lease that
// enter takes on its fiber, whose unloading ends it. A panic of the contribution is the error of the
// call. A call that ends with the context of its caller says nothing of the row.
func (g *Guard) Do(ctx context.Context, tenant, name string, limit time.Duration, fiber context.Context, enter func() (func(), bool), call func(context.Context) error) (err error) {
	g.mu.Lock()
	k := [2]string{tenant, name}
	if g.rows == nil {
		g.rows = map[[2]string]*row{}
	}
	if g.rows[k] == nil {
		g.rows[k] = &row{}
	}
	w := g.rows[k]
	if w.flying == inFlight || w.failed >= breakAfter && g.now().Before(w.until) {
		g.mu.Unlock()
		return ErrWithheld
	}
	w.flying, w.until = w.flying+1, g.now().Add(rest)
	g.mu.Unlock()
	made := false
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("fake: the contribution panicked: %v", p)
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		w.flying--
		switch {
		case !made || err != nil && ctx.Err() != nil:
		case err != nil:
			w.failed, w.until = w.failed+1, g.now().Add(rest)
		default:
			w.failed = 0
		}
	}()
	leave, ok := enter()
	if !ok {
		return ErrWithheld
	}
	defer leave()
	made = true
	within, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	defer context.AfterFunc(fiber, cancel)()
	return call(within)
}
