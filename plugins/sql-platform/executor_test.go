// SPDX-License-Identifier: Apache-2.0

package sqlplatform

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

type exRow struct {
	ID     string `sql:"id"`
	Name   string `sql:"name"`
	Amount int64  `sql:"amount"`
}

func executeOp(ctx context.Context, q pgx.Tx, plan *driver.Plan, desc sql.Descriptor, in any) (any, error) {
	return plan.Execute(ctx, q, "ledger", tenants.Handle{}, desc, in)
}

type exKey struct {
	ID string `sql:"id"`
}
type exGuard struct {
	ID     string `sql:"id"`
	Amount int64  `sql:"amount"`
}
type exListIn struct {
	Name string `sql:"name"`
}
type exCountIn struct {
	Amount int64 `sql:"amount"`
}
type exNone struct{}

type fakeRow struct {
	vals []any
	err  error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	for i, v := range r.vals {
		if i >= len(dest) {
			break
		}
		d := reflect.ValueOf(dest[i])
		if d.Kind() != reflect.Pointer {
			return errors.New("dest is not a pointer")
		}
		d.Elem().Set(reflect.ValueOf(v).Convert(d.Elem().Type()))
	}
	return nil
}

type fakeRows struct {
	pgx.Rows
	rows [][]any
	i    int
	err  error
}

func (r *fakeRows) Close()     {}
func (r *fakeRows) Err() error { return r.err }
func (r *fakeRows) Next() bool {
	r.i++
	return r.i <= len(r.rows)
}
func (r *fakeRows) Scan(dest ...any) error { return fakeRow{vals: r.rows[r.i-1]}.Scan(dest...) }

type fakeQ struct {
	pgx.Tx
	sqlText string
	args    []any
	row     fakeRow
	rows    *fakeRows
	tag     pgconn.CommandTag
	err     error
}

func (q *fakeQ) Exec(_ context.Context, s string, args ...any) (pgconn.CommandTag, error) {
	q.sqlText, q.args = s, args
	return q.tag, q.err
}
func (q *fakeQ) Query(_ context.Context, s string, args ...any) (pgx.Rows, error) {
	q.sqlText, q.args = s, args
	if q.err != nil {
		return nil, q.err
	}
	return q.rows, nil
}
func (q *fakeQ) QueryRow(_ context.Context, s string, args ...any) pgx.Row {
	q.sqlText, q.args = s, args
	if q.err != nil {
		return fakeRow{err: q.err}
	}
	return q.row
}

func testCatalog(t *testing.T) (sql.Catalog, string) {
	t.Helper()
	c := sql.Catalog{Operations: []sql.OperationDecl{
		sql.Insert[exRow, exRow]("insert_platform", "platform_rows"),
		sql.Insert[exRow, exRow]("insert_tenant", "tenant_rows"),
		sql.Get[exKey, exRow]("get_row", "platform_rows", []string{"id"}),
		sql.Update[exRow, exRow]("update_row", "platform_rows", []string{"id"}, []string{"name"}),
		sql.GuardedUpdate[exGuard, exRow]("guard_row", "platform_rows", []string{"id"}, sql.Guard{Column: "amount", Bound: "limit_amount"}),
		sql.Delete[exKey, exNone]("delete_row", "platform_rows", []string{"id"}),
		sql.List[exListIn, exRow]("list_rows", "platform_rows", []sql.Filter{{Column: "name", Op: sql.FilterEqual}}, []sql.Order{{Column: "id"}}, 5),
		sql.Count[exCountIn]("count_rows", "platform_rows", []sql.Filter{{Column: "amount", Op: sql.FilterLess}}),
	}}
	d, err := c.Digest()
	if err != nil {
		t.Fatal(err)
	}
	return c, d
}

func testPlan(t *testing.T) *driver.Plan {
	t.Helper()
	c, digest := testCatalog(t)
	p, err := driver.Compile(c, digest, []string{"platform_rows"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExecPlanChecksDigestAndCatalog(t *testing.T) {
	c, _ := testCatalog(t)
	schema := map[string]any{"kind": "schema", "version": int64(1), "catalog": "bad"}
	for name, d := range map[string]launch.Durable{
		"digest mismatch": {Entries: []any{schema}, Catalog: c},
		"no catalog":      {Entries: []any{schema}},
		"no schema":       {},
	} {
		if _, err := (&row{}).planOf(t.Context(), nil, "x", launch.ModuleInfo{ID: "aiops-test/x", Durable: d}); !errors.Is(err, sql.ErrCatalog) {
			t.Errorf("%s = %v, want ErrCatalog", name, err)
		}
	}
}

func TestExecOperationLooksUpCatalogAndDescriptor(t *testing.T) {
	p := testPlan(t)
	q := &fakeQ{}
	op := sql.Get[exKey, exRow]("get_row", "platform_rows", []string{"id"})
	d, _ := op.Descriptor()
	one := &tx{Identity: driver.Identify(t.Context(), q, true), pgx: q, plan: func(context.Context) (*driver.Plan, error) { return p, nil }}
	if _, err := one.ExecOperation(context.Background(), d, exKey{ID: "a"}); err != nil {
		t.Fatalf("exec: %v", err)
	}
	missing := sql.Get[exKey, exRow]("other_row", "platform_rows", []string{"id"})
	md, _ := missing.Descriptor()
	if _, err := one.ExecOperation(context.Background(), md, exKey{ID: "a"}); !errors.Is(err, sql.ErrCatalog) {
		t.Errorf("unknown op = %v, want ErrCatalog", err)
	}
	changed := sql.Get[exKey, exRow]("get_row", "other", []string{"id"})
	cd, _ := changed.Descriptor()
	if _, err := one.ExecOperation(context.Background(), cd, exKey{ID: "a"}); !errors.Is(err, sql.ErrCatalog) {
		t.Errorf("changed descriptor = %v, want ErrCatalog", err)
	}
}

func TestExecuteOpBindsScansAndMapsErrors(t *testing.T) {
	p := testPlan(t)
	ctx := context.Background()
	// Get binds input and scans output.
	q := &fakeQ{row: fakeRow{vals: []any{"a", "n", int64(3)}}}
	op := sql.Get[exKey, exRow]("get_row", "platform_rows", []string{"id"})
	d, _ := op.Descriptor()
	out, err := executeOp(ctx, q, p, d, exKey{ID: "a"})
	if err != nil || out.(exRow).Name != "n" {
		t.Fatalf("get = %#v, %v", out, err)
	}
	if len(q.args) != 1 || q.args[0] != "a" {
		t.Errorf("bind args = %#v", q.args)
	}
	// Get missing -> ErrNotFound.
	q = &fakeQ{row: fakeRow{err: pgx.ErrNoRows}}
	if _, err := executeOp(ctx, q, p, d, exKey{ID: "a"}); !errors.Is(err, sql.ErrNotFound) {
		t.Errorf("get missing = %v, want ErrNotFound", err)
	}
	// Guarded update no row -> ErrGuardNotHeld.
	guard := sql.GuardedUpdate[exGuard, exRow]("guard_row", "platform_rows", []string{"id"}, sql.Guard{Column: "amount", Bound: "limit_amount"})
	gd, _ := guard.Descriptor()
	q = &fakeQ{row: fakeRow{err: pgx.ErrNoRows}}
	if _, err := executeOp(ctx, q, p, gd, exGuard{ID: "a", Amount: 2}); !errors.Is(err, sql.ErrGuardNotHeld) {
		t.Errorf("guard miss = %v, want ErrGuardNotHeld", err)
	}
	// Delete with zero rows -> ErrNotFound.
	del := sql.Delete[exKey, exNone]("delete_row", "platform_rows", []string{"id"})
	dd, _ := del.Descriptor()
	q = &fakeQ{tag: pgconn.NewCommandTag("DELETE 0")}
	if _, err := executeOp(ctx, q, p, dd, exKey{ID: "a"}); !errors.Is(err, sql.ErrNotFound) {
		t.Errorf("delete miss = %v, want ErrNotFound", err)
	}
	// List and count.
	list := sql.List[exListIn, exRow]("list_rows", "platform_rows", []sql.Filter{{Column: "name", Op: sql.FilterEqual}}, []sql.Order{{Column: "id"}}, 5)
	ld, _ := list.Descriptor()
	q = &fakeQ{rows: &fakeRows{rows: [][]any{{"a", "n", int64(1)}, {"b", "m", int64(2)}}}}
	got, err := executeOp(ctx, q, p, ld, exListIn{Name: "n"})
	if err != nil || len(got.([]exRow)) != 2 || got.([]exRow)[1].ID != "b" {
		t.Fatalf("list = %#v, %v", got, err)
	}
	if len(q.args) != 1 || q.args[0] != "n" {
		t.Errorf("list args = %#v", q.args)
	}
	cnt := sql.Count[exCountIn]("count_rows", "platform_rows", []sql.Filter{{Column: "amount", Op: sql.FilterLess}})
	cd, _ := cnt.Descriptor()
	q = &fakeQ{row: fakeRow{vals: []any{int64(7)}}}
	n, err := executeOp(ctx, q, p, cd, exCountIn{Amount: 9})
	if err != nil || n.(int64) != 7 || len(q.args) != 1 || q.args[0] != int64(9) {
		t.Fatalf("count = %#v, %v, args %#v", n, err, q.args)
	}
}

func TestExecuteOpPlatformTableTakesNoTenantIDAndTenantWriteRefused(t *testing.T) {
	p := testPlan(t)
	ctx := context.Background()
	ins := sql.Insert[exRow, exRow]("insert_platform", "platform_rows")
	id, _ := ins.Descriptor()
	q := &fakeQ{row: fakeRow{vals: []any{"a", "n", int64(1)}}}
	if _, err := executeOp(ctx, q, p, id, exRow{ID: "a", Name: "n", Amount: 1}); err != nil {
		t.Errorf("platform insert = %v", err)
	}
	if strings.Contains(q.sqlText, `"tenant_id"`) || len(q.args) != 3 {
		t.Errorf("platform insert sql=%q args=%#v", q.sqlText, q.args)
	}
	tenant := sql.Insert[exRow, exRow]("insert_tenant", "tenant_rows")
	td, _ := tenant.Descriptor()
	if _, err := executeOp(ctx, &fakeQ{}, p, td, exRow{ID: "a"}); !errors.Is(err, sql.ErrTenantRequired) {
		t.Errorf("tenant write = %v, want ErrTenantRequired", err)
	}
}

func TestPlatformViewRefusesCallerWithoutModuleTableEntry(t *testing.T) {
	_, launchPlugin := launchfake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, launchPlugin)
	if err := root.Plugin(Plugin, map[string]any{
		"platformDsn":  "postgres://u:p@localhost:5432/db",
		"migrationDsn": "postgres://m:p@localhost:5432/db",
		"roleAdminDsn": "postgres://a:p@localhost:5432/db",
		"rolePrefix":   "sitea_",
	}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	var platform sql.Platform
	cf := root.Plugin(kernel.Define(kernel.Plugin{
		ID:     "test/platform-consumer",
		Inject: []kernel.Dep{kernel.Need(sql.PlatformKey)},
		Apply: func(c *kernel.Context, _ any) error {
			platform = sql.PlatformKey.Of(c)
			return nil
		},
	}), nil)
	if err := cf.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func() error{
		"InTx":       func() error { return platform.InTx(t.Context(), func(sql.Tx) error { return nil }) },
		"PlatformTx": func() error { return platform.PlatformTx(t.Context(), func(sql.Tx) error { return nil }) },
	} {
		if err := run(); !errors.Is(err, sql.ErrCatalog) {
			t.Errorf("%s = %v, want ErrCatalog", name, err)
		}
	}
}
