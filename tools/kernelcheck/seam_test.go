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
		// The cross tests of serve() drive the kernel side through the seam, as G4-D22
		// decides (the addition of 2026-12-11 under ADR-044 decision 37).
		{"the cross tests of serve()", "test/remotewire/python_test.go", "package remotewire\n" + imp + use, false},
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
		if err := checkSeams(d); (err != nil) != tc.fail {
			t.Errorf("%s, %s: fail=%v, err=%v", tc.name, tc.file, tc.fail, err)
		}
	}
}

// A violation must identify where that particular seam can be used. Only
// the kernel-side seam admits the cross tests (ADR-044 decision 37).
func TestSeamDiagnosticNamesTheAllowedDirectories(t *testing.T) {
	for _, pkg := range []string{"sdk/remote/kernelside", "plugins/remote"} {
		root := t.TempDir()
		write(t, root, "test/dist/bad.go", "package dist\nimport remote \""+mp+"/"+pkg+"\"\nvar _ = remote.Over\n")
		err := checkSeams(root)
		if err == nil || !strings.Contains(err.Error(), "test/dist/bad.go: references Over") {
			t.Fatalf("%s: want the offending reference, got %v", pkg, err)
		}
		if pkg == "sdk/remote/kernelside" {
			expectfail.Run(t, "the kernel-side seam diagnostic omits the cross tests", func(t testing.TB) {
				if !strings.Contains(err.Error(), "test/remotewire") {
					t.Errorf("%s: missing cross-test exception: %v", pkg, err)
				}
			})
		} else if strings.Contains(err.Error(), "test/remotewire") {
			t.Errorf("%s: unexpected cross-test exception: %v", pkg, err)
		}
		if !strings.Contains(err.Error(), "internal/remotesuite") {
			t.Errorf("%s: missing check runner: %v", pkg, err)
		}
	}
}

// The second seam, Over of the proxy plugin (ADR-044 decision 32, its note of
// 2026-12-05; answer G2-Q4 of the owner answers of 2026-12-05 on group 2): its own
// package and internal/remotesuite reference it, tests included, and nothing else does,
// the internal package of the proxy and the test distribution among them. The factories
// of the package, Proxy and Factory, take no connection and are no seam. A //go:linkname
// into the package of the seam or a package below it reaches the code of the proxy, and
// a dial that its caller chooses, with no Over, and is refused outside the fence
// (s2b-report §4 (ae) 8).
func TestSeamOfTheProxy(t *testing.T) {
	const imp = "import \"" + mp + "/plugins/remote\"\n"
	const link = "package main\n\nimport _ \"unsafe\"\n\n//go:linkname newProxy " + mp
	for _, tc := range []struct {
		name, file, src string
		fail            bool
	}{
		{"its own package", "plugins/remote/remote_test.go", "package remote_test\n" + imp + "var _ = remote.Over\n", false},
		{"the check runner", "internal/remotesuite/run.go", "package remotesuite\n" + imp + "var _ = remote.Over\n", false},
		{"the factories", "test/dist/dist.go", "package testdist\n" + imp + "var _, _ = remote.Proxy, remote.Factory\n", false},
		{"the test distribution", "test/dist/dist.go", "package testdist\n" + imp + "var _ = remote.Over\n", true},
		{"the internal package of the proxy", "plugins/remote/internal/proxy/p.go", "package proxy\n" + imp + "var _ = remote.Over\n", true},
		{"a test outside", "test/remotewire/cmd/echo/main_test.go", "package main\nimport r \"" + mp + "/plugins/remote\"\nvar _ = r.Over\n", true},
		{"a go:linkname to the seam", "cmd/aiopsctl/link.go", link + "/plugins/remote.Over\nfunc newProxy()\n", true},
		{"a go:linkname into the internal package of the proxy", "cmd/aiopsctl/link.go", link + "/plugins/remote/internal/proxy.New\nfunc newProxy()\n", true},
		{"a go:linkname to a look-alike package below", "cmd/aiopsctl/link.go", link + "/plugins/remotex/internal/proxy.New\nfunc newProxy()\n", false},
	} {
		d := t.TempDir()
		write(t, d, "plugins/remote/plugin.go", "package remote\n")
		write(t, d, tc.file, tc.src)
		if err := checkSeams(d); (err != nil) != tc.fail {
			t.Errorf("%s, %s: fail=%v, err=%v", tc.name, tc.file, tc.fail, err)
		}
	}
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
