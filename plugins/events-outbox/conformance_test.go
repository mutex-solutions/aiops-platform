// SPDX-License-Identifier: Apache-2.0

package eventsoutbox_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	eventsoutbox "github.com/mutex-solutions/aiops-platform/plugins/events-outbox"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/conformance"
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

// The suite runs on the row itself, over the outbox of the definition on PostgreSQL, with
// the fakes of the other definitions around it. With no PostgreSQL it fails, naming the
// variable: a pass on anything else would attest a provider that never ran.
// TestEventsOutboxSuiteOnDSN of cmd/aiopsctl/smokeboot runs the same suite beside the real
// rows of sql, jobs, kv and durable.
func TestConformance(t *testing.T) { conformance.Run(t, MountEvents) }

// declared keeps the reconciler that the provider declares, as durable does.
type declared struct {
	durable.Durable // no other method is called

	mu sync.Mutex
	fn durable.Reconciler
}

func (d *declared) Declare(c *kernel.Context, kind durable.Kind, fn durable.Reconciler) error {
	if kind != durable.KindEvents {
		return errors.New("the provider of events declares the kind " + string(kind))
	}
	return c.Effect("declared", func() (kernel.Disposer, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.fn = fn
		return nil, nil
	})
}

func (d *declared) purge(ctx context.Context, scope string) error {
	d.mu.Lock()
	fn := d.fn
	d.mu.Unlock()
	if fn == nil {
		return errors.New("the provider declared no reconciler of events")
	}
	return fn(ctx, durable.OpPurge, scope)
}

// MountEvents is the mount that step 5 of plugin check looks up by its name.
func MountEvents(t *testing.T) conformance.Env {
	db := sqlfake.New(t)

	// The fake of sql serves one plugin. The callers have a schema and a role of their own,
	// so the provider has the roles that durable gives it on a site and no others. Each fake
	// is on a root of its own, and the views of both are served on the root of the case.
	var (
		callers  sql.DB
		platform sql.Platform
		drv      driver.Driver
	)
	serve := func(q sqlfake.SchemaRequest, take func(*kernel.Context), keys ...kernel.Dep) driver.SchemaSpec {
		t.Helper()
		spec, _, err := db.ProvisionSchema(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		kerneltest.Mount(kerneltest.New(t), db.Plugin, kernel.Define(kernel.Plugin{ID: "conformance/take", Inject: keys,
			Apply: func(c *kernel.Context, _ any) error { take(c); return nil }}))
		return spec
	}
	other := serve(sqlfake.SchemaRequest{Name: "conformance", Catalog: conformance.State,
		Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, SQL: conformance.StateSQL}}},
		func(c *kernel.Context) { callers, platform = sql.Key.Of(c), sql.PlatformKey.Of(c) }, kernel.Need(sql.Key), kernel.Need(sql.PlatformKey))
	serve(sqlfake.SchemaRequest{Name: events.OutboxName, Owned: []durable.Namespace{events.Outbox}},
		func(c *kernel.Context) { drv = driver.DriverKey.Of(c) }, kernel.Need(driver.DriverKey))

	var mu sync.Mutex
	rows := map[kernel.Entry]launch.ModuleInfo{}
	lf, lp := launchfake.New()
	lf.TableFn = func(e kernel.Entry, _ string) (launch.ModuleInfo, bool) {
		mu.Lock()
		defer mu.Unlock()
		m, ok := rows[e]
		return m, ok
	}
	var kinds declared
	jf, jp := jobsfake.NewWith(time.Now)
	_, tp := tenantsfake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, lp, tp, jp, kernel.Define(kernel.Plugin{ID: "conformance/site",
		Provides: []kernel.AnyKey{sql.Key, driver.DriverKey, durable.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return errors.Join(sql.Key.Provide(c, callers), driver.DriverKey.Provide(c, drv), durable.Key.Provide(c, &kinds))
		}}))
	mount := func(t *testing.T, p kernel.Plugin) *kernel.Fiber {
		f := root.Plugin(p, nil)
		if err := f.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		return f
	}
	registered := lf.Registration()
	provider := mount(t, eventsoutbox.Plugin)
	number := func(ctx context.Context, in func(context.Context, func(sql.Tx) error) error, query string, args ...any) (n int, err error) {
		err = in(ctx, func(tx sql.Tx) error { return drv.Pgx(tx).QueryRow(ctx, query, args...).Scan(&n) })
		return n, err
	}
	denied := func(err error) error {
		if pg := (*pgconn.PgError)(nil); err != nil && (!errors.As(err, &pg) || pg.Code != "42501") {
			t.Errorf("the refusal is %v, want SQLSTATE 42501", err)
		}
		return err
	}
	return conformance.Env{
		Root: root, Provider: provider, Platform: platform, Drained: registered.Drained, Disposed: registered.Disposed,
		Remount: func(t *testing.T) *kernel.Fiber { return mount(t, eventsoutbox.Plugin) },
		Caller: func(t *testing.T, p kernel.Plugin) (*kernel.Fiber, string) {
			apply := p.Apply
			p.Apply = func(c *kernel.Context, cfg any) error {
				e, _ := kernel.EntryOf(c)
				mu.Lock()
				rows[e] = launch.ModuleInfo{ID: p.ID, Scope: p.ID}
				mu.Unlock()
				return apply(c, cfg)
			}
			return mount(t, p), p.ID
		},
		// The relay and its doorbell run by themselves; the jobs run here, on a clock that
		// passes over their backoffs.
		Settle: func(ctx context.Context) error {
			jf.Advance(time.Second)
			if _, err := jf.RunDue(ctx); err != nil && !errors.Is(err, kernel.ErrInactive) {
				return err
			}
			time.Sleep(5 * time.Millisecond)
			return nil
		},
		Purge: func(ctx context.Context, scope string) error {
			if err := root.Settle(t.Context()); err != nil { // the provider has declared its reconciler
				return err
			}
			return kinds.purge(ctx, scope)
		},
		Residue: func(ctx context.Context, scope string) (int, error) {
			return number(ctx, drv.InTx, `SELECT count(DISTINCT s.id) + count(a.seq) FROM events_outbox.subscription s
				LEFT JOIN events_outbox.ack a ON a.subscription_id = s.id WHERE s.scope = $1`, scope)
		},
		Sweep: func(ctx context.Context) error {
			_, err := number(ctx, drv.Maintain, "SELECT events_outbox.sweep('0 s')")
			return err
		},
		CallerRows: func(ctx context.Context) (int, error) {
			return number(ctx, drv.InTx, "SELECT count(*) FROM events_outbox.outbox")
		},
		ReadOutside: func(ctx context.Context) error {
			_, err := number(ctx, drv.Maintain, "SELECT count(*) FROM conformance.conformance_state")
			return denied(err)
		},
		WriteAs: func(ctx context.Context, provider bool, topic string) error {
			return denied(drv.InTx(ctx, func(tx sql.Tx) error {
				raw := drv.Pgx(tx)
				if !provider {
					if _, err := raw.Exec(ctx, "RESET ROLE; SET LOCAL ROLE "+pgx.Identifier{other.Role}.Sanitize()); err != nil {
						return err
					}
				}
				_, err := raw.Exec(ctx, "SELECT events_outbox.emit('written', $1, 'x')", topic)
				return err
			}))
		},
	}
}
