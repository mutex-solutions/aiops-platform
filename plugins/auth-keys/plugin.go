// SPDX-License-Identifier: Apache-2.0

// Package authkeys is the row auth-keys of aiops-stack, on the worker role: the life of the keys
// that sign the tokens of a cell, one of the edge and one of the administrators
// (04-c3-agent-fleet-gateway.md section 3.2 keys; ADR-068 decisions 10 to 12). auth keeps the keys
// and gateway renders them; this row says when. A key that is due is made and rendered into the
// gateway, and only once every ready replica serves it is it published, from when on it signs after
// a margin. So no token is ever signed with a key that a replica lacks, and where a render does not
// land the key before it goes on.
//
// Each step reads where the keys are and does what is next, so a step that was cut off, or one that
// runs twice, does no harm, and the row stores nothing.
package authkeys

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	gateway "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/auth-keys"

// kind is the one job of the row, a step of the rotation, and the id of its schedule.
const kind = "rotate"

// soon is how many steps the row makes in its first minute while a key waits for the gateway.
const soon = 12

// Config is the row config.
type Config struct {
	// Every is how long a key is the newest one: 30 days.
	Every time.Duration `json:"every" default:"720h"`
	// Margin is how long after its publication a key signs first. A connection of a listener that
	// was replaced may check a token against the keys before it for so long (ADR-068 decision 12).
	Margin time.Duration `json:"margin" default:"5m"`
	// Drop names the keys, by their kid, that are compromised. Each is dropped as soon as the row
	// runs with it, and every token that it signed ends with the next render; a new key takes its
	// place. An id stays in the list with no effect once its key is gone.
	Drop []string `json:"drop"`
}

func validate(cfg *Config) error {
	switch {
	case cfg.Margin < tokens.MinMargin:
		return fmt.Errorf("margin is %s, and a connection of the gateway may live for %s", cfg.Margin, tokens.MinMargin)
	case cfg.Every < cfg.Margin:
		return fmt.Errorf("every is %s, shorter than the margin of %s: a key would be replaced before it signs", cfg.Every, cfg.Margin)
	case slices.Contains(cfg.Drop, ""):
		return errors.New("drop holds an empty id")
	}
	return nil
}

// Plugin is the row. It takes platformSql, on which it runs nothing, because the keys are of the
// cell, and a schedule with no tenant is for a consumer of that key alone (jobs.ErrRule4).
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(tokens.Key), kernel.Need(gateway.Key), kernel.Need(jobs.Key), kernel.Need(sql.PlatformKey), kernel.Need(clock.Key),
		kernel.Need(kernel.LoggerKey)},
	Durable:  durable.Spec{JobKinds: []durable.JobKind{{Name: kind, Class: durable.QueueReconcile}}},
	Validate: validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		// The first step asks for a render whatever it finds: the one before a restart may have
		// dropped a key and not have come to ask for the render without it.
		r := &row{cfg: *cfg, keys: tokens.Key.Of(c).Keys(), gateway: gateway.Key.Of(c), clock: clock.Key.Of(c), log: kernel.LoggerKey.Of(c).For(c), owed: true}
		if err := errors.Join(jobs.Key.Of(c).Handle(c, kind, func(ctx context.Context, _ jobs.Job) error { _, err := r.step(ctx); return err }),
			jobs.Key.Of(c).Schedule(c, context.Background(), jobs.Schedule{ID: kind, Kind: kind, Cron: "* * * * *"})); err != nil {
			return err
		}
		// A site with no key, and a key that is compromised, do not wait for the minute.
		c.Go("first steps", func(ctx context.Context) error {
			for range soon {
				waits, err := r.step(ctx)
				if err == nil && !waits || ctx.Err() != nil {
					return nil
				}
				if err != nil {
					r.log.WarnContext(ctx, "the signing keys wait", "error", err)
				}
				select {
				case <-time.After(time.Minute / soon):
				case <-ctx.Done():
				}
			}
			return nil
		})
		return nil
	},
})

type row struct {
	cfg     Config
	keys    tokens.Keys
	gateway gateway.Gateway
	clock   clock.Clock
	log     *slog.Logger

	mu   sync.Mutex // one step at a time in this process
	owed bool       // a render that was not asked for yet
}

// step does what is next for the keys, which are of the cell and of no tenant. waits is true where a
// key is not published yet.
func (r *row) step(ctx context.Context) (waits bool, err error) {
	ctx = tenants.With(ctx, tenants.Handle{})
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, kid := range r.cfg.Drop {
		switch err := r.keys.Drop(ctx, kid); {
		case err == nil:
			r.owed = true
			r.log.WarnContext(ctx, "a compromised signing key is dropped, and every token that it signed ends with the next render of the gateway", "kid", kid)
		case !errors.Is(err, tokens.ErrNotFound):
			return false, err
		case r.owed: // the first step says it, once: an id with a slip in it ends nothing
			r.log.InfoContext(ctx, "drop names a signing key that is gone, or that was never there", "kid", kid)
		}
	}
	gone, err := r.keys.Retire(ctx)
	if err != nil {
		return false, err
	}
	r.owed = r.owed || len(gone) > 0
	held, err := r.keys.List(ctx)
	if err != nil {
		return false, err
	}
	var next []string // the keys that are not published
	for _, p := range []tokens.Purpose{tokens.Edge, tokens.Admins} {
		if !r.due(held, p) {
			continue
		}
		kid, err := r.keys.Next(ctx, p) // the one that waits, or a new one
		if err != nil {
			return false, err
		}
		if _, there, err := r.gateway.Version(ctx, kid); err != nil {
			return false, err
		} else if !there {
			r.owed = true
		}
		next = append(next, kid)
	}
	if r.owed {
		if err := r.gateway.Render(ctx); err != nil {
			return false, err
		}
		r.owed = false
	}
	var errs []error
	for _, kid := range next {
		done, err := r.publish(ctx, kid)
		waits, errs = waits || !done, append(errs, err)
	}
	return waits, errors.Join(errs...)
}

// due reports whether the purpose has a key that waits for its publication, or needs a new one: the
// newest published key is as old as Every, or there is none. One that was published by a clock which ran
// ahead does not count, since it signs only once that time comes round.
func (r *row) due(held []tokens.SigningKey, p tokens.Purpose) bool {
	fresh, ahead := false, ""
	for _, k := range held {
		if k.Purpose != p {
			continue
		}
		if k.Published.IsZero() {
			return true
		}
		age := r.clock.Now().Sub(k.Published)
		if age < -tokens.Skew {
			ahead = k.Kid
		}
		fresh = fresh || age >= -tokens.Skew && age < r.cfg.Every
	}
	if !fresh && ahead != "" {
		r.log.Warn("a signing key was published at a time that is still to come, so the clock ran ahead then, and another key takes its place", "kid", ahead)
	}
	return !fresh
}

// publish publishes the key where every ready replica of the gateway serves a render with it. Where
// none was made, or it did not land, the key waits, and the one before it signs on: the row
// gateway-renderer says in its log what holds a render up.
func (r *row) publish(ctx context.Context, kid string) (done bool, err error) {
	if err := r.keys.Rendered(ctx, kid); err != nil {
		return false, err
	}
	version, made, err := r.gateway.Version(ctx, kid)
	if err != nil || !made {
		return false, err
	}
	if served, err := r.gateway.Published(ctx, version); err != nil || !served {
		return false, err
	}
	if err := r.keys.Publish(ctx, kid, r.cfg.Margin); err != nil {
		return false, err
	}
	r.log.InfoContext(ctx, "a signing key is published", "kid", kid, "signs in", r.cfg.Margin)
	return true, nil
}
