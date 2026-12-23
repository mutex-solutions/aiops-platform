// SPDX-License-Identifier: Apache-2.0

package sql_test

import (
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

type rowIn struct {
	ID     string `sql:"id"`
	Name   string `sql:"name"`
	Amount int64  `sql:"amount"`
}

type rowOut struct {
	ID     string `sql:"id"`
	Name   string `sql:"name"`
	Amount int64  `sql:"amount"`
}

type keyIn struct {
	ID string `sql:"id"`
}

type guardIn struct {
	ID     string `sql:"id"`
	Amount int64  `sql:"amount"`
}

type listIn struct {
	Status string `sql:"status"`
	Score  int64  `sql:"score"`
}

type countIn struct {
	Score int64 `sql:"score"`
}

type none struct{}

type tenantOut struct {
	ID       string `sql:"id"`
	TenantID string `sql:"tenant_id"`
}

func validCatalog() sql.Catalog {
	return sql.Catalog{Operations: []sql.OperationDecl{
		sql.Insert[rowIn, rowOut]("insert_row", "rows"),
		sql.Upsert[rowIn, rowOut]("upsert_row", "rows", []string{"id"}),
		sql.Get[keyIn, rowOut]("get_row", "rows", []string{"id"}),
		sql.Update[rowIn, rowOut]("update_row", "rows", []string{"id"}, []string{"name"}),
		sql.GuardedUpdate[guardIn, rowOut]("guard_row", "rows", []string{"id"}, sql.Guard{Column: "amount", Bound: "limit_amount"}),
		sql.Delete[keyIn, none]("delete_row", "rows", []string{"id"}),
		sql.List[listIn, rowOut]("list_rows", "rows",
			[]sql.Filter{{Column: "status", Op: sql.FilterEqual}, {Column: "score", Op: sql.FilterGreaterOrEqual}},
			[]sql.Order{{Column: "name"}, {Column: "id", Desc: true}}, 50),
		sql.Count[countIn]("count_rows", "rows", []sql.Filter{{Column: "score", Op: sql.FilterLess}}),
	}}
}

func TestCatalogCompilesAllKinds(t *testing.T) {
	ds, err := validCatalog().Descriptors()
	if err != nil {
		t.Fatalf("Descriptors = %v", err)
	}
	if len(ds) != 8 {
		t.Fatalf("Descriptors returned %d operations, want 8", len(ds))
	}
	var names []string
	for _, d := range ds {
		names = append(names, d.Name)
	}
	if !slices.IsSorted(names) {
		t.Errorf("descriptors are not sorted by name: %v", names)
	}
	byName := map[string]sql.Descriptor{}
	for _, d := range ds {
		byName[d.Name] = d
	}
	upsert := byName["upsert_row"]
	if upsert.Kind != sql.KindUpsert || !slices.Equal(upsert.Key, []string{"id"}) || len(upsert.Input) != 3 || len(upsert.Output) != 3 {
		t.Errorf("upsert descriptor = %+v", upsert)
	}
	if got := upsert.Input[0]; got.Name != "ID" || got.Column != "id" || got.Type != reflect.TypeFor[string]() || got.Index != 0 {
		t.Errorf("first input field = %+v", got)
	}
	upd := byName["update_row"]
	if upd.Kind != sql.KindUpdate || !slices.Equal(upd.Columns, []string{"name"}) || !slices.Equal(upd.Key, []string{"id"}) {
		t.Errorf("update descriptor = %+v", upd)
	}
	guard := byName["guard_row"]
	if guard.Guard == nil || guard.Guard.Column != "amount" || guard.Guard.Bound != "limit_amount" {
		t.Errorf("guard descriptor = %+v", guard.Guard)
	}
	list := byName["list_rows"]
	if list.Kind != sql.KindList || len(list.Filters) != 2 || len(list.Order) != 2 || list.Limit != 50 {
		t.Errorf("list descriptor = %+v", list)
	}
	count := byName["count_rows"]
	if count.Kind != sql.KindCount || count.OutputType != reflect.TypeFor[int64]() {
		t.Errorf("count descriptor output = %v", count.OutputType)
	}
}

func TestCatalogDigestIsStableAndChangesWithTheDeclaration(t *testing.T) {
	c := validCatalog()
	a, err := c.Digest()
	if err != nil {
		t.Fatalf("Digest = %v", err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(a) {
		t.Errorf("Digest = %q, want 64 lowercase hex digits", a)
	}
	b, _ := validCatalog().Digest()
	if a != b {
		t.Errorf("Digest is not stable: %q, %q", a, b)
	}
	reordered := validCatalog()
	slices.Reverse(reordered.Operations)
	r, _ := reordered.Digest()
	if a != r {
		t.Errorf("Digest depends on operation order: %q, %q", a, r)
	}
	changed := validCatalog()
	changed.Operations = append(slices.Clone(changed.Operations[:7]),
		sql.Count[countIn]("count_rows", "rows", []sql.Filter{{Column: "score", Op: sql.FilterLessOrEqual}}))
	d, _ := changed.Digest()
	if a == d {
		t.Error("Digest did not change when a filter changed")
	}
}

func TestCatalogRefusesInvalidOperations(t *testing.T) {
	if _, err := validCatalog().Descriptors(); err != nil {
		t.Fatalf("valid catalog refused: %v", err)
	}
	for _, tc := range []struct {
		name string
		op   sql.OperationDecl
	}{
		{"zero operation", sql.Operation[rowOut, rowOut]{}},
		{"bad table", sql.Insert[rowIn, rowOut]("op", "rows; drop")},
		{"bad column", sql.Insert[rowIn, rowOut]("op", "Rows")},
		{"too long table", sql.Insert[rowIn, rowOut]("op", strings.Repeat("a", 64))},
		{"non-struct input", sql.Insert[int, rowOut]("op", "rows")},
		{"interface field", sql.Insert[struct {
			Value any `sql:"value"`
		}, none]("op", "rows")},
		{"missing tag", sql.Insert[struct {
			Value string
		}, none]("op", "rows")},
		{"duplicate column", sql.Insert[struct {
			A string `sql:"id"`
			B string `sql:"id"`
		}, none]("op", "rows")},
		{"input tenant_id", sql.Insert[struct {
			TenantID string `sql:"tenant_id"`
		}, none]("op", "rows")},
		{"empty key", sql.Get[keyIn, rowOut]("op", "rows", nil)},
		{"key column missing from input", sql.Get[countIn, rowOut]("op", "rows", []string{"id"})},
		{"duplicate key column", sql.Get[keyIn, rowOut]("op", "rows", []string{"id", "id"})},
		{"upsert with no update column", sql.Upsert[keyIn, rowOut]("op", "rows", []string{"id"})},
		{"update with no columns", sql.Update[rowIn, rowOut]("op", "rows", []string{"id"}, nil)},
		{"update column missing from input", sql.Update[keyIn, rowOut]("op", "rows", []string{"id"}, []string{"name"})},
		{"update column repeats key", sql.Update[rowIn, rowOut]("op", "rows", []string{"id"}, []string{"id"})},
		{"guard column missing from input", sql.GuardedUpdate[keyIn, rowOut]("op", "rows", []string{"id"}, sql.Guard{Column: "amount", Bound: "limit_amount"})},
		{"guard bound invalid", sql.GuardedUpdate[guardIn, rowOut]("op", "rows", []string{"id"}, sql.Guard{Column: "amount", Bound: "limit; drop"})},
		{"filter column missing from input", sql.List[listIn, rowOut]("op", "rows", []sql.Filter{{Column: "age", Op: sql.FilterEqual}}, []sql.Order{{Column: "name"}}, 10)},
		{"filter op invalid", sql.List[listIn, rowOut]("op", "rows", []sql.Filter{{Column: "status", Op: "like"}}, []sql.Order{{Column: "name"}}, 10)},
		{"list with no order", sql.List[listIn, rowOut]("op", "rows", []sql.Filter{{Column: "status", Op: sql.FilterEqual}}, nil, 10)},
		{"list order column undeclared", sql.List[listIn, rowOut]("op", "rows", []sql.Filter{{Column: "status", Op: sql.FilterEqual}}, []sql.Order{{Column: "created_at"}}, 10)},
		{"list with no limit", sql.List[listIn, rowOut]("op", "rows", []sql.Filter{{Column: "status", Op: sql.FilterEqual}}, []sql.Order{{Column: "name"}}, 0)},
		{"delete key missing from input", sql.Delete[listIn, none]("op", "rows", []string{"id"})},
		{"get with empty output", sql.Get[keyIn, none]("op", "rows", []string{"id"})},
	} {
		_, err := sql.Catalog{Operations: []sql.OperationDecl{tc.op}}.Descriptors()
		if !errors.Is(err, sql.ErrCatalog) {
			t.Errorf("%s: error = %v, want ErrCatalog", tc.name, err)
		}
	}
}

// A filter takes its value from the one input field of its column, so two bounds on one column
// would compare it with one value, which no row meets.
func TestCatalogRefusesTwoFiltersOnOneColumn(t *testing.T) {
	window := []sql.Filter{{Column: "status", Op: sql.FilterGreaterOrEqual}, {Column: "status", Op: sql.FilterLess}}
	for _, op := range []sql.OperationDecl{sql.List[listIn, rowOut]("op", "rows", window, []sql.Order{{Column: "name"}}, 10), sql.Count[listIn]("op", "rows", window)} {
		if _, err := (sql.Catalog{Operations: []sql.OperationDecl{op}}).Descriptors(); !errors.Is(err, sql.ErrCatalog) {
			t.Errorf("two filters on one column = %v, want ErrCatalog", err)
		}
	}
}

func TestCatalogRefusesDuplicateNamesAndAllowsTenantOutput(t *testing.T) {
	op := sql.Get[keyIn, tenantOut]("same", "rows", []string{"id"})
	if _, err := (sql.Catalog{Operations: []sql.OperationDecl{op}}).Descriptors(); err != nil {
		t.Errorf("an output field mapped to tenant_id = %v, want allowed", err)
	}
	twice := sql.Catalog{Operations: []sql.OperationDecl{op, op}}
	if _, err := twice.Descriptors(); !errors.Is(err, sql.ErrCatalog) {
		t.Errorf("duplicate operation name = %v, want ErrCatalog", err)
	}
}
