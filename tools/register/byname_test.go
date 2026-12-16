package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// pythonLicenceEntry returns base with the entry lib renamed to id and its licence line
// replaced by the Python-2.0.1 expression, the verdict and the L7 condition, plus the
// extra lines that hold the packages and imports keys.
func pythonLicenceEntry(t testing.TB, id, extra string) string {
	t.Helper()
	src := strings.Replace(base, "  - id: lib\n", "  - id: "+id+"\n", 1)
	src = strings.Replace(src, "    licence: MIT\n    verdict: ok\n    modes: [link]\n",
		extra+"    licence: Python-2.0.1 AND 0BSD\n    verdict: ok-with-conditions\n    modes: [link]\n    conditions:\n      - {condition: recorded by name, row: L7}\n", 1)
	if src == base || !strings.Contains(src, "licence: Python-2.0.1 AND 0BSD") {
		t.Fatal("the copy of the register holds no Python-2.0.1 entry")
	}
	return src
}

// The licence Python-2.0.1 stands by name on typing-extensions, whose packages is
// typing-extensions alone, and on cpython-stdlib, which names no Python package
// (ADR-054 decisions 29, 30, 42 and 54). A link entry with that licence and any other
// packages scope fails.
func TestTheRecordedPythonLicenceStandsOnItsPackages(t *testing.T) {
	typing := "    packages: [typing-extensions]\n    imports:\n      python: [typing_extensions]\n"
	extra := "    packages: [typing-extensions, other]\n    imports:\n      python: [typing_extensions, other]\n"
	other := "    packages: [other]\n    imports:\n      python: [other]\n"
	caseWant := []struct {
		name, src, want string
	}{
		{"typing-extensions with its one package", pythonLicenceEntry(t, "typing-extensions", typing), ""},
		{"cpython-stdlib with no packages", pythonLicenceEntry(t, "cpython-stdlib", ""), ""},
		{"typing-extensions with an extra package", pythonLicenceEntry(t, "typing-extensions", extra), "packages"},
		{"typing-extensions with no packages", pythonLicenceEntry(t, "typing-extensions", ""), "packages"},
		{"typing-extensions with another package", pythonLicenceEntry(t, "typing-extensions", other), "packages"},
		{"cpython-stdlib with a package", pythonLicenceEntry(t, "cpython-stdlib", "    packages: [cpython-stdlib]\n    imports:\n      python: [cpython_stdlib]\n"), "packages"},
		{"another entry with the recorded licence", pythonLicenceEntry(t, "other", typing), "owner recorded by name"},
	}
	assert := func(t testing.TB) {
		for _, c := range caseWant {
			bad := run(t, c.src, baseInputs())
			if c.want == "" {
				if len(bad) != 0 {
					t.Errorf("%s: U7 fails the entry:\n%s", c.name, strings.Join(bad, "\n"))
				}
				continue
			}
			if !slices.ContainsFunc(bad, func(b string) bool { return strings.Contains(b, c.want) }) {
				t.Errorf("%s: want a finding with %q, got %q", c.name, c.want, bad)
			}
		}
	}
	expectfail.Run(t, "a link entry with Python-2.0.1 accepts missing or extra packages", assert)
}
