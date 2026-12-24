// SPDX-License-Identifier: Apache-2.0

package scoped_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/examples/scoped"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	blobfake "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/conformance"
	echoersfake "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/fake"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var vault = map[string]any{"name": "vault", "note": "from the config"}

// stores returns the plugins that the row needs beside echoers, with blob in place of the
// fake of blob when it is given.
func stores(blob ...kernel.Plugin) []kernel.Plugin {
	_, kv := kvfake.New()
	_, secrets := secretsfake.New()
	if blob == nil {
		_, p := blobfake.New()
		blob = []kernel.Plugin{p}
	}
	return append(blob, kv, secrets, tenantsfake.Plugin)
}

// MountEchoers is the mount that step 5 of plugin check looks up by its name: the suite
// brings the fake of echoers, and the row needs the fakes of its stores beside it.
func MountEchoers(t *testing.T) (conformance.Subject, *kernel.Root) { return mountWith(t, nil) }

func mountWith(t *testing.T, cfg any) (conformance.Subject, *kernel.Root) {
	t.Helper()
	root := kerneltest.New(t)
	kerneltest.Mount(root, stores()...)
	return conformance.Contribution(root.Plugin(scoped.Plugin, cfg)), root
}

// The echoer passes the obligations half, with its default config and with a row config of
// its own.
func TestObligations(t *testing.T) {
	conformance.Run(t, MountEchoers)
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) { return mountWith(t, vault) })
}

// A put reaches each of the three stores, and a get reads the three and the note.
func TestPutAndGet(t *testing.T) {
	root := kerneltest.New(t)
	rec, p := echoersfake.New()
	kerneltest.Mount(root, append(stores(), p)...)
	if err := root.Plugin(scoped.Plugin, vault).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	const note = "from the config"
	for _, c := range []struct{ msg, want string }{
		{"get", scoped.Values{Note: note}.Reply("vault", "get")},
		{"put a b", "vault: put a b"},
		{"get", scoped.Values{KV: "a b", Blob: "a b", Secret: "a b", Note: note}.Reply("vault", "get")},
		{"put ", "vault: put "},
		{"get 2", scoped.Values{Note: note}.Reply("vault", "get 2")},
		{"put", "vault: put"}, // names no value, so it is a message as any other
		{"hello get", "vault: hello get"},
	} {
		if got, err := rec.Echo(t.Context(), "vault", c.msg); err != nil || got != c.want {
			t.Errorf("Echo(%q) = %q, %v; want %q", c.msg, got, err, c.want)
		}
	}
}

// A delete leaves nothing in any of the three stores, also where there was nothing.
func TestDelete(t *testing.T) {
	root := kerneltest.New(t)
	rec, p := echoersfake.New()
	blobs, bp := blobfake.New()
	kerneltest.Mount(root, append(stores(bp), p)...)
	if err := root.Plugin(scoped.Plugin, vault).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ msg, want string }{
		{"put v", "vault: put v"},
		{"delete", "vault: delete"},
		{"get", scoped.Values{Note: "from the config"}.Reply("vault", "get")},
		{"delete", "vault: delete"},
	} {
		if got, err := rec.Echo(t.Context(), "vault", c.msg); err != nil || got != c.want {
			t.Errorf("Echo(%q) = %q, %v; want %q", c.msg, got, err, c.want)
		}
	}
	if ok, err := blobs.Drained(t.Context()); err != nil || !ok {
		t.Errorf("Drained() = %t, %v", ok, err)
	}
}

// broken is a store of objects that is away.
type broken struct{ blob.Blob }

var errAway = errors.New("the store is away")

func (broken) Put(context.Context, string, []byte) error         { return errAway }
func (broken) Get(context.Context, string) ([]byte, bool, error) { return nil, false, errAway }

// A store that fails is an error of the call, never a value that reads as absent.
func TestAStoreThatFailsFailsTheCall(t *testing.T) {
	root := kerneltest.New(t)
	rec, p := echoersfake.New()
	away := kernel.Define(kernel.Plugin{ID: "aiops-test/away", Provides: []kernel.AnyKey{blob.Key},
		Apply: func(c *kernel.Context, _ any) error { return blob.Key.Provide(c, broken{}) }})
	kerneltest.Mount(root, append(stores(away), p, scoped.Plugin)...)
	for _, msg := range []string{"put v", "get"} {
		if got, err := rec.Echo(t.Context(), "scoped", msg); !errors.Is(err, errAway) || got != "" {
			t.Errorf("Echo(%q) = %q, %v; want the error of the store", msg, got, err)
		}
	}
}

// The config follows the decode rules of sdk/plugin, and an empty name is refused.
func TestConfigIsChecked(t *testing.T) {
	for want, raw := range map[string]any{
		"name is empty": map[string]any{"name": ""},
		"unknown field": map[string]any{"color": "red"},
	} {
		if _, err := scoped.Plugin.Decode(raw); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Decode(%v) = %v, want %q", raw, err, want)
		}
	}
}
