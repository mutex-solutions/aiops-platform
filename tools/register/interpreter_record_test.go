// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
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

// The standalone archive's pip 26.3 has a different vendor set from the image's
// pip 25.0.1. Section 12.5 records the licences of all 18 packages in this wheel.
func TestInterpreterPipVendorLicences(t *testing.T) {
	e := entryOf(t, repositoryRegister(t), "cpython")
	i := slices.IndexFunc(e.Contains, func(c contained) bool { return c.Package == "pip" })
	if i < 0 {
		t.Fatal("the interpreter entry does not list pip")
	}
	item := e.Contains[i]
	if item.Version != "26.3" {
		t.Fatalf("archive pip version %s, want 26.3 (licence record 12.5)", item.Version)
	}
	ids := strings.Split(item.Licence, " AND ")
	slices.Sort(ids)
	want := []string{"Apache-2.0", "BSD-2-Clause", "BSD-3-Clause", "ISC", "MIT", "MPL-2.0", "Python-2.0.1"}
	if !slices.Equal(ids, want) {
		t.Errorf("pip %s: got %q, want all of %q", item.Version, item.Licence, want)
	}
}

// pip itself and its 18 vendors in the archive's pip 26.3, as the verified
// vendor manifest of that wheel gives them (`pip/_vendor/vendor.txt`, read
// against the wheel); captured from the manifest, no external evidence. S2b
// report §4 (bq) 3: the register case checked no part of the 12.5 table, so a
// version change in it alone passed.
func TestInterpreterPipVendorTable(t *testing.T) {
	want := []string{
		"pip 26.3",
		"CacheControl 0.14.4",
		"certifi 2026.10.23",
		"distlib 0.4.4",
		"distro 1.9.0",
		"idna 3.20",
		"msgpack 1.2.4",
		"packaging 26.3",
		"platformdirs 4.12.4",
		"pygments 2.21.0",
		"pyproject-hooks 1.3.3",
		"requests 2.34.2",
		"resolvelib 1.2.1",
		"rich 15.0.0",
		"setuptools 70.3.0",
		"tomli 2.3.2",
		"tomli-w 1.2.0",
		"truststore 0.10.5",
		"urllib3 2.8.0",
	}
	slices.Sort(want)
	// One cell may hold two pins ("`tomli` 2.3.2; `tomli-w` 1.2.0"); an
	// annotation after the version ("under `rich`", "as `pkg_resources`",
	// pip's "itself") carries no pin. Rows match by pin, not order, path or prose.
	pin := regexp.MustCompile("^`?([A-Za-z][A-Za-z0-9._-]*)`? +([0-9][0-9.]*)$")
	var got []string
	for _, cell := range strings.Split(documentSection(t, "design/licence-audit-2026-11.md", "### 12.5 ", "### 12.6 "), "|") {
		for _, part := range strings.Split(cell, ";") {
			part = strings.TrimSpace(part)
			if j := strings.Index(part, ","); j >= 0 {
				part = strings.TrimSpace(part[:j])
			}
			part = strings.TrimSuffix(part, " itself")
			if m := pin.FindStringSubmatch(part); m != nil {
				got = append(got, m[1]+" "+m[2])
			}
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("licence record 12.5 pins %q; the manifest of the archive's pip gives %q", got, want)
	}
}

// The exit uses the image as a tool and the template names it for the author to
// pull (ADR-054 decisions 32 and 49). Both uses belong in the mode cell itself.
func TestBaseImageUseModes(t *testing.T) {
	e := entryOf(t, repositoryRegister(t), "python-base-image")
	const audit = "design/licence-audit-2026-11.md"
	row := documentSection(t, audit, "| Base image of the Python plugin image (`python-base-image`)", "\n")
	cells := strings.Split(row, "|")
	if len(cells) < 4 {
		t.Fatalf("no mode cell in the licence record for %s", e.ID)
	}
	for _, mode := range []string{"tool", "pull"} {
		if !slices.Contains(e.Modes, mode) {
			t.Errorf("%s: register modes %q lack %q", e.ID, e.Modes, mode)
		}
		if !regexp.MustCompile(`\b` + mode + `\b`).MatchString(cells[2]) {
			t.Errorf("%s: licence record mode cell %q lacks %q", e.ID, cells[2], mode)
		}
	}
}
