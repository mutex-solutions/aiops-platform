// SPDX-License-Identifier: Apache-2.0

package health

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Handle declares the probes of one fiber.
type Handle struct {
	mu     sync.Mutex
	probes []named
	bind   func(named) error // of the provider that is ACTIVE, nil for none
}

type named struct {
	name string
	p    Probe
}

// For returns the handle of the fiber of c, which calls it once, in its Apply. The plugin
// lists kernel.Want(Key) in its Inject, so that its manifest names the key. The provider
// comes and goes with no restart of the fiber: a When child of it binds the handle.
func For(c *kernel.Context) *Handle {
	h := &Handle{}
	c.When([]kernel.Dep{kernel.Need(Key)}, func(w *kernel.Context) error {
		r := Key.Of(w)
		w.Defer("health handle", func(context.Context) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.bind = nil
			return nil
		})
		h.mu.Lock()
		defer h.mu.Unlock()
		h.bind = func(n named) error { return r.Register(w, n.name, n.p) }
		for _, n := range h.probes {
			if err := h.bind(n); err != nil {
				return err
			}
		}
		return nil
	})
	return h
}

// Probe declares a probe with the provider that is ACTIVE now and with each later one. It
// panics with an error that matches ErrProbe where Register refuses the probe and on a
// second one of a name, so the fiber fails at its Apply and no probe is lost in silence.
func (h *Handle) Probe(name string, p Probe) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p == nil || !nameRule.MatchString(name) || slices.ContainsFunc(h.probes, func(n named) bool { return n.name == name }) {
		panic(fmt.Errorf("%w: %q", ErrProbe, name))
	}
	n := named{name, p}
	h.probes = append(h.probes, n)
	if h.bind != nil {
		// A provider that is leaving binds nothing, and the next one binds every probe.
		if err := h.bind(n); err != nil && !errors.Is(err, kernel.ErrInactive) {
			panic(err)
		}
	}
}
