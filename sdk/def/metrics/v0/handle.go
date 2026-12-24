// SPDX-License-Identifier: Apache-2.0

package metrics

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Handle declares the metrics of one fiber. Its instruments are no-ops while no provider is
// ACTIVE; they start from nothing again with the next provider.
type Handle struct {
	mu    sync.Mutex
	decls []*instrument
	bind  func(*instrument) error // of the provider that is ACTIVE, nil for none
}

type instrument struct { // bound to a provider or to none
	d   Desc
	cur atomic.Pointer[Instrument]
}

func (i *instrument) Record(ctx context.Context, v float64, values ...string) {
	if cur := i.cur.Load(); cur != nil {
		(*cur).Record(ctx, v, values...)
	}
}

// For returns the handle of the fiber of c, which calls it once, in its Apply. The plugin
// lists kernel.Want(Key) in its Inject, so that its manifest names the key. The provider
// comes and goes with no restart of the fiber: a When child of it binds the handle.
func For(c *kernel.Context) *Handle {
	h := &Handle{}
	c.When([]kernel.Dep{kernel.Need(Key)}, func(w *kernel.Context) error {
		m := Key.Of(w)
		w.Defer("metrics handle", func(context.Context) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.bind = nil
			for _, i := range h.decls {
				i.cur.Store(nil)
			}
			return nil
		})
		h.mu.Lock()
		defer h.mu.Unlock()
		h.bind = func(i *instrument) error {
			cur, err := m.Register(w, i.d)
			if err == nil {
				i.cur.Store(&cur)
			}
			return err
		}
		for _, i := range h.decls {
			if err := h.bind(i); err != nil {
				return err
			}
		}
		return nil
	})
	return h
}

// Counter declares a counter, a metric that only grows and whose name ends in _total. It
// panics with an error that matches ErrDesc on a malformed declaration, and on one that
// differs from what the handle declared under that name, so the fiber fails at its Apply and
// no metric is lost in silence. So do Gauge and Histogram.
func (h *Handle) Counter(name, help string, keys ...string) Instrument {
	return h.declare(Desc{Name: name, Help: help, Kind: Counter, Keys: keys})
}

// Gauge declares a gauge, the value that was set last.
func (h *Handle) Gauge(name, help string, keys ...string) Instrument {
	return h.declare(Desc{Name: name, Help: help, Kind: Gauge, Keys: keys})
}

// Histogram declares a histogram with the upper bounds of Desc.Bounds.
func (h *Handle) Histogram(name, help string, bounds []float64, keys ...string) Instrument {
	return h.declare(Desc{Name: name, Help: help, Kind: Histogram, Keys: keys, Bounds: bounds})
}

func (h *Handle) declare(d Desc) Instrument {
	if err := d.Check(); err != nil {
		panic(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if n := slices.IndexFunc(h.decls, func(i *instrument) bool { return i.d.Name == d.Name }); n >= 0 {
		if !h.decls[n].d.Equal(d) {
			panic(fmt.Errorf("%w: %q is declared twice, and differs", ErrDesc, d.Name))
		}
		return h.decls[n]
	}
	d.Keys, d.Bounds = slices.Clone(d.Keys), d.Buckets()
	i := &instrument{d: d}
	h.decls = append(h.decls, i)
	if h.bind != nil {
		// A provider that is leaving binds nothing, and the next one binds every declaration.
		if err := h.bind(i); err != nil && !errors.Is(err, kernel.ErrInactive) {
			panic(err)
		}
	}
	return i
}
