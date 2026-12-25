// SPDX-License-Identifier: Apache-2.0

// Package readiness is the readiness row: it holds the ready latch while the required
// set is ACTIVE and drops it while it is not (03-c3-kernel.md:67, :392; 08-profiles-
// roadmap-adrs.md:536). A provider that restarts in place is not ACTIVE, and a fiber
// that restart-policy gave up on stays FAILED, so one rule covers "drops it while a
// provider the replica cannot serve without restarts in place" and "readiness fails"
// after a give-up (08-profiles-roadmap-adrs.md:485).
//
// It recomputes on every event of internal/status and on composition/applied. The
// computation reads the live states through the composition key and keeps no event
// state, so the overflow notice, which says events were lost, needs nothing but a
// recomputation: every event, the notice included, does exactly that. A read of the
// tree is two owner round trips per row, so the listener of internal/status only
// marks the latch due and returns, and the row's own goroutine recomputes: a burst
// of events costs one recomputation, not one per event on the observer dispatcher,
// which would overflow Config.ObserverQueue. It drops the latch when it is disposed.
//
// Once a final reload/operation event says that the state of the tree is unknown
// (reload.ErrStateUnknown, after a failed rollback or an abandoned generation), the
// latch stays dropped until the process restarts: the activations of the row New
// returns share that knowledge (ADR-059).
//
// It listens on reload/committer too and keeps the latch down while that event gives a
// reason: the process does not hold the commit lock of a composition that needs it, or the
// audit chain misses a verdict (ADR-065 decision 9). Until it has heard the event, which
// reload repeats, such a composition is not ready either.
//
// The listener on internal/status is sealed: the distribution lists this row for it in
// Config.Listeners (ADR-034, "S1 additions"; 07-c4-plugin-sdk.md:463).
package readiness

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// New returns the readiness row, which has no config. Its activations share whether
// the state of the tree is unknown, so a restart of the row keeps the latch dropped. A
// binary makes one value, which its module table holds.
func New() kernel.Plugin {
	unknown := new(atomic.Bool)
	return plugin.Define(plugin.Spec[Config]{
		ID: "aiops/readiness",
		Inject: []kernel.Dep{kernel.Need(launch.ProfileContextKey), kernel.Need(launch.CatalogKey),
			kernel.Need(launch.ReadyKey), kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey)},
		Hooks: []kernel.HookUse{kernel.InternalStatus.Use(kernel.DefaultStage), reload.Applied.Use(kernel.DefaultStage),
			reload.Operation.Use(kernel.DefaultStage), reload.Committer.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ *Config) error { return apply(c, unknown) },
	})
}

// Config is the config of the row, which has none.
type Config struct{}

func apply(c *kernel.Context, unknown *atomic.Bool) error {
	r := &latch{
		pc: launch.ProfileContextKey.Of(c), cat: launch.CatalogKey.Of(c), ready: launch.ReadyKey.Of(c),
		rows: composition.Key.Of(c), log: kernel.LoggerKey.Of(c).For(c), unknown: unknown,
	}
	// Registered first, so that it runs last: no listener can set the latch again
	// after the drop, and the goroutine is awaited before any disposer runs.
	c.Defer("readiness latch", func(context.Context) error { r.ready.Drop(); return nil })
	due := make(chan struct{}, 1)
	c.Go("readiness", func(ctx context.Context) error {
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-due:
				r.evaluate()
			}
		}
	})
	kernel.InternalStatus.On(c, kernel.DefaultStage, func(context.Context, kernel.LedgerEvent) (any, error) {
		select {
		case due <- struct{}{}:
		default: // a recomputation is due already, and it reads the states after this event
		}
		return nil, nil
	})
	reload.Applied.On(c, kernel.DefaultStage, func(context.Context, composition.Applied) (any, error) {
		r.evaluate()
		return nil, nil
	})
	reload.Operation.On(c, kernel.DefaultStage, func(_ context.Context, res reload.Result) (any, error) {
		if res.Status.Done() && errors.Is(res.Err, reload.ErrStateUnknown) {
			unknown.Store(true)
			r.evaluate()
		}
		return nil, nil
	})
	reload.Committer.On(c, kernel.DefaultStage, func(_ context.Context, s reload.CommitterState) (any, error) {
		if r.hear(s) {
			r.evaluate()
		}
		return nil, nil
	})
	return nil
}

// latch is the one computation. It runs on two goroutines (the row's own and
// reload's), so evaluate is serialised.
type latch struct {
	pc      launch.ProfileContext
	cat     launch.Catalog
	ready   launch.Ready
	rows    composition.Reader
	log     *slog.Logger
	unknown *atomic.Bool // the state of the tree is unknown: the latch stays dropped

	mu       sync.Mutex
	told     *reload.CommitterState // what reload/committer said last, nil before it did
	known    bool
	last     string
	wasReady bool // the required set was ACTIVE once: a drop after it is a warning
	ended    bool // the launcher ended the latch: the process stops, and a drop is no fault
}

// hear keeps s and says whether it is news.
func (r *latch) hear(s reload.CommitterState) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	news := r.told == nil || *r.told != s
	r.told = &s
	return news
}

// uncommitted is why the process may not serve as the committer that its composition needs,
// "" when it may. Nothing commits in a composition without a reload row.
func (r *latch) uncommitted() string {
	c := r.pc.Committed()
	switch {
	case !reload.Composes(c, r.cat, sql.PlatformKey) || !reload.Composes(c, r.cat, reload.Key):
		return ""
	case r.told == nil:
		return "the commit lock (reload)"
	}
	return r.told.Reason
}

// evaluate sets or drops the latch from the live states and logs a change of what the
// process waits for: "readiness" is the diagnostic of the failure matrix
// (test/failure-matrix/matrix.yaml). It costs one read of the tree.
func (r *latch) evaluate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, _ := r.rows.Committed(composition.ScopeProcess)
	states := make([]launch.RowState, len(g.Rows))
	for i, row := range g.Rows {
		states[i] = launch.RowState{ID: row.ID, Plugin: row.Plugin, State: row.State}
	}
	unmet := r.pc.Required().Unmet(states, func(plugin string) []string {
		e, _ := r.cat.Lookup(plugin)
		return e.Provides
	})
	if r.unknown.Load() {
		unmet = append(unmet, "a known state of the tree (reload)")
	}
	if why := r.uncommitted(); why != "" {
		unmet = append(unmet, why)
	}
	// Only this row sets and drops the latch, and the launcher ends it when the process
	// stops (boot's stop): a latch that is down while this row last held it up is that end.
	r.ended = r.ended || r.known && r.last == "" && !r.ready.IsReady()
	if len(unmet) == 0 {
		r.ready.Set()
	} else {
		r.ready.Drop()
	}
	if now := strings.Join(unmet, " "); !r.known || now != r.last {
		r.known, r.last = true, now
		switch {
		case len(unmet) == 0:
			r.wasReady = true
			r.log.Info("readiness: ready, the required set is ACTIVE")
		case !r.wasReady || r.ended: // a boot is not ready until its rows are ACTIVE, nor a stop after: no fault
			r.log.Info("readiness: not ready, the required set is not ACTIVE", "waiting", unmet)
		default:
			r.log.Warn("readiness: not ready, the required set is not ACTIVE", "waiting", unmet)
		}
	}
}
