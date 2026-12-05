// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// modes returns each path under remote/ of the home, by slash path, with its mode and,
// for a file, its content.
func modes(t testing.TB, h Home) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(h.path("remote"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		var b []byte
		if !d.IsDir() {
			b, err = os.ReadFile(p)
		}
		rel, _ := filepath.Rel(h.Dir, p)
		out[filepath.ToSlash(rel)] = fmt.Sprintf("%v %q", st.Mode(), b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A write of a new pair of an instance that is restored, here because its context ends
// after the first rename, gives back the directory of the instance with its content and
// its modes, 0755 with files of mode 0644, so that the unit still reads it (ADR-047
// decision 43; ADR-061 decision 17).
func TestARestoredPairKeepsTheModesOfTheInstance(t *testing.T) {
	expectfail.Run(t, "the one function that makes a pair is not written", func(t testing.TB) {
		h := Home{Dir: filepath.Join(t.TempDir(), "home")}
		if err := Pair(t.Context(), h.Dir, "acme/echo"); err != nil {
			t.Fatal(err)
		}
		before := modes(t, h)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		h.hook = func(stage string) {
			if stage == "renamed" {
				cancel()
			}
		}
		_, err := h.Write(ctx, Write{Command: "test", Plan: func() ([]Change, error) { return h.pairs("acme/echo") }})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("write: %v, want context.Canceled", err)
		}
		if after := modes(t, h); !maps.Equal(after, before) {
			t.Errorf("restored remote/ %v, want %v", after, before)
		}
	})
}
