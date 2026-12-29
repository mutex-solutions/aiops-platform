// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the secrets definition: a secret opens for the row it
// was written for and for no other, unchanged or not at all, a purge drops those of one scope
// of one tenant, and the operator writes in the scope that the call names (ADR-064 decisions
// 3, 13 and 26; ADR-065 decision 14; 07-c4-plugin-sdk.md:1501, :1502).
// Each case mounts a provider of its own.
package conformance

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/scopetest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts the provider under test on a root of its own, over an empty store.
type Mount func(t *testing.T) *Env

// Env is one mounted provider with a directory for Tenants on the same root.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	Rows     *Rows
	// Damage changes one bit of what is stored at at, and Copy stores at to what is stored
	// at from, unchanged: what a session that reached the database could do.
	Damage func(t *testing.T, at At)
	Copy   func(t *testing.T, from, to At)
	// Purge drops the namespaces of scope for tenant, through the reconciler that the
	// provider declared to durable.
	Purge func(ctx context.Context, scope, tenant string) error
}

// At names one stored secret.
type At struct{ Tenant, Scope, Name string }

// The plugins that use secrets. The rows of Pack mount under artifacts.
const (
	One  = "conformance/one"
	Two  = "conformance/two"
	Pack = "conformance/pack"
)

const (
	tenantA, tenantB = "tenant-a", "tenant-b"
	artifactA        = "acme/a"
	artifactB        = "acme/b"
)

// Tenants are the tenants of the cases. The directory of a provider that asks one holds them.
func Tenants() []string { return []string{tenantA, tenantB} }

// Rows mounts the rows that use a provider, in the scopes that a site has.
type Rows struct {
	// View, when set, is laid over the view of each row. A test of a bound view runs the
	// suite through it.
	View func(secrets.Secrets) secrets.Secrets

	scopes  *scopetest.Scopes
	plugins map[string]kernel.Plugin
}

// NewRows prepares root, on which nothing else provides loader.Key.
func NewRows(t *testing.T, root *kernel.Root) *Rows {
	r := &Rows{scopes: scopetest.New(t, root), plugins: map[string]kernel.Plugin{}}
	for _, id := range []string{One, Two, Pack} {
		r.plugins[id] = kernel.Define(kernel.Plugin{ID: id})
	}
	return r
}

// Table answers launch.ModuleTable for the rows, and for any other entry as the provider own.
func (r *Rows) Table(own string) func(kernel.Entry, string) (launch.ModuleInfo, bool) {
	return r.scopes.Table(own, secrets.Key.Name())
}

// Entry is the entry of the rows of One, Two or Pack.
func (r *Rows) Entry(plugin string) kernel.Entry { return r.scopes.Entry(r.plugins[plugin]) }

// Mount mounts a row of One, Two or Pack, under the artifact origin or alone.
func (r *Rows) Mount(plugin, origin string) (*kernel.Context, secrets.Secrets) {
	c, v := scopetest.Mount(r.scopes, secrets.Key, r.plugins[plugin], origin)
	if r.View != nil {
		v = r.View(v)
	}
	return c, v
}

// Run runs the suite on the provider that mount mounts.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "secrets", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, *Env)
		}{
			{"secrets.O1 a secret is put, read, replaced and deleted", roundTrip},
			{"secrets.O2 a plugin cannot read the secret of another plugin", otherPlugin},
			{"secrets.O3 two artifacts of one plugin each read their own secret", artifacts},
			{"secrets.O4 a secret that was changed in the store is refused", damaged},
			{"secrets.O5 a secret that was copied to another row is refused", copied},
			{"secrets.O6 the context of another fiber does not change the scope", otherFiber},
			{"secrets.O7 a call needs a tenant handle and a name", refusals},
			{"secrets.O8 a tenant cannot read the secret of another tenant", otherTenant},
			{"secrets.O9 a purge drops the secrets of one scope and tenant", residue},
			{"secrets.O10 the operator writes in the scope and the tenant that the call names", operatorWrites},
			{"secrets.O11 the operator sees the names of a scope of the tenant", operatorLists},
			{"secrets.O12 the operator names a scope, a name and a tenant", operatorRefused},
			{"secrets.O13 the first PutIfAbsent of a name decides and every caller reads it", firstPut},
			{"secrets.O14 only an administrator of this tenant may write across scopes", operatorPermission},
		} {
			rec.Run(t, c.name, func(t *testing.T) { c.run(t, mount(t)) })
		}
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "secrets.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) { released(t, mount(t)) })
		rec.Run(t, "secrets.G3 after release the operator's calls fail with ErrInactive", func(t *testing.T) { operatorReleased(t, mount(t)) })
		rec.Run(t, "secrets.G2 no side door", func(t *testing.T) {
			env := mount(t)
			_, v := env.Rows.Mount(One, "")
			_, a := adminOf(t, env)
			if doors := append(deftest.SideDoors[secrets.Secrets](v), deftest.SideDoors[secrets.Admin](a)...); len(doors) > 0 {
				t.Fatalf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// reads fails unless v returns value for name under the tenant. No failure of the suite
// prints what a provider returned.
func reads(t *testing.T, v secrets.Secrets, tenant, name, value string) {
	t.Helper()
	if got, err := v.Get(as(t, tenant), name); err != nil || string(got) != value {
		t.Errorf("Get of %s under %s = %d bytes, %v; want the %d bytes that were put", name, tenant, len(got), err, len(value))
	}
}

// refused fails unless v answers want for name under the tenant, and no value.
func refused(t *testing.T, v secrets.Secrets, tenant, name string, want error) {
	t.Helper()
	if got, err := v.Get(as(t, tenant), name); !errors.Is(err, want) || got != nil {
		t.Errorf("Get of %s under %s = %d bytes, %v; want %v", name, tenant, len(got), err, want)
	}
}

func roundTrip(t *testing.T, env *Env) {
	_, v := env.Rows.Mount(One, "")
	a := as(t, tenantA)
	refused(t, v, tenantA, "k", secrets.ErrNotFound)
	value := []byte("v\x00\xff\n") // no text
	must(t, v.Put(a, "k", value))
	clear(value) // the caller's own copy
	reads(t, v, tenantA, "k", "v\x00\xff\n")
	got, err := v.Get(a, "k")
	must(t, err)
	clear(got)
	reads(t, v, tenantA, "k", "v\x00\xff\n")
	long := strings.Repeat("0123456789abcdef", 1<<12)
	must(t, v.Put(a, "k", []byte(long)))
	must(t, v.Put(a, "other", []byte("w")))
	reads(t, v, tenantA, "k", long)
	reads(t, v, tenantA, "other", "w")
	must(t, v.Put(a, "k", nil))
	reads(t, v, tenantA, "k", "")
	must(t, v.Delete(a, "k"))
	refused(t, v, tenantA, "k", secrets.ErrNotFound)
	reads(t, v, tenantA, "other", "w")
	must(t, v.Delete(a, "k"))
}

func otherPlugin(t *testing.T, env *Env) {
	_, one := env.Rows.Mount(One, "")
	_, two := env.Rows.Mount(Two, "")
	must(t, one.Put(as(t, tenantA), "k", []byte("of one")))
	refused(t, two, tenantA, "k", secrets.ErrNotFound)
	must(t, two.Delete(as(t, tenantA), "k"))
	reads(t, one, tenantA, "k", "of one")
	must(t, two.Put(as(t, tenantA), "k", []byte("of two")))
	reads(t, one, tenantA, "k", "of one")
	reads(t, two, tenantA, "k", "of two")
	_, again := env.Rows.Mount(One, "") // another row of the plugin
	reads(t, again, tenantA, "k", "of one")
}

func artifacts(t *testing.T, env *Env) {
	_, own := env.Rows.Mount(Pack, "")
	_, a := env.Rows.Mount(Pack, artifactA)
	_, b := env.Rows.Mount(Pack, artifactB)
	must(t, a.Put(as(t, tenantA), "k", []byte("of a")))
	refused(t, b, tenantA, "k", secrets.ErrNotFound)
	refused(t, own, tenantA, "k", secrets.ErrNotFound)
	must(t, b.Put(as(t, tenantA), "k", []byte("of b")))
	reads(t, a, tenantA, "k", "of a")
	reads(t, b, tenantA, "k", "of b")
	_, peer := env.Rows.Mount(One, artifactA) // the rows of one artifact share its scope
	reads(t, peer, tenantA, "k", "of a")
}

func damaged(t *testing.T, env *Env) {
	_, v := env.Rows.Mount(One, "")
	must(t, v.Put(as(t, tenantA), "k", []byte("v")))
	must(t, v.Put(as(t, tenantA), "whole", []byte("v")))
	env.Damage(t, At{tenantA, One, "k"})
	refused(t, v, tenantA, "k", secrets.ErrDamaged)
	reads(t, v, tenantA, "whole", "v")
	must(t, v.Put(as(t, tenantA), "k", []byte("again"))) // a new value mends it
	reads(t, v, tenantA, "k", "again")
}

func copied(t *testing.T, env *Env) {
	_, one := env.Rows.Mount(One, "")
	_, two := env.Rows.Mount(Two, "")
	_, pack := env.Rows.Mount(Pack, artifactA)
	from := At{tenantA, One, "k"}
	for _, tenant := range []string{tenantA, tenantB} {
		must(t, one.Put(as(t, tenant), "k", []byte("v of "+tenant)))
	}
	env.Copy(t, from, At{tenantA, Two, "k"})
	refused(t, two, tenantA, "k", secrets.ErrDamaged)
	env.Copy(t, from, At{tenantA, artifactA, "k"})
	refused(t, pack, tenantA, "k", secrets.ErrDamaged)
	env.Copy(t, from, At{tenantA, One, "other"})
	refused(t, one, tenantA, "other", secrets.ErrDamaged)
	env.Copy(t, from, At{tenantB, One, "k"})
	refused(t, one, tenantB, "k", secrets.ErrDamaged)
	env.Copy(t, from, from)
	reads(t, one, tenantA, "k", "v of "+tenantA)
}

func otherFiber(t *testing.T, env *Env) {
	oneC, one := env.Rows.Mount(One, "")
	_, two := env.Rows.Mount(Two, "")
	ctx := tenantsfake.As(oneC.Std(), tenantA) // of the fiber of One
	must(t, one.Put(ctx, "k", []byte("of one")))
	if got, err := two.Get(ctx, "k"); !errors.Is(err, secrets.ErrNotFound) || got != nil {
		t.Errorf("the view of %s under the context of %s = %d bytes, %v; want ErrNotFound", Two, One, len(got), err)
	}
	must(t, two.Put(ctx, "k", []byte("of two")))
	must(t, two.Delete(ctx, "k"))
	reads(t, one, tenantA, "k", "of one")
}

func firstPut(t *testing.T, env *Env) {
	_, v := env.Rows.Mount(One, "")
	ctx := as(t, tenantA)
	const n = 16
	got := make([][]byte, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { got[i], errs[i] = v.PutIfAbsent(ctx, "k", []byte{'a' + byte(i)}) })
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil || len(got[i]) != 1 || got[i][0] < 'a' || got[i][0] >= 'a'+n {
			t.Errorf("PutIfAbsent of caller %d = %d bytes, %v; want the one value that won", i, len(got[i]), errs[i])
		} else if !bytes.Equal(got[i], got[0]) {
			t.Errorf("caller %d reads %q and caller 0 reads %q; want one value", i, got[i], got[0])
		}
	}
	if len(got[0]) != 1 {
		return
	}
	reads(t, v, tenantA, "k", string(got[0]))
	if again, err := v.PutIfAbsent(ctx, "k", []byte("later")); err != nil || !bytes.Equal(again, got[0]) {
		t.Errorf("PutIfAbsent over a secret = %q, %v; want %q", again, err, got[0])
	}
	reads(t, v, tenantA, "k", string(got[0]))
	must(t, v.Put(ctx, "k", []byte("replaced")))
	if again, err := v.PutIfAbsent(ctx, "k", []byte("later")); err != nil || string(again) != "replaced" {
		t.Errorf("PutIfAbsent over a replaced secret = %q, %v; want replaced", again, err)
	}
	reads(t, v, tenantA, "k", "replaced")
}

func refusals(t *testing.T, env *Env) {
	_, v := env.Rows.Mount(One, "")
	must(t, v.Put(as(t, tenantA), "k", []byte("v")))
	check := func(what string, ctx context.Context, name string, want error) {
		t.Helper()
		got, err := v.Get(ctx, name)
		for method, err := range map[string]error{"Get": err, "Put": v.Put(ctx, name, []byte("w")),
			"PutIfAbsent": func() error { _, err := v.PutIfAbsent(ctx, name, []byte("w")); return err }(),
			"Delete":      v.Delete(ctx, name)} {
			if !errors.Is(err, want) || got != nil {
				t.Errorf("%s with %s = %v; want %v and no value", method, what, err, want)
			}
		}
	}
	check("no handle", t.Context(), "k", secrets.ErrTenantRequired)
	check("the handle of no tenant", as(t, ""), "k", secrets.ErrTenantRequired)
	for what, name := range map[string]string{"no name": "", "a name with a zero": "k\x00", "a name of no UTF-8": "k\xff", "a long name": strings.Repeat("k", 513)} {
		check(what, as(t, tenantA), name, secrets.ErrNameRequired)
	}
	ended, cancel := context.WithCancel(as(t, tenantA))
	cancel()
	check("a context that has ended", ended, "k", context.Canceled)
	reads(t, v, tenantA, "k", "v")
	must(t, v.Put(as(t, tenantA), strings.Repeat("\u00e9", 256), []byte("w")))
	reads(t, v, tenantA, strings.Repeat("\u00e9", 256), "w")
}

func otherTenant(t *testing.T, env *Env) {
	_, v := env.Rows.Mount(One, "")
	must(t, v.Put(as(t, tenantA), "k", []byte("of a")))
	refused(t, v, tenantB, "k", secrets.ErrNotFound)
	must(t, v.Delete(as(t, tenantB), "k"))
	must(t, v.Put(as(t, tenantB), "k", []byte("of b")))
	reads(t, v, tenantA, "k", "of a")
	reads(t, v, tenantB, "k", "of b")
}

func residue(t *testing.T, env *Env) {
	_, a := env.Rows.Mount(Pack, artifactA)
	_, b := env.Rows.Mount(Pack, artifactB)
	_, one := env.Rows.Mount(One, "")
	views := map[string]secrets.Secrets{artifactA: a, artifactB: b, One: one}
	for scope, v := range views {
		for _, tenant := range []string{tenantA, tenantB} {
			for _, name := range []string{"k", "l"} {
				must(t, v.Put(as(t, tenant), name, []byte(scope+" "+tenant)))
			}
		}
	}
	purge := func(scope, tenant string) {
		t.Helper()
		if err := env.Purge(t.Context(), scope, tenant); err != nil {
			t.Fatalf("a purge of %s for %s: %v", scope, tenant, err)
		}
	}
	purge(artifactA, tenantA)
	for scope, v := range views {
		for _, tenant := range []string{tenantA, tenantB} {
			for _, name := range []string{"k", "l"} {
				if scope == artifactA && tenant == tenantA {
					refused(t, v, tenant, name, secrets.ErrNotFound)
				} else {
					reads(t, v, tenant, name, scope+" "+tenant)
				}
			}
		}
	}
	purge(artifactA, tenantA) // of what is gone
	must(t, a.Put(as(t, tenantA), "k", bytes.Repeat([]byte("n"), 3)))
	reads(t, a, tenantA, "k", "nnn")
}

func released(t *testing.T, env *Env) {
	c, v := env.Rows.Mount(One, "")
	must(t, v.Put(as(t, tenantA), "k", []byte("v")))
	deftest.Dispose(t, env.Root, env.Provider)
	got, getErr := v.Get(as(t, tenantA), "k")
	if got != nil {
		t.Error("Get returned a value after the release")
	}
	for what, err := range map[string]error{"the key": deftest.ReadError(func() { secrets.Key.Of(c) }), "Get": getErr,
		"Put": v.Put(as(t, tenantA), "k", nil), "PutIfAbsent": func() error {
			_, err := v.PutIfAbsent(as(t, tenantA), "k", nil)
			return err
		}(), "Delete": v.Delete(as(t, tenantA), "k")} {
		if !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("%s = %v, want ErrInactive", what, err)
		}
	}
}
