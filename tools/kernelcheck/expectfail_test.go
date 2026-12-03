package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

const xfImport = `"` + mp + `/sdk/testkit/expectfail"`

// make check reports and counts every test that is marked expected to fail (ADR-063
// decision 29): each call of expectfail.Run with the test that holds it, and each case
// of an expectfail.Set, in every module of the repository, under any import name, with
// the reason.
func TestExpectFailMarks(t *testing.T) {
	d := t.TempDir()
	write(t, d, "boot/a_test.go", "package boot\n\nimport (\n\t\"testing\"\n\n\t"+xfImport+"\n)\n\n"+
		"func TestDial(t *testing.T) {\n\texpectfail.Run(t, \"the proxy is not written\", func(t testing.TB) {})\n}\n\n"+
		"var cells = expectfail.Set{\n\t\"11.1/stub\": \"no stub\",\n\t\"11.2\":      `no stub either`,\n}\n")
	write(t, d, "sdk/def/b_test.go", "package def\n\nimport (\n\t\"testing\"\n\n\txf "+xfImport+"\n)\n\n"+
		"func TestOther(t *testing.T) {\n\tt.Run(\"sub\", func(t *testing.T) { xf.Run(t, \"later\", nil) })\n\tprintln(len([]int{1}))\n}\n")
	// Its own Run and Set, and another package of that name: none is the mark.
	write(t, d, "loader/c_test.go", "package loader\n\nimport expectfail \"example.com/other\"\n\n"+
		"var _ = expectfail.Set{\"a\": \"b\"}\n\nfunc f() { expectfail.Run(nil, \"x\", nil) }\n")
	got, err := expectFailMarks(d)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`boot/a_test.go:10: TestDial: the proxy is not written`,
		`boot/a_test.go:14: "11.1/stub": no stub`,
		`boot/a_test.go:15: "11.2": no stub either`,
		`sdk/def/b_test.go:10: TestOther: later`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("the marks are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if err := run([]string{"expectfail", d}); err != nil {
		t.Errorf("the report of %d marks failed: %v", len(want), err)
	}
}

// A mark is reported with its reason, so the reason is written where the mark is: a
// reason or a case name that is not a string literal is refused.
func TestExpectFailMarksNeedALiteralReason(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"a reason in a variable", "var why = \"later\"\n\nfunc TestA(t *testing.T) { expectfail.Run(t, why, nil) }\n"},
		{"a reason put together", "func TestA(t *testing.T) { expectfail.Run(t, \"la\"+\"ter\", nil) }\n"},
		{"a case name in a const", "const name = \"a\"\n\nvar _ = expectfail.Set{name: \"later\"}\n"},
		{"a case reason in a const", "const why = \"later\"\n\nvar _ = expectfail.Set{\"a\": why}\n"},
	} {
		d := t.TempDir()
		write(t, d, "a_test.go", "package a\n\nimport (\n\t\"testing\"\n\n\t"+xfImport+"\n)\n\n"+tc.src)
		if got, err := expectFailMarks(d); err == nil || !strings.Contains(err.Error(), "a_test.go:") {
			t.Errorf("%s: marks %q, err %v", tc.name, got, err)
		}
	}
}

// xfHead is the head of a test file that imports the mark under its own name.
const xfHead = "package a\n\nimport (\n\t\"testing\"\n\n\t" + xfImport + "\n)\n\n"

// The report reads every mark that a test can run, or it fails (ADR-063 decision 29: a
// mark is "in a way that make check reports and counts"). A mark is a direct call of
// Run or of Test, or a case of a Set literal, in any Go file: a suite and a harness hold
// their cases in files that are no _test.go.
func TestExpectFailMarksAreReadInEveryGoFile(t *testing.T) {
	d := t.TempDir()
	write(t, d, "suite/suite.go", xfHead+"var cases = expectfail.Set{\"case-1\": \"no stub\"}\n\n"+
		"func Run(t *testing.T) {\n\texpectfail.Run(t, \"later\", nil)\n}\n")
	write(t, d, "suite/fake/conformance_test.go", xfHead+"func TestConformance(t *testing.T) {\n\texpectfail.Test(t, \"the fake is a stub\", nil)\n}\n")
	got, err := expectFailMarks(d)
	want := []string{
		`suite/fake/conformance_test.go:10: TestConformance: the fake is a stub`,
		`suite/suite.go:9: "case-1": no stub`,
		`suite/suite.go:12: Run: later`,
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("err %v, the marks are\n%s\nwant\n%s", err, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A mark that the report cannot read from the source is refused, so that no failing test
// sits behind a mark that make check neither reports nor counts: the package under the
// name "." or "_", Run or Test as a value, a Set that is no literal, and a case written
// into a Set after its literal, in the file of the literal or in another of its
// directory.
func TestExpectFailMarksThatTheReportCannotReadAreRefused(t *testing.T) {
	dot := "package a\n\nimport (\n\t\"testing\"\n\n\t. " + xfImport + "\n)\n\n"
	for _, tc := range []struct{ name, src, other string }{
		{"a dot import", dot + "func TestA(t *testing.T) { Run(t, \"hidden\", nil) }\n", ""},
		{"a blank import", "package a\n\nimport _ " + xfImport + "\n", ""},
		{"Run as a value", xfHead + "var run = expectfail.Run\n\nfunc TestA(t *testing.T) { run(t, \"hidden\", nil) }\n", ""},
		{"Test as a value", xfHead + "func TestA(t *testing.T) { f := expectfail.Test; f(t, \"hidden\", nil) }\n", ""},
		{"a Set by conversion", xfHead + "var _ = expectfail.Set(map[string]string{\"1.2\": \"hidden\"})\n\nvar _ testing.TB\n", ""},
		{"a Set by make", xfHead + "func TestA(t *testing.T) { s := make(expectfail.Set); s[\"1.3\"] = \"hidden\" }\n", ""},
		{"a Set by its type", xfHead + "var typed expectfail.Set = map[string]string{\"1.4\": \"hidden\"}\n\nvar _ testing.TB\n", ""},
		{"a case written after the literal", xfHead + "func TestA(t *testing.T) {\n\tmarks := expectfail.Set{}\n\tmarks[\"case-1\"] = \"hidden\"\n}\n", ""},
		{"a case written in another file", xfHead + "var marks = expectfail.Set{}\n\nvar _ testing.TB\n",
			"package a\n\nfunc init() { marks[\"case-2\"] = \"hidden\" }\n"},
	} {
		d := t.TempDir()
		write(t, d, "a_test.go", tc.src)
		if tc.other != "" {
			write(t, d, "b_test.go", tc.other)
		}
		if got, err := expectFailMarks(d); err == nil || !strings.Contains(err.Error(), "_test.go:") {
			t.Errorf("%s: marks %q, err %v", tc.name, got, err)
		}
	}
}

// A package under testdata is built once a test imports it, and a test of a package
// under testdata runs when a test builds it, so a mark there would hide a failing body
// that the report neither lists nor counts (ADR-063 decision 29). Nothing under testdata
// is a test of the repository, so a mark there is refused, in a suite and in a test file
// alike. A file there that does not parse is no Go that a build compiles.
func TestExpectFailMarksUnderTestdataAreRefused(t *testing.T) {
	d := t.TempDir()
	write(t, d, "internal/xfprobe/testdata/suite/suite.go", xfHead+"func Run(t *testing.T) {\n\texpectfail.Run(t, \"hidden\", func(t testing.TB) { t.Error(\"this case fails\") })\n}\n")
	write(t, d, "loader/testdata/d_test.go", "package d\n\nimport "+xfImport+"\n\nvar _ = expectfail.Set{\"a\": \"b\"}\n")
	write(t, d, "loader/testdata/broken.go", "package broken\n\nfunc {\n")
	_, err := expectFailMarks(d)
	for _, want := range []string{"internal/xfprobe/testdata/suite/suite.go:", "loader/testdata/d_test.go:"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a mark at %s: %v", want, err)
		}
	}
	if err != nil && strings.Contains(err.Error(), "broken.go") {
		t.Errorf("a file under testdata that does not parse: %v", err)
	}
}

// The go command builds and tests a package under a directory named node_modules as any
// other, so the report reads a mark there as any other.
func TestExpectFailMarksUnderNodeModulesAreRead(t *testing.T) {
	d := t.TempDir()
	write(t, d, "test/node_modules/x/x_test.go", xfHead+"func TestHidden(t *testing.T) {\n\texpectfail.Run(t, \"hidden\", func(t testing.TB) { t.Fatal(\"this test fails\") })\n}\n")
	got, err := expectFailMarks(d)
	if want := []string{"test/node_modules/x/x_test.go:10: TestHidden: hidden"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("marks %q, %v; want %q", got, err, want)
	}
}

// A Set is written through the name of its package as well as through its own: a test of
// another package, or the external test of the Set's own directory, that imports the
// package of a suite and writes a case into its Set by the package's name, an alias, a
// dot import or the name of its package clause, is refused as the write by the Set's own
// name is (ADR-063 decision 29). An index write through another package, or through a
// variable, is no write into a Set.
func TestExpectFailMarksWrittenThroughThePackageAreRefused(t *testing.T) {
	const suite = mp + "/test/zzsuite"
	set := strings.Replace(xfHead, "package a\n", "package zzsuite\n", 1) + "var Cases = expectfail.Set{\"case-1\": \"no stub\"}\n\nfunc Run(t *testing.T, name string, body func(testing.TB)) { Cases.Run(t, name, body) }\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string // the file and line of the write, or "" for none
	}{
		{"another package", map[string]string{"test/zzother/other_test.go": "package zzother\n\nimport \"" + suite + "\"\n\nfunc init() { zzsuite.Cases[\"case-2\"] = \"hidden\" }\n"},
			"test/zzother/other_test.go:5:"},
		{"the external test of its directory", map[string]string{"test/zzsuite/suite_test.go": "package zzsuite_test\n\nimport \"" + suite + "\"\n\nfunc init() { zzsuite.Cases[\"case-2\"] = \"hidden\" }\n"},
			"test/zzsuite/suite_test.go:5:"},
		{"an alias", map[string]string{"test/zzother/other_test.go": "package zzother\n\nimport s \"" + suite + "\"\n\nfunc init() { s.Cases[\"case-2\"] = \"hidden\" }\n"},
			"test/zzother/other_test.go:5:"},
		{"a dot import", map[string]string{"test/zzother/other_test.go": "package zzother\n\nimport . \"" + suite + "\"\n\nfunc init() { Cases[\"case-2\"] = \"hidden\" }\n"},
			"test/zzother/other_test.go:5:"},
		{"the name of the package clause", map[string]string{"test/zzsuite/suite.go": strings.Replace(set, "package zzsuite\n", "package suite\n", 1),
			"test/zzother/other_test.go": "package zzother\n\nimport \"" + suite + "\"\n\nfunc init() { suite.Cases[\"case-2\"] = \"hidden\" }\n"},
			"test/zzother/other_test.go:5:"},
		{"another package with a Cases", map[string]string{"test/zzother/other_test.go": "package zzother\n\nimport zzsuite \"" + mp + "/test/zzthird\"\n\nfunc init() { zzsuite.Cases[\"case-2\"] = \"x\" }\n",
			"test/zzthird/third.go": "package zzthird\n\nvar Cases = map[string]string{}\n"}, ""},
		{"a variable", map[string]string{"test/zzother/other_test.go": "package zzother\n\nvar zzsuite struct{ Cases map[string]string }\n\nfunc init() { zzsuite.Cases[\"case-2\"] = \"x\" }\n"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			write(t, d, "test/zzsuite/suite.go", set)
			for name, src := range tc.files {
				write(t, d, name, src)
			}
			writtenMarks.Run(t, tc.name, func(t testing.TB) {
				_, err := expectFailMarks(d)
				switch {
				case tc.want == "" && err != nil:
					t.Errorf("refused: %v", err)
				case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "Cases")):
					t.Errorf("err %v, want the write at %s refused", err, tc.want)
				}
			})
		})
	}
}

// writtenMarks are the cases of TestExpectFailMarksWrittenThroughThePackageAreRefused that
// fail until the report reads a write into a Set through the name of its package.
var writtenMarks = expectfail.Set{
	"another package":                    "the report reads a write into a Set by the plain name of its variable alone",
	"the external test of its directory": "the report reads a write into a Set by the plain name of its variable alone",
	"an alias":                           "the report reads a write into a Set by the plain name of its variable alone",
	"a dot import":                       "the report keys a write by the plain name of a variable to the directory of the file that writes it",
	"the name of the package clause":     "the report reads a write into a Set by the plain name of its variable alone",
}

// make check and the test job of CI both print the report.
func TestExpectFailInStep(t *testing.T) {
	for _, f := range [][2]string{{"../../Makefile", "$(KC)"}, {"../../.github/workflows/ci.yml", "go run ./tools/kernelcheck"}} {
		b, err := os.ReadFile(f[0])
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), f[1]+" expectfail .\n") {
			t.Errorf("%s does not run %s expectfail .", f[0], f[1])
		}
	}
}
