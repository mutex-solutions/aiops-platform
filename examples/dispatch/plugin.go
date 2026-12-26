// SPDX-License-Identifier: Apache-2.0

// Package dispatch is example-dispatch, the dispatcher of the two toy registries: it
// provides echoers and stampers and is the only caller of their contributions
// (plugin-system-2026-11.md §5; 07-c4-plugin-sdk.md:504). It is a toy plugin of the
// S2a test release and of no shipped bundle (ADR-060 decision 38). Each registration
// is an effect of the contributor's fiber, and every method of a released registry
// returns kernel.ErrInactive (07-c4-plugin-sdk.md:516-519). It needs no policy key: the
// toy registries carry no tenant data and no effect (08-profiles-roadmap-adrs.md:694).
//
// Both registries keep their contributions in tenants.Table (07-c4-plugin-sdk.md section 4.1).
// A call with the handle of a tenant reaches the contribution in that tenant's tree, or else
// the one of process scope, and none of a row that is not enabled for the tenant. The
// definitions carry no tenant data and admit a call with no handle, which reaches the
// contributions of process scope alone. A call for a tenant first asks tenantTrees, where the
// composition has it, for the tenant's tree, and is refused while there is none. The row needs a provider of tenants all the same: which
// calls it serves does not depend on what else a composition has.
//
// Each call of a contribution runs under the owner-side guard of sdk/guard, per tenant and
// row (07-c4-plugin-sdk.md section 4.1, M2; ADR-063 decision 14): a cap on the calls in
// flight, a breaker, a lease on the contribution's fiber and a deadline, whose limits are the
// Config, and an end soon after that fiber or this one begins to unload (guard.While). A call that the cap or the open breaker withholds is not made and answers the
// fallback its definition fixes; a breaker that opens or closes is in the log, the timeline
// of 07-c4-plugin-sdk.md:1200 until a later step has one. A contribution that panics fails
// its call, with an error and no panic for the caller. The row is the one that the loader
// names (composition.RowOf), or where no loader mounted the contribution, the activation of
// the context that registered it, which every node of it shares (kernel.Context.Std).
package dispatch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	stampers "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/example-dispatch"

// Config is the row config: the limits of the guard, each per tenant and row and positive.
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
	Inject:   []kernel.Dep{kernel.Need(kernel.LoggerKey), kernel.Need(composition.Key), kernel.Need(tenants.Key), kernel.Want(tenanttrees.Key)},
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
		log, trees := kernel.LoggerKey.Of(c).For(c), tenanttrees.Follow(c)
		return errors.Join(
			echoers.Key.Provide(c, echoRegistry{newTable[echoers.Echoer](c, echoers.Key, cfg, trees, log.With("registry", echoers.Key.Name()), echoers.Label, echoers.ErrName, echoers.ErrUnknown)}),
			stampers.Key.Provide(c, stampRegistry{newTable[stampers.Stamper](c, stampers.Key, cfg, trees, log.With("registry", stampers.Key.Name()), stampers.Label, stampers.ErrName, stampers.ErrUnknown)}))
	},
})

// table is one registry for one activation of the dispatcher.
type table[C any] struct {
	act                 *kernel.Context
	regs                *tenants.Table[contribution[C]]
	trees               func(context.Context) error // tenanttrees.Trees.Ensure
	guard               *guard.Guard
	label               func(name string) string
	errName, errUnknown error
}

type contribution[C any] struct {
	impl C
	act  string // the activation that registered it: its row where no loader mounted it
}

func newTable[C any](act *kernel.Context, registry kernel.AnyKey, cfg *Config, trees func(context.Context) error, log *slog.Logger, label func(string) string, errName, errUnknown error) *table[C] {
	return &table[C]{act: act, regs: tenants.NewTable[contribution[C]](act, registry, tenants.Key.Of(act), composition.Key.Of(act)), trees: trees,
		guard: guard.New(guard.Limits(*cfg), time.Now, log), label: label, errName: errName, errUnknown: errUnknown}
}

// register adds impl under name as an effect of c's fiber, which removes it when that
// fiber unloads.
func (t *table[C]) register(c *kernel.Context, name string, impl C) error {
	leave, ok := t.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	return c.Effect(t.label(name), func() (kernel.Disposer, error) {
		d, err := t.regs.Add(c, name, contribution[C]{impl: impl, act: fmt.Sprintf("%p", c.Std())})
		if errors.Is(err, tenants.ErrName) {
			err = fmt.Errorf("%w: %w", t.errName, err)
		}
		return d, err
	})
}

// call runs fn on the contribution that name has for the tenant of ctx, under the guard of
// its row, or answers fallback for a call that the guard withholds.
func (t *table[C]) call(ctx context.Context, name, fallback string, fn func(context.Context, C) (string, error)) (out string, err error) {
	leave, ok := t.act.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	var e tenants.Entry[contribution[C]]
	if h.Tenant() == "" {
		e, err = t.regs.LookupProcess(name)
	} else if err = t.trees(ctx); err == nil {
		e, err = t.regs.Lookup(ctx, name)
	}
	if err != nil {
		return "", fmt.Errorf("%w: %w", t.errUnknown, err)
	}
	made := false
	held, stop := guard.While(ctx, e.Std, t.act.Std())
	defer stop()
	err = t.guard.Do(held, h.Tenant(), cmp.Or(e.Row, e.Value.act), e.Enter, func(ctx context.Context) error {
		made = true
		var err error
		out, err = fn(ctx, e.Value.impl)
		return err
	}, "name", name)
	switch {
	case made:
		return out, err
	case errors.Is(err, guard.ErrLeaving):
		return "", t.errUnknown
	}
	return fallback, nil
}

func (t *table[C]) names() []string {
	var out []string
	for _, r := range t.regs.Inventory() { // sorted by name
		out = append(out, r.Name)
	}
	return slices.Compact(out)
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
