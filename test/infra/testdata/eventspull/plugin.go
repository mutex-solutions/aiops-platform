// SPDX-License-Identifier: Apache-2.0

// Package eventspull is acme/events-pull, a provider of events that a site adds to a release
// in the place of aiops/events-outbox (ADR-064 decision 42). It writes and reads the outbox
// that the definition ships, events.Outbox, through sqlDriver, as every provider of events
// does, and differs from the others in its relay: each live subscriber pulls its own events,
// on a goroutine of its own fiber that polls the outbox. There is no doorbell, no job and no
// worker, and the package uses the SDK and pgx alone.
//
// A handler that does not return holds up its own subscription in every tenant and no other
// one. Two processes that have a live subscriber of one scope both deliver an event, which at
// least once allows.
package eventspull

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"example.com/acme/eventspull/internal/relay"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "acme/events-pull"

// Config is the row config.
type Config struct {
	// Every is the time between two looks of a subscriber at the outbox.
	Every time.Duration `json:"every" default:"200ms"`
	// Retain is how long the outbox keeps an event that no subscriber waits for.
	Retain time.Duration `json:"retain" default:"5m"`
}

const (
	// minRetain is longer than a subscriber takes to register again after a purge that
	// another process ran, which knew nothing of it.
	minRetain  = 30 * time.Second
	sweepEvery = time.Minute
)

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(driver.DriverKey), kernel.Need(tenants.MintKey), kernel.Need(launch.ModuleTableKey),
		kernel.Need(launch.DrainedKey), kernel.Need(kernel.LoggerKey)},
	Provides: []kernel.AnyKey{events.Key},
	Durable:  durable.Spec{DefinitionOwned: []durable.DefinitionOwned{{Key: events.Key, Namespace: events.Outbox}}},
	Validate: func(cfg *Config) error {
		if cfg.Every <= 0 || cfg.Retain < minRetain {
			return errors.New("events-pull: every must be positive, and retain at least 30s")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		r := &row{act: c, modules: launch.ModuleTableKey.Of(c), live: map[liveKey]*kernel.Context{},
			relay: &relay.Relay{Driver: driver.DriverKey.Of(c), Mint: tenants.MintKey.Of(c), Log: kernel.LoggerKey.Of(c).For(c), Every: cfg.Every}}
		if err := events.Key.ProvideFor(c, func(caller *kernel.Context) events.Events { return &view{r, caller} }); err != nil {
			return err
		}
		if err := launch.DrainedKey.Of(c).Register(c, events.Key, r.drained); err != nil {
			return err
		}
		c.When([]kernel.Dep{kernel.Need(durable.Key)}, func(w *kernel.Context) error {
			return durable.Key.Of(w).Declare(w, durable.KindEvents, r.reconcile)
		})
		c.Go("events-pull sweep", func(ctx context.Context) error { return r.sweep(ctx, cfg.Retain) })
		return nil
	},
})

// row is one activation.
type row struct {
	act     *kernel.Context
	modules launch.ModuleTable
	relay   *relay.Relay

	mu   sync.Mutex
	live map[liveKey]*kernel.Context // the fiber of each live subscriber
}

// subscription is what the outbox knows a subscriber by, apart from any tenant.
type subscription struct{ scope, topic string }

// liveKey is a live subscriber: a plugin of tenant scope has one in the tree of each tenant, which gets
// the events of that tenant alone. The tree is "" for a row of the process.
type liveKey struct {
	tree string
	subscription
}

// view is the events view of one consumer.
type view struct {
	r *row
	c *kernel.Context
}

// scope is that of the consumer's row: a plugin, or an artifact that instantiates one.
func (v *view) scope() (string, error) {
	entry, _ := kernel.EntryOf(v.c)
	origin, _ := loader.OriginScope.From(v.c)
	info, ok := v.r.modules.Lookup(entry, origin)
	if !ok || info.Scope == "" {
		return "", errors.New("events-pull: the module table names no scope for the caller")
	}
	return info.Scope, nil
}

func (v *view) EmitTx(tx sql.Tx, event events.Event) error {
	leave, ok := v.r.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	switch {
	case tx == nil:
		return fmt.Errorf("%w: EmitTx needs a transaction", events.ErrInvalidSpec)
	case events.CheckTopic(event.Topic) != nil:
		return events.ErrTopicRequired
	case tx.Tenant().Tenant() == "" && !sql.OfPlatform(tx):
		return events.ErrRule4
	}
	scope, err := v.scope()
	if err != nil {
		return err
	}
	drv := v.r.relay.Driver
	return drv.As(tx, func(ctx context.Context) error {
		_, err := drv.Pgx(tx).Exec(ctx, "SELECT events_outbox.emit($1, $2, $3)", scope, event.Topic, append([]byte{}, event.Payload...))
		return err
	})
}

func (v *view) Subscribe(c *kernel.Context, topic string, h events.Handler) error {
	leave, ok := v.r.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	switch {
	case events.CheckTopic(topic) != nil:
		return events.ErrTopicRequired
	case h == nil:
		return fmt.Errorf("%w: nil handler", events.ErrInvalidSpec)
	}
	scope, err := v.scope()
	if err != nil {
		return err
	}
	tree, _ := tenants.Scope.From(v.c)
	k := liveKey{tree.Tenant(), subscription{scope, topic}}
	// Before Subscribe returns, so that no sweep takes an event which this one waits for.
	if err := v.r.relay.Register(c.Std(), scope, topic); err != nil {
		return err
	}
	if err := c.Effect("events:"+topic, func() (kernel.Disposer, error) {
		v.r.mu.Lock()
		defer v.r.mu.Unlock()
		if v.r.live[k] != nil {
			return nil, fmt.Errorf("%w: %s to %s", events.ErrSubscribed, scope, topic)
		}
		v.r.live[k] = c
		return func(context.Context) error {
			v.r.mu.Lock()
			defer v.r.mu.Unlock()
			delete(v.r.live, k)
			return nil
		}, nil
	}); err != nil {
		return err
	}
	c.Go("events pull:"+topic, func(ctx context.Context) error { return v.r.relay.Pull(ctx, k.tree, scope, topic, h) })
	return nil
}

func (v *view) Drained(ctx context.Context) (bool, error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return false, kernel.ErrInactive
	}
	defer leave()
	return v.r.drained(ctx)
}

// drained takes no lease on the row: the launcher asks a last time from the disposer of the
// registration, when the row has quiesced (ADR-064 decision 30).
func (r *row) drained(ctx context.Context) (empty bool, err error) {
	drv := r.relay.Driver
	err = drv.Maintain(ctx, func(tx sql.Tx) error {
		return drv.Pgx(tx).QueryRow(ctx, "SELECT events_outbox.drained()").Scan(&empty)
	})
	return empty && err == nil, err
}

// reconcile purges the subscriptions and acknowledgements of a scope in the tenant of ctx.
// The scope stays registered for the topics that it has a live subscriber for. Each of those
// is held by a lease, so that none is purged as one that left, and for relay.Bound at most, so
// that no unload waits for a database that does not answer. A purge can be repeated.
func (r *row) reconcile(ctx context.Context, op durable.Operation, scope string) error {
	if op != durable.OpPurge {
		return nil // a namespace of events is rows alone
	}
	if h, _ := tenants.FromContext(ctx); h.Tenant() == "" {
		return events.ErrTenantRequired
	}
	ctx, cancel := context.WithTimeout(ctx, relay.Bound)
	defer cancel()
	topics := []string{} // not NULL
	r.mu.Lock()
	for k, c := range r.live {
		if k.scope != scope {
			continue
		}
		if leave, ok := c.Enter(); ok {
			defer leave()
			topics = append(topics, k.topic)
		}
	}
	r.mu.Unlock()
	return r.relay.Exec(ctx, "SELECT events_outbox.purge($1, $2)", scope, topics)
}

// sweep drops once a minute the events that are older than keep and that nobody waits for.
func (r *row) sweep(ctx context.Context, keep time.Duration) error {
	tick := time.NewTicker(sweepEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		if err := r.relay.Driver.Maintain(ctx, func(tx sql.Tx) error {
			_, err := r.relay.Driver.Pgx(tx).Exec(ctx, "SELECT events_outbox.sweep(make_interval(secs => $1))", keep.Seconds())
			return err
		}); err != nil && ctx.Err() == nil {
			r.relay.Log.Warn("the sweep of the outbox failed and runs again", "in", sweepEvery, "error", err)
		}
	}
}
