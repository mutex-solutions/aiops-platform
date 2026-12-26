// SPDX-License-Identifier: Apache-2.0

package sqlpostgres

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestRowProvidesAndInjectsTheAllowedKeys(t *testing.T) {
	if len(Plugin.Provides) != 2 || Plugin.Provides[0] != kernel.AnyKey(sql.Key) || Plugin.Provides[1] != kernel.AnyKey(driver.DriverKey) {
		t.Fatalf("Provides = %v, want sql and sqlDriver", Plugin.Provides)
	}
	var needs []string
	for _, d := range Plugin.Inject {
		needs = append(needs, d.Key().Name())
	}
	if want := []string{launch.ModuleTableKey.Name(), launch.AvailabilityRecheckKey.Name(), kernel.LoggerKey.Name(), metrics.Key.Name(), health.Key.Name()}; !slices.Equal(needs, want) {
		t.Fatalf("Inject = %v, want %v", needs, want)
	}
}

func TestConfigValidationAndSchema(t *testing.T) {
	valid := map[string]any{"dsn": "postgres://u:p@localhost:5432/db", "rolePrefix": "sitea_"}
	if _, err := Plugin.Decode(valid); err != nil {
		t.Fatalf("Decode(valid) = %v", err)
	}
	for _, tc := range []map[string]any{
		{},
		{"dsn": "postgres://u:p@localhost:5432/db"},
		{"rolePrefix": "sitea_"},
		{"dsn": "not a dsn", "rolePrefix": "sitea_"},
		{"dsn": "postgres://u:p@localhost:5432/db", "rolePrefix": "Bad_"},
		{"dsn": "postgres://u:p@localhost:5432/db", "rolePrefix": "site_a_"},
		{"dsn": "postgres://u:p@localhost:5432/db", "rolePrefix": "sitea_", "extra": 1},
	} {
		if _, err := Plugin.Decode(tc); err == nil {
			t.Errorf("Decode(%v) accepted invalid config", tc)
		}
	}
	g, err := plugin.Generate(Plugin)
	if err != nil {
		t.Fatal(err)
	}
	props, _ := g.ConfigSchema["properties"].(map[string]any)
	var got []string
	for k := range props {
		got = append(got, k)
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"dsn", "rolePrefix"}) {
		t.Errorf("configSchema properties = %v", props)
	}
}

// TestNeedOfADeclaration: what a caller waits for follows from its declaration alone.
func TestNeedOfADeclaration(t *testing.T) {
	schema := map[string]any{"kind": "schema", "version": int64(3)}
	outbox := map[string]any{"kind": "definitionOwned", "key": "events", "name": "events_outbox", "version": int64(1)}
	all := facts{plugin: true, maintenance: true, version: 3, owned: true}
	for name, c := range map[string]struct {
		entries            []any
		maintenance        string
		missing            facts // one of what it needs is not there
		sql, sqlAtMissing  bool
		driver, driverLess bool
		says               string // of what is missing
	}{
		"no namespace":        {nil, "", facts{version: 3, owned: true}, false, false, true, false, `no role "sitea_p_acme__part"`},
		"a schema":            {[]any{schema}, "sitea_m_acme__part", facts{plugin: true, version: 3, owned: true}, true, true, true, false, `no role "sitea_m_acme__part"`},
		"an older schema":     {[]any{schema}, "sitea_m_acme__part", facts{plugin: true, maintenance: true, version: 2, owned: true}, true, false, true, false, `"acme__part" is at version 2, and the plugin needs 3`},
		"a refused catalog":   {[]any{schema}, "sitea_m_acme__part", facts{plugin: true, maintenance: true, version: 3, owned: true, refused: "why"}, true, false, true, false, "why"},
		"a migrator":          {[]any{map[string]any{"kind": "schema", "version": int64(3), "migrator": true}}, "", facts{version: 3, owned: true}, true, true, true, false, "no role"},
		"an outbox":           {[]any{outbox}, "sitea_m_acme__part", facts{plugin: true, maintenance: true}, false, false, true, false, "events_outbox"},
		"an outbox, one role": {[]any{outbox}, "sitea_m_acme__part", facts{plugin: true, owned: true}, false, false, true, false, `no role "sitea_m_acme__part"`},
	} {
		n, err := needOf("sitea_", launch.ModuleInfo{ID: "acme/part", Durable: launch.Durable{Entries: c.entries}})
		if err != nil || n.role != "sitea_p_acme__part" || n.maintenance != c.maintenance {
			t.Errorf("%s: roles %q and %q, %v; want the maintenance role %q", name, n.role, n.maintenance, err, c.maintenance)
		}
		if got := []bool{servesSQL(n, all), servesSQL(n, c.missing), servesDriver(n, all), servesDriver(n, c.missing)}; !slices.Equal(got, []bool{c.sql, c.sqlAtMissing, c.driver, c.driverLess}) {
			t.Errorf("%s: sql and sqlDriver, each with all and without one thing, are served %v", name, got)
		}
		if why := lacks(n, c.missing); !strings.Contains(why, c.says) {
			t.Errorf("%s: the reason is %q, want %q in it", name, why, c.says)
		}
	}
	for name, info := range map[string]launch.ModuleInfo{
		"no plugin id":        {ID: "part"},
		"an outbox, no name":  {ID: "acme/part", Durable: launch.Durable{Entries: []any{map[string]any{"kind": "definitionOwned", "version": int64(1)}}}},
		"an outbox, no level": {ID: "acme/part", Durable: launch.Durable{Entries: []any{map[string]any{"kind": "definitionOwned", "name": "x"}}}},
		"a schema at zero":    {ID: "acme/part", Durable: launch.Durable{Entries: []any{map[string]any{"kind": "schema", "version": int64(0)}}}},
	} {
		if _, err := needOf("sitea_", info); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
}

// answering is the row with source in the place of its reads of the database.
func answering(source func(context.Context) (version int, err error)) kernel.Plugin {
	p := Plugin
	return plugin.Define(plugin.Spec[Config]{ID: p.ID, Inject: p.Inject, Provides: p.Provides, Validate: validate,
		Apply: func(c *kernel.Context, cfg *Config) error {
			r := newRow(c, *cfg)
			r.read = func(ctx context.Context, _ need) (facts, error) {
				v, err := source(ctx)
				return facts{plugin: true, maintenance: true, owned: true, version: v}, err
			}
			return r.apply()
		}})
}

func TestSchemaOfReadsModuleDeclaration(t *testing.T) {
	info := launch.ModuleInfo{ID: "aiops/kv-postgres", Durable: launch.Durable{Entries: []any{
		map[string]any{"kind": "kv"},
		map[string]any{"kind": "schema", "version": int64(3), "catalog": "abc",
			"platformTables": []any{"p", "q"}},
	}}}
	sc, ok, err := SchemaOf(info)
	if err != nil || !ok || sc.Version != 3 || sc.CatalogDigest != "abc" || !slices.Equal(sc.PlatformTables, []string{"p", "q"}) {
		t.Fatalf("SchemaOf = %+v, %v, %v", sc, ok, err)
	}
	if _, ok, err := SchemaOf(launch.ModuleInfo{ID: "x"}); ok || err != nil {
		t.Errorf("SchemaOf(no schema) = %v, %v", ok, err)
	}
	if _, _, err := SchemaOf(launch.ModuleInfo{ID: "x", Durable: launch.Durable{Entries: []any{
		map[string]any{"kind": "schema", "version": int64(0)},
	}}}); err == nil {
		t.Error("SchemaOf accepted version 0")
	}
}

// TestAvailableWithholdsUntilVersionNotified: a notification alone has the version read
// again. The database of the row takes the connection of its listener and says nothing. One
// that refused it would begin an outage at a moment of its own, in which a check gives the
// last answer and leaves the read to the row (ADR-064 decision 8).
func TestAvailableWithholdsUntilVersionNotified(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = silent.Close() })
	var version atomic.Int64
	version.Store(1)
	tableFake, tablePlugin := launchfake.New()
	tableFake.TableFn = func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: "aiops-test/consumer", Durable: launch.Durable{Entries: []any{
			map[string]any{"kind": "schema", "version": int64(2)},
		}}}, true
	}
	root := kerneltest.New(t)
	kerneltest.Mount(root, tablePlugin)
	provider := answering(func(context.Context) (int, error) {
		return int(version.Load()), nil
	})
	if err := root.Plugin(provider, map[string]any{"dsn": "postgres://u:p@" + silent.Addr().String() + "/db", "rolePrefix": "sitea_"}).Await(t.Context()); err != nil {
		t.Fatalf("provider: %v", err)
	}
	applied := false
	consumer := kernel.Define(kernel.Plugin{
		ID:     "test/wait-consumer",
		Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(driver.DriverKey)},
		Apply:  func(*kernel.Context, any) error { applied = true; return nil },
	})
	cf := root.Plugin(consumer, nil)
	if err := root.Settle(t.Context()); err != nil { // the check has ended
		t.Fatal(err)
	}
	if st, err := cf.State(t.Context()); err != nil || st != kernel.Pending {
		t.Fatalf("consumer before version applied = %v, %v; want PENDING", st, err)
	}
	version.Store(2)
	if err := root.Notify(t.Context(), sql.Key, driver.DriverKey); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st, err := cf.State(t.Context()); err != nil || st != kernel.Active || !applied {
		t.Fatalf("consumer after version applied = %v, %v, applied=%v; want ACTIVE", st, err, applied)
	}
}

// TestAvailabilityAsksAgainAfterAFailedRead: a read that gets no answer says nothing of the
// schema, so the row asks again by itself. No notification comes, since the listener of the
// row may have lost no connection (ADR-064 decision 8).
func TestAvailabilityAsksAgainAfterAFailedRead(t *testing.T) {
	root := kerneltest.New(t)
	tableFake, tablePlugin := launchfake.New()
	tableFake.TableFn = func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: "aiops-test/consumer", Durable: launch.Durable{Entries: []any{
			map[string]any{"kind": "schema", "version": int64(1)},
		}}}, true
	}
	tableFake.AvailabilityRecheckFn = func(k kernel.AnyKey) error { return root.Notify(t.Context(), k) }
	kerneltest.Mount(root, tablePlugin)
	var fail atomic.Bool
	fail.Store(true)
	provider := answering(func(context.Context) (int, error) {
		if fail.Load() {
			return 0, errors.New("connection reset")
		}
		return 1, nil
	})
	if err := root.Plugin(provider, map[string]any{"dsn": "postgres://u:p@localhost:1/db", "rolePrefix": "sitea_"}).Await(t.Context()); err != nil {
		t.Fatalf("provider: %v", err)
	}
	cf := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/error-wait-consumer", Inject: []kernel.Dep{kernel.Need(sql.Key)},
		Apply: func(*kernel.Context, any) error { return nil }}), nil)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st, err := cf.State(t.Context()); err != nil || st != kernel.Pending {
		t.Fatalf("consumer while the read fails = %v, %v; want PENDING", st, err)
	}
	fail.Store(false)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if st, err := cf.State(t.Context()); err != nil || st == kernel.Active {
			if err != nil {
				t.Error(err)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the consumer is still PENDING once the read would succeed")
		}
	}
}

// An outage unloads no consumer (ADR-064 decision 8): a read that gets no answer keeps the
// last one, within the load deadline also when the database hangs, and an answer that the
// schema is not there withholds the keys.
func TestAvailabilityOutlivesAnOutage(t *testing.T) {
	tableFake, tablePlugin := launchfake.New()
	tableFake.TableFn = func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: "aiops-test/consumer", Durable: launch.Durable{Entries: []any{
			map[string]any{"kind": "schema", "version": int64(1)},
		}}}, true
	}
	root := kerneltest.New(t, kerneltest.WithDeadlines(time.Second, 10*time.Second, 10*time.Second))
	tableFake.AvailabilityRecheckFn = func(k kernel.AnyKey) error { return root.Notify(t.Context(), k) }
	kerneltest.Mount(root, tablePlugin)
	type source func(context.Context) (int, error)
	says := func(version int, err error) source {
		return func(context.Context) (int, error) { return version, err }
	}
	var answer atomic.Pointer[source]
	set := func(s source) { answer.Store(&s) }
	set(says(1, nil))
	if err := root.Plugin(answering(func(ctx context.Context) (int, error) { return (*answer.Load())(ctx) }),
		map[string]any{"dsn": "postgres://u:p@localhost:1/db", "rolePrefix": "sitea_"}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	applied := 0
	f := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/outage-consumer", Inject: []kernel.Dep{kernel.Need(sql.Key)},
		Apply: func(*kernel.Context, any) error { applied++; return nil }}), nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		what   string
		answer source
		want   kernel.State
	}{
		{"no connection", says(0, errors.New("connection refused")), kernel.Active},
		{"an end of the session", says(0, &pgconn.PgError{Code: "57P01", Message: "terminating connection due to administrator command"}), kernel.Active},
		{"a database that hangs", func(ctx context.Context) (int, error) { <-ctx.Done(); return 0, ctx.Err() }, kernel.Active},
		{"no schema", says(0, nil), kernel.Pending},
		{"no connection after that", says(0, errors.New("connection refused")), kernel.Pending},
	} {
		set(c.answer)
		if err := root.Notify(t.Context(), sql.Key); err != nil {
			t.Fatal(err)
		}
		// While the state is to stay, the row asks again meanwhile. A new one comes with the
		// answer to that, for which the row waits longer each time that it gets none.
		var st kernel.State
		limit := map[kernel.State]time.Duration{kernel.Active: 1200 * time.Millisecond, kernel.Pending: 20 * time.Second}[c.want]
		for end := time.Now().Add(limit); time.Now().Before(end) && (st == "" || (st == c.want) == (c.want == kernel.Active)); time.Sleep(10 * time.Millisecond) {
			var err error
			if st, err = f.State(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if st != c.want {
			t.Errorf("after %s the consumer is %v, want %v", c.what, st, c.want)
		}
	}
	if applied != 1 {
		t.Errorf("the consumer was applied %d times", applied)
	}
}

func TestAvailabilityVersionQueryIsCanceledOnRecheck(t *testing.T) {
	tableFake, tablePlugin := launchfake.New()
	tableFake.TableFn = func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: "aiops-test/consumer", Durable: launch.Durable{Entries: []any{
			map[string]any{"kind": "schema", "version": int64(2)},
		}}}, true
	}
	root := kerneltest.New(t)
	kerneltest.Mount(root, tablePlugin)
	var calls atomic.Int32
	started := make(chan struct{})
	version := atomic.Int32{}
	version.Store(0)
	provider := answering(func(ctx context.Context) (int, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-ctx.Done()
			return 0, ctx.Err()
		}
		return int(version.Load()), nil
	})
	if err := root.Plugin(provider, map[string]any{"dsn": "postgres://u:p@localhost:5432/db", "rolePrefix": "sitea_"}).Await(t.Context()); err != nil {
		t.Fatalf("provider: %v", err)
	}
	consumer := kernel.Define(kernel.Plugin{
		ID:     "test/cancel-wait-consumer",
		Inject: []kernel.Dep{kernel.Need(sql.Key)},
		Apply:  func(*kernel.Context, any) error { return nil },
	})
	cf := root.Plugin(consumer, nil)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("availability check did not call the version source")
	}
	version.Store(2)
	if err := root.Notify(t.Context(), sql.Key); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		st, err := cf.State(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if st == kernel.Active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("superseding availability check stayed blocked on the stale version query")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestApplyAvailableAndRelease covers the provider's availability binding and its
// ErrInactive guard after release without a live PostgreSQL server: a fake version
// source answers the applied schema version, and after disposal every view refuses
// before it would open a pool.
func TestApplyAvailableAndRelease(t *testing.T) {
	var mu sync.Mutex
	var rechecked []string
	tableFake, tablePlugin := launchfake.New()
	tableFake.TableFn = func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: "aiops-test/consumer", Durable: launch.Durable{Entries: []any{
			map[string]any{"kind": "schema", "version": int64(2)},
		}}}, true
	}
	tableFake.AvailabilityRecheckFn = func(k kernel.AnyKey) error {
		mu.Lock()
		rechecked = append(rechecked, k.Name())
		mu.Unlock()
		return nil
	}
	root := kerneltest.New(t)
	kerneltest.Mount(root, tablePlugin)

	provider := answering(func(context.Context) (int, error) { return 2, nil })
	pf := root.Plugin(provider, map[string]any{"dsn": "postgres://u:p@localhost:5432/db", "rolePrefix": "sitea_"})
	if err := pf.Await(t.Context()); err != nil {
		t.Fatalf("provider: %v", err)
	}
	var db sql.DB
	var drv driver.Driver
	var consumerCtx *kernel.Context
	consumer := kernel.Define(kernel.Plugin{
		ID:     "test/sql-consumer",
		Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error {
			consumerCtx, db, drv = c, sql.Key.Of(c), driver.DriverKey.Of(c)
			return nil
		},
	})
	cf := root.Plugin(consumer, nil)
	if err := cf.Await(t.Context()); err != nil {
		t.Fatalf("consumer did not become ACTIVE: %v", err)
	}
	_ = consumerCtx
	if err := pf.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = pf.Await(t.Context())
	_ = root.Settle(t.Context())

	ctx := t.Context()
	if err := db.InTx(ctx, func(sql.Tx) error { return nil }); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("db.InTx after release = %v, want ErrInactive", err)
	}
	if _, err := db.SchemaVersion(ctx); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("db.SchemaVersion after release = %v, want ErrInactive", err)
	}
	for name, run := range map[string]func() error{
		"InTx":     func() error { return drv.InTx(ctx, func(sql.Tx) error { return nil }) },
		"Maintain": func() error { return drv.Maintain(ctx, func(sql.Tx) error { return nil }) },
		"Pool":     func() error { _, err := drv.Pool(ctx); return err },
		"Listen":   func() error { _, err := drv.Listen(ctx, "chan"); return err },
		"As":       func() error { return drv.As(nil, func(context.Context) error { return nil }) },
	} {
		if err := run(); !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("driver %s after release = %v, want ErrInactive", name, err)
		}
	}
	if drv.Pgx(nil) != nil {
		t.Error("Pgx(nil) is not nil")
	}
}
