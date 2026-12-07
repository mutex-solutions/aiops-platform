// SPDX-License-Identifier: Apache-2.0

package deftest

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// Ran records a suite that ran into the directory that RecordVar names, the
// record that the release build and step 5 of plugin check attest (ADR-060 decisions 18
// and 50): the directory of the package, the definition and the halves. With no
// directory it records nothing, and neither a suite that skipped nor one with a case
// that skipped is recorded.
func TestRanRecordsWhatRan(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(RecordVar, "")
	t.Run("no directory", func(t *testing.T) { Ran(t, "echoers", Half(true)) })
	t.Setenv(RecordVar, dir)
	t.Run("ran", func(t *testing.T) {
		r := Ran(t, "echoers", Half(false))
		r.Run(t, "a case", func(t *testing.T) {})
	})
	t.Run("skipped", func(t *testing.T) { Ran(t, "echoers", Half(true)); t.Skip("a suite that skipped is not recorded") })
	t.Run("a case skipped", func(t *testing.T) {
		r := Ran(t, "echoers", Half(true))
		r.Run(t, "a case that ran", func(t *testing.T) {})
		r.Run(t, "a case that skipped", func(t *testing.T) { t.Skip("a suite with a case that skipped is not recorded") })
	})
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("records %v, %v; want one", files, err)
	}
	wd, err := os.Getwd()
	b, rerr := os.ReadFile(files[0])
	var got []string
	if err != nil || rerr != nil || json.Unmarshal(b, &got) != nil || !slices.Equal(got, []string{wd, "echoers", "obligations"}) {
		t.Errorf("the record %s (%v, %v); want the package's directory %s, echoers and obligations", b, err, rerr, wd)
	}
}

// A suite whose test failed is not recorded, whether a case of it or the test itself
// failed, so nothing attests it (s2b-report §4 (u)). Each failing test runs in a second
// process of the test binary under RecordVar, as expectfail.Test runs a marked suite,
// where its failure fails no go test of this one.
func TestRanRecordsNoSuiteThatFailed(t *testing.T) {
	const child = "AIOPS_DEFTEST_FAILED"
	switch os.Getenv(child) {
	case "a case":
		r := Ran(t, "echoers", Half(false))
		r.Run(t, "a case that fails", func(t *testing.T) { t.Error("the case fails") })
		return
	case "the test":
		r := Ran(t, "echoers", Half(false))
		r.Run(t, "a case that passes", func(t *testing.T) {})
		t.Error("the test fails")
		return
	}
	expectfail.Run(t, "Ran records a suite that ran and failed", func(t testing.TB) {
		for _, failed := range []string{"a case", "the test"} {
			dir := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=^TestRanRecordsNoSuiteThatFailed$", "-test.count=1")
			cmd.Env = append(os.Environ(), RecordVar+"="+dir, child+"="+failed)
			out, _ := cmd.CombinedOutput()
			files, err := filepath.Glob(filepath.Join(dir, "ran-*.json"))
			if code := cmd.ProcessState.ExitCode(); code != 1 || err != nil || len(files) != 0 {
				t.Errorf("%s failed: exit %d, records %v (%v); want exit 1 and none\n%s", failed, code, files, err, out)
			}
		}
	})
}
