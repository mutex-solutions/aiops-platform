// SPDX-License-Identifier: Apache-2.0

package sqlfake_test

import (
	"testing"

	"github.com/jackc/pgx/v5"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

type forRow struct {
	ID string `sql:"id"`
}

var putRow = sql.Insert[forRow, forRow]("put_row", "row_of")

// For makes what durable makes on a site for the plugin that it is given, from the plugin's
// own declaration (ADR-064 decision 8): the schema under the derived name with its catalog,
// the roles that the role-admin login may grant again, and the rights in the namespace of a
// definition. A plugin with no schema gets its role and none.
func TestForMakesWhatThePluginDeclaresOnDSN(t *testing.T) {
	schema := &durable.Schema{Version: 1, Catalog: sql.Catalog{Operations: []sql.OperationDecl{putRow}}, PlatformTables: []string{"row_of"},
		Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: "CREATE TABLE row_of (id text NOT NULL)"}}}
	for _, c := range []struct {
		name          string
		declares      durable.Spec
		inject        []kernel.Dep
		schema, maint bool
		outbox        bool
	}{
		{"a schema", durable.Spec{Schema: schema}, []kernel.Dep{kernel.Need(sql.PlatformKey)}, true, false, false},
		{"a participant", durable.Spec{Schema: schema}, []kernel.Dep{kernel.Need(sql.PlatformKey), kernel.Need(driver.DriverKey)}, true, true, false},
		{"a provider of events", durable.Spec{DefinitionOwned: []durable.DefinitionOwned{{Key: events.Key, Namespace: events.Outbox}}},
			[]kernel.Dep{kernel.Need(sql.PlatformKey), kernel.Need(driver.DriverKey)}, false, true, true},
		{"nothing", durable.Spec{}, []kernel.Dep{kernel.Need(sql.PlatformKey)}, false, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := t.Context()
			var db sql.Platform
			p := plugin.Define(plugin.Spec[struct{}]{ID: "acme/two-words", Inject: c.inject, Durable: c.declares,
				Apply: func(k *kernel.Context, _ *struct{}) error { db = sql.PlatformKey.Of(k); return nil }})
			b := sqlfake.For(t, p)
			root := kerneltest.New(t)
			kerneltest.Mount(root, b.Plugin, p)
			err := db.InTx(ctx, func(tx sql.Tx) error { _, err := sql.Exec(ctx, tx, putRow, forRow{ID: "a"}); return err })
			if (err == nil) != c.schema {
				t.Errorf("a typed operation: %v", err)
			}
			role, maint, err := b.ParticipantRoles("acme__two_words")
			if err != nil {
				t.Fatal(err)
			}
			admin, err := b.BootstrapRole(driver.PrincipalRoleAdmin)
			if err != nil {
				t.Fatal(err)
			}
			conn, err := pgx.Connect(ctx, b.DSN)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(ctx)
			var got struct{ schema, role, maint, outbox bool }
			if err := conn.QueryRow(ctx, `SELECT to_regnamespace('acme__two_words') IS NOT NULL, pg_has_role($1, $2, 'MEMBER WITH ADMIN OPTION'),
				to_regrole($3) IS NOT NULL, to_regnamespace($4) IS NOT NULL`, admin, role, maint, events.OutboxName).Scan(&got.schema, &got.role, &got.maint, &got.outbox); err != nil {
				t.Fatal(err)
			}
			if got.schema != c.schema || !got.role || got.maint != c.maint || got.outbox != c.outbox {
				t.Errorf("the site has %+v", got)
			}
		})
	}
}
