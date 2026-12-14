// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// G5-D20: add the three remote-only literals at their exact positions.
// Compare every other byte, including the plugin's complete implementation.
func sameEcho(t *testing.T, inproc, remote string) {
	t.Helper()
	want := exitenv.Read(t, filepath.Join(inproc, "plugin.go"))
	for _, insert := range []struct{ after, text string }{
		{"The echoer itself is in internal/echo.", " Its main,\n// cmd/echo, serves Plugin over the remote protocol."},
		{"import (\n", "\t_ \"embed\"\n\n"},
		{"const ID = \"acme/echo\"\n", `
// Manifest is plugin.yaml, which the main passes to sdk/remotehost, so that the
// handshake names its digest.
//
//go:embed plugin.yaml
//kernelcheck:allow-var the bytes of plugin.yaml, embedded at build time and never written
var Manifest []byte
`},
	} {
		if strings.Count(want, insert.after) != 1 {
			t.Fatalf("want one occurrence of %q in the in-process plugin.go", insert.after)
		}
		want = strings.Replace(want, insert.after, insert.after+insert.text, 1)
	}
	if got := exitenv.Read(t, filepath.Join(remote, "plugin.go")); got != want {
		t.Error("the remote plugin.go differs beyond its main comment, import and manifest embed")
	}
	a := exitenv.Contents(t, filepath.Join(inproc, "internal", "echo"))
	b := exitenv.Contents(t, filepath.Join(remote, "internal", "echo"))
	if !maps.Equal(a, b) {
		t.Errorf("internal/echo differs between the two forms: %v vs %v", a, b)
	}
}
