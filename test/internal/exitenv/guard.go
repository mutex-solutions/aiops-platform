// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"fmt"
	"strings"
)

// CheckRemoteGoMod holds the generated remote Go module before go mod tidy
// to the five SDK modules it requires directly at version, with no replace
// (ADR-063 decisions 27 and 60).
func CheckRemoteGoMod(mod, version string) error {
	if strings.Contains(mod, "replace") {
		return fmt.Errorf("the remote module has a replace line")
	}
	for _, sub := range []string{"", "/kernel", "/remote", "/remotehost", "/testkit"} {
		want := "github.com/mutex-solutions/aiops-platform/sdk" + sub + " " + version + "\n"
		if !strings.Contains(mod, want) {
			return fmt.Errorf("the remote module requires no github.com/mutex-solutions/aiops-platform/sdk%s %s", sub, version)
		}
	}
	return nil
}

// RunnerOutcomes reads the PASS, FAIL and SKIP outcomes of the suite cases
// TestSuites/<definition>/<id> from the output of the remote runner, framed
// by test2json or plain (remotesuite.Main). A filtered run has no entry for
// a case it did not select.
func RunnerOutcomes(out string) map[string]string {
	got := map[string]string{}
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(strings.TrimPrefix(line, "\x16"))
		for _, outcome := range []string{"PASS", "FAIL", "SKIP"} {
			rest, ok := strings.CutPrefix(line, "--- "+outcome+": ")
			if !ok {
				continue
			}
			name, _, _ := strings.Cut(rest, " ")
			id, ok := strings.CutPrefix(name, "TestSuites/")
			if !ok {
				continue
			}
			got[id] = outcome
		}
	}
	return got
}

// CheckRunnerOutcomes holds the remote runner output to each passed and each
// failed case of a definition. An absent case, as one a filter left out,
// and one skipped both fail it; passes shown by the runner are required
// positive evidence and are never reported as failure lines.
func CheckRunnerOutcomes(out, definition string, pass, fail []string) error {
	got := RunnerOutcomes(out)
	for _, id := range pass {
		name := definition + "/" + id
		if o, ok := got[name]; !ok || o != "PASS" {
			return fmt.Errorf("%s: outcome %q, want PASS in the runner output", name, o)
		}
	}
	for _, id := range fail {
		name := definition + "/" + id
		if o, ok := got[name]; !ok || o != "FAIL" {
			return fmt.Errorf("%s: outcome %q, want FAIL in the runner output", name, o)
		}
	}
	return nil
}
