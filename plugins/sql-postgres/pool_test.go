// SPDX-License-Identifier: Apache-2.0

package sqlpostgres_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/internal/sqlsite"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// TestRolePoolIsResetOnSchemaNotice drops a plugin role and makes it again, as a purge and a
// second install do. A session that had the old role set can do nothing under the new one
// of that name, so the pool that a participant holds gets new sessions once the leader
// notifies the schema (ADR-064 decisions 8 and 23).
func TestRolePoolIsResetOnSchemaNotice(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("set AIOPS_TEST_DSN to run this case on PostgreSQL")
	}
	site := sqlsite.Mount(t)
	m := conformance.Module{Name: "again", Version: 1, Files: []string{"CREATE TABLE entries (tenant_id text NOT NULL, id text NOT NULL)"}}
	if err := site.Provision(t, m); err != nil {
		t.Fatal(err)
	}
	var drv driver.Driver
	on := site.Mount(t, m, kernel.Define(kernel.Plugin{ID: "aiops/again", Inject: []kernel.Dep{kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error { drv = driver.DriverKey.Of(c); return nil }}))
	if err := on.Consumer.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	pool, err := drv.Pool(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	count := func() (n int, err error) {
		err = pool.QueryRow(t.Context(), "SELECT count(*) FROM entries").Scan(&n)
		return n, err
	}
	if _, err := count(); err != nil {
		t.Fatal(err)
	}
	admin, err := pgx.Connect(t.Context(), site.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	exec := func(q string) {
		t.Helper()
		if _, err := admin.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	again := func() {
		t.Helper()
		exec("DROP SCHEMA again CASCADE; DROP ROLE " + site.Prefix + "p_again; DROP ROLE " + site.Prefix + "m_again")
		if err := site.Provision(t, m); err != nil { // its last transaction notifies the schema
			t.Fatal(err)
		}
	}
	heals := func(when string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if _, err = count(); err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the pool after the role was made again %s: %v", when, err)
			}
		}
	}
	again()
	heals("with a listener")
	// The row hears nothing of what is notified while its listener is away.
	login := site.Prefix + "s_runtime_login"
	exec("ALTER ROLE " + login + " NOLOGIN")
	exec("SELECT pg_terminate_backend(pid, 3000) FROM pg_stat_activity WHERE usename = '" + login + "' AND query LIKE 'LISTEN%'")
	again()
	if _, err := count(); err == nil {
		t.Fatal("the pool has a session of the new role, so the case shows nothing")
	}
	exec("ALTER ROLE " + login + " LOGIN")
	heals("with no listener")
}
