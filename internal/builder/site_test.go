// SPDX-License-Identifier: Apache-2.0

package builder

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/sumdb/dirhash"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The site's dist.yaml has four fields (08:401): release by digest, the plugin modules,
// bindings with sealedHooks and required (ADR-044 decision 22), and acceptLicenses;
// anything else, a release by tag, a malformed module, a module twice and a binding
// that boot's reader refuses are refused.
func TestReadSite(t *testing.T) {
	const release = "release: registry.example/aiops/release@sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" + "\n"
	sum := h1("echo")
	s, err := ReadSite([]byte(release + "plugins:\n  - {module: example.test/echo, version: v0.1.0, sum: " + sum + "}\n" +
		"bindings:\n  consumers: {operations: [acme/echo]}\n  sealedHooks: {internal/status: [acme/echo]}\n  required: {keys: [echoers], rows: [echo]}\n" +
		"acceptLicenses: [MPL-2.0]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Plugins) != 1 || s.Sums["example.test/echo"] != sum || len(s.Bindings.Consumers) != 1 || s.Bindings.SealedHooks[0].Hook != "internal/status" ||
		!slices.Equal(s.Bindings.RequiredKeys, []string{"echoers"}) || !slices.Equal(s.Bindings.RequiredRows, []string{"echo"}) || s.AcceptLicenses[0] != "MPL-2.0" {
		t.Errorf("site %+v", s)
	}
	for _, bad := range []string{
		"release: registry.example/aiops/release:1.0\n",
		release + "providers: {x: [acme/x]}\n",
		release + "plugins:\n  - {module: example.test/echo, version: latest, sum: " + sum + "}\n",
		release + "plugins:\n  - {module: example.test/echo, version: v0.1.0, sum: " + sum + "}\n  - {module: example.test/echo, version: v0.2.0, sum: " + sum + "}\n",
		release + "bindings:\n  consumers: {operations: [not an id]}\n",
		release + "acceptLicenses: [MIT AND GPL-2.0-only]\n",
	} {
		if _, err := ReadSite([]byte(bad)); err == nil {
			t.Errorf("ReadSite took %q", bad)
		}
	}
	// An unknown field is named by its line, not by the Go type the reader decodes into.
	if _, err := ReadSite([]byte(release + "modules: []\n")); err == nil || err.Error() != `dist.yaml:2: unknown field "modules"` {
		t.Errorf("an unknown field: %v", err)
	}
}

// Strict versions (ADR-044 decisions 10 and 20): a pinned module raised by the build
// fails unless --allow-bump names it, and passes with it, printed with the module that
// requires it; the five SDK modules and the root module fail with or without the flag, at
// the release version whatever the pins hold of them; a raise from v0 to v1, or across
// +incompatible, fails with it; a flag that names an unchanged module fails. A pin of
// a go.mod alone names no selected version, so a module the build list holds above it
// passes, as a release's own build list does.
func TestStrictVersions(t *testing.T) {
	release := []boot.DistPin{{Path: "golang.org/x/sync", Version: "v0.24.0", Sum: h1("sync")}, {Path: rootModule + "/sdk", Version: "v0.3.0", Sum: h1("sdk")},
		{Path: rootModule, Version: "v0.3.0", Sum: h1("root")},
		{Path: "example.test/zero", Version: "v0.9.0", Sum: h1("zero")}, {Path: "example.test/same", Version: "v1.0.0", Sum: h1("same")},
		{Path: "example.test/graph", Version: "v1.0.0", GoMod: h1("graph")}, {Path: Toolchain, Version: ToolchainVersion, Sum: ToolchainSum}}
	graph := "example.test/echo@v0.1.0 golang.org/x/sync@v0.25.0\nexample.test/echo@v0.1.0 example.test/sdk@v0.4.0\n"
	list := map[string]string{"golang.org/x/sync": "v0.25.0", "example.test/same": "v1.0.0", "example.test/graph": "v1.1.0", rootModule + "/sdk/testkit": "v0.3.0"}
	if _, _, err := strict(release, list, nil, graph); err == nil || !strings.Contains(err.Error(), "--allow-bump golang.org/x/sync admits the raise") {
		t.Errorf("a raise without the flag: %v", err)
	}
	bumps, admitted, err := strict(release, list, []string{"golang.org/x/sync"}, graph)
	if err != nil || len(bumps) != 1 || !strings.Contains(bumps[0], "pinned by the release at v0.24.0, is v0.25.0 in this build, required by example.test/echo@v0.1.0") ||
		admitted["golang.org/x/sync"] != "v0.24.0" {
		t.Errorf("a raise with the flag: %v, %v, %v", bumps, admitted, err)
	}
	for _, c := range []struct {
		list  map[string]string
		allow []string
		want  string
	}{
		{map[string]string{rootModule + "/sdk": "v0.4.0"}, []string{rootModule + "/sdk"}, "which --allow-bump never names"},
		// An SDK module that neither release binary links has no zip sum among the pins,
		// and the release version holds it all the same (ADR-044 decision 20).
		{map[string]string{rootModule + "/sdk/testkit": "v0.4.0"}, nil, rootModule + "/sdk/testkit, pinned by the release at v0.3.0, is v0.4.0 in this build"},
		{map[string]string{rootModule + "/sdk/testkit": "v0.4.0"}, []string{rootModule + "/sdk/testkit"}, "which --allow-bump never names"},
		{map[string]string{rootModule: "v0.4.0"}, nil, "which --allow-bump never names"},
		{map[string]string{"example.test/zero": "v1.0.0"}, []string{"example.test/zero"}, "changes the major"},
		{map[string]string{}, []string{"example.test/same"}, "--allow-bump example.test/same names a module whose version this build does not change"},
	} {
		if _, _, err := strict(release, c.list, c.allow, graph); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v with %v: %v, want %q", c.list, c.allow, err, c.want)
		}
	}
	// From S2b the two remote modules are release modules too, held at the release
	// version with or without the flag (ADR-044 decisions 20 and 28).
	for _, m := range []string{"sdk/remote", "sdk/remotehost"} {
		for _, allow := range [][]string{nil, {rootModule + "/" + m}} {
			_, _, err := strict(release, map[string]string{rootModule + "/" + m: "v0.4.0"}, allow, graph)
			if err == nil || !strings.Contains(err.Error(), rootModule+"/"+m+", pinned by the release at v0.3.0, is v0.4.0 in this build") ||
				!strings.Contains(err.Error(), "which --allow-bump never names") {
				t.Errorf("a raise of %s with %v: %v", m, allow, err)
			}
		}
	}
}

// The local path runs the pinned toolchain module from the module source, checked
// against the sum the signed manifest records, never the host's (ADR-044 decision 16):
// a module whose sum differs is refused, and one that matches is extracted under the
// builder's cache with its commands executable, once.
func TestTree(t *testing.T) {
	if runtime.GOOS+"-"+runtime.GOARCH != "linux-amd64" {
		if _, err := Tree(t.TempDir(), t.TempDir(), ToolchainSum); err == nil || !strings.Contains(err.Error(), "no toolchain module for") {
			t.Errorf("another host: %v", err)
		}
		return
	}
	modcache, sum := toolchainZip(t)
	cache := t.TempDir()
	if _, err := Tree(modcache, cache, h1("another tree")); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("another sum: %v", err)
	}
	goroot, err := Tree(modcache, cache, sum)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Go{Bin: filepath.Join(goroot, "bin", "go")}.Run(context.Background())
	if err != nil || string(out) != "go\n" {
		t.Errorf("the extracted go: %q, %v", out, err)
	}
	if again, err := Tree(modcache, cache, sum); err != nil || again != goroot {
		t.Errorf("a second extraction: %v", err)
	}
}

// toolchainZip writes into a module source of its own a toolchain module of three files
// at the pinned version, and returns the source and the sum of the zip.
func toolchainZip(t *testing.T) (string, string) {
	t.Helper()
	modcache := t.TempDir()
	dir := filepath.Join(modcache, "golang.org", "toolchain", "@v")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, ToolchainVersion+".zip")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, data := range map[string]string{"bin/go": "#!/bin/sh\necho go\n", "LICENSE": "a licence\n", "pkg/tool/linux_amd64/compile": "#!/bin/sh\n"} {
		w, _ := zw.Create(Toolchain + "@" + ToolchainVersion + "/" + name)
		_, _ = w.Write([]byte(data))
	}
	if err := zw.Close(); err != nil || f.Close() != nil {
		t.Fatal(err)
	}
	sum, err := dirhash.HashZip(file, dirhash.Hash1)
	if err != nil {
		t.Fatal(err)
	}
	return modcache, sum
}

// The signed manifest of a release records, for each of the six modules it serves, the
// hash of its zip and of its go.mod as its module source serves them, whether or not a
// release binary compiles it; a site's scratch module requires each, and a site's build
// checks each file of the six that its module source serves against the manifest
// (ADR-044 decisions 8, 37 and 40). Here the module source serves six modules of two
// files at a version, and the site's plugin module is one whose main imports
// sdk/remotehost, which no release binary compiles. Its files and its go.sum are written
// here from the served zips and no go command runs, so the requirements that the remote
// modules gain leave the case as it is. With another zip of sdk/remotehost in the
// module source the site's build fails: naming the plugin's go.sum and the signed
// manifest where that go.sum records the other zip, and on the pin where the plugin's
// zip holds no go.sum. Before, the pins held no line of the module, the first passed
// and go took the hash of the second from the module source, checked against nothing.
func TestPinOfEachServedModule(t *testing.T) {
	const version, plugin = "v0.3.0", "example.test/remote"
	remotehost := rootModule + "/sdk/remotehost"
	file := func(src string, m module.Version, ext string) string {
		esc, _ := module.EscapePath(m.Path)
		return filepath.Join(src, esc, "@v", m.Version+ext)
	}
	// serve returns a module source of the six, with another zip of sdk/remotehost when
	// other is set, and of the plugin module: v0.1.0 holds no go.sum, and v0.2.0 the
	// go.sum of an author who resolved with that source.
	serve := func(other bool) string {
		src := t.TempDir()
		for _, m := range sdkModules {
			files := map[string]string{"go.mod": "module " + m + "\n\ngo 1.26.0\n", "doc.go": "package x\n"}
			if m == remotehost && other {
				files["other.go"] = "package x\n"
			}
			if err := serveModule(module.Version{Path: m, Version: version}, moduleDir(t, files), src); err != nil {
				t.Fatal(err)
			}
		}
		at := module.Version{Path: remotehost, Version: version}
		zip, err := dirhash.HashZip(file(src, at, ".zip"), dirhash.Hash1)
		mod, merr := dirhash.Hash1([]string{"go.mod"}, func(string) (io.ReadCloser, error) { return os.Open(file(src, at, ".mod")) })
		if err != nil || merr != nil {
			t.Fatal(err, merr)
		}
		files := map[string]string{"go.mod": "module " + plugin + "\n\ngo 1.26.0\n\nrequire " + remotehost + " " + version + "\n",
			"main.go": "package main\n\nimport _ \"" + remotehost + "\"\n\nfunc main() {}\n"}
		err = serveModule(module.Version{Path: plugin, Version: "v0.1.0"}, moduleDir(t, files), src)
		files["go.sum"] = remotehost + " " + version + " " + zip + "\n" + remotehost + " " + version + "/go.mod " + mod + "\n"
		if err = errors.Join(err, serveModule(module.Version{Path: plugin, Version: "v0.2.0"}, moduleDir(t, files), src)); err != nil {
			t.Fatal(err)
		}
		return src
	}
	same, other := serve(false), serve(true)
	own, err := (&build{q: Request{ModCache: same}}).ownSums(version, true)
	if err != nil {
		t.Fatal(err)
	}
	var pins []boot.DistPin
	for _, m := range sdkModules {
		pins = append(pins, boot.DistPin{Path: m, Version: version, Sum: own[m+" "+version], GoMod: own[m+" "+version+"/go.mod"]})
	}
	// site writes the scratch module of a site's build of the plugin at v on the release
	// of pins, from the module source src.
	site := func(src, v string) (*build, error) {
		p := module.Version{Path: plugin, Version: v}
		sum, err := dirhash.HashZip(file(src, p, ".zip"), dirhash.Hash1)
		if err != nil {
			return nil, err
		}
		b := &build{q: Request{ModCache: src}, scratch: t.TempDir(), recorded: map[string]string{},
			release: &boot.Distribution{Pins: pins, Modules: []boot.DistModule{{GoModule: boot.GoModule{Path: rootModule, Version: version}}}},
			site:    Site{Plugins: []module.Version{p}, Sums: map[string]string{plugin: sum}}}
		return b, b.module(t.Context())
	}
	marks := expectfail.Set{
		"the release records each": "S2b records a pin for each served module (ADR-044 decision 40)",
		"a site requires each":     "S2b records a pin for each served module (ADR-044 decision 40)",
		"a go.sum against the pin": "S2b records a pin for each served module (ADR-044 decision 40)",
		"no go.sum, on the pin":    "S2b records a pin for each served module (ADR-044 decision 40)",
	}
	marks.Run(t, "the release records each", func(t testing.TB) {
		if len(own) != 2*len(sdkModules) {
			t.Errorf("%d hashes for the six modules: %v", len(own), own)
		}
		for _, m := range sdkModules {
			at := module.Version{Path: m, Version: version}
			zip, err := dirhash.HashZip(file(same, at, ".zip"), dirhash.Hash1)
			mod, merr := dirhash.Hash1([]string{"go.mod"}, func(string) (io.ReadCloser, error) { return os.Open(file(same, at, ".mod")) })
			if err != nil || merr != nil || own[m+" "+version] != zip || own[m+" "+version+"/go.mod"] != mod {
				t.Errorf("%s: %q and %q, want %q and %q (%v, %v)", m, own[m+" "+version], own[m+" "+version+"/go.mod"], zip, mod, err, merr)
			}
		}
	})
	marks.Run(t, "a site requires each", func(t testing.TB) {
		for _, v := range []string{"v0.1.0", "v0.2.0"} {
			b, err := site(same, v)
			if err != nil {
				t.Fatalf("the plugin at %s: %v", v, err)
			}
			gomod, err := os.ReadFile(filepath.Join(b.scratch, "go.mod"))
			sum, serr := os.ReadFile(filepath.Join(b.scratch, "go.sum"))
			f, perr := modfile.Parse("go.mod", gomod, nil)
			if err = errors.Join(err, serr, perr); err != nil {
				t.Fatal(err)
			}
			for _, m := range sdkModules {
				if !slices.ContainsFunc(f.Require, func(r *modfile.Require) bool { return r.Mod.Path == m && r.Mod.Version == version }) {
					t.Errorf("the plugin at %s: the scratch module does not require %s %s", v, m, version)
				}
				if line := m + " " + version + " " + own[m+" "+version] + "\n"; !strings.Contains(string(sum), line) {
					t.Errorf("the plugin at %s: the scratch go.sum lacks %q", v, line)
				}
			}
		}
	})
	marks.Run(t, "a go.sum against the pin", func(t testing.TB) {
		_, err := site(other, "v0.2.0")
		for _, want := range []string{"the go.sum of " + plugin + " records " + remotehost + " " + version + " h1:",
			", and the release's signed manifest records " + own[remotehost+" "+version]} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("another zip of sdk/remotehost that the plugin's go.sum records: %v, want %q", err, want)
			}
		}
	})
	marks.Run(t, "no go.sum, on the pin", func(t testing.TB) {
		_, err := site(other, "v0.1.0")
		for _, want := range []string{"the module source serves " + remotehost + " " + version + " h1:",
			", and the release's signed manifest records " + own[remotehost+" "+version]} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("another zip of sdk/remotehost and a plugin with no go.sum: %v, want %q", err, want)
			}
		}
	})
}
