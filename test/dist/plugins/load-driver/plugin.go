// SPDX-License-Identifier: Apache-2.0

// Package loaddriver is the test-only row that restarts one infrastructure provider after
// the other under load and measures it (ADR-064 decision 40). It needs no infrastructure
// key, so it is in the restart closure of no provider: the schedule of the operations, their
// ledger and the accounting go on while the provider and its consumers are away. It reaches
// aiops-test/load, which consumes those keys, through testLoad in a child of its own.
//
// A harness writes a command into <home>/run/load.json and reads <home>/run/load.jsonl; both
// are in internal/run.
package loaddriver

import (
	"context"
	"errors"

	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	load "github.com/mutex-solutions/aiops-platform/test/dist/def/load/v0"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/load-driver/internal/run"
)

// ID is the plugin id.
const ID = "aiops-test/load-driver"

// Providers lists the ids of the rows that the restart suite restarts, each infrastructure
// provider of the profile self-host-full-shape (ADR-064 decision 40).
func Providers() []string {
	return []string{"sql-postgres", "sql-platform", "durable", "kv-postgres", "jobs-queue", "events-outbox", "secrets", "kek-local-file",
		"limiter", "blob-s3", "http-server", "telemetry", "tenant-handle"}
}

// The files and their forms, for a harness.
const (
	Control = run.Control
	Report  = run.Report
)

type (
	Command = run.Command
	Line    = run.Line
)

// The faults that a command may plant.
const (
	DropAck     = run.DropAck
	LeakConn    = run.LeakConn
	SlowDispose = run.SlowDispose
	StopLater   = run.StopLater
)

// Config is the row config, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(launch.CmdlineKey), kernel.Need(launch.ReadyKey), kernel.Need(loader.Key), kernel.Need(composition.Key),
		kernel.Need(kernel.LoggerKey), kernel.Want(load.Key)},
	Hooks: []kernel.HookUse{kernel.InternalStatus.Use(kernel.DefaultStage)},
	Apply: func(c *kernel.Context, _ *Config) error {
		home, ok := launch.CmdlineKey.Of(c).Flag("home")
		if !ok {
			return errors.New("load-driver: no --home")
		}
		d := &run.Driver{C: c, Dir: runfile.Dir(home), Log: kernel.LoggerKey.Of(c).For(c), Load: loader.Key.Of(c), Rows: composition.Key.Of(c),
			Ready: launch.ReadyKey.Of(c)}
		kernel.InternalStatus.On(c, kernel.DefaultStage, func(_ context.Context, e kernel.LedgerEvent) (any, error) {
			d.Observe(e)
			return nil, nil
		})
		c.When([]kernel.Dep{kernel.Need(load.Key)}, func(w *kernel.Context) error {
			w.Defer("testLoad", func(context.Context) error { d.SetWork(nil); return nil })
			d.SetWork(load.Key.Of(w))
			return nil
		})
		c.Go("load-driver", d.Watch)
		return nil
	},
})
