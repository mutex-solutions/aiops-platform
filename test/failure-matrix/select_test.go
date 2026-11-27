// SPDX-License-Identifier: Apache-2.0

package failurematrix

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The harness runs every cell whose step is S1 or S2b, and no cell of a later step
// (ADR-063 decision 20). The cells of S2b are the five that matrix.yaml marks: the row
// "Remote unreachable or handshake mismatch" in its four process columns, and the live
// recomposition of a disposer that passes its deadline. A mark of expectedToFail names
// a run of one of them: a cell of S1 is never expected to fail.
func TestHarnessSelectsS1AndS2b(t *testing.T) {
	for _, step := range []string{"S1", "S2b"} {
		if !selected(step) {
			t.Errorf("the harness does not run the cells of %s", step)
		}
	}
	for _, step := range []string{"S2a", "S3", "S4a", "S4b", "S5", "S6a", "S6b", "S7", "S8a", "S8b", "S9a", "S9b", "S10", boot.NotApplicable} {
		if selected(step) {
			t.Errorf("the harness runs the cells of %s", step)
		}
	}
	data, err := os.ReadFile(matrixPath)
	if err != nil {
		t.Fatal(err)
	}
	m, err := boot.ParseMatrix(matrixPath, data)
	if err != nil {
		t.Fatal(err)
	}
	_, rowIdx := rowsOf(m.Cells)
	var s2b []string
	for _, c := range m.Cells {
		for _, fault := range c.Fault {
			if c.Since == "S2b" {
				s2b = append(s2b, runID(rowIdx, c, fault))
			}
		}
	}
	want := []string{"11.1/stub-remote-hang", "11.2/stub-remote-hang", "11.3/stub-remote-hang", "11.4/stub-remote-hang",
		"20.3/stub-remote-ignore-deactivate"}
	if !slices.Equal(s2b, want) {
		t.Errorf("the runs of the cells of S2b are %q, want %q", s2b, want)
	}
	for _, id := range slices.Sorted(maps.Keys(expectedToFail)) {
		if !slices.Contains(s2b, id) {
			t.Errorf("the mark %q names no run of a cell of S2b", id)
		}
	}
}

// matrixStep is the step of the test job that runs the cells of S2b.
const matrixStep = "MATRIX_STEP=S2b go test -race -count=1 -run '^TestFailureMatrix$' ./test/failure-matrix\n"

// The cells of S2b run in the test job, which is make check (ADR-063 decision 37: "the
// S2b cells of the failure matrix, in the `test` job"). The race tests of that job are
// short and skip the harness, so a step of its own runs it, held to the cells of one
// step by MATRIX_STEP. The s1-suites job still runs every cell of S1 and of S2b.
func TestTheTestJobRunsTheCellsOfS2b(t *testing.T) {
	expectfail.Run(t, "the cells of S2b run in the s1-suites job alone, and the harness has no MATRIX_STEP", func(t testing.TB) {
		for step, want := range map[string][]string{"S2b": {"S2b"}, "S1": {"S1"}, "S3": nil, "": {"S1", "S2b"}} {
			t.Setenv("MATRIX_STEP", step)
			var got []string
			for _, since := range []string{"S1", "S2a", "S2b", "S3", "S4a"} {
				if selected(since) {
					got = append(got, since)
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("with MATRIX_STEP=%q the harness runs the cells of %q, want %q", step, got, want)
			}
		}
		for file, within := range map[string][2]string{
			"../../Makefile":                 {"\ncheck:\n", "\x00"},
			"../../.github/workflows/ci.yml": {"\n  test:\n", "\n  s1-suites:\n"},
		} {
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			_, job, _ := strings.Cut(string(b), within[0])
			job, _, _ = strings.Cut(job, within[1])
			if !strings.Contains(strings.ReplaceAll(job, "$$", "$"), matrixStep) {
				t.Errorf("the test job of %s does not run %q", file, matrixStep)
			}
		}
	})
}
