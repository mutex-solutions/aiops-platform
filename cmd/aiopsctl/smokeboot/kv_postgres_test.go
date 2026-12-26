// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mutex-solutions/aiops-platform/plugins/durable"
	kvpostgres "github.com/mutex-solutions/aiops-platform/plugins/kv-postgres"
	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/conformance"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// kvSite is kv-postgres on the real chain: durable expands its schema and those of the two
// plugins of the suite through sql-platform, each with a role of its own, and sql-postgres
// serves them.
type kvSite struct {
	*pgSite
	env *conformance.Env
}

func newKVSite(t *testing.T, sweepEvery time.Duration) *kvSite {
	t.Helper()
	s := &kvSite{pgSite: openSite(t)}
	comp, compPlugin := compositionfake.New()
	_, tenantsPlugin := tenantsfake.New()
	kerneltest.Mount(s.root, compPlugin, tenantsPlugin)
	site := conformance.NewSite(t, s.root)

	// What the manifest of a plugin of the suite would say.
	type none struct{}
	caller, err := plugin.DurableModule(plugin.Define(plugin.Spec[none]{ID: conformance.One, Apply: func(*kernel.Context, *none) error { return nil },
		Durable: sd.Spec{KV: true, Schema: &sd.Schema{Version: 1, Catalog: conformance.Catalog,
			Migrations: []sd.Migration{{Version: 1, Kind: sd.MigrationExpand, SQL: conformance.TableSQL}}}}}))
	if err != nil {
		t.Fatal(err)
	}
	rows, others := site.Table(""), s.launcher.TableFn
	s.launcher.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
		info, _ := rows(e, origin)
		switch info.ID {
		case "":
			return others(e, origin)
		case conformance.One, conformance.Two:
			info.Durable = caller
		}
		return info, true
	}
	s.launcher.SchemasFn = func(e kernel.Entry, origin string) (launch.Schema, bool) {
		info, ok := s.launcher.TableFn(e, origin)
		return launch.Schema{Migrations: info.Durable.Migrations, Migrator: info.Durable.Migrator}, ok
	}
	provider := moduleOf(t, kvpostgres.Plugin)
	mounted := map[string]launch.MountedModule{conformance.One: {Entry: site.Entry(conformance.One)}, conformance.Two: {Entry: site.Entry(conformance.Two)}}
	// durable expands the schema of kv-postgres before the row mounts, so a row of its own
	// entry stands for it.
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/row", Apply: func(c *kernel.Context, _ any) error {
		e, _ := kernel.EntryOf(c)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.modules[e], mounted[kvpostgres.ID] = provider, launch.MountedModule{Entry: e}
		return nil
	}}))
	s.launcher.MountedFn = func() map[string]launch.MountedModule { return maps.Clone(mounted) }
	var composed []composition.Row
	for id := range mounted {
		composed = append(composed, composition.Row{ID: id, Plugin: id, State: kernel.Pending})
	}
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess}) // which a purge reads
	comp.Mount(composition.ScopeProcess, composed)

	if err := ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	dsn := func(principal string) string {
		v, err := BootstrapDSN(s.db.DSN, s.db.RolePrefix, principal)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if err := s.root.Plugin(sqlplatform.Plugin, map[string]any{"platformDsn": dsn(driver.PrincipalPlatformLogin), "migrationDsn": dsn(driver.PrincipalMigrationLogin),
		"roleAdminDsn": dsn(driver.PrincipalRoleAdmin), "rolePrefix": s.db.RolePrefix}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.mountPostgres()
	s.mount(durable.NewWithMemory(durable.NewMemory()), map[string]any{"rolePrefix": s.db.RolePrefix}, moduleOf(t, durable.Plugin))

	cfg := map[string]any{}
	if sweepEvery != 0 {
		cfg["sweepEvery"] = sweepEvery.String()
	}
	s.mu.Lock()
	s.mounting = provider // the entry of the row, which the table meets first here
	s.mu.Unlock()
	p := site.Provider(t, s.launcher, kvpostgres.Plugin, cfg)

	var purge sd.Purge
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/purge", Inject: []kernel.Dep{kernel.Need(sd.PurgeKey)},
		Apply: func(c *kernel.Context, _ any) error { purge = sd.PurgeKey.Of(c); return nil }}))
	if err := s.root.Settle(t.Context()); err != nil { // the provider has declared its reconciler
		t.Fatal(err)
	}

	drv := driver.DriverKey.Of(p.Context)
	s.env = &conformance.Env{Provider: p, Consumer: site.SQLConsumer, Advance: time.Sleep,
		Purge: func(ctx context.Context, scope string) error {
			h, _ := tenants.FromContext(ctx)
			// The callers of the suite stay mounted, and a purge refuses the scope of a row: the
			// rows leave the composition for the call. The schema of a caller stays, since the
			// tenant default has a namespace of it as well (ADR-042 decision 6).
			comp.Mount(composition.ScopeProcess, nil)
			defer comp.Mount(composition.ScopeProcess, composed)
			_, err := purge.Purge(ctx, scope, h.Tenant())
			return err
		},
		CallerRows: func(ctx context.Context) (n int, err error) {
			err = drv.InTx(ctx, func(tx sql.Tx) error {
				return drv.Pgx(tx).QueryRow(ctx, "SELECT count(*) FROM entries").Scan(&n)
			})
			return n, err
		},
		ReadOutside: func(ctx context.Context) error {
			return drv.Maintain(ctx, func(tx sql.Tx) error {
				_, err := drv.Pgx(tx).Exec(ctx, "SELECT name FROM "+pgx.Identifier{derived(t, conformance.One), "conformance_state"}.Sanitize())
				if pg := (*pgconn.PgError)(nil); !errors.As(err, &pg) || pg.Code != "42501" {
					t.Errorf("a read of another schema by the role of the sweep = %v; want SQLSTATE 42501", err)
				}
				return err
			})
		}}
	return s
}

// TestKVPostgresSuiteOnDSN is the suite of kv on the real chain: the callers have roles and
// schemas of their own, and a purge goes through durablePurge.
func TestKVPostgresSuiteOnDSN(t *testing.T) {
	BesideOthers(t)
	needDSN(t)
	conformance.Run(t, func(t *testing.T, sweepEvery time.Duration) *conformance.Env { return newKVSite(t, sweepEvery).env })
}

// TestKVPostgresOnDSN holds what the suite cannot see of kv-postgres: forced row-level
// security, a sweep of more rows than one batch, one that passes over a row that a writer
// holds, and one that failed and runs again.
func TestKVPostgresOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	exec := func(s *kvSite, q string, args ...any) {
		t.Helper()
		if _, err := s.admin.Exec(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("sweep", func(t *testing.T) {
		s := newKVSite(t, 0)
		view, a := s.env.Consumer(t, conformance.One, "").KV, tenantsfake.As(t.Context(), "tenant-a")
		var secured, forced bool
		if err := s.admin.QueryRow(t.Context(), "SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = 'kv_postgres.entries'::regclass").Scan(&secured, &forced); err != nil || !secured || !forced {
			t.Errorf("row-level security of entries is %t, forced %t, %v", secured, forced, err)
		}
		exec(s, `INSERT INTO kv_postgres.entries SELECT 'tenant-' || i % 3, 'scope', 'k' || i, '', now() - interval '1 second' FROM generate_series(1, 25000) i`)
		if err := view.Set(a, "held", []byte("old"), time.Millisecond); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
		writer, err := s.admin.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = writer.Rollback(context.Background()) }()
		if _, err := writer.Exec(t.Context(), `UPDATE kv_postgres.entries SET value = 'new', expires_at = NULL WHERE key = 'held'`); err != nil {
			t.Fatal(err)
		}
		bound, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if n, err := view.Sweep(bound); err != nil || n != 25000 {
			t.Errorf("Sweep beside a writer = %d, %v; want every expired entry but the one that the writer holds", n, err)
		}
		if err := writer.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
		if n, err := view.Sweep(t.Context()); err != nil || n != 0 {
			t.Errorf("Sweep after the writer = %d, %v; want 0", n, err)
		}
		if got, ok, err := view.Get(a, "held"); err != nil || !ok || string(got) != "new" {
			t.Errorf("the entry of the writer = %q, %t, %v", got, ok, err)
		}
	})
	t.Run("retry", func(t *testing.T) {
		s := newKVSite(t, 20*time.Millisecond)
		role, err := driver.MaintenanceRole(s.db.RolePrefix, kvpostgres.ID)
		if err != nil {
			t.Fatal(err)
		}
		to := pgx.Identifier{role}.Sanitize()
		exec(s, "REVOKE DELETE ON kv_postgres.entries FROM "+to)
		var view kv.KV = s.env.Consumer(t, conformance.One, "").KV
		if err := view.Set(tenantsfake.As(t.Context(), "tenant-a"), "k", nil, time.Millisecond); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		if n := s.count("kv_postgres.entries"); n != 1 {
			t.Fatalf("a sweep with no right to delete left %d entries", n)
		}
		exec(s, "GRANT DELETE ON kv_postgres.entries TO "+to)
		s.until("sweep after the ones that failed", func() bool { return s.count("kv_postgres.entries") == 0 })
	})
}
