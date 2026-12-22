// SPDX-License-Identifier: Apache-2.0

package eventstest_test

import (
	"context"
	"errors"
	"testing"
	"time"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	eventstest "github.com/mutex-solutions/aiops-platform/test/dist/plugins/events-test"
)

type committed struct{ tenant tenants.Handle }

func (t committed) Tenant() tenants.Handle { return t.tenant }
func (committed) AfterCommit(fn func())    { fn() }
func (committed) OnRollback(func())        {}

// The relay keeps the subscriber that stays when two before it leave, tries a failed
// delivery again under the same id. The outbox is drained once the two are back.
func TestRelayDeliversToTheLiveSubscriber(t *testing.T) {
	root := kerneltest.New(t)
	kerneltest.Mount(root, eventstest.New())
	type call struct {
		name string
		id   string
	}
	calls := make(chan call, 16)
	var view events.Events
	fibers, plugins := map[string]*kernel.Fiber{}, map[string]kernel.Plugin{}
	for _, name := range []string{"one", "two", "three"} {
		failed := false
		plugins[name] = kernel.Define(kernel.Plugin{ID: "test/" + name, Inject: []kernel.Dep{kernel.Need(events.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				view = events.Key.Of(c)
				return view.Subscribe(c, "work", func(_ context.Context, e events.Event) error {
					calls <- call{name, e.ID}
					if !failed {
						failed = true
						return errors.New("once")
					}
					return nil
				})
			}})
		f := root.Plugin(plugins[name], nil)
		if err := f.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		fibers[name] = f
	}
	for _, name := range []string{"one", "two"} {
		if err := fibers[name].Dispose(t.Context()); err != nil {
			t.Fatal(err)
		}
		_ = fibers[name].Await(t.Context())
	}
	h, _ := tenants.FromContext(tenantsfake.As(t.Context(), "tenant-a"))
	if err := view.EmitTx(committed{h}, events.Event{Topic: "work"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case got := <-calls:
			if got != (call{"three", "event-1"}) {
				t.Errorf("called %v, want three with event-1", got)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("no delivery")
		}
	}
	// The two that left wait for the event too, in a tenant that they had none of.
	if ok, err := view.Drained(t.Context()); err != nil || ok {
		t.Errorf("Drained() = %v, %v with an event for two that left", ok, err)
	}
	for _, name := range []string{"one", "two"} {
		if err := root.Plugin(plugins[name], nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if ok, err := view.Drained(t.Context()); err != nil || time.Now().After(end) {
			t.Fatalf("Drained() = %v, %v after the deliveries", ok, err)
		} else if ok {
			return
		}
	}
}
