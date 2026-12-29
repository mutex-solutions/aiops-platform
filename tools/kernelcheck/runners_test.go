// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// temporary is where the longer jobs run: on the runners of the variable, but never for a pull request of a fork or
// of a bot, whoever pushed to it last.
const temporary = "${{ (github.event_name == 'push' || github.event_name == 'merge_group' || (github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository && !endsWith(github.event.pull_request.user.login, '[bot]'))) && vars.CI_RUNNER || 'ubuntu-24.04' }}"

// nested is where a job runs that starts a virtual machine of its own.
var nested = strings.Replace(temporary, "vars.CI_RUNNER ", "vars.CI_RUNNER_KVM ", 1)

// ADR-064 decision 55, its notes on the temporary runners: a job runs on them by one expression, or on
// ubuntu-24.04, and one with a virtual machine of its own on those that may start one. The two jobs of the race
// tests run the packages that one pattern takes and those that it leaves.
func TestEachJobHasItsRunner(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, _ := strings.Cut(string(b), "\njobs:\n")
	names := regexp.MustCompile(`(?m)^  ([a-z0-9-]+):$`).FindAllStringSubmatch(jobs, -1)
	if len(names) < 20 {
		t.Fatalf("%d jobs are read", len(names))
	}
	for _, n := range names {
		job := jobBlock(t, string(b), n[1])
		on := regexp.MustCompile(`(?m)^    runs-on: (.*)$`).FindStringSubmatch(job)
		if on == nil || on[1] != "ubuntu-24.04" && on[1] != temporary && on[1] != nested {
			t.Errorf("%s runs on %q", n[1], on)
		} else if (on[1] == nested) != strings.Contains(job, "/dev/kvm") {
			t.Errorf("%s runs on %q; the runners of CI_RUNNER_KVM are for the jobs with a virtual machine of their own, and for all of them", n[1], on[1])
		}
	}
	for job, want := range map[string]string{
		"race":      `go test -race -short -count=1 -timeout 30m $(go list ./... | grep -vE "$RACE_LONG" | grep -v '/plugins/operations/internal/operations$')`,
		"race-long": `go test -race -short -count=1 -timeout 30m -p 1 $(go list ./... | grep -E "$RACE_LONG")`,
	} {
		if all := commandsOf(t, "../../.github/workflows/ci.yml", "  "+job+":"); !slices.Contains(all, want) {
			t.Errorf("the job %s runs %q, and not %q", job, all, want)
		}
	}
}
