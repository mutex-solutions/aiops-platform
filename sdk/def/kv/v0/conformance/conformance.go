// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the kv definition: TTL, the tenant and scope
// prefixes, the caller's transaction, the sweep, the purge of a scope of a tenant,
// Drained() and the release guard (ADR-064 decisions 8, 10, 26, 29 and 30;
// 07-c4-plugin-sdk.md §8.2). Each case mounts a provider of its own.
package conformance

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	tenantA, tenantB = "tenant-a", "tenant-b"
	artifactA        = "acme/a"
	artifactB        = "acme/b"

	brief    = 50 * time.Millisecond // a TTL that ends within the case
	past     = 2 * brief             // an advance after which it has ended
	often    = 20 * time.Millisecond
	patience = 10 * time.Second
)

// Run runs the suite on the provider that mount mounts.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "kv", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name  string
			every time.Duration
			run   func(*testing.T, *Env)
		}{
			{"kv.O1 set, get and delete under a tenant handle", 0, handles},
			{"kv.O2 an expired entry is never returned and sweep removes it", 0, expiry},
			{"kv.O3 SetTx and DeleteTx join the transaction and a rollback leaves nothing", 0, joins},
			{"kv.O4 the caller's next typed write works after SetTx and DeleteTx", 0, typedWrites},
			{"kv.O5 two plugins, and two artifacts of one plugin, share no entry", 0, scopes},
			{"kv.O6 a purge drops the entries of one scope and tenant", 0, residue},
			{"kv.O7 Drained counts live and expired entries", 0, drained},
			{"kv.O8 Drained answers after the provider quiesced", 0, quiesced},
			{"kv.O9 a nil value is an empty value", 0, nilValue},
			{"kv.O10 the provider sweeps on its own", often, sweeps},
			{"kv.O11 the sweep reaches every tenant and no other table, the caller path one tenant", 0, roles},
			{"kv.O12 a TTL counts from the call, however old its transaction is", 0, lateTTL},
			{"kv.O13 a write that waits for another ends with its own transaction", 0, waits},
			{"kv.O14 a key that breaks the rule is refused before the store", 0, keys},
		} {
			rec.Run(t, c.name, func(t *testing.T) { c.run(t, mount(t, c.every)) })
		}
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "kv.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) { released(t, mount(t, 0)) })
		rec.Run(t, "kv.G2 no side door", func(t *testing.T) {
			if doors := deftest.SideDoors[kv.KV](mount(t, 0).Consumer(t, One, "").KV); len(doors) > 0 {
				t.Fatalf("provided value methods outside kv.KV: %v", doors)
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

func wantErr(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// want fails unless v holds value under key for the tenant, or no entry when value is "".
func want(t *testing.T, v kv.KV, tenant, key, value string) {
	t.Helper()
	got, ok, err := v.Get(as(t, tenant), key)
	if err != nil || ok != (value != "") || string(got) != value {
		t.Errorf("Get of %s under %s = %q, %t, %v; want %q", key, tenant, got, ok, err, value)
	}
}

// isDrained fails unless the registered function and the view answer the same.
func isDrained(t *testing.T, env *Env, v kv.KV, want bool, when string) {
	t.Helper()
	for name, ask := range map[string]func(context.Context) (bool, error){"registered": env.Provider.Drained, "view": v.Drained} {
		if ok, err := ask(t.Context()); err != nil || ok != want {
			t.Errorf("Drained() of the %s with %s = %t, %v; want %t", name, when, ok, err, want)
		}
	}
}

func handles(t *testing.T, env *Env) {
	v, a := env.Consumer(t, One, "").KV, as(t, tenantA)
	must(t, v.Set(a, "k", []byte("v"), 0))
	want(t, v, tenantA, "k", "v")
	want(t, v, tenantB, "k", "")
	must(t, v.Set(a, "k", []byte("w"), time.Hour))
	want(t, v, tenantA, "k", "w")
	must(t, v.Delete(as(t, tenantB), "k"))
	want(t, v, tenantA, "k", "w")
	must(t, v.Delete(a, "k"))
	want(t, v, tenantA, "k", "")
	must(t, v.Delete(a, "k"))

	wantErr(t, "Set with no handle", v.Set(t.Context(), "k", nil, 0), kv.ErrTenantRequired)
	wantErr(t, "Delete with no handle", v.Delete(t.Context(), "k"), kv.ErrTenantRequired)
	_, _, err := v.Get(t.Context(), "k")
	wantErr(t, "Get with no handle", err, kv.ErrTenantRequired)
	_, _, err = v.Get(a, "")
	wantErr(t, "Get of no key", err, kv.ErrKeyRequired)
	wantErr(t, "Set of no key", v.Set(a, "", nil, 0), kv.ErrKeyRequired)
	wantErr(t, "Delete of no key", v.Delete(a, ""), kv.ErrKeyRequired)
	wantErr(t, "Set with a negative TTL", v.Set(a, "k", nil, -time.Second), kv.ErrInvalidTTL)
	wantErr(t, "Set of no key with a negative TTL", v.Set(a, "", nil, -time.Second), kv.ErrKeyRequired)
}

// badKeys are keys that a store of text with an index cannot take, and a file system neither.
var badKeys = map[string]string{"a control character": "a\x00b", "no UTF-8": "a\xffb", "513 bytes": strings.Repeat("k", 513)}

// keys: every call refuses a key that breaks the rule of the definition, and a refused one
// leaves the transaction of the caller as it was. The longest key passes.
func keys(t *testing.T, env *Env) {
	c, a := env.Consumer(t, One, ""), as(t, tenantA)
	longest := strings.Repeat("é", 256)
	must(t, c.KV.Set(a, longest, []byte("v"), 0))
	want(t, c.KV, tenantA, longest, "v")
	for what, key := range badKeys {
		_, _, err := c.KV.Get(a, key)
		for call, err := range map[string]error{"Get": err, "Set": c.KV.Set(a, key, nil, 0), "Delete": c.KV.Delete(a, key)} {
			if !errors.Is(err, kv.ErrKeyRequired) {
				t.Errorf("%s of a key with %s = %v, want ErrKeyRequired", call, what, err)
			}
		}
		if err := c.InTx(a, func(tx sql.Tx) error {
			if err := c.Write(a, tx, what); err != nil {
				return err
			}
			if s, d := c.KV.SetTx(tx, key, nil, 0), c.KV.DeleteTx(tx, key); !errors.Is(s, kv.ErrKeyRequired) || !errors.Is(d, kv.ErrKeyRequired) {
				t.Errorf("SetTx and DeleteTx of a key with %s = %v and %v, want ErrKeyRequired", what, s, d)
			}
			return nil
		}); err != nil {
			t.Errorf("the transaction of a refused key with %s = %v", what, err)
		}
	}
}

func expiry(t *testing.T, env *Env) {
	v := env.Consumer(t, One, "").KV
	expire := func(key string) {
		for _, tenant := range []string{tenantA, tenantB} {
			must(t, v.Set(as(t, tenant), key, []byte("v"), brief))
		}
	}
	expire("swept")
	expire("kept")
	must(t, v.Set(as(t, tenantA), "kept", []byte("v"), 0)) // a later write replaces the TTL
	must(t, v.Set(as(t, tenantB), "kept", []byte("v"), time.Hour))
	env.Advance(past)
	if n, err := v.Sweep(t.Context()); err != nil || n != 2 {
		t.Errorf("Sweep = %d, %v; want the expired entries of two tenants", n, err)
	}
	if n, err := v.Sweep(t.Context()); err != nil || n != 0 {
		t.Errorf("Sweep with live entries alone = %d, %v; want 0", n, err)
	}
	expire("k")
	env.Advance(past)
	for _, tenant := range []string{tenantA, tenantB} { // no sweep has run
		want(t, v, tenant, "k", "")
		want(t, v, tenant, "swept", "")
		want(t, v, tenant, "kept", "v")
	}
}

func joins(t *testing.T, env *Env) {
	c, a, boom := env.Consumer(t, One, ""), as(t, tenantA), errors.New("roll back")
	must(t, c.InTx(a, func(tx sql.Tx) error { return c.KV.SetTx(tx, "k", []byte("v"), 0) }))
	want(t, c.KV, tenantA, "k", "v")
	want(t, c.KV, tenantB, "k", "")
	err := c.InTx(a, func(tx sql.Tx) error {
		must(t, c.KV.SetTx(tx, "rolled", []byte("v"), 0))
		must(t, c.KV.SetTx(tx, "k", []byte("w"), 0))
		must(t, c.KV.DeleteTx(tx, "k"))
		return boom
	})
	wantErr(t, "the rolled back transaction", err, boom)
	want(t, c.KV, tenantA, "rolled", "")
	want(t, c.KV, tenantA, "k", "v")
	must(t, c.InTx(a, func(tx sql.Tx) error { return c.KV.DeleteTx(tx, "k") }))
	want(t, c.KV, tenantA, "k", "")
	must(t, c.InTx(a, func(tx sql.Tx) error { return c.KV.SetTx(tx, "short", []byte("v"), brief) }))
	env.Advance(past)
	want(t, c.KV, tenantA, "short", "")

	must(t, c.InTx(t.Context(), func(tx sql.Tx) error {
		wantErr(t, "SetTx with no tenant", c.KV.SetTx(tx, "k", nil, 0), kv.ErrTenantRequired)
		wantErr(t, "DeleteTx with no tenant", c.KV.DeleteTx(tx, "k"), kv.ErrTenantRequired)
		return nil
	}))
	must(t, c.InTx(a, func(tx sql.Tx) error {
		wantErr(t, "SetTx of no key", c.KV.SetTx(tx, "", nil, 0), kv.ErrKeyRequired)
		wantErr(t, "DeleteTx of no key", c.KV.DeleteTx(tx, ""), kv.ErrKeyRequired)
		wantErr(t, "SetTx with a negative TTL", c.KV.SetTx(tx, "k", nil, -time.Second), kv.ErrInvalidTTL)
		wantErr(t, "SetTx of no key with a negative TTL", c.KV.SetTx(tx, "", nil, -time.Second), kv.ErrKeyRequired)
		return nil
	}))
	if c.KV.SetTx(nil, "k", nil, 0) == nil || c.KV.DeleteTx(nil, "k") == nil {
		t.Error("a call with no transaction is accepted")
	}
}

func typedWrites(t *testing.T, env *Env) {
	c, a := env.Consumer(t, One, ""), as(t, tenantA)
	must(t, c.InTx(a, func(tx sql.Tx) error {
		return errors.Join(c.Write(a, tx, "before"), c.KV.SetTx(tx, "k", []byte("v"), 0), c.Write(a, tx, "between"),
			c.KV.DeleteTx(tx, "other"), c.Write(a, tx, "after"))
	}))
	want(t, c.KV, tenantA, "k", "v")
	if n, err := c.Written(a); err != nil || n != 3 {
		t.Errorf("the caller's table holds %d rows, %v; want its three writes around kv", n, err)
	}
}

func scopes(t *testing.T, env *Env) {
	a := as(t, tenantA)
	rows := map[string]*Consumer{"one": env.Consumer(t, One, ""), "two": env.Consumer(t, Two, ""),
		"pack in a": env.Consumer(t, Pack, artifactA), "pack in b": env.Consumer(t, Pack, artifactB)}
	for name, c := range rows {
		want(t, c.KV, tenantA, "k", "")
		must(t, c.KV.Set(a, "k", []byte(name), 0))
	}
	for name, c := range rows {
		want(t, c.KV, tenantA, "k", name)
	}
	must(t, rows["pack in a"].KV.Delete(a, "k"))
	want(t, rows["pack in b"].KV, tenantA, "k", "pack in b")

	one, two := rows["one"], rows["two"]
	must(t, one.InTx(a, func(tx sql.Tx) error { return one.KV.SetTx(tx, "k", []byte("in tx"), 0) }))
	want(t, one.KV, tenantA, "k", "in tx")
	want(t, two.KV, tenantA, "k", "two")
	must(t, one.InTx(a, func(tx sql.Tx) error { return one.KV.DeleteTx(tx, "k") }))
	want(t, two.KV, tenantA, "k", "two")
}

func residue(t *testing.T, env *Env) {
	one, two := env.Consumer(t, One, "").KV, env.Consumer(t, Two, "").KV
	inA, inB := env.Consumer(t, Pack, artifactA).KV, env.Consumer(t, Pack, artifactB).KV
	for _, v := range []kv.KV{one, two, inA, inB} {
		for _, tenant := range []string{tenantA, tenantB} {
			must(t, v.Set(as(t, tenant), "k", []byte("v"), 0))
			must(t, v.Set(as(t, tenant), "expired", []byte("v"), brief))
		}
	}
	env.Advance(past)
	rows := func(tenant string, want int) {
		t.Helper()
		if n, err := env.CallerRows(as(t, tenant)); err != nil || n != want {
			t.Errorf("%s has %d entries, %v; want %d", tenant, n, err, want)
		}
	}
	rows(tenantA, 8)
	must(t, env.Purge(as(t, tenantA), One))
	rows(tenantA, 6) // nothing is left of the scope, the expired entry included
	rows(tenantB, 8)
	want(t, one, tenantA, "k", "")
	want(t, one, tenantB, "k", "v")
	want(t, two, tenantA, "k", "v")
	must(t, env.Purge(as(t, tenantA), artifactA))
	rows(tenantA, 4)
	want(t, inA, tenantA, "k", "")
	want(t, inA, tenantB, "k", "v")
	want(t, inB, tenantA, "k", "v")
	must(t, env.Purge(as(t, tenantA), One)) // of nothing
	rows(tenantA, 4)
}

func drained(t *testing.T, env *Env) {
	v := env.Consumer(t, One, "").KV
	isDrained(t, env, v, true, "no entry")
	must(t, v.Set(as(t, tenantB), "live", []byte("v"), 0))
	isDrained(t, env, v, false, "a live entry")
	must(t, v.Delete(as(t, tenantB), "live"))
	isDrained(t, env, v, true, "the entry deleted")
	must(t, v.Set(as(t, tenantA), "expired", []byte("v"), brief))
	env.Advance(past)
	isDrained(t, env, v, false, "an expired entry")
	if n, err := v.Sweep(t.Context()); err != nil || n != 1 {
		t.Errorf("Sweep = %d, %v; want 1", n, err)
	}
	isDrained(t, env, v, true, "the expired entry swept")
}

func quiesced(t *testing.T, env *Env) {
	v := env.Consumer(t, One, "").KV
	must(t, v.Set(as(t, tenantA), "k", []byte("v"), 0))
	if ok, err := env.Provider.Disposed(t); err != nil || ok {
		t.Errorf("Drained() in the disposer of the provider with an entry = %t, %v; want false", ok, err)
	}
}

func nilValue(t *testing.T, env *Env) {
	c, a := env.Consumer(t, One, ""), as(t, tenantA)
	must(t, c.KV.Set(a, "set", nil, 0))
	must(t, c.KV.Set(a, "empty", []byte{}, 0))
	must(t, c.InTx(a, func(tx sql.Tx) error { return c.KV.SetTx(tx, "tx", nil, 0) }))
	for _, key := range []string{"set", "empty", "tx"} {
		if got, ok, err := c.KV.Get(a, key); err != nil || !ok || got == nil || len(got) != 0 {
			t.Errorf("Get of %s = %v, %t, %v; want an empty value", key, got, ok, err)
		}
	}
}

func sweeps(t *testing.T, env *Env) {
	one, two := env.Consumer(t, One, "").KV, env.Consumer(t, Two, "").KV
	must(t, one.Set(as(t, tenantA), "k", []byte("v"), brief))
	must(t, two.Set(as(t, tenantB), "k", []byte("v"), brief))
	must(t, two.Set(as(t, tenantB), "live", []byte("v"), 0))
	env.Advance(past)
	for deadline := time.Now().Add(patience); ; time.Sleep(often) {
		a, aerr := env.CallerRows(as(t, tenantA))
		b, berr := env.CallerRows(as(t, tenantB))
		must(t, errors.Join(aerr, berr))
		if a == 0 && b == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d and %d entries are left with no call of Sweep; want 0 and the live one", a, b)
		}
	}
	want(t, two, tenantB, "live", "v")
}

func roles(t *testing.T, env *Env) {
	v := env.Consumer(t, One, "").KV
	for i, tenant := range []string{tenantA, tenantA, tenantB} {
		must(t, v.Set(as(t, tenant), string(rune('a'+i)), []byte("v"), brief))
	}
	for ctx, want := range map[context.Context]int{as(t, tenantA): 2, as(t, tenantB): 1, t.Context(): 0} {
		if n, err := env.CallerRows(ctx); err != nil || n != want {
			t.Errorf("the caller path sees %d entries, %v; want %d", n, err, want)
		}
	}
	env.Advance(past)
	if n, err := v.Sweep(t.Context()); err != nil || n != 3 {
		t.Errorf("Sweep = %d, %v; want the entries of both tenants", n, err)
	}
	if err := env.ReadOutside(t.Context()); err == nil {
		t.Error("the role of the sweep reads a table of another plugin")
	}
}

func lateTTL(t *testing.T, env *Env) {
	c, a := env.Consumer(t, One, ""), as(t, tenantA)
	const ttl = 2 * time.Second // longer than a commit and a Get take
	must(t, c.InTx(a, func(tx sql.Tx) error {
		must(t, c.Write(a, tx, "first")) // the transaction has begun
		env.Advance(ttl + past)
		return c.KV.SetTx(tx, "k", []byte("v"), ttl)
	}))
	want(t, c.KV, tenantA, "k", "v")
	env.Advance(ttl + past)
	want(t, c.KV, tenantA, "k", "")
	must(t, c.InTx(a, func(tx sql.Tx) error { // and one that ended before the commit is gone at it
		err := c.KV.SetTx(tx, "k", []byte("v"), ttl)
		env.Advance(ttl + past)
		return err
	}))
	want(t, c.KV, tenantA, "k", "")
}

func waits(t *testing.T, env *Env) {
	c, a := env.Consumer(t, One, ""), as(t, tenantA)
	must(t, c.KV.Set(a, "k", []byte("old"), 0))
	held, let, first := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		first <- c.InTx(a, func(tx sql.Tx) error {
			err := c.KV.SetTx(tx, "k", []byte("first"), 0)
			close(held)
			<-let
			return err
		})
	}()
	<-held
	const hold = 5 * time.Second
	end := time.AfterFunc(hold, func() { close(let) }) // a call that waits for it fails the case and does not hang it
	for name, call := range map[string]func(sql.Tx) error{
		"SetTx":    func(tx sql.Tx) error { return c.KV.SetTx(tx, "k", []byte("second"), 0) },
		"DeleteTx": func(tx sql.Tx) error { return c.KV.DeleteTx(tx, "k") },
	} {
		ctx, cancel := context.WithTimeout(a, 200*time.Millisecond)
		start := time.Now()
		err := c.InTx(ctx, func(tx sql.Tx) error {
			if err := call(tx); err != nil {
				return err
			}
			return errors.New("roll back") // where nothing waits, the first write is the one that stays
		})
		cancel()
		if took := time.Since(start); err == nil || took > hold/2 {
			t.Errorf("%s of an entry that another transaction holds = %v after %s, with a deadline of 200 ms", name, err, took)
		}
	}
	if end.Stop() {
		close(let)
	}
	must(t, <-first)
	want(t, c.KV, tenantA, "k", "first")
}

func released(t *testing.T, env *Env) {
	c, a := env.Consumer(t, One, ""), as(t, tenantA)
	if ok, err := env.Provider.Disposed(t); err != nil || !ok {
		t.Errorf("Drained() in the disposer of an empty provider = %t, %v; want true", ok, err)
	}
	wantErr(t, "the key", deftest.ReadError(func() { kv.Key.Of(c.Context) }), kernel.ErrInactive)
	_, _, err := c.KV.Get(a, "k")
	wantErr(t, "Get", err, kernel.ErrInactive)
	wantErr(t, "Set", c.KV.Set(a, "k", nil, 0), kernel.ErrInactive)
	wantErr(t, "Delete", c.KV.Delete(a, "k"), kernel.ErrInactive)
	must(t, inTx(a, func(tx sql.Tx) error {
		wantErr(t, "SetTx", c.KV.SetTx(tx, "k", nil, 0), kernel.ErrInactive)
		wantErr(t, "DeleteTx", c.KV.DeleteTx(tx, "k"), kernel.ErrInactive)
		return nil
	}))
	_, err = c.KV.Sweep(t.Context())
	wantErr(t, "Sweep", err, kernel.ErrInactive)
	if ok, err := c.KV.Drained(t.Context()); err != nil || !ok {
		t.Errorf("Drained() after the release = %t, %v; want true", ok, err)
	}
}
