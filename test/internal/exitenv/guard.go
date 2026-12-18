// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"fmt"
	"regexp"
	"slices"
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

var pytestSummary = regexp.MustCompile(`(?m)^=+ (\d+) passed in .* =+$`)

// CheckPytestPassed holds the output of the generated Python test to one
// passed test at the exact node id of the generated test, and no skipped,
// failed or errored one. A zero exit status alone also admits a run whose only
// case was skipped (§4 (bs) 4; §4 (by)).
func CheckPytestPassed(out, node string) error {
	m := pytestSummary.FindAllStringSubmatch(out, -1)
	if len(m) != 1 || m[0][1] != "1" {
		return fmt.Errorf("pytest summary does not say 1 passed: %q", out)
	}
	for _, word := range []string{" skipped", " failed", " error", "no tests ran"} {
		if strings.Contains(out, word) {
			return fmt.Errorf("pytest output holds %q: %q", word, out)
		}
	}
	if node == "" {
		return fmt.Errorf("no generated test node id given: %q", out)
	}
	want := "PASSED " + node
	for line := range strings.Lines(out) {
		if strings.TrimRight(line, "\r\n") == want {
			return nil
		}
	}
	return fmt.Errorf("pytest -rA named no passed test %q: %q", node, out)
}

// DiffLines returns the entries added and removed between two sorted
// listings of a runtime's objects. A verify of remote code leaves the
// runtime as it found it: no container, network or unit image it pulled
// (§4 (bs) 5; ADR-061 decision 54, "What it leaves").
func DiffLines(before, after []string) (added, removed []string) {
	for _, s := range after {
		if !slices.Contains(before, s) {
			added = append(added, s)
		}
	}
	for _, s := range before {
		if !slices.Contains(after, s) {
			removed = append(removed, s)
		}
	}
	slices.Sort(added)
	slices.Sort(removed)
	return added, removed
}

// CheckRollbackRow holds the failed-generation line of row to the exact
// reason and, where the reason itself names no command, refuses any start
// command in the line. Row 5 of ADR-061 decision 52 holds no command for
// an instance that runs (§4 (bt) 5); row 3 keeps its command.
func CheckRollbackRow(errOut, row, reason string) error {
	marker := "row " + row + " fail: "
	for line := range strings.Lines(errOut) {
		i := strings.Index(line, marker)
		if i < 0 {
			continue
		}
		rest := line[i+len(marker):]
		if j := strings.Index(rest, "; rolled back to generation "); j >= 0 {
			rest = rest[:j]
		}
		rest = strings.TrimRight(rest, "\r\n")
		if rest != reason {
			return fmt.Errorf("row %s fail reason is %q, want %q", row, rest, reason)
		}
		if !strings.Contains(reason, `run "aiopsctl`) && strings.Contains(line, `run "aiopsctl`) {
			return fmt.Errorf("row %s fail line carries a start command: %q", row, line)
		}
		return nil
	}
	return fmt.Errorf("no failed row line for %s in %q", row, errOut)
}

// ImageGraphReads returns the paths of the image manifest, config or layer
// that the copies fixture's request log shows a GET for. A refusal of a
// rewritten manifest at check 5 must fetch none of them before it refuses
// (§4 (bt) 6; ADR-061 decision 54, "Before the steps").
func ImageGraphReads(log string, paths []string) []string {
	var got []string
	for line := range strings.Lines(log) {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "GET" {
			continue
		}
		for _, p := range paths {
			if f[1] == p && !slices.Contains(got, p) {
				got = append(got, p)
			}
		}
	}
	slices.Sort(got)
	return got
}

// CheckNoSessionOpened holds the D2 logs to no session stream: the Go
// host observed the end of the connection with incompatible majors and
// logged no end of a session, and the kernel log records the proxy
// failing the handshake for no common major with no activation or session
// step and no lost session. ADR-041 decision 3, its note of 2026-12-14
// (G5-D39); §4 (bt) 4.
func CheckNoSessionOpened(instanceLog, kernelLog string) error {
	if strings.Contains(instanceLog, "the kernel ended the session") {
		return fmt.Errorf("the instance log records a session that the kernel ended")
	}
	for _, mark := range []string{"step=activate", "step=session", "step=update config",
		"the session with a remote instance was lost", "the remote session closed"} {
		if strings.Contains(kernelLog, mark) {
			return fmt.Errorf("the kernel log holds %q, evidence of a session", mark)
		}
	}
	const failed = "the handshake or the session with a remote instance failed: the proxy fails"
	for line := range strings.Lines(kernelLog) {
		if strings.Contains(line, failed) && strings.Contains(line, "step=handshake") &&
			strings.Contains(line, "no common major") && strings.Contains(line, "[0]") && strings.Contains(line, "[7]") {
			return nil
		}
	}
	return fmt.Errorf("the kernel log shows no handshake failure at step=handshake for no common major")
}
