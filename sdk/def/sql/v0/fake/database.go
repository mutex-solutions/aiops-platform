// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Database is a throwaway database on a server, and the prefix of every role that is made
// for it. Roles are objects of the whole server, so two databases there share no prefix
// (ADR-064 decision 8, "Isolation of throwaway engines").
type Database struct{ ServerDSN, DSN, Name, RolePrefix string }

// NewDatabase draws both names from random and creates the database on the server of dsn.
func NewDatabase(ctx context.Context, dsn string, random io.Reader) (*Database, error) {
	name, prefix, err := drawNames(random)
	if err != nil {
		return nil, err
	}
	d := &Database{ServerDSN: dsn, Name: name, RolePrefix: prefix}
	if d.DSN, err = databaseDSN(dsn, name); err != nil {
		return nil, err
	}
	err = d.onServer(ctx, func(conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "CREATE DATABASE "+quote(name))
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("sql fake: create database %s: %w", name, err)
	}
	return d, nil
}

// Drop ends the sessions of the database and drops it with every role of its prefix.
func (d *Database) Drop(ctx context.Context) error {
	return d.onServer(ctx, func(conn *pgx.Conn) error {
		_, _ = conn.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, d.Name)
		var errs []error
		if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+quote(d.Name)); err != nil {
			errs = append(errs, fmt.Errorf("sql fake: drop database %s: %w", d.Name, err))
		}
		rows, _ := conn.Query(ctx, `SELECT rolname FROM pg_roles WHERE starts_with(rolname, $1) ORDER BY rolname`, d.RolePrefix)
		roles, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			errs = append(errs, fmt.Errorf("sql fake: list roles of %s: %w", d.RolePrefix, err))
		}
		for _, role := range roles {
			if _, err := conn.Exec(ctx, "DROP ROLE IF EXISTS "+quote(role)); err != nil {
				errs = append(errs, fmt.Errorf("sql fake: drop role %s: %w", role, err))
			}
		}
		return errors.Join(errs...)
	})
}

func (d *Database) onServer(ctx context.Context, fn func(*pgx.Conn) error) error {
	conn, err := pgx.Connect(ctx, d.ServerDSN)
	if err != nil {
		return fmt.Errorf("sql fake: connect to the PostgreSQL server: %w", err)
	}
	defer conn.Close(ctx)
	return fn(conn)
}

func drawNames(r io.Reader) (database, prefix string, err error) {
	var b [14]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", "", fmt.Errorf("sql fake: draw names: %w", err)
	}
	return "aiops_sqlfake_" + hex.EncodeToString(b[:8]), "sf" + hex.EncodeToString(b[8:]) + "_", nil
}

var dbnameRE = regexp.MustCompile(`(^|\s)dbname=[^\s]*`)

func databaseDSN(dsn, database string) (string, error) {
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		u.Path = "/" + database
		return u.String(), nil
	}
	if !strings.Contains(dsn, "=") {
		return "", fmt.Errorf("sql fake: %q is neither a postgres URL nor a keyword/value DSN", dsn)
	}
	if dbnameRE.MatchString(dsn) {
		return dbnameRE.ReplaceAllString(dsn, "${1}dbname="+database), nil
	}
	return dsn + " dbname=" + database, nil
}
