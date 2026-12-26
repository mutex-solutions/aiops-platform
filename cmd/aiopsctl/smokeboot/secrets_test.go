// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	configrefs "github.com/mutex-solutions/aiops-platform/plugins/config-refs"
	"github.com/mutex-solutions/aiops-platform/plugins/durable"
	keklocalfile "github.com/mutex-solutions/aiops-platform/plugins/kek-local-file"
	"github.com/mutex-solutions/aiops-platform/plugins/secrets"
	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	sqlpostgres "github.com/mutex-solutions/aiops-platform/plugins/sql-postgres"
	tenanthandle "github.com/mutex-solutions/aiops-platform/plugins/tenant-handle"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	refsdef "github.com/mutex-solutions/aiops-platform/sdk/def/configrefs/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/conformance"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// kekKey is a key of kek-local-file, 32 bytes that begin with first and are no text.
func kekKey(first byte) string {
	return string(first) + strings.Repeat("\x00\xff\xfe\x81", 7) + "\x80\r\n"
}

// secretsSite is the row of secrets on the real chain: durable expands its schema through
// sql-platform, sql-postgres serves it, kek-local-file wraps its keys, tenant-handle mints
// for its resolver and config-refs asks it. The chain and the directory are fakes:
// TestAdminAPIOnTheBinary runs the row beside the real ones.
type secretsSite struct {
	*pgSite
	*conformance.Env
	directory *tenantsfake.Fake
	rows      *compositionfake.Reader
	chain     *kernel.Fiber // of the fake of audit, which a test disposes that mounts the real one
}

// newSecretsSite makes the site. durable makes the namespaces of the plugins of more too, which the
// test mounts on it.
func newSecretsSite(t *testing.T, more ...kernel.Plugin) *secretsSite {
	t.Helper()
	s := &secretsSite{pgSite: openSite(t)}
	comp, compPlugin := compositionfake.New()
	s.rows = comp
	kerneltest.Mount(s.root, compPlugin)
	rows := conformance.NewRows(t, s.root)
	own := s.launcher.TableFn
	s.launcher.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
		if info, _ := rows.Table("")(e, origin); info.ID != "" {
			return info, true
		}
		return own(e, origin)
	}
	s.launcher.SchemasFn = func(e kernel.Entry, origin string) (launch.Schema, bool) {
		info, ok := s.launcher.TableFn(e, origin)
		return launch.Schema{Migrations: info.Durable.Migrations, Migrator: info.Durable.Migrator}, ok
	}
	// durable expands a schema before its row mounts, so a row of its own entry stands for it.
	mounted := map[string]launch.MountedModule{}
	var composed []composition.Row
	for _, p := range append([]kernel.Plugin{secrets.Plugin}, more...) {
		s.mount(kernel.Define(kernel.Plugin{ID: "aiops-test/row", Apply: func(c *kernel.Context, _ any) error {
			e, _ := kernel.EntryOf(c)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.modules[e], mounted[p.ID] = moduleOf(t, p), launch.MountedModule{Entry: e}
			return nil
		}}), nil, launch.ModuleInfo{ID: "aiops-test/row"})
		composed = append(composed, composition.Row{ID: p.ID, Plugin: p.ID, State: kernel.Pending})
	}
	s.launcher.MountedFn = func() map[string]launch.MountedModule { return mounted }
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess}) // which a purge reads
	comp.Mount(composition.ScopeProcess, composed)

	if err := ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	dsn := func(principal string) string { return loginDSN(t, s.db.DSN, s.db.RolePrefix, principal) }
	s.mount(tenanthandle.Plugin, nil, moduleOf(t, tenanthandle.Plugin))
	s.mount(sqlplatform.Plugin, map[string]any{"platformDsn": dsn(driver.PrincipalPlatformLogin), "migrationDsn": dsn(driver.PrincipalMigrationLogin),
		"roleAdminDsn": dsn(driver.PrincipalRoleAdmin), "rolePrefix": s.db.RolePrefix}, moduleOf(t, sqlplatform.Plugin))
	s.mount(durable.NewWithMemory(durable.NewMemory()), map[string]any{"rolePrefix": s.db.RolePrefix}, moduleOf(t, durable.Plugin))
	s.Env = &conformance.Env{Root: s.root, Rows: rows, Damage: s.damage, Copy: s.copyTo, Provider: s.process(t, kekKey('k'))}

	var purge sd.Purge
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/purge", Inject: []kernel.Dep{kernel.Need(sd.PurgeKey)},
		Apply: func(c *kernel.Context, _ any) error { purge = sd.PurgeKey.Of(c); return nil }}))
	if err := s.root.Settle(t.Context()); err != nil { // the row has declared its reconciler
		t.Fatal(err)
	}
	s.Purge = func(ctx context.Context, scope, tenant string) error {
		_, err := purge.Purge(ctx, scope, tenant)
		return err
	}
	return s
}

// process mounts what each process of the site runs, on the root of s, with the given key of
// kek, and returns the row of secrets.
func (s *secretsSite) process(t *testing.T, key string) *kernel.Fiber {
	t.Helper()
	_, chain := auditfake.New()
	var directory kernel.Plugin
	if s.directory, directory = tenantsfake.NewDirectory(conformance.Tenants()...); s.rows != nil { // a site with a composition
		s.directory, directory = tenantsfake.NewDirectoryWithComposition(conformance.Tenants()...)
	}
	kerneltest.Mount(s.root, directory)
	s.chain = s.root.Plugin(chain, nil)
	if err := s.chain.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.mount(configrefs.Plugin, map[string]any{"maxFileBytes": int64(64)}, moduleOf(t, configrefs.Plugin))
	s.mount(keklocalfile.Plugin, map[string]any{"key": key}, moduleOf(t, keklocalfile.Plugin))
	s.mount(sqlpostgres.Plugin, map[string]any{"dsn": loginDSN(t, s.db.DSN, s.db.RolePrefix, driver.PrincipalRuntimeLogin), "rolePrefix": s.db.RolePrefix},
		moduleOf(t, sqlpostgres.Plugin))
	return s.mount(secrets.Plugin, nil, moduleOf(t, secrets.Plugin))
}

// peer is another process of the site, one of a role that runs no durable.
func (s *secretsSite) peer(t *testing.T, key string) *secretsSite {
	t.Helper()
	p := &secretsSite{pgSite: &pgSite{TB: t, db: s.db, admin: s.admin, root: kerneltest.New(t), modules: map[kernel.Entry]launch.ModuleInfo{}}}
	var lp kernel.Plugin
	p.launcher, lp = launchfake.New()
	p.launcher.AvailabilityRecheckFn = func(k kernel.AnyKey) error { return p.root.Notify(context.Background(), k) }
	kerneltest.Mount(p.root, lp)
	rows := conformance.NewRows(t, p.root)
	p.launcher.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
		if info, _ := rows.Table("")(e, origin); info.ID != "" {
			return info, true
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if _, ok := p.modules[e]; !ok {
			p.modules[e] = p.mounting
		}
		return p.modules[e], true
	}
	p.mount(tenanthandle.Plugin, nil, moduleOf(t, tenanthandle.Plugin))
	p.Env = &conformance.Env{Root: p.root, Rows: rows, Provider: p.process(t, key)}
	return p
}

func (s *secretsSite) exec(t *testing.T, rows int64, q string, args ...any) {
	t.Helper()
	if tag, err := s.admin.Exec(t.Context(), q, args...); err != nil || tag.RowsAffected() != rows {
		t.Fatalf("%s changed %d rows, %v; want %d", q, tag.RowsAffected(), err, rows)
	}
}

func (s *secretsSite) damage(t *testing.T, at conformance.At) {
	t.Helper()
	s.exec(t, 1, `UPDATE secrets.secret SET ciphertext = set_bit(ciphertext, 9, 1 - get_bit(ciphertext, 9)) WHERE tenant_id = $1 AND scope = $2 AND name = $3`,
		at.Tenant, at.Scope, at.Name)
}

func (s *secretsSite) copyTo(t *testing.T, from, to conformance.At) {
	t.Helper()
	s.exec(t, 1, `INSERT INTO secrets.secret SELECT $4, $5, $6, dek_id, ciphertext FROM secrets.secret WHERE tenant_id = $1 AND scope = $2 AND name = $3
		ON CONFLICT (tenant_id, scope, name) DO UPDATE SET dek_id = EXCLUDED.dek_id, ciphertext = EXCLUDED.ciphertext`,
		from.Tenant, from.Scope, from.Name, to.Tenant, to.Scope, to.Name)
}

// TestSecretsSuiteOnDSN is the suite of secrets on the real chain, whose purge goes through
// durablePurge.
func TestSecretsSuiteOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	conformance.Run(t, func(t *testing.T) *conformance.Env { return newSecretsSite(t).Env })
}

// TestSecretsOnDSN holds what the suite cannot see of the row: what stands in its tables, a
// restart in place, another process of the site with the same key and with another one, and
// a data key that was changed in the store.
func TestSecretsOnDSN(t *testing.T) {
	needDSN(t)
	s := newSecretsSite(t)
	const value = "a value that no table shows"
	_, v := s.Rows.Mount(conformance.One, "")
	for _, tenant := range []string{"default", "acme"} {
		if err := v.Put(tenantsfake.As(t.Context(), tenant), "k", []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"secret", "tenant_dek"} {
		var secured, forced bool
		if err := s.admin.QueryRow(t.Context(), "SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = $1::regclass", "secrets."+table).Scan(&secured, &forced); err != nil || !secured || !forced {
			t.Errorf("row-level security of %s is %t, forced %t, %v", table, secured, forced, err)
		}
		rows, err := s.admin.Query(t.Context(), "SELECT convert_to(t::text, 'UTF8') FROM secrets."+table+" t")
		if err != nil {
			t.Fatal(err)
		}
		stored, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
		if err != nil || len(stored) != 2 {
			t.Fatalf("%s holds %d rows, %v; want one of each tenant", table, len(stored), err)
		}
		for _, row := range stored {
			if text := string(row); strings.Contains(text, value) || strings.Contains(text, hex.EncodeToString([]byte(value))) {
				t.Errorf("a row of %s shows the value", table)
			}
		}
	}
	var keys int
	if err := s.admin.QueryRow(t.Context(), `SELECT count(DISTINCT dek_id) FROM secrets.tenant_dek WHERE kek_key_id ~ '^local-file:[0-9a-f]{16}$'`).Scan(&keys); err != nil || keys != 2 {
		t.Errorf("%d tenants have a data key of their own that names the key of kek, %v; want 2", keys, err)
	}

	// The reference of a row resolves through config-refs, under the tenant default.
	resolves := func(what string, on *secretsSite, name, reason string) {
		t.Helper()
		var dry refsdef.DryRun
		kerneltest.Mount(on.root, kernel.Define(kernel.Plugin{ID: "aiops-test/launcher", Inject: []kernel.Dep{kernel.Need(refsdef.Key)},
			Apply: func(c *kernel.Context, _ any) error { dry = refsdef.Key.Of(c); return nil }}))
		got := ""
		err := dry.Check(t.Context(), launch.Ref{Scheme: "secret", Name: name, Entry: on.Rows.Entry(conformance.One)},
			func(v any) error { got, _ = v.(string); return nil })
		if reason == "" && (err != nil || got != value) {
			t.Errorf("a reference %s resolves to %d bytes, %v", what, len(got), err)
		}
		if reason != "" && (!errors.Is(err, refsdef.ErrUnresolved) || !strings.Contains(err.Error(), reason) || got != "") {
			t.Errorf("a reference %s = %v; want it refused: %s", what, err, reason)
		}
	}
	resolves("in the own scope", s, "k", "")
	resolves("to no secret", s, "missing", "the row's scope holds no secret of that name")

	reads := func(what string, on *secretsSite, tenant string, want error) {
		t.Helper()
		_, view := on.Rows.Mount(conformance.One, "")
		got, err := view.Get(tenantsfake.As(t.Context(), tenant), "k")
		if want == nil && (err != nil || string(got) != value) || want != nil && (!errors.Is(err, want) || got != nil) {
			t.Errorf("Get %s = %d bytes, %v; want %v", what, len(got), err, want)
		}
	}
	s.unload(s.Provider)
	resolves("with no resolver", s, "k", "no resolver of `secret` is ACTIVE")
	s.Provider = s.mount(secrets.Plugin, nil, moduleOf(t, secrets.Plugin))
	reads("after a restart in place", s, "acme", nil)
	resolves("after a restart in place", s, "k", "")

	same, lost := s.peer(t, kekKey('k')), s.peer(t, kekKey('l'))
	reads("in another process", same, "acme", nil)
	reads("in a process with another key", lost, "acme", def.ErrDamaged)
	resolves("in a process with another key", lost, "k", "the secret store failed")

	// A data key is that of its tenant: no change of its row opens a secret.
	s.exec(t, 2, `UPDATE secrets.tenant_dek SET wrapped = (SELECT o.wrapped FROM secrets.tenant_dek o WHERE o.tenant_id <> tenant_dek.tenant_id)`)
	reads("with the data key of another tenant", s, "acme", def.ErrDamaged)
	s.exec(t, 2, `UPDATE secrets.tenant_dek SET wrapped = (SELECT o.wrapped FROM secrets.tenant_dek o WHERE o.tenant_id <> tenant_dek.tenant_id)`)
	reads("with the data key back", s, "acme", nil)
	s.exec(t, 1, `UPDATE secrets.tenant_dek SET dek_id = 'x' WHERE tenant_id = 'acme'`)
	reads("with another id of the data key", s, "acme", def.ErrDamaged)
	s.exec(t, 1, `UPDATE secrets.secret SET dek_id = 'x' WHERE tenant_id = 'acme'`)
	reads("with another id in both rows", s, "acme", def.ErrDamaged)
	s.exec(t, 1, `DELETE FROM secrets.tenant_dek WHERE tenant_id = 'acme'`)
	reads("with no data key", s, "acme", def.ErrDamaged)
	reads("of a tenant that nothing was done to", s, "default", nil)
}

// TestSecretsInATransactionOnDSN: consumers that hold every connection of their pool in
// transactions of sql still read and write a secret there, since secrets has a pool apart. So
// do kv, limiter and jobs, by the same rule of sql-postgres.
func TestSecretsInATransactionOnDSN(t *testing.T) {
	needDSN(t)
	s := newSecretsSite(t)
	_, v := s.Rows.Mount(conformance.One, "")
	ctx, stop := context.WithTimeout(tenantsfake.As(t.Context(), "acme"), 10*time.Second)
	defer stop()
	if err := v.Put(ctx, "k", []byte("v")); err != nil {
		t.Fatal(err)
	}
	var db sql.DB
	info := moduleOf(t, secrets.Plugin) // a schema that is there
	info.Provides = nil
	s.mount(kernel.Define(kernel.Plugin{ID: "aiops-test/caller", Inject: []kernel.Dep{kernel.Need(sql.Key)},
		Apply: func(c *kernel.Context, _ any) error { db = sql.Key.Of(c); return nil }}), nil, info)
	const callers = 4 // the connections of a pool of the site
	var in sync.WaitGroup
	in.Add(callers)
	done := make(chan error, callers)
	for n := range callers {
		go func() {
			done <- db.InTx(ctx, func(sql.Tx) error {
				in.Done()
				in.Wait() // each holds a connection
				if n%2 == 0 {
					return v.Put(ctx, "k", []byte("v"))
				}
				_, err := v.Get(ctx, "k")
				return err
			})
		}()
	}
	for range callers {
		if err := <-done; err != nil {
			t.Errorf("a call of secrets in a transaction: %v", err)
		}
	}
}

// TestSecretsUnloadsUnderALockOnDSN: a call under a context that never ends waits for a lock
// that is not given. Its row unloads all the same, well before the drain deadline.
func TestSecretsUnloadsUnderALockOnDSN(t *testing.T) {
	BesideOthers(t)
	needDSN(t)
	s := newSecretsSite(t)
	_, v := s.Rows.Mount(conformance.One, "")
	ctx := tenantsfake.As(context.Background(), "acme")
	if err := v.Put(ctx, "k", []byte("v")); err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	if err := pgx.BeginFunc(ctx, s.admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "LOCK TABLE secrets.secret IN ACCESS EXCLUSIVE MODE"); err != nil {
			return err
		}
		go func() { _, err := v.Get(ctx, "k"); got <- err }()
		s.until("a call that waits", func() bool {
			return s.count("pg_locks WHERE NOT granted AND relation = 'secrets.secret'::regclass") == 1
		})
		begun := time.Now()
		s.unload(s.Provider)
		if took := time.Since(begun); took > 5*time.Second {
			t.Errorf("the row unloaded after %s", took)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-got; !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("the call ended with %v, want ErrInactive", err)
	}
}
