// SPDX-License-Identifier: Apache-2.0

package durable

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	core "github.com/mutex-solutions/aiops-platform/plugins/durable/internal/core"
	"github.com/mutex-solutions/aiops-platform/plugins/durable/internal/ledger"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	driver "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

type fakeMigration struct {
	mu      sync.Mutex
	schemas []string
	roleTx  int
	tx      pgx.Tx
}

func (f *fakeMigration) RoleTx(_ context.Context, fn func(pgx.Tx) error) error {
	f.mu.Lock()
	f.roleTx++
	f.mu.Unlock()
	return fn(f.tx)
}

func (f *fakeMigration) MigrationTx(_ context.Context, schema string, fn func(pgx.Tx) error) error {
	f.mu.Lock()
	f.schemas = append(f.schemas, schema)
	f.mu.Unlock()
	return fn(f.tx)
}

// fakePgx is a minimal pgx.Tx for the migration and grant paths: it answers with no row
// but the version that was written last, and the tables and keys of the durable catalog.
type fakePgx struct {
	pgx.Tx
	version int
	digest  string
}

func (f *fakePgx) Exec(_ context.Context, q string, args ...any) (pgconn.CommandTag, error) {
	if strings.HasPrefix(q, "INSERT INTO") && strings.Contains(q, driver.VersionTable) {
		f.version, f.digest = args[0].(int), args[1].(string)
	}
	return pgconn.NewCommandTag("OK"), nil
}

func (f *fakePgx) QueryRow(context.Context, string, ...any) pgx.Row { return f }

func (f *fakePgx) Query(_ context.Context, q string, _ ...any) (pgx.Rows, error) {
	ds, err := OwnCatalog().Descriptors()
	var rows [][]any
	for _, d := range ds {
		if strings.Contains(q, "FROM pg_index") {
			rows = append(rows, []any{d.Table, d.Key})
			continue
		}
		for _, fd := range slices.Concat(d.Input, d.Output) {
			if strings.Contains(q, "atttypid") {
				rows = append(rows, []any{d.Table, fd.Column, false})
			}
		}
	}
	return &fakeRows{rows: rows}, err
}

func (f *fakePgx) Scan(dest ...any) error {
	switch d := dest[0].(type) {
	case *bool:
		*d = f.version != 0
	case *int:
		*d, *dest[1].(*string) = f.version, f.digest
	}
	return nil
}

type fakeRows struct {
	pgx.Rows
	rows [][]any
	row  []any
}

func (r *fakeRows) Next() bool {
	if len(r.rows) == 0 {
		return false
	}
	r.row, r.rows = r.rows[0], r.rows[1:]
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	for i, d := range dest {
		reflect.ValueOf(d).Elem().Set(reflect.ValueOf(r.row[i]))
	}
	return nil
}
func (*fakeRows) Err() error                    { return nil }
func (*fakeRows) Close()                        {}
func (*fakeRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }

type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func logTo(b *lockedBuffer) kerneltest.Option {
	return kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(b, nil) })
}

// onSite is the row config of a leader on the database of db.
func onSite(db *sqlfake.Bundle) map[string]any { return map[string]any{"rolePrefix": db.RolePrefix} }

func mountProvider(t *testing.T) (*kernel.Root, *kernel.Fiber, *launchfake.Launcher, *Memory) {
	t.Helper()
	db := sqlfake.For(t, Plugin)
	lf, launchP := launchfake.New()
	lf.TableFn = func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: "conformance/registrant", Provides: []string{"kv", "blob", "jobs", "events", "secrets", "sidecars", "external"}}, true
	}
	comp, compP := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	_, tenantsP := tenantsfake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, db.Plugin, launchP, compP, tenantsP)
	mem := NewMemory()
	fib := root.Plugin(NewWithMemory(mem), onSite(db))
	active(t, fib)
	return root, fib, lf, mem
}

func TestDeclareRefusesInvalidArguments(t *testing.T) {
	root, _, _, _ := mountProvider(t)
	var d sd.Durable
	var caller *kernel.Context
	consumer := kernel.Define(kernel.Plugin{
		ID:     "test/durable-declare-consumer",
		Inject: []kernel.Dep{kernel.Need(sd.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			d, caller = sd.Key.Of(c), c
			return nil
		},
	})
	active(t, root.Plugin(consumer, nil))
	rec := func(context.Context, sd.Operation, string) error { return nil }
	for name, call := range map[string]func() error{
		"nil context":    func() error { return d.Declare(nil, sd.KindKV, rec) },
		"unknown kind":   func() error { return d.Declare(caller, sd.Kind("bogus"), rec) },
		"nil reconciler": func() error { return d.Declare(caller, sd.KindKV, nil) },
	} {
		if err := call(); !errors.Is(err, sd.ErrSpec) {
			t.Errorf("%s = %v, want ErrSpec", name, err)
		}
	}
}

// A provider declares its kind from a When sub-fiber. The registration leaves
// when the provider is disposed, before any later purge can reach it.
func TestWhenReconcilerLivesWithItsRegistrant(t *testing.T) {
	root, _, _, _ := mountProvider(t)
	purge := purgeOn(t, root)
	declared := make(chan error, 1)
	calls := 0
	consumer := kernel.Define(kernel.Plugin{
		ID: "test/durable-when-consumer",
		Apply: func(c *kernel.Context, _ any) error {
			c.When([]kernel.Dep{kernel.Need(sd.Key)}, func(w *kernel.Context) error {
				err := sd.Key.Of(w).Declare(w, sd.KindKV, func(context.Context, sd.Operation, string) error {
					calls++
					return nil
				})
				declared <- err
				return err
			})
			return nil
		},
	})
	fib := root.Plugin(consumer, nil)
	active(t, fib)
	select {
	case err := <-declared:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("When body did not declare its reconciler")
	}
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := purge.Purge(t.Context(), "scope", "tenant"); err != nil || calls != 1 {
		t.Fatalf("Purge while registered: calls=%d err=%v", calls, err)
	}
	if err := fib.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := fib.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := purge.Purge(t.Context(), "scope", "tenant"); err != nil || calls != 1 {
		t.Fatalf("Purge after disposal: calls=%d err=%v", calls, err)
	}
}

func TestMountedPrefixOnlyRowMustNotReuseHeldName(t *testing.T) {
	db := sqlfake.For(t, Plugin)
	lf, launchP := launchfake.New()
	comp, compP := compositionfake.New()
	_, tenantsP := tenantsfake.New()
	var entry kernel.Entry
	module := kernel.Define(kernel.Plugin{ID: "aiops/kvonly", Apply: func(c *kernel.Context, _ any) error {
		entry, _ = kernel.EntryOf(c)
		return nil
	}})
	var log lockedBuffer
	root := kerneltest.New(t, logTo(&log))
	kerneltest.Mount(root, db.Plugin, launchP, compP, tenantsP)
	if err := root.Plugin(module, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	mem := NewMemory()
	conn, err := pgx.Connect(t.Context(), db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	if _, err := conn.Exec(t.Context(), `INSERT INTO durable.durable_schema VALUES ('acme/other', 'kvonly', 1, '', 'detached')`); err != nil {
		t.Fatal(err)
	}
	lf.MountedFn = func() map[string]launch.MountedModule {
		return map[string]launch.MountedModule{"row": {Entry: entry}}
	}
	own := lf.TableFn
	lf.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
		if e != entry {
			if own == nil {
				return launch.ModuleInfo{}, false
			}
			return own(e, origin)
		}
		return launch.ModuleInfo{ID: module.ID, Scope: module.ID,
			Durable: launch.Durable{Entries: []any{map[string]any{"kind": "kv"}}}}, true
	}
	comp.Mount(composition.ScopeProcess, []composition.Row{{ID: "row", Plugin: module.ID, State: kernel.Pending}})
	active(t, root.Plugin(NewWithMemory(mem), onSite(db)))
	if got := mem.Namespaces(module.ID, "default"); len(got) != 0 {
		t.Fatalf("a row whose derived name another plugin holds has the namespaces %v", got)
	}
	if text := log.String(); !strings.Contains(text, ledger.ErrNameCollision.Error()) || !strings.Contains(text, "row=row") || !strings.Contains(text, "retry=false") {
		t.Fatalf("the log names no refused row: %s", text)
	}
}

func TestDeclareCreatesNamespaceForMountedScope(t *testing.T) {
	db := sqlfake.For(t, Plugin)
	lf, launchP := launchfake.New()
	comp, compP := compositionfake.New()
	_, tenantsP := tenantsfake.New()
	var rowEntry, consumerEntry kernel.Entry
	var caller *kernel.Context
	rowPlugin := kernel.Define(kernel.Plugin{ID: "aiops/kvonly", Apply: func(c *kernel.Context, _ any) error {
		rowEntry, _ = kernel.EntryOf(c)
		return nil
	}})
	root := kerneltest.New(t)
	kerneltest.Mount(root, db.Plugin, launchP, compP, tenantsP)
	if err := root.Plugin(rowPlugin, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	lf.MountedFn = func() map[string]launch.MountedModule {
		return map[string]launch.MountedModule{"row": {Entry: rowEntry, Origin: "acme/pack"}}
	}
	lf.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
		if e == consumerEntry {
			return launch.ModuleInfo{ID: "test/kv-provider", Provides: []string{"kv"}}, true
		}
		if e == rowEntry {
			return launch.ModuleInfo{ID: rowPlugin.ID, Scope: "acme/pack",
				Durable: launch.Durable{Entries: []any{map[string]any{"kind": "kv"}}}}, true
		}
		return launch.ModuleInfo{}, false
	}
	comp.Mount(composition.ScopeProcess, []composition.Row{{ID: "row", Plugin: rowPlugin.ID, Origin: "acme/pack", State: kernel.Pending}})
	mem := NewMemory()
	if err := root.Plugin(NewWithMemory(mem), onSite(db)).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	var d sd.Durable
	consumer := kernel.Define(kernel.Plugin{ID: "test/kv-provider", Inject: []kernel.Dep{kernel.Need(sd.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			d = sd.Key.Of(c)
			caller = c
			consumerEntry, _ = kernel.EntryOf(c)
			return nil
		}})
	fib := root.Plugin(consumer, nil)
	active(t, fib)
	var got []string
	rec := func(ctx context.Context, op sd.Operation, scope string) error {
		h, _ := tenants.FromContext(ctx)
		got = append(got, string(op)+":"+scope+":"+h.Tenant())
		return nil
	}
	if err := d.Declare(caller, sd.KindKV, rec); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "create:acme/pack:default" {
		t.Fatalf("reconciler calls = %v", got)
	}
	t.Run("replacement provider", func(t *testing.T) {
		tb := t
		if err := fib.Dispose(t.Context()); err != nil {
			tb.Fatal(err)
		}
		if err := fib.Await(t.Context()); err != nil {
			tb.Fatal(err)
		}
		var d2 sd.Durable
		var caller2 *kernel.Context
		next := kernel.Define(kernel.Plugin{ID: "test/kv-provider-2", Inject: []kernel.Dep{kernel.Need(sd.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				d2 = sd.Key.Of(c)
				caller2 = c
				consumerEntry, _ = kernel.EntryOf(c)
				return nil
			}})
		nextFib := root.Plugin(next, nil)
		active(t, nextFib)
		var created []string
		if err := d2.Declare(caller2, sd.KindKV, func(_ context.Context, op sd.Operation, scope string) error {
			if op == sd.OpCreate {
				created = append(created, scope)
			}
			return nil
		}); err != nil {
			tb.Fatal(err)
		}
		if len(created) != 1 || created[0] != "acme/pack" {
			tb.Fatalf("replacement provider create calls = %v", created)
		}
		if err := nextFib.Dispose(t.Context()); err != nil {
			tb.Fatal(err)
		}
		if err := nextFib.Await(t.Context()); err != nil {
			tb.Fatal(err)
		}
		boom := errors.New("create refused")
		var d3 sd.Durable
		var caller3 *kernel.Context
		failing := kernel.Define(kernel.Plugin{ID: "test/kv-provider-3", Inject: []kernel.Dep{kernel.Need(sd.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				d3 = sd.Key.Of(c)
				caller3 = c
				consumerEntry, _ = kernel.EntryOf(c)
				return nil
			}})
		active(t, root.Plugin(failing, nil))
		if err := d3.Declare(caller3, sd.KindKV, func(context.Context, sd.Operation, string) error {
			return boom
		}); !errors.Is(err, boom) {
			tb.Fatalf("Declare failing OpCreate = %v, want %v", err, boom)
		}
		if err := d3.Declare(caller3, sd.KindKV, func(context.Context, sd.Operation, string) error { return nil }); err != nil {
			tb.Fatalf("Declare after one that failed = %v, want the kind free", err)
		}
	})
}

func TestDefinitionOwnedNamespaceNeedsProvidedKey(t *testing.T) {
	db := sqlfake.For(t, Plugin)
	lf, launchP := launchfake.New()
	comp, compP := compositionfake.New()
	_, tenantsP := tenantsfake.New()
	var entry kernel.Entry
	module := kernel.Define(kernel.Plugin{ID: "aiops/events-owner", Apply: func(c *kernel.Context, _ any) error {
		entry, _ = kernel.EntryOf(c)
		return nil
	}})
	var log lockedBuffer
	root := kerneltest.New(t, logTo(&log))
	kerneltest.Mount(root, db.Plugin, launchP, compP, tenantsP)
	if err := root.Plugin(module, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	lf.MountedFn = func() map[string]launch.MountedModule {
		return map[string]launch.MountedModule{"row": {Entry: entry}}
	}
	lf.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
		if e == entry {
			return launch.ModuleInfo{ID: module.ID, Scope: module.ID,
				Durable: launch.Durable{Entries: outboxEntries(t)}}, true
		}
		return launch.ModuleInfo{}, false
	}
	comp.Mount(composition.ScopeProcess, []composition.Row{{ID: "row", Plugin: module.ID, State: kernel.Pending}})
	mem := NewMemory()
	active(t, root.Plugin(NewWithMemory(mem), onSite(db)))
	if text := log.String(); !strings.Contains(text, "needs the plugin to provide") || mem.Known(module.ID) {
		t.Fatalf("definitionOwned without provides is on record or not in the log: %s", text)
	}
}

func TestPluginDeclaresOwnSchemaAndKeys(t *testing.T) {
	if Plugin.ID != ID {
		t.Fatalf("ID = %q, want %q", Plugin.ID, ID)
	}
	keys := map[string]bool{}
	for _, d := range Plugin.Inject {
		keys[d.Key().Name()] = true
	}
	for _, want := range []string{"platformSql", "migrationSql", "moduleTable", "moduleSchemas", "tenantMint", "composition"} {
		if !keys[want] {
			t.Errorf("Inject lacks %q", want)
		}
	}
	provides := map[string]bool{}
	for _, k := range Plugin.Provides {
		provides[k.Name()] = true
	}
	if !provides["durable"] || !provides["durablePurge"] {
		t.Errorf("Provides = %v, want durable and durablePurge", Plugin.Provides)
	}
}

// The registry holds a derived name for one plugin id, detached and purged records
// included (ADR-064 decision 26).
func TestLedgerHoldsNames(t *testing.T) {
	for _, state := range []string{core.StateActive, core.StateDetached, core.StatePurged} {
		m := NewMemory()
		if err := m.LoadSchema(core.Schema{PluginID: "acme/other", Name: "one", Version: 1, State: state}); err != nil {
			t.Fatal(err)
		}
		for what, err := range map[string]error{
			"ClaimName":    second(m.ClaimName("aiops/one")),
			"ClaimSchema":  m.ClaimSchema("aiops/one", ""),
			"RecordSchema": m.RecordSchema("aiops/one", 1, "d"),
			"LoadSchema":   m.LoadSchema(core.Schema{PluginID: "aiops/one", Name: "one", State: core.StateActive}),
		} {
			if !errors.Is(err, ledger.ErrNameCollision) || !strings.Contains(err.Error(), "acme/other") || !strings.Contains(err.Error(), "aiops/one") {
				t.Errorf("%s of a name held by a %s record = %v, want ErrNameCollision naming both ids", what, state, err)
			}
		}
		if _, err := m.ClaimName("acme/one"); err != nil {
			t.Errorf("a name of its own = %v", err)
		}
	}
	m := NewMemory()
	if err := m.LoadSchema(core.Schema{PluginID: "aiops/one", Name: "one", State: "gone"}); !errors.Is(err, ledger.ErrDeclaration) {
		t.Errorf("an unknown state = %v, want ErrDeclaration", err)
	}
}

func second(_ string, err error) error { return err }

func TestLedgerKeepsTheStateOfARecord(t *testing.T) {
	m := NewMemory()
	if m.Known("aiops/one") {
		t.Error("an empty ledger knows a plugin")
	}
	if err := m.ClaimSchema("aiops/one", ""); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(m.RecordSchema("aiops/one", 2, "d"), m.Detach("aiops/one"), m.RecordSchema("aiops/one", 3, "e")); err != nil {
		t.Fatal(err)
	}
	if err := m.ClaimSchema("aiops/one", ""); err != nil || !m.Detached("aiops/one") || m.SchemaVersion("aiops/one") != 3 || !m.Known("aiops/one") {
		t.Errorf("detached=%v version=%d, %v; want a detached record at version 3", m.Detached("aiops/one"), m.SchemaVersion("aiops/one"), err)
	}
	if err := m.RecordNamespace("aiops/one", "aiops/one", "default", sd.KindKV, "aiops/one"); err != nil || m.Namespaces("aiops/one", "default")[0].State != core.StateDetached {
		t.Errorf("a new record of a detached scope is %+v, %v; want detached", m.Namespaces("aiops/one", "default"), err)
	}
	if err := m.Attach("aiops/one"); err != nil || m.Detached("aiops/one") || m.SchemaVersion("aiops/one") != 3 || m.Namespaces("aiops/one", "default")[0].State != core.StateActive {
		t.Errorf("after Attach: detached=%v version=%d, %v", m.Detached("aiops/one"), m.SchemaVersion("aiops/one"), err)
	}
}

func TestParseDeclarations(t *testing.T) {
	digest := strings.Repeat("a", 64)
	valid := []any{
		map[string]any{"kind": "schema", "version": int64(1), "migrator": false,
			"migrations": []any{map[string]any{"kind": "expand", "version": int64(1)}},
			"catalog":    digest, "platformTables": []any{}},
		map[string]any{"kind": "kv"},
		map[string]any{"kind": "blob"},
		map[string]any{"kind": "secretScope"},
		map[string]any{"kind": "jobKind", "name": "deliver", "class": "deliver"},
	}
	d, err := core.ParseDeclarations("aiops-test/sample", "", "artifact/id", "aiops_", valid)
	if err != nil {
		t.Fatal(err)
	}
	if d.SchemaName != "aiops_test__sample" || d.Scope != "artifact/id" || !d.KV || !d.Blob || !d.Secrets || len(d.JobKinds) != 1 {
		t.Errorf("declaration = %+v", d)
	}
	if !strings.HasPrefix(d.RoleName, "aiops_p_aiops_test__sample") {
		t.Errorf("role = %q", d.RoleName)
	}
	bad := []struct {
		name    string
		entries []any
		want    error
	}{
		{"contract", []any{map[string]any{"kind": "schema", "version": int64(1), "migrator": false,
			"migrations": []any{map[string]any{"kind": "contract", "version": int64(1)}},
			"catalog":    digest, "platformTables": []any{}}}, core.ErrContractMigration},
		{"sidecar", []any{map[string]any{"kind": "sidecar", "name": "engine"}}, core.ErrUnsupported},
		{"external twice", []any{map[string]any{"kind": "external", "name": "backend"}, map[string]any{"kind": "external", "name": "backend"}}, ledger.ErrDeclaration},
		{"external of no name", []any{map[string]any{"kind": "external", "name": "Backend"}}, ledger.ErrDeclaration},
		{"bad digest", []any{map[string]any{"kind": "schema", "version": int64(1), "migrator": false,
			"migrations": []any{map[string]any{"kind": "expand", "version": int64(1)}},
			"catalog":    "x", "platformTables": []any{}}}, ledger.ErrDeclaration},
		{"unknown kind", []any{map[string]any{"kind": "later"}}, ledger.ErrDeclaration},
	}
	for _, tc := range bad {
		if _, err := core.ParseDeclarations("aiops/x", "", "", "aiops_", tc.entries); !errors.Is(err, tc.want) {
			t.Errorf("%s: ParseDeclarations = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestDeclareChecksProvidedKeyAndPurgeMintsHandle(t *testing.T) {
	db := sqlfake.For(t, Plugin)
	lf, launchP := launchfake.New()
	lf.TableFn = func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: "aiops/registrant", Provides: []string{"blob"}}, true
	}
	comp, compP := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	_, tenantsP := tenantsfake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, db.Plugin, launchP, compP, tenantsP)
	fib := root.Plugin(NewWithMemory(NewMemory()), onSite(db))
	active(t, fib)
	var d sd.Durable
	var p sd.Purge
	var ctx *kernel.Context
	consumer := kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(sd.Key), kernel.Need(sd.PurgeKey)},
		Apply: func(c *kernel.Context, _ any) error {
			ctx = c
			d = sd.Key.Of(c)
			p = sd.PurgeKey.Of(c)
			return nil
		}})
	active(t, root.Plugin(consumer, nil))
	if err := d.Declare(ctx, sd.KindKV, func(context.Context, sd.Operation, string) error { return nil }); !errors.Is(err, core.ErrKindNotProvided) {
		t.Errorf("Declare kv by blob provider = %v, want core.ErrKindNotProvided", err)
	}
	gotTenant := ""
	gotOp := sd.Operation("")
	if err := d.Declare(ctx, sd.KindBlob, func(c context.Context, op sd.Operation, scope string) error {
		h, ok := tenants.FromContext(c)
		if ok {
			gotTenant = h.Tenant()
		}
		gotOp = op
		if scope != "acme/one" {
			t.Errorf("scope = %q", scope)
		}
		return nil
	}); err != nil {
		t.Fatalf("Declare blob = %v", err)
	}
	if _, err := p.Purge(t.Context(), "acme/one", "acme"); err != nil {
		t.Fatalf("Purge = %v", err)
	}
	if gotTenant != "acme" || gotOp != sd.OpPurge {
		t.Errorf("reconciler got tenant %q op %q", gotTenant, gotOp)
	}
}

// purgeOn returns durablePurge as a consumer on root resolves it.
func purgeOn(t testing.TB, root *kernel.Root) (p sd.Purge) {
	t.Helper()
	active(t, root.Plugin(kernel.Define(kernel.Plugin{ID: "test/purge-caller", Inject: []kernel.Dep{kernel.Need(sd.PurgeKey)},
		Apply: func(c *kernel.Context, _ any) error { p = sd.PurgeKey.Of(c); return nil }}), nil))
	return p
}

func active(t testing.TB, f *kernel.Fiber) {
	t.Helper()
	if err := f.Await(t.Context()); err != nil {
		t.Fatalf("Await: %v", err)
	}
	if st, err := f.State(t.Context()); err != nil || st != kernel.Active {
		t.Fatalf("state = %v, %v; want ACTIVE", st, err)
	}
}

func TestOwnCatalogCompilesAndDigests(t *testing.T) {
	c := OwnCatalog()
	ds, err := c.Descriptors()
	if err != nil {
		t.Fatalf("Descriptors = %v", err)
	}
	if len(ds) != 6 {
		t.Fatalf("operations = %d, want 6", len(ds))
	}
	tables := map[string]bool{}
	for _, d := range ds {
		tables[d.Table] = true
		for _, f := range append(append([]sql.Field{}, d.Input...), d.Output...) {
			if f.Column == "tenant_id" {
				t.Errorf("%s maps tenant_id on platform table %s", d.Name, d.Table)
			}
		}
	}
	if !tables["durable_schema"] || !tables["durable_namespace"] || !tables["durable_owned"] {
		t.Errorf("catalog tables = %v", tables)
	}
	digest, err := c.Digest()
	if err != nil || len(digest) != 64 {
		t.Fatalf("Digest = %q, %v", digest, err)
	}
	entries, err := core.OwnDurable().Entries()
	if err != nil {
		t.Fatal(err)
	}
	schema, _ := entries[0].(map[string]any)
	if schema["catalog"] != digest {
		t.Errorf("manifest catalog = %v, digest = %q", schema["catalog"], digest)
	}
}

type testTx struct {
	exec func(sql.Descriptor, any) (any, error)
}

func (*testTx) AfterCommit(func())     {}
func (*testTx) OnRollback(func())      {}
func (*testTx) Tenant() tenants.Handle { return tenants.Handle{} }
func (t *testTx) ExecOperation(_ context.Context, d sql.Descriptor, in any) (any, error) {
	return t.exec(d, in)
}

type testLease struct{}

func (testLease) Done() <-chan struct{}         { return nil }
func (testLease) Check(context.Context) error   { return nil }
func (testLease) Release(context.Context) error { return nil }

type testPlatform struct {
	exec func(sql.Descriptor, any) (any, error)
}

func (p *testPlatform) InTx(_ context.Context, fn func(sql.Tx) error) error {
	return fn(&testTx{exec: p.exec})
}
func (p *testPlatform) PlatformTx(ctx context.Context, fn func(sql.Tx) error) error {
	return p.InTx(ctx, fn)
}
func (p *testPlatform) Lock(context.Context, int64) (sql.Lease, error) {
	return testLease{}, nil
}

func TestPersistenceThroughPlatformFake(t *testing.T) {
	var calls []sql.Descriptor
	exec := func(d sql.Descriptor, in any) (any, error) {
		calls = append(calls, d)
		switch d.Name {
		case "list_schemas":
			return []core.SchemaRow{{PluginID: "acme/old", SchemaName: "acme__old", Version: 2, State: "detached"}}, nil
		case "list_namespaces":
			return []NamespaceRow{{Scope: "acme/old", Tenant: "t1", Kind: "kv", Name: "old_kv", PluginID: "acme/old", State: "active"}}, nil
		case "list_owned":
			return []core.OwnedRow{{Key: "events", PluginID: "acme/old", State: "detached"}}, nil
		case "upsert_schema":
			return in.(core.SchemaRow), nil
		case "upsert_namespace":
			return in.(NamespaceRow), nil
		default:
			return nil, nil
		}
	}
	fm := &fakeMigration{tx: &fakePgx{}}
	platP := kernel.Define(kernel.Plugin{
		ID:       "test/durable-platform",
		Provides: []kernel.AnyKey{sql.PlatformKey, driver.MigrationKey},
		Apply: func(c *kernel.Context, _ any) error {
			if err := sql.PlatformKey.Provide(c, &testPlatform{exec: exec}); err != nil {
				return err
			}
			return driver.MigrationKey.Provide(c, fm)
		},
	})
	lf, launchP := launchfake.New()
	lf.TableFn = func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: "conformance/registrant", Provides: []string{"kv", "blob", "jobs", "events", "secrets", "sidecars", "external"}}, true
	}
	_, compP := compositionfake.New()
	_, tenantsP := tenantsfake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, platP, launchP, compP, tenantsP)
	mem := NewMemory()
	fib := root.Plugin(NewWithMemory(mem), nil)
	active(t, fib)
	if mem.SchemaVersion("acme/old") != 2 || !mem.Detached("acme/old") {
		t.Errorf("loaded old schema version=%d detached=%v", mem.SchemaVersion("acme/old"), mem.Detached("acme/old"))
	}
	if got := mem.Namespaces("acme/old", "t1"); len(got) != 1 || got[0].Name != "old_kv" {
		t.Errorf("loaded namespaces = %v", got)
	}
	if got := mem.Owned(); len(got) != 1 || got[0] != (core.Owned{Key: "events", PluginID: "acme/old", State: "detached"}) {
		t.Errorf("loaded providers = %v", got)
	}
	found := false
	for _, d := range calls {
		if d.Name == "upsert_schema" && d.Table == "durable_schema" && d.Kind == sql.KindUpsert {
			found = true
		}
	}
	if !found {
		t.Errorf("calls = %v, want upsert_schema on durable_schema", calls)
	}
	if err := mem.RecordNamespace("acme/one", "acme/one", "tenant-a", sd.KindKV, "kv_prefix"); err != nil {
		t.Fatal(err)
	}
	found = false
	for _, d := range calls {
		if d.Name == "upsert_namespace" && d.Table == "durable_namespace" && d.Kind == sql.KindUpsert {
			found = true
		}
	}
	if !found {
		t.Errorf("calls after RecordNamespace = %v, want upsert_namespace", calls)
	}
	if len(mem.Namespaces("acme/one", "tenant-a")) != 1 {
		t.Errorf("namespaces = %v", mem.Namespaces("acme/one", "tenant-a"))
	}
}
