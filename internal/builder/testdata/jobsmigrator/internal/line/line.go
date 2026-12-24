// SPDX-License-Identifier: Apache-2.0

// Package line stands for the library of a provider of jobs: it has a migration line of its
// own, which it records in a table of its own, as the libraries of job queues do.
package line

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Name is the migration line and Version its last version.
const (
	Name    = "line"
	Version = 2
)

// Migrate brings the tables of the current schema to the version target and, at the last
// one, grants role what Register needs. The tables hold no tenant, so the schema has neither
// tenant_id nor row-level security, which an applier of SQL files would refuse.
func Migrate(ctx context.Context, tx pgx.Tx, target int, role string) error {
	if _, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS line_migration (version integer PRIMARY KEY)"); err != nil {
		return err
	}
	var at int
	if err := tx.QueryRow(ctx, "SELECT coalesce(max(version), 0) FROM line_migration").Scan(&at); err != nil {
		return err
	}
	for ; at < target; at++ {
		var step string
		switch at + 1 {
		case 1:
			step = "CREATE TABLE line_worker (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, started timestamptz NOT NULL DEFAULT now())"
		case 2:
			step = "ALTER TABLE line_worker ADD COLUMN line integer NOT NULL DEFAULT 2"
		default:
			return fmt.Errorf("line: no version %d", at+1)
		}
		if _, err := tx.Exec(ctx, step); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO line_migration (version) VALUES ($1)", at+1); err != nil {
			return err
		}
	}
	if target < Version {
		return nil
	}
	var schema string
	if err := tx.QueryRow(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		return err
	}
	s, r := pgx.Identifier{schema}.Sanitize(), pgx.Identifier{role}.Sanitize()
	_, err := tx.Exec(ctx, "GRANT USAGE ON SCHEMA "+s+" TO "+r+"; GRANT SELECT, INSERT ON line_worker TO "+r+"; GRANT SELECT ON line_migration TO "+r)
	return err
}

// Register writes a worker into the tables, at the version that this package needs.
func Register(ctx context.Context, tx pgx.Tx) error {
	var at int
	if err := tx.QueryRow(ctx, "SELECT max(version) FROM line_migration").Scan(&at); err != nil {
		return err
	}
	if at != Version {
		return fmt.Errorf("line: the tables have version %d, want %d", at, Version)
	}
	_, err := tx.Exec(ctx, "INSERT INTO line_worker DEFAULT VALUES")
	return err
}
