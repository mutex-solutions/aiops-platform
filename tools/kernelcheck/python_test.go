package main

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// pyRegister is the register that the cases over the Python imports read: the entry of
// the Python package protobuf, under the prefix google.protobuf, which lists python
// among its importers (ADR-054 decisions 29 and 38).
const pyRegister = `
entries:
  - id: protobuf
    packages: [protobuf]
    imports:
      python: [google.protobuf]
    importers:
      - {dir: python, decision: an accepted decision}
`

// pyRoot writes a repository that holds the Python file under test and, when stdlib is
// given, the list of standard library names at tools/python-stdlib.txt. A nil list
// writes no file, as a tree that holds none.
func pyRoot(t testing.TB, file, src string, stdlib ...string) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, file, src)
	if stdlib != nil {
		write(t, root, "tools/python-stdlib.txt", "# the names of CPython 3.12.16\n"+strings.Join(stdlib, "\n")+"\n")
	}
	write(t, root, "register.yaml", pyRegister)
	return root
}

// pyImports runs the imports command on the tree under test.
func pyImports(t testing.TB, root string) (string, error) {
	t.Helper()
	return capture(t, func() error { return run([]string{"imports", root, filepath.Join(root, "register.yaml")}) })
}

// capture runs f with the standard output read back, and returns what it wrote.
func capture(t testing.TB, f func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()
	runErr := f()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b), runErr
}

// U2 reads the import and the from statements of every Python file under python/ from
// the commit that creates it, a generated file included (ADR-054 decisions 13, 29 and
// 38): an import names a module of tools/python-stdlib.txt, a module of python/ itself or
// a prefix of imports.python of an entry that lists the directory among its importers,
// and nothing else.
func TestPythonImports(t *testing.T) {
	t.Run("a module of no entry", func(t *testing.T) {
		root := pyRoot(t, "python/x.py", "import yaml\n", "os", "sys")
		if _, err := pyImports(t, root); err == nil || !strings.Contains(err.Error(), "python/x.py:1: imports yaml") {
			t.Errorf("import yaml under python/: %v", err)
		}
	})
	t.Run("a from statement is read as its module joined with each name", func(t *testing.T) {
		root := pyRoot(t, "python/aiops_sdk/serve.py", "from google import protobuf\n", "os")
		if _, err := pyImports(t, root); err != nil {
			t.Errorf("from google import protobuf, which the entry places: %v", err)
		}
		write(t, root, "register.yaml", strings.Replace(pyRegister, "dir: python", "dir: boot", 1))
		if _, err := pyImports(t, root); err == nil || !strings.Contains(err.Error(), "imports google.protobuf") {
			t.Errorf("a prefix of an entry that lists no such importer: %v", err)
		}
		root = pyRoot(t, "python/aiops_sdk/serve.py", "from google import api\n", "os")
		if _, err := pyImports(t, root); err == nil || !strings.Contains(err.Error(), "imports google.api") {
			t.Errorf("google.api beside a prefix google.protobuf: %v", err)
		}
	})
	t.Run("strings and comments are skipped and continued statements are joined", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "tools/python-stdlib.txt", "os\n")
		write(t, root, "register.yaml", pyRegister)
		write(t, root, "python/aiops_sdk/__init__.py", "")
		write(t, root, "python/aiops_sdk/_defs.py", "")
		write(t, root, "python/x.py", strings.Join([]string{
			"from . import _missing",
			"from . import aiops_sdk",
			"from aiops_sdk import (",
			"    _defs,",
			")",
			"from aiops_sdk.\\",
			"    _defs import X",
			`note = "import yaml"`,
			`label = f"from yaml import {note!r}"`,
			"# import yaml",
			"",
		}, "\n"))
		if _, err := pyImports(t, root); err == nil || !strings.Contains(err.Error(), "python/x.py:1: imports ._missing") ||
			strings.Count(err.Error(), "python/x.py:") != 1 {
			t.Errorf("a relative import of a module that python/ lacks: %v", err)
		}
	})
	t.Run("an import in the suite of a compound statement is read", func(t *testing.T) {
		root := pyRoot(t, "python/x.py", strings.Join([]string{
			"\ufeffimport yaml",
			"try: import yaml",
			"except ImportError: pass",
			"if x: import yaml",
			"class A: import yaml",
			`with open("f") as f: import yaml`,
		}, "\n"), "os")
		_, err := pyImports(t, root)
		if err == nil || strings.Count(err.Error(), "python/x.py:") != 5 || strings.Contains(err.Error(), "python/x.py:3:") {
			t.Errorf("an import in a suite, and one behind a BOM, under python/: %v", err)
		}
	})
	t.Run("a standard library name passes only from the list file", func(t *testing.T) {
		root := pyRoot(t, "python/x.py", "import os\nimport json\n", "os")
		if _, err := pyImports(t, root); err == nil || !strings.Contains(err.Error(), "python/x.py:2: imports json") ||
			strings.Contains(err.Error(), "imports os") {
			t.Errorf("os is in the list and json is not: %v", err)
		}
		root = pyRoot(t, "python/x.py", "import os\n", nil...)
		if _, err := pyImports(t, root); err == nil || !strings.Contains(err.Error(), "python-stdlib.txt") {
			t.Errorf("no list file: %v", err)
		}
	})
	t.Run("a generated file is read as a written one", func(t *testing.T) {
		root := pyRoot(t, "python/aiops_sdk/defs/x_pb2.py",
			"# Generated by the protocol buffer compiler.  DO NOT EDIT!\n# source: sdk/remote/x/x.proto\n\nimport yaml\n", "os")
		if _, err := pyImports(t, root); err == nil || !strings.Contains(err.Error(), "python/aiops_sdk/defs/x_pb2.py:4: imports yaml") {
			t.Errorf("the header of a generated file exempts an import: %v", err)
		}
	})
}

// An importer with tests: true names the test files of its directory only
// (ADR-054 decision 17): a prefix of its imports.python passes in a test under
// python/tests and fails in a production file under python/aiops_sdk.
func TestPythonImporterOfTestsOnly(t *testing.T) {
	do := func(t testing.TB) {
		const reg = `
entries:
  - id: protobuf
    packages: [protobuf]
    imports:
      python: [google.protobuf]
    importers:
      - {dir: python, tests: true, decision: an accepted decision}
`
		root := pyRoot(t, "python/aiops_sdk/serve.py", "import google.protobuf\n", "os")
		write(t, root, "register.yaml", reg)
		if _, err := pyImports(t, root); err == nil || !strings.Contains(err.Error(), "python/aiops_sdk/serve.py:1: imports google.protobuf") {
			t.Errorf("an importer with tests: true admits a production file: %v", err)
		}
		root = pyRoot(t, "python/tests/test_serve.py", "import google.protobuf\n", "os")
		write(t, root, "register.yaml", reg)
		if _, err := pyImports(t, root); err != nil {
			t.Errorf("an importer with tests: true refuses a test file: %v", err)
		}
	}
	do(t)
}

// The wheel includes every module below aiops_sdk, even one whose name
// resembles a test. Tests live separately under python/tests.
func TestPythonTestOnlyImportsExcludeShippedModules(t *testing.T) {
	reg := strings.Replace(pyRegister, "dir: python,", "dir: python, tests: true,", 1)
	for _, file := range []string{"python/aiops_sdk/test_feature.py", "python/aiops_sdk/feature_test.py", "python/aiops_sdk/tests/helper.py"} {
		root := pyRoot(t, file, "import google.protobuf\n", "os")
		write(t, root, "register.yaml", reg)
		if _, err := pyImports(t, root); err == nil || !strings.Contains(err.Error(), file+":1: imports google.protobuf") {
			t.Errorf("%s: want a test-only import violation, got %v", file, err)
		}
	}
}

// A star or opening parenthesis delimits import without a separating space.
func TestPythonImportsNextToPunctuation(t *testing.T) {
	do := func(t testing.TB) {
		root := pyRoot(t, "python/x.py", strings.Join([]string{
			"from yaml import*",
			"from google import(api as wrong)",
			"from google import(protobuf as allowed)",
			"from os import*",
			"from .import(missing)",
			"from google import(",
			"    api, protobuf,",
			")",
		}, "\n"), "os")
		_, err := pyImports(t, root)
		if err == nil || strings.Count(err.Error(), "python/x.py:") != 4 {
			t.Fatalf("want four refusals for compact from statements, got %v", err)
		}
		for _, want := range []string{"1: imports yaml.*", "2: imports google.api", "5: imports .missing", "6: imports google.api"} {
			if !strings.Contains(err.Error(), "python/x.py:"+want) {
				t.Errorf("missing %q in %v", want, err)
			}
		}
	}
	do(t)
}

// The Python line count of ADR-063 decisions 36 and 53: every .py under python/ counts,
// a named directory is skipped, a file whose leading comment lines carry the header of
// the compiler or of the adapter generator and whose name a generated= pattern matches is
// listed apart, one with a header and no pattern is counted, and the count above the cap
// fails.
func TestPythonLines(t *testing.T) {
	root := t.TempDir()
	write(t, root, "python/aiops_sdk/a.py", "x = 1\ny = 2\n")
	write(t, root, "python/aiops_sdk/sub/b.py", "x = 1\ny = 2\nz = 3\n")
	write(t, root, "python/aiops_sdk/other.py", "# Generated by the protocol buffer compiler.  DO NOT EDIT!\nx = 1\ny = 2\n")
	write(t, root, "python/aiops_sdk/defs/zz_glue.py", "# Code generated by adaptergen from x.proto. DO NOT EDIT!\n"+strings.Repeat("x = 1\n", 30))
	write(t, root, "python/tests/test_a.py", strings.Repeat("z = 3\n", 30))
	lines := func(limit string) (string, error) {
		return capture(t, func() error {
			return run([]string{"lines", filepath.Join(root, "python"), limit, "provisional",
				"lang=python", "generated=*_pb2.py", "generated=zz_*.py", "tests"})
		})
	}
	out, err := lines("7")
	if err == nil || !strings.Contains(err.Error(), "total 8 lines exceeds cap 7") {
		t.Errorf("a count of 8 under the cap 7: %v", err)
	}
	if !strings.Contains(out, "zz_glue.py (generated)") {
		t.Errorf("the generated file is not listed apart:\n%s", out)
	}
	if !strings.Contains(out, "other.py (says it is generated") {
		t.Errorf("a file with a header and no pattern is not counted:\n%s", out)
	}
	if strings.Contains(out, "test_a.py") {
		t.Errorf("the named directory tests is counted:\n%s", out)
	}
	if _, err := lines("8"); err != nil {
		t.Errorf("a count of 8 under the cap 8: %v", err)
	}
}

// Only the distribution's tests tree is excluded. The wheel still ships
// modules in an identically named subdirectory of aiops_sdk (G4-D1).
func TestPythonLinesIncludeShippedTestsDirectory(t *testing.T) {
	root := t.TempDir()
	write(t, root, "python/tests/test_serve.py", "test = 1\n")
	write(t, root, "python/aiops_sdk/tests/helper.py", "first = 1\nsecond = 2\n")
	out, err := capture(t, func() error {
		return run([]string{"lines", filepath.Join(root, "python"), "1", "lang=python", "tests"})
	})
	if strings.Contains(out, "test_serve.py") {
		t.Fatalf("included the top-level test tree: %s", out)
	}
	expectfail.Run(t, "the line cap skips nested tests directories in the Python package", func(t testing.TB) {
		if err == nil || !strings.Contains(err.Error(), "total 2 lines exceeds cap 1") || !strings.Contains(out, "helper.py") {
			t.Errorf("expected both shipped lines to count, got %q, %v", out, err)
		}
	})
}

// expectfail reads the mark of a Python test (ADR-063 decision 29; G4-D21): each decorator
// @pytest.mark.xfail(strict=True, reason="expectfail: ...") under python/ is listed with
// its reason, and an xfail without strict=True is refused, so no failing test sits behind
// a mark that the report neither lists nor counts.
func TestPythonMarks(t *testing.T) {
	t.Run("a mark is listed with its reason", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "python/tests/test_build.py", strings.Join([]string{
			"import pytest",
			"",
			`@pytest.mark.xfail(strict=True, reason="expectfail: the backend is not written")`,
			"def test_build():",
			"    assert False",
			"",
		}, "\n"))
		marks, err := expectFailMarks(root)
		want := []string{`python/tests/test_build.py:3: expectfail: the backend is not written`}
		if err != nil || !slices.Equal(marks, want) {
			t.Errorf("marks %q, err %v; want %q", marks, err, want)
		}
		out, err := capture(t, func() error { return run([]string{"expectfail", root}) })
		if err != nil || !strings.Contains(out, "expectfail: the backend is not written") {
			t.Errorf("the report of a Python mark: %v\n%s", err, out)
		}
	})
	t.Run("an xfail without strict", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "python/tests/test_build.py", "import pytest\n\n@pytest.mark.xfail(reason=\"expectfail: later\")\ndef test_build():\n    assert False\n")
		if _, err := expectFailMarks(root); err == nil || !strings.Contains(err.Error(), "python/tests/test_build.py:3") {
			t.Errorf("an xfail without strict=True: %v", err)
		}
	})
}

func TestPythonMarkWithAnExplicitContinuation(t *testing.T) {
	do := func(t testing.TB) {
		root := t.TempDir()
		write(t, root, "python/tests/test_marks.py", strings.Join([]string{
			`@pytest.mark.xfail \`,
			`    (strict=True, reason="expectfail: continued")`,
			`def test_first(): assert False`,
			`@pytest.mark.xfail(strict=True, reason="expectfail: next")`,
			`def test_next(): assert False`,
		}, "\n"))
		got, err := expectFailMarks(root)
		want := []string{
			"python/tests/test_marks.py:1: expectfail: continued",
			"python/tests/test_marks.py:4: expectfail: next",
		}
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("marks %q, err %v; want %q", got, err, want)
		}
	}
	do(t)
}

func TestPythonMarksIgnoreParenthesesInReasons(t *testing.T) {
	do := func(t testing.TB) {
		root := t.TempDir()
		write(t, root, "python/tests/test_marks.py", strings.Join([]string{
			`@pytest.mark.xfail(strict=True, reason="expectfail: missing (")`,
			`def test_first(): assert False`,
			`@pytest.mark.xfail(`,
			`    reason='expectfail: unexpected )',  # )`,
			`    strict=True,`,
			`)`,
			`def test_second(): assert False`,
			`@pytest.mark.xfail(strict=True, reason="expectfail: last")`,
			`def test_last(): assert False`,
		}, "\n"))
		got, err := expectFailMarks(root)
		want := []string{
			"python/tests/test_marks.py:1: expectfail: missing (",
			"python/tests/test_marks.py:3: expectfail: unexpected )",
			"python/tests/test_marks.py:8: expectfail: last",
		}
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("marks %q, err %v; want %q", got, err, want)
		}
	}
	do(t)
}
