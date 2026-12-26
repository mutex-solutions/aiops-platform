// SPDX-License-Identifier: Apache-2.0

// Package core is the provider behind plugins/events-outbox: core.go holds the row, its
// config and the purge, view.go what a consumer gets, relay.go the relay with its doorbell,
// which makes the subscriptions and enqueues the deliver jobs, and deliver.go the handler of
// those jobs.
package core

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ID is the plugin id.
const ID = "aiops/events-outbox"

// Config is the row config.
type Config struct {
	// Retain is how long the outbox keeps an event that no subscriber waits for. A new
	// subscriber starts at the oldest event that is left.
	Retain time.Duration `json:"retain" default:"5m"`
}

// minRetain is longer than any pause between two passes of a relay that reaches its
// database: a purge by another process can end the registration of a subscriber that is
// live here, and the next pass has to find the events that it then waits for.
const minRetain = 30 * time.Second

// Validate checks a config.
func Validate(cfg *Config) error {
	if cfg.Retain < minRetain {
		return errors.New("events-outbox: retain must be at least 30s")
	}
	return nil
}

// Durable is what the row declares: its one job kind and the namespace of the definition,
// which it refers to and does not own.
func Durable() sd.Spec {
	return sd.Spec{
		JobKinds:        []sd.JobKind{{Name: deliverKind, Class: sd.QueueDeliver}},
		DefinitionOwned: []sd.DefinitionOwned{{Key: events.Key, Namespace: events.Outbox}},
	}
}

type row struct {
	act     *kernel.Context
	cfg     Config
	log     *slog.Logger
	drv     driver.Driver
	modules launch.ModuleTable
	mint    tenants.Mint
	jobs    jobs.Jobs
	wake    chan struct{} // holds at most one request for a pass of the relay
	done    metrics.Instrument

	mu   sync.Mutex
	live map[liveKey]*subscriber // and what they hold
	last map[string]string       // by subscription, the job of the last attempt that ended here
	// By job, since when this process leaves it to one that has the subscriber.
	offers map[string]time.Time
}

// topicKey is what a subscription is keyed by beside its tenant.
type topicKey struct{ scope, topic string }

// liveKey is what a live subscriber is keyed by: a plugin of tenant scope has one in the tree of each
// tenant, which gets the events of that tenant alone. The tree is "" for a row of the process.
type liveKey struct {
	tree string
	topicKey
}

// Apply provides events. Every role emits and may subscribe; the deliver jobs run where the
// provider of jobs works them, on the worker role (03-c3-kernel.md section 9).
func Apply(c *kernel.Context, cfg *Config) error {
	r := &row{act: c, cfg: *cfg, log: kernel.LoggerKey.Of(c).For(c), drv: driver.DriverKey.Of(c), modules: launch.ModuleTableKey.Of(c),
		mint: tenants.MintKey.Of(c), jobs: jobs.Key.Of(c), wake: make(chan struct{}, 1), live: map[liveKey]*subscriber{}, last: map[string]string{}, offers: map[string]time.Time{},
		done: metrics.For(c).Counter("aiops_events_deliver_total", "The deliveries of an event to a subscriber.", "outcome")}
	if err := events.Key.ProvideFor(c, func(caller *kernel.Context) events.Events { return &view{r, caller} }); err != nil {
		return err
	}
	if err := launch.DrainedKey.Of(c).Register(c, events.Key, r.drained); err != nil {
		return err
	}
	if err := r.jobs.Handle(c, deliverKind, r.deliver); err != nil {
		return err
	}
	c.When([]kernel.Dep{kernel.Need(sd.Key)}, func(w *kernel.Context) error {
		return sd.Key.Of(w).Declare(w, sd.KindEvents, r.reconcile)
	})
	c.Go("events-outbox relay", r.relay)
	c.Go("events-outbox doorbell", r.doorbell)
	return nil
}

// drained asks the outbox for every tenant and subscriber. It takes no lease on the row,
// since the launcher asks a last time from the disposer of the registration, when the row
// has quiesced (ADR-064 decisions 29 and 30).
func (r *row) drained(ctx context.Context) (empty bool, err error) {
	err = r.drv.Maintain(ctx, func(tx sql.Tx) error {
		return r.drv.Pgx(tx).QueryRow(ctx, "SELECT events_outbox.drained()").Scan(&empty)
	})
	return empty && err == nil, err
}

// reconcile is the reconciler of the acknowledgements: a namespace of theirs is rows alone,
// so there is nothing to create. A purge drops the subscriptions of a scope in the tenant
// of ctx, and leaves the scope registered for the topics that it has a live subscriber for,
// each held by a lease until that is done. One that unloads meanwhile ends the purge, which
// can be repeated. The jobs of those subscriptions find no row.
func (r *row) reconcile(ctx context.Context, op sd.Operation, scope string) error {
	if op != sd.OpPurge {
		return nil
	}
	if h, ok := tenants.FromContext(ctx); !ok || h.Tenant() == "" {
		return events.ErrTenantRequired
	}
	return r.holding(ctx, func(k topicKey) bool { return k.scope == scope }, func(ctx context.Context, live []topicKey) error {
		_, topics := split(live)
		return r.drv.InTx(ctx, func(tx sql.Tx) error {
			_, err := r.drv.Pgx(tx).Exec(ctx, "SELECT events_outbox.purge($1, $2)", scope, topics)
			return err
		})
	})
}
