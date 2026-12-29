// SPDX-License-Identifier: Apache-2.0

package secrets_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	secrets "github.com/mutex-solutions/aiops-platform/plugins/secrets"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	configrefs "github.com/mutex-solutions/aiops-platform/sdk/def/configrefs/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	kekfake "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/conformance"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// kekPlugin provides the view v, so two roots share one key as two processes do.
func kekPlugin(v kek.KEK) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/kek", Provides: []kernel.AnyKey{kek.Key},
		Apply: func(c *kernel.Context, _ any) error { return kek.Key.Provide(c, v) }})
}

// kekView is the view of a kek fake on a root of its own.
func kekView(t *testing.T) (v kek.KEK) {
	t.Helper()
	_, p := kekfake.New()
	kerneltest.Mount(kerneltest.New(t), p, kernel.Define(kernel.Plugin{ID: "aiops-test/user", Inject: []kernel.Dep{kernel.Need(kek.Key)},
		Apply: func(c *kernel.Context, _ any) error { v = kek.Key.Of(c); return nil }}))
	return v
}

// meet holds each Wrap until every caller has come to one, so all of them saw a tenant with
// no data key.
type meet struct {
	kek.KEK
	callers *sync.WaitGroup
}

func (m meet) Wrap(ctx context.Context, dek []byte) ([]byte, error) {
	m.callers.Done()
	all := make(chan struct{})
	go func() { m.callers.Wait(); close(all) }()
	select {
	case <-all:
	case <-time.After(10 * time.Second):
		return nil, errors.New("the other first Put did not come to its Wrap")
	}
	return m.KEK.Wrap(ctx, dek)
}

// Two first Puts of a tenant, on two replicas and on one, end with one data key, which both
// secrets are under.
func TestTwoFirstPutsShareOneDEK(t *testing.T) {
	db, callers := provision(t), &sync.WaitGroup{}
	shared := meet{kekView(t), callers}
	one, two := replica(t, db, kekPlugin(shared)), replica(t, db, kekPlugin(shared))
	_, v := one.Rows.Mount(conformance.One, "")
	_, peer := two.Rows.Mount(conformance.One, "")
	for tenant, views := range map[string][2]def.Secrets{"across": {v, peer}, "within": {v, v}} {
		callers.Add(2)
		var puts sync.WaitGroup
		for i, name := range []string{"a", "b"} {
			puts.Go(func() {
				if err := views[i].Put(as(t, tenant), name, []byte("value of "+name)); err != nil {
					t.Errorf("first Put of %s %s the process = %v", name, tenant, err)
				}
			})
		}
		puts.Wait()
		for _, view := range []def.Secrets{v, peer} {
			for _, name := range []string{"a", "b"} {
				if got, err := view.Get(as(t, tenant), name); err != nil || string(got) != "value of "+name {
					t.Errorf("Get of %s after two first Puts %s the process = %d bytes, %v", name, tenant, len(got), err)
				}
			}
		}
	}
}

func text(v string) func(any) error {
	return func(resolved any) error {
		if resolved != v {
			return errors.New("the reference resolves to another value")
		}
		return nil
	}
}

// The resolver answers for the scope of the row that a reference names and for the tenant that it
// names, which is default for a row of process scope, whatever tenant its caller acts for, and
// no error of it shows a value.
func TestResolver(t *testing.T) {
	_, kp := kekfake.New()
	s := replica(t, provision(t), kp)
	put := func(plugin, origin, tenant, name, value string) {
		t.Helper()
		_, v := s.Rows.Mount(plugin, origin)
		if err := v.Put(as(t, tenant), name, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	put(conformance.One, "", "default", "k", "of one")
	put(conformance.One, "", "acme", "k", "of acme")
	put(conformance.One, "", "acme", "tenant", "of acme")
	put(conformance.Two, "", "default", "other", "of two")
	put(conformance.Pack, "acme/a", "default", "k", "of a")
	put(conformance.Pack, "acme/b", "default", "only-b", "of b")
	put(conformance.One, "", "default", "damaged", "of one")
	s.Damage(t, conformance.At{Tenant: "default", Scope: conformance.One, Name: "damaged"})

	one, pack := s.Rows.Entry(conformance.One), s.Rows.Entry(conformance.Pack)
	ref := func(entry kernel.Entry, origin, name string) launch.Ref {
		return launch.Ref{Scheme: "secret", Name: name, Entry: entry, Origin: origin}
	}
	inTree := func(r launch.Ref) launch.Ref { // as tenant-trees has it in a copy for acme
		r.Tenant, _ = tenants.FromContext(as(t, "acme"))
		return r
	}
	for what, c := range map[string]struct {
		ref  launch.Ref
		want string
	}{"the own scope": {ref(one, "", "k"), "of one"}, "the scope of the artifact": {ref(pack, "acme/a", "k"), "of a"},
		"the tree of a tenant": {inTree(ref(one, "", "k")), "of acme"}} {
		for _, ctx := range []context.Context{t.Context(), as(t, "acme"), as(t, "globex")} {
			if err := s.refs.Check(ctx, c.ref, text(c.want)); err != nil {
				t.Errorf("a reference in %s: %v", what, err)
			}
		}
	}
	for what, c := range map[string]struct {
		ref    launch.Ref
		reason string
	}{
		"to no secret":                      {ref(one, "", "missing"), "holds no secret of that name"},
		"to the secret of another plugin":   {ref(one, "", "other"), "holds no secret of that name"},
		"to the secret of another artifact": {ref(pack, "acme/a", "only-b"), "holds no secret of that name"},
		"to the secret of another tenant":   {ref(one, "", "tenant"), "holds no secret of that name"},
		"in a tree to one of default":       {inTree(ref(one, "", "damaged")), "holds no secret of that name"},
		"to a secret that does not open":    {ref(one, "", "damaged"), "the secret store failed: " + def.ErrDamaged.Error()},
	} {
		err := s.refs.Check(t.Context(), c.ref, nil)
		if !errors.Is(err, configrefs.ErrUnresolved) || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("a reference %s = %v; want it refused: %s", what, err, c.reason)
		}
		if err != nil && strings.Contains(err.Error(), "of one") {
			t.Errorf("a reference %s shows a value", what)
		}
	}
	if err := errors.Join(s.Provider.Dispose(t.Context()), s.Root.Settle(t.Context())); err != nil {
		t.Fatal(err)
	}
	if got := s.refs.Inventory(); len(got) != 0 {
		t.Errorf("the resolver of %v outlives the row", got)
	}
}

// eager stands for config-refs with a row that waits: it asks the resolver for the secret
// inside Register, before the Apply of the row has ended.
type eager struct {
	ref func() launch.Ref
	got string
	err error
}

func (e *eager) Register(_ *kernel.Context, scheme string, r configrefs.Resolve) error {
	ref := e.ref()
	e.got, e.err = r(context.Background(), ref.Entry, ref.Origin, ref.Name)
	return nil
}
func (*eager) Inventory() []string { return nil }

func TestTheResolverAnswersFromItsRegistration(t *testing.T) {
	db, key := provision(t), kekView(t)
	first := replica(t, db, kekPlugin(key))
	_, v := first.Rows.Mount(conformance.One, "")
	if err := v.Put(as(t, "default"), "k", []byte("of one")); err != nil {
		t.Fatal(err)
	}
	launcher, lp := launchfake.New()
	_, tp := tenantsfake.New()
	_, ap := auditfake.New()
	root := kerneltest.New(t)
	rows := conformance.NewRows(t, root)
	launcher.TableFn = rows.Table(secrets.ID)
	entry := rows.Entry(conformance.One)
	e := &eager{ref: func() launch.Ref { return launch.Ref{Scheme: "secret", Name: "k", Entry: entry} }}
	kerneltest.Mount(root, lp, tp, ap, kekPlugin(key), db.Plugin, kernel.Define(kernel.Plugin{ID: "aiops-test/refs",
		Provides: []kernel.AnyKey{configrefs.ResolversKey},
		Apply:    func(c *kernel.Context, _ any) error { return configrefs.ResolversKey.Provide(c, e) }}))
	if err := root.Plugin(secrets.Plugin, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e.err != nil || e.got != "of one" {
		t.Errorf("the resolver answers its registration with %d bytes, %v", len(e.got), e.err)
	}
}

// A tenant whose data key does not open, as after the loss of the key of kek, keeps it: a
// Put that made a new one would leave every secret of the tenant under a key that is gone.
func TestADataKeyThatDoesNotOpenIsKept(t *testing.T) {
	db := provision(t)
	first := replica(t, db, kekPlugin(kekView(t)))
	_, v := first.Rows.Mount(conformance.One, "")
	if err := v.Put(as(t, "acme"), "k", []byte("v")); err != nil {
		t.Fatal(err)
	}
	id, wrapped, err := secrets.StoredKey(as(t, "acme"), first.db)
	if err != nil || id == "" || len(wrapped) == 0 {
		t.Fatalf("the data key of the tenant: %q, %d bytes, %v", id, len(wrapped), err)
	}

	other := replica(t, db, kekPlugin(kekView(t))) // another key
	_, lost := other.Rows.Mount(conformance.One, "")
	got, getErr := lost.Get(as(t, "acme"), "k")
	for what, err := range map[string]error{"Get": getErr, "Put": lost.Put(as(t, "acme"), "k", []byte("w"))} {
		if !errors.Is(err, def.ErrDamaged) || !errors.Is(err, kek.ErrWrapped) || got != nil {
			t.Errorf("%s with another key = %v; want ErrDamaged and the reason of kek", what, err)
		}
	}
	if again, bytesNow, err := secrets.StoredKey(as(t, "acme"), first.db); err != nil || again != id || !bytes.Equal(bytesNow, wrapped) {
		t.Errorf("the data key of the tenant was replaced, or %v", err)
	}
	if got, err := v.Get(as(t, "acme"), "k"); err != nil || string(got) != "v" {
		t.Errorf("Get with the first key = %d bytes, %v", len(got), err)
	}
}

// counted counts the calls of Unwrap.
type counted struct {
	kek.KEK
	unwraps atomic.Int64
}

func (c *counted) Unwrap(ctx context.Context, wrapped []byte) ([]byte, error) {
	c.unwraps.Add(1)
	return c.KEK.Unwrap(ctx, wrapped)
}

// An open data key is kept for a bounded time (03-c3-kernel.md:481), so a secret that is read
// per call asks kek once, and an activation starts and ends with none.
func TestAnOpenDataKeyIsKept(t *testing.T) {
	key := &counted{KEK: kekView(t)}
	s := replica(t, provision(t), kekPlugin(key))
	read := func(tenant, name string) {
		t.Helper()
		_, v := s.Rows.Mount(conformance.One, "")
		if got, err := v.Get(as(t, tenant), name); err != nil || string(got) != tenant {
			t.Errorf("Get of %s under %s = %d bytes, %v", name, tenant, len(got), err)
		}
	}
	_, v := s.Rows.Mount(conformance.One, "")
	for _, tenant := range []string{"acme", "other"} {
		for _, name := range []string{"k", "l"} {
			if err := v.Put(as(t, tenant), name, []byte(tenant)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for range 3 {
		read("acme", "k")
		read("acme", "l")
		read("other", "k")
	}
	if n := key.unwraps.Load(); n != 2 {
		t.Errorf("kek unwrapped %d times for the data keys of two tenants; want 2", n)
	}
	held := secrets.HeldKeys(v)
	if err := errors.Join(s.Provider.Dispose(t.Context()), s.Root.Settle(t.Context())); err != nil {
		t.Fatal(err)
	}
	if left := secrets.HeldKeys(v); held != 2 || left != 0 {
		t.Errorf("the row held %d open keys and %d once it unloaded; want 2 and 0", held, left)
	}
	if err := s.Root.Plugin(secrets.Plugin, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	read("acme", "k")
	if n := key.unwraps.Load(); n != 3 {
		t.Errorf("kek unwrapped %d times once the row started again; want 3", n)
	}
}

// An open data key leaves the memory of the row within fifteen seconds of its time, and at
// once when the row unloads (ADR-064 decision 13).
func TestOpenDataKeysAreCleared(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		if before, after, unloaded := secrets.OpenKeys(t.Context()); before != 1 || after != 0 || unloaded != 0 {
			t.Errorf("the row holds %d open keys while one is kept, %d after a sweep and %d once it unloaded; want 1, 0 and 0", before, after, unloaded)
		}
	})
}

// toy is a registry whose dispatcher keeps the context of each registrant, as those of jobs,
// events and http keep theirs.
type toy struct{ kept []*kernel.Context }

func (d *toy) Register(c *kernel.Context) { d.kept = append(d.kept, c) }

var toyKey = kernel.NewKey[interface{ Register(*kernel.Context) }]("toy.registry", 0)

// A dispatcher that kept a registrant's context resolves the view of the registrant through
// Of and acts as it (ADR-064 decision 3, option (a)): such a context is a capability of code
// in the process. This case fails when a change closes that path.
func TestAKeptContextReadsAsItsRow(t *testing.T) {
	_, kp := kekfake.New()
	s := replica(t, provision(t), kp)
	d := &toy{}
	var dispatcher *kernel.Context
	kerneltest.Mount(s.Root, kernel.Define(kernel.Plugin{ID: "aiops-test/toy-dispatcher", Provides: []kernel.AnyKey{toyKey},
		Inject: []kernel.Dep{kernel.Need(def.Key)},
		Apply:  func(c *kernel.Context, _ any) error { dispatcher = c; return toyKey.Provide(c, d) }}))
	registrant, v := s.Rows.Mount(conformance.One, "")
	d.Register(registrant)
	ctx := as(t, "acme")
	if err := v.Put(ctx, "k", []byte("of the registrant")); err != nil {
		t.Fatal(err)
	}
	if got, err := def.Key.Of(dispatcher).Get(ctx, "k"); !errors.Is(err, def.ErrNotFound) || got != nil {
		t.Errorf("the dispatcher's own view = %d bytes, %v; want ErrNotFound", len(got), err)
	}
	if got, err := def.Key.Of(d.kept[0]).Get(ctx, "k"); err != nil || string(got) != "of the registrant" {
		t.Errorf("the view of the kept context = %d bytes, %v; want the secret of the registrant", len(got), err)
	}
}

// stored counts those of the names that the store holds in the scope.
func (s *site) stored(t *testing.T, tenant, scope string, names ...string) (n int) {
	t.Helper()
	for _, name := range names {
		if _, err := secrets.Stored(as(t, tenant), s.db, scope, name); err == nil {
			n++
		}
	}
	return n
}

// events are the records of the tenant on chain.
func events(t *testing.T, chain audit.Audit, tenant string) []audit.Event {
	t.Helper()
	page, err := chain.Export(as(t, tenant), 0, audit.MaxPage)
	if err != nil {
		t.Fatal(err)
	}
	return page.Events
}

// view is the value that p provides under k, on a root of its own.
func view[T any](t *testing.T, p kernel.Plugin, k kernel.Key[T]) (v T) {
	t.Helper()
	kerneltest.Mount(kerneltest.New(t), p, kernel.Define(kernel.Plugin{ID: "aiops-test/view", Inject: []kernel.Dep{kernel.Need(k)},
		Apply: func(c *kernel.Context, _ any) error { v = k.Of(c); return nil }}))
	return v
}

func (s *site) admin(t *testing.T) (a def.Admin) {
	t.Helper()
	kerneltest.Mount(s.Root, kernel.Define(kernel.Plugin{ID: "aiops-test/operator", Inject: []kernel.Dep{kernel.Need(def.AdminKey)},
		Apply: func(c *kernel.Context, _ any) error { a = def.AdminKey.Of(c); return nil }}))
	if a == nil {
		t.Fatal("the row serves no secretsAdmin")
	}
	return a
}

// Each write of a secret is on the chain of its tenant with who asked for it, the name and the
// scope, by whichever key it came, and with nothing of the value. What changes nothing, what is
// refused and what only reads is not there.
func TestPutIsAuditedWithoutTheValue(t *testing.T) {
	_, kp := kekfake.New()
	_, cp := auditfake.New()
	s, chain := replicaWith(t, provision(t), kp, cp), view(t, cp, audit.Key)
	_, v := s.Rows.Mount(conformance.One, "")
	_, packed := s.Rows.Mount(conformance.Pack, "acme/a")
	a := s.admin(t)
	const value = "the value that no record shows"
	ctx := as(t, "acme")
	s.dir.Bind("acme", "fake#ann", tenants.TenantAdmin)
	ann := identities.With(ctx, identitiesfake.Caller("acme", "ann", true))
	for _, step := range []func() error{
		func() error { return v.Put(ctx, "own", []byte(value)) },
		func() error { return v.Put(ann, "asked", []byte(value)) },
		func() error { return packed.Put(ctx, "own", []byte(value)) },
		func() error { return a.Put(ann, conformance.Two, "token", []byte(value)) },
		func() error { return a.Put(ann, conformance.Two, "token", []byte(value+value)) },
		func() error { _, err := a.Names(ann, conformance.Two); return err },
		func() error { _, err := v.Get(ann, "own"); return err },
		func() error { return a.Delete(ann, conformance.Two, "token") },
		func() error { return a.Delete(ann, conformance.Two, "token") }, // which is gone
		func() error { _, err := v.PutIfAbsent(ann, "first", []byte(value)); return err },
		func() error { _, err := v.PutIfAbsent(ann, "first", []byte(value+value)); return err }, // which is there
		func() error { return v.Delete(ctx, "own") },
		func() error { return v.Delete(ctx, "missing") },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Put(ann, "no scope", "token", []byte(value)); err == nil {
		t.Error("a scope with a space is taken")
	}
	s.dir.Break()
	if err := a.Delete(ann, conformance.One, "asked"); err == nil || errors.Is(err, tenants.ErrDenied) {
		t.Error("Delete did not return the error of the directory")
	}
	if err := a.Put(ann, conformance.One, "asked", []byte(value)); err == nil || strings.Contains(err.Error(), value) {
		t.Error("Put did not fail without revealing the value")
	}
	var got []string
	for _, e := range events(t, chain, "acme") {
		if len(e.Detail) != 1 {
			t.Errorf("the record %s of %s has the detail %q, want the scope alone", e.Action, e.Object, e.Detail)
		}
		got = append(got, strings.Join([]string{e.Action, e.Object, e.Detail["scope"], e.Actor}, " "))
	}
	const who = " fake#ann"
	want := []string{"secret.put own conformance/one ", "secret.put asked conformance/one" + who, "secret.put own acme/a ",
		"secret.put token conformance/two" + who, "secret.put token conformance/two" + who, "secret.deleted token conformance/two" + who,
		"secret.put first conformance/one" + who, "secret.deleted own conformance/one "}
	if !slices.Equal(got, want) {
		t.Errorf("the chain of the tenant holds\n%q, want\n%q", got, want)
	}
	if left := events(t, chain, "default"); len(left) != 0 {
		t.Errorf("the chain of another tenant holds %d records", len(left))
	}
}

// deaf is a chain that takes no record.
type deaf struct{ audit.Audit }

var errDeaf = errors.New("the chain takes no record")

func (deaf) AppendTx(sql.Tx, audit.Record) error { return errDeaf }

// A write and its record commit together: with no record there is no write.
func TestAWriteWithNoRecordIsNone(t *testing.T) {
	key := kekView(t)
	db := provision(t)
	first := replica(t, db, kekPlugin(key))
	_, v := first.Rows.Mount(conformance.One, "")
	if err := v.Put(as(t, "acme"), "held", []byte("v")); err != nil {
		t.Fatal(err)
	}
	s := replicaWith(t, db, kekPlugin(key), kernel.Define(kernel.Plugin{ID: "aiops-test/deaf", Provides: []kernel.AnyKey{audit.Key},
		Apply: func(c *kernel.Context, _ any) error { return audit.Key.Provide(c, deaf{}) }}))
	_, v = s.Rows.Mount(conformance.One, "")
	a, ctx := s.admin(t), as(t, "acme")
	_, absent := v.PutIfAbsent(ctx, "newest", []byte("v"))
	for what, err := range map[string]error{"PutIfAbsent": absent, "Put": v.Put(ctx, "new", []byte("v")), "Put over another": v.Put(ctx, "held", []byte("w")), "Delete": v.Delete(ctx, "held"),
		"the operator's Put": a.Put(ctx, conformance.One, "newer", []byte("v")), "the operator's Delete": a.Delete(ctx, conformance.One, "held")} {
		if !errors.Is(err, errDeaf) {
			t.Errorf("%s with no record = %v", what, err)
		}
	}
	if got, err := v.Get(ctx, "held"); err != nil || string(got) != "v" || s.stored(t, "acme", conformance.One, "new", "newer", "newest") != 0 {
		t.Errorf("the writes with no record are there: %v", err)
	}
}

// A database of 0.1 has version 1 of the schema with the catalog of that version, which has no
// add_secret. The row brings it to its own version, and a secret that is there stays the one.
func TestADatabaseOfTheFirstReleaseTakesTheRow(t *testing.T) {
	db := sqlfake.New(t)
	module, err := plugin.DurableModule(secrets.Plugin)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := driver.ParseMigrations(module.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	now := module.Catalog.(sql.Catalog)
	then := sql.Catalog{Operations: slices.DeleteFunc(slices.Clone(now.Operations), func(op sql.OperationDecl) bool {
		_, err := sql.Catalog{Operations: []sql.OperationDecl{op}}.Lookup("add_secret")
		return err == nil
	})}
	for version, catalog := range []sql.Catalog{then, now} {
		digest, err := catalog.Digest()
		if err != nil {
			t.Fatal(err)
		}
		if version == 0 && digest != "72237d478fe6af6cc779ab96bc8b56e0d910352ff532bee6be2dc986569f4ed9" {
			t.Fatalf("the catalog without add_secret has the digest %s, not that of 0.1", digest)
		}
		if _, _, err := db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: "secrets", Migrations: ms[:version+1], Catalog: catalog, CatalogDigest: digest}); err != nil {
			t.Fatalf("version %d: %v", version+1, err)
		}
	}
	_, kp := kekfake.New()
	_, v := replica(t, db, kp).Rows.Mount(conformance.One, "")
	for _, value := range []string{"first", "second"} {
		if got, err := v.PutIfAbsent(as(t, "acme"), "k", []byte(value)); err != nil || string(got) != "first" {
			t.Errorf("PutIfAbsent of %s = %q, %v; want first", value, got, err)
		}
	}
}

// The operator's write is for a tenant of the site: one for any other is refused, and makes no
// data key.
func TestTheOperatorWritesForATenantOfTheSite(t *testing.T) {
	_, kp := kekfake.New()
	s := replica(t, provision(t), kp)
	a, ctx := s.admin(t), as(t, "nobody")
	if err := a.Put(ctx, conformance.One, "k", []byte("v")); !errors.Is(err, tenants.ErrNotFound) {
		t.Errorf("Put for a tenant that the directory does not hold = %v", err)
	}
	if id, _, err := secrets.StoredKey(ctx, s.db); err != nil || id != "" {
		t.Errorf("the refused Put left the data key %q, %v", id, err)
	}
}
