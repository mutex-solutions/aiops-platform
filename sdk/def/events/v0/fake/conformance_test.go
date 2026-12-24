// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

func TestConformance(t *testing.T) { conformance.Run(t, mount) }

// mount runs the fake with the fakes of launch and sql around it. The state of a test
// plugin is a table of names per tenant, in the database of sqlfake, that joins the
// transaction.
func mount(t *testing.T) conformance.Env {
	var (
		mu       sync.Mutex
		rows     = map[kernel.Entry]launch.ModuleInfo{}
		platform sql.Platform
		db       sql.DB
		contexts = map[bool]*kernel.Context{} // of the provider, and of a plugin that is none
	)
	// row returns p with its entry known to moduleTable before its Apply.
	row := func(p kernel.Plugin) kernel.Plugin {
		apply := p.Apply
		p.Apply = func(c *kernel.Context, cfg any) error {
			e, _ := kernel.EntryOf(c)
			mu.Lock()
			rows[e] = launch.ModuleInfo{ID: p.ID, Scope: p.ID}
			mu.Unlock()
			return apply(c, cfg)
		}
		return p
	}
	lf, lp := launchfake.New()
	lf.TableFn = func(e kernel.Entry, _ string) (launch.ModuleInfo, bool) {
		mu.Lock()
		defer mu.Unlock()
		m, ok := rows[e]
		return m, ok
	}
	store := sqlfake.New(t)
	if _, _, err := store.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: "conformance", Catalog: conformance.State,
		Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, SQL: conformance.StateSQL}}}); err != nil {
		t.Fatal(err)
	}
	f, p := fake.NewWithModules()
	apply := p.Apply
	p.Apply = func(c *kernel.Context, cfg any) error { contexts[true] = c; return apply(c, cfg) }
	views := kernel.Define(kernel.Plugin{ID: "conformance/views", Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(sql.PlatformKey)},
		Apply: func(c *kernel.Context, _ any) error {
			contexts[false], db, platform = c, sql.Key.Of(c), sql.PlatformKey.Of(c)
			return nil
		}})
	root := kerneltest.New(t)
	kerneltest.Mount(root, lp, store.Plugin, row(views))
	drained := lf.Registration()
	p = launchfake.Registers(p, events.Key, f.Drained)
	remount := func(t *testing.T) *kernel.Fiber {
		fiber := root.Plugin(p, nil)
		deftest.Active(t, fiber)
		return fiber
	}
	tenant := func(ctx context.Context) string { h, _ := tenants.FromContext(ctx); return h.Tenant() }
	return conformance.Env{
		Root: root, Provider: remount(t), Remount: remount, Platform: platform,
		Caller: func(t *testing.T, p kernel.Plugin) (*kernel.Fiber, string) {
			fiber := root.Plugin(row(p), nil)
			deftest.Active(t, fiber)
			return fiber, p.ID
		},
		Settle:  func(ctx context.Context) error { _, _ = f.RunDue(ctx); return ctx.Err() },
		Purge:   func(ctx context.Context, scope string) error { return f.Purge(tenant(ctx), scope) },
		Residue: func(ctx context.Context, scope string) (int, error) { return f.Residue(tenant(ctx), scope), nil },
		Drained: drained.Drained, Disposed: drained.Disposed,
		Sweep: func(context.Context) error { return nil }, // the fake keeps every event
		CallerRows: func(ctx context.Context) (int, error) {
			return f.Rows(tenant(ctx)), nil
		},
		// The fake holds no table of another plugin that its relay could reach.
		ReadOutside: func(context.Context) error { return sql.ErrNotFound },
		WriteAs: func(ctx context.Context, provider bool, topic string) error {
			return db.InTx(ctx, func(tx sql.Tx) error {
				return f.WriteAs(contexts[provider], tx, events.Event{Topic: topic, Payload: fmt.Append(nil, "written as ", provider)})
			})
		},
	}
}
