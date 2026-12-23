// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// New is on the engine as well (ADR-064 decision 8): each activation has a throwaway
// database, with the logins of the bootstrap under a role prefix of its own, on the server
// that AIOPS_TEST_DSN names, and nothing of it is left when the activation ends.
func TestNewRunsOnTheServerOfTheVariable(t *testing.T) {
	server := sqlfake.New(t).ServerDSN
	t.Setenv("AIOPS_TEST_DSN", server)
	ctx := t.Context()
	admin, err := pgx.Connect(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	_, p := fake.New()
	root := kerneltest.New(t)
	provider := root.Plugin(p, nil)
	if err := provider.Await(ctx); err != nil {
		t.Fatal(err)
	}
	var db driver.Driver
	var logins driver.MigrationSQL
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "t/user", Inject: []kernel.Dep{kernel.Need(driver.DriverKey), kernel.Need(driver.MigrationKey)},
		Apply: func(c *kernel.Context, _ any) error {
			db, logins = driver.DriverKey.Of(c), driver.MigrationKey.Of(c)
			return nil
		}}))
	var database, login string
	if err := db.InTx(ctx, func(tx sql.Tx) error {
		raw := db.Pgx(tx)
		if raw == nil {
			t.Fatal("the transaction is of no database")
		}
		return raw.QueryRow(ctx, "SELECT current_database(), session_user").Scan(&database, &login)
	}); err != nil {
		t.Fatal(err)
	}
	if err := logins.MigrationTx(ctx, "notes", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "CREATE TABLE note (id text)")
		return err
	}); err != nil {
		t.Errorf("a migration transaction: %v", err)
	}
	left := func() (n int) {
		t.Helper()
		prefix := strings.TrimSuffix(login, "s_"+driver.PrincipalRuntimeLogin)
		if err := admin.QueryRow(ctx, `SELECT (SELECT count(*) FROM pg_database WHERE datname = $1) + (SELECT count(*) FROM pg_roles WHERE starts_with(rolname, $2))`,
			database, prefix).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if left() < 2 {
		t.Fatalf("the server holds no database %s of the login %s", database, login)
	}
	if err := provider.Dispose(ctx); err != nil {
		t.Fatal(err)
	}
	_ = provider.Await(ctx)
	if n := left(); n != 0 {
		t.Errorf("%d databases and roles of the fake stay on the server", n)
	}
}

// With no server the activation fails and names the variable, and the package that finds
// an engine of its own. It never falls to a stand-in for the database.
func TestNewWithNoServerNamesTheVariable(t *testing.T) {
	t.Setenv("AIOPS_TEST_DSN", "")
	_, p := fake.New()
	err := kerneltest.New(t).Plugin(p, nil).Await(context.WithoutCancel(t.Context()))
	if err == nil || !strings.Contains(err.Error(), "AIOPS_TEST_DSN") || !strings.Contains(err.Error(), "sdk/testkit/sqlfake") {
		t.Errorf("the activation = %v", err)
	}
}
