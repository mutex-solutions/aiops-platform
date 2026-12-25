// SPDX-License-Identifier: Apache-2.0

// Package core is the provider behind plugins/audit-chain: core.go holds the row and its config,
// view.go what a consumer gets, chain.go the seal and the export, and routes.go the route.
package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ID is the plugin id.
const ID = "aiops/audit-chain"

// sealKind is the one job kind of the row, of the class reconcile (03-c3-kernel.md section 8.2).
const sealKind = "seal"

// Config is the row config.
type Config struct {
	// SealEvery is how long an event of a chain may stay unsealed, but for the wait for a
	// worker: until it is sealed nothing shows a change of it.
	SealEvery time.Duration `json:"sealEvery" default:"1m"`
}

// Validate checks a config.
func Validate(cfg *Config) error {
	if cfg.SealEvery < time.Second {
		return errors.New("audit-chain: sealEvery must be at least 1s")
	}
	return nil
}

// Durable is what the row declares: its one job kind and the namespace of the definition,
// which it refers to and does not own.
func Durable() sd.Spec {
	return sd.Spec{
		JobKinds:        []sd.JobKind{{Name: sealKind, Class: sd.QueueReconcile}},
		DefinitionOwned: []sd.DefinitionOwned{{Key: audit.Key, Namespace: audit.Chains}},
	}
}

type row struct {
	act       *kernel.Context
	id        string // of the row
	sealEvery time.Duration
	drv       driver.Driver
	jobs      jobs.Jobs
	clock     clock.Clock
	modules   launch.ModuleTable
	log       *slog.Logger
	took      metrics.Instrument
}

// Apply provides audit. Every role appends; the seals run where the provider of jobs works them, on
// the worker role (03-c3-kernel.md section 9).
func Apply(c *kernel.Context, cfg *Config) error {
	r := &row{act: c, sealEvery: cfg.SealEvery, drv: driver.DriverKey.Of(c), jobs: jobs.Key.Of(c), clock: clock.Key.Of(c), modules: launch.ModuleTableKey.Of(c), log: kernel.LoggerKey.Of(c).For(c),
		took: metrics.For(c).Histogram("aiops_audit_seal_seconds", "The time of the seal of a chain, one at rest included.", nil, "outcome")}
	r.id, _ = composition.RowOf(c)
	if err := r.jobs.Handle(c, sealKind, func(ctx context.Context, _ jobs.Job) error { return r.seal(ctx) }); err != nil {
		return err
	}
	r.serve(c)
	return audit.Key.ProvideFor(c, func(caller *kernel.Context) audit.Audit { return &view{r, caller} })
}

func (r *row) enter() (leave func(), err error) {
	leave, ok := r.act.Enter()
	if !ok {
		return nil, fmt.Errorf("audit-chain after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}
