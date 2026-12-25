// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the limiter definition: a lease is never granted past
// its limit, it ends with its holder, the tenant of the handle scopes it, and the bucket of a
// replica refills on the clock (ADR-064 decision 15; 07-c4-plugin-sdk.md §8.2). Each case
// mounts a provider of its own.
package conformance

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts the provider under test on a root of its own, over a store with no lease, as
// the only replica of its rate.
type Mount func(t *testing.T) *Env

// Env is one mounted provider, which is one replica.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	// Term is how long a lease lives that nothing renews.
	Term time.Duration
	// Advance moves the manual clock of this replica by d and returns once the replica has
	// renewed its leases on the way. The clock of another replica stands still, so a replica
	// that no case advances is one whose process was killed: it renews nothing.
	Advance func(d time.Duration)
	// Peer mounts another replica on the store of this one, with a clock of its own that
	// starts where the clock of this one started.
	Peer func(t *testing.T) *Env
}

const tenantA, tenantB = "tenant-a", "tenant-b"

// Run runs the suite on the provider that mount mounts.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "limiter", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, *Env)
		}{
			{"limiter.O1 a lease is never granted past its limit under concurrent callers", concurrent},
			{"limiter.O2 a release frees what was not used, once", releases},
			{"limiter.O3 a lease ends with the fiber of its holder", holderLeaves},
			{"limiter.O4 a lease of a killed process ends after its term", holderDies},
			{"limiter.O5 the tenant of the handle scopes every lease", tenants},
			{"limiter.O6 a lease needs a tenant handle", handles},
			{"limiter.O7 the bucket refuses when it is empty and refills on the clock", bucket},
			{"limiter.O8 a lowered limit refuses the next lease and accepts a release", lowered},
			{"limiter.O9 a malformed request is refused", malformed},
			{"limiter.O10 a release whose context has ended still gives back what was not used", lateRelease},
		} {
			rec.Run(t, c.name, func(t *testing.T) { c.run(t, mount(t)) })
		}
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "limiter.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) { released(t, mount(t)) })
		rec.Run(t, "limiter.G2 no side door", func(t *testing.T) {
			h := holderOf(t, mount(t))
			doors := append(deftest.SideDoors[limiter.Limiter](h.view), deftest.SideDoors[limiter.Lease](h.take(t, tenantA, slots(1, 1)))...)
			if len(doors) > 0 {
				t.Fatalf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

// holder is a mounted consumer of the limiter.
type holder struct {
	fiber *kernel.Fiber
	c     *kernel.Context
	view  limiter.Limiter
}

func holderOf(t *testing.T, env *Env) holder {
	t.Helper()
	f, c, v := deftest.Consume(t, env.Root, limiter.Key)
	return holder{f, c, v}
}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

func slots(amount, limit int64) limiter.Request {
	return limiter.Request{Name: "slots", Amount: amount, Limit: limit}
}

func (h holder) take(t *testing.T, tenant string, r limiter.Request) limiter.Lease {
	t.Helper()
	l, err := h.view.Acquire(h.c, as(t, tenant), r)
	if err != nil || l == nil {
		t.Fatalf("Acquire of %+v for %s = %v, %v; want a lease", r, tenant, l, err)
	}
	return l
}

func (h holder) refused(t *testing.T, tenant string, r limiter.Request, want error) {
	t.Helper()
	if l, err := h.view.Acquire(h.c, as(t, tenant), r); !errors.Is(err, want) || l != nil {
		t.Errorf("Acquire of %+v for %s = %v, %v; want %v", r, tenant, l, err, want)
	}
}

// free fails unless exactly n units of r's name are free under r's limit.
func (h holder) free(t *testing.T, tenant string, r limiter.Request, n int64) {
	t.Helper()
	r.Keep = false
	r.Amount = n + 1
	h.refused(t, tenant, r, limiter.ErrLimit)
	if r.Amount = n; n > 0 {
		must(t, h.take(t, tenant, r).Release(as(t, tenant), 0))
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantErr(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// concurrent has sixty-four callers on two replicas ask for a limit of five.
func concurrent(t *testing.T, env *Env) {
	const callers, limit = 64, 5
	holders := []holder{holderOf(t, env), holderOf(t, env.Peer(t))}
	ctx := as(t, tenantA)
	each := func(call func(holder)) {
		start, wg := make(chan struct{}), sync.WaitGroup{}
		for i := range callers {
			wg.Go(func() { <-start; call(holders[i%len(holders)]) })
		}
		close(start)
		wg.Wait()
	}
	var mu sync.Mutex
	var granted []limiter.Lease
	each(func(h holder) {
		l, err := h.view.Acquire(h.c, ctx, slots(1, limit))
		if err != nil && !errors.Is(err, limiter.ErrLimit) {
			t.Errorf("Acquire = %v; want a lease or ErrLimit", err)
		}
		if err == nil {
			mu.Lock()
			granted = append(granted, l)
			mu.Unlock()
		}
	})
	if len(granted) != limit {
		t.Errorf("%d callers at once hold %d leases; want %d", callers, len(granted), limit)
	}
	for _, l := range granted {
		must(t, l.Release(ctx, 0))
	}
	var held atomic.Int64
	each(func(h holder) { // each caller asks until it held a lease
		for {
			l, err := h.view.Acquire(h.c, ctx, slots(1, limit))
			if errors.Is(err, limiter.ErrLimit) {
				time.Sleep(time.Millisecond)
				continue
			}
			if err != nil {
				t.Errorf("Acquire = %v", err)
				return
			}
			if n := held.Add(1); n > limit {
				t.Errorf("%d leases are held at once; want at most %d", n, limit)
			}
			time.Sleep(time.Millisecond)
			held.Add(-1)
			if err := l.Release(ctx, 0); err != nil {
				t.Errorf("Release = %v", err)
			}
			return
		}
	})
	holders[0].free(t, tenantA, slots(0, limit), limit)
}

func releases(t *testing.T, env *Env) {
	h, a := holderOf(t, env), as(t, tenantA)
	r := slots(5, 10)
	l := h.take(t, tenantA, r)
	h.free(t, tenantA, r, 5)
	wantErr(t, "Release of less than nothing", l.Release(a, -1), limiter.ErrRequest)
	wantErr(t, "Release of more than the lease", l.Release(a, 6), limiter.ErrRequest)
	h.free(t, tenantA, r, 5)
	must(t, l.Release(a, 3))
	h.free(t, tenantA, r, 7)
	must(t, l.Release(a, 0))
	h.free(t, tenantA, r, 7)
	must(t, h.take(t, tenantA, slots(7, 10)).Release(a, 7))
	h.free(t, tenantA, r, 0)
	h.free(t, tenantA, limiter.Request{Name: "other", Limit: 10}, 10)
	// A release needs no handle: the lease knows its tenant.
	must(t, h.take(t, tenantB, r).Release(t.Context(), 0))
	h.free(t, tenantB, r, 10)
}

func holderLeaves(t *testing.T, env *Env) {
	h, other := holderOf(t, env), holderOf(t, env)
	kept := limiter.Request{Name: "money", Amount: 4, Limit: 10, Keep: true}
	h.take(t, tenantA, slots(2, 2))
	h.take(t, tenantB, slots(1, 2))
	h.take(t, tenantA, kept)
	must(t, h.take(t, tenantA, kept).Release(as(t, tenantA), 1))
	other.free(t, tenantA, slots(0, 2), 0)
	deftest.Dispose(t, env.Root, h.fiber)
	other.free(t, tenantA, slots(0, 2), 2)
	other.free(t, tenantB, slots(0, 2), 2)
	other.free(t, tenantA, kept, 5) // the whole of the one that nobody released, and 1
	gone := holder{c: h.c, view: other.view}
	gone.refused(t, tenantA, slots(1, 2), kernel.ErrInactiveEffect)
	other.free(t, tenantA, slots(0, 2), 2)
}

func holderDies(t *testing.T, env *Env) {
	peer := env.Peer(t)
	dead, alive := holderOf(t, env), holderOf(t, peer)
	kept := limiter.Request{Name: "money", Amount: 2, Limit: 3, Keep: true}
	l := dead.take(t, tenantA, slots(2, 2))
	money := dead.take(t, tenantA, kept)
	for range 6 { // two terms: a lease lives as long as its replica renews it
		env.Advance(env.Term / 3)
		peer.Advance(env.Term / 3)
	}
	alive.free(t, tenantA, slots(0, 2), 0)
	peer.Advance(env.Term / 2)
	alive.free(t, tenantA, slots(0, 2), 0)
	peer.Advance(env.Term / 2)
	taken := alive.take(t, tenantA, slots(2, 2))
	wantErr(t, "Release of the lease that was given back", l.Release(t.Context(), 0), limiter.ErrEnded)
	alive.free(t, tenantA, slots(0, 2), 0)
	alive.free(t, tenantA, kept, 1)
	wantErr(t, "Release of the kept lease", money.Release(t.Context(), 0), limiter.ErrEnded)
	alive.free(t, tenantA, kept, 1)
	must(t, taken.Release(t.Context(), 0))
	alive.free(t, tenantA, slots(0, 2), 2)
}

// lateRelease is the end of a call that ran out of time: whatever Release says then, the
// provider ends the lease with the units that it named.
func lateRelease(t *testing.T, env *Env) {
	h := holderOf(t, env)
	ended, cancel := context.WithCancel(as(t, tenantA))
	cancel()
	for _, keep := range []bool{false, true} {
		r := limiter.Request{Name: "slots", Amount: 3, Limit: 4, Keep: keep}
		if err := h.take(t, tenantA, r).Release(ended, 1); err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("Release with a context that has ended = %v; want nothing or the end of the context", err)
		}
		if !keep {
			h.free(t, tenantA, r, 3)
			continue
		}
		h.free(t, tenantA, r, 2) // beside the one of the first lease
	}
}

func tenants(t *testing.T, env *Env) {
	h := holderOf(t, env)
	a := h.take(t, tenantA, slots(2, 2))
	h.free(t, tenantA, slots(0, 2), 0)
	h.free(t, tenantB, slots(0, 2), 2)
	b := h.take(t, tenantB, slots(1, 2))
	must(t, a.Release(as(t, tenantB), 0)) // the handle of the release does not matter
	h.free(t, tenantA, slots(0, 2), 2)
	h.free(t, tenantB, slots(0, 2), 1)
	must(t, b.Release(as(t, tenantB), 0))
	h.free(t, tenantB, slots(0, 2), 2)
}

func handles(t *testing.T, env *Env) {
	h := holderOf(t, env)
	if l, err := h.view.Acquire(h.c, t.Context(), slots(1, 1)); !errors.Is(err, limiter.ErrTenantRequired) || l != nil {
		t.Errorf("Acquire with no handle = %v, %v; want ErrTenantRequired", l, err)
	}
}

// allow fails unless Allow of n units answers want.
func (h holder) allow(t *testing.T, ctx context.Context, name string, r limiter.Rate, n int64, want bool) {
	t.Helper()
	if ok, err := h.view.Allow(ctx, name, r, n); err != nil || ok != want {
		t.Errorf("Allow of %d of %s = %t, %v; want %t", n, name, ok, err, want)
	}
}

func bucket(t *testing.T, env *Env) {
	h, a := holderOf(t, env), as(t, tenantA)
	r := limiter.Rate{Limit: 60, Per: time.Minute, Burst: 3}
	h.allow(t, a, "calls", r, 2, true)
	h.allow(t, a, "calls", r, 2, false) // and it takes nothing
	h.allow(t, a, "calls", r, 1, true)
	h.allow(t, a, "calls", r, 1, false)
	h.allow(t, as(t, tenantB), "calls", r, 3, true)
	h.allow(t, a, "other", r, 3, true)
	h.allow(t, t.Context(), "calls", r, 3, true) // the callers with no tenant share one
	h.allow(t, t.Context(), "calls", r, 1, false)
	env.Advance(999 * time.Millisecond)
	h.allow(t, a, "calls", r, 1, false)
	env.Advance(time.Millisecond)
	h.allow(t, a, "calls", r, 1, true)
	h.allow(t, a, "calls", r, 1, false)
	env.Advance(time.Hour) // it holds no more than its burst
	h.allow(t, a, "calls", r, 3, true)
	h.allow(t, a, "calls", r, 1, false)
}

func lowered(t *testing.T, env *Env) {
	h, a := holderOf(t, env), as(t, tenantA)
	first, second := h.take(t, tenantA, slots(3, 6)), h.take(t, tenantA, slots(3, 6))
	h.refused(t, tenantA, slots(1, 2), limiter.ErrLimit)
	must(t, first.Release(a, 0))
	h.refused(t, tenantA, slots(1, 2), limiter.ErrLimit)
	must(t, second.Release(a, 0))
	h.free(t, tenantA, slots(0, 2), 2)
	h.refused(t, tenantA, slots(1, 0), limiter.ErrLimit) // a limit of nothing
	h.free(t, tenantA, slots(0, 6), 6)
}

func malformed(t *testing.T, env *Env) {
	h, a := holderOf(t, env), as(t, tenantA)
	for _, r := range []limiter.Request{{Amount: 1, Limit: 1}, slots(0, 1), slots(-1, 1), slots(1, -1), slots(1, limiter.MaxLimit+1)} {
		h.refused(t, tenantA, r, limiter.ErrRequest)
	}
	ok := limiter.Rate{Limit: 1, Per: time.Second, Burst: 2}
	for _, c := range []struct {
		name string
		rate limiter.Rate
		n    int64
	}{
		{"", ok, 1}, {"calls", ok, 0}, {"calls", ok, -1}, {"calls", ok, 3},
		{"calls", limiter.Rate{Per: time.Second, Burst: 1}, 1}, {"calls", limiter.Rate{Limit: 1, Burst: 1}, 1},
		{"calls", limiter.Rate{Limit: 1, Per: time.Second}, 1}, {"calls", limiter.Rate{Limit: limiter.MaxLimit + 1, Per: 1, Burst: 1}, 1},
	} {
		if got, err := h.view.Allow(a, c.name, c.rate, c.n); got || !errors.Is(err, limiter.ErrRequest) {
			t.Errorf("Allow(%q, %+v, %d) = %t, %v; want ErrRequest", c.name, c.rate, c.n, got, err)
		}
	}
	for what, name := range map[string]string{"a control character": "a\x00b", "no UTF-8": "a\xffb", "513 bytes": strings.Repeat("n", 513)} {
		if _, err := h.view.Allow(a, name, ok, 1); !errors.Is(err, limiter.ErrRequest) {
			t.Errorf("Allow of a name with %s = %v; want ErrRequest", what, err)
		}
		if _, err := h.view.Acquire(h.c, a, limiter.Request{Name: name, Amount: 1, Limit: 1}); !errors.Is(err, limiter.ErrRequest) {
			t.Errorf("Acquire of a name with %s = %v; want ErrRequest", what, err)
		}
	}
	// The largest limit adds up without an overflow.
	max := h.take(t, tenantA, slots(limiter.MaxLimit, limiter.MaxLimit))
	h.refused(t, tenantA, slots(limiter.MaxLimit, limiter.MaxLimit), limiter.ErrLimit)
	must(t, max.Release(a, 0))
}

func released(t *testing.T, env *Env) {
	h, a := holderOf(t, env), as(t, tenantA)
	l := h.take(t, tenantA, slots(1, 1))
	deftest.Dispose(t, env.Root, env.Provider)
	wantErr(t, "the key", deftest.ReadError(func() { limiter.Key.Of(h.c) }), kernel.ErrInactive)
	h.refused(t, tenantA, slots(1, 1), kernel.ErrInactive)
	_, err := h.view.Allow(a, "calls", limiter.Rate{Limit: 1, Per: time.Second, Burst: 1}, 1)
	wantErr(t, "Allow", err, kernel.ErrInactive)
	wantErr(t, "Release", l.Release(a, 0), kernel.ErrInactive)
	if st, err := h.fiber.State(t.Context()); err != nil || st == kernel.Failed {
		t.Errorf("the holder of a lease is %s, %v after the provider left", st, err)
	}
}
