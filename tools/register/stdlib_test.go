// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
	"strings"
	"testing"
)

// The entries of these cases are those of X4's build commit: the interpreter that the
// Python job runs and an author installs (ADR-054 decision 31; G4-D2), and the standard
// library that aiops-sdk imports, recorded by name under the delegation (G4-D31).
const (
	interpreterEntry = `
  - id: cpython
    names: [python, cpython]
    form: process
    behind: none
    pin: 3.12.16
    licence: Python-2.0.1 AND 0BSD
    verdict: ok
    modes: [tool, user-installs]
    conditions:
      - {condition: fetched by version and checksum into a cache outside the tree, row: L5}
    evidence:
      - {source: the interpreter archive at its SHA-256, read: 2026-12-11, version: 3.12.16}
    contains:
      - {package: openssl, version: 3.5.10, licence: Apache-2.0}
    mark: needs-approval
    default: false
`
	stdlibEntry = `
  - id: cpython-stdlib
    names: [cpython-stdlib]
    form: library
    behind: none
    pin: 3.12.16
    licence: Python-2.0.1 AND 0BSD
    verdict: ok
    modes: [link]
    conditions:
      - {condition: recorded by name for the standard library of CPython 3.12 alone, row: L7}
    evidence:
      - {source: LICENSE at tag v3.12.16 of python/cpython, read: 2026-12-11, version: 3.12.16}
    mark: needs-approval
    default: false
`
)

// The Python language, which names the language of a plugin, of a template or of
// aiops-sdk: under python/ and in the operations definition with its fake and suite, and
// never in an id (ADR-054 decision 45).
const pythonItem = `  - {item: The Python language, tokens: [python, cpython], places: [python/, sdk/def/operations/], source: ADR-054 decision 45}
`

// pythonRegisterText returns base with the given entries and the item of decision 45, as
// the register holds them from X4's build commit.
func pythonRegisterText(t testing.TB, entries ...string) string {
	t.Helper()
	src := strings.Replace(base, "exceptions:\n", "exceptions:\n"+pythonItem, 1)
	src = strings.Replace(src, "exceptions:\n", strings.Join(entries, "")+"exceptions:\n", 1)
	if !strings.Contains(src, strings.Join(entries, "")) {
		t.Fatal("the copy of the register holds none of the given entries")
	}
	return src
}

// The item of decision 45 permits the name in python/ and in the operations definition
// alone: a line of boot/ that names the language is U1, and the two places the item names
// hold it. The interpreter's names carry no other exception.
func TestPythonLanguageOutsideItsPlaces(t *testing.T) {
	r, err := parse([]byte(pythonRegisterText(t, interpreterEntry)))
	if err != nil {
		t.Fatal(err)
	}
	ps := []place{
		{"boot/x.go:1", "boot/x.go", "a python runtime"},
		{"python/x.py:1", "python/x.py", "the python SDK"},
		{"sdk/def/operations/x.go:1", "sdk/def/operations/x.go", "a python form"},
	}
	bad := lint(r, ps)
	if !slices.ContainsFunc(bad, func(b string) bool {
		return strings.Contains(b, `boot/x.go:1: U1: "python" is a name of the register entry cpython`)
	}) {
		t.Errorf("a name of the interpreter in boot/ is no U1 finding: %q", bad)
	}
	for _, p := range ps[1:] {
		if finding(bad, p.key) {
			t.Errorf("%s, which the item of decision 45 names, is refused: %q", p.key, bad)
		}
	}
}

// An interpreter of the modes tool and user-installs fills no container role: it is a
// program that CI runs and that an author installs (ADR-054 decisions 3 and 48).
func TestInterpreterWithoutARole(t *testing.T) {
	r, err := parse([]byte(pythonRegisterText(t, interpreterEntry)))
	if err != nil {
		t.Fatal(err)
	}
	if bad := check(r, baseInputs()); len(bad) > 0 {
		t.Errorf("U7 fails the entry of the interpreter:\n%s", strings.Join(bad, "\n"))
	}
}

// The licence that the owner recorded by name for typing-extensions, Python-2.0.1, stands
// on the entry of that package and on the entry of the standard library alone, each with
// a condition that cites L7 (ADR-054 decision 42, widened by G4-D31; ADR-063 decision 52).
// A link entry other than those two carries it nowhere.
func TestTheIdRecordedByName(t *testing.T) {
	typing := strings.Replace(base, "licence: MIT\n    verdict: ok\n    modes: [link]", "licence: Python-2.0.1 AND 0BSD\n    verdict: ok-with-conditions\n    modes: [link]\n    conditions:\n      - {condition: recorded by name for this package alone, row: L7}", 1)
	typing = strings.Replace(typing, "  - id: lib\n", "  - id: typing-extensions\n", 1)
	typing = strings.Replace(typing, "    licence: Python-2.0.1 AND 0BSD\n", "    packages: [typing-extensions]\n    imports:\n      python: [typing_extensions]\n    licence: Python-2.0.1 AND 0BSD\n", 1)
	other := strings.Replace(base, "licence: MIT\n    verdict: ok\n    modes: [link]", "licence: Python-2.0.1 AND 0BSD\n    verdict: ok-with-conditions\n    modes: [link]\n    conditions:\n      - {condition: recorded by name for this package alone, row: L7}", 1)
	r, err := parse([]byte(other))
	if err != nil {
		t.Fatal(err)
	}
	if bad := check(r, baseInputs()); !slices.ContainsFunc(bad, func(b string) bool {
		return strings.Contains(b, "lib: Python-2.0.1 is a licence that the owner recorded by name")
	}) {
		t.Errorf("a link entry other than typing-extensions and cpython-stdlib carries Python-2.0.1: %q", bad)
	}
	r, err = parse([]byte(typing))
	if err != nil {
		t.Fatal(err)
	}
	if bad := check(r, baseInputs()); slices.ContainsFunc(bad, func(b string) bool { return strings.Contains(b, "Python-2.0.1") }) {
		t.Errorf("Python-2.0.1 on typing-extensions, which the owner recorded by name: %q", bad)
	}
	r, err = parse([]byte(pythonRegisterText(t, interpreterEntry, stdlibEntry)))
	if err != nil {
		t.Fatal(err)
	}
	if bad := check(r, baseInputs()); slices.ContainsFunc(bad, func(b string) bool { return strings.Contains(b, "Python-2.0.1") }) {
		t.Errorf("Python-2.0.1 on the entry of the standard library: %q", bad)
	}
}
