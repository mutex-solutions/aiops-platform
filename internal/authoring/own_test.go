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
}

// stubGoTest puts a go command on PATH that prints the recorded go test -json stream in
// testdata/<file>, so that own reads a stream of several packages without running go.
func stubGoTest(t testing.TB, file string) {
	t.Helper()
	stream, err := filepath.Abs(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nexec cat '" + strings.ReplaceAll(stream, "'", `'\''`) + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Step 4 names each package of the plugin's own tests that does not build, with the
// first compile diagnostic of that package, and not one line for all packages and none
// once a test failed (§4 (bw) A1, A2; ADR-061 decision 47, its note of 2026-12-15).
func TestStep4NamesEachPackageThatDoesNotBuild(t *testing.T) {
	stubGoTest(t, "own_two_build_failures.json")
	ctx := t.Context()
	want := []string{
		"the package: a/a_test.go:5:28: undefined: missingA",
		"the package: b/b_test.go:5:28: undefined: missingB",
	}
	rep, err := own(ctx, t.TempDir())
	if err != nil || len(rep.Definitions) != 1 || !slices.Equal(rep.Definitions[0].OwnFailed, want) {
		t.Errorf("own = %+v, %v; want the build failures %q", rep, err, want)
	}
}

// A package that does not build is named with its diagnostic beside a failed test of
// another package (§4 (bw) A1, A2; ADR-061 decision 47, its note of 2026-12-15).
func TestStep4NamesABuildFailureBesideAFailedTest(t *testing.T) {
	stubGoTest(t, "own_test_and_build_failures.json")
	ctx := t.Context()
	want := []string{
		"the package: b/b_test.go:5:28: undefined: missingB",
		"TestA (a_test.go:5: the reason)",
	}
	rep, err := own(ctx, t.TempDir())
	if err != nil || len(rep.Definitions) != 1 || !slices.Equal(rep.Definitions[0].OwnFailed, want) {
		t.Errorf("own = %+v, %v; want the build failure and the test failure %q", rep, err, want)
	}
}

// Step 4 names the first failed subtest with the line that subtest logged, not the
// earlier line of a passing sibling (§4 (cb); §4 (aq) 23; ADR-061 decision 47).
func TestStep4NamesFailedSiblingNotPassedSiblingLog(t *testing.T) {
	expectfail.Run(t, "step 4 attaches a passing sibling's log line to the failed subtest: §4 (cb) fixes it", func(t testing.TB) {
		stubGoTest(t, "own_sibling_failure.json")
		want := []string{
			"TestSibling/bad (sib_test.go:20: the bound of bad)",
			"TestSilentSibling/bad",
		}
		rep, err := own(t.Context(), t.TempDir())
		if err != nil || len(rep.Definitions) != 1 || !slices.Equal(rep.Definitions[0].OwnFailed, want) {
			t.Errorf("own = %+v, %v; want %q", rep, err, want)
		}
	})
}

// Step 4 keeps identically named tests of different packages apart, in their first
// failed subtest and its line (§4 (cb); §4 (aq) 23; ADR-061 decision 47).
func TestStep4KeepsSameNamedTestsApartByPackage(t *testing.T) {
	expectfail.Run(t, "step 4 mixes identically named tests across packages: §4 (cb) fixes it", func(t testing.TB) {
		stubGoTest(t, "own_duplicate_names.json")
		want := []string{
			"TestSame/bad (a_test.go:12: failure in a)",
			"TestSame/other (b_test.go:24: failure in b)",
		}
		rep, err := own(t.Context(), t.TempDir())
		if err != nil || len(rep.Definitions) != 1 || !slices.Equal(rep.Definitions[0].OwnFailed, want) {
			t.Errorf("own = %+v, %v; want %q", rep, err, want)
		}
	})
}
