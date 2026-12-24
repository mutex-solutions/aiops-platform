// SPDX-License-Identifier: Apache-2.0

package deftest

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The bounds of the cases of Guarded, each far above any limit that a dispatcher sets: how many
// calls of one row may be in flight before there is no cap, how many may fail in a row before
// there is no breaker, how far off a deadline is that counts for none, how long the case waits for
// the trial call of an open breaker, and how long a dispatcher that holds no lease on a
// contribution, or that has a call wait at its cap, needs at most to show it.
const (
	capBound      = 1024
	breakerBound  = 64
	deadlineBound = time.Minute
	trialWait     = 30 * time.Second
	leaseWait     = 500 * time.Millisecond
	leavingWait   = 6 * time.Second // below the drain deadline of 10 s (dist/limits.yaml)
)

// ErrFar is the error of a contribution whose far end does not answer.
var ErrFar = errors.New("conformance: the far end does not answer")

// Guarded holds the cases of the owner-side guard that every dispatcher keeps around the calls of
// a contribution (07-c4-plugin-sdk.md section 4.1, M2; sdk/guard), for the guard half of the suite
// of a registry. Each case runs on a mount of its own.
type Guarded struct {
	// Fail ends the case.
	Fail func(format string, a ...any)
	// Mount mounts a contribution that runs do at each call and returns its fiber. A second one is
	// of another row.
	Mount func(do func(context.Context) error) *kernel.Fiber
	// Call has the dispatcher call the contribution that was mounted first, or the second one, for
	// a tenant, and returns the error of the call, or why there was none.
	Call func(ctx context.Context, tenant string, second bool) error
}

// Deadline fails unless each call has a deadline of the dispatcher, whatever that of its caller.
func (g Guarded) Deadline(ctx context.Context) {
	g.Mount(func(ctx context.Context) error {
		if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > deadlineBound {
			return nil // which the case takes for a missing deadline
		}
		<-ctx.Done()
		return ctx.Err()
	})
	far, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	for _, ctx := range []context.Context{ctx, far} {
		if err := g.Call(ctx, "acme", false); err == nil {
			g.Fail("a call of a contribution has no deadline within %s", deadlineBound)
		}
	}
}

// Cap fails unless the calls of one row that are in flight for one tenant have a limit.
func (g Guarded) Cap(ctx context.Context) {
	entered, release := make(chan struct{}, capBound+1), make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	defer free()
	g.Mount(func(context.Context) error { entered <- struct{}{}; <-release; return nil })
	answers := make(chan error, capBound+1)
	made := 0
	for full := false; !full; {
		if made > capBound {
			free()
			g.Fail("%d calls of one contribution are in flight at once: the dispatcher has no cap", made)
		}
		made++
		go func() { answers <- g.Call(ctx, "acme", false) }()
		select {
		case <-entered:
		case err := <-answers:
			if made == 1 || err == nil {
				free()
				g.Fail("with %d calls of a contribution in flight one more = %v without a call of it; want an error at the cap, which is 1 or more", made-1, err)
			}
			made, full = made-1, true
		case <-time.After(leaseWait): // it waits for its turn
			full = made > 1
		}
	}
	free()
	for range made {
		if err := <-answers; err != nil {
			g.Fail("a call that was in flight at the cap = %v", err)
		}
	}
	if err := g.Call(ctx, "acme", false); err != nil { // each call gave back its place
		g.Fail("after the calls at the cap ended one more = %v", err)
	}
}

// Breaker fails unless a row that fails for a tenant is left alone, for that tenant alone, until a
// trial call succeeds.
func (g Guarded) Breaker(ctx context.Context) {
	var called atomic.Int32
	var well atomic.Bool
	g.Mount(func(context.Context) error {
		called.Add(1)
		if well.Load() {
			return nil
		}
		return ErrFar
	})
	g.Mount(func(context.Context) error { return nil })
	for i := int32(1); ; i++ {
		if err := g.Call(ctx, "acme", false); err == nil {
			g.Fail("a call that failed gives no error")
		}
		if n := called.Load(); n < i {
			if n == 0 {
				g.Fail("the contribution was never called")
			}
			break
		}
		if i > breakerBound {
			g.Fail("%d calls of a contribution failed in a row and the next was still made: the dispatcher has no breaker", i)
		}
	}
	well.Store(true)
	if err := g.Call(ctx, "globex", false); err != nil {
		g.Fail("with the breaker open for acme a call for globex = %v", err)
	}
	if err := g.Call(ctx, "acme", true); err != nil {
		g.Fail("with the breaker of one row open a call of another = %v", err)
	}
	for end := time.Now().Add(trialWait); g.Call(ctx, "acme", false) != nil; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			g.Fail("with the contribution well again no trial call closed the breaker within %s", trialWait)
		}
	}
	for range breakerBound {
		if err := g.Call(ctx, "acme", false); err != nil {
			g.Fail("after a trial call that succeeded the next = %v", err)
		}
	}
}

// Cancelled fails where a caller that leaves counts against the row.
func (g Guarded) Cancelled(ctx context.Context) {
	entered := make(chan struct{})
	var hang atomic.Bool
	hang.Store(true)
	g.Mount(func(ctx context.Context) error {
		if hang.Load() {
			entered <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	})
	for i := range breakerBound {
		in, cancel := context.WithCancel(ctx)
		answer := make(chan error, 1)
		go func() { answer <- g.Call(in, "acme", false) }()
		select {
		case <-entered:
		case err := <-answer:
			cancel()
			g.Fail("call %d, after as many that their callers cancelled = %v without a call of the contribution", i+1, err)
		}
		cancel()
		if err := <-answer; !errors.Is(err, context.Canceled) {
			g.Fail("a call that its caller cancelled in flight = %v, want context.Canceled", err)
		}
	}
	hang.Store(false)
	if err := g.Call(ctx, "acme", false); err != nil {
		g.Fail("after calls that their callers cancelled the next = %v", err)
	}
}

// Panic fails unless a panic of the contribution is the error of its call.
func (g Guarded) Panic(ctx context.Context) {
	g.Mount(func(context.Context) error { panic("conformance") })
	if err := g.Call(ctx, "acme", false); err == nil {
		g.Fail("a call of a contribution that panics gives no error")
	}
}

// Lease fails unless the fiber of the contribution outlives a call that is in flight.
func (g Guarded) Lease(ctx context.Context) {
	entered, release := make(chan struct{}), make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	defer free()
	f := g.Mount(func(context.Context) error { close(entered); <-release; return nil })
	answer := make(chan error, 1)
	go func() { answer <- g.Call(ctx, "acme", false) }()
	select {
	case <-entered:
	case err := <-answer:
		g.Fail("a call = %v without a call of the contribution", err)
	}
	if err := f.Dispose(ctx); err != nil {
		free()
		g.Fail("dispose: %v", err)
	}
	within, cancel := context.WithTimeout(ctx, leaseWait)
	defer cancel()
	if err := f.Await(within); within.Err() == nil {
		free()
		g.Fail("the fiber of a contribution was disposed (%v) while a call to it was in flight: the dispatcher holds no lease on it", err)
	}
	free()
	if err := <-answer; err != nil {
		g.Fail("the call in flight while the fiber of the contribution was disposed = %v", err)
	}
}

// Leaving fails unless a call in flight, whose contribution waits for the end of its context, ends soon
// once the fiber of the contribution unloads: that waits for the call, and leaks at its drain deadline.
// A call that its own deadline ends says nothing of that, so a site needs one that is longer than the
// dispatcher takes.
func (g Guarded) Leaving(ctx context.Context) {
	entered := make(chan struct{})
	var late atomic.Bool
	f := g.Mount(func(ctx context.Context) error {
		close(entered)
		<-ctx.Done()
		late.Store(errors.Is(ctx.Err(), context.DeadlineExceeded))
		return ctx.Err()
	})
	ctx, free := context.WithCancel(ctx)
	defer free()
	answer := make(chan error, 1)
	go func() { answer <- g.Call(ctx, "acme", false) }()
	select {
	case <-entered:
	case err := <-answer:
		g.Fail("a call = %v without a call of the contribution", err)
	}
	if err := f.Dispose(ctx); err != nil {
		g.Fail("dispose: %v", err)
	}
	select {
	case err := <-answer:
		if err == nil {
			g.Fail("a call that ended because the fiber of the contribution unloads gives no error")
		}
		if late.Load() {
			g.Fail("once the fiber of a contribution began to unload a call to it went on until its own deadline")
		}
	case <-time.After(leavingWait):
		g.Fail("%s after the fiber of a contribution began to unload a call to it still runs: the fiber leaks", leavingWait)
	}
}

// GuardCases are the cases of Guarded by name, in the order in which a suite lists them.
var GuardCases = []struct {
	Name string
	Run  func(Guarded, context.Context)
}{{"deadline", Guarded.Deadline}, {"cap", Guarded.Cap}, {"breaker", Guarded.Breaker}, {"cancelled", Guarded.Cancelled}, {"panic", Guarded.Panic}, {"lease", Guarded.Lease}, {"leaving", Guarded.Leaving}}
