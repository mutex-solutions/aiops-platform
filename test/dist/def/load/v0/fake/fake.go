// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of testLoad, for a test of the load driver: its
// operations complete as they are acknowledged.
package fake

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	load "github.com/mutex-solutions/aiops-platform/test/dist/def/load/v0"
	"github.com/mutex-solutions/aiops-platform/test/internal/restartgate"
)

// ID is the plugin id, which is that of the load row: the driver knows its fiber by it.
const ID = "aiops-test/load"

// Fake is the store of the operations, which outlives the activations of its plugin.
type Fake struct {
	// Take lists the attempts to refuse an operation, nil for none. Set it before the
	// plugin is mounted.
	Take func(id string, attempt int) error
	// Read is how long Rows takes for each id, as one that asks a store for each. Set it
	// before the plugin is mounted.
	Read time.Duration
	// Look is how long Sessions takes, as one that waits for a connection. Set it before the
	// plugin is mounted.
	Look time.Duration

	mu       sync.Mutex
	attempts map[string]int
	done     []load.Result
	prepared bool
}

// New returns the fake and the plugin that provides testLoad.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{attempts: map[string]int{}}
	return f, kernel.Define(kernel.Plugin{ID: ID, Provides: []kernel.AnyKey{load.Key}, Apply: func(c *kernel.Context, _ any) error {
		w := &work{f: f, c: c}
		if err := load.Key.Provide(c, load.Work(w)); err != nil {
			return err
		}
		c.Defer("disposed", func(context.Context) error { now := time.Now(); w.disposed.Store(&now); return nil })
		return nil
	}})
}

// Inventory is empty: a caller leaves nothing behind.
func (*Fake) Inventory() []string { return nil }

// Attempts is how often Do was called for id.
func (f *Fake) Attempts(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts[id]
}

type work struct {
	f        *Fake
	c        *kernel.Context
	disposed atomic.Pointer[time.Time]
	activity load.Activity
}

func (w *work) enter() (func(), error) {
	leave, ok := w.c.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	return leave, nil
}

func (w *work) Prepare(context.Context) error {
	leave, err := w.enter()
	if err != nil {
		return err
	}
	defer leave()
	w.f.mu.Lock()
	defer w.f.mu.Unlock()
	w.f.prepared = true
	return nil
}

func (w *work) Do(_ context.Context, id string) error {
	leave, err := w.enter()
	if err != nil {
		return err
	}
	defer leave()
	w.f.mu.Lock()
	defer w.f.mu.Unlock()
	if !w.f.prepared {
		return errors.New("load fake: an operation before Prepare")
	}
	w.f.attempts[id]++
	if w.f.Take != nil {
		if err := w.f.Take(id, w.f.attempts[id]); err != nil {
			return err
		}
	}
	if !slices.ContainsFunc(w.f.done, func(r load.Result) bool { return r.ID == id }) {
		w.f.done = append(w.f.done, load.Result{ID: id, Via: load.Job}, load.Result{ID: id, Via: load.Event})
	}
	return nil
}

func (w *work) Hold(context.Context) (*load.Held, error) {
	leave, err := w.enter()
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	var lease load.Lease
	var once sync.Once
	end := func() {
		mu.Lock()
		lease.Released = time.Now()
		mu.Unlock()
		leave()
	}
	open := func() (tx, job bool) {
		mu.Lock()
		defer mu.Unlock()
		return lease.Released.IsZero(), lease.Released.IsZero()
	}
	return &load.Held{Open: open, End: func(after time.Duration) { once.Do(func() { time.AfterFunc(after, end) }) }, Released: func() []load.Lease {
		mu.Lock()
		defer mu.Unlock()
		if at := w.disposed.Load(); at != nil {
			lease.Disposed = *at
		}
		return []load.Lease{lease}
	}}, nil
}

func (w *work) Done(_ context.Context, after int64) ([]load.Result, int64, error) {
	leave, err := w.enter()
	if err != nil {
		return nil, after, err
	}
	defer leave()
	w.f.mu.Lock()
	defer w.f.mu.Unlock()
	if after < 0 || after > int64(len(w.f.done)) {
		return nil, after, errors.New("load fake: no such cursor")
	}
	return slices.Clone(w.f.done[after:]), int64(len(w.f.done)), nil
}

func (w *work) Rows(_ context.Context, ids []string) (map[string]restartgate.Row, error) {
	leave, err := w.enter()
	if err != nil {
		return nil, err
	}
	defer leave()
	time.Sleep(time.Duration(len(ids)) * w.f.Read)
	w.f.mu.Lock()
	defer w.f.mu.Unlock()
	rows := map[string]restartgate.Row{}
	for _, r := range w.f.done {
		if slices.Contains(ids, r.ID) {
			rows[r.ID] = restartgate.Row{Written: 1, Results: map[string]restartgate.Seen{
				load.Job: {Count: 1, Deliveries: 1}, load.Event: {Count: 1, Deliveries: 1}}}
		}
	}
	return rows, nil
}

func (w *work) Sessions(context.Context) ([]load.Session, int, error) {
	leave, err := w.enter()
	if err != nil {
		return nil, 0, err
	}
	defer leave()
	time.Sleep(w.f.Look)
	return []load.Session{{PID: 1, Role: "fake"}}, 0, nil
}

func (w *work) Activity() *load.Activity { return &w.activity }
