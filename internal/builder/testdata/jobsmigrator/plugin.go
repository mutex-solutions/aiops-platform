// SPDX-License-Identifier: Apache-2.0

// Package jobsline is acme/jobs-line, a provider of jobs that a site adds to a release. Its
// library makes the tables of its schema with a migrator of its own, which durable runs as
// the static migrator of the schema, and which grants the role that durable hands it the
// rights that the library needs (ADR-064 decision 27). The row registers itself in one of
// those tables under that role, so it is ACTIVE only with its schema and its rights.
//
// The jobs themselves are in memory, in internal/queue: what a site needs of a provider of
// jobs is held by the suite of the definition, and this module is about the schema.
package jobsline

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"example.com/acme/jobsline/internal/line"
	"example.com/acme/jobsline/internal/queue"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// Config is the row config, which has none.
type Config struct{}

// Plugin is the row. Each activation starts with an empty queue.
var Plugin = plugin.Define(spec(func() *queue.Store { return queue.Open(time.Now) }))

// On is the row over the queue s, which the suite shares between two processes.
func On(s *queue.Store) kernel.Plugin {
	return plugin.Define(spec(func() *queue.Store { return s }))
}

func spec(open func() *queue.Store) plugin.Spec[Config] {
	s := &durable.Schema{Version: line.Version, Line: line.Name, Migrator: migrate}
	for v := range line.Version {
		s.Migrations = append(s.Migrations, durable.Migration{Version: v + 1, Kind: durable.MigrationExpand})
	}
	return plugin.Spec[Config]{
		ID:       "acme/jobs-line",
		Inject:   []kernel.Dep{kernel.Need(driver.DriverKey), kernel.Need(launch.ModuleTableKey), kernel.Need(launch.DrainedKey)},
		Provides: []kernel.AnyKey{jobs.Key},
		Durable:  durable.Spec{Schema: s},
		Apply: func(c *kernel.Context, _ *Config) error {
			// The worker is of the process and of no tenant, so it is written on the pool of the row.
			pool, err := driver.DriverKey.Of(c).Pool(c.Std())
			if err != nil {
				return err
			}
			if err := pgx.BeginFunc(c.Std(), pool, func(tx pgx.Tx) error { return line.Register(c.Std(), tx) }); err != nil {
				return err
			}
			return queue.Provide(c, open())
		},
	}
}

// migrate is the static migrator of the schema.
func migrate(ctx context.Context, tx sql.Tx, step durable.MigrationStep) error {
	raw, ok := tx.(interface{ Pgx() pgx.Tx })
	if !ok || raw.Pgx() == nil {
		return errors.New("jobs-line: the migrator needs a transaction of PostgreSQL")
	}
	return line.Migrate(ctx, raw.Pgx(), step.Version, step.Role)
}
