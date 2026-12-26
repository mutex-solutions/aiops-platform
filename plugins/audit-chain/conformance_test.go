// SPDX-License-Identifier: Apache-2.0

package auditchain_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	auditchain "github.com/mutex-solutions/aiops-platform/plugins/audit-chain"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/conformance"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The suite runs on the row itself, over the namespace of the definition on PostgreSQL, with
// the fakes of the other definitions around it. With no PostgreSQL it fails, naming the
// variable: a pass on anything else would attest a provider that never ran.
// TestAuditChainOnDSN of cmd/aiopsctl/smokeboot runs the row beside the real rows of sql, jobs,
// kv, events and durable.
func TestConformance(t *testing.T) { conformance.Run(t, MountAudit) }

// site is the row with what surrounds it.
type site struct {
	conformance.Env
	jobs   *jobsfake.Fake
	driver driver.Driver // of the role of the row
	then   func()        // runs once behind the next transaction that the row opened, while its caller still waits
	fail   error         // of the next transactions of the row, nil for none
}

// watched is the driver of the row, with then behind each transaction of its own.
type watched struct {
	driver.Driver
	s *site
}

func (w watched) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	if w.s.fail != nil {
		return w.s.fail
	}
	err := w.Driver.InTx(ctx, fn)
	if then := w.s.then; then != nil {
		w.s.then = nil
		then()
	}
	return err
}

// MountAudit is the mount that step 5 of plugin check looks up by its name.
func MountAudit(t *testing.T) conformance.Env { return mount(t).Env }

func mount(t *testing.T) *site {
	db := sqlfake.New(t)
	// The fake of sql serves one plugin. The callers have a schema and a role of their own, so
	// the provider has the roles that durable gives it on a site and no others.
	var (
		s       site
		callers sql.DB
	)
	serve := func(q sqlfake.SchemaRequest, take func(*kernel.Context), keys ...kernel.Dep) {
		t.Helper()
		if _, _, err := db.ProvisionSchema(t.Context(), q); err != nil {
			t.Fatal(err)
		}
		kerneltest.Mount(kerneltest.New(t), db.Plugin, kernel.Define(kernel.Plugin{ID: "conformance/take", Inject: keys,
			Apply: func(c *kernel.Context, _ any) error { take(c); return nil }}))
	}
	serve(sqlfake.SchemaRequest{Name: "conformance", Catalog: conformance.State,
		Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, SQL: conformance.StateSQL}}},
		func(c *kernel.Context) { callers, s.Platform = sql.Key.Of(c), sql.PlatformKey.Of(c) }, kernel.Need(sql.Key), kernel.Need(sql.PlatformKey))
	serve(sqlfake.SchemaRequest{Name: audit.ChainsName, Owned: []durable.Namespace{audit.Chains}},
		func(c *kernel.Context) { s.driver = driver.DriverKey.Of(c) }, kernel.Need(driver.DriverKey))

	var mu sync.Mutex
	rows := map[kernel.Entry]string{}
	lf, lp := launchfake.New()
	lf.TableFn = func(e kernel.Entry, _ string) (launch.ModuleInfo, bool) {
		mu.Lock()
		defer mu.Unlock()
		id, ok := rows[e]
		return launch.ModuleInfo{ID: id, Scope: id}, ok
	}
	jf, jp := jobsfake.NewWith(time.Now)
	_, tp := tenantsfake.New()
	_, cp := clockfake.NewAt(time.Now())
	s.jobs, s.Root = jf, kerneltest.New(t)
	kerneltest.Mount(s.Root, lp, tp, jp, cp, kernel.Define(kernel.Plugin{ID: "conformance/site",
		Provides: []kernel.AnyKey{sql.Key, driver.DriverKey},
		Apply: func(c *kernel.Context, _ any) error {
			return errors.Join(sql.Key.Provide(c, callers), driver.DriverKey.Provide(c, watched{s.driver, &s}))
		}}))
	s.Provider = s.Root.Plugin(auditchain.Plugin, nil)
	if err := s.Provider.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.Caller = func(t *testing.T, p kernel.Plugin) (*kernel.Fiber, string, string) {
		apply := p.Apply
		p.Apply = func(c *kernel.Context, cfg any) error {
			e, _ := kernel.EntryOf(c)
			mu.Lock()
			rows[e] = p.ID
			mu.Unlock()
			return apply(c, cfg)
		}
		row := "row of " + p.ID // on its context, as the loader writes it
		return s.Root.Context().Intercept(composition.Key, composition.RowInfo{ID: row}).Plugin(p, nil), p.ID, row
	}
	s.Seal = jf.Drive // calls the handler of the row under the tenant of the context
	s.Change = func(ctx context.Context, seq int64) (changed, deleted error) {
		exec := func(statement string) error {
			return s.driver.InTx(ctx, func(tx sql.Tx) error {
				_, err := s.driver.Pgx(tx).Exec(ctx, statement, seq)
				return err
			})
		}
		return exec("UPDATE audit_chain.audit_event SET object = 'x' WHERE seq = $1"), exec("DELETE FROM audit_chain.audit_event WHERE seq = $1")
	}
	return &s
}
