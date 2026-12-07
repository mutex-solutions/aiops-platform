// SPDX-License-Identifier: Apache-2.0

package expectfail_test

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// Case is the mark of one case of a suite run through conformance.Run, by the name that
// the suite gives it (ADR-063 decision 29), so the other cases of the suite keep running
// in place. A marked case runs alone in a second process of the test binary and is
// skipped in the first: one that fails there is skipped with the log of its failure and
// why it was expected, and one that passes fails, saying to remove the mark. A case that
// is not marked runs in place.
func TestTheCaseFormMarksACaseOfASuite(t *testing.T) {
	expectfail.Run(t, "the case form of the mark is a stub that lets the case run in place", func(t testing.TB) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSuiteWithMarkedCases$", "-test.count=1", "-test.v")
		cmd.Env = append(os.Environ(), "EXPECTFAIL_SELF_TEST=1")
		raw, _ := cmd.CombinedOutput()
		out := string(raw)
		for name, want := range map[string]string{"a_case_that_fails": "SKIP", "a_case_that_passes": "FAIL", "a_case_not_marked": "PASS"} {
			if !regexp.MustCompile(`(?m)^\s*--- ` + want + `: TestSuiteWithMarkedCases/` + name + ` `).MatchString(out) {
				t.Errorf("the case %s did not end as %s:\n%s", name, want, out)
			}
		}
		for _, text := range []string{
			"expected to fail (the suite is not passed yet): it fails", "the case fails",
			"marked expected to fail (the suite is not passed yet) and it passes: remove the mark",
		} {
			if !strings.Contains(out, text) {
				t.Errorf("the output holds no %q:\n%s", text, out)
			}
		}
	})
}
