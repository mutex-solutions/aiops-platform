// SPDX-License-Identifier: Apache-2.0

package builder

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/module"
)

// Both binaries that dist build writes, a release's, a site's and the throwaway one of
// plugin smoke, embed the release's shipped bundles and profiles, as cmd/aiops and
// cmd/aiopsctl do (ADR-060 decision 27). The builder job boots the server of plugin
// smoke on a home that holds no aiops-core (cmd/aiopsctl, TestDistBuildSignAndUse).
func TestGeneratedMainsShipTheReleaseFiles(t *testing.T) {
	for name, src := range map[string]string{"cmd/aiops": aiopsMain, "cmd/aiopsctl": aiopsctlMain} {
		if !strings.Contains(src, "Shipped: dist.Shipped(site.Modules()...)") {
			t.Errorf("the %s that dist build writes embeds no shipped file of the release", name)
		}
	}
}

// The server that dist build writes is the network allow-list of a remote plugin too, as
// cmd/aiops is, since a unit runs it from the image of the kernel (ADR-047, addition of
// 2026-12-23).
func TestTheGeneratedServerServesTheAllowList(t *testing.T) {
	mains := map[string]string{"the server of dist build": aiopsMain}
	for _, dir := range []string{"aiops", "aiops-contrib"} {
		main, err := os.ReadFile(filepath.Join("..", "..", "cmd", dir, "main.go"))
		if err != nil {
			t.Fatal(err)
		}
		mains["cmd/"+dir] = string(main)
	}
	const branch = "if len(os.Args) > 1 && os.Args[1] == \"egress\" {\n\t\tctx, _ := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)\n\t\tos.Exit(egress.Run(ctx, os.Args[2:], os.Stderr))\n\t}\n"
	for name, src := range mains {
		if !strings.Contains(src, branch) {
			t.Errorf("%s does not run aiops egress", name)
		}
	}
}

// The file with the key of the update check is in the main package while the server is linked, and gone after it, also
// when the link fails. Without a key there is none (ADR-069 decision 12). The program that links is a shell here.
func TestTheUpdateKeyIsThereForTheLinkAlone(t *testing.T) {
	for _, c := range []struct {
		key    []byte
		end    string
		during string
	}{{nil, "0", ""}, {make([]byte, 32), "0", "update_check_key.go\n"}, {make([]byte, 32), "1", "update_check_key.go\n"}} {
		dir := moduleDir(t, map[string]string{"build": "ls cmd/aiops > seen\nexit " + c.end + "\n"})
		main := filepath.Join(dir, "cmd", "aiops")
		if err := os.MkdirAll(main, 0o755); err != nil {
			t.Fatal(err)
		}
		b := &build{scratch: dir, q: Request{Root: "v0.1.1", UpdateKey: c.key}}
		err := b.linkServer(t.Context(), Go{Bin: "sh", Dir: dir}, filepath.Join(dir, "out"))
		seen, serr := os.ReadFile(filepath.Join(dir, "seen"))
		left, lerr := os.ReadDir(main)
		if (err == nil) != (c.end == "0") || serr != nil || string(seen) != c.during || lerr != nil || len(left) > 0 {
			t.Errorf("the key %x, exit %s: %v, the link sees %q (%v) and leaves %v (%v)", c.key, c.end, err, seen, serr, left, lerr)
		}
	}
}

// The table that dist build writes, of a release and of a site, hands on its factory,
// Proxy of the package that declares aiops/remote in one of the six release modules, in
// one function more beside Modules, which the generated Load passes to dist.Table, and
// nil for a table that holds no such package. A function of that name in a package of
// any other id, or in a package of a site module, which may claim the id, is not read;
// and a release's aiops/remote that declares no Proxy, here one of that form under
// another name, is refused (ADR-044 decision 39). The modules are written here, so no
// proxy code is needed.
func TestTheTableHandsOnTheFactoryOfTheRelease(t *testing.T) {
	clock, err := os.ReadFile(filepath.Join("..", "..", "plugins", "clock", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	const proxy = "\nfunc Proxy(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error) { return kernel.Plugin{}, nil }\n"
	// serve writes the zip of m into the module source, with a plugin package in each
	// directory of pkgs: its id, and the code that follows its var Plugin.
	serve := func(m module.Version, pkgs map[string][2]string) string {
		files := map[string]string{"go.mod": "module " + m.Path + "\n\ngo 1.26.0\n"}
		for dir, p := range pkgs {
			files[dir+"/plugin.yaml"] = strings.Replace(string(clock), "id: aiops/clock", "id: "+p[0], 1)
			files[dir+"/plugin.go"] = "package " + dir + "\n\nimport (\n\tlaunch \"" + rootModule + "/sdk/def/launch/v0\"\n\t\"" + rootModule + "/sdk/kernel\"\n)\n\nvar Plugin kernel.Plugin\n" + p[1]
		}
		if err := serveModule(m, moduleDir(t, files), source); err != nil {
			t.Fatal(err)
		}
		esc, _ := module.EscapePath(m.Path)
		return filepath.Join(source, esc, "@v", m.Version+".zip")
	}
	release := serve(module.Version{Path: rootModule, Version: "v0.3.0"}, map[string][2]string{"remote": {"aiops/remote", proxy}, "other": {"aiops/other", proxy}})
	bare := serve(module.Version{Path: rootModule, Version: "v0.4.0"}, map[string][2]string{"remote": {"aiops/remote", strings.Replace(proxy, "Proxy", "Build", 1)}})
	site := serve(module.Version{Path: "example.test/site", Version: "v0.1.0"}, map[string][2]string{"remote": {"aiops/remote", proxy}, "own": {"acme/own", proxy}})
	rel, err := tablePackages(release, rootModule, "v0.3.0")
	if err != nil {
		t.Fatal(err)
	}
	own, err := tablePackages(site, "example.test/site", "v0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	const fn = "func Remote() func(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error) {\n\treturn "
	const fresh = `reg.NewModules = func() (boot.ModuleTable, error) {
		fresh, err := table()
		return fresh.Modules, err
	}`
	for _, c := range []struct {
		name  string
		table []tablePlugin
		want  string
	}{
		{"the table of a release", rel, "p1.Proxy"},
		{"the table of a site", slices.Concat(rel, own), "p1.Proxy"},
		{"the table of a site on a release with no aiops/remote", slices.Concat(rel[:1], own), "nil"},
	} {
		src := siteGo(c.table, "")
		if _, err := parser.ParseFile(token.NewFileSet(), "site.go", src, 0); err != nil ||
			!bytes.Contains(src, []byte(fn+c.want+"\n}")) || !bytes.Contains(src, []byte("dist.Table(Remote(), Modules()...)")) ||
			!bytes.Contains(src, []byte(fresh)) {
			t.Errorf("%s: %v\n%s", c.name, err, src)
		}
	}
	if _, err := tablePackages(bare, rootModule, "v0.4.0"); err == nil || !strings.Contains(err.Error(), rootModule+"/remote declares aiops/remote and no func Proxy") {
		t.Errorf("a release's aiops/remote with no factory: %v", err)
	}
	// A package that holds the hand-written half of a Python plugin is no Go plugin of the
	// release, and the module table holds none of it (ADR-048 decision 26; G4-D24).
	python := module.Version{Path: rootModule, Version: "v0.5.0"}
	files := map[string]string{"go.mod": "module " + rootModule + "\n\ngo 1.26.0\n",
		"py/plugin.yaml": "id: aiops-test/py\n", "py/plugin.toml": "id = \"aiops-test/py\"\n"}
	if err := serveModule(python, moduleDir(t, files), source); err != nil {
		t.Fatal(err)
	}
	esc, _ := module.EscapePath(python.Path)
	if ps, err := tablePackages(filepath.Join(source, esc, "@v", python.Version+".zip"), rootModule, python.Version); err != nil || len(ps) != 0 {
		t.Errorf("a Python plugin directory in the table = %v, %v; want no package and no error", ps, err)
	}
}

// A connector pack is no plugin of the module table: it has a manifest and no code. A manifest beside code
// that declares no plugin is still refused, whatever it says of its runtimes.
func TestTheTableHoldsNoPack(t *testing.T) {
	pack, err := os.ReadFile(filepath.Join("..", "..", "examples", "reference-pack", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for version, x := range map[string]struct{ code, want string }{"v0.6.0": {}, "v0.7.0": {"package pack\n", "declares neither var Plugin nor func New()"}} {
		m, source := module.Version{Path: rootModule, Version: version}, t.TempDir()
		files := map[string]string{"go.mod": "module " + rootModule + "\n\ngo 1.26.0\n", "pack/plugin.yaml": string(pack), "pack/bundle.yaml": "name: pack\n"}
		if x.code != "" {
			files["pack/pack.go"] = x.code
		}
		if err := serveModule(m, moduleDir(t, files), source); err != nil {
			t.Fatal(err)
		}
		esc, _ := module.EscapePath(m.Path)
		ps, err := tablePackages(filepath.Join(source, esc, "@v", version+".zip"), rootModule, version)
		if len(ps) != 0 || (err == nil) != (x.want == "") || err != nil && !strings.Contains(err.Error(), x.want) {
			t.Errorf("a pack with the code %q: %v, %v; want no plugin and the error %q", x.code, ps, err, x.want)
		}
	}
}
