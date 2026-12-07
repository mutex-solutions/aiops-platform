// SPDX-License-Identifier: Apache-2.0
// Adapted from the Cordis lifecycle model; see NOTICE.

package kernel

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// The two steps of ADR-041 decision 18 that rest on what the kernel does, which the
// first tests of group 2 prove with no kernel change (its closing paragraph): a
// notification after a report moves a consumer that is LOADING or ACTIVE to PENDING,
// as a withdrawn provision does, and an ACTIVE proxy can fail, after which the retry
// of restart-policy, Update with no config through the registry, brings it back.

// stateEvents returns the states that the events of the kernel give the fiber id.
func stateEvents(t *testing.T, r *Root, id uint64) []State {
	t.Helper()
	events, err := r.Events(frontCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	var out []State
	for _, e := range events {
		if e.Kind == "state" && e.Fiber == id {
			out = append(out, e.State)
		}
	}
	return out
}

// rootSnapshot returns the snapshot of the live fiber f.
func rootSnapshot(t *testing.T, r *Root, f *Fiber) FiberSnapshot {
	t.Helper()
	ss, err := r.Snapshots(frontCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ss {
		if s.ID == f.ID() {
			return s
		}
	}
	t.Fatalf("no snapshot of fiber %d", f.ID())
	return FiberSnapshot{}
}

// A consumer of a key whose provider admits it while its instance is ready reports
// the instance, and the provider holds it as not ready and asks for the check again,
// as sidecars-static does through the key of launch that boot provides with
// Root.Notify. A LOADING consumer reports from its Apply and waits for the kernel to
// end the load, returning no error; an ACTIVE one reports from its tracked work, once
// the test has seen it ACTIVE, and stops. Each ends PENDING, never FAILED, with its
// registrations unwound, no error and no target epoch: it waits for the check of the
// key. Its states show ACTIVE before the first PENDING only where it was ACTIVE. When
// the provider offers the instance again, the next notification loads it again, with
// no command.
func TestNotifiedRefusalEndsALoadingOrActiveConsumerPending(t *testing.T) {
	for _, loading := range []bool{true, false} {
		name := map[bool]string{true: "loading", false: "active"}[loading]
		t.Run(name, func(t *testing.T) {
			r, ctx := newKernel(t), frontCtx(t)
			key := NewKey[string]("sidecars", 0)
			var ready atomic.Bool
			ready.Store(true)
			provider := r.Plugin(plug("p/sidecars", nil, []AnyKey{key}, func(c *Context) error {
				return key.Provide(c, "endpoint", Available(func(*Context) bool { return ready.Load() }))
			}), nil)
			want(t, provider, Active)
			report := func() error { ready.Store(false); return r.Notify(context.Background(), key) }
			var applied, unwound atomic.Int32
			reported, stds, active := make(chan error, 1), make(chan context.Context, 1), make(chan struct{})
			consumer := r.Plugin(plug("p/remote", []Dep{Need(key)}, nil, func(c *Context) error {
				c.Defer("registrations", func(context.Context) error { unwound.Add(1); return nil })
				if applied.Add(1) > 1 {
					return nil
				}
				stds <- c.Std()
				if loading {
					reported <- report()
					<-c.Std().Done()
					return nil
				}
				c.Go("session", func(std context.Context) error {
					select { // the report of an ACTIVE consumer, once the test has seen it ACTIVE
					case <-active:
					case <-std.Done():
						return nil
					}
					reported <- report()
					<-std.Done()
					return nil
				})
				return nil
			}), nil)
			if !loading {
				want(t, consumer, Active)
				close(active)
			}
			if err := trackedWait(t, ctx, reported); err != nil {
				t.Fatalf("notify from the consumer: %v", err)
			}
			trackedWait(t, ctx, trackedWait(t, ctx, stds).Done()) // The kernel ends the activation.
			if s, err := await(t, consumer); s != Pending || err != nil {
				t.Fatalf("after the refusal the consumer is %s (err %v), want PENDING", s, err)
			}
			s := rootSnapshot(t, r, consumer)
			if s.Error != "" || s.Target != nil || len(s.Epoch) != 0 || len(s.Effects) != 0 || len(s.Tracked) != 0 {
				t.Errorf("the PENDING consumer: %+v, want no error, no target epoch and nothing retained", s)
			}
			if n := unwound.Load(); n != 1 {
				t.Errorf("the registrations were unwound %d times, want 1", n)
			}
			if st, err := provider.State(ctx); st != Active || err != nil {
				t.Errorf("the provider is %s (err %v), want ACTIVE", st, err)
			}
			ready.Store(true)
			if err := r.Notify(ctx, key); err != nil {
				t.Fatal(err)
			}
			want(t, consumer, Active)
			if n := applied.Load(); n != 2 {
				t.Errorf("the consumer applied %d times, want 2", n)
			}
			states := stateEvents(t, r, consumer.ID())
			if first := slices.Index(states, Pending); slices.Contains(states, Failed) || first < 0 || slices.Contains(states[:first], Active) == loading {
				t.Errorf("the consumer's states are %v, want PENDING, never FAILED, and ACTIVE before the first PENDING only where the refusal found the consumer ACTIVE", states)
			}
		})
	}
}

// An ACTIVE fiber whose tracked work returns an error, as the proxy's session does
// when a denial, a revoked pin or flapping fails it, ends FAILED with that error and
// its registrations unwound. The retry of restart-policy, Update with no config on the
// fiber that the registry finds by id, loads it again and it is ACTIVE.
func TestTrackedWorkErrorFailsAnActiveFiberAndTheRetryBringsItBack(t *testing.T) {
	r, ctx := newKernel(t), frontCtx(t)
	var reg *registry
	want(t, r.Plugin(Define(Plugin{ID: "p/restart-policy", Inject: []Dep{Need(RegistryKey)}, Apply: func(c *Context, _ any) error {
		reg = RegistryKey.Of(c)
		return nil
	}}), nil), Active)
	key := NewKey[string]("sidecars", 0)
	want(t, r.Plugin(plug("p/sidecars", nil, []AnyKey{key}, func(c *Context) error {
		return key.Provide(c, "endpoint", Available(func(*Context) bool { return true }))
	}), nil), Active)
	lose, flapped := make(chan struct{}), errors.New("the instance flapped")
	var applied, unwound atomic.Int32
	stds := make(chan context.Context, 2)
	proxy := r.Plugin(plug("p/remote", []Dep{Need(key)}, nil, func(c *Context) error {
		n := applied.Add(1)
		stds <- c.Std()
		c.Defer("registrations", func(context.Context) error { unwound.Add(1); return nil })
		c.Go("session", func(std context.Context) error {
			if n == 1 {
				select {
				case <-lose:
					return flapped
				case <-std.Done():
				}
			}
			<-std.Done()
			return nil
		})
		return nil
	}), nil)
	want(t, proxy, Active)
	close(lose)
	trackedWait(t, ctx, trackedWait(t, ctx, stds).Done())
	if err := failure(t, proxy); !errors.Is(err, flapped) {
		t.Fatalf("the FAILED proxy's error is %v, want %v", err, flapped)
	}
	s := rootSnapshot(t, r, proxy)
	if !strings.Contains(s.Error, flapped.Error()) || len(s.Effects) != 0 || len(s.Tracked) != 0 {
		t.Errorf("the FAILED proxy: %+v, want its error and nothing retained", s)
	}
	if n, m := unwound.Load(), applied.Load(); n != 1 || m != 1 {
		t.Errorf("the registrations were unwound %d times after %d applies, want 1 after 1", n, m)
	}
	f, ok := reg.Fiber(proxy.ID())
	if !ok {
		t.Fatal("the registry does not find the FAILED proxy")
	}
	if err := f.Update(ctx, nil); err != nil {
		t.Fatal(err)
	}
	want(t, proxy, Active)
	if after := rootSnapshot(t, r, proxy); after.Error != "" || after.Revision != s.Revision+1 || applied.Load() != 2 {
		t.Errorf("after the retry: %+v after %d applies, want no error, the next revision and 2 applies", after, applied.Load())
	}
}
