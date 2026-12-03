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
// use. A //go:linkname directive that names a symbol of the kernel side's package
// reaches it with no import, and is refused outside the fence as a reference is.
func TestSeam(t *testing.T) {
	const imp = "import \"" + mp + "/sdk/remote/kernelside\"\n"
	const use = "var _ = kernelside.Over\n"
	const link = "package remotehost_test\n\nimport _ \"unsafe\"\n\n//go:linkname over " + mp + "/sdk/remote/kernelside."
	for _, tc := range []struct {
		name, file, src string
		fail            bool
	}{
		{"a go:linkname", "sdk/remotehost/zz_link_test.go", link + "Over\nfunc over()\n", true},
		{"a go:linkname to another symbol of the kernel side", "sdk/remotehost/zz_link_test.go", link + "newConn\nfunc over()\n", true},
		{"a go:linkname to a method of the kernel side", "plugins/remote/proxy.go", "package remote\n\nimport _ \"unsafe\"\n\n//go:linkname m " + mp + "/sdk/remote/kernelside.(*Conn).Close\nfunc m()\n", true},
		{"a go:linkname in its own package", "sdk/remote/kernelside/link.go", strings.Replace(link, "package remotehost_test", "package kernelside", 1) + "Over\nfunc over()\n", false},
		{"a go:linkname to a look-alike package", "sdk/remotehost/zz_link_test.go", strings.Replace(link, "kernelside.", "kernelsidex.", 1) + "Over\nfunc over()\n", false},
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

// seamMarks are the cases of TestSeam that fail until the fence reads the //go:linkname
// directives.
var seamMarks = expectfail.Set{
	"a go:linkname": "the fence reads no //go:linkname directive",
	"a go:linkname to another symbol of the kernel side": "the fence reads no //go:linkname directive",
	"a go:linkname to a method of the kernel side":       "the fence reads no //go:linkname directive",
}

// An import with no name binds the name of the package clause, which a rename of the
// clause changes and the directory keeps: the fence of the seam and the check of
// NewForTest read the name from the clause of the fenced package.
func TestSeamReadsThePackageClause(t *testing.T) {
	d := t.TempDir()
	write(t, d, "sdk/remote/kernelside/k.go", "package kside\n")
	write(t, d, "sdk/remote/kernelside/k_test.go", "package kernelside_test\n")
	write(t, d, "plugins/remote/proxy.go", "package remote\nimport \""+mp+"/sdk/remote/kernelside\"\nvar _ = kside.Over\n")
	write(t, d, "sdk/kernel/k.go", "package kern\n")
	write(t, d, "plugins/a/a.go", "package a\nimport \""+mp+"/sdk/kernel\"\nvar _ = kern.NewForTest\n")
	expectfail.Run(t, "the fence and the check take the name of a package from the last element of its path", func(t testing.TB) {
		if err := checkSeams(d); err == nil || !strings.Contains(err.Error(), "plugins/remote/proxy.go: references Over") {
			t.Errorf("the seam under the name of its clause: %v", err)
		}
		if err := checkTestCtor(d); err == nil || !strings.Contains(err.Error(), "plugins/a/a.go: references NewForTest") {
			t.Errorf("NewForTest under the name of its clause: %v", err)
		}
	})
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
