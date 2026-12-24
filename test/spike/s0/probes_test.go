// SPDX-License-Identifier: Apache-2.0

// Package s0 holds the README of the S0 probes to what is in the repository.
package s0

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The probes on PostgreSQL are deleted once a suite holds what each of their cases saw
// (ADR-064 decision 49). The README has the table: every case that the recorded results name
// has a row, and every test that a row names is there.
func TestEachCaseOfADeletedProbeIsCovered(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, table, _ := strings.Cut(string(readme), "\n## The probes on PostgreSQL that are deleted\n")
	rows := map[string]string{} // the case in backquotes, and the last cell
	quoted := regexp.MustCompile("`([^`]+)`")
	for line := range strings.Lines(table) {
		if cells := strings.Split(line, "|"); len(cells) == 5 {
			for _, m := range quoted.FindAllStringSubmatch(cells[1], -1) {
				rows[m[1]] = cells[3]
			}
		}
	}

	// The sources of the suites and of the tests, for the names of the last cells.
	var source bytes.Buffer
	for _, dir := range []string{"cmd", "plugins", "sdk", "test"} {
		if err := filepath.WalkDir(filepath.Join("..", "..", "..", dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, "_test.go") && !strings.Contains(path, "conformance") {
				return err
			}
			data, err := os.ReadFile(path)
			source.Write(data)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	name := regexp.MustCompile("^(Test[A-Za-z0-9]+|[a-z]+\\.[OG][0-9]+)$")
	for c, held := range rows {
		tests := 0
		for _, m := range quoted.FindAllStringSubmatch(held, -1) {
			if !name.MatchString(m[1]) {
				continue
			}
			tests++
			if want := map[bool]string{true: "func " + m[1] + "(t ", false: `"` + m[1] + " "}[strings.HasPrefix(m[1], "Test")]; !bytes.Contains(source.Bytes(), []byte(want)) {
				t.Errorf("%s: %s is no test of the repository", c, m[1])
			}
		}
		if tests == 0 {
			t.Errorf("%s: its row names no test", c)
		}
	}

	// What ran: the checks of the SQL probe, and the cases of the worker probe.
	type named struct{ Name string }
	type report struct{ Checks, Cases []named }
	seen := 0
	for _, pattern := range []string{"*-sql-boundary*.json", "*-authority-matrix.json", "worker-functional-corrected.json", "restart-client-smoke.json"} {
		files, err := filepath.Glob(filepath.Join("results", pattern))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: %d results, %v", pattern, len(files), err)
		}
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var r struct {
				report
				Report, RestartReport report
			}
			if err := json.Unmarshal(data, &r); err != nil {
				t.Fatalf("%s: %v", file, err)
			}
			for _, c := range append(append(append(r.Checks, r.Cases...), r.Report.Cases...), r.RestartReport.Cases...) {
				seen++
				if rows[c.Name] == "" {
					t.Errorf("%s: the case %s has no row", file, c.Name)
				}
			}
		}
	}
	if seen < 30 {
		t.Errorf("the results name %d cases: they are not read", seen)
	}
}
