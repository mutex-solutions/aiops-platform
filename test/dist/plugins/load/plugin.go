// SPDX-License-Identifier: Apache-2.0

// Package load is the test-only load row of the exit and of the restart suite (ADR-064
// decisions 12, 30, 40 and 42). It consumes every infrastructure key. One operation writes a
// row of its own, emits an event, enqueues a job and sets a kv entry in one transaction,
// each named by the id of the operation; then it puts and gets an object, takes and gives
// back a lease of limiter, reads a secret and writes a metric; one of ten also asks kek and
// tenantMint. The handlers of its job and of its event write one result each.
// aiops-test/load-driver runs the operations through testLoad, or the row runs them by itself,
// one after the other, at a rate of its config.
//
// The volatile field pause is the switch of the swap procedure: it stops what the row writes
// to a key, or its event handler, while the row and its other writes go on.
//
// This file holds the row; the work is in internal/core.
package load

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	load "github.com/mutex-solutions/aiops-platform/test/dist/def/load/v0"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/load/internal/core"
)

// ID is the plugin id.
const ID = "aiops-test/load"

// Config is the row config.
type Config struct {
	// Rate is how many operations the row starts by itself in a second, 0 for none. One that
	// takes longer than its turn delays the next.
	Rate int `json:"rate" default:"20"`
	// TTL is that of the kv entries.
	TTL time.Duration `json:"ttl" default:"1m"`
	// Pause names the keys that no operation writes to, events, jobs and kv, and "consume"
	// to have the event handler refuse.
	Pause plugin.Volatile[[]string]
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   core.Inject(),
	Provides: []kernel.AnyKey{load.Key},
	Durable:  core.Durable(),
	Validate: func(cfg *Config) error {
		if cfg.Rate < 0 || cfg.Rate > 1000 || cfg.TTL <= 0 {
			return errors.New("load: rate must be from 0 to 1000, and ttl positive")
		}
		known := append(core.Targets(), core.Consume)
		for _, k := range cfg.Pause.Get() {
			if !slices.Contains(known, k) {
				return fmt.Errorf("load: pause names %q, which is none of %q", k, known)
			}
		}
		return nil
	},
	Apply: apply,
})

func apply(c *kernel.Context, cfg *Config) error {
	w, err := core.Mount(c, cfg.TTL, cfg.Pause.Get)
	if err != nil {
		return err
	}
	if err := load.Key.Provide(c, load.Work(w)); err != nil || cfg.Rate == 0 {
		return err
	}
	log := kernel.LoggerKey.Of(c).For(c)
	c.Go("load", func(ctx context.Context) error {
		begun := time.Now().UnixNano()
		tick := time.NewTicker(time.Second / time.Duration(cfg.Rate))
		defer tick.Stop()
		prepared := false
		for n := 0; ; n++ {
			select {
			case <-ctx.Done():
				return nil
			case <-tick.C:
			}
			if !prepared {
				if err := w.Prepare(ctx); err != nil {
					log.Warn("the load is not prepared", "error", err)
					continue
				}
				prepared = true
			}
			// The ids of a later activation come after those of this one.
			id := fmt.Sprintf("%019d-%08d", begun, n)
			if err := w.Do(ctx, id); err != nil && ctx.Err() == nil {
				log.Warn("an operation of the load failed", "id", id, "error", err)
			}
		}
	})
	return nil
}
