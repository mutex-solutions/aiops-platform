// SPDX-License-Identifier: Apache-2.0

// Package durabletoy is a test-only stateful row: it owns a schema and a kv prefix, and
// writes and reads one entry of the default tenant through its catalog. It consumes sql
// alone, so it runs on a role with no durable row, and it is PENDING until a leader has
// applied its schema (ADR-064 decisions 8, 9 and 28).
package durabletoy

import (
	"errors"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/durable-toy"

// Config is the row config, which has none.
type Config struct{}

type entry struct {
	ID string `sql:"id"`
}

var (
	putEntry = sql.Insert[entry, entry]("put_entry", "toy_durable")
	getEntry = sql.Get[entry, entry]("get_entry", "toy_durable", []string{"id"})
)

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(tenants.Key)},
	Durable: sd.Spec{
		KV: true,
		Schema: &sd.Schema{
			Version:    1,
			Migrations: []sd.Migration{{Version: 1, Kind: sd.MigrationExpand, SQL: "create table toy_durable (tenant_id text not null, id text not null, primary key (tenant_id, id));"}},
			Catalog:    sql.Catalog{Operations: []sql.OperationDecl{putEntry, getEntry}},
		},
	},
	Apply: func(c *kernel.Context, _ *Config) error {
		h, err := tenants.Key.Of(c).Mint("default")
		if err != nil {
			return err
		}
		ctx, want := tenants.With(c.Std(), h), entry{ID: "toy"}
		err = sql.Key.Of(c).InTx(ctx, func(tx sql.Tx) error {
			got, err := sql.Exec(ctx, tx, getEntry, want)
			if errors.Is(err, sql.ErrNotFound) { // the first activation on this database
				if _, err := sql.Exec(ctx, tx, putEntry, want); err != nil {
					return err
				}
				got, err = sql.Exec(ctx, tx, getEntry, want)
			}
			if err == nil && got != want {
				err = errors.New("durable-toy: read another entry than it wrote")
			}
			return err
		})
		if errors.Is(err, sql.ErrNoExecutor) { // the in-memory fake of sql, in the cycle test
			return nil
		}
		return err
	},
})
