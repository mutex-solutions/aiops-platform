// SPDX-License-Identifier: Apache-2.0

// Package eventssubscriber is the test-only subscriber of the exit (ADR-064 decisions 12
// and 42). It writes one row for each delivery that it takes: the id, the seq, the topic and
// the payload of the event, under the tenant of the handle that came with it. While its
// volatile field paused is set, its handler returns an error and writes nothing, so the
// backlog of its subscription grows.
package eventssubscriber

import (
	"context"
	"errors"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/events-subscriber"

// Config is the row config.
type Config struct {
	Topic  string `json:"topic" default:"load"`
	Paused plugin.Volatile[bool]
}

type delivery struct {
	EventID string `sql:"event_id"`
	Seq     int64  `sql:"seq"`
	Topic   string `sql:"topic"`
	Payload []byte `sql:"payload"`
}

const schema = `CREATE TABLE deliveries ( -- one row for each, so an event may have more
	tenant_id text NOT NULL,
	event_id text NOT NULL,
	seq bigint NOT NULL,
	topic text NOT NULL,
	payload bytea NOT NULL,
	delivered_at timestamptz NOT NULL DEFAULT clock_timestamp()
);`

var putDelivery = sql.Insert[delivery, delivery]("put_delivery", "deliveries")

var errPaused = errors.New("events-subscriber: paused")

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(events.Key), kernel.Need(sql.Key)},
	Durable: durable.Spec{Schema: &durable.Schema{
		Version:    1,
		Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
		Catalog:    sql.Catalog{Operations: []sql.OperationDecl{putDelivery}},
	}},
	Validate: func(cfg *Config) error {
		if cfg.Topic == "" {
			return errors.New("events-subscriber: topic is required")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		db := sql.Key.Of(c)
		return events.Key.Of(c).Subscribe(c, cfg.Topic, func(ctx context.Context, e events.Event) error {
			if cfg.Paused.Get() {
				return errPaused
			}
			return db.InTx(ctx, func(tx sql.Tx) error {
				_, err := sql.Exec(ctx, tx, putDelivery, delivery{e.ID, e.Seq, e.Topic, e.Payload})
				return err
			})
		})
	},
})
