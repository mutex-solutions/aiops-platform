// SPDX-License-Identifier: Apache-2.0

package driver_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

type (
	account struct {
		ID   string `sql:"id"`
		Name string `sql:"name"`
	}
	accountKey struct {
		ID string `sql:"id"`
	}
	spent struct {
		ID   string `sql:"id"`
		Used int64  `sql:"used"`
	}
	tenantOut struct {
		Tenant string `sql:"tenant_id"`
	}
)

// refuseCatalog applies ddl with a catalog of the one operation op, for a plugin of its own,
// and wants the version refused with an error that names each of want, and nothing left of it.
func refuseCatalog(t testing.TB, b *sqlfake.Bundle, name, ddl string, platform []string, op sql.OperationDecl, want ...string) {
	t.Helper()
	_, _, err := b.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: name, PlatformTables: platform, Catalog: sql.Catalog{Operations: []sql.OperationDecl{op}},
		Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: ddl}}})
	if !errors.Is(err, sql.ErrCatalog) {
		t.Errorf("%s: applied with %v, want ErrCatalog", name, err)
		return
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("%s: %q does not name %q", name, err, w)
		}
	}
	conn, err := pgx.Connect(t.Context(), b.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	var tables int
	if err := conn.QueryRow(t.Context(), "SELECT count(*) FROM pg_tables WHERE schemaname = $1", name).Scan(&tables); err != nil || tables != 0 {
		t.Errorf("%s: the refused version left %d tables, %v", name, tables, err)
	}
}

func needDSN(t testing.TB) {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("set AIOPS_TEST_DSN to check a catalog against PostgreSQL")
	}
}

const accounts = "CREATE TABLE accounts (tenant_id text NOT NULL, id text NOT NULL, name text NOT NULL, used bigint NOT NULL DEFAULT 0, PRIMARY KEY (tenant_id, id))"

// A catalog that names what the applied schema lacks is refused with the version
// (ADR-064 decisions 20 and 43): every place where an operation names a column counts.
func TestCheckCatalogRefusesMissingTableAndColumnOnDSN(t *testing.T) {
	needDSN(t)
	b := sqlfake.New(t)
	none := sql.Count[struct{}]
	filter := func(c string) []sql.Filter { return []sql.Filter{{Column: c, Op: sql.FilterEqual}} }
	type absent struct {
		ID   string `sql:"id"`
		Gone string `sql:"gone"`
	}
	type goneIn struct {
		Gone string `sql:"gone"`
	}
	for name, c := range map[string]struct {
		op   sql.OperationDecl
		want []string
	}{
		"no_table":      {none("op", "elsewhere", nil), []string{"op", "elsewhere"}},
		"insert_input":  {sql.Insert[absent, account]("op", "accounts"), []string{"op", "accounts", "gone"}},
		"insert_output": {sql.Insert[account, absent]("op", "accounts"), []string{"op", "accounts", "gone"}},
		"get_key":       {sql.Get[goneIn, account]("op", "accounts", []string{"gone"}), []string{"op", "accounts", "gone"}},
		"update_column": {sql.Update[absent, account]("op", "accounts", []string{"id"}, []string{"gone"}), []string{"op", "accounts", "gone"}},
		"delete_output": {sql.Delete[accountKey, absent]("op", "accounts", []string{"id"}), []string{"op", "accounts", "gone"}},
		"list_filter":   {sql.List[goneIn, account]("op", "accounts", filter("gone"), []sql.Order{{Column: "id"}}, 1), []string{"op", "accounts", "gone"}},
		"count_filter":  {sql.Count[goneIn]("op", "accounts", filter("gone")), []string{"op", "accounts", "gone"}},
		"guard_bound":   {sql.GuardedUpdate[spent, account]("op", "accounts", []string{"id"}, sql.Guard{Column: "used", Bound: "gone"}), []string{"op", "accounts", "gone"}},
		"guard_text":    {sql.GuardedUpdate[spent, account]("op", "accounts", []string{"id"}, sql.Guard{Column: "used", Bound: "name"}), []string{"op", "accounts", "name"}},
	} {
		refuseCatalog(t, b, name, accounts, nil, c.op, c.want...)
	}
	// A platform table holds no tenant_id.
	refuseCatalog(t, b, "platform", "CREATE TABLE plans (id text PRIMARY KEY)", []string{"plans"},
		sql.Get[accountKey, tenantOut]("op", "plans", []string{"id"}), "op", "plans", "tenant_id")
}

// An upsert needs a unique index on exactly its key, within the tenant on a tenant table:
// PostgreSQL finds no other for its conflict target (ADR-064 decision 20).
func TestUpsertWithoutTenantIndexRefusedOnDSN(t *testing.T) {
	needDSN(t)
	b := sqlfake.New(t)
	upsert := sql.Upsert[account, account]("op", "accounts", []string{"id"})
	const columns = "CREATE TABLE accounts (tenant_id text NOT NULL, id text NOT NULL, name text NOT NULL"
	for name, ddl := range map[string]string{
		"none":       columns + ")",
		"key_alone":  columns + ", PRIMARY KEY (id))",
		"wider":      columns + ", PRIMARY KEY (tenant_id, id, name))",
		"partial":    columns + "); CREATE UNIQUE INDEX ON accounts (tenant_id, id) WHERE name <> ''",
		"expression": columns + "); CREATE UNIQUE INDEX ON accounts (tenant_id, id, lower(name))",
		"not_unique": columns + "); CREATE INDEX ON accounts (tenant_id, id)",
		"deferrable": columns + ", UNIQUE (tenant_id, id) DEFERRABLE)",
	} {
		refuseCatalog(t, b, name, ddl, nil, upsert, "op", "accounts", "tenant_id", "id")
	}
	refuseCatalog(t, b, "platform", columns+", PRIMARY KEY (tenant_id, id))", []string{"accounts"}, upsert, "op", "accounts", "id")
	for name, c := range map[string]struct {
		ddl      string
		platform []string
	}{
		"reversed":  {"CREATE TABLE accounts (tenant_id text, id text, name text NOT NULL, PRIMARY KEY (id, tenant_id))", nil},
		"including": {"CREATE TABLE accounts (tenant_id text, id text, name text NOT NULL); CREATE UNIQUE INDEX ON accounts (tenant_id, id) INCLUDE (name)", nil},
		"parts":     {"CREATE TABLE accounts (tenant_id text, id text, name text NOT NULL, PRIMARY KEY (tenant_id, id)) PARTITION BY HASH (tenant_id)", nil},
		"platform":  {"CREATE TABLE accounts (id text PRIMARY KEY, name text NOT NULL)", []string{"accounts"}},
	} {
		if _, _, err := b.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: name, PlatformTables: c.platform,
			Catalog:    sql.Catalog{Operations: []sql.OperationDecl{sql.Upsert[account, account]("op", "accounts", []string{"id"})}},
			Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: c.ddl}}}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
