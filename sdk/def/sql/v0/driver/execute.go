// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// Plan holds only the operations of a schema's admitted catalog. It is shared
// by both PostgreSQL providers and the engine-backed fake.
type Plan struct {
	ops            map[string]execOp
	platformTables map[string]bool
}

type execOp struct {
	desc  sql.Descriptor
	stmt  Statement
	stamp bool
}

// Compile checks the code catalog against the declared digest before producing
// any executable statements. A platform table never receives a tenant stamp.
func Compile(catalog sql.Catalog, digest string, platformTables []string) (*Plan, error) {
	got, err := catalog.Digest()
	if err != nil {
		return nil, err
	}
	if digest != "" && digest != got {
		return nil, fmt.Errorf("%w: catalog digest mismatch", sql.ErrCatalog)
	}
	ds, err := catalog.Descriptors()
	if err != nil {
		return nil, err
	}
	p := &Plan{ops: make(map[string]execOp, len(ds)), platformTables: map[string]bool{}}
	for _, t := range platformTables {
		p.platformTables[t] = true
	}
	for _, d := range ds {
		stamp := !p.platformTables[d.Table] && (d.Kind == sql.KindInsert || d.Kind == sql.KindUpsert)
		st, err := generate(d, stamp)
		if err != nil {
			return nil, err
		}
		p.ops[d.Name] = execOp{desc: d, stmt: st, stamp: stamp}
	}
	return p, nil
}

func bindArgs(desc sql.Descriptor, stmt Statement, in any) ([]any, error) {
	v := reflect.ValueOf(in)
	if v.Kind() != reflect.Struct || v.Type() != desc.InputType {
		return nil, fmt.Errorf("%w: %s input is %T, want %v", sql.ErrCatalog, desc.Name, in, desc.InputType)
	}
	args := make([]any, len(stmt.Params))
	for i, p := range stmt.Params {
		if p.Field < 0 || p.Field >= v.NumField() {
			return nil, fmt.Errorf("%w: %s parameter %d has invalid field %d", sql.ErrCatalog, desc.Name, i, p.Field)
		}
		args[i] = v.Field(p.Field).Interface()
	}
	return args, nil
}

func newOutput(desc sql.Descriptor) reflect.Value {
	return reflect.New(desc.OutputType).Elem()
}

func scanDest(desc sql.Descriptor, out reflect.Value) []any {
	dest := make([]any, len(desc.Output))
	for i, f := range desc.Output {
		dest[i] = out.Field(f.Index).Addr().Interface()
	}
	return dest
}

func tenantWrite(kind sql.Kind) bool {
	switch kind {
	case sql.KindInsert, sql.KindUpsert, sql.KindUpdate, sql.KindGuardedUpdate, sql.KindDelete:
		return true
	}
	return false
}

// Execute binds and scans one operation. The handle belongs to the transaction,
// never to the context supplied for cancellation of this particular call. schema is the one
// that the statement runs in, and stands in its text: pgx prepares a statement once for a
// text and a connection, and the generated text names a table without its schema, so two
// plugins with a table of one name would share a statement of one of them.
func (plan *Plan) Execute(ctx context.Context, q pgx.Tx, schema string, tenant tenants.Handle, desc sql.Descriptor, in any) (any, error) {
	if plan == nil {
		return nil, fmt.Errorf("%w: transaction has no operation catalog", sql.ErrCatalog)
	}
	op, ok := plan.ops[desc.Name]
	if !ok {
		return nil, fmt.Errorf("%w: operation %q is not in the caller's catalog", sql.ErrCatalog, desc.Name)
	}
	if !reflect.DeepEqual(op.desc, desc) {
		return nil, fmt.Errorf("%w: operation %q does not match the admitted descriptor", sql.ErrCatalog, desc.Name)
	}
	if tenantWrite(desc.Kind) && tenant.Tenant() == "" && !plan.platformTables[desc.Table] {
		return nil, fmt.Errorf("%w: rule 4 refuses a write on tenant table %s without a handle", sql.ErrTenantRequired, desc.Table)
	}
	args, err := bindArgs(desc, op.stmt, in)
	if err != nil {
		return nil, err
	}
	stmtSQL := "/* " + schema + " */ " + op.stmt.SQL
	if op.stamp {
		args = append(args, tenant.Tenant())
	}
	if desc.Kind == sql.KindList {
		rows, err := q.Query(ctx, stmtSQL, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := reflect.MakeSlice(reflect.SliceOf(desc.OutputType), 0, 0)
		for rows.Next() {
			row := newOutput(desc)
			if err := rows.Scan(scanDest(desc, row)...); err != nil {
				return nil, err
			}
			out = reflect.Append(out, row)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return out.Interface(), nil
	}
	if desc.Kind == sql.KindCount {
		var n int64
		if err := q.QueryRow(ctx, stmtSQL, args...).Scan(&n); err != nil {
			return nil, err
		}
		return n, nil
	}
	out := newOutput(desc)
	if len(desc.Output) == 0 {
		tag, err := q.Exec(ctx, stmtSQL, args...)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 && desc.Kind != sql.KindInsert && desc.Kind != sql.KindUpsert {
			return nil, missing(desc)
		}
	} else if err := q.QueryRow(ctx, stmtSQL, args...).Scan(scanDest(desc, out)...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) && desc.Kind != sql.KindInsert && desc.Kind != sql.KindUpsert {
			return nil, missing(desc)
		}
		return nil, err
	}
	return out.Interface(), nil
}

func missing(desc sql.Descriptor) error {
	kind := sql.ErrNotFound
	if desc.Kind == sql.KindGuardedUpdate {
		kind = sql.ErrGuardNotHeld
	}
	return fmt.Errorf("%w: %s", kind, desc.Name)
}

// KernelDB names the database in the error of a call that got no connection to it, or that
// lost conn, the one it had, so that an outage reads as one wherever the error is printed
// (ADR-064 decision 8). For a password that is refused it says what a rotation takes. It
// leaves an answer of the database and an end of the call's own context as they are.
func KernelDB(err error, conn *pgx.Conn) error {
	var refused *pgconn.ConnectError
	lost := conn != nil && conn.IsClosed() && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
	if err == nil || errors.Is(err, context.Canceled) || !errors.As(err, &refused) && !lost {
		return err
	}
	var answer *pgconn.PgError
	if errors.As(err, &answer) && answer.Code == "28P01" {
		return fmt.Errorf("kernel-db: the password of a login is refused: a process reads it as it starts, so one that was rotated since takes a restart of the process: %w", err)
	}
	return fmt.Errorf("kernel-db: %w", err)
}
