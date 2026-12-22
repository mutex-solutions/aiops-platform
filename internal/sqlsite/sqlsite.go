// SPDX-License-Identifier: Apache-2.0

// Package sqlsite mounts the real provider pair of the sql keys, sql-postgres and
// sql-platform, for the suite of the sql definition (ADR-064 decision 8, its note of
// 2026-12-22). The suite needs both rows, and a plugin imports no other plugin, so the
// tests of the two share this package. No other code links it.
package sqlsite

import (
	"fmt"
	"net/url"
	"sync"
	"testing"

	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	sqlpostgres "github.com/mutex-solutions/aiops-platform/plugins/sql-postgres"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// Mount makes a site of the suite: a throwaway database of the server that
// AIOPS_TEST_DSN names, without which it fails, and one kernel with the launcher fake and
// the two rows, each on its own logins. sqlfake stands in for the durable leader alone.
func Mount(t *testing.T) conformance.Site {
	t.Helper()
	db := sqlfake.New(t)
	root := kerneltest.New(t)
	var providers []*kernel.Fiber
	var mu sync.Mutex
	var mounting launch.ModuleInfo
	modules := map[kernel.Entry]launch.ModuleInfo{}
	mount := func(p kernel.Plugin, cfg any) *kernel.Fiber {
		t.Helper()
		f := root.Plugin(p, cfg)
		if err := f.Await(t.Context()); err != nil {
			t.Fatalf("%s: %v", p.ID, err)
		}
		return f
	}
	// The rows start once the first schema made the logins that they connect as.
	rows := sync.OnceFunc(func() {
		launcher, p := launchfake.New()
		launcher.TableFn = func(e kernel.Entry, _ string) (launch.ModuleInfo, bool) {
			mu.Lock()
			defer mu.Unlock()
			// The availability check of a module asks before its Apply runs, and modules are
			// mounted one at a time, so an unknown entry is the one that is being mounted.
			if _, ok := modules[e]; !ok && mounting.ID != "" {
				modules[e] = mounting
			}
			info, ok := modules[e]
			return info, ok
		}
		launcher.AvailabilityRecheckFn = func(k kernel.AnyKey) error { return root.Notify(t.Context(), k) }
		mount(p, nil)
		login := func(principal string) string { return loginDSN(t, db, principal) }
		providers = []*kernel.Fiber{
			mount(sqlpostgres.Plugin, map[string]any{"dsn": login(driver.PrincipalRuntimeLogin), "rolePrefix": db.RolePrefix}),
			mount(sqlplatform.Plugin, map[string]any{"platformDsn": login(driver.PrincipalPlatformLogin), "migrationDsn": login(driver.PrincipalMigrationLogin),
				"roleAdminDsn": login(driver.PrincipalRoleAdmin), "rolePrefix": db.RolePrefix}),
		}
	})
	return conformance.Site{DSN: db.DSN, Server: db.ServerDSN, Prefix: db.RolePrefix,
		Provision: func(t *testing.T, m conformance.Module) error {
			_, _, err := db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: m.Name, Maintenance: true,
				PlatformTables: m.PlatformTables, Migrations: m.Migrations(), Catalog: m.Catalog})
			return err
		},
		Mount: func(t *testing.T, m conformance.Module, consumer kernel.Plugin) conformance.Mounted {
			t.Helper()
			rows()
			digest, err := m.Catalog.Digest()
			if err != nil {
				t.Fatal(err)
			}
			tables := make([]any, len(m.PlatformTables))
			for i, name := range m.PlatformTables {
				tables[i] = name
			}
			mu.Lock()
			mounting = launch.ModuleInfo{ID: consumer.ID, Scope: consumer.ID, Durable: launch.Durable{Catalog: m.Catalog, Entries: []any{
				map[string]any{"kind": "schema", "version": int64(m.Version), "catalog": digest, "platformTables": tables}}}}
			mu.Unlock()
			f := root.Plugin(consumer, nil)
			_ = root.Settle(t.Context()) // the entry is known before the next module mounts
			return conformance.Mounted{Root: root, Providers: providers, Consumer: f}
		}}
}

// loginDSN is the DSN of one principal of the bootstrap. The test server trusts it. Its
// pools are of four connections, since pgx sizes a pool by the CPUs of the machine and the
// suites of many packages share one server.
func loginDSN(t *testing.T, db *sqlfake.Bundle, principal string) string {
	t.Helper()
	role, err := db.BootstrapRole(principal)
	if err != nil {
		t.Fatal(err)
	}
	if u, err := url.Parse(db.DSN); err == nil && u.Scheme != "" {
		u.User = url.User(role)
		q := u.Query()
		q.Set("pool_max_conns", "4")
		u.RawQuery = q.Encode()
		return u.String()
	}
	return fmt.Sprintf("%s user=%s pool_max_conns=4", db.DSN, role)
}
