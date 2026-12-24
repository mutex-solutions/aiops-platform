// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"sync"
	"time"

	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// table is the revocable handler table: River registers a kind once and for good, and
// asks the table who handles it at each attempt.
type table struct {
	mu sync.Mutex
	m  map[string]*handler // by the kind's name in River
}

// handler is one registration, with what ends the context of each attempt that it runs.
type handler struct {
	c  *kernel.Context
	fn jobs.Handler

	mu   sync.Mutex
	ends map[string]context.CancelFunc // by job id
}

// add registers fn as an effect of c, beside a goroutine of c that ends the attempts that
// fn runs once c unloads.
func (t *table) add(c *kernel.Context, river, name string, fn jobs.Handler) error {
	h := &handler{c: c, fn: fn, ends: map[string]context.CancelFunc{}}
	if err := c.Effect("jobs:"+name, func() (kernel.Disposer, error) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.m[river] != nil {
			return nil, fmt.Errorf("%w: %s", jobs.ErrKindTaken, name)
		}
		if t.m == nil {
			t.m = map[string]*handler{}
		}
		t.m[river] = h
		return func(context.Context) error {
			t.mu.Lock()
			defer t.mu.Unlock()
			delete(t.m, river)
			return nil
		}, nil
	}); err != nil {
		return err
	}
	c.Go("jobs attempts:"+name, func(std context.Context) error {
		<-std.Done()
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, end := range h.ends {
			end()
		}
		return nil
	})
	return nil
}

// get returns the handler of a kind, or nil.
func (t *table) get(river string) *handler {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.m[river]
}

// call runs h under a lease on its registrant, whose unload ends ctx and then waits for h.
// counted is false for an attempt that the unload cut short, or that never began.
func (h *handler) call(ctx context.Context, j jobs.Job) (counted bool, err error) {
	leave, live := h.c.Enter()
	if !live {
		return false, nil
	}
	defer leave()
	ctx, end := context.WithCancel(ctx)
	defer end()
	h.mu.Lock()
	h.ends[j.ID] = end
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.ends, j.ID)
	}()
	if h.c.Std().Err() != nil { // the unload may have passed over this attempt
		return false, nil
	}
	err = h.fn(ctx, j)
	return err == nil || h.c.Std().Err() == nil, err
}

// attempts are the jobs that run in this process, each with the time to which its handler
// snoozed it by a call of Snooze, or nil.
type attempts struct {
	mu sync.Mutex
	m  map[int64]*time.Time
}

func (a *attempts) begin(id int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.m == nil {
		a.m = map[int64]*time.Time{}
	}
	a.m[id] = nil
}

func (a *attempts) end(id int64) *time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	until := a.m[id]
	delete(a.m, id)
	return until
}

// snooze reports whether the job runs here.
func (a *attempts) snooze(id int64, until time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, here := a.m[id]
	if here {
		a.m[id] = &until
	}
	return here
}
