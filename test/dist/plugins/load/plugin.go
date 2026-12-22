// SPDX-License-Identifier: Apache-2.0

// Package load is the test-only load row of the exit (ADR-064 decisions 12, 30, 40 and 42).
// At a rate it runs one operation after the other under the default tenant: in one
// transaction it writes a row of its own, emits an event, enqueues a job and sets a kv
// entry, each named by the id of the operation. The handler of its job writes that the job
// ran. The volatile field pause is the switch of the swap procedure: it stops what the row
// writes to a key, while the row and its other writes go on.
package load

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, Topic the topic of its events and Kind the kind of its jobs.
const (
	ID    = "aiops-test/load"
	Topic = "load"
	Kind  = "work"
)

// targets are the keys that the row writes to, and that pause may name.
func targets() []string { return []string{events.Key.Name(), jobs.Key.Name(), kv.Key.Name()} }

// Config is the row config.
type Config struct {
	// Rate is how many operations start in a second. One that takes longer than its turn
	// delays the next.
	Rate int `json:"rate" default:"20"`
	// TTL is that of the kv entries.
	TTL time.Duration `json:"ttl" default:"1m"`
	// Pause names the keys that no operation writes to.
	Pause plugin.Volatile[[]string]
}

type operation struct {
	ID    string `sql:"id"`
	Wrote string `sql:"wrote"` // the keys that it wrote to, with a comma between them
}

type run struct {
	ID string `sql:"id"`
}

const schema = `CREATE TABLE operations (
	tenant_id text NOT NULL,
	id text NOT NULL, -- in the order of the commits
	wrote text NOT NULL,
	PRIMARY KEY (tenant_id, id)
);
CREATE TABLE runs ( -- of the jobs, one row for each attempt that wrote it
	tenant_id text NOT NULL,
	id text NOT NULL, -- of the operation
	ran_at timestamptz NOT NULL DEFAULT clock_timestamp()
);`

var (
	putOperation = sql.Insert[operation, operation]("put_operation", "operations")
	putRun       = sql.Insert[run, run]("put_run", "runs")
)

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(events.Key), kernel.Need(jobs.Key), kernel.Need(kv.Key),
		kernel.Need(tenants.Key), kernel.Need(kernel.LoggerKey)},
	Durable: durable.Spec{
		KV:       true,
		JobKinds: []durable.JobKind{{Name: Kind, Class: durable.QueueIngest}},
		Schema: &durable.Schema{
			Version:    1,
			Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
			Catalog:    sql.Catalog{Operations: []sql.OperationDecl{putOperation, putRun}},
		},
	},
	Validate: func(cfg *Config) error {
		if cfg.Rate < 1 || cfg.Rate > 1000 || cfg.TTL <= 0 {
			return errors.New("load: rate must be from 1 to 1000, and ttl positive")
		}
		for _, k := range cfg.Pause.Get() {
			if !slices.Contains(targets(), k) {
				return fmt.Errorf("load: pause names %q, which is none of %q", k, targets())
			}
		}
		return nil
	},
	Apply: apply,
})

func apply(c *kernel.Context, cfg *Config) error {
	h, err := tenants.Key.Of(c).Mint("default")
	if err != nil {
		return err
	}
	db, out, queue, store := sql.Key.Of(c), events.Key.Of(c), jobs.Key.Of(c), kv.Key.Of(c)
	log := kernel.LoggerKey.Of(c).For(c)
	if err := queue.Handle(c, Kind, func(ctx context.Context, j jobs.Job) error {
		return db.InTx(ctx, func(tx sql.Tx) error {
			_, err := sql.Exec(ctx, tx, putRun, run{string(j.Payload)})
			return err
		})
	}); err != nil {
		return err
	}
	write := map[string]func(sql.Tx, string) error{
		events.Key.Name(): func(tx sql.Tx, id string) error {
			return out.EmitTx(tx, events.Event{Topic: Topic, Payload: []byte(id)})
		},
		jobs.Key.Name(): func(tx sql.Tx, id string) error {
			_, err := queue.EnqueueTx(tx, jobs.Job{Kind: Kind, Payload: []byte(id), Unique: id})
			return err
		},
		kv.Key.Name(): func(tx sql.Tx, id string) error { return store.SetTx(tx, id, []byte(id), cfg.TTL) },
	}
	do := func(ctx context.Context, id string) error {
		paused := cfg.Pause.Get()
		keys := slices.DeleteFunc(targets(), func(k string) bool { return slices.Contains(paused, k) })
		return db.InTx(ctx, func(tx sql.Tx) error {
			if _, err := sql.Exec(ctx, tx, putOperation, operation{id, strings.Join(keys, ",")}); err != nil {
				return err
			}
			for _, k := range keys {
				if err := write[k](tx, id); err != nil {
					return fmt.Errorf("%s: %w", k, err)
				}
			}
			return nil
		})
	}
	c.Go("load", func(std context.Context) error {
		ctx, begun := tenants.With(std, h), time.Now().UnixNano()
		tick := time.NewTicker(time.Second / time.Duration(cfg.Rate))
		defer tick.Stop()
		for n := 0; ; n++ {
			select {
			case <-std.Done():
				return nil
			case <-tick.C:
			}
			// The ids of a later activation come after those of this one.
			id := fmt.Sprintf("%019d-%08d", begun, n)
			if err := do(ctx, id); err != nil && std.Err() == nil {
				log.Warn("an operation of the load failed", "id", id, "error", err)
			}
		}
	})
	return nil
}
