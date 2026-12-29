// SPDX-License-Identifier: Apache-2.0

package keklocalfile_test

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	keklocalfile "github.com/mutex-solutions/aiops-platform/plugins/kek-local-file"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func use(t *testing.T, root *kernel.Root) (v kek.KEK) {
	t.Helper()
	f := root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/user", Inject: []kernel.Dep{kernel.Need(kek.Key)},
		Apply: func(c *kernel.Context, _ any) error { v = kek.Key.Of(c); return nil }}), nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return v
}

// The row keeps no store, so after a restart in place, and in another process, it knows
// nothing of what it wrapped: Drained() is false before the first Wrap too, and the keys that
// were wrapped under the same file open. Under another file they do not.
func TestDrainedStaysFalseAcrossARestart(t *testing.T) {
	ctx, dek := tenantsfake.As(t.Context(), "acme"), []byte("the data key of a tenant")
	env := mountKey(t, key(1))
	wrapped, err := use(t, env.Root).Wrap(ctx, dek)
	if err != nil {
		t.Fatal(err)
	}
	id, err := use(t, env.Root).KeyID(wrapped)
	if err != nil {
		t.Fatal(err)
	}
	check := func(when string, v kek.KEK, drained launch.DrainedFunc) {
		t.Helper()
		for name, ask := range map[string]launch.DrainedFunc{"registered": drained, "view": v.Drained} {
			if ok, err := ask(t.Context()); err != nil || ok {
				t.Errorf("%s: Drained() of the %s = %t, %v; want false", when, name, ok, err)
			}
		}
		if got, err := v.Unwrap(ctx, wrapped); err != nil || !bytes.Equal(got, dek) {
			t.Errorf("%s: Unwrap = %d bytes, %v; want the data key", when, len(got), err)
		}
	}
	if err := errors.Join(env.Provider.Dispose(t.Context()), env.Provider.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	again := env.Root.Plugin(keklocalfile.Plugin, map[string]any{"key": key(1)})
	if err := again.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("restarted in place", use(t, env.Root), env.Drained.Drained)
	process := mountKey(t, key(1))
	check("in another process", use(t, process.Root), process.Drained.Drained)

	other := use(t, mountKey(t, key(2)).Root)
	if _, err := other.Unwrap(ctx, wrapped); !errors.Is(err, kek.ErrWrapped) {
		t.Errorf("Unwrap under another key = %v; want ErrWrapped", err)
	}
	if got, err := other.KeyID(wrapped); err != nil || got != id {
		t.Errorf("KeyID of a key wrapped under another key = %q, %v; want %q", got, err, id)
	}
	mine, err := other.Wrap(ctx, dek)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := other.KeyID(mine); err != nil || got == id {
		t.Errorf("KeyID under another key = %q, %v; want another id", got, err)
	}
}

// A store of secrets that takes text alone holds the key in base64. It is the same key, so a site may go from one
// form to the other.
func TestTheKeyInBase64IsTheSameKey(t *testing.T) {
	ctx, dek := tenantsfake.As(t.Context(), "acme"), []byte("the data key of a tenant")
	wrapped, err := use(t, mountKey(t, key(1)).Root).Wrap(ctx, dek)
	if err != nil {
		t.Fatal(err)
	}
	text := base64.StdEncoding.EncodeToString([]byte(key(1)))
	for _, form := range []string{text, text + "\n", text + "\r\n"} {
		if got, err := use(t, mountKey(t, form).Root).Unwrap(ctx, wrapped); err != nil || !bytes.Equal(got, dek) {
			t.Errorf("Unwrap under the key as a text of %d characters = %d bytes, %v; want the data key", len(form), len(got), err)
		}
	}
}

func TestShortKeyIsRefusedWithoutItsValue(t *testing.T) {
	text := base64.StdEncoding.EncodeToString([]byte(key(1)))
	for _, bad := range []string{"", "seven-7", strings.Repeat("k", 31), strings.Repeat("k", 33), strings.Repeat("ab", 32),
		hex.EncodeToString([]byte(key(1))), strings.TrimRight(text, "="), text[:42] + "B=", " " + text, base64.StdEncoding.EncodeToString([]byte(key(1) + "k"))} {
		_, err := keklocalfile.Plugin.Decode(map[string]any{"key": bad})
		if err == nil || !strings.Contains(err.Error(), "key must be 32 bytes") {
			t.Errorf("Decode of a key of %d bytes = %v; want a refusal", len(bad), err)
		} else if bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("the refusal holds the key: %v", err)
		}
	}
}
