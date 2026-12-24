// SPDX-License-Identifier: Apache-2.0

package jobstest

import (
	"context"
	"sync"
	"testing"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/conformance"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The provider runs as it does in the test distribution, but for its clock, which the
// suite moves so that a schedule needs no minute, and its store, which a replica shares.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		return mount(t, &clock{at: time.Now()}, nil, &conformance.Solo{})
	})
}

// A worker with no handler for a job leaves it to the others also when it is the first to
// look each time.
func TestAJobIsLeftToTheWorkerWithItsHandler(t *testing.T) {
	at := &clock{at: time.Now()}
	s, ran := &store{now: at.now}, 0
	kerneltest.Mount(kerneltest.New(t), kernel.Define(kernel.Plugin{ID: "aiops-test/two-workers", Apply: func(c *kernel.Context, _ any) error {
		without, with := &worker{s: s, c: c}, &worker{s: s, c: c}
		with.handlers = []*handler{{c: c, plugin: "one", kind: "work", run: func(context.Context, jobs.Job) error { ran++; return nil }}}
		s.insert(s.make(owner{"one", "acme"}, tenants.Handle{}, jobs.Job{Kind: "work"}))
		for range 100 {
			without.work(c.Std())
			with.work(c.Std())
			at.add(time.Second)
		}
		return nil
	}}))
	if ran != 1 {
		t.Errorf("the job ran %d times, want once", ran)
	}
}

// clock stands still but for add.
type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) add(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
	return c.at
}

func (c *clock) now() time.Time { return c.add(0) }

func mount(t *testing.T, at *clock, s *store, solo *conformance.Solo) *conformance.Env {
	if s == nil {
		s = &store{now: at.now}
	}
	lf, lp := launchfake.New()
	lf.TableFn = solo.Lookup
	d := &declared{kind: make(chan durable.Reconciler, 1)}
	env := &conformance.Env{Root: kerneltest.New(t), Now: at.now,
		Advance: func(d time.Duration) { at.add(d); time.Sleep(2 * tick) },
		Replica: func(t *testing.T) *conformance.Env { return mount(t, at, s, solo) }}
	kerneltest.Mount(env.Root, lp, kernel.Define(kernel.Plugin{ID: "aiops-test/durable-recorder", Provides: []kernel.AnyKey{durable.Key},
		Apply: func(c *kernel.Context, _ any) error { return durable.Key.Provide(c, d) }}))
	env.Consumer = solo.Consumer(env.Root)
	env.Mounts(t, lf, provider(func() *store { return s }))
	select {
	case r := <-d.kind:
		env.Purge = func(ctx context.Context, scope string) error { return r(ctx, durable.OpPurge, scope) }
	case <-time.After(10 * time.Second):
		t.Fatal("the provider declared no reconciler of the job kinds")
	}
	return env
}

// declared keeps the reconciler of the job kinds, since the purge of the fake of durable
// carries no handle.
type declared struct {
	durable.Durable // no other method is called
	kind            chan durable.Reconciler
}

func (d *declared) Declare(_ *kernel.Context, kind durable.Kind, r durable.Reconciler) error {
	if kind == durable.KindJobs {
		d.kind <- r
	}
	return nil
}

// The plugin of the test distribution keeps no job from one activation to the next.
func TestPluginStartsEmpty(t *testing.T) {
	lf, lp := launchfake.New()
	r := lf.Registration()
	kerneltest.Mount(kerneltest.New(t), lp, Plugin)
	if ok, err := r.Drained(t.Context()); err != nil || !ok {
		t.Fatalf("Drained() = %v, %v", ok, err)
	}
}
