// SPDX-License-Identifier: Apache-2.0

// Package sqlprobe is the toy consumer of sql of the test distribution (ADR-064 decision
// 8). It owns a schema, so it is PENDING until that is applied, and while it is ACTIVE it
// counts the rows of its table again and again and writes what came of the calls to
// <home>/run/<report>, by which a test sees a kernel-db outage from the side of a
// consumer. The calls are of the tenant default, whose handle it mints. No shipped profile
// mounts it.
package sqlprobe

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/sql-probe"

// Report is the content of the report: the calls that the database answered and those that failed
// in this activation, and the error of the last one, empty when it was answered.
type Report struct {
	Answered int    `json:"answered"`
	Failed   int    `json:"failed"`
	Error    string `json:"error"`
}

const (
	pause = 20 * time.Millisecond // between two calls
	bound = 2 * time.Second       // of one call
)

var countProbes = sql.Count[struct{}]("count_probes", "probes", nil)

// Schema is what the durable leader applies for the row on a site.
var Schema = sd.Schema{
	Version:    1,
	Migrations: []sd.Migration{{Version: 1, Kind: sd.MigrationExpand, SQL: "create table probes (tenant_id text not null, id text not null, primary key (tenant_id, id));"}},
	Catalog:    sql.Catalog{Operations: []sql.OperationDecl{countProbes}},
}

// Config is the config of the row.
type Config struct {
	// Report is the name of the file in <home>/run, one for each row of the plugin.
	Report string `default:"sql-probe.json"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:      ID,
	Inject:  []kernel.Dep{kernel.Need(sql.Key), kernel.Need(launch.CmdlineKey), kernel.Need(tenants.MintKey)},
	Durable: sd.Spec{Schema: &Schema},
	Apply: func(c *kernel.Context, cfg *Config) error {
		db := sql.Key.Of(c)
		home, ok := launch.CmdlineKey.Of(c).Flag("home")
		if !ok { // the cycle test
			return nil
		}
		h, err := tenants.MintKey.Of(c).Mint("default")
		if err != nil {
			return err
		}
		c.Go("sql-probe", func(ctx context.Context) error {
			ctx = tenants.With(ctx, h)
			tick := time.NewTicker(pause)
			defer tick.Stop()
			var r Report
			for {
				err := count(ctx, db)
				if ctx.Err() != nil {
					return nil
				}
				if r.Error = ""; err == nil {
					r.Answered++
				} else {
					r.Failed++
					r.Error = err.Error()
				}
				b, err := json.Marshal(r)
				if err := errors.Join(err, runfile.Write(runfile.Dir(home), cfg.Report, b)); err != nil {
					return err
				}
				select {
				case <-tick.C:
				case <-ctx.Done():
					return nil
				}
			}
		})
		return nil
	},
})

// count makes one call: a transaction with one operation, under the tenant of ctx.
func count(ctx context.Context, db sql.DB) error {
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	return db.InTx(ctx, func(tx sql.Tx) error {
		_, err := sql.Exec(ctx, tx, countProbes, struct{}{})
		return err
	})
}
