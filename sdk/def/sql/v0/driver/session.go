// SPDX-License-Identifier: Apache-2.0
package driver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// PGXSession adapts a pgx transaction to Session (ADR-064 decision 27).
func PGXSession(tx pgx.Tx) Session { return pgxSession{tx: tx} }

type pgxSession struct{ tx pgx.Tx }

func (s pgxSession) Exec(ctx context.Context, q string, args ...any) error {
	_, err := s.tx.Exec(ctx, q, args...)
	return err
}
func (s pgxSession) AppliedVersion(ctx context.Context, schema string) (int, string, bool, error) {
	q, err := ReadVersionSQL(schema)
	if err != nil {
		return 0, "", false, err
	}
	var exists bool
	if err := s.tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", schema+"."+VersionTable).Scan(&exists); err != nil {
		return 0, "", false, err
	}
	if !exists {
		return 0, "", false, nil
	}
	var version int
	var digest string
	err = s.tx.QueryRow(ctx, q).Scan(&version, &digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, err
	}
	return version, digest, true, nil
}
func (s pgxSession) Tables(ctx context.Context, schema string) ([]TableState, error) {
	rows, err := s.tx.Query(ctx, CatalogTablesQuery, schema)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TableState
	for rows.Next() {
		var t TableState
		if err := rows.Scan(&t.ID, &t.Name, &t.Partition, &t.RowSecurity, &t.ForceRowSecurity, &t.HasTenantID); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
func (s pgxSession) Policies(ctx context.Context, schema string) ([]PolicyState, error) {
	rows, err := s.tx.Query(ctx, CatalogPoliciesQuery, schema)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PolicyState
	for rows.Next() {
		var p PolicyState
		if err := rows.Scan(&p.Table, &p.Name, &p.Command, &p.Permissive, &p.Roles, &p.Using, &p.WithCheck); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s pgxSession) Functions(ctx context.Context, schema string) (has bool, err error) {
	err = s.tx.QueryRow(ctx, CatalogFunctionsQuery, schema).Scan(&has)
	return has, err
}

func (s pgxSession) Views(ctx context.Context, schema, reader string) (names []string, err error) {
	if err = s.tx.QueryRow(ctx, CatalogViewsQuery, schema, reader).Scan(&names); err != nil || len(names) == 0 {
		return nil, err
	}
	var open []string
	if err := s.tx.QueryRow(ctx, CatalogOpenViewsQuery, schema).Scan(&open); err != nil {
		return nil, err
	}
	if len(open) > 0 {
		return nil, fmt.Errorf("%w: the dashboards read each view of a schema, and %s reads a table that no tenant policy protects, or calls a function that is not of PostgreSQL", ErrRLS, strings.Join(open, ", "))
	}
	return names, nil
}

// staticTx lends a migration transaction to a static migrator as the sql.Tx that it takes:
// it carries no tenant, and Pgx gives the raw transaction, as sqlDriver.Pgx does.
type staticTx struct {
	tx              pgx.Tx
	after, rollback []func()
}

func (t *staticTx) Pgx() pgx.Tx            { return t.tx }
func (t *staticTx) Tenant() tenants.Handle { return tenants.Handle{} }

func (t *staticTx) AfterCommit(fn func()) {
	if fn != nil {
		t.after = append(t.after, fn)
	}
}

func (t *staticTx) OnRollback(fn func()) {
	if fn != nil {
		t.rollback = append(t.rollback, fn)
	}
}

// finish runs the callbacks of the transaction's end, those of a rollback in reverse.
func (t *staticTx) finish(committed bool) {
	fns := t.after
	if !committed {
		fns = t.rollback
		slices.Reverse(fns)
	}
	for _, fn := range fns {
		fn()
	}
}
