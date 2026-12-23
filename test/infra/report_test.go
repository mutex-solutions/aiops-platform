// SPDX-License-Identifier: Apache-2.0

package infra

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The exit report of S3 is the record on which the step closes, so what it cites has to be
// there: each test, each case of a suite and each file that it names in backquotes, and each
// file that it links.
func TestReportNamesRealTests(t *testing.T) {
	root := filepath.Join("..", "..")
	report := read(t, root, "docs/design/s3-report.md")
	tests, suites := map[string][]byte{}, map[string][]byte{} // the sources, by directory
	for _, dir := range []string{"boot", "cmd", "dist", "examples", "internal", "loader", "plugins", "python", "sdk", "templates", "test", "tools"} {
		if err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || filepath.Ext(path) != ".go" {
				return err
			}
			data, err := os.ReadFile(path)
			at := filepath.Dir(path)
			if strings.HasSuffix(path, "_test.go") {
				tests[at] = append(tests[at], data...)
			}
			if filepath.Base(at) == "conformance" {
				suites[at] = append(suites[at], data...)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	// there says whether one directory has the test and a literal for each part of the
	// subtest, which may stand beside others in one, as an id of a list.
	there := func(name string) bool {
		parts := strings.Split(name, "/")
		for _, data := range tests {
			found := bytes.Contains(data, []byte("\nfunc "+parts[0]+"("))
			for _, p := range parts[1:] {
				found = found && regexp.MustCompile(`["/ ]`+regexp.QuoteMeta(p)+`["/ :]`).Match(data)
			}
			if found {
				return true
			}
		}
		return false
	}
	test, suite := regexp.MustCompile(`^Test[A-Z]\w*(/[\w.-]+)*$`), regexp.MustCompile(`^([a-z]+)\.[OG]\d+$`)
	file := regexp.MustCompile(`^[\w.-]+(/[\w.-]+)+\.(go|py|sh|yml|yaml|md|sql|json|jsonl)$|^(Makefile|README\.md|NOTICE)$`)
	named := 0
	for _, m := range regexp.MustCompile("`([^`\n]+)`").FindAllSubmatch(report, -1) {
		switch name := string(m[1]); {
		case test.MatchString(name):
			if named++; !there(name) {
				t.Errorf("%s is no test of the repository", name)
			}
		case suite.MatchString(name):
			dir := filepath.Join(root, "sdk", "def", suite.FindStringSubmatch(name)[1], "v0", "conformance")
			if named++; !bytes.Contains(suites[dir], []byte(`"`+name+" ")) {
				t.Errorf("%s is no case of a suite", name)
			}
		case file.MatchString(name):
			if _, err := os.Stat(filepath.Join(root, name)); err != nil {
				t.Errorf("%s is no file of the repository", name)
			}
		}
	}
	if named < 200 {
		t.Errorf("the report names %d tests: it is not read", named)
	}
	for _, m := range regexp.MustCompile(`\]\((\.[^)#]+)`).FindAllSubmatch(report, -1) {
		if _, err := os.Stat(filepath.Join(root, "docs", "design", string(m[1]))); err != nil {
			t.Errorf("the link %s leads nowhere", m[1])
		}
	}
}

// Every decision of ADR-064 has one row, with a status of the vocabulary and its evidence
// (decision 47), and every group of cases of decision 43 has rows that each name a test
// (decision 43: "Each has a test that fails on its base").
func TestReportCoversEveryDecision(t *testing.T) {
	root := filepath.Join("..", "..")
	report, adr := string(read(t, root, "docs/design/s3-report.md")), string(read(t, root, "docs/adr/ADR-064-s3-scope.md"))
	status := regexp.MustCompile(`^\*\*(met|met with a recorded exception|decided under the delegation|superseded)\*\*$`)
	next := 1
	for _, cells := range table(section(t, report, "### 1.2 ")) {
		if n, err := strconv.Atoi(cells[0]); err != nil || n != next {
			t.Errorf("the row of decision %q stands where that of %d has to", cells[0], next)
		}
		next++
		if len(cells) != 3 || !status.MatchString(cells[1]) || len(cells[2]) < 40 {
			t.Errorf("decision %s has the status %q and the evidence %q", cells[0], cells[1], cells[len(cells)-1])
		}
	}
	if next != 56 {
		t.Errorf("the table ends before decision %d of 55", next)
	}
	_, cases, _ := strings.Cut(adr, "\n43. **The other refusals and proofs are cases")
	cases, _, _ = strings.Cut(cases, "\n### ")
	rows := map[string]int{}
	for _, cells := range table(section(t, report, "### 4.2 ")) {
		rows[cells[0]]++
		if !regexp.MustCompile("`(Test[A-Z]|[a-z]+\\.[OG]\\d)").MatchString(cells[len(cells)-1]) {
			t.Errorf("the case %q of decision 43 names no test", cells[1])
		}
	}
	heads := regexp.MustCompile(`(?m)^    - (.+?): `).FindAllStringSubmatch(cases, -1)
	if len(heads) != 14 {
		t.Errorf("decision 43 has %d groups of cases: 14 were read", len(heads))
	}
	for _, h := range heads {
		if rows[h[1]] == 0 {
			t.Errorf("no row has the cases %q of decision 43", h[1])
		}
		delete(rows, h[1])
	}
	for h := range rows {
		t.Errorf("the rows of %q are of no group of decision 43", h)
	}
}

func read(t testing.TB, root, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// section returns the text below the heading that begins with head, up to the next heading.
func section(t testing.TB, text, head string) string {
	t.Helper()
	_, text, ok := strings.Cut(text, "\n"+head)
	if !ok {
		t.Fatalf("the report has no section %q", head)
	}
	text, _, _ = strings.Cut(text, "\n#")
	return text
}

// table returns the cells of each row of the first table of text, without its head.
func table(text string) [][]string {
	var out [][]string
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			if len(out) > 0 {
				break
			}
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), " | ")
		for i, c := range cells {
			cells[i] = strings.TrimSpace(c)
		}
		out = append(out, cells)
	}
	if len(out) < 2 {
		return nil
	}
	return out[2:]
}
