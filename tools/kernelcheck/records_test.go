// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The archive checkouts that run make check have no Git history. Hold the published
// measurements to the archived trees, not to the changing size of the current SDK.
func TestPythonFixtureLineRecord(t *testing.T) {
	do := func(t testing.TB) {
		// kernelcheck lines: 2,825 at 1feaf061, +21 for the second Hello at b8591bb6,
		// then 115 and 22 for the two files of the fixture at a13423dc.
		count := regexp.MustCompile(`\b[0-9],[0-9]{3}\b`)
		for _, record := range []struct {
			file, start, end string
		}{
			{"adr/ADR-063-s2b-scope.md", "the fixture of `aiops-sdk`'s tests", "provisional cap"},
			{"adr/ADR-063-s2b-scope.md", "the first confirmation round of group 4: the count", "`a13423dc`"},
			{"design/s2b-report.md", "**ADR-063 decision 36, the line budgets", "`a13423dc`"},
		} {
			b, err := os.ReadFile(filepath.Join("..", "..", "docs", record.file))
			if err != nil {
				t.Fatal(err)
			}
			_, tail, found := strings.Cut(strings.Join(strings.Fields(string(b)), " "), record.start)
			row, _, ended := strings.Cut(tail, record.end)
			if got := count.FindString(row); !found || !ended || got != "2,983" {
				t.Errorf("%s: the fixture at a13423dc measures %q; want 2,983 lines", record.file, got)
			}
		}
	}
	do(t)
}

// Only jobs that prepare the pinned interpreter need the extra five minutes for it.
func TestRuntimeJobBudgets(t *testing.T) {
	do := func(t testing.TB) {
		file := "../../.github/workflows/ci.yml"
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var ci struct {
			Jobs map[string]struct {
				Timeout int `yaml:"timeout-minutes"`
			}
		}
		if err := yaml.Unmarshal(b, &ci); err != nil {
			t.Fatal(err)
		}
		for job, minutes := range map[string]int{"builder": 60, "remote-runtime": 120} {
			if !slices.Contains(commandsOf(t, file, "  "+job+":"), "make "+job) {
				t.Errorf("job %s does not run its target", job)
			}
			if got := ci.Jobs[job].Timeout; got != minutes {
				t.Errorf("%s timeout = %d, want %d minutes without python-env", job, got, minutes)
			}
		}
	}
	do(t)
}

// ADR-054 decision 49 requires the template job itself to check the licence
// texts. Running the notice tests in the root module's short suite is not enough.
func TestTemplatesJobRunsTheNoticeTests(t *testing.T) {
	do := func(t testing.TB) {
		if !slices.Contains(commandsOf(t, "../../.github/workflows/ci.yml", "  templates:"), "make templates") {
			t.Error("the templates job does not run make templates")
		}
		var selectors []*regexp.Regexp
		run := regexp.MustCompile(`\bgo test .*?-run '([^']+)' ./internal/authoring\b`)
		for _, cmd := range commandsOf(t, "../../Makefile", "templates:") {
			if m := run.FindStringSubmatch(cmd); m != nil {
				selectors = append(selectors, regexp.MustCompile(m[1]))
			}
		}
		for _, name := range []string{"TestTemplateJob", "TestPythonTemplateNotices", "TestPythonPipNoticeNamesItsMember",
			"TestPythonPipNoticeCarriesTheVendorTexts", "TestPythonExampleMatchesTheTemplate"} {
			if !slices.ContainsFunc(selectors, func(re *regexp.Regexp) bool { return re.MatchString(name) }) {
				t.Errorf("make templates does not select %s", name)
			}
		}
	}
	expectfail.Run(t, "make templates selects the CLI case but not the notice checks", do)
}
