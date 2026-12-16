// SPDX-License-Identifier: Apache-2.0

package builder

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The temporary parent is literal. A record that the test command wrote
// must reach the statement even below a directory named [1] (ADR-060 decision 50).
func TestSuitesReadRecordsUnderALiteralTempDirectory(t *testing.T) {
	root := t.TempDir()
	tmp := filepath.Join(root, "scratch[1]")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	if err := os.WriteFile(filepath.Join(root, "plugin.yaml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "go")
	script := `#!/bin/sh
printf '["%s","echoers","obligations"]\n' "$PWD" > "$AIOPS_SUITE_RECORD/ran.json"
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	pkg := Package{ImportPath: rootModule + "/plugins/example", Dir: root, Module: Module{Path: rootModule}}
	ran, err := suitesRan(t.Context(), Go{Bin: bin, Dir: root}, io.Discard, "", []Package{pkg})
	if err != nil {
		t.Fatal(err)
	}
	expectfail.Run(t, "the builder treats the temporary directory as a pattern and misses the suite record", func(t testing.TB) {
		if got := ran[pkg.ImportPath]["echoers"]; !slices.Equal(got, []string{"obligations"}) {
			t.Errorf("recorded halves = %q; want obligations", got)
		}
	})
}
