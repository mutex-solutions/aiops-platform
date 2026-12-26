// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mutex-solutions/aiops-platform/boot"
	durable "github.com/mutex-solutions/aiops-platform/plugins/durable"
	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	loaderfake "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0/fake"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// live is a durable leader on the real sql-platform, whose mounted rows a test changes
// while it leads, as a reload does.
type live struct {
	*site
	leader  *kernel.Fiber
	mem     *durable.Memory
	comp    *compositionfake.Reader
	reload  *reloadfake.Reload
	loader  *loaderfake.Loader
	infos   map[kernel.Entry]launch.ModuleInfo
	entries map[string]kernel.Entry // by plugin id
	mounted map[string]launch.MountedModule
	runtime *pgxpool.Pool // of the runtime login
}

// watched is the migrationSql of a leader that a test can end between two transactions.
type watched struct {
	driver.MigrationSQL
	before func() error
}

func (w watched) RoleTx(ctx context.Context, fn func(pgx.Tx) error) error {
	if err := w.before(); err != nil {
		return err
	}
	return w.MigrationSQL.RoleTx(ctx, fn)
}

func (w watched) MigrationTx(ctx context.Context, schema string, fn func(pgx.Tx) error) error {
	if err := w.before(); err != nil {
		return err
	}
	return w.MigrationSQL.MigrationTx(ctx, schema, fn)
}

// live mounts a leader that finds no row mounted. before runs ahead of each of its
// migration and role transactions, and an error of it takes the place of the transaction.
func (s *site) live(before func() error) *live {
	s.t.Helper()
	ctx := s.t.Context()
	must := func(err error) {
		s.t.Helper()
		if err != nil {
			s.t.Fatal(err)
		}
	}
	login := func(principal string) string {
		dsn, err := BootstrapDSN(s.db.DSN, s.db.RolePrefix, principal)
		must(err)
		return dsn
	}
	l := &live{site: s, infos: map[kernel.Entry]launch.ModuleInfo{}, entries: map[string]kernel.Entry{}, mounted: map[string]launch.MountedModule{}}
	fakes := func(root *kernel.Root) {
		lf, launchPlugin := launchfake.New()
		own := durableTableFn(s.t)
		lf.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
			if info, ok := l.infos[e]; ok {
				return info, true
			}
			return own(e, origin)
		}
		lf.MountedFn = func() map[string]launch.MountedModule { return l.mounted }
		kerneltest.Mount(root, launchPlugin)
	}
	// The database row is in a root of its own, so that its migrationSql can be wrapped.
	var platform sql.Platform
	var migration driver.MigrationSQL
	base := kerneltest.New(s.t)
	fakes(base)
	must(base.Plugin(sqlplatform.Plugin, map[string]any{"rolePrefix": s.db.RolePrefix, "platformDsn": login(driver.PrincipalPlatformLogin),
		"migrationDsn": login(driver.PrincipalMigrationLogin), "roleAdminDsn": login(driver.PrincipalRoleAdmin)}).Await(ctx))
	kerneltest.Mount(base, kernel.Define(kernel.Plugin{ID: "test/views", Inject: []kernel.Dep{kernel.Need(sql.PlatformKey), kernel.Need(driver.MigrationKey)},
		Apply: func(c *kernel.Context, _ any) error {
			platform, migration = sql.PlatformKey.Of(c), driver.MigrationKey.Of(c)
			return nil
		}}))
	if before != nil {
		migration = watched{migration, before}
	}
	root := kerneltest.New(s.t)
	fakes(root)
	var compP, reloadP, loaderP kernel.Plugin
	l.comp, compP = compositionfake.New()
	l.reload, reloadP = reloadfake.New()
	l.loader, loaderP = loaderfake.New()
	_, tenantsP := tenantsfake.New()
	kerneltest.Mount(root, compP, reloadP, loaderP, tenantsP, kernel.Define(kernel.Plugin{ID: "test/platform", Provides: []kernel.AnyKey{sql.PlatformKey, driver.MigrationKey},
		Apply: func(c *kernel.Context, _ any) error {
			return errors.Join(sql.PlatformKey.Provide(c, platform), driver.MigrationKey.Provide(c, migration))
		}}))
	l.mem = durable.NewMemory()
	l.leader = root.Plugin(durable.NewWithMemory(l.mem), map[string]any{"rolePrefix": s.db.RolePrefix})
	s.active(l.leader)
	var err error
	l.runtime, err = pgxpool.New(ctx, login(driver.PrincipalRuntimeLogin))
	must(err)
	s.t.Cleanup(l.runtime.Close)
	return l
}

// rows mounts the rows of modules in place of those mounted now.
func (l *live) rows(mods ...module) []composition.Row {
	l.t.Helper()
	clear(l.mounted)
	var out []composition.Row
	for _, m := range mods {
		if _, ok := l.entries[m.id]; !ok {
			probe := kernel.Define(kernel.Plugin{ID: m.id, Apply: func(c *kernel.Context, _ any) error { l.entries[m.id], _ = kernel.EntryOf(c); return nil }})
			if err := kerneltest.New(l.t).Plugin(probe, nil).Await(l.t.Context()); err != nil {
				l.t.Fatal(err)
			}
		}
		l.infos[l.entries[m.id]] = launch.ModuleInfo{ID: m.id, Scope: m.id, Inject: m.inject, Provides: m.provides, Durable: launch.Durable{Entries: m.entries}}
		l.mounted[m.id] = launch.MountedModule{Entry: l.entries[m.id]}
		out = append(out, composition.Row{ID: m.id, Plugin: m.id, State: kernel.Pending})
	}
	return out
}

// operate runs one reload that mounts rows, runs judged at their verdict and ends as
// status. A generation that passes leaves the rows of unmounted out as disabled ones.
func (l *live) operate(status reload.Status, rows []composition.Row, judged func(), unmounted ...composition.Row) {
	l.t.Helper()
	ctx := l.t.Context()
	g, _ := l.comp.Committed(composition.ScopeProcess)
	g.Scope = composition.ScopeProcess
	err := l.reload.Progress(ctx, reload.Result{Status: reload.Running, Stage: reload.StageApply})
	l.comp.Mount(composition.ScopeProcess, rows)
	err = errors.Join(err, l.loader.Create(ctx, loader.EntrySpec{ID: fmt.Sprintf("op-%d", len(l.loader.Entries())), Plugin: "aiops-test/any", Enabled: true}))
	if judged != nil {
		judged()
	}
	if status == reload.Passed {
		g.Rows, g.Unmounted = rows, unmounted
	}
	l.comp.Commit(g)
	if err := errors.Join(err, l.reload.Progress(ctx, reload.Result{Status: status})); err != nil {
		l.t.Fatal(err)
	}
}

// ask runs a query that gives one number under a role of the site, as a tenant.
func (l *live) ask(role, tenant, query string) (n int64, err error) {
	ctx := l.t.Context()
	err = pgx.BeginFunc(ctx, l.runtime, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config($1, $2, true), set_config('role', $3, true)", driver.TenantSetting, tenant, l.db.RolePrefix+role); err != nil {
			return err
		}
		return tx.QueryRow(ctx, query).Scan(&n)
	})
	return n, err
}

// outboxProvider is the row of a provider of events, whose relay needs sqlDriver.
func outboxProvider(t testing.TB, id string) module {
	t.Helper()
	entries, err := sd.Spec{DefinitionOwned: []sd.DefinitionOwned{{Key: events.Key, Namespace: events.Outbox}}}.Entries()
	if err != nil {
		t.Fatal(err)
	}
	return module{id: id, inject: []string{"sqlDriver"}, provides: []string{"events"}, entries: entries}
}

const (
	emitQuery = "SELECT o_seq FROM events_outbox.emit('s', 'work', 'x')"
	dueQuery  = "SELECT count(*) FROM events_outbox.due(NULL, NULL)"

	// The memberships of the writer role, but for that of the login that made it.
	writerMembersQuery = `SELECT u.rolname::text FROM pg_auth_members m JOIN pg_roles u ON u.oid = m.member
		WHERE m.roleid = (SELECT proowner FROM pg_proc WHERE pronamespace = 'events_outbox'::regnamespace LIMIT 1) AND u.rolname !~ 'role_admin$'`
	// Every right in the namespace of a role that does not own the object.
	outboxRightsQuery = `SELECT g.grantee::regrole || ' ' || o.name || ' ' || string_agg(g.privilege_type, ',' ORDER BY g.privilege_type)
		FROM (SELECT relname::text AS name, relowner AS owner, relacl AS acl FROM pg_class WHERE relnamespace = 'events_outbox'::regnamespace
			UNION ALL SELECT 'the schema', nspowner, nspacl FROM pg_namespace WHERE nspname = 'events_outbox'
			UNION ALL SELECT proname || '()', proowner, coalesce(proacl, acldefault('f', proowner)) FROM pg_proc WHERE pronamespace = 'events_outbox'::regnamespace) o,
			aclexplode(o.acl) g
		WHERE g.grantee <> o.owner GROUP BY o.name, g.grantee ORDER BY 1`
	outboxPoliciesQuery = `SELECT DISTINCT policyname || ' ' || array_to_string(roles, ',') FROM pg_policies WHERE schemaname = 'events_outbox' ORDER BY 1`
	ownedQuery          = `SELECT concat_ws(' ', key, plugin_id, state) FROM durable.durable_owned ORDER BY 1`
)

// outboxRights are the lines of outboxRightsQuery for a set of providers, by derived name.
func outboxRights(providers ...string) []string {
	var out []string
	add := func(role, object, rights string) { out = append(out, role+" "+object+" "+rights) }
	list := func(role string, r sd.ProviderRights) {
		for _, f := range r.Execute {
			add(role, f[:slices.Index([]byte(f), '(')]+"()", "EXECUTE")
		}
		for table, rights := range r.Tables {
			add(role, table, map[string]string{"SELECT": "SELECT", "SELECT, DELETE": "DELETE,SELECT", "SELECT, INSERT": "INSERT,SELECT",
				"SELECT, INSERT, UPDATE": "INSERT,SELECT,UPDATE", "SELECT, INSERT, DELETE": "DELETE,INSERT,SELECT",
				"SELECT, INSERT, UPDATE, DELETE": "DELETE,INSERT,SELECT,UPDATE"}[rights])
		}
		if role != "s_migration_owner" {
			add(role, "the schema", "USAGE")
		}
	}
	list("s_migration_owner", sd.ProviderRights{Execute: slices.Concat(events.Outbox.Caller.Execute, events.Outbox.Maintain.Execute)})
	list("w_events_outbox", sd.ProviderRights{Tables: events.Outbox.WriterRights})
	for _, p := range providers {
		list("p_"+p, events.Outbox.Caller)
		list("m_"+p, events.Outbox.Maintain)
	}
	slices.Sort(out)
	return out
}

// boot imports no definition, so it holds a copy of the names that events and audit fix.
func TestDefinitionOwnedNamesAgree(t *testing.T) {
	for _, ns := range []sd.Namespace{events.Outbox, audit.Chains} {
		if got, ok := boot.DefinitionOwnedNamespace(ns.Key.Name()); !ok || got != ns.Name {
			t.Errorf("boot names the namespace of %s %q, %t; the definition %q", ns.Key.Name(), got, ok, ns.Name)
		}
	}
}

// ADR-064 decisions 12, 23, 26 and 28: the leader makes the outbox when the first provider
// of events is mounted, in three steps after which nobody can enter the writer role, and
// gives each provider its rights before the verdict until the commit that drops its row.
func TestOutboxNamespaceOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	outboxDSN(t)
	poll, push := outboxProvider(t, "aiops-test/poll"), outboxProvider(t, "aiops-test/push")
	const pollName, pushName = "aiops_test__poll", "aiops_test__push"
	digest, err := events.Outbox.Digest()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("a provider mounted at run time", func(t *testing.T) {
		s := newSite(t)
		l := s.live(nil)
		s.want("namespaces before a provider", "SELECT nspname::text FROM pg_namespace WHERE nspname = 'events_outbox'")
		if _, err := s.admin.Exec(t.Context(), "LISTEN "+driver.VersionChannel); err != nil {
			t.Fatal(err)
		}
		// A participant that is no provider of events stands beside it.
		l.operate(reload.Passed, l.rows(poll, module{id: "aiops/stranger", inject: []string{"sqlDriver"}}), func() {
			s.want("version", "SELECT version || ' ' || catalog_digest FROM events_outbox._aiops_schema_version", "1 "+digest)
			s.want("owner of the functions", "SELECT DISTINCT proowner::regrole::text FROM pg_proc WHERE pronamespace = 'events_outbox'::regnamespace", "w_events_outbox")
			s.want("members of the writer role", writerMembersQuery)
			s.want("rights", outboxRightsQuery, outboxRights(pollName)...)
			s.want("policies", outboxPoliciesQuery, "aiops_tenant_isolation public", "m_"+pollName+" m_"+pollName)
			s.want("tables without forced row-level security", `SELECT relname::text FROM pg_class WHERE relnamespace = 'events_outbox'::regnamespace
				AND relkind = 'r' AND NOT (relrowsecurity AND relforcerowsecurity) ORDER BY 1`, "_aiops_schema_version", "subscriber")
			for tenant, want := range map[string]int64{"tenant-a": 1, "tenant-b": 1} {
				if n, err := l.ask("p_"+pollName, tenant, emitQuery); err != nil || n != want {
					t.Errorf("emit by the provider for %s = %d, %v; want %d", tenant, n, err, want)
				}
			}
			if n, err := l.ask("p_"+pollName, "tenant-a", "SELECT count(*) FROM events_outbox.outbox"); err != nil || n != 1 {
				t.Errorf("the caller path of tenant-a sees %d events, %v; want 1", n, err)
			}
			if n, err := l.ask("m_"+pollName, "", "SELECT count(*) FROM events_outbox.outbox"); err != nil || n != 2 {
				t.Errorf("the relay sees %d events, %v; want 2", n, err)
			}
			for role, query := range map[string]string{"p_stranger": emitQuery, "m_" + pollName: emitQuery, "p_" + pollName: dueQuery} {
				if _, err := l.ask(role, "tenant-a", query); !outboxDenied(err) {
					t.Errorf("%s by %s = %v, want it denied", query, role, err)
				}
			}
		})
		s.want("providers", ownedQuery, "events aiops-test/poll active")
		for ctx, end := context.WithTimeout(t.Context(), 5*time.Second); ; {
			n, err := s.admin.WaitForNotification(ctx)
			if err != nil {
				t.Fatalf("no notification names the namespace: %v", err)
			}
			if n.Payload == events.OutboxName {
				end()
				break
			}
		}
		// The next leader finds it made, and adds nothing.
		s.leave(l.leader)
		before := outboxRights(pollName)
		l = s.live(nil)
		l.operate(reload.Passed, l.rows(poll), nil)
		s.want("rights under the next leader", outboxRightsQuery, before...)
		s.want("members of the writer role under the next leader", writerMembersQuery)
		// And it knows the providers of the one before: the row goes while none leads.
		s.leave(l.leader)
		l = s.live(nil)
		l.operate(reload.Passed, l.rows(), nil)
		s.want("rights once the row is gone", outboxRightsQuery, outboxRights()...)
		s.want("providers once the row is gone", ownedQuery, "events aiops-test/poll detached")
	})

	t.Run("each provider until its row is dropped", func(t *testing.T) {
		s := newSite(t)
		l := s.live(nil)
		both := func() {
			t.Helper()
			s.want("policies of two providers", outboxPoliciesQuery, "aiops_tenant_isolation public", "m_"+pollName+" m_"+pollName, "m_"+pushName+" m_"+pushName)
			s.want("rights of two providers", outboxRightsQuery, outboxRights(pollName, pushName)...)
			for _, name := range []string{pollName, pushName} {
				if _, err := l.ask("p_"+name, "tenant-a", emitQuery); err != nil {
					t.Errorf("emit by %s before the verdict: %v", name, err)
				}
			}
		}
		one := func(name string, records ...string) {
			t.Helper()
			s.want("policies", outboxPoliciesQuery, "aiops_tenant_isolation public", "m_"+name+" m_"+name)
			s.want("rights", outboxRightsQuery, outboxRights(name)...)
			s.want("providers", ownedQuery, records...)
			if _, err := l.ask("p_"+name, "tenant-a", emitQuery); err != nil {
				t.Errorf("emit by %s: %v", name, err)
			}
		}
		l.operate(reload.Passed, l.rows(poll), nil)
		// A swap: the candidate holds its rights beside the running provider, and the commit
		// takes those of the row that it drops.
		pushed := l.rows(push)
		l.operate(reload.Passed, pushed, both)
		one(pushName, "events aiops-test/poll detached", "events aiops-test/push active")
		// A candidate that is restored loses them, and gets them again when it passes.
		l.operate(reload.RolledBack, l.rows(poll, push), both)
		one(pushName, "events aiops-test/poll detached", "events aiops-test/push active")
		l.operate(reload.Passed, l.rows(poll), both, pushed...)
		// push is disabled, and disable keeps.
		both()
		s.want("providers with one disabled", ownedQuery, "events aiops-test/poll active", "events aiops-test/push active")
		l.operate(reload.Passed, l.rows(poll), nil)
		one(pollName, "events aiops-test/poll active", "events aiops-test/push detached")
		// The namespace and its events outlive every provider.
		l.operate(reload.Passed, l.rows(), nil)
		s.want("rights with no provider", outboxRightsQuery, outboxRights()...)
		s.want("policies with no provider", outboxPoliciesQuery, "aiops_tenant_isolation public")
		s.want("events with no provider", "SELECT (count(*) > 0)::text FROM events_outbox.outbox", "true")
		s.want("roles that wait for a purge", `SELECT rolname::text FROM pg_roles WHERE rolname ~ '^`+s.db.RolePrefix+`[pm]_aiops_test__' ORDER BY 1`,
			"m_"+pollName, "m_"+pushName, "p_"+pollName, "p_"+pushName)
	})

	t.Run("a leader that dies between two steps", func(t *testing.T) {
		// The first and the second transaction that begins while the owner may enter the
		// writer role are the second and the third step.
		for step := 1; step <= 2; step++ {
			s := newSite(t)
			var dead error
			seen := 0
			l := s.live(func() error {
				var member bool
				if err := s.admin.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_auth_members m JOIN pg_roles w ON w.oid = m.roleid JOIN pg_roles o ON o.oid = m.member
					WHERE w.rolname = $1 AND o.rolname = $2)`, s.db.RolePrefix+"w_events_outbox", s.db.RolePrefix+"s_migration_owner").Scan(&member); err != nil {
					return err
				}
				if member {
					if seen++; seen == step {
						dead = errors.New("the process of the leader ended")
					}
				}
				return dead
			})
			l.operate(reload.RollbackFailed, l.rows(poll), nil)
			if dead == nil {
				t.Fatalf("the leader did not come to step %d", step+1)
			}
			s.want("members of the writer role after the crash", `SELECT u.rolname::text FROM pg_auth_members m JOIN pg_roles w ON w.oid = m.roleid JOIN pg_roles u ON u.oid = m.member
				WHERE w.rolname = '`+s.db.RolePrefix+`w_events_outbox' AND u.rolname !~ 'role_admin$'`, "s_migration_owner")
			s.leave(l.leader)
			l = s.live(nil)
			l.operate(reload.Passed, l.rows(poll), nil)
			s.want("members of the writer role under the next leader", writerMembersQuery)
			s.want("rights under the next leader", outboxRightsQuery, outboxRights(pollName)...)
			if _, err := l.ask("p_"+pollName, "tenant-a", emitQuery); err != nil {
				t.Errorf("emit under the next leader: %v", err)
			}
		}
	})

	t.Run("a provider of another definition", func(t *testing.T) {
		s := newSite(t)
		l := s.live(nil)
		for what, change := range map[string]any{"digest": "0000000000000000000000000000000000000000000000000000000000000000", "version": int64(2), "name": "events_other"} {
			forged := outboxProvider(t, "aiops-test/"+what)
			entry := maps.Clone(forged.entries[0].(map[string]any))
			entry[what], forged.entries = change, []any{entry}
			l.operate(reload.RollbackFailed, l.rows(forged), nil)
		}
		s.want("what was made for them", `SELECT nspname::text FROM pg_namespace WHERE nspname ~ '^events' UNION ALL
			SELECT rolname::text FROM pg_roles WHERE rolname ~ '^`+s.db.RolePrefix+`[pmw]_(aiops_test|events)'`)
		s.want("providers", ownedQuery)
	})
}
