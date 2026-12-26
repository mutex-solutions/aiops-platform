// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the limiter definition, with a manual clock
// (07-c4-plugin-sdk.md:1471; ADR-064 decision 15). Time moves only when a test calls Advance.
// It imports the standard library, sdk/kernel and sdk/def only.
package fake

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Term is how long a lease lives that nothing renews.
const Term = time.Minute

// Fake is one replica: its leases are those of every Peer, and its clock and its buckets are
// its own.
type Fake struct {
	calllog.Log

	s    *store
	now  time.Time         // under s.mu
	full map[key]time.Time // under s.mu: when a bucket is full again
}

// key names a lease or a bucket.
type key struct{ tenant, name string }

// store is what the replicas share.
type store struct {
	mu     sync.Mutex
	held   map[key]int64
	leases []*lease
}

// New returns the fake and the plugin that provides limiter.Key. It takes no argument, so
// the generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) { return replica(&store{held: map[key]int64{}}) }

// Peer returns another replica on the leases of f, and its plugin. Its clock starts where
// that of f started.
func (f *Fake) Peer() (*Fake, kernel.Plugin) { return replica(f.s) }

func replica(s *store) (*Fake, kernel.Plugin) {
	f := &Fake{s: s, now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), full: map[key]time.Time{}}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/limiter-fake",
		Provides: []kernel.AnyKey{limiter.Key},
		Apply:    func(c *kernel.Context, _ any) error { return limiter.Key.Provide(c, view{f, c}) },
	})
}

// Advance moves the clock of f by d and renews the leases that f holds.
func (f *Fake) Advance(d time.Duration) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	f.now = f.now.Add(d)
	for _, l := range f.s.leases {
		if l.f == f && l.act.Std().Err() == nil {
			l.expires = f.now.Add(Term)
		}
	}
}

// Held is how many units of name the tenant is charged with.
func (f *Fake) Held(tenant, name string) int64 {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	f.s.prune(f.now)
	return f.s.held[key{tenant, name}]
}

// Inventory lists the leases that are held, one line for each, sorted.
func (f *Fake) Inventory() []string {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	f.s.prune(f.now)
	var out []string
	for _, l := range f.s.leases {
		out = append(out, fmt.Sprintf("lease of %d %s of %s", l.r.Amount, l.key.name, l.key.tenant))
	}
	slices.Sort(out)
	return out
}

// prune ends the leases that nothing renewed until now, and those whose holder quiesced
// before the kernel recorded their end. s.mu is held.
func (s *store) prune(now time.Time) {
	for _, l := range slices.Clone(s.leases) {
		if !l.expires.After(now) || l.h != nil && sealed(l.h) {
			l.end(l.unused(), limiter.ErrEnded)
		}
	}
}

// sealed reports whether the kernel sealed the scope h without running its setup.
func sealed(h *kernel.EffectHandle) bool {
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	return errors.Is(h.AwaitSetup(ended), kernel.ErrInactiveEffect)
}

type lease struct {
	f       *Fake
	act     *kernel.Context
	key     key
	r       limiter.Request
	expires time.Time            // under s.mu, as the fields below
	h       *kernel.EffectHandle // set by Acquire once the kernel has the effect
	over    bool
	err     error // of a Release once it is over
}

// unused is what the lease gives back when nobody releases it.
func (l *lease) unused() int64 {
	if l.r.Keep {
		return 0
	}
	return l.r.Amount
}

// end gives n units back, once; err is what a later Release returns. s.mu is held.
func (l *lease) end(n int64, err error) {
	if l.over {
		return
	}
	l.over, l.err = true, err
	l.f.s.held[l.key] -= n
	l.f.s.leases = slices.DeleteFunc(l.f.s.leases, func(o *lease) bool { return o == l })
}

type view struct {
	f   *Fake
	act *kernel.Context
}

func (v view) enter(ctx context.Context) (func(), error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("limiter fake after release: %w", kernel.ErrInactive)
	}
	if err := ctx.Err(); err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

func (v view) Acquire(c *kernel.Context, ctx context.Context, r limiter.Request) (limiter.Lease, error) {
	v.f.Add(ctx, "Acquire")
	leave, err := v.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	if err := r.Validate(); err != nil {
		return nil, err
	}
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return nil, limiter.ErrTenantRequired
	}
	s := v.f.s
	l := &lease{f: v.f, act: v.act, key: key{h.Tenant(), r.Name}, r: r}
	s.mu.Lock()
	s.prune(v.f.now)
	if s.held[l.key]+r.Amount > r.Limit || r.Amount > r.Limit {
		s.mu.Unlock()
		return nil, limiter.ErrLimit
	}
	s.held[l.key] += r.Amount
	l.expires = v.f.now.Add(Term)
	s.leases = append(s.leases, l)
	s.mu.Unlock()
	scope, err := c.RequestEffectScope("limiter lease", func(es *kernel.EffectScope) error {
		return es.Defer("limiter lease", func(context.Context) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			l.end(l.unused(), nil)
			return nil
		})
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil { // nobody had it
		l.end(r.Amount, err)
		return nil, err
	}
	l.h = scope
	return held{l, v}, nil
}

// held is a lease as its holder has it.
type held struct {
	l *lease
	v view
}

func (h held) Release(_ context.Context, used int64) error {
	leave, ok := h.v.act.Enter()
	if !ok {
		return fmt.Errorf("limiter fake after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if used < 0 || used > h.l.r.Amount {
		return fmt.Errorf("%w: %d used of %d", limiter.ErrRequest, used, h.l.r.Amount)
	}
	s := h.v.f.s
	s.mu.Lock()
	defer s.mu.Unlock()
	h.l.end(h.l.r.Amount-used, nil)
	_ = h.l.h.RequestWithdraw()
	return h.l.err
}

// Allow keeps a bucket as the time at which it is full again: what it lacks is what the rate
// brings until then.
func (v view) Allow(ctx context.Context, name string, r limiter.Rate, n int64) (bool, error) {
	v.f.AddTenant(ctx, "Allow")
	leave, err := v.enter(ctx)
	if err != nil {
		return false, err
	}
	defer leave()
	if err := r.Validate(name, n); err != nil {
		return false, err
	}
	h, _ := tenants.FromContext(ctx)
	k := key{h.Tenant(), name}
	refill := func(units int64) time.Duration {
		return time.Duration(min(float64(units)*float64(r.Per)/float64(r.Limit), math.MaxInt64/4))
	}
	v.f.s.mu.Lock()
	defer v.f.s.mu.Unlock()
	full := v.f.full[k]
	if full.Before(v.f.now) {
		full = v.f.now
	}
	full = full.Add(refill(n))
	if full.Sub(v.f.now) > refill(r.Burst) {
		return false, nil
	}
	v.f.full[k] = full
	return true, nil
}
