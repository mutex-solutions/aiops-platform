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

// runsMatrixStep says whether the check target of the Makefile, or the job test of
// ci.yml, whose bytes are b, runs matrixStep.
func runsMatrixStep(file string, b []byte) bool {
	within := map[bool][2]string{false: {"\ncheck:\n", "\x00"}, true: {"\n  test:\n", "\n  s1-suites:\n"}}[strings.HasSuffix(file, ".yml")]
	_, job, _ := strings.Cut(string(b), within[0])
	job, _, _ = strings.Cut(job, within[1])
	return strings.Contains(strings.ReplaceAll(job, "$$", "$"), matrixStep)
}

// The cells of S2b run in the test job, which is make check (ADR-063 decision 37: "the
// S2b cells of the failure matrix, in the `test` job"). The race tests of that job are
// short and skip the harness, so a step of its own runs it, held to the cells of one
// step by MATRIX_STEP. The s1-suites job still runs every cell of S1 and of S2b.
func TestTheTestJobRunsTheCellsOfS2b(t *testing.T) {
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
	for _, file := range []string{makefile, ciFile} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !runsMatrixStep(file, b) {
			t.Errorf("the test job of %s does not run %q", file, matrixStep)
		}
	}
}

// The files of the test job.
const (
	makefile = "../../Makefile"
	ciFile   = "../../.github/workflows/ci.yml"
)

// matrixStepMarks are the cases of TestTheMatrixStepIsReadAsACommand that fail until the
// guard of the step reads the commands of the check target and of the job test.
var matrixStepMarks = expectfail.Set{
	"a commented step in the check target": "the guard searches the text from the check target to the end of the Makefile",
	"a step in a target after check":       "the guard searches the text from the check target to the end of the Makefile",
	"a commented step in the test job":     "the guard searches the text of the test job",
	"a step in a job after the test job":   "the guard searches the text from the test job to the job s1-suites",
}

// The guard of the step of the cells of S2b reads what the test job runs: a step that is
// commented out, of make or of the shell, or that a target after check or a job after
// the job test runs, is not run by the test job (ADR-063 decision 37), and the guard
// refuses it.
func TestTheMatrixStepIsReadAsACommand(t *testing.T) {
	const (
		makeStep = "\tMATRIX_STEP=S2b go test -race -count=1 -run '^TestFailureMatrix$$' ./test/failure-matrix\n"
		ciStep   = "          MATRIX_STEP=S2b go test -race -count=1 -run '^TestFailureMatrix$' ./test/failure-matrix\n"
		ciJob    = "\n  later:\n    runs-on: ubuntu-latest\n    steps:\n      - run: |\n"
	)
	for _, tc := range []struct {
		name, file string
		edit       func(s string) string
	}{
		{"a commented step in the check target", makefile, func(s string) string {
			return strings.Replace(s, makeStep, "\t@# "+makeStep[1:], 1)
		}},
		{"a step in a target after check", makefile, func(s string) string {
			return strings.Replace(s, makeStep, "", 1) + "\nlater:\n" + makeStep
		}},
		{"a commented step in the test job", ciFile, func(s string) string {
			return strings.Replace(s, ciStep, "          true # "+ciStep[10:], 1)
		}},
		{"a step in a job after the test job", ciFile, func(s string) string {
			return strings.Replace(strings.Replace(s, ciStep, "", 1), "\n  s1-suites:\n", ciJob+ciStep+"\n  s1-suites:\n", 1)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			matrixStepMarks.Run(t, tc.name, func(t testing.TB) {
				b, err := os.ReadFile(tc.file)
				if err != nil {
					t.Fatal(err)
				}
				edited := tc.edit(string(b))
				if edited == string(b) || strings.Count(edited, "MATRIX_STEP=S2b go test") != 1 {
					t.Fatalf("%s: the edit of %s does not apply", tc.name, tc.file)
				}
				if runsMatrixStep(tc.file, []byte(edited)) {
					t.Errorf("%s: the guard reads %s as running %q", tc.name, tc.file, matrixStep)
				}
			})
		})
	}
}
