// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/clock"
	"github.com/mutex-solutions/aiops-platform/plugins/durable"
	"github.com/mutex-solutions/aiops-platform/plugins/limiter"
	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	sqlpostgres "github.com/mutex-solutions/aiops-platform/plugins/sql-postgres"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// limiterSite is a database on which durable has expanded the schema of the limiter through
// sql-platform.
func limiterSite(t *testing.T) *pgSite {
	t.Helper()
	s := openSite(t)
	comp, compPlugin := compositionfake.New()
	_, tenantsPlugin := tenantsfake.New()
	kerneltest.Mount(s.root, compPlugin, tenantsPlugin)
	if err := ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	// durable expands a schema before its row mounts, so a row of its own entry stands for it.
	mounted := map[string]launch.MountedModule{}
	s.mount(kernel.Define(kernel.Plugin{ID: "aiops-test/row", Apply: func(c *kernel.Context, _ any) error {
		e, _ := kernel.EntryOf(c)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.modules[e], mounted[limiter.ID] = moduleOf(t, limiter.Plugin), launch.MountedModule{Entry: e}
		return nil
	}}), nil, launch.ModuleInfo{ID: "aiops-test/row"})
	s.launcher.MountedFn = func() map[string]launch.MountedModule { return mounted }
	s.launcher.SchemasFn = func(e kernel.Entry, origin string) (launch.Schema, bool) {
		info, ok := s.launcher.TableFn(e, origin)
		return launch.Schema{Migrations: info.Durable.Migrations, Migrator: info.Durable.Migrator}, ok
	}
	comp.Mount(composition.ScopeProcess, []composition.Row{{ID: limiter.ID, Plugin: limiter.ID, State: kernel.Pending}})
	dsn := func(principal string) string { return loginDSN(t, s.db.DSN, s.db.RolePrefix, principal) }
	if err := s.root.Plugin(sqlplatform.Plugin, map[string]any{"platformDsn": dsn(driver.PrincipalPlatformLogin), "migrationDsn": dsn(driver.PrincipalMigrationLogin),
		"roleAdminDsn": dsn(driver.PrincipalRoleAdmin), "rolePrefix": s.db.RolePrefix}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.mount(durable.NewWithMemory(durable.NewMemory()), map[string]any{"rolePrefix": s.db.RolePrefix}, moduleOf(t, durable.Plugin))
	return s
}

// loginDSN is the DSN of principal with pools of four connections, since every test of the
// run shares one server and pgx sizes a pool by the CPUs of the machine, and idle ones that
// close soon.
func loginDSN(t testing.TB, dsn, prefix, principal string) string {
	t.Helper()
	v, err := BootstrapDSN(dsn, prefix, principal)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(v)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("pool_max_conns", "4")
	q.Set("pool_max_conn_idle_time", "1s")
	q.Set("pool_health_check_period", "1s")
	u.RawQuery = q.Encode()
	return u.String()
}

// limiterReplica mounts the limiter over sql-postgres on a root of its own, as another
// process of the site does, with the given clock.
func limiterReplica(t *testing.T, dsn, prefix string, clk kernel.Plugin, cfg any) (*kernel.Root, *kernel.Fiber) {
	t.Helper()
	launcher, lp := launchfake.New()
	root, info := kerneltest.New(t), moduleOf(t, limiter.Plugin)
	launcher.TableFn = func(kernel.Entry, string) (launch.ModuleInfo, bool) { return info, true } // it alone asks sql
	launcher.AvailabilityRecheckFn = func(k kernel.AnyKey) error { return root.Notify(context.Background(), k) }
	_, chain := auditfake.New()
	_, directory := tenantsfake.New()
	kerneltest.Mount(root, lp, clk, chain, directory)
	if err := root.Plugin(sqlpostgres.Plugin, map[string]any{"dsn": loginDSN(t, dsn, prefix, driver.PrincipalRuntimeLogin), "rolePrefix": prefix}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	f := root.Plugin(limiter.Plugin, cfg)
	(&pgSite{TB: t}).waitActive(f, limiter.ID) // it waits for its schema
	return root, f
}

// limiterEnv is a replica for the suite, on a manual clock.
func limiterEnv(t *testing.T, db *sqlfake.Bundle) *conformance.Env {
	clk, cp := clockfake.New()
	root, f := limiterReplica(t, db.DSN, db.RolePrefix, cp, nil)
	const term = time.Minute // the default of the row
	armed := func() {
		(&pgSite{TB: t}).until("the timer of the next renewals", func() bool { return clk.Pending() > 0 })
	}
	return &conformance.Env{Root: root, Provider: f, Term: term,
		Advance: func(d time.Duration) {
			for armed(); d > 0; armed() { // the row starts its timer when the renewals are done
				step := min(d, term/3)
				clk.Advance(step)
				d -= step
			}
		},
		Peer: func(t *testing.T) *conformance.Env { return limiterEnv(t, db) }}
}

// TestLimiterSuiteOnDSN is the suite of limiter on the real chain: durable makes the schema
// and the role of the row, and sql-postgres serves both replicas.
func TestLimiterSuiteOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	conformance.Run(t, func(t *testing.T) *conformance.Env { return limiterEnv(t, limiterSite(t).db) })
}

// holderEnv names, in the process that TestLimiterOnDSN starts and kills, the database and
// the role prefix.
const holderEnv = "AIOPS_LIMITER_HOLDER"

// TestLimiterOnDSN kills a process that holds leases, on the real clock. Its rows outlive it:
// the lease stays taken until its term ends, and then another replica takes it, while the
// amount of a kept lease stays charged. A process that lives keeps its lease past the term.
func TestLimiterOnDSN(t *testing.T) {
	if at := os.Getenv(holderEnv); at != "" {
		holdUntilKilled(t, at)
		return
	}
	needDSN(t)
	BesideOthers(t)
	const term = 3 * time.Second
	s := limiterSite(t)
	for _, table := range []string{"tenant_lease", "lease_holder"} {
		var secured, forced bool
		if err := s.admin.QueryRow(t.Context(), "SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = $1::regclass", "limiter."+table).Scan(&secured, &forced); err != nil || !secured || !forced {
			t.Errorf("row-level security of %s is %t, forced %t, %v", table, secured, forced, err)
		}
	}

	holder := exec.Command(os.Args[0], "-test.run=^TestLimiterOnDSN$", "-test.count=1")
	holder.Env = append(os.Environ(), holderEnv+"="+s.db.RolePrefix+" "+s.db.DSN)
	holder.Stderr = os.Stderr
	stdin, err := holder.StdinPipe() // open while this process lives, so that the holder ends with it
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	out, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	killed := false
	kill := func() {
		if !killed {
			killed = true
			_ = holder.Process.Kill() // SIGKILL: no disposer runs
			_ = holder.Wait()
		}
	}
	defer kill()
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || strings.TrimSpace(line) != "held" {
		t.Fatalf("the holder says %q, %v", line, err)
	}

	root, _ := limiterReplica(t, s.db.DSN, s.db.RolePrefix, clock.Plugin, map[string]any{"term": term.String()})
	var c *kernel.Context
	var view def.Limiter
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "aiops-test/waiter", Inject: []kernel.Dep{kernel.Need(def.Key)},
		Apply: func(cc *kernel.Context, _ any) error { c, view = cc, def.Key.Of(cc); return nil }}))
	ctx := tenantsfake.As(t.Context(), "acme")
	refused := func(when string, r def.Request) {
		t.Helper()
		if _, err := view.Acquire(c, ctx, r); !errors.Is(err, def.ErrLimit) {
			t.Fatalf("Acquire of %s %s = %v; want ErrLimit", r.Name, when, err)
		}
	}
	slot := def.Request{Name: "slots", Amount: 1, Limit: 1}
	for end := time.Now().Add(term + term/2); time.Now().Before(end); time.Sleep(term / 10) {
		refused("while its holder lives", slot)
	}
	kill()
	at := time.Now()
	refused("once its holder is killed", slot)
	for {
		l, err := view.Acquire(c, ctx, slot)
		if err == nil {
			if err := l.Release(ctx, 0); err != nil {
				t.Error(err)
			}
			break
		}
		if !errors.Is(err, def.ErrLimit) || time.Since(at) > term+5*time.Second {
			t.Fatalf("Acquire %s after the holder was killed = %v; want the lease after a term of %s", time.Since(at), err, term)
		}
		time.Sleep(term / 30)
	}
	if n := s.count("limiter.lease_holder WHERE name = 'slots'"); n != 0 {
		t.Errorf("%d holders are left of a released lease; want none", n)
	}
	// The process renewed each of its leases by itself, so the term of the kept one ends up to
	// a third of a term after that of the other, and more on a slow disk.
	money := def.Request{Name: "money", Amount: 1, Limit: 5}
	for refused("once its holder is killed", money); s.count("limiter.lease_holder") != 0; refused("once its holder is killed", money) {
		if time.Since(at) > term+5*time.Second {
			t.Fatalf("a kept lease has its holder %s after it was killed; want none after a term of %s", time.Since(at), term)
		}
		time.Sleep(term / 30)
	}
	refused("after the term of a kept lease", money)
}

// holdUntilKilled is the process that TestLimiterOnDSN kills.
func holdUntilKilled(t *testing.T, at string) {
	prefix, dsn, _ := strings.Cut(at, " ")
	root, _ := limiterReplica(t, dsn, prefix, clock.Plugin, map[string]any{"term": "3s"})
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "aiops-test/holder", Inject: []kernel.Dep{kernel.Need(def.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			ctx, view := tenantsfake.As(c.Std(), "acme"), def.Key.Of(c)
			_, slot := view.Acquire(c, ctx, def.Request{Name: "slots", Amount: 1, Limit: 1})
			_, money := view.Acquire(c, ctx, def.Request{Name: "money", Amount: 5, Limit: 5, Keep: true})
			return errors.Join(slot, money)
		}}))
	_, _ = os.Stdout.WriteString("held\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
}
