// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// Step 4 names a test of the plugin that failed by its first subtest that failed and the
// first line that the failure logged, so that a failure that a loaded host alone shows
// can be read from the report of plugin check.
func TestStep4NamesWhatFailed(t *testing.T) {
	dir := t.TempDir()
	src := "package own\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tt.Run(\"b\", func(t *testing.T) { t.Error(\"the reason\") })\n}\n"
	if err := errors.Join(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/own\n\ngo 1.22\n"), 0o600),
		os.WriteFile(filepath.Join(dir, "a_test.go"), []byte(src), 0o600)); err != nil {
		t.Fatal(err)
	}
	rep, err := own(t.Context(), dir)
	if want := []string{"TestA/b (a_test.go:6: the reason)"}; err != nil || len(rep.Definitions) != 1 || !slices.Equal(rep.Definitions[0].OwnFailed, want) {
		t.Errorf("own = %+v, %v; want the failure %q", rep, err, want)
	}
}

// A package of the plugin's own tests that does not build is a failure of those tests
// under -race, so step 4 names it in OwnFailed and not in Failed (s1-operations O4;
// ADR-061 decision 47, its note of 2026-12-15).
func TestStep4NamesAPackageThatDoesNotBuild(t *testing.T) {
	expectfail.Run(t, "authoring: own() puts a failed build of the plugin's test package in Failed, not OwnFailed", func(t testing.TB) {
		dir := t.TempDir()
		src := "package own\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) { missing() }\n"
		if err := errors.Join(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/own\n\ngo 1.22\n"), 0o600),
			os.WriteFile(filepath.Join(dir, "a_test.go"), []byte(src), 0o600)); err != nil {
			t.Fatal(err)
		}
		rep, err := own(t.Context(), dir)
		if err != nil || len(rep.Definitions) != 1 || len(rep.Definitions[0].Failed) != 0 ||
			len(rep.Definitions[0].OwnFailed) != 1 || !strings.HasPrefix(rep.Definitions[0].OwnFailed[0], "the package: ") {
			t.Errorf("own = %+v, %v; want the build failure in OwnFailed alone", rep, err)
		}
	})
}
