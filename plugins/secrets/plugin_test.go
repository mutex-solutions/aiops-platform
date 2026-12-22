// SPDX-License-Identifier: Apache-2.0

package secrets_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	secrets "github.com/mutex-solutions/aiops-platform/plugins/secrets"
	configrefs "github.com/mutex-solutions/aiops-platform/sdk/def/configrefs/v0"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	kekfake "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/conformance"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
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

// The resolver answers for the scope of the row that a reference names and for the tenant
// default, whatever tenant its caller acts for, and no error of it shows a value.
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
	for what, c := range map[string]struct {
		ref  launch.Ref
		want string
	}{"the own scope": {ref(one, "", "k"), "of one"}, "the scope of the artifact": {ref(pack, "acme/a", "k"), "of a"}} {
		for _, ctx := range []context.Context{t.Context(), as(t, "acme")} {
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
	root := kerneltest.New(t)
	rows := conformance.NewRows(t, root)
	launcher.TableFn = rows.Table(secrets.ID)
	entry := rows.Entry(conformance.One)
	e := &eager{ref: func() launch.Ref { return launch.Ref{Scheme: "secret", Name: "k", Entry: entry} }}
	kerneltest.Mount(root, lp, tp, kekPlugin(key), db.Plugin, kernel.Define(kernel.Plugin{ID: "aiops-test/refs",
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
