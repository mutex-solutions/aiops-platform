// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// G5-D20: add the three remote-only literals at their exact positions.
// Compare every other byte, including the plugin's complete implementation.
// Compare internal/echo twice: as plugin new wrote it, from the snapshots
// taken before G1 fills the stubs from the fixture, and after the fixture.
func sameEcho(t *testing.T, inproc, remote string, writtenInproc, writtenRemote map[string]string) {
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
	for _, pair := range []struct {
		what           string
		inproc, remote map[string]string
	}{
		{"as plugin new wrote it", writtenInproc, writtenRemote},
		{"after the fixture filled the stubs", exitenv.Contents(t, filepath.Join(inproc, "internal", "echo")), exitenv.Contents(t, filepath.Join(remote, "internal", "echo"))},
	} {
		if diff := echoMismatch(pair.inproc, pair.remote); len(diff) > 0 {
			t.Errorf("internal/echo %s differs between the two forms at %s", pair.what, strings.Join(diff, ", "))
		}
	}
}

// echoMismatch returns the sorted paths that differ between two internal/echo
// trees; an empty result means they are equal byte for byte.
func echoMismatch(a, b map[string]string) []string {
	if maps.Equal(a, b) {
		return nil
	}
	var diff []string
	for p, v := range a {
		if w, ok := b[p]; !ok || w != v {
			diff = append(diff, p)
		}
	}
	for p := range b {
		if _, ok := a[p]; !ok {
			diff = append(diff, p)
		}
	}
	slices.Sort(diff)
	return diff
}

// The helper of sameEcho sees internal/echo of two forms that differ as plugin
// new wrote them, even when the same fixture has filled both stubs since.
func TestExitHelperEchoMismatch(t *testing.T) {
	inproc, remote := t.TempDir(), t.TempDir()
	exitenv.Write(t, filepath.Join(inproc, "internal", "echo", "echo.go"), "package echo\n// in-process stub\n")
	exitenv.Write(t, filepath.Join(remote, "internal", "echo", "echo.go"), "package echo\n// remote stub\n")
	a := exitenv.Contents(t, filepath.Join(inproc, "internal", "echo"))
	b := exitenv.Contents(t, filepath.Join(remote, "internal", "echo"))
	if diff := echoMismatch(a, b); !slices.Equal(diff, []string{"echo.go"}) {
		t.Errorf("the two internal/echo trees differ at %v, want echo.go", diff)
	}
	const fixture = "package echo\n// fixture\n"
	for _, root := range []string{inproc, remote} {
		exitenv.Write(t, filepath.Join(root, "internal", "echo", "echo.go"), fixture)
	}
	if diff := echoMismatch(exitenv.Contents(t, filepath.Join(inproc, "internal", "echo")), exitenv.Contents(t, filepath.Join(remote, "internal", "echo"))); len(diff) != 0 {
		t.Errorf("the post-fixture internal/echo trees differ at %v", diff)
	}
	exitenv.Write(t, filepath.Join(remote, "internal", "echo", "extra.go"), fixture)
	if diff := echoMismatch(exitenv.Contents(t, filepath.Join(inproc, "internal", "echo")), exitenv.Contents(t, filepath.Join(remote, "internal", "echo"))); !slices.Equal(diff, []string{"extra.go"}) {
		t.Errorf("an extra entry differs at %v, want extra.go", diff)
	}
}
