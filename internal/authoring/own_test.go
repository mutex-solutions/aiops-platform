// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// Step 4 names a test of the plugin that failed by its first subtest that failed and the
// first line that the failure logged, so that a failure that a loaded host alone shows
// can be read from the report of plugin check.
func TestStep4NamesWhatFailed(t *testing.T) {
	expectfail.Run(t, "step 4 names a failed test and nothing of its failure: round 1 of group 3 fixes it", func(t testing.TB) {
		dir := t.TempDir()
		src := "package own\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tt.Run(\"b\", func(t *testing.T) { t.Error(\"the reason\") })\n}\n"
		if err := errors.Join(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/own\n\ngo 1.22\n"), 0o600),
			os.WriteFile(filepath.Join(dir, "a_test.go"), []byte(src), 0o600)); err != nil {
			t.Fatal(err)
		}
		rep, err := own(t.Context(), dir)
		if want := []string{"TestA/b (a_test.go:6: the reason)"}; err != nil || len(rep.Definitions) != 1 || !slices.Equal(rep.Definitions[0].Failed, want) {
			t.Errorf("own = %+v, %v; want the failure %q", rep, err, want)
		}
	})
}
