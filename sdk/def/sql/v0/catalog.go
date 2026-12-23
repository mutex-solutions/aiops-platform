// SPDX-License-Identifier: Apache-2.0

package sql

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"sort"
)

// Kind names one operation kind of the closed catalog vocabulary (ADR-064
// decision 20). A need beyond these kinds is a new kind, a minor of sql reviewed
// as a definition change, never SQL text in a plugin.
type Kind string

const (
	// KindInsert inserts one row. All input fields map to inserted columns.
	KindInsert Kind = "insert"
	// KindUpsert inserts one row and on conflict of the declared key updates the
	// remaining input columns.
	KindUpsert Kind = "upsert"
	// KindGet selects one row by the declared key.
	KindGet Kind = "get"
	// KindUpdate updates the declared columns of one row by the declared key.
	KindUpdate Kind = "update"
	// KindGuardedUpdate adds an input amount to a numeric column of one row only
	// while that column plus the amount stays at or below the declared bound
	// column of the same row, and reports whether the guard held.
	KindGuardedUpdate Kind = "guarded_update"
	// KindDelete deletes one row by the declared key.
	KindDelete Kind = "delete"
	// KindList selects rows with equality or range filters, one order and a limit.
	KindList Kind = "list"
	// KindCount counts rows with equality or range filters.
	KindCount Kind = "count"
)

// FilterOp is one comparison an equality or range filter applies to a column.
type FilterOp string

const (
	FilterEqual          FilterOp = "eq"
	FilterLess           FilterOp = "lt"
	FilterLessOrEqual    FilterOp = "le"
	FilterGreater        FilterOp = "gt"
	FilterGreaterOrEqual FilterOp = "ge"
)

// Filter is one comparison of a list or count operation on a declared column.
// Its value is read from the input field mapped to Column, so a column has one filter.
type Filter struct {
	Column string
	Op     FilterOp
}

// Order is one ORDER BY column of a list operation.
type Order struct {
	Column string
	Desc   bool
}

// Guard declares the guarded update of decision 20: Column receives the input
// amount, and the update holds only while Column plus the amount stays at or
// below Bound of the same row.
type Guard struct {
	Column string
	Bound  string
}

// Field is one exported Go struct field mapped to a column by the sql struct tag,
// as `sql:"column"`. Index is the field's index in the flat struct.
type Field struct {
	Name   string
	Index  int
	Column string
	Type   reflect.Type
}

// Descriptor is the compiled, immutable description of one catalog operation.
type Descriptor struct {
	Name       string
	Kind       Kind
	Table      string
	Key        []string
	Columns    []string
	Filters    []Filter
	Order      []Order
	Limit      int
	Guard      *Guard
	InputType  reflect.Type
	OutputType reflect.Type
	Input      []Field
	Output     []Field
}

type operationSpec struct {
	name    string
	kind    Kind
	table   string
	key     []string
	columns []string
	filters []Filter
	order   []Order
	limit   int
	guard   *Guard
	in      reflect.Type
	out     reflect.Type
}

// OperationDecl is one operation declared in a Catalog. The interface is closed:
// only Operation[In, Out] values of this package implement it.
type OperationDecl interface {
	operationSpec() operationSpec
}

// Operation is one typed operation of a plugin's catalog. In is the input struct
// and Out the output struct; their exported fields map to columns by sql tags
// (ADR-064 decision 20). The generic type carries the kind and closed shape.
type Operation[In, Out any] struct {
	spec operationSpec
}

func (o Operation[In, Out]) operationSpec() operationSpec { return o.spec }

// Descriptor compiles the operation and reports why admission refuses it.
func (o Operation[In, Out]) Descriptor() (Descriptor, error) { return compileOperation(o.spec) }

// Insert declares an insert of the input struct into table. All input fields map
// to inserted columns.
func Insert[In, Out any](name, table string) Operation[In, Out] {
	return Operation[In, Out]{spec: operationSpec{name: name, kind: KindInsert, table: table,
		in: reflect.TypeFor[In](), out: reflect.TypeFor[Out]()}}
}

// Upsert declares an insert that updates the non-key input columns on a conflict
// of key.
func Upsert[In, Out any](name, table string, key []string) Operation[In, Out] {
	return Operation[In, Out]{spec: operationSpec{name: name, kind: KindUpsert, table: table,
		key: slices.Clone(key), in: reflect.TypeFor[In](), out: reflect.TypeFor[Out]()}}
}

// Get declares a read by key.
func Get[In, Out any](name, table string, key []string) Operation[In, Out] {
	return Operation[In, Out]{spec: operationSpec{name: name, kind: KindGet, table: table,
		key: slices.Clone(key), in: reflect.TypeFor[In](), out: reflect.TypeFor[Out]()}}
}

// Update declares an update of columns by key.
func Update[In, Out any](name, table string, key, columns []string) Operation[In, Out] {
	return Operation[In, Out]{spec: operationSpec{name: name, kind: KindUpdate, table: table,
		key: slices.Clone(key), columns: slices.Clone(columns), in: reflect.TypeFor[In](), out: reflect.TypeFor[Out]()}}
}

// GuardedUpdate declares a guarded update by key (ADR-064 decision 20).
func GuardedUpdate[In, Out any](name, table string, key []string, guard Guard) Operation[In, Out] {
	return Operation[In, Out]{spec: operationSpec{name: name, kind: KindGuardedUpdate, table: table,
		key: slices.Clone(key), guard: &guard, in: reflect.TypeFor[In](), out: reflect.TypeFor[Out]()}}
}

// Delete declares a delete by key.
func Delete[In, Out any](name, table string, key []string) Operation[In, Out] {
	return Operation[In, Out]{spec: operationSpec{name: name, kind: KindDelete, table: table,
		key: slices.Clone(key), in: reflect.TypeFor[In](), out: reflect.TypeFor[Out]()}}
}

// List declares a read with equality and range filters, one order and a limit.
func List[In, Out any](name, table string, filters []Filter, order []Order, limit int) Operation[In, Out] {
	return Operation[In, Out]{spec: operationSpec{name: name, kind: KindList, table: table,
		filters: slices.Clone(filters), order: slices.Clone(order), limit: limit,
		in: reflect.TypeFor[In](), out: reflect.TypeFor[Out]()}}
}

// Count declares a count with equality and range filters. Its output is int64.
func Count[In any](name, table string, filters []Filter) Operation[In, int64] {
	return Operation[In, int64]{spec: operationSpec{name: name, kind: KindCount, table: table,
		filters: slices.Clone(filters), in: reflect.TypeFor[In](), out: reflect.TypeFor[int64]()}}
}

// Catalog is the closed set of operations that a plugin declares with its schema
// (ADR-064 decision 20). Its digest is part of the schema declaration and is
// compared at admission (decision 21).
type Catalog struct {
	Operations []OperationDecl
}

// Descriptors compiles every operation of the catalog, sorted by operation name.
func (c Catalog) Descriptors() ([]Descriptor, error) {
	out := make([]Descriptor, 0, len(c.Operations))
	seen := map[string]bool{}
	for i, decl := range c.Operations {
		if decl == nil {
			return nil, fmt.Errorf("%w: operation %d is nil", ErrCatalog, i)
		}
		o, ok := decl.(interface{ operationSpec() operationSpec })
		if !ok {
			return nil, fmt.Errorf("%w: operation %d is not a declared operation", ErrCatalog, i)
		}
		d, err := compileOperation(o.operationSpec())
		if err != nil {
			return nil, err
		}
		if seen[d.Name] {
			return nil, fmt.Errorf("%w: operation %q is declared twice", ErrCatalog, d.Name)
		}
		seen[d.Name] = true
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Digest returns the SHA-256 hex digest of the catalog's canonical descriptors.
func (c Catalog) Digest() (string, error) {
	ds, err := c.Descriptors()
	if err != nil {
		return "", err
	}
	type digestField struct {
		Column string
		Type   string
	}
	type digestOp struct {
		Name    string
		Kind    Kind
		Table   string
		Key     []string
		Columns []string
		Filters []Filter
		Order   []Order
		Limit   int
		Guard   *Guard
		Input   []digestField
		Output  []digestField
	}
	ops := make([]digestOp, len(ds))
	for i, d := range ds {
		ops[i] = digestOp{Name: d.Name, Kind: d.Kind, Table: d.Table, Key: d.Key,
			Columns: d.Columns, Filters: d.Filters, Order: d.Order, Limit: d.Limit, Guard: d.Guard}
		for _, f := range d.Input {
			ops[i].Input = append(ops[i].Input, digestField{Column: f.Column, Type: typeName(f.Type)})
		}
		for _, f := range d.Output {
			ops[i].Output = append(ops[i].Output, digestField{Column: f.Column, Type: typeName(f.Type)})
		}
	}
	b, err := json.Marshal(ops)
	if err != nil {
		return "", fmt.Errorf("%w: digest: %v", ErrCatalog, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

var (
	identRE  = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	opNameRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
)

func validIdent(s string) bool { return len(s) > 0 && len(s) <= 63 && identRE.MatchString(s) }

func typeName(t reflect.Type) string {
	if t == nil {
		return ""
	}
	if t.PkgPath() != "" || t.Name() != "" {
		if t.PkgPath() == "" {
			return t.Name()
		}
		return t.PkgPath() + "." + t.Name()
	}
	return t.String()
}

func cloneFields(in []Field) []Field { return slices.Clone(in) }

func compileOperation(s operationSpec) (Descriptor, error) {
	bad := func(format string, a ...any) (Descriptor, error) {
		return Descriptor{}, fmt.Errorf("%w: %s", ErrCatalog, fmt.Sprintf(format, a...))
	}
	if !opNameRE.MatchString(s.name) {
		return bad("operation name %q is not a name of [A-Za-z][A-Za-z0-9_-]*", s.name)
	}
	switch s.kind {
	case KindInsert, KindUpsert, KindGet, KindUpdate, KindGuardedUpdate, KindDelete, KindList, KindCount:
	default:
		return bad("%s: unknown operation kind %q", s.name, s.kind)
	}
	if !validIdent(s.table) {
		return bad("%s: table %q is not a lowercase SQL identifier of at most 63 bytes", s.name, s.table)
	}
	if s.in == nil || s.out == nil {
		return bad("%s: input and output types are required", s.name)
	}
	in, err := fieldsOf(s.in, "input")
	if err != nil {
		return bad("%s: %v", s.name, err)
	}
	var out []Field
	if s.kind == KindCount {
		if s.out != reflect.TypeFor[int64]() {
			return bad("%s: count output must be int64, got %v", s.name, s.out)
		}
	} else {
		out, err = fieldsOf(s.out, "output")
		if err != nil {
			return bad("%s: %v", s.name, err)
		}
	}
	inByCol := map[string]Field{}
	for _, f := range in {
		inByCol[f.Column] = f
	}
	outByCol := map[string]bool{}
	for _, f := range out {
		outByCol[f.Column] = true
	}
	requireIn := func(what string, cols []string) error {
		if len(cols) == 0 {
			return fmt.Errorf("%s: no %s columns", s.name, what)
		}
		seen := map[string]bool{}
		for _, col := range cols {
			if !validIdent(col) {
				return fmt.Errorf("%s: %s column %q is not a lowercase SQL identifier of at most 63 bytes", s.name, what, col)
			}
			if seen[col] {
				return fmt.Errorf("%s: %s column %q is repeated", s.name, what, col)
			}
			seen[col] = true
			if _, ok := inByCol[col]; !ok {
				return fmt.Errorf("%s: %s column %q has no input field mapped to it", s.name, what, col)
			}
		}
		return nil
	}
	requireFilters := func() error {
		seen := map[string]bool{}
		for _, f := range s.filters {
			if seen[f.Column] {
				return fmt.Errorf("%s: filter column %q is repeated, and a column has one input field for its value", s.name, f.Column)
			}
			seen[f.Column] = true
			if !validIdent(f.Column) {
				return fmt.Errorf("%s: filter column %q is not a lowercase SQL identifier of at most 63 bytes", s.name, f.Column)
			}
			switch f.Op {
			case FilterEqual, FilterLess, FilterLessOrEqual, FilterGreater, FilterGreaterOrEqual:
			default:
				return fmt.Errorf("%s: filter %q has unknown operation %q", s.name, f.Column, f.Op)
			}
			if _, ok := inByCol[f.Column]; !ok {
				return fmt.Errorf("%s: filter column %q has no input field mapped to it", s.name, f.Column)
			}
		}
		return nil
	}
	desc := Descriptor{Name: s.name, Kind: s.kind, Table: s.table, Limit: s.limit,
		InputType: s.in, OutputType: s.out, Input: cloneFields(in), Output: cloneFields(out)}
	switch s.kind {
	case KindInsert:
		if len(in) == 0 {
			return bad("%s: insert input struct has no mapped fields", s.name)
		}
	case KindUpsert:
		if err := requireIn("key", s.key); err != nil {
			return bad("%v", err)
		}
		if len(in) == len(s.key) {
			return bad("%s: upsert has no non-key input column to update", s.name)
		}
		desc.Key = slices.Clone(s.key)
	case KindGet:
		if err := requireIn("key", s.key); err != nil {
			return bad("%v", err)
		}
		if len(out) == 0 {
			return bad("%s: get output struct has no mapped fields", s.name)
		}
		desc.Key = slices.Clone(s.key)
	case KindUpdate:
		if err := requireIn("key", s.key); err != nil {
			return bad("%v", err)
		}
		if err := requireIn("update", s.columns); err != nil {
			return bad("%v", err)
		}
		for _, c := range s.columns {
			if slices.Contains(s.key, c) {
				return bad("%s: update column %q repeats the key", s.name, c)
			}
		}
		desc.Key, desc.Columns = slices.Clone(s.key), slices.Clone(s.columns)
	case KindGuardedUpdate:
		if err := requireIn("key", s.key); err != nil {
			return bad("%v", err)
		}
		if s.guard == nil {
			return bad("%s: guarded update has no guard", s.name)
		}
		if !validIdent(s.guard.Column) || !validIdent(s.guard.Bound) {
			return bad("%s: guard columns %q and %q are not lowercase SQL identifiers of at most 63 bytes", s.name, s.guard.Column, s.guard.Bound)
		}
		if s.guard.Column == s.guard.Bound {
			return bad("%s: guard column and bound column are both %q", s.name, s.guard.Column)
		}
		if _, ok := inByCol[s.guard.Column]; !ok {
			return bad("%s: guard column %q has no input field mapped to it", s.name, s.guard.Column)
		}
		desc.Key = slices.Clone(s.key)
		g := *s.guard
		desc.Guard = &g
	case KindDelete:
		if err := requireIn("key", s.key); err != nil {
			return bad("%v", err)
		}
		desc.Key = slices.Clone(s.key)
	case KindList:
		if err := requireFilters(); err != nil {
			return bad("%v", err)
		}
		if len(out) == 0 {
			return bad("%s: list output struct has no mapped fields", s.name)
		}
		if len(s.order) == 0 {
			return bad("%s: list has no order", s.name)
		}
		for _, o := range s.order {
			if !validIdent(o.Column) {
				return bad("%s: order column %q is not a lowercase SQL identifier of at most 63 bytes", s.name, o.Column)
			}
			if !outByCol[o.Column] {
				if _, ok := inByCol[o.Column]; !ok {
					return bad("%s: order column %q is not a declared column of the operation", s.name, o.Column)
				}
			}
		}
		if s.limit <= 0 {
			return bad("%s: list limit %d is not positive", s.name, s.limit)
		}
		desc.Filters = slices.Clone(s.filters)
		desc.Order = slices.Clone(s.order)
	case KindCount:
		if err := requireFilters(); err != nil {
			return bad("%v", err)
		}
		desc.Filters = slices.Clone(s.filters)
	}
	return desc, nil
}

func fieldsOf(t reflect.Type, role string) ([]Field, error) {
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("%s type %v is not a struct", role, t)
	}
	seen := map[string]bool{}
	var out []Field
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		tag := sf.Tag.Get("sql")
		if tag == "" {
			return nil, fmt.Errorf("%s field %s has no sql tag", role, sf.Name)
		}
		if !validIdent(tag) {
			return nil, fmt.Errorf("%s field %s maps to column %q, not a lowercase SQL identifier of at most 63 bytes", role, sf.Name, tag)
		}
		if seen[tag] {
			return nil, fmt.Errorf("%s column %q is mapped by more than one field", role, tag)
		}
		seen[tag] = true
		if role == "input" && tag == "tenant_id" {
			return nil, fmt.Errorf("input field %s maps to tenant_id, which only the transaction's handle writes", sf.Name)
		}
		switch sf.Type.Kind() {
		case reflect.Interface, reflect.Chan, reflect.Func, reflect.Map, reflect.UnsafePointer:
			return nil, fmt.Errorf("%s field %s has unsupported type %v", role, sf.Name, sf.Type)
		}
		out = append(out, Field{Name: sf.Name, Index: i, Column: tag, Type: sf.Type})
	}
	return out, nil
}
