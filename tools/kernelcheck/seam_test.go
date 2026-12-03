package main

import (
	"os"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The fence of the seam of ADR-044 decision 32: in the repository the seam of the kernel
// side, Over, is referenced by the directory of its own package, its tests included, and
// by internal/remotesuite, and by nothing else, tests included (ADR-044 decision 37).
// The name is the file's own import name, so an alias or a dot import does not hide a
// use.
func TestSeam(t *testing.T) {
	const imp = "import \"" + mp + "/sdk/remote/kernelside\"\n"
	const use = "var _ = kernelside.Over\n"
	for _, tc := range []struct {
		name, file, src string
		fail            bool
	}{
		{"another function of the kernel side", "plugins/remote/proxy.go", "package remote\n" + imp + "var _ = kernelside.Dial\n", false},
		{"the proxy", "plugins/remote/proxy.go", "package remote\n" + imp + use, true},
		{"a test outside", "cmd/aiopsctl/check_test.go", "package main\n" + imp + use, true},
		{"an alias", "internal/builder/b.go", "package builder\nimport ks \"" + mp + "/sdk/remote/kernelside\"\nvar _ = ks.Over\n", true},
		{"a dot import", "plugins/remote/proxy.go", "package remote\nimport . \"" + mp + "/sdk/remote/kernelside\"\nvar _ = Over\n", true},
		{"a package below the kernel side", "sdk/remote/kernelside/sub/s.go", "package sub\n" + imp + use, true},
		{"another package named kernelside", "plugins/remote/proxy.go", "package remote\nimport kernelside \"example.com/other\"\nvar _ = kernelside.Over\n", false},
		{"its own package", "sdk/remote/kernelside/x_test.go", "package kernelside_test\n" + imp + use, false},
		{"the check runner", "internal/remotesuite/run.go", "package remotesuite\n" + imp + use, false},
		{"testdata", "plugins/remote/testdata/p.go", "package p\n" + imp + use, false},
		// The go command builds and tests a package under node_modules as any other.
		{"node_modules", "sdk/remote/def/node_modules/x/x_test.go", "package x_test\n" + imp + use, true},
	} {
		d := t.TempDir()
		write(t, d, tc.file, tc.src)
		seamMarks.Run(t, tc.name, func(t testing.TB) {
			if err := checkSeams(d); (err != nil) != tc.fail {
				t.Errorf("%s, %s: fail=%v, err=%v", tc.name, tc.file, tc.fail, err)
			}
		})
	}
}

// seamMarks are the cases of TestSeam that fail until the fence reads a directory named
// node_modules.
var seamMarks = expectfail.Set{
	"node_modules": "the fence skips every directory named node_modules, which the go command builds",
}

// make check and the test job of CI both hold the fence.
func TestSeamInStep(t *testing.T) {
	for _, f := range [][2]string{{"../../Makefile", "$(KC)"}, {"../../.github/workflows/ci.yml", "go run ./tools/kernelcheck"}} {
		b, err := os.ReadFile(f[0])
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), f[1]+" seam .\n") {
			t.Errorf("%s does not run %s seam .", f[0], f[1])
		}
	}
}
