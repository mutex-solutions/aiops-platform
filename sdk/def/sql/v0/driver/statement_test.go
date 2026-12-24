// SPDX-License-Identifier: Apache-2.0

package driver_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
)

type row struct {
	ID   string `sql:"id"`
	Name string `sql:"name"`
}

type key struct {
	ID string `sql:"id"`
}

type amount struct {
	ID     string `sql:"id"`
	Amount int64  `sql:"amount"`
}

type filter struct {
	Status string `sql:"status"`
	Score  int64  `sql:"score"`
}

type none struct{}

func descriptor(t testing.TB, op sql.OperationDecl) sql.Descriptor {
	t.Helper()
	ds, err := sql.Catalog{Operations: []sql.OperationDecl{op}}.Descriptors()
	if err != nil {
		t.Fatalf("Descriptor = %v", err)
	}
	return ds[0]
}

func TestGenerateStatements(t *testing.T) {
	for _, tc := range []struct {
		name   string
		op     sql.OperationDecl
		want   string
		params []driver.Param
	}{
		{
			name:   "insert",
			op:     sql.Insert[row, row]("ins", "items"),
			want:   `INSERT INTO "items" ("id", "name") VALUES ($1, $2) RETURNING "id", "name"`,
			params: []driver.Param{{Field: 0, Column: "id"}, {Field: 1, Column: "name"}},
		},
		{
			name:   "upsert",
			op:     sql.Upsert[row, row]("up", "items", []string{"id"}),
			want:   `INSERT INTO "items" ("id", "name") VALUES ($1, $2) ON CONFLICT ("id") DO UPDATE SET "name" = EXCLUDED."name" RETURNING "id", "name"`,
			params: []driver.Param{{Field: 0, Column: "id"}, {Field: 1, Column: "name"}},
		},
		{
			name:   "get",
			op:     sql.Get[key, row]("get", "items", []string{"id"}),
			want:   `SELECT "id", "name" FROM "items" WHERE "id" = $1`,
			params: []driver.Param{{Field: 0, Column: "id"}},
		},
		{
			name:   "update",
			op:     sql.Update[amount, row]("upd", "items", []string{"id"}, []string{"amount"}),
			want:   `UPDATE "items" SET "amount" = $1 WHERE "id" = $2 RETURNING "id", "name"`,
			params: []driver.Param{{Field: 1, Column: "amount"}, {Field: 0, Column: "id"}},
		},
		{
			name:   "guarded update",
			op:     sql.GuardedUpdate[amount, row]("guard", "items", []string{"id"}, sql.Guard{Column: "amount", Bound: "limit_amount"}),
			want:   `UPDATE "items" SET "amount" = "amount" + $1 WHERE "id" = $2 AND "amount" + $1 <= "limit_amount" RETURNING "id", "name"`,
			params: []driver.Param{{Field: 1, Column: "amount"}, {Field: 0, Column: "id"}},
		},
		{
			name:   "delete without return",
			op:     sql.Delete[key, none]("del", "items", []string{"id"}),
			want:   `DELETE FROM "items" WHERE "id" = $1`,
			params: []driver.Param{{Field: 0, Column: "id"}},
		},
		{
			name:   "delete with return",
			op:     sql.Delete[key, row]("del_row", "items", []string{"id"}),
			want:   `DELETE FROM "items" WHERE "id" = $1 RETURNING "id", "name"`,
			params: []driver.Param{{Field: 0, Column: "id"}},
		},
		{
			name: "list",
			op: sql.List[filter, row]("list", "items",
				[]sql.Filter{{Column: "status", Op: sql.FilterEqual}, {Column: "score", Op: sql.FilterGreaterOrEqual}},
				[]sql.Order{{Column: "name"}, {Column: "id", Desc: true}}, 25),
			want:   `SELECT "id", "name" FROM "items" WHERE "status" = $1 AND "score" >= $2 ORDER BY "name" ASC, "id" DESC LIMIT 25`,
			params: []driver.Param{{Field: 0, Column: "status"}, {Field: 1, Column: "score"}},
		},
		{
			name:   "count",
			op:     sql.Count[filter]("count", "items", []sql.Filter{{Column: "score", Op: sql.FilterLess}}),
			want:   `SELECT count(*) FROM "items" WHERE "score" < $1`,
			params: []driver.Param{{Field: 1, Column: "score"}},
		},
	} {
		got, err := driver.Generate(descriptor(t, tc.op))
		if err != nil {
			t.Errorf("%s: Generate = %v", tc.name, err)
			continue
		}
		if got.SQL != tc.want {
			t.Errorf("%s: SQL = %s, want %s", tc.name, got.SQL, tc.want)
		}
		if len(got.Params) != len(tc.params) {
			t.Errorf("%s: params = %+v, want %+v", tc.name, got.Params, tc.params)
			continue
		}
		for i := range tc.params {
			if got.Params[i] != tc.params[i] {
				t.Errorf("%s: param %d = %+v, want %+v", tc.name, i, got.Params[i], tc.params[i])
			}
		}
	}
}

func TestGenerateRefusesAnUncompiledDescriptor(t *testing.T) {
	if _, err := driver.Generate(descriptor(t, sql.Get[key, row]("get", "items", []string{"id"}))); err != nil {
		t.Fatalf("valid descriptor refused: %v", err)
	}
	if _, err := driver.Generate(sql.Descriptor{Table: `bad"table`}); err == nil {
		t.Error("Generate accepted a descriptor with no kind and a bad identifier")
	}
}

// textTx keeps the statement and the arguments that an operation sends, and answers none.
type textTx struct {
	pgx.Tx
	text string
	args []any
}

func (t *textTx) QueryRow(_ context.Context, q string, args ...any) pgx.Row {
	t.text, t.args = q, args
	return noRow{}
}

type noRow struct{}

func (noRow) Scan(...any) error { return pgx.ErrNoRows }

// The key that a tenant table declares is unique within a tenant, so the conflict target
// names tenant_id too; a platform table has no such column.
func TestUpsertOfATenantTableConflictsWithinTheTenant(t *testing.T) {
	up := sql.Upsert[row, row]("up", "items", []string{"id"})
	for _, tc := range []struct {
		name     string
		platform []string
		want     string
		args     int
	}{
		{"tenant table", nil, `/* ledger */ INSERT INTO "items" ("id", "name", "tenant_id") VALUES ($1, $2, $3) ON CONFLICT ("tenant_id", "id") DO UPDATE SET "name" = EXCLUDED."name" RETURNING "id", "name"`, 3},
		{"platform table", []string{"items"}, `/* ledger */ INSERT INTO "items" ("id", "name") VALUES ($1, $2) ON CONFLICT ("id") DO UPDATE SET "name" = EXCLUDED."name" RETURNING "id", "name"`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := driver.Compile(sql.Catalog{Operations: []sql.OperationDecl{up}}, "", tc.platform)
			if err != nil {
				t.Fatal(err)
			}
			h, _ := tenants.FromContext(tenantsfake.As(t.Context(), "acme"))
			tx := &textTx{}
			_, _ = plan.Execute(t.Context(), tx, "ledger", h, descriptor(t, up), row{ID: "a", Name: "n"})
			if tx.text != tc.want || len(tx.args) != tc.args {
				t.Errorf("statement = %s with %d arguments, want %s with %d", tx.text, len(tx.args), tc.want, tc.args)
			}
		})
	}
}
