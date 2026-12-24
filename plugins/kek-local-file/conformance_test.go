// SPDX-License-Identifier: Apache-2.0

package keklocalfile_test

import (
	"testing"

	keklocalfile "github.com/mutex-solutions/aiops-platform/plugins/kek-local-file"
	"github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0/conformance"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The suite runs on the row itself, which needs no store.
func TestConformance(t *testing.T) { conformance.Run(t, MountKek) }

// MountKek is the mount that step 5 of plugin check looks up by its name.
func MountKek(t *testing.T) *conformance.Env { return mountKey(t, key(1)) }

// key is a key that is no text: it holds a zero, a line feed at its end and no valid UTF-8.
func key(first byte) string {
	b := make([]byte, 32)
	for i := range b {
		b[i] = first + byte(i)*37
	}
	b[7], b[31] = 0, '\n'
	return string(b)
}

func mountKey(t *testing.T, key string) *conformance.Env {
	t.Helper()
	launcher, lp := launchfake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, lp)
	env := &conformance.Env{Root: root, Drained: launcher.Registration(), Key: []byte(key)}
	env.Provider = root.Plugin(keklocalfile.Plugin, map[string]any{"key": key})
	if err := env.Provider.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return env
}
