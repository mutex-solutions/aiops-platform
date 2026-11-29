package main

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const xfImport = `"` + mp + `/sdk/testkit/expectfail"`

// xfail stands in for the mark of ADR-063 decision 29 until the mark is written: it runs
// the test again, alone, in a second process of the test binary, where body runs on t. A
// test that fails there passes here and logs why it was expected to; one that passes
// there, or ends in any other way, fails here. Its log line gives the line of the mark,
// the test and the reason, and make check lists and counts those lines until the report
// of the marks exists.
func xfail(t *testing.T, reason string, body func(*testing.T)) {
	t.Helper()
	if os.Getenv("EXPECTFAIL_STAND_IN") == t.Name() {
		body(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1")
	cmd.Env = append(os.Environ(), "EXPECTFAIL_STAND_IN="+t.Name())
	out, _ := cmd.CombinedOutput()
	if cmd.ProcessState.ExitCode() != 1 {
		t.Errorf("marked expected to fail (%s) and it does not fail: remove the mark\n%s", reason, out)
		return
	}
	t.Logf("%s: expected to fail (%s): it fails\n%s", t.Name(), reason, out)
}

// make check reports and counts every test that is marked expected to fail (ADR-063
// decision 29): each call of expectfail.Run with the test that holds it, and each case
// of an expectfail.Set, in every module of the repository, under any import name, with
// the reason. Nothing under testdata is a test of the repository.
func TestExpectFailMarks(t *testing.T) {
	xfail(t, "the report of the marks is a stub that lists none", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, "boot/a_test.go", "package boot\n\nimport (\n\t\"testing\"\n\n\t"+xfImport+"\n)\n\n"+
			"func TestDial(t *testing.T) {\n\texpectfail.Run(t, \"the proxy is not written\", func(t testing.TB) {})\n}\n\n"+
			"var cells = expectfail.Set{\n\t\"11.1/stub\": \"no stub\",\n\t\"11.2\":      `no stub either`,\n}\n")
		write(t, d, "sdk/def/b_test.go", "package def\n\nimport (\n\t\"testing\"\n\n\txf "+xfImport+"\n)\n\n"+
			"func TestOther(t *testing.T) {\n\tt.Run(\"sub\", func(t *testing.T) { xf.Run(t, \"later\", nil) })\n\tprintln(len([]int{1}))\n}\n")
		// Its own Run and Set, and another package of that name: none is the mark.
		write(t, d, "loader/c_test.go", "package loader\n\nimport expectfail \"example.com/other\"\n\n"+
			"var _ = expectfail.Set{\"a\": \"b\"}\n\nfunc f() { expectfail.Run(nil, \"x\", nil) }\n")
		write(t, d, "loader/testdata/d_test.go", "package d\n\nimport "+xfImport+"\n\nvar _ = expectfail.Set{\"a\": \"b\"}\n")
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
	})
}

// A mark is reported with its reason, so the reason is written where the mark is: a
// reason or a case name that is not a string literal is refused.
func TestExpectFailMarksNeedALiteralReason(t *testing.T) {
	xfail(t, "the report of the marks is a stub that refuses nothing", func(t *testing.T) {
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
	})
}

// make check and the test job of CI both print the report.
func TestExpectFailInStep(t *testing.T) {
	xfail(t, "neither make check nor the test job runs the report", func(t *testing.T) {
		for _, f := range [][2]string{{"../../Makefile", "$(KC)"}, {"../../.github/workflows/ci.yml", "go run ./tools/kernelcheck"}} {
			b, err := os.ReadFile(f[0])
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(b), f[1]+" expectfail .\n") {
				t.Errorf("%s does not run %s expectfail .", f[0], f[1])
			}
		}
	})
}
