// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

func documentSection(t testing.TB, path, start, end string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", path))
	if err != nil {
		t.Fatal(err)
	}
	_, tail, found := strings.Cut(string(b), start)
	section, _, closed := strings.Cut(tail, end)
	if !found || !closed {
		t.Fatalf("%s: missing section between %q and %q", path, start, end)
	}
	return strings.Join(strings.Fields(section), " ")
}

// ADR-054 decision 31 records the interpreter's licence separately from contains.
func TestInterpreterLicenceRecord(t *testing.T) {
	do := func(t testing.TB) {
		entry := entryOf(t, repositoryRegister(t), "cpython")
		note := documentSection(t, "adr/ADR-054-upstream-register.md", "31. **An interpreter.**", "32. **A plugin base image.**")
		if !strings.Contains(note, "`"+entry.Licence+"`") {
			t.Errorf("ADR-054 decision 31 does not give the licence of cpython %s: %s", entry.Pin, entry.Licence)
		}
	}
	do(t)
}

// Compare the count in the two sections of each record with the register. Tcl/Tk
// ships as shared objects and pip as a wheel, neither linked into the interpreter.
func TestInterpreterStaticLibraries(t *testing.T) {
	do := func(t testing.TB) {
		entry := entryOf(t, repositoryRegister(t), "cpython")
		const audit = "design/licence-audit-2026-11.md"
		const report = "design/s2b-report.md"
		libraries := documentSection(t, audit, "### 12.4 ", "### 12.5 ")
		n := 0
		for _, item := range entry.Contains {
			if item.Package == "Tcl and Tk" || item.Package == "pip" {
				continue
			}
			n++
			if !strings.Contains(libraries, "| "+item.Package+" ") {
				t.Errorf("no licence reading in section 12.4 for %s", item.Package)
			}
		}
		if n != 11 {
			t.Fatalf("the interpreter entry lists %d static libraries; review the recorded count", n)
		}
		count := regexp.MustCompile(`(?i)\b(eight|eleven|8|11) (?:statically linked )?libraries\b`)
		for section, text := range map[string]string{
			"12.1": documentSection(t, audit, "### 12.1 ", "### 12.2 "),
			"12.4": libraries,
			"(bg)": documentSection(t, report, "- (bg) **", "- (bi) **"),
			"(bi)": documentSection(t, report, "- (bi) **", "- (bj) **"),
		} {
			m := count.FindStringSubmatch(text)
			if m == nil || (m[1] != "11" && !strings.EqualFold(m[1], "eleven")) || !strings.Contains(text, "Tcl/Tk") {
				t.Errorf("section %s: got %q, want %d libraries plus Tcl/Tk", section, count.FindString(text), n)
			}
		}
	}
	do(t)
}

// ADR-054 decision 49 gives the base image of the Python plugin image the mode pull
// beside tool, and the licence record reads it as a pull (licence:22, 12.6; 08:1340).
// The entry and the use-mode cell of its row in the master table say both, and no
// later cell of the row counts: the row carries the licence in a cell of its own.
func TestBaseImageUseModes(t *testing.T) {
	do := func(t testing.TB) {
		e := entryOf(t, repositoryRegister(t), "python-base-image")
		for _, mode := range []string{"tool", "pull"} {
			if !slices.Contains(e.Modes, mode) {
				t.Errorf("the entry python-base-image has the modes %q; want %q too (ADR-054 decisions 32 and 49)", e.Modes, mode)
			}
		}
		const audit = "design/licence-audit-2026-11.md"
		row := documentSection(t, audit, "| Base image of the Python plugin image (`python-base-image`)", "\n")
		cells := strings.Split(row, "|")
		if len(cells) < 4 {
			t.Fatalf("the row of python-base-image reads %q; want a use-mode cell", row)
		}
		modes := strings.TrimSpace(cells[2]) // the third cell of the row, its use-mode cell
		for _, mode := range []string{"tool", "pull"} {
			if !regexp.MustCompile(`\b` + mode + `\b`).MatchString(modes) {
				t.Errorf("the use-mode cell of the row reads %q; want %q in it (ADR-054 decisions 32 and 49; licence record 12.6)", modes, mode)
			}
		}
	}
	expectfail.Run(t, "the python base image lacks pull in the register and the use-mode cell of the licence record", do)
}
