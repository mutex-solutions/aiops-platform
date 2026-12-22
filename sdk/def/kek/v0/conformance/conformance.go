// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the kek definition: a data key opens for the tenant it
// was wrapped for and only as it was wrapped, and Drained() is false while a wrapped key is
// left (ADR-064 decisions 14, 29 and 30; 07-c4-plugin-sdk.md:1518). Each case mounts a
// provider of its own.
package conformance

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts the provider under test on a root of its own.
type Mount func(t *testing.T) *Env

// Env is one mounted provider.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	// Drained is the registration of the provider's Drained() with the launcher fake.
	Drained *launchfake.Registration
	// Key is the key of the provider, which no error and no id may show; nil when it has none.
	Key []byte
}

const tenantA, tenantB = "tenant-a", "tenant-b"

// Run runs the suite on the provider that mount mounts.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "kek", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, *Env, kek.KEK)
		}{
			{"kek.O1 a wrapped key opens for its tenant", roundTrip},
			{"kek.O2 a wrapped key does not open for another tenant", otherTenant},
			{"kek.O3 a tampered or truncated key is refused", tampered},
			{"kek.O4 a call needs a tenant handle", handles},
			{"kek.O5 the key id is read from the wrapped key", keyID},
			{"kek.O6 Drained is false after a Wrap", drained},
		} {
			rec.Run(t, c.name, func(t *testing.T) {
				env := mount(t)
				_, _, v := deftest.Consume(t, env.Root, kek.Key)
				c.run(t, env, v)
			})
		}
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "kek.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) { released(t, mount(t)) })
		rec.Run(t, "kek.G2 no side door", func(t *testing.T) {
			_, _, v := deftest.Consume(t, mount(t).Root, kek.Key)
			if doors := deftest.SideDoors[kek.KEK](v); len(doors) > 0 {
				t.Fatalf("provided value methods outside kek.KEK: %v", doors)
			}
		})
		rec.Run(t, "kek.G3 Drained answers from the disposer after the provider quiesced", func(t *testing.T) {
			env := mount(t)
			_, _, v := deftest.Consume(t, env.Root, kek.Key)
			wrap(t, v, tenantA, dek())
			deftest.Dispose(t, env.Root, env.Provider)
			if ok, err := env.Drained.Disposed(); err != nil || ok {
				t.Errorf("Drained() in the disposer of the provider after a Wrap = %t, %v; want false", ok, err)
			}
			if ok, err := v.Drained(t.Context()); err != nil || ok {
				t.Errorf("Drained() after the release = %t, %v; want false", ok, err)
			}
		})
	})
}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

// dek is a data key of the size of AES-256.
func dek() []byte { return bytes.Repeat([]byte{0, 1, 0xfe, 0xff}, 8) }

func wrap(t *testing.T, v kek.KEK, tenant string, dek []byte) []byte {
	t.Helper()
	wrapped, err := v.Wrap(as(t, tenant), dek)
	if err != nil || len(wrapped) == 0 {
		t.Fatalf("Wrap for %s = %d bytes, %v", tenant, len(wrapped), err)
	}
	return wrapped
}

func opens(t *testing.T, v kek.KEK, tenant string, wrapped, want []byte) {
	t.Helper()
	if got, err := v.Unwrap(as(t, tenant), wrapped); err != nil || !bytes.Equal(got, want) {
		t.Errorf("Unwrap for %s = %d bytes, %v; want the data key", tenant, len(got), err)
	}
}

func refused(t *testing.T, v kek.KEK, tenant, what string, wrapped []byte) {
	t.Helper()
	if got, err := v.Unwrap(as(t, tenant), wrapped); !errors.Is(err, kek.ErrWrapped) || got != nil {
		t.Errorf("Unwrap of %s for %s = %d bytes, %v; want ErrWrapped", what, tenant, len(got), err)
	}
}

func roundTrip(t *testing.T, _ *Env, v kek.KEK) {
	for _, want := range [][]byte{dek(), {7}, bytes.Repeat([]byte{3}, 64)} {
		in := bytes.Clone(want)
		wrapped := wrap(t, v, tenantA, in)
		if bytes.Contains(wrapped, want) && len(want) > 1 {
			t.Error("a wrapped key holds the data key")
		}
		clear(in) // the caller's own copy
		opens(t, v, tenantA, wrapped, want)
		opens(t, v, tenantA, wrapped, want)
	}
	if first, second := wrap(t, v, tenantA, dek()), wrap(t, v, tenantA, dek()); bytes.Equal(first, second) {
		t.Error("two wraps of one data key are equal")
	}
	if _, err := v.Wrap(as(t, tenantA), nil); !errors.Is(err, kek.ErrEmptyKey) {
		t.Errorf("Wrap of no key = %v; want ErrEmptyKey", err)
	}
}

func otherTenant(t *testing.T, _ *Env, v kek.KEK) {
	a, b := wrap(t, v, tenantA, dek()), wrap(t, v, tenantB, dek())
	refused(t, v, tenantB, "the key of "+tenantA, a)
	refused(t, v, tenantA, "the key of "+tenantB, b)
	refused(t, v, tenantA+"x", "the key of "+tenantA, a)
	opens(t, v, tenantB, b, dek())
}

func tampered(t *testing.T, _ *Env, v kek.KEK) {
	wrapped := wrap(t, v, tenantA, dek())
	for i := range wrapped {
		bad := bytes.Clone(wrapped)
		bad[i] ^= 1
		refused(t, v, tenantA, "a key with one byte changed", bad)
		refused(t, v, tenantA, "a key cut short", wrapped[:i])
		refused(t, v, tenantA, "a key cut at its start", wrapped[i+1:])
	}
	refused(t, v, tenantA, "nothing", nil)
	refused(t, v, tenantA, "a key with a byte more", append(slices.Clip(wrapped), 0))
	opens(t, v, tenantA, wrapped, dek())
}

func handles(t *testing.T, _ *Env, v kek.KEK) {
	wrapped := wrap(t, v, tenantA, dek())
	if got, err := v.Wrap(t.Context(), dek()); !errors.Is(err, kek.ErrTenantRequired) || got != nil {
		t.Errorf("Wrap with no handle = %d bytes, %v; want ErrTenantRequired", len(got), err)
	}
	if got, err := v.Unwrap(t.Context(), wrapped); !errors.Is(err, kek.ErrTenantRequired) || got != nil {
		t.Errorf("Unwrap with no handle = %d bytes, %v; want ErrTenantRequired", len(got), err)
	}
}

func keyID(t *testing.T, env *Env, v kek.KEK) {
	id, err := v.KeyID(wrap(t, v, tenantA, dek()))
	if err != nil || id == "" {
		t.Fatalf("KeyID = %q, %v", id, err)
	}
	if other, err := v.KeyID(wrap(t, v, tenantB, dek())); err != nil || other != id {
		t.Errorf("KeyID of another key = %q, %v; want %q", other, err, id)
	}
	const part = 4 // bytes: chance finds none of them in an id
	for i := range max(0, len(env.Key)-part+1) {
		if some := env.Key[i : i+part]; strings.Contains(id, string(some)) || strings.Contains(id, hex.EncodeToString(some)) {
			t.Fatal("the id of the key shows a part of the key")
		}
	}
	if id, err := v.KeyID(nil); !errors.Is(err, kek.ErrWrapped) || id != "" {
		t.Errorf("KeyID of nothing = %q, %v; want ErrWrapped", id, err)
	}
}

func drained(t *testing.T, env *Env, v kek.KEK) {
	wrap(t, v, tenantA, dek())
	for name, ask := range map[string]func(context.Context) (bool, error){"registered": env.Drained.Drained, "view": v.Drained} {
		if ok, err := ask(t.Context()); err != nil || ok {
			t.Errorf("Drained() of the %s after a Wrap = %t, %v; want false", name, ok, err)
		}
	}
}

func released(t *testing.T, env *Env) {
	_, c, v := deftest.Consume(t, env.Root, kek.Key)
	wrapped := wrap(t, v, tenantA, dek())
	deftest.Dispose(t, env.Root, env.Provider)
	_, wrapErr := v.Wrap(as(t, tenantA), dek())
	_, unwrapErr := v.Unwrap(as(t, tenantA), wrapped)
	_, idErr := v.KeyID(wrapped)
	for what, err := range map[string]error{"the key": deftest.ReadError(func() { kek.Key.Of(c) }),
		"Wrap": wrapErr, "Unwrap": unwrapErr, "KeyID": idErr} {
		if !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("%s = %v, want ErrInactive", what, err)
		}
	}
}
