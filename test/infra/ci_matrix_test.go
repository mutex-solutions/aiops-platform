// SPDX-License-Identifier: Apache-2.0

package infra

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The full run has a turn for each provider in the Makefile and a job for each in its workflow,
// and step X5 of the exit has a job in ci.yml for each two that follow each other, on one build of the
// test release.
func TestCIMatrixIsTheProviderList(t *testing.T) {
	list, workflows := strings.Join(Providers(), " "), filepath.Join("..", "..", ".github", "workflows")
	var jobs []string
	for two := range slices.Chunk(Providers(), 2) {
		jobs = append(jobs, strings.Join(two, " "))
	}
	matrix := "\n        provider: [" + strings.ReplaceAll(list, " ", ", ") + "]\n"
	for _, c := range []struct{ file, job, want string }{
		{filepath.Join("..", "..", "Makefile"), "", "\nS3_PROVIDERS := " + list + "\n"},
		{filepath.Join(workflows, "restart-full.yml"), "providers", matrix},
		{filepath.Join(workflows, "ci.yml"), "s3-exit-restart", "\n        providers: [" + strings.Join(jobs, ", ") + "]\n"},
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

// A run takes one provider, some that it is given, one after the other, or each of them, and none
// that is no provider.
func TestTheProvidersOfARestartRun(t *testing.T) {
	for given, want := range map[string][]string{"": Providers(), "limiter": {"limiter"}, "limiter blob-s3": {"limiter", "blob-s3"}} {
		if _, got, err := restartsOf(func(name string) string {
			return map[string]string{"AIOPS_RESTART_PROVIDER": given}[name]
		}); err != nil || !slices.Equal(got, want) {
			t.Errorf("AIOPS_RESTART_PROVIDER=%q runs %q, %v; want %q", given, got, err, want)
		}
	}
	if _, got, err := restartsOf(func(string) string { return "limiter nobody" }); err == nil {
		t.Errorf("a run takes %q", got)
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
