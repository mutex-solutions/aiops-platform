// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

type tx struct {
	tenant tenants.Handle
	after  []func()
}

func (t *tx) Tenant() tenants.Handle { return t.tenant }
func (t *tx) AfterCommit(fn func())  { t.after = append(t.after, fn) }
func (t *tx) OnRollback(func())      {}

// emit commits one event of a tenant.
func emit(t testing.TB, view events.Events, tenant, payload string) {
	t.Helper()
	h, _ := tenants.FromContext(tenantsfake.As(t.Context(), tenant))
	x := &tx{tenant: h}
	if err := view.EmitTx(x, events.Event{Topic: "work", Payload: []byte(payload)}); err != nil {
		t.Fatal(err)
	}
	for _, fn := range x.after {
		fn()
	}
}

// subscriber mounts a plugin that subscribes h to the topic work.
func subscriber(t testing.TB, root *kernel.Root, name string, h events.Handler) (f *kernel.Fiber, view events.Events) {
	t.Helper()
	f = root.Plugin(kernel.Define(kernel.Plugin{ID: "test/" + name, Inject: []kernel.Dep{kernel.Need(events.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			view = events.Key.Of(c)
			return view.Subscribe(c, "work", h)
		}}), nil)
	deftest.Active(t, f)
	return f, view
}

// The disposer of a subscription removes that one, whatever left before it.
func TestDisposerRemovesTheRightSubscriber(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	calls := map[string]int{}
	fibers := map[string]*kernel.Fiber{}
	var view events.Events
	for _, name := range []string{"one", "two", "three"} {
		fibers[name], view = subscriber(t, root, name, func(context.Context, events.Event) error { calls[name]++; return nil })
	}
	deftest.Dispose(t, root, fibers["one"])
	deftest.Dispose(t, root, fibers["two"])
	emit(t, view, "tenant-a", "x")
	if _, err := f.RunDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	if calls["one"] != 0 || calls["two"] != 0 || calls["three"] != 1 {
		t.Errorf("calls = %v, want one of the only live subscriber, three", calls)
	}
}

// A handler that fails, by an error or a panic, holds up its own subscription in its own
// tenant alone. RunDue says which handler failed.
func TestAFailingSubscriberStopsNoOther(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	refused := errors.New("refused")
	subscriber(t, root, "bad", func(_ context.Context, e events.Event) error {
		if string(e.Payload) == "a" {
			return refused
		}
		return nil
	})
	var got []string
	_, view := subscriber(t, root, "good", func(_ context.Context, e events.Event) error { got = append(got, string(e.Payload)); return nil })
	emit(t, view, "tenant-a", "a")
	emit(t, view, "tenant-b", "b")
	if _, err := f.RunDue(t.Context()); !errors.Is(err, refused) {
		t.Errorf("RunDue = %v, want the error of the handler", err)
	}
	if strings.Join(got, "") != "ab" {
		t.Errorf("the good subscriber got %q, want both events", got)
	}
}

// RunDue counts its deliveries, and an acknowledged event is not delivered again.
func TestRunDueCountsItsDeliveries(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	broken := true
	_, view := subscriber(t, root, "one", func(_ context.Context, e events.Event) error {
		if broken {
			panic("broken")
		}
		e.Payload[0] = 'x' // the copy of this delivery
		return nil
	})
	emit(t, view, "tenant-a", "a")
	if n, err := f.RunDue(t.Context()); n != 1 || err == nil || !strings.Contains(err.Error(), "panicked: broken") {
		t.Errorf("a pass with a panic = %d, %v", n, err)
	}
	broken = false
	for _, want := range []int{1, 0} {
		if n, err := f.RunDue(t.Context()); n != want || err != nil {
			t.Errorf("a pass = %d, %v; want %d", n, err, want)
		}
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.RunDue(ended); !errors.Is(err, context.Canceled) {
		t.Errorf("a pass under an ended context = %v", err)
	}
	if _, err := f.Drained(ended); !errors.Is(err, context.Canceled) {
		t.Errorf("Drained() under an ended context = %v", err)
	}
}

// An unload cancels the context of the handler that runs, and waits for it.
func TestUnloadEndsARunningHandler(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	started, done := make(chan struct{}), make(chan error, 1)
	fiber, view := subscriber(t, root, "slow", func(ctx context.Context, _ events.Event) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	emit(t, view, "tenant-a", "a")
	go func() { _, err := f.RunDue(t.Context()); done <- err }()
	<-started
	deftest.Dispose(t, root, fiber)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("RunDue = %v, want the cancelled delivery", err)
	}
}

// A caller that moduleTable does not know has no scope, so it cannot subscribe.
func TestUnknownCallerIsRefused(t *testing.T) {
	_, p := fake.NewWithModules()
	_, lp := launchfake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, lp, p)
	_, c, view := deftest.Consume(t, root, events.Key)
	if err := view.Subscribe(c, "work", func(context.Context, events.Event) error { return nil }); err == nil || !strings.Contains(err.Error(), "moduleTable") {
		t.Errorf("Subscribe = %v, want a refusal that names moduleTable", err)
	}
}
