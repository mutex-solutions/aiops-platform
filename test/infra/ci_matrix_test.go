// SPDX-License-Identifier: Apache-2.0

package infra

import (
	"os"
	"path/filepath"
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
