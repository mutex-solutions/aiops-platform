// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// catalogColumnsQuery and catalogIndexesQuery read what an operation may name, under any
// role: the columns of each table, with whether each is a number, and the columns of each
// index that serves as a conflict target.
const (
	catalogColumnsQuery = `SELECT c.relname, a.attname, a.atttypid = ANY ('{int2,int4,int8,numeric,float4,float8}'::regtype[])
 FROM pg_class c JOIN pg_attribute a ON a.attrelid = c.oid
 WHERE c.relnamespace = (SELECT oid FROM pg_namespace WHERE nspname = $1) AND c.relkind IN ('r','p') AND a.attnum > 0 AND NOT a.attisdropped`
	catalogIndexesQuery = `SELECT c.relname, ARRAY(SELECT a.attname::text FROM unnest(i.indkey[:i.indnkeyatts - 1]) AS k(n) JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = k.n)
 FROM pg_index i JOIN pg_class c ON c.oid = i.indrelid
 WHERE c.relnamespace = (SELECT oid FROM pg_namespace WHERE nspname = $1) AND i.indisunique AND i.indisvalid AND i.indimmediate AND i.indpred IS NULL AND i.indexprs IS NULL`
)

// CheckCatalog refuses an operation that the applied schema cannot run (ADR-064 decisions
// 20 and 43): one on a table or a column that is not there, a guard on a column that is no
// number, and an upsert without a unique index on exactly its key, which on a tenant table
// is within the tenant. The error names the operation, the table and the columns.
func CheckCatalog(ctx context.Context, tx pgx.Tx, schema string, ds []sql.Descriptor, platformTables []string) error {
	if len(ds) == 0 {
		return nil
	}
	columns := map[string]map[string]bool{} // by table, whether each column is a number
	var table, column string
	var number bool
	rows, err := tx.Query(ctx, catalogColumnsQuery, schema)
	if err != nil {
		return err
	}
	if _, err := pgx.ForEachRow(rows, []any{&table, &column, &number}, func() error {
		if columns[table] == nil {
			columns[table] = map[string]bool{}
		}
		columns[table][column] = number
		return nil
	}); err != nil {
		return err
	}
	unique := map[string][][]string{}
	var key []string
	if rows, err = tx.Query(ctx, catalogIndexesQuery, schema); err != nil {
		return err
	}
	if _, err := pgx.ForEachRow(rows, []any{&table, &key}, func() error {
		unique[table] = append(unique[table], slices.Sorted(slices.Values(key)))
		return nil
	}); err != nil {
		return err
	}
	for _, d := range ds {
		bad := func(format string, a ...any) error {
			return fmt.Errorf("%w: operation %s on table %s of schema %s: %s", sql.ErrCatalog, d.Name, d.Table, schema, fmt.Sprintf(format, a...))
		}
		has, ok := columns[d.Table]
		if !ok {
			return bad("the schema has no such table")
		}
		for _, c := range columnsOf(d, slices.Contains(platformTables, d.Table)) {
			if _, ok := has[c]; !ok {
				return bad("the table has no column %s", c)
			}
		}
		if d.Guard != nil {
			for _, c := range []string{d.Guard.Column, d.Guard.Bound} {
				if !has[c] {
					return bad("the guard column %s is not a number", c)
				}
			}
		}
		if d.Kind == sql.KindUpsert {
			want := slices.Clone(d.Key)
			if !slices.Contains(platformTables, d.Table) {
				want = append(want, "tenant_id")
			}
			slices.Sort(want)
			if !slices.ContainsFunc(unique[d.Table], func(have []string) bool { return slices.Equal(have, want) }) {
				return bad("no unique index on exactly (%s)", strings.Join(want, ", "))
			}
		}
	}
	return nil
}

// columnsOf lists every column that the statement of d names. Key, set, filter and guarded
// columns are inputs, and an order names an input or an output.
func columnsOf(d sql.Descriptor, platform bool) []string {
	var out []string
	for _, f := range slices.Concat(d.Input, d.Output) {
		out = append(out, f.Column)
	}
	if d.Guard != nil {
		out = append(out, d.Guard.Bound)
	}
	if !platform && (d.Kind == sql.KindInsert || d.Kind == sql.KindUpsert) {
		out = append(out, "tenant_id")
	}
	return out
}

// Checked is begin for ApplySchema with the catalog of the schema: the transaction that
// leaves the schema at the version of src, or finds it there, refuses a catalog that it
// cannot run and so rolls that version back.
func Checked(ctx context.Context, begin func(func(pgx.Tx) error) error, spec SchemaSpec, src Source, catalog sql.Catalog) func(func(pgx.Tx) error) error {
	return func(fn func(pgx.Tx) error) error {
		return begin(func(tx pgx.Tx) error {
			if err := fn(tx); err != nil || tx == nil { // nil: the in-memory SQL fake
				return err
			}
			if at, _, _, err := PGXSession(tx).AppliedVersion(ctx, spec.Name); err != nil || at < src.Version {
				return err
			}
			ds, err := catalog.Descriptors()
			if err != nil {
				return err
			}
			return CheckCatalog(ctx, tx, spec.Name, ds, spec.PlatformTables)
		})
	}
}

// Plans keeps the plan of each catalog that was checked against an applied schema. The zero
// value is ready for use.
type Plans struct {
	mu   sync.Mutex
	made map[planKey]*Plan
}

type planKey struct {
	schema, digest string
	version        int
}

// Get returns the plan of a catalog. The first call for a version of the schema compiles it
// and checks it in tx; a refusal is not kept.
func (p *Plans) Get(ctx context.Context, tx pgx.Tx, schema string, version int, catalog sql.Catalog, digest string, platformTables []string) (*Plan, error) {
	key := planKey{schema, digest, version}
	p.mu.Lock()
	plan := p.made[key]
	p.mu.Unlock()
	if plan != nil {
		return plan, nil
	}
	plan, err := Compile(catalog, digest, platformTables)
	if err != nil {
		return nil, err
	}
	ds, err := catalog.Descriptors()
	if err != nil {
		return nil, err
	}
	if err := CheckCatalog(ctx, tx, schema, ds, platformTables); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.made == nil {
		p.made = map[planKey]*Plan{}
	}
	p.made[key] = plan
	return plan, nil
}
