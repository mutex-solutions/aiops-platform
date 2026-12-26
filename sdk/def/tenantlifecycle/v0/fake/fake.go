// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the tenantlifecycle definition: a test makes a
// tenant with Make, which runs the whole create saga on the listeners of its root, and the
// two-tenant case with Drive (07-c4-plugin-sdk.md section 8.2). It imports the standard
// library, sdk/kernel and sdk/def only.
package fake

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenantlifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Attempts is how often Make asks for the steps, and then for their undo.
const Attempts = 3

// Fake holds the sagas.
type Fake struct {
	calllog.Log

	mu     sync.Mutex
	sagas  map[string]tenantlifecycle.Status
	create kernel.EventDispatcher[tenantlifecycle.Step]
}

// New returns the fake, for which no saga ran, and the plugin that provides
// tenantlifecycle.Key.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{sagas: map[string]tenantlifecycle.Status{}}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/tenant-lifecycle-fake",
		Provides: []kernel.AnyKey{tenantlifecycle.Key},
		Apply: func(c *kernel.Context, _ any) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.create = tenantlifecycle.Create.Bind(c)
			return tenantlifecycle.Key.Provide(c, view{f, c})
		},
	})
}

// Inventory is empty: a listener is an effect of its own fiber, and a read leaves nothing
// behind (ADR-060 decision 12).
func (*Fake) Inventory() []string { return nil }

func (f *Fake) dispatch(ctx context.Context, undo bool) error {
	f.mu.Lock()
	d := f.create
	f.mu.Unlock()
	return tenantlifecycle.Dispatch(ctx, d, []kernel.Audience{kernel.Unscoped}, nil, undo)
}

// Make runs the create saga of the tenant whose handle ctx carries, with no pause between
// the attempts, and returns the error that it failed with. A tenant that is made is made
// once. It asks the listeners of the rows that no installed artifact brings, and goes on asking
// one that answers ErrNotYet until ctx ends.
func (f *Fake) Make(ctx context.Context) error {
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return tenantlifecycle.ErrTenantRequired
	}
	f.mu.Lock()
	done := f.sagas[h.Tenant()].State == tenantlifecycle.Done
	f.mu.Unlock()
	if done {
		return nil
	}
	set := func(s tenantlifecycle.State, attempts int, err error) {
		st := tenantlifecycle.Status{Saga: tenantlifecycle.SagaCreate, State: s, Attempts: attempts, UpdatedAt: time.Now()}
		if err != nil {
			st.Detail = err.Error()
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.sagas[h.Tenant()] = st
	}
	var failed error
	for n := 1; n <= Attempts; n++ {
		set(tenantlifecycle.Creating, n, failed)
		if failed = f.dispatch(ctx, false); failed == nil {
			set(tenantlifecycle.Done, n, nil)
			return nil
		}
		if errors.Is(failed, tenantlifecycle.ErrNotYet) {
			if set(tenantlifecycle.Creating, n-1, failed); ctx.Err() != nil {
				return failed
			}
			n-- // it is no attempt
			time.Sleep(time.Millisecond)
		}
	}
	for n := 1; ; n++ {
		set(tenantlifecycle.Undoing, n, failed)
		undo := f.dispatch(ctx, true)
		if undo != nil && n < Attempts {
			continue
		}
		if undo != nil {
			failed = fmt.Errorf("%w; undo: %w", failed, undo)
		}
		set(tenantlifecycle.Failed, n, failed)
		return failed
	}
}

// Drive asks each listener to undo its step and then for the step, once under ctx. What a
// listener answers is its own matter; that nobody could be asked is an error.
func (f *Fake) Drive(ctx context.Context) error {
	for _, undo := range []bool{true, false} {
		within, cancel := calllog.Entry(ctx)
		err := f.dispatch(within, undo)
		cancel()
		if errors.Is(err, kernel.ErrInactive) {
			return err
		}
	}
	return nil
}

type view struct {
	f   *Fake
	act *kernel.Context
}

func (v view) Status(ctx context.Context) (tenantlifecycle.Status, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return tenantlifecycle.Status{}, fmt.Errorf("tenantlifecycle fake after release: %w", kernel.ErrInactive)
	}
	defer leave()
	v.f.Add(ctx, "Status")
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return tenantlifecycle.Status{}, tenantlifecycle.ErrTenantRequired
	}
	if err := ctx.Err(); err != nil {
		return tenantlifecycle.Status{}, err
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	st, ok := v.f.sagas[h.Tenant()]
	if !ok {
		return st, tenantlifecycle.ErrNotFound
	}
	return st, nil
}
