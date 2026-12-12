// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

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
	expectfail.Run(t, "the fixture record omits the second Hello change", do)
}
