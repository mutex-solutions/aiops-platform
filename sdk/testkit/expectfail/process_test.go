// SPDX-License-Identifier: Apache-2.0

package expectfail

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// selfEnv is set in the process that runs the three marked tests below; in every other
// run of the test binary they do nothing. They call Test with no package name, so the
// report of make check, which reads the marks of the repository, does not count them.
const selfEnv = "EXPECTFAIL_SELF_TEST"

const whyT = "the suite is not passed yet"

// suite stands for a conformance suite: it takes a *testing.T and runs its cases as
// subtests, which a testing.TB cannot.
func suite(t *testing.T, fail bool) {
	t.Run("case", func(t *testing.T) {
		if fail {
			t.Fatal("the case fails")
		}
	})
}

func TestMarkedSuiteThatFails(t *testing.T) {
	if os.Getenv(selfEnv) != "" {
		Test(t, whyT, func(t *testing.T) { suite(t, true) })
	}
}

func TestMarkedSuiteThatPasses(t *testing.T) {
	if os.Getenv(selfEnv) != "" {
		Test(t, whyT, func(t *testing.T) { suite(t, false) })
	}
}

func TestMarkedSuiteThatPanics(t *testing.T) {
	if os.Getenv(selfEnv) != "" {
		Test(t, whyT, func(*testing.T) { panic("the suite panics") })
	}
}

// caseSuite stands for a suite whose subject marks two of its cases by name, as the
// subject's mount calls Case with the t of each case: one that fails, one that passes,
// and one, not marked, that passes.
func TestSuiteWithMarkedCases(t *testing.T) {
	if os.Getenv(selfEnv) == "" {
		return
	}
	marks := Set{"a case that fails": whyT, "a case that passes": whyT}
	for name, fail := range map[string]bool{"a case that fails": true, "a case that passes": false, "a case not marked": false} {
		t.Run(name, func(t *testing.T) {
			marks.Case(t)
			t.Log("the case runs")
			if fail {
				t.Fatal("the case fails")
			}
		})
	}
}

// Test is the mark of a body that needs a *testing.T, as a suite run through
// conformance.Run does (ADR-063 decision 29). The body runs in a second process of the
// test binary. A suite that fails there does not fail the test that carries the mark,
// and the log says that the failure was expected, why, and what failed. A suite that
// passes fails the test, which says to remove the mark. A panic is no failure that was
// expected: it fails the test.
func TestTheProcessFormMarksASuiteRun(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestMarkedSuiteThat", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), selfEnv+"=1")
	raw, _ := cmd.CombinedOutput()
	out := string(raw)
	for name, want := range map[string]string{
		"TestMarkedSuiteThatFails":  "PASS",
		"TestMarkedSuiteThatPasses": "FAIL",
		"TestMarkedSuiteThatPanics": "FAIL",
	} {
		if !regexp.MustCompile(`(?m)^--- ` + want + `: ` + name + ` `).MatchString(out) {
			t.Errorf("%s did not end as %s:\n%s", name, want, out)
		}
	}
	for _, text := range []string{
		"expected to fail (" + whyT + "): it fails", "the case fails",
		"marked expected to fail (" + whyT + ") and it passes: remove the mark",
		"the suite panics",
	} {
		if !strings.Contains(out, text) {
			t.Errorf("the output holds no %q:\n%s", text, out)
		}
	}
}
