// SPDX-License-Identifier: Apache-2.0

package tenanttrees_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditsuite "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/conformance"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	blobsuite "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/conformance"
	blobfake "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	durablefake "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	kvsuite "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/conformance"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	secretssuite "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/conformance"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	sidecarssuite "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/conformance"
	sidecarsfake "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	sqlsuite "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantssuite "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/conformance"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	treessuite "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The row provides a key of eight definitions, and so its attestation names the suite of each
// (gate check 10). That of tenantTrees runs on the row as it is. Each of the other seven runs on
// the fake of its definition, and every call that is for a tenant goes through the view that the
// row provides in the tree of that tenant, under a context that carries the handle of another.
// The names of the mounts are those that step 5 of plugin check looks up.
func TestConformance(t *testing.T) { treessuite.Run(t, MountTenanttrees) }

func TestConformanceOfTheBoundViews(t *testing.T) {
	t.Run("audit", func(t *testing.T) { auditsuite.Run(t, MountAudit) })
	t.Run("blob", func(t *testing.T) { blobsuite.Run(t, MountBlob) })
	t.Run("kv", func(t *testing.T) { kvsuite.Run(t, MountKv) })
	t.Run("secrets", func(t *testing.T) { secretssuite.Run(t, MountSecrets) })
	t.Run("sidecars", func(t *testing.T) { sidecarssuite.Run(t, MountSidecars) })
	t.Run("sql", func(t *testing.T) { sqlsuite.Run(t, MountSql) })
	t.Run("tenants", func(t *testing.T) { tenantssuite.Run(t, MountTenants) })
}

// MountTenanttrees mounts the row on a loader whose entries run.
func MountTenanttrees(t *testing.T, rows []treessuite.Row) *treessuite.Site {
	var scoped []row
	for _, r := range rows {
		scoped = append(scoped, row{r.ID, r.Plugin, r.Registers})
	}
	s := newSite(t, scoped)
	s.dir.Put(tenants.Record{ID: treessuite.Suspended, Status: "suspended"}, tenants.Limits{})
	for _, r := range rows {
		for _, tenant := range r.Off {
			s.dir.Disable(r.ID, tenant)
		}
	}
	s.trees("default", treessuite.Acme, treessuite.Globex)
	for _, e := range (reader{s.loader}).Mounted(composition.ScopeProcess) {
		_, _ = s.loader.Await(t.Context(), e.ID)
	}
	return &treessuite.Site{Root: s.root, Provider: s.fibers["trees"]}
}

var houses sync.Map // of *testing.T

// door is what the copy of one row holds in the tree of a tenant.
type door struct {
	c       *kernel.Context
	audit   audit.Audit
	blob    blob.Blob
	kv      kv.KV
	secrets secrets.Secrets
	sql     sql.DB
	tenants tenants.BoundTenant
}

// house is a site with a door in each tree. What it has for the process keys hands each call on
// to the view that the caller of the door put into the call: one of the root of the suite.
type house struct {
	*site
	view interface{ Ensure(context.Context) error }

	mu    sync.Mutex
	doors map[string]door // by tenant
}

// newHouse returns the house of the case. A case that mounts its provider twice has one: a hook
// is a value of the process, so the rows of two roots would hear each other's loader.
func newHouse(t *testing.T) *house {
	if h, ok := houses.Load(t); ok {
		return h.(*house)
	}
	h := &house{doors: map[string]door{}}
	houses.Store(t, h)
	t.Cleanup(func() { houses.Delete(t) })
	p := toy("test/door", []kernel.Dep{kernel.Need(audit.Bound), kernel.Need(blob.Bound), kernel.Need(kv.Bound), kernel.Need(secrets.Bound), kernel.Need(sql.Bound), kernel.Need(tenants.Bound)},
		func(c *kernel.Context) error {
			of, _ := tenants.Scope.From(c)
			h.mu.Lock()
			defer h.mu.Unlock()
			h.doors[of.Tenant()] = door{c, audit.Bound.Of(c), blob.Bound.Of(c), kv.Bound.Of(c), secrets.Bound.Of(c), sql.Bound.Of(c), tenants.Bound.Of(c)}
			return nil
		})
	h.site = newSite(t, []row{{id: "door", plugin: p}}, relays(audit.Key, audit.Audit(auditRelay{})), relays(blob.Key, blob.Blob(blobRelay{})),
		relays(kv.Key, kv.KV(kvRelay{})), relays(secrets.Key, secrets.Secrets(secretsRelay{})), relays(sql.Key, sql.DB(sqlRelay{})))
	h.view = h.trees("acme")
	return h
}

func relays[T any](k kernel.Key[T], v T) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/relay-" + k.Name(), Provides: []kernel.AnyKey{k}, Apply: func(c *kernel.Context, _ any) error { return k.Provide(c, v) }})
}

// of returns the door of the tenant, whose tree it has made where there is none.
func (h *house) of(tenant string) door {
	h.Helper()
	if h.view.Ensure(h.as(tenant)) != nil {
		h.dir.Put(tenants.Record{ID: tenant, Status: tenants.StatusActive}, tenants.Limits{})
		if err := h.saga.Make(h.as(tenant)); err != nil {
			h.Fatal(err)
		}
	}
	h.runs("@" + tenant + "/door")
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.doors[tenant]
}

type relayed struct{}

// to returns the view that serves a call under ctx, and the context for it: that of the door of
// the tenant, which hands on to inner, or inner itself for a call of no tenant, which has no tree.
func to[T any](h *house, ctx context.Context, inner T, pick func(door) T) (context.Context, T) {
	of, _ := tenants.FromContext(ctx)
	if of.Tenant() == "" {
		return ctx, inner
	}
	return context.WithValue(tenantsfake.As(ctx, "of-the-caller"), relayed{}, inner), pick(h.of(of.Tenant()))
}

func from[T any](ctx context.Context) T { return ctx.Value(relayed{}).(T) }

// relayTx carries the view through a call that has a transaction and no context.
type relayTx struct {
	sql.Tx
	to any
}

type kvRelay struct{}

func (kvRelay) Get(ctx context.Context, k string) ([]byte, bool, error) {
	return from[kv.KV](ctx).Get(ctx, k)
}
func (kvRelay) Set(ctx context.Context, k string, v []byte, ttl time.Duration) error {
	return from[kv.KV](ctx).Set(ctx, k, v, ttl)
}
func (kvRelay) Delete(ctx context.Context, k string) error { return from[kv.KV](ctx).Delete(ctx, k) }
func (kvRelay) SetTx(tx sql.Tx, k string, v []byte, ttl time.Duration) error {
	r := tx.(relayTx)
	return r.to.(kv.KV).SetTx(r.Tx, k, v, ttl)
}
func (kvRelay) DeleteTx(tx sql.Tx, k string) error {
	r := tx.(relayTx)
	return r.to.(kv.KV).DeleteTx(r.Tx, k)
}
func (kvRelay) Sweep(ctx context.Context) (int, error)    { return from[kv.KV](ctx).Sweep(ctx) }
func (kvRelay) Drained(ctx context.Context) (bool, error) { return from[kv.KV](ctx).Drained(ctx) }

// kvView is the view of a row of the suite through the doors.
type kvView struct {
	h     *house
	inner kv.KV
}

func (v kvView) at(ctx context.Context) (context.Context, kv.KV) {
	return to(v.h, ctx, v.inner, func(d door) kv.KV { return d.kv })
}
func (v kvView) Get(ctx context.Context, k string) ([]byte, bool, error) {
	ctx, b := v.at(ctx)
	return b.Get(ctx, k)
}
func (v kvView) Set(ctx context.Context, k string, val []byte, ttl time.Duration) error {
	ctx, b := v.at(ctx)
	return b.Set(ctx, k, val, ttl)
}
func (v kvView) Delete(ctx context.Context, k string) error {
	ctx, b := v.at(ctx)
	return b.Delete(ctx, k)
}
func (v kvView) SetTx(tx sql.Tx, k string, val []byte, ttl time.Duration) error {
	if tx == nil || tx.Tenant().Tenant() == "" {
		return v.inner.SetTx(tx, k, val, ttl)
	}
	return v.h.of(tx.Tenant().Tenant()).kv.SetTx(relayTx{tx, v.inner}, k, val, ttl)
}
func (v kvView) DeleteTx(tx sql.Tx, k string) error {
	if tx == nil || tx.Tenant().Tenant() == "" {
		return v.inner.DeleteTx(tx, k)
	}
	return v.h.of(tx.Tenant().Tenant()).kv.DeleteTx(relayTx{tx, v.inner}, k)
}
func (v kvView) Sweep(ctx context.Context) (int, error) {
	ctx, b := v.at(ctx)
	return b.Sweep(ctx)
}
func (v kvView) Drained(ctx context.Context) (bool, error) {
	ctx, b := v.at(ctx)
	return b.Drained(ctx)
}

// MountKv mounts the fake of kv, whose rows call through the doors.
func MountKv(t *testing.T, sweepEvery time.Duration) *kvsuite.Env {
	var mu sync.Mutex
	now := time.Unix(1000, 0)
	f, p := kvfake.NewWith(func() time.Time { mu.Lock(); defer mu.Unlock(); return now })
	if sweepEvery != 0 {
		f.SweepEvery = sweepEvery
	}
	h, root := newHouse(t), kerneltest.New(t)
	site := kvsuite.NewSite(t, root)
	launcher, lp := launchfake.New()
	kerneltest.Mount(root, lp)
	f.Modules(site.Table("aiops/kv-fake"))
	return &kvsuite.Env{
		Provider: site.Provider(t, launcher, launchfake.Registers(p, kv.Key, f.Drained), nil),
		Consumer: func(t *testing.T, plugin, origin string) *kvsuite.Consumer {
			c := site.Consumer(t, plugin, origin)
			c.KV = kvView{h, c.KV}
			return c
		},
		Purge:   func(ctx context.Context, scope string) error { return f.Reconcile(ctx, durable.OpPurge, scope) },
		Advance: func(d time.Duration) { mu.Lock(); defer mu.Unlock(); now = now.Add(d) },
		CallerRows: func(ctx context.Context) (int, error) {
			of, _ := tenants.FromContext(ctx)
			return f.Rows(of.Tenant()), nil
		},
		ReadOutside: func(context.Context) error { return errors.New("the fake holds no table of another plugin") },
	}
}

type blobRelay struct{}

func (blobRelay) Put(ctx context.Context, k string, v []byte) error {
	return from[blob.Blob](ctx).Put(ctx, k, v)
}
func (blobRelay) Get(ctx context.Context, k string) ([]byte, bool, error) {
	return from[blob.Blob](ctx).Get(ctx, k)
}
func (blobRelay) Delete(ctx context.Context, k string) error {
	return from[blob.Blob](ctx).Delete(ctx, k)
}
func (blobRelay) Drained(ctx context.Context) (bool, error) { return from[blob.Blob](ctx).Drained(ctx) }

type blobView struct {
	h     *house
	inner blob.Blob
}

func (v blobView) at(ctx context.Context) (context.Context, blob.Blob) {
	return to(v.h, ctx, v.inner, func(d door) blob.Blob { return d.blob })
}
func (v blobView) Put(ctx context.Context, k string, val []byte) error {
	ctx, b := v.at(ctx)
	return b.Put(ctx, k, val)
}
func (v blobView) Get(ctx context.Context, k string) ([]byte, bool, error) {
	ctx, b := v.at(ctx)
	return b.Get(ctx, k)
}
func (v blobView) Delete(ctx context.Context, k string) error {
	ctx, b := v.at(ctx)
	return b.Delete(ctx, k)
}
func (v blobView) Drained(ctx context.Context) (bool, error) {
	ctx, b := v.at(ctx)
	return b.Drained(ctx)
}

// MountBlob mounts the fake of blob, whose rows call through the doors.
func MountBlob(t *testing.T) *blobsuite.Env {
	f, p := blobfake.New()
	h, root := newHouse(t), kerneltest.New(t)
	site := blobsuite.NewSite(t, root)
	launcher, lp := launchfake.New()
	kerneltest.Mount(root, lp)
	f.Modules(site.Table("aiops/blob-fake"))
	return &blobsuite.Env{
		Provider: site.Provider(t, launcher, launchfake.Registers(p, blob.Key, f.Drained), nil),
		Consumer: func(t *testing.T, plugin, origin string) *blobsuite.Consumer {
			c := site.Consumer(t, plugin, origin)
			c.Blob = blobView{h, c.Blob}
			return c
		},
		Purge: func(ctx context.Context, scope string) error { return f.Reconcile(ctx, durable.OpPurge, scope) },
	}
}

type secretsRelay struct{}

func (secretsRelay) Get(ctx context.Context, name string) ([]byte, error) {
	return from[secrets.Secrets](ctx).Get(ctx, name)
}
func (secretsRelay) Put(ctx context.Context, name string, v []byte) error {
	return from[secrets.Secrets](ctx).Put(ctx, name, v)
}
func (secretsRelay) PutIfAbsent(ctx context.Context, name string, v []byte) ([]byte, error) {
	return from[secrets.Secrets](ctx).PutIfAbsent(ctx, name, v)
}
func (secretsRelay) Delete(ctx context.Context, name string) error {
	return from[secrets.Secrets](ctx).Delete(ctx, name)
}

type secretsView struct {
	h     *house
	inner secrets.Secrets
}

func (v secretsView) at(ctx context.Context) (context.Context, secrets.Secrets) {
	return to(v.h, ctx, v.inner, func(d door) secrets.Secrets { return d.secrets })
}
func (v secretsView) Get(ctx context.Context, name string) ([]byte, error) {
	ctx, b := v.at(ctx)
	return b.Get(ctx, name)
}
func (v secretsView) Put(ctx context.Context, name string, val []byte) error {
	ctx, b := v.at(ctx)
	return b.Put(ctx, name, val)
}
func (v secretsView) PutIfAbsent(ctx context.Context, name string, val []byte) ([]byte, error) {
	ctx, b := v.at(ctx)
	return b.PutIfAbsent(ctx, name, val)
}
func (v secretsView) Delete(ctx context.Context, name string) error {
	ctx, b := v.at(ctx)
	return b.Delete(ctx, name)
}

// MountSecrets mounts the fake of secrets, whose rows call through the doors.
func MountSecrets(t *testing.T) *secretssuite.Env {
	f, p := secretsfake.New()
	_, directory := tenantsfake.NewDirectory(secretssuite.Tenants()...)
	_, dp := durablefake.New()
	h, root := newHouse(t), kerneltest.New(t)
	kerneltest.Mount(root, directory)
	rows := secretssuite.NewRows(t, root)
	f.Modules(rows.Table("aiops/secrets-fake"))
	var purge durable.Purge
	kerneltest.Mount(root, dp, kernel.Define(kernel.Plugin{ID: "test/declares", Inject: []kernel.Dep{kernel.Need(durable.Key), kernel.Need(durable.PurgeKey)},
		Apply: func(c *kernel.Context, _ any) error {
			purge = durable.PurgeKey.Of(c)
			return durable.Key.Of(c).Declare(c, durable.KindSecrets, f.Reconcile)
		}}))
	rows.View = func(v secrets.Secrets) secrets.Secrets { return secretsView{h, v} }
	held := func(t *testing.T, ok bool) {
		t.Helper()
		if !ok {
			t.Fatal("the fake holds no such secret")
		}
	}
	fiber := root.Plugin(p, nil)
	if err := fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return &secretssuite.Env{Root: root, Provider: fiber, Rows: rows,
		Damage: func(t *testing.T, at secretssuite.At) { held(t, f.Damage(secretsfake.At(at))) },
		Copy:   func(t *testing.T, a, b secretssuite.At) { held(t, f.Copy(secretsfake.At(a), secretsfake.At(b))) },
		Purge: func(ctx context.Context, scope, tenant string) error {
			_, err := purge.Purge(ctx, scope, tenant)
			return err
		}}
}

type auditRelay struct{}

func (auditRelay) AppendTx(tx sql.Tx, r audit.Record) error {
	t := tx.(relayTx)
	return t.to.(audit.Audit).AppendTx(t.Tx, r)
}
func (auditRelay) Append(ctx context.Context, r audit.Record) error {
	return from[audit.Audit](ctx).Append(ctx, r)
}
func (auditRelay) Export(ctx context.Context, after int64, limit int) (audit.Page, error) {
	return from[audit.Audit](ctx).Export(ctx, after, limit)
}

type auditView struct {
	h     *house
	inner audit.Audit
}

func (v auditView) at(ctx context.Context) (context.Context, audit.Audit) {
	return to(v.h, ctx, v.inner, func(d door) audit.Audit { return d.audit })
}
func (v auditView) AppendTx(tx sql.Tx, r audit.Record) error {
	id, err := audit.ChainOf(tx)
	if err != nil || sql.OfPlatform(tx) { // the platform has a chain and no tree
		return v.inner.AppendTx(tx, r)
	}
	return v.h.of(id).audit.AppendTx(relayTx{tx, v.inner}, r)
}
func (v auditView) Append(ctx context.Context, r audit.Record) error {
	ctx, b := v.at(ctx)
	return b.Append(ctx, r)
}
func (v auditView) Export(ctx context.Context, after int64, limit int) (audit.Page, error) {
	ctx, b := v.at(ctx)
	return b.Export(ctx, after, limit)
}

// MountAudit mounts the fake of audit beside a real database, whose rows call through the doors.
func MountAudit(t *testing.T) auditsuite.Env {
	h, m, root := newHouse(t), auditsuite.NewMemory(), kerneltest.New(t)
	lf, lp := launchfake.New()
	lf.TableFn = m.Table
	db := sqlfake.New(t)
	if _, _, err := db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: "conformance", Catalog: auditsuite.State,
		Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, SQL: auditsuite.StateSQL}}}); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(root, lp, db.Plugin)
	f, p := auditfake.NewWithModules()
	env := m.Env(t, root, p, f.Seal)
	env.View = func(a audit.Audit) audit.Audit { return auditView{h, a} }
	return env
}

type sqlRelay struct{}

func (sqlRelay) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	return from[sql.DB](ctx).InTx(ctx, fn)
}
func (sqlRelay) SchemaVersion(ctx context.Context) (int, error) {
	return from[sql.DB](ctx).SchemaVersion(ctx)
}

type sqlView struct {
	h     *house
	inner sql.DB
}

func (v sqlView) at(ctx context.Context) (context.Context, sql.DB) {
	return to(v.h, ctx, v.inner, func(d door) sql.DB { return d.sql })
}
func (v sqlView) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	ctx, b := v.at(ctx)
	return b.InTx(ctx, fn)
}
func (v sqlView) SchemaVersion(ctx context.Context) (int, error) {
	ctx, b := v.at(ctx)
	return b.SchemaVersion(ctx)
}

// MountSql mounts the fake of sql, which is a real database, whose modules call through the doors.
func MountSql(t *testing.T) sqlsuite.Site {
	h, b := newHouse(t), sqlfake.New(t)
	var roots []*kernel.Root
	return sqlsuite.Site{DSN: b.DSN, Server: b.ServerDSN, Prefix: b.RolePrefix,
		View: func(db sql.DB) sql.DB { return sqlView{h, db} },
		Provision: func(t *testing.T, m sqlsuite.Module) error {
			_, _, err := b.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: m.Name, Maintenance: true,
				PlatformTables: m.PlatformTables, Migrations: m.Migrations(), Catalog: m.Catalog})
			for _, root := range roots { // the fake has no listener on the version channel
				err = errors.Join(err, root.Notify(t.Context(), sql.Key), root.Notify(t.Context(), driver.DriverKey))
			}
			return err
		},
		Mount: func(t *testing.T, m sqlsuite.Module, consumer kernel.Plugin) sqlsuite.Mounted {
			b.Fake.Version = m.Version
			root := kerneltest.New(t)
			f := root.Plugin(b.Plugin, nil)
			if err := f.Await(t.Context()); err != nil {
				t.Fatal(err)
			}
			roots = append(roots, root)
			return sqlsuite.Mounted{Root: root, Providers: []*kernel.Fiber{f}, Consumer: root.Plugin(consumer, nil)}
		}}
}

// lookout looks up in the tree of acme for the consumers of a suite that name the same instances:
// a fiber that declares them with the bound key, as the copy of a row does, and waits for the
// process key, as tenant-trees has a copy do.
type lookout struct {
	f    *kernel.Fiber
	mu   sync.Mutex
	view sidecars.Sidecars
}

// MountSidecars mounts the fake of sidecars below the row. No call of sidecars names a tenant, so
// the provider of the suite's root answers for each consumer with its lookout in a tree.
func MountSidecars(t *testing.T) (*kernel.Root, *kernel.Fiber, sidecarssuite.Lines) {
	f, p := sidecarsfake.New()
	var mu sync.Mutex
	var tree *kernel.Context
	inTree := toy("test/door", nil, func(c *kernel.Context) error {
		if h, _ := tenants.Scope.From(c); h.Tenant() == "acme" {
			mu.Lock()
			defer mu.Unlock()
			tree = c
		}
		return nil
	})
	s := newSite(t, []row{{id: "door", plugin: inTree}}, p)
	s.trees("acme")
	s.runs("@acme/door")
	at := map[string]*lookout{}
	lookoutOf := func(caller *kernel.Context) *lookout {
		var names sidecars.Instances
		for _, in := range kernel.Intercepts[sidecars.Instances](caller, sidecars.Key) {
			names = append(names, in...)
		}
		mu.Lock()
		defer mu.Unlock()
		id := strings.Join(names, " ")
		if at[id] == nil {
			o := &lookout{}
			o.f = tree.Plugin(toy("test/lookout", []kernel.Dep{kernel.NeedWith(sidecars.Bound, names), kernel.Need(sidecars.Key)}, func(c *kernel.Context) error {
				o.mu.Lock()
				defer o.mu.Unlock()
				o.view = sidecars.Bound.Of(c)
				return nil
			}), nil)
			at[id] = o
		}
		return at[id]
	}
	root := kerneltest.New(t)
	f.Recheck = func() { _ = root.Notify(context.Background(), sidecars.Key) }
	fiber := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/front", Provides: []kernel.AnyKey{sidecars.Key}, Apply: func(c *kernel.Context, _ any) error {
		return sidecars.Key.ProvideFor(c, func(caller *kernel.Context) sidecars.Sidecars { return throughLookout{c, lookoutOf(caller)} },
			kernel.Available(func(caller *kernel.Context) bool {
				o := lookoutOf(caller)
				_ = s.root.Notify(caller.Std(), sidecars.Key)
				_ = o.f.Await(caller.Std())
				st, _ := o.f.State(caller.Std())
				return st == kernel.Active
			}))
	}}), nil)
	if err := fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return root, fiber, f
}

type throughLookout struct {
	c *kernel.Context
	o *lookout
}

func (v throughLookout) enter() (sidecars.Sidecars, func(), bool) {
	leave, ok := v.c.Enter()
	if !ok {
		return nil, nil, false
	}
	v.o.mu.Lock()
	defer v.o.mu.Unlock()
	return v.o.view, leave, true
}

func (v throughLookout) Endpoint(name string) (sidecars.Endpoint, error) {
	to, leave, ok := v.enter()
	if !ok {
		return sidecars.Endpoint{}, kernel.ErrInactive
	}
	defer leave()
	return to.Endpoint(name)
}

func (v throughLookout) Report(name, attempt string) {
	if to, leave, ok := v.enter(); ok {
		defer leave()
		to.Report(name, attempt)
	}
}

// directory is a provider of tenants on the root of a suite, for the fake of another root: the
// record and the limits of a tenant that has a tree are those of the view in it.
type directory struct {
	tenants.Tenants
	h    *house
	c    *kernel.Context
	rows composition.Reader
}

func (d directory) bound(ctx context.Context) (tenants.BoundTenant, func(), error) {
	leave, ok := d.c.Enter()
	if !ok {
		return nil, nil, kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" || d.h.view.Ensure(ctx) != nil {
		return nil, leave, nil
	}
	return d.h.of(h.Tenant()).tenants, leave, nil
}

func (d directory) Record(ctx context.Context) (tenants.Record, error) {
	b, leave, err := d.bound(ctx)
	if err != nil {
		return tenants.Record{}, err
	}
	defer leave()
	if b == nil {
		return d.Tenants.Record(ctx)
	}
	return b.Record(d.h.as("of-the-caller"))
}

func (d directory) Limits(ctx context.Context) (tenants.Limits, error) {
	b, leave, err := d.bound(ctx)
	if err != nil {
		return tenants.Limits{}, err
	}
	defer leave()
	if b == nil {
		return d.Tenants.Limits(ctx)
	}
	return b.Limits(d.h.as("of-the-caller"))
}

func (d directory) Switch(ctx context.Context, row string) (bool, error) {
	leave, ok := d.c.Enter()
	if !ok {
		return false, kernel.ErrInactive
	}
	defer leave()
	return d.Tenants.Switch(ctx, row)
}

// Audience and Tree are of the scope that the provider of the suite's root writes.
func (d directory) Audience(ctx context.Context) ([]kernel.Audience, error) {
	if _, err := d.Tenants.Audience(ctx); err != nil {
		return nil, err
	}
	h, _ := tenants.FromContext(ctx)
	return tenants.AudienceFor(d.c, d.rows, h)
}

type roots struct {
	tenants.Roots
	c *kernel.Context
}

func (r roots) Tree(h tenants.Handle) (*kernel.Context, error) {
	if _, err := r.Roots.Tree(h); err != nil {
		return nil, err
	}
	return tenants.Scope.With(r.c, h)
}

// MountTenants mounts a directory whose record and limits come through the doors.
func MountTenants(t *testing.T) tenantssuite.Site {
	h := newHouse(t)
	h.dir.Put(tenants.Record{ID: "initech", Status: "suspended"}, tenants.Limits{})
	h.of("globex")
	var dir tenants.Tenants
	var authz tenants.Authz
	var trees tenants.Roots
	h.mount("directory reader", toy("test/reader", []kernel.Dep{kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey), kernel.Need(tenants.RootsKey)}, func(c *kernel.Context) error {
		dir, authz, trees = tenants.Key.Of(c), tenants.AuthzKey.Of(c), tenants.RootsKey.Of(c)
		return nil
	}))
	root := kerneltest.New(t)
	comp, cp := compositionfake.New()
	kerneltest.Mount(root, cp)
	fiber := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/front", Inject: []kernel.Dep{kernel.Need(composition.Key)},
		Provides: []kernel.AnyKey{tenants.Key, tenants.AuthzKey, tenants.RootsKey}, Apply: func(c *kernel.Context, _ any) error {
			d := directory{dir, h, c, composition.Key.Of(c)}
			c.Defer("the fake below", func(ctx context.Context) error {
				err := h.fibers["directory"].Dispose(ctx)
				_ = h.fibers["directory"].Await(ctx)
				return err
			})
			return errors.Join(tenants.Key.Provide(c, d), tenants.AuthzKey.Provide(c, authz), tenants.RootsKey.Provide(c, roots{trees, c}))
		}}), nil)
	if err := fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return tenantssuite.Site{Root: root, Provider: fiber, Composition: comp, Break: h.dir.Break, Disable: h.dir.Disable}
}
