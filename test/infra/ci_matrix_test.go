// SPDX-License-Identifier: Apache-2.0

package infra

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The full run has a turn for each provider in the Makefile and a job for each in its workflow,
// and step X5 of the exit has a job for each in ci.yml.
func TestCIMatrixIsTheProviderList(t *testing.T) {
	list, workflows := strings.Join(Providers(), " "), filepath.Join("..", "..", ".github", "workflows")
	matrix := "\n        provider: [" + strings.ReplaceAll(list, " ", ", ") + "]\n"
	for _, c := range []struct{ file, job, want string }{
		{filepath.Join("..", "..", "Makefile"), "", "\nS3_PROVIDERS := " + list + "\n"},
		{filepath.Join(workflows, "restart-full.yml"), "providers", matrix},
		{filepath.Join(workflows, "ci.yml"), "s3-exit-restart", matrix},
	} {
		data, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if c.job != "" {
			_, text, _ = strings.Cut(text, "\n  "+c.job+":\n")
			for i := range len(text) - 3 { // up to the next job
				if text[i] == '\n' && text[i+1:i+3] == "  " && text[i+3] != ' ' && text[i+3] != '#' && text[i+3] != '\n' {
					text = text[:i+1]
					break
				}
			}
		}
		if !strings.Contains(text, c.want) {
			t.Errorf("%s has no line %q in %q", c.file, strings.TrimSpace(c.want), c.job)
		}
	}
}

// make expands the right side of := and the names on the line of a rule while it reads the file, so
// a variable that a later line sets is empty there: CHARTS_DIR was "/charts" that way.
func TestTheMakefileReadsNoVariableThatALaterLineSets(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	sets := regexp.MustCompile(`^(?:export )?([A-Za-z_][\w.-]*)\s*[:?+]?=|^define (\w+)`)
	now, names := regexp.MustCompile(`^(?:export )?[\w.-]+\s*:=|^[^\t#=]*:(?:[^=]|$)`), regexp.MustCompile(`\$[({]([\w.-]+)[)}]`)
	lines, set := strings.Split(string(data), "\n"), map[string]int{}
	for i, l := range lines {
		if m := sets.FindStringSubmatch(l); m != nil && set[m[1]+m[2]] == 0 {
			set[m[1]+m[2]] = i + 1
		}
	}
	for i, l := range lines {
		if !now.MatchString(l) {
			continue
		}
		for _, m := range names.FindAllStringSubmatch(l, -1) {
			if set[m[1]] > i+1 {
				t.Errorf("line %d reads %s, which line %d sets: %s", i+1, m[1], set[m[1]], l)
			}
		}
	}
}
