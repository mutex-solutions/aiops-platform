// SPDX-License-Identifier: Apache-2.0

// Package createlistener is the test-distribution listener of tenant/create and consumer of
// tenantLifecycle. Its step is one row for the tenant, which counts how often the step was
// asked for, so a test sees from outside that the saga asked once, or that it asked again and
// the step is one all the same (ADR-065 decision 11).
package createlistener

import (
	"context"
	"errors"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenantlifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, of the reserved owner: tenant/create is of the signed class, which
// gate check 7 closes to a plugin of the test distribution under any other.
const ID = "aiops/example-create-listener"

// Config is the row config.
type Config struct {
	// Stay keeps the step from ending once its row is written: a test kills the process then.
	Stay bool `json:"stay"`
}

type made struct {
	Name  string `sql:"name"`
	Calls int32  `sql:"calls"`
}

type name struct {
	Name string `sql:"name"`
}

const (
	schema = `CREATE TABLE made (
	tenant_id text NOT NULL,
	name text NOT NULL,
	calls int NOT NULL,
	PRIMARY KEY (tenant_id, name)
);`
	step = "step" // the name of the one row of a tenant
)

var (
	get  = sql.Get[name, made]("get", "made", []string{"name"})
	put  = sql.Upsert[made, made]("put", "made", []string{"name"})
	drop = sql.Delete[name, name]("drop", "made", []string{"name"})
)

// Plugin is the test listener.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(tenantlifecycle.Key)},
	Hooks:  []kernel.HookUse{tenantlifecycle.Create.Use(kernel.DefaultStage)},
	Durable: durable.Spec{Schema: &durable.Schema{
		Version:    1,
		Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
		Catalog:    sql.Catalog{Operations: []sql.OperationDecl{get, put, drop}},
	}},
	Apply: func(c *kernel.Context, cfg *Config) error {
		db := sql.Key.Of(c)
		tenantlifecycle.Listen(c, tenantlifecycle.Create, func(ctx context.Context, s tenantlifecycle.Step) error {
			err := db.InTx(ctx, func(tx sql.Tx) error {
				if s.Undo {
					_, err := sql.Exec(ctx, tx, drop, name{step})
					return none(err)
				}
				row, err := sql.Exec(ctx, tx, get, name{step})
				if none(err) != nil {
					return err
				}
				_, err = sql.Exec(ctx, tx, put, made{step, row.Calls + 1})
				return err
			})
			if err == nil && cfg.Stay && !s.Undo {
				<-ctx.Done()
				return ctx.Err()
			}
			return err
		})
		return nil
	},
})

// none is err, and nil for a row that is not there.
func none(err error) error {
	if errors.Is(err, sql.ErrNotFound) {
		return nil
	}
	return err
}
