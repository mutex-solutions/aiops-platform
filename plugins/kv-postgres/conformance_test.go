// SPDX-License-Identifier: Apache-2.0

package kvpostgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	kvpostgres "github.com/mutex-solutions/aiops-platform/plugins/kv-postgres"
	"github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/conformance"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The suite runs on the row itself, over its schema on PostgreSQL and with the fakes of the
// other definitions around it. With no AIOPS_TEST_DSN it fails, naming the variable: a pass
// on anything else would attest a provider that never ran. TestKVPostgresSuiteOnDSN of
// cmd/aiopsctl/smokeboot runs the same suite beside the real rows of sql and durable.
func TestConformance(t *testing.T) { conformance.Run(t, MountKv) }

// MountKv is the mount that step 5 of plugin check looks up by its name.
func MountKv(t *testing.T, sweepEvery time.Duration) *conformance.Env {
	db := sqlfake.New(t)
	provision := func(name string, maintenance bool, ms []driver.Migration) {
		t.Helper()
		digest, err := conformance.Catalog.Digest()
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: name, Maintenance: maintenance,
			Migrations: ms, Catalog: conformance.Catalog, CatalogDigest: digest}); err != nil {
			t.Fatal(err)
		}
	}
	module, err := plugin.DurableModule(kvpostgres.Plugin)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := driver.ParseMigrations(module.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	provision("outside", false, []driver.Migration{{Version: 1, Mark: driver.Expand, SQL: conformance.TableSQL}})
	// The fake of sql serves one schema, so the table of the callers stands beside entries.
	provision("kv_postgres", true, append(ms, driver.Migration{Version: len(ms) + 1, Mark: driver.Expand, SQL: conformance.TableSQL}))

	lf, lp := launchfake.New()
	root := kerneltest.New(t)
	site := conformance.NewSite(t, root)
	lf.TableFn = site.Table(kvpostgres.ID)
	kerneltest.Mount(root, lp, db.Plugin, site.Durable())

	cfg := map[string]any{}
	if sweepEvery != 0 {
		cfg["sweepEvery"] = sweepEvery.String()
	}
	p := site.Provider(t, lf, kvpostgres.Plugin, cfg)
	drv := driver.DriverKey.Of(p.Context)
	return &conformance.Env{Provider: p, Consumer: site.SQLConsumer, Purge: site.Purge, Advance: time.Sleep,
		CallerRows: func(ctx context.Context) (n int, err error) {
			err = drv.InTx(ctx, func(tx sql.Tx) error {
				return drv.Pgx(tx).QueryRow(ctx, "SELECT count(*) FROM entries").Scan(&n)
			})
			return n, err
		},
		ReadOutside: func(ctx context.Context) error {
			return drv.Maintain(ctx, func(tx sql.Tx) error {
				_, err := drv.Pgx(tx).Exec(ctx, "SELECT name FROM outside.conformance_state")
				if pg := (*pgconn.PgError)(nil); !errors.As(err, &pg) || pg.Code != "42501" {
					t.Errorf("a read of another schema by the role of the sweep = %v; want SQLSTATE 42501", err)
				}
				return err
			})
		}}
}
