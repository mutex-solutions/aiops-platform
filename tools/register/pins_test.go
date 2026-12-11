package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The register, the pin file and the licence record of these cases are those of the first
// Python dependency, as X4's dependency commit writes them, with three packages and the
// one row of each: the gRPC runtime, the message runtime and the test runner (ADR-054
// decisions 30, 41 and 42; G4-D6).
const (
	depsRegister = `
entries:
  - id: grpcio
    names: [grpc, grpcio]
    form: library
    behind: none
    packages: [grpcio]
    imports:
      python: [grpc]
    pin: 1.85.4
    licence: Apache-2.0 AND BSD-3-Clause AND MPL-2.0
    verdict: ok-with-conditions
    modes: [link]
    conditions:
      - {condition: the roots.pem line and the NOTICE of the release, row: L8}
    evidence:
      - {source: "grpcio-1.85.4-cp312-cp312-manylinux2014_x86_64.whl, SHA-256 f279c333de857630e12ce2751672cb0825d1df2f6f2ec209d0d40f86a26e4ac3", read: "2026-12-11", version: 1.85.4}
    mark: needs-approval
    importers:
      - {dir: python, decision: an accepted decision}
    contains:
      - {package: upb, version: v36.2, licence: BSD-3-Clause}
      - {package: re2, version: 0c5616df9c, licence: BSD-3-Clause}
    default: false
  - id: protobuf-python
    names: [protobuf, protocol-buffers]
    form: library
    behind: none
    packages: [protobuf]
    imports:
      python: [google.protobuf]
    pin: 7.36.2
    licence: BSD-3-Clause
    verdict: ok
    modes: [link]
    evidence:
      - {source: "protobuf-7.36.2-cp310-abi3-manylinux2014_x86_64.whl, SHA-256 89f23aa53c24553a2416fd4fd1ec06f74fa42b14b546d8883128813f775bbfd2", read: "2026-12-11", version: 7.36.2}
    mark: needs-approval
    importers:
      - {dir: python, decision: an accepted decision}
    default: false
  - id: pytest
    names: [pytest]
    form: library
    behind: none
    packages: [pytest]
    imports:
      python: [pytest, _pytest]
    pin: 9.2.0
    licence: MIT
    verdict: ok
    modes: [link]
    evidence:
      - {source: "pytest-9.2.0-py3-none-any.whl, SHA-256 07acdcf88ec174f907dc01af70bf52d49b014bbab03faeeade31c96b18c2e588", read: "2026-12-11", version: 9.2.0}
    mark: needs-approval
    importers:
      - {dir: python, decision: an accepted decision}
    default: false
exceptions:
  - {item: gRPC and Protocol Buffers, tokens: [grpc], places: [python/], source: an accepted decision}
baseProviders: []
`

	depsPins = `grpcio==1.85.4 \
    --hash=sha256:f279c333de857630e12ce2751672cb0825d1df2f6f2ec209d0d40f86a26e4ac3
protobuf==7.36.2 \
    --hash=sha256:89f23aa53c24553a2416fd4fd1ec06f74fa42b14b546d8883128813f775bbfd2
pytest==9.2.0 \
    --hash=sha256:07acdcf88ec174f907dc01af70bf52d49b014bbab03faeeade31c96b18c2e588
`

	depsRecord = `### 2.1 Kernel and infrastructure

| Component | Role and upstream | Mode | Licence as verified | Verdict | Conditions per use | Risk |
|---|---|---|---|---|---|---|
| ` + "`grpcio`" + ` | the gRPC runtime of the Python SDK | link | Apache-2.0 AND BSD-3-Clause AND MPL-2.0 | ok-with-conditions | the roots.pem line | Low |
| ` + "`protobuf`" + ` | the message runtime of the Python SDK | link | BSD-3-Clause | ok | none | Low |
| ` + "`pytest`" + ` | the test runner of the Python SDK | link | MIT | ok | none | Low |
`

	depsDecisions = `# The decisions of the platform

### 3.2 The components that decide a deployment's terms

| Component | Why it decides | Risk |
|---|---|---|
| ` + "`gateway`" + ` | the entry point of a deployment | Low |

The AGPL components we deploy are ` + "`metrics-store`" + ` and the check fails on any other.
`

	alsoGRPCIO = `  - id: also-grpcio
    names: [also-grpcio]
    form: library
    behind: none
    packages: [grpcio]
    imports:
      python: [grpc]
    pin: 1.85.4
    licence: Apache-2.0
    verdict: ok
    modes: [link]
    evidence:
      - {source: "grpcio-1.85.4-cp312-cp312-manylinux2014_x86_64.whl, SHA-256 f279c333de857630e12ce2751672cb0825d1df2f6f2ec209d0d40f86a26e4ac3", read: "2026-12-11", version: 1.85.4}
    mark: needs-approval
    importers:
      - {dir: python, decision: an accepted decision}
    default: false
`
)

// depsRepo writes a repository whose register, pin file and licence record are the given
// texts, with the six modules of the repository, so that runCheck reads them as it reads
// the repository's own (ADR-054 decision 42).
func depsRepo(t testing.TB, register, pins, record string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod":                               "module " + modPath + "\n\ngo 1.26.0\n",
		"platform.go":                          "package platform\n",
		"tools/upstream-components.yaml":       register,
		"python/constraints.txt":               pins,
		"python/x.py":                          "# a file of the directory, which places() reads\n",
		"boot/.keep":                           "",
		"loader/.keep":                         "",
		decisionsFile:                          depsDecisions,
		"docs/design/licence-audit-2026-11.md": record,
	}
	for _, m := range modules[1:] {
		files[m+"/go.mod"] = "module " + modPath + "/" + m + "\n\ngo 1.26.0\n"
		files[m+"/x.go"] = "package x\n"
	}
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// depsFindings returns every finding of the register check over a repository whose
// register, pin file and licence record are the given texts.
func depsFindings(t testing.TB, register, pins, record string) string {
	t.Helper()
	t.Setenv("GOWORK", "")
	if err := runCheck(depsRepo(t, register, pins, record)); err != nil {
		return err.Error()
	}
	return ""
}

// edit replaces the one occurrence of old in src with new, and fails when src holds no old.
func edit(t testing.TB, src, old, new string) string {
	t.Helper()
	if !strings.Contains(src, old) {
		t.Fatalf("the text holds no %q", old)
	}
	return strings.Replace(src, old, new, 1)
}

// The clauses of ADR-054 decision 42 over the dependency set of aiops-sdk: each case breaks
// one of them, in the pin file, the register or the licence record, and names the finding
// that the check owes. They are the failing-first cases of the dependency set: the hashed
// install of python-env and pip check enforce the set at install, and no Python test
// repeats them (G4-D6).
func TestTheDependencySetClauses(t *testing.T) {
	cases := expectfail.Set{
		"a package with no entry":                             "fakepkg: no entry names the package",
		"a package in two entries":                            "grpcio: two entries name the package",
		"a package with no licence row":                       "grpcio: no row of the licence record names the package",
		"a pin that moves":                                    "grpcio: the pin file selects 1.85.3, the entry pins 1.85.4",
		"a hash that no reading names":                        "grpcio: the pin file carries a SHA-256 that the evidence of the entry does not name",
		"a dependency-set entry without mode link":            "pytest: the entry of a package of the dependency set does not carry the mode link",
		"a contains item with no licence":                     "grpcio: the item upb of its contains carries no licence",
		"a contains item outside L7 and not recorded by name": "grpcio: the item util of its contains carries NTP, which is outside L7",
		"Python-2.0.1 on another link entry":                  "pytest: Python-2.0.1 is a licence that the owner recorded by name",
		"exceptiongroup in a pin file":                        "exceptiongroup: the exit supports CPython 3.12 alone",
		"an entry with packages and no imports.python":        "pytest: packages need imports.python",
	}
	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			clause := func(tb testing.TB) {
				register, pins, record := depsRegister, depsPins, depsRecord
				switch name {
				case "a package with no entry":
					pins += "fakepkg==1.0.0 \\\n    --hash=sha256:" + strings.Repeat("0", 64) + "\n"
				case "a package in two entries":
					register = edit(tb, register, "\nexceptions:\n", "\n"+alsoGRPCIO+"exceptions:\n")
				case "a package with no licence row":
					record = strings.Replace(record, "| `grpcio` | the gRPC runtime of the Python SDK | link | Apache-2.0 AND BSD-3-Clause AND MPL-2.0 | ok-with-conditions | the roots.pem line | Low |\n", "", 1)
				case "a pin that moves":
					pins = edit(tb, pins, "grpcio==1.85.4", "grpcio==1.85.3")
				case "a hash that no reading names":
					pins = edit(tb, pins, "f279c333de857630e12ce2751672cb0825d1df2f6f2ec209d0d40f86a26e4ac3", strings.Repeat("1", 64))
				case "a dependency-set entry without mode link":
					register = edit(tb, register, "    pin: 9.2.0\n    licence: MIT\n    verdict: ok\n    modes: [link]", "    pin: 9.2.0\n    licence: MIT\n    verdict: ok\n    modes: [tool]")
				case "a contains item with no licence":
					register = edit(tb, register, "{package: upb, version: v36.2, licence: BSD-3-Clause}", "{package: upb, version: v36.2}")
				case "a contains item outside L7 and not recorded by name":
					register = edit(tb, register, "{package: re2, version: 0c5616df9c, licence: BSD-3-Clause}", "{package: util, version: 0c5616df9c, licence: NTP}")
				case "Python-2.0.1 on another link entry":
					register = edit(tb, register, "    pin: 9.2.0\n    licence: MIT", "    pin: 9.2.0\n    licence: MIT AND Python-2.0.1")
				case "exceptiongroup in a pin file":
					pins += "exceptiongroup==1.3.2 \\\n    --hash=sha256:41c6a70dfec22050d3d8b43386b059a4dc0bca3f3d40a40971cb206fff1785af\n"
				case "an entry with packages and no imports.python":
					register = edit(tb, register, "    imports:\n      python: [pytest, _pytest]\n", "")
				}
				if bad := depsFindings(tb, register, pins, record); !strings.Contains(bad, want) {
					tb.Errorf("want a finding with %q, got:\n%s", want, bad)
				}
			}
			cases.Run(t, name, clause)
		})
	}
}

// A tool entry carries the licence that the owner recorded by name, Python-2.0.1: the
// clause of decision 42 reaches an entry of mode link alone, since L7 captures what a
// package of the project imports and no tool is imported (ADR-054 decision 42).
func TestAToolEntryCarriesTheRecordedLicence(t *testing.T) {
	src := strings.Replace(base, "    pin: v8.0.0\n    licence: MIT", "    pin: v8.0.0\n    licence: Python-2.0.1", 1)
	r, err := parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if bad := check(r, baseInputs()); len(bad) > 0 {
		t.Errorf("U7 fails a tool entry that carries Python-2.0.1:\n%s", strings.Join(bad, "\n"))
	}
}
