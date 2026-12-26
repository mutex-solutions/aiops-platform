// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	load "github.com/mutex-solutions/aiops-platform/test/dist/def/load/v0"
)

// closeWait is more than the transaction of a hold takes to commit.
const closeWait = 10 * time.Second

// child is a fiber of the row on a key that is no need of it, so that a restart of its
// provider has a lease in its closure too.
type child struct {
	key   string
	fiber *kernel.Fiber
	at    *activation // nil while the key has no provider
}

// activation is one of a fiber that a hold takes a lease on.
type activation struct {
	c        *kernel.Context
	disposed atomic.Pointer[time.Time]
}

// activate notes when the kernel disposes the effects of c, which waits for every lease on
// it: internal/status has no event for that. It is the last effect of c, so the first to go.
func activate(c *kernel.Context) *activation {
	a := &activation{c: c}
	c.Defer("hold", func(context.Context) error { now := time.Now(); a.disposed.Store(&now); return nil })
	return a
}

// holds is what Hold needs of the row beside its keys.
type holds struct {
	row      *activation
	mu       sync.Mutex
	children []*child
	open     map[string]*hold // by the payload of its job
}

// hold is the work of one call of Hold.
type hold struct {
	once    sync.Once
	started chan struct{} // closed when the job handler runs
	end     chan struct{} // closed when everything ends
}

func (h *holds) mount(c *kernel.Context) {
	h.open = map[string]*hold{}
	for _, dep := range []kernel.Dep{kernel.Need(durable.Key), kernel.Need(metrics.Key)} {
		k := &child{key: dep.Key().Name()}
		set := func(a *activation) {
			h.mu.Lock()
			defer h.mu.Unlock()
			k.at = a
		}
		fiber := c.When([]kernel.Dep{dep}, func(w *kernel.Context) error {
			w.Defer("lease", func(context.Context) error { set(nil); return nil })
			set(activate(w))
			return nil
		})
		h.mu.Lock()
		k.fiber = fiber
		h.children = append(h.children, k)
		h.mu.Unlock()
	}
	h.row = activate(c)
}

// held is the handler of HoldKind. It runs to the end of the hold also when its context
// ends, as a handler does that is in the middle of its work. A job that no hold waits for,
// that of an earlier one, ends at once.
func (w *Work) held(_ context.Context, j jobs.Job) error {
	w.activity.Handlers.Add(1)
	defer w.activity.Handlers.Add(-1)
	w.holds.mu.Lock()
	h := w.holds.open[string(j.Payload)]
	w.holds.mu.Unlock()
	if h != nil {
		h.once.Do(func() { close(h.started) })
		<-h.end
	}
	return nil
}

// leases are the leases of one hold.
type leases struct {
	mu   sync.Mutex
	list []load.Lease
	at   []*activation // of each
	left []func()
}

func (l *leases) take(fiber uint64, a *activation) bool {
	if a == nil {
		return false
	}
	leave, ok := a.c.Enter()
	if ok {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.list, l.at, l.left = append(l.list, load.Lease{Fiber: fiber}), append(l.at, a), append(l.left, leave)
	}
	return ok
}

func (l *leases) release() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, leave := range l.left {
		l.list[i].Released = time.Now() // before the kernel can see it
		leave()
	}
	l.left = nil
}

func (l *leases) released() []load.Lease {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := slices.Clone(l.list)
	for i, a := range l.at {
		if at := a.disposed.Load(); at != nil {
			out[i].Disposed = *at
		}
	}
	return out
}

// Hold is load.Work.Hold.
func (w *Work) Hold(ctx context.Context) (*load.Held, error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	h, l := &hold{started: make(chan struct{}), end: make(chan struct{})}, &leases{}
	token := fmt.Sprintf("hold-%d", time.Now().UnixNano())
	w.holds.mu.Lock()
	w.holds.open[token] = h
	children := slices.Clone(w.holds.children)
	w.holds.mu.Unlock()

	var all sync.WaitGroup // what holds something open
	end := func() {
		close(h.end)
		l.release()
		all.Wait()
		w.holds.mu.Lock()
		delete(w.holds.open, token)
		w.holds.mu.Unlock()
	}
	// The transaction commits, whoever unloads meanwhile.
	txctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	fail := func(err error) (*load.Held, error) {
		cancel()
		end()
		return nil, fmt.Errorf("load: hold: %w", err)
	}
	if !l.take(0, w.holds.row) {
		return fail(kernel.ErrInactive)
	}
	for _, k := range children {
		w.holds.mu.Lock()
		at := k.at
		w.holds.mu.Unlock()
		if !l.take(k.fiber.ID(), at) {
			return fail(fmt.Errorf("no lease on the fiber that needs %s, which has no provider", k.key))
		}
	}

	begun, ended := make(chan struct{}), make(chan error, 1)
	all.Go(func() {
		defer cancel()
		ended <- w.inTx(txctx, func(tx sql.Tx) error {
			if _, err := sql.Exec(txctx, tx, getOperation, byID{token}); !errors.Is(err, sql.ErrNotFound) {
				return errors.Join(err, errors.New("no transaction"))
			}
			close(begun)
			<-h.end
			return nil
		})
	})
	if _, err := w.queue.Enqueue(ctx, jobs.Job{Kind: HoldKind, Payload: []byte(token), Priority: jobs.MaxPriority}); err != nil {
		return fail(err)
	}
	for name, open := range map[string]chan struct{}{"transaction": begun, "job handler": h.started} {
		select {
		case <-open:
		case err := <-ended:
			return fail(fmt.Errorf("the transaction ended: %w", err))
		case <-ctx.Done():
			return fail(fmt.Errorf("no %s is open: %w", name, ctx.Err()))
		}
	}
	open := func() (tx, job bool) {
		select {
		case <-h.end:
			return false, false
		default:
			return len(ended) == 0, true
		}
	}
	var once sync.Once
	return &load.Held{Open: open, Released: l.released, End: func(after time.Duration) {
		once.Do(func() {
			time.AfterFunc(after+closeWait, cancel)
			time.AfterFunc(after, end)
		})
	}}, nil
}
