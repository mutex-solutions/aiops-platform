// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the blob definition: the tenant and scope prefixes,
// the keys, the purge of a scope of a tenant, Drained() and the release guard (ADR-064
// decisions 16, 26, 29 and 30; 07-c4-plugin-sdk.md §8.2). Each case mounts a provider of its
// own.
package conformance

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The ID of a tenant and of an artifact begins that of the other.
const (
	tenantA, tenantB     = "acme", "acme-2"
	artifactA, artifactB = "acme/pack", "acme/pack-2"
)

// Run runs the suite on the provider that mount mounts.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "blob", "obligations", "guard")
	for _, half := range []struct {
		name  string
		cases []suiteCase
	}{
		{"obligations", []suiteCase{
			{"blob.O1 put, get, overwrite and delete", objects},
			{"blob.O2 another tenant sees no object", twoTenants},
			{"blob.O3 two plugins, and two artifacts of one plugin, share no object", scopes},
			{"blob.O4 a purge drops the objects of one scope and tenant", residue},
			{"blob.O5 Drained is false while any object is held", drained},
			{"blob.O6 a bad key is refused", badKeys},
			{"blob.O7 a call with no tenant handle is refused", noHandle},
			{"blob.O8 a key with a space, a plus, a percent or a character past ASCII is itself", oddKeys},
			{"blob.O9 a nil value is an empty object, and a value is the caller's own", values},
			{"blob.O10 a call under a context that has ended changes nothing", ended},
		}},
		{"guard", []suiteCase{
			{"blob.G1 after release the key and calls fail with ErrInactive", released},
			{"blob.G2 no side door", func(t *testing.T, env *Env) {
				if doors := deftest.SideDoors[blob.Blob](env.Consumer(t, One, "").Blob); len(doors) > 0 {
					t.Fatalf("provided value methods outside blob.Blob: %v", doors)
				}
			}},
			{"blob.G3 Drained answers after the provider quiesced", quiesced},
		}},
	} {
		rec.Run(t, half.name, func(t *testing.T) {
			for _, c := range half.cases {
				rec.Run(t, c.name, func(t *testing.T) { c.run(t, mount(t)) })
			}
		})
	}
}

type suiteCase struct {
	name string
	run  func(*testing.T, *Env)
}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantErr(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// want fails unless v holds value under key for the tenant, or no object when value is "".
func want(t *testing.T, v blob.Blob, tenant, key, value string) {
	t.Helper()
	got, ok, err := v.Get(as(t, tenant), key)
	if err != nil || ok != (value != "") || string(got) != value {
		t.Errorf("Get of %q under %s = %q, %t, %v; want %q", key, tenant, got, ok, err, value)
	}
}

// isDrained fails unless the registered function and the view both answer want.
func isDrained(t *testing.T, env *Env, v blob.Blob, want bool, when string) {
	t.Helper()
	for name, ask := range map[string]func(context.Context) (bool, error){"registered": env.Provider.Drained, "view": v.Drained} {
		if ok, err := ask(t.Context()); err != nil || ok != want {
			t.Errorf("Drained() of the %s with %s = %t, %v; want %t", name, when, ok, err, want)
		}
	}
}

func objects(t *testing.T, env *Env) {
	v, a := env.Consumer(t, One, "").Blob, as(t, tenantA)
	want(t, v, tenantA, "reports/one", "")
	must(t, v.Put(a, "reports/one", []byte("the first, which is the longer one")))
	want(t, v, tenantA, "reports/one", "the first, which is the longer one")
	must(t, v.Put(a, "reports/one", []byte("the second")))
	want(t, v, tenantA, "reports/one", "the second")
	must(t, v.Put(a, "reports/two", []byte("two")))
	must(t, v.Delete(a, "reports/one"))
	want(t, v, tenantA, "reports/one", "")
	want(t, v, tenantA, "reports/two", "two")
	must(t, v.Delete(a, "reports/one"))
	must(t, v.Delete(a, "never"))
	binary := bytes.Repeat([]byte{0, 1, 0xff, '\r', '\n', 0x1f, 0x8b}, 1<<15) // past one buffer of any kind
	must(t, v.Put(a, "binary", binary))
	if got, ok, err := v.Get(a, "binary"); err != nil || !ok || !bytes.Equal(got, binary) {
		t.Errorf("Get of %d bytes = %d bytes, %t, %v; want the same bytes", len(binary), len(got), ok, err)
	}
}

func twoTenants(t *testing.T, env *Env) {
	v := env.Consumer(t, One, "").Blob
	must(t, v.Put(as(t, tenantA), "k", []byte("a")))
	want(t, v, tenantB, "k", "")
	must(t, v.Delete(as(t, tenantB), "k"))
	want(t, v, tenantA, "k", "a")
	must(t, v.Put(as(t, tenantB), "k", []byte("b")))
	want(t, v, tenantA, "k", "a")
	want(t, v, tenantB, "k", "b")
}

func scopes(t *testing.T, env *Env) {
	rows := map[string]blob.Blob{"one": env.Consumer(t, One, "").Blob, "two": env.Consumer(t, Two, "").Blob,
		"pack in a": env.Consumer(t, Pack, artifactA).Blob, "pack in b": env.Consumer(t, Pack, artifactB).Blob}
	for name, v := range rows {
		want(t, v, tenantA, "k", "")
		must(t, v.Put(as(t, tenantA), "k", []byte(name)))
	}
	for name, v := range rows {
		want(t, v, tenantA, "k", name)
	}
	must(t, rows["pack in a"].Delete(as(t, tenantA), "k"))
	want(t, rows["pack in b"], tenantA, "k", "pack in b")
	want(t, env.Consumer(t, Pack, artifactB).Blob, tenantA, "k", "pack in b") // another row of the artifact
}

func residue(t *testing.T, env *Env) {
	one, two := env.Consumer(t, One, "").Blob, env.Consumer(t, Two, "").Blob
	inA, inB := env.Consumer(t, Pack, artifactA).Blob, env.Consumer(t, Pack, artifactB).Blob
	keys := []string{"k", "deep/er/k", "a b+c%2F.é"}
	for _, v := range []blob.Blob{one, two, inA, inB} {
		for _, tenant := range []string{tenantA, tenantB} {
			for _, key := range keys {
				must(t, v.Put(as(t, tenant), key, []byte("v")))
			}
		}
	}
	all := func(v blob.Blob, tenant, value string) {
		t.Helper()
		for _, key := range keys {
			want(t, v, tenant, key, value)
		}
	}
	must(t, env.Purge(as(t, tenantA), One))
	all(one, tenantA, "")
	all(one, tenantB, "v")
	all(two, tenantA, "v")
	must(t, env.Purge(as(t, tenantA), artifactA))
	all(inA, tenantA, "")
	all(inA, tenantB, "v")
	all(inB, tenantA, "v")
	must(t, env.Purge(as(t, tenantA), One)) // of nothing
	wantErr(t, "a purge with no tenant", env.Purge(t.Context(), Two), blob.ErrTenantRequired)
	all(two, tenantA, "v")

	isDrained(t, env, one, false, "the objects of other scopes")
	for _, p := range []struct{ tenant, scope string }{{tenantB, One}, {tenantA, Two}, {tenantB, Two}, {tenantB, artifactA}, {tenantA, artifactB}, {tenantB, artifactB}} {
		must(t, env.Purge(as(t, p.tenant), p.scope))
	}
	isDrained(t, env, one, true, "every scope purged") // so no purge left a part of what it dropped
}

func drained(t *testing.T, env *Env) {
	one, two := env.Consumer(t, One, "").Blob, env.Consumer(t, Pack, artifactA).Blob
	isDrained(t, env, one, true, "no object")
	must(t, two.Put(as(t, tenantB), "k", nil))
	isDrained(t, env, one, false, "an empty object of another scope and tenant")
	must(t, one.Put(as(t, tenantA), "k", []byte("v")))
	must(t, two.Delete(as(t, tenantB), "k"))
	isDrained(t, env, one, false, "one object left")
	must(t, one.Delete(as(t, tenantA), "k"))
	isDrained(t, env, one, true, "every object deleted")
}

func badKeys(t *testing.T, env *Env) {
	v, a := env.Consumer(t, One, "").Blob, as(t, tenantA)
	for _, key := range []string{"", "/a", "a/", "a//b", ".", "a/../../b", "a\x00b", "a\nb", "\xff", "a/" + strings.Repeat("k", blob.MaxSegment+1), strings.Repeat("k/", blob.MaxKey/2) + "k",
		".uploads/x", "a/.uploads/b/x", "a/.uploads", ".versions/x", "report.versions/v1/data", "a/x.versions"} {
		wantErr(t, "Put", v.Put(a, key, nil), blob.ErrKey)
		_, ok, err := v.Get(a, key)
		wantErr(t, "Get", err, blob.ErrKey)
		if ok {
			t.Errorf("Get finds the key %q", key)
		}
		wantErr(t, "Delete", v.Delete(a, key), blob.ErrKey)
	}
	isDrained(t, env, v, true, "every key refused")
}

func noHandle(t *testing.T, env *Env) {
	v := env.Consumer(t, One, "").Blob
	must(t, v.Put(as(t, tenantA), "k", []byte("v")))
	wantErr(t, "Put", v.Put(t.Context(), "k", nil), blob.ErrTenantRequired)
	_, ok, err := v.Get(t.Context(), "k")
	wantErr(t, "Get", err, blob.ErrTenantRequired)
	if ok {
		t.Error("Get with no handle finds an object")
	}
	wantErr(t, "Delete", v.Delete(t.Context(), "k"), blob.ErrTenantRequired)
	want(t, v, tenantA, "k", "v")
}

func oddKeys(t *testing.T, env *Env) {
	v, a := env.Consumer(t, One, "").Blob, as(t, tenantA)
	keys := []string{"a b", "a+b", "a%20b", "a%2Bb", "a%252Bb", "a&b=c", "a?b#c", "a;b:c@d", "~a_b-c.d", "...", "a\\b", "a'b\"c<d>", "(a)*!$,",
		"báo cáo", "ba\u0301o ca\u0301o", "日本/語", "😀", "k" + strings.Repeat("é", blob.MaxSegment/2),
		strings.Repeat("k", blob.MaxSegment) + "/" + strings.Repeat("m", blob.MaxSegment-1) + "/n"}
	for _, key := range keys {
		must(t, v.Put(a, key, []byte("the object "+key)))
	}
	for _, key := range keys {
		want(t, v, tenantA, key, "the object "+key)
	}
	for _, key := range keys {
		must(t, v.Delete(a, key))
		want(t, v, tenantA, key, "")
	}
	isDrained(t, env, v, true, "every odd key deleted")
	// A store that keeps a key as a path may have folders of its own, which it does not list.
	for _, key := range []string{".hidden/k", ".meta/k", "a/.system/k", ".trash/k", ".multipart/k", ".uploads.d/k", "uploads/k", ".versions.d/k", "versions/k", "a.version/k", "x~/k"} {
		must(t, v.Put(a, key, []byte("v")))
		isDrained(t, env, v, false, "the object "+key)
		must(t, v.Delete(a, key))
	}
	for _, tenant := range []string{".uploads", "acme.versions", ".versions", "..", "a/b"} {
		must(t, v.Put(as(t, tenant), "k", []byte("v")))
		isDrained(t, env, v, false, "an object of the tenant "+tenant)
		must(t, env.Purge(as(t, tenant), One))
		want(t, v, tenant, "k", "")
	}
	isDrained(t, env, v, true, "every tenant with an odd name purged")
}

func values(t *testing.T, env *Env) {
	v, a := env.Consumer(t, One, "").Blob, as(t, tenantA)
	must(t, v.Put(a, "nil", nil))
	must(t, v.Put(a, "empty", []byte{}))
	for _, key := range []string{"nil", "empty"} {
		if got, ok, err := v.Get(a, key); err != nil || !ok || got == nil || len(got) != 0 {
			t.Errorf("Get of %s = %v, %t, %v; want an empty value", key, got, ok, err)
		}
	}
	value := []byte("value")
	must(t, v.Put(a, "k", value))
	value[0] = 'V'
	want(t, v, tenantA, "k", "value")
	got, _, err := v.Get(a, "k")
	must(t, err)
	got[0] = 'V'
	want(t, v, tenantA, "k", "value")
}

func ended(t *testing.T, env *Env) {
	v := env.Consumer(t, One, "").Blob
	must(t, v.Put(as(t, tenantA), "k", []byte("v")))
	ctx, cancel := context.WithCancel(as(t, tenantA))
	cancel()
	wantErr(t, "Put", v.Put(ctx, "k", nil), context.Canceled)
	_, _, err := v.Get(ctx, "k")
	wantErr(t, "Get", err, context.Canceled)
	wantErr(t, "Delete", v.Delete(ctx, "k"), context.Canceled)
	if _, err := v.Drained(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Drained() = %v, want %v", err, context.Canceled)
	}
	want(t, v, tenantA, "k", "v")
}

func released(t *testing.T, env *Env) {
	c, a := env.Consumer(t, One, ""), as(t, tenantA)
	if ok, err := env.Provider.Disposed(t); err != nil || !ok {
		t.Errorf("Drained() in the disposer of an empty provider = %t, %v; want true", ok, err)
	}
	wantErr(t, "the key", deftest.ReadError(func() { blob.Key.Of(c.Context) }), kernel.ErrInactive)
	wantErr(t, "Put", c.Blob.Put(a, "k", nil), kernel.ErrInactive)
	_, _, err := c.Blob.Get(a, "k")
	wantErr(t, "Get", err, kernel.ErrInactive)
	wantErr(t, "Delete", c.Blob.Delete(a, "k"), kernel.ErrInactive)
	if ok, err := c.Blob.Drained(t.Context()); err != nil || !ok {
		t.Errorf("Drained() after the release = %t, %v; want true", ok, err)
	}
}

func quiesced(t *testing.T, env *Env) {
	v := env.Consumer(t, One, "").Blob
	must(t, v.Put(as(t, tenantA), "k", []byte("v")))
	if ok, err := env.Provider.Disposed(t); err != nil || ok {
		t.Errorf("Drained() in the disposer of the provider with an object = %t, %v; want false", ok, err)
	}
}
