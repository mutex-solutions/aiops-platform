// SPDX-License-Identifier: Apache-2.0

// Package dispatch is example-dispatch, the dispatcher of the two toy registries: it
// provides echoers and stampers and is the only caller of their contributions
// (plugin-system-2026-11.md §5; 07-c4-plugin-sdk.md:504). It is a toy plugin of the
// S2a test release and of no shipped bundle (ADR-060 decision 38). Each registration
// is an effect of the contributor's fiber, and every method of a released registry
// returns kernel.ErrInactive (07-c4-plugin-sdk.md:516-519). It needs no policy key: the
// toy registries carry no tenant data and no effect (08-profiles-roadmap-adrs.md:694).
//
// Each call of a contribution runs under the owner-side guard of its row
// (07-c4-plugin-sdk.md:520, M2; ADR-063 decision 14): a cap on the row's calls in
// flight, a breaker, a lease on the row's fiber and a deadline, whose limits are the
// Config. A call that the cap or the open breaker withholds is not made and answers the
// fallback its definition fixes; a breaker that opens or closes is in the log, the
// timeline of 07-c4-plugin-sdk.md:1200 until a later step has one. A contribution that
// panics fails its call, with an error and no panic for the caller. Only the trial call
// of an open breaker closes it: a call that was admitted before the breaker opened says
// nothing of the row since. The one tenant is default, so the key of a guard is the row:
// the activation of the context that registered a name, which every node of it shares
// (kernel.Context.Std), the one identity of a fiber that a registry holds.
package dispatch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	stampers "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/example-dispatch"

// Config is the row config: the limits of the guard, each per row and positive.
type Config struct {
	// Deadline is how long one call of a contribution may take: its context ends then.
	Deadline time.Duration `default:"2s"`
	// InFlight is how many calls of one row may be in flight at once.
	InFlight int `default:"8"`
	// BreakAfter is how many calls of one row fail in a row before its breaker opens.
	BreakAfter int `default:"3"`
	// Rest is how long an open breaker withholds every call before it lets one through
	// as a trial, and again after a trial that fails.
	Rest time.Duration `default:"5s"`
}

// Plugin is the dispatcher.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(kernel.LoggerKey)},
	Provides: []kernel.AnyKey{echoers.Key, stampers.Key},
	Validate: func(cfg *Config) error {
		switch {
		case cfg.Deadline <= 0:
			return errors.New("deadline is not positive")
		case cfg.InFlight <= 0:
			return errors.New("inFlight is not positive")
		case cfg.BreakAfter <= 0:
			return errors.New("breakAfter is not positive")
		case cfg.Rest <= 0:
			return errors.New("rest is not positive")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		log := kernel.LoggerKey.Of(c).For(c)
		return errors.Join(
			echoers.Key.Provide(c, echoRegistry{newTable[echoers.Echoer](c, cfg, log.With("registry", echoers.Key.Name()), echoers.Label, echoers.ErrName, echoers.ErrUnknown)}),
			stampers.Key.Provide(c, stampRegistry{newTable[stampers.Stamper](c, cfg, log.With("registry", stampers.Key.Name()), stampers.Label, stampers.ErrName, stampers.ErrUnknown)}))
	},
})

// table holds the registrations of one registry for one activation of the dispatcher.
type table[C any] struct {
	act                 *kernel.Context
	cfg                 *Config
	log                 *slog.Logger
	label               func(name string) string
	errName, errUnknown error

	mu   sync.Mutex
	regs map[string]*registration[C]
}

type registration[C any] struct {
	c    *kernel.Context
	impl C
	g    *guard // of the row: the names that the activation of c registered share it
}

func newTable[C any](act *kernel.Context, cfg *Config, log *slog.Logger, label func(string) string, errName, errUnknown error) *table[C] {
	return &table[C]{act: act, cfg: cfg, log: log, label: label, errName: errName, errUnknown: errUnknown, regs: map[string]*registration[C]{}}
}

// guard is the cap and the breaker of one row.
type guard struct {
	places chan struct{} // one per call in flight

	mu     sync.Mutex
	failed int       // the calls that failed in a row
	until  time.Time // with the breaker open: when it lets the next trial through
	opened int       // how often the breaker opened: what a call was admitted under
}

// admit takes a place for one call and reports how often the breaker had opened then,
// which settle takes back. At the cap, and while the breaker is open, it takes no place
// and reports false; an open breaker admits one call as a trial each rest.
func (g *guard) admit(cfg *Config) (opened int, ok bool) {
	select {
	case g.places <- struct{}{}:
	default:
		return 0, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failed >= cfg.BreakAfter {
		now := time.Now()
		if now.Before(g.until) {
			<-g.places
			return 0, false
		}
		g.until = now.Add(cfg.Rest)
	}
	return g.opened, true
}

// settle counts the outcome of a call that was made, admitted when the breaker had
// opened admitted times. The breaker has opened since for a call from before: its
// outcome says nothing of the row as it is now and is not counted, so only a trial
// closes the breaker. settle reports whether this failure opened the breaker and
// whether this success closed it.
func (g *guard) settle(cfg *Config, admitted int, failed bool) (opened, closed bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if admitted != g.opened {
		return false, false
	}
	if !failed {
		closed, g.failed = g.failed >= cfg.BreakAfter, 0
		return false, closed
	}
	if g.failed++; g.failed >= cfg.BreakAfter {
		g.until = time.Now().Add(cfg.Rest)
	}
	if g.failed == cfg.BreakAfter {
		g.opened++
		return true, false
	}
	return false, false
}

// register adds impl under name as an effect of c's fiber, which removes it when that
// fiber unloads.
func (t *table[C]) register(c *kernel.Context, name string, impl C) error {
	leave, ok := t.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if name == "" {
		return t.errName
	}
	r := &registration[C]{c: c, impl: impl}
	return c.Effect(t.label(name), func() (kernel.Disposer, error) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.regs[name] != nil {
			return nil, t.errName
		}
		for _, other := range t.regs {
			if other.c.Std() == c.Std() { // one activation: c, Extend, Isolate and Intercept share it
				r.g = other.g
			}
		}
		if r.g == nil {
			r.g = &guard{places: make(chan struct{}, t.cfg.InFlight)}
		}
		t.regs[name] = r
		return func(context.Context) error {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.regs[name] == r {
				delete(t.regs, name)
			}
			return nil
		}, nil
	})
}

// call runs fn on the contribution registered under name, under the guard of its row:
// a place under the cap and a closed breaker, or else fallback and no call; then a
// lease on the row's fiber and the deadline.
//
// ponytail: the deadline reaches the contribution as the end of its context, and a
// contribution owes the context's error when its context is done (echoers.Echoer,
// stampers.Stamper). One that does not holds its caller and a place of its row, so
// the cap contains it. Leaving such a call at the deadline needs a goroutine per call
// that the kernel tracks: add it when a row may run code that breaks that contract.
func (t *table[C]) call(ctx context.Context, name, fallback string, fn func(context.Context, C) (string, error)) (string, error) {
	leave, ok := t.act.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	t.mu.Lock()
	r := t.regs[name]
	t.mu.Unlock()
	if r == nil {
		return "", t.errUnknown
	}
	admitted, ok := r.g.admit(t.cfg)
	if !ok {
		return fallback, nil
	}
	defer func() { <-r.g.places }()
	done, ok := r.c.Enter()
	if !ok {
		return "", t.errUnknown
	}
	defer done()
	within, cancel := context.WithTimeout(ctx, t.cfg.Deadline)
	defer cancel()
	out, err := contained(name, func() (string, error) { return fn(within, r.impl) })
	if err != nil && ctx.Err() != nil {
		return out, err // the caller's own context ended: the call says nothing of the row
	}
	switch opened, closed := r.g.settle(t.cfg, admitted, err != nil); {
	case opened:
		t.log.Warn("the breaker of a row opened: its calls answer the fallback until a trial call succeeds", "name", name, "error", err)
	case closed:
		t.log.Info("the breaker of a row closed: a trial call succeeded", "name", name)
	}
	return out, err
}

// contained runs the call of the contribution registered under name. A panic of the
// contribution ends there: it is the error of the call, which fails the row as any
// error does.
func contained(name string, call func() (string, error)) (out string, err error) {
	defer func() {
		if p := recover(); p != nil {
			out, err = "", fmt.Errorf("the contribution %q panicked: %v", name, p)
		}
	}()
	return call()
}

func (t *table[C]) names() []string {
	leave, ok := t.act.Enter()
	if !ok {
		return nil
	}
	defer leave()
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Sorted(maps.Keys(t.regs))
}

// echoRegistry and stampRegistry are the values provided: each method set is exactly
// its definition's interface (07-c4-plugin-sdk.md:516).
type (
	echoRegistry  struct{ t *table[echoers.Echoer] }
	stampRegistry struct{ t *table[stampers.Stamper] }
)

func (r echoRegistry) Register(c *kernel.Context, name string, e echoers.Echoer) error {
	return r.t.register(c, name, e)
}

// Echo answers msg itself for a call that the guard withholds (echoers.Registry).
func (r echoRegistry) Echo(ctx context.Context, name, msg string) (string, error) {
	return r.t.call(ctx, name, msg, func(ctx context.Context, e echoers.Echoer) (string, error) { return e.Echo(ctx, msg) })
}

func (r echoRegistry) Inventory() []string { return r.t.names() }

func (r stampRegistry) Register(c *kernel.Context, name string, s stampers.Stamper) error {
	return r.t.register(c, name, s)
}

// Stamp answers the stamp "unstamped" for a call that the guard withholds
// (stampers.Registry).
func (r stampRegistry) Stamp(ctx context.Context, name, body string) (string, error) {
	return r.t.call(ctx, name, "unstamped", func(ctx context.Context, s stampers.Stamper) (string, error) { return s.Stamp(ctx, body) })
}

func (r stampRegistry) Inventory() []string { return r.t.names() }
