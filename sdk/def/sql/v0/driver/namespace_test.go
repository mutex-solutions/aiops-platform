// SPDX-License-Identifier: Apache-2.0

package driver_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// memorySQL is the migrationSql of the in-memory fake, which has no transaction to give.
type memorySQL struct{ calls int }

func (m *memorySQL) RoleTx(_ context.Context, fn func(pgx.Tx) error) error {
	m.calls++
	return fn(nil)
}

func (m *memorySQL) MigrationTx(ctx context.Context, _ string, fn func(pgx.Tx) error) error {
	return m.RoleTx(ctx, fn)
}

func toyNamespace(tables, functions string) durable.Namespace {
	return durable.Namespace{Key: durable.Key, Name: "toy", Version: 1, Steps: []durable.NamespaceStep{{Tables: tables, Functions: functions}}}
}

// Before anything is made, each file of a namespace is held to what it may do: the owner
// makes the tables and the writer role functions alone (ADR-064 decision 12).
func TestApplyNamespaceRefusesAStep(t *testing.T) {
	const table, function = "CREATE TABLE t (tenant_id text)", "-- f\nCREATE OR REPLACE FUNCTION toy.f() RETURNS int LANGUAGE sql AS $$ DROP TABLE t; SELECT 1 $$;\n"
	for _, c := range []struct{ name, tables, functions, want string }{
		{"a role switch among the tables", table + "; SET ROLE other", function, "switches role"},
		{"a table of the writer role", table, function + "CREATE TABLE mine (id int)", "no CREATE OR REPLACE FUNCTION"},
		{"a right given by the writer role", table, "GRANT EXECUTE ON FUNCTION toy.f() TO PUBLIC;" + function, "no CREATE OR REPLACE FUNCTION"},
		{"a function that replaces none", table, "CREATE FUNCTION toy.g() RETURNS int LANGUAGE sql AS 'SELECT 1'", "no CREATE OR REPLACE FUNCTION"},
	} {
		m := &memorySQL{}
		_, err := driver.ApplyNamespace(t.Context(), m, "site_", toyNamespace(c.tables, c.functions))
		if !errors.Is(err, driver.ErrMigration) || !strings.Contains(err.Error(), c.want) || m.calls != 0 {
			t.Errorf("%s: %v after %d transactions, want %q before any", c.name, err, m.calls, c.want)
		}
	}
	m, ns := &memorySQL{}, toyNamespace(table, function)
	if v, err := driver.ApplyNamespace(t.Context(), m, "site_", ns); v != 1 || err != nil {
		t.Errorf("ApplyNamespace in memory = %d, %v; want the declared version", v, err)
	}
	p := driver.Provider{Role: "site_p_a", MaintenanceRole: "site_m_a"}
	if err := errors.Join(driver.GrantNamespace(t.Context(), m, "site_", ns, p), driver.RevokeNamespace(t.Context(), m, "site_", ns, p)); err != nil {
		t.Errorf("rights in memory: %v", err)
	}
	ns.Name = ""
	if err := errors.Join(driver.GrantNamespace(t.Context(), m, "site_", ns, p), driver.RevokeNamespace(t.Context(), m, "site_", ns, p)); !errors.Is(err, durable.ErrSpec) {
		t.Errorf("rights in a namespace with no name = %v, want ErrSpec", err)
	}
}
