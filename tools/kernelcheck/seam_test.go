package main

import (
	"slices"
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
		// An import path can name a directory whose name begins with a dot, so a package
		// under .claude is built once a file imports it: the fence reads it as any other,
		// but under the .claude of the root of the repository, which may hold other working
		// copies of the repository.
		{"a nested .claude", "internal/.claude/x/x.go", "package x\n" + imp + use, true},
		{"the .claude of the root", ".claude/worktrees/w/plugins/remote/proxy.go", "package remote\n" + imp + use, false},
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
// .claude below the root of the repository.
var seamMarks = expectfail.Set{
	"a nested .claude": "the fence skips every directory named .claude, which an import path can name",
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
	if err := checkSeams(d); err == nil || !strings.Contains(err.Error(), "plugins/remote/proxy.go: references Over") {
		t.Errorf("the seam under the name of its clause: %v", err)
	}
	if err := checkTestCtor(d); err == nil || !strings.Contains(err.Error(), "plugins/a/a.go: references NewForTest") {
		t.Errorf("NewForTest under the name of its clause: %v", err)
	}
}

// make check and the test job of CI both hold the fence.
func TestSeamInStep(t *testing.T) {
	for _, f := range [][2]string{{"../../Makefile", "$(KC)"}, {"../../.github/workflows/ci.yml", "go run ./tools/kernelcheck"}} {
		if !slices.Contains(commands(t, f[0]), f[1]+" seam .") {
			t.Errorf("%s does not run %s seam .", f[0], f[1])
		}
	}
}
