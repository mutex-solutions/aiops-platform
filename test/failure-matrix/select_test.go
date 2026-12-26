// SPDX-License-Identifier: Apache-2.0

package failurematrix

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// The harness runs every cell whose step is S1, S2b, S3 or S5, and no cell of a later step
// (ADR-063 decision 20; ADR-064 decision 40; ADR-066, P21). The cells of S2b are the five that
// matrix.yaml marks: the row "Remote unreachable or handshake mismatch" in its four
// process columns, and the live recomposition of a disposer that passes its deadline.
// The cells of S3 are the four process columns of "`kernel-db` unreachable" (ADR-064
// decision 8), those of S5 are three of a policy provider, four of a gate listener that is
// away and four of a listener that errors, and those of S8a the seven of an agent: a remote
// instance that is disabled, a harness that is not ACTIVE and a worker that is killed. A mark of
// expectedToFail names a run of one of the cells of S2b, S3, S5 or S8a: a cell of S1 is never
// expected to fail.
func TestHarnessSelectsTheStepsThatAreBuilt(t *testing.T) {
	t.Setenv("MATRIX_STEP", "")
	for _, step := range []string{"S1", "S2b", "S3", "S5", "S8a"} {
		if !selected(step) {
			t.Errorf("the harness does not run the cells of %s", step)
		}
	}
	for _, step := range []string{"S2a", "S4a", "S4b", "S6a", "S6b", "S7", "S8b", "S9a", "S9b", "S10", boot.NotApplicable} {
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
	var s2b, s3, s5, s8a []string
	for _, c := range m.Cells {
		for _, fault := range c.Fault {
			if c.Since == "S2b" {
				s2b = append(s2b, runID(rowIdx, c, fault))
			}
			if c.Since == "S3" {
				s3 = append(s3, runID(rowIdx, c, fault))
			}
			if c.Since == "S5" {
				s5 = append(s5, runID(rowIdx, c, fault))
			}
			if c.Since == "S8a" {
				s8a = append(s8a, runID(rowIdx, c, fault))
			}
		}
	}
	want := []string{"11.1/stub-remote-hang", "11.2/stub-remote-hang", "11.3/stub-remote-hang", "11.4/stub-remote-hang",
		"20.3/stub-remote-ignore-deactivate"}
	if !slices.Equal(s2b, want) {
		t.Errorf("the runs of the cells of S2b are %q, want %q", s2b, want)
	}
	want = []string{"8.2/fail-apply", "8.3/fail-apply", "8.4/fail-apply", "10.1", "10.2", "10.3", "10.4", "16.1", "16.2", "16.3", "16.4"}
	if !slices.Equal(s5, want) {
		t.Errorf("the runs of the cells of S5 are %q, want %q", s5, want)
	}
	want = []string{"12.3", "14.1", "14.3", "14.4", "14.5", "15.4", "15.5"}
	if !slices.Equal(s8a, want) {
		t.Errorf("the runs of the cells of S8a are %q, want %q", s8a, want)
	}
	for _, id := range slices.Sorted(maps.Keys(expectedToFail)) {
		if !slices.Contains(slices.Concat(s2b, s3, s5, s8a), id) {
			t.Errorf("the mark %q names no run of a cell of S2b, S3, S5 or S8a", id)
		}
	}
}

// matrixStep is the step of the test job that runs the cells of S2b.
const matrixStep = "MATRIX_STEP=S2b go test -race -count=1 -run '^TestFailureMatrix$' ./test/failure-matrix"

// runsMatrixStep says whether the check target of the Makefile, or the job test of
// ci.yml, whose bytes are b, runs matrixStep as a command of its own, as the commands of
// the tests of tools/kernelcheck read them: a line of the recipe of the target, or of the
// job up to the next key at the indent of a job, that is the step alone once make's $$ is
// read as $ and the prefix @ of a recipe line, or the key of a step that runs it, is
// removed. A comment of make or of the shell runs nothing, and is no such line.
func runsMatrixStep(file string, b []byte) bool {
	lines := strings.Split(strings.ReplaceAll(string(b), "$$", "$"), "\n")
	if strings.HasSuffix(file, ".yml") {
		start, in := "  test:", func(l string) bool { return !regexp.MustCompile(`^  [^ #]`).MatchString(l) }
		i := slices.Index(lines, start)
		if i < 0 {
			return false
		}
		for _, l := range lines[i+1:] {
			if !in(l) {
				break
			}
			if l = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(l), "- "), "run: "); strings.TrimPrefix(l, "@") == matrixStep {
				return true
			}
		}
		return false
	}
	scans := []string{"check:", "check-steps:"}
	for _, start := range scans {
		i := slices.Index(lines, start)
		if i < 0 {
			continue
		}
		for _, l := range lines[i+1:] {
			if !strings.HasPrefix(l, "\t") {
				break
			}
			if l = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(l), "- "), "run: "); strings.TrimPrefix(l, "@") == matrixStep {
				return true
			}
		}
	}
	return false
}

// The cells of S2b run in the test job, which is make check (ADR-063 decision 37: "the
// S2b cells of the failure matrix, in the `test` job"). The race tests of make check are
// short and skip the harness, so a step of its own runs it, held to the cells of one
// step by MATRIX_STEP. The s1-suites job still runs every cell of S1 and of S2b.
func TestTheTestJobRunsTheCellsOfS2b(t *testing.T) {
	for step, want := range map[string][]string{"S2b": {"S2b"}, "S1": {"S1"}, "S3": {"S3"}, "S5": {"S5"}, "S8a": {"S8a"}, "": {"S1", "S2b", "S3", "S5", "S8a"}} {
		t.Setenv("MATRIX_STEP", step)
		var got []string
		for _, since := range []string{"S1", "S2a", "S2b", "S3", "S4a", "S5", "S8a"} {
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
	}
}
