// SPDX-License-Identifier: Apache-2.0

package builder

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// servedDirs are the directories of the six modules that a release serves: the root
// module and the five SDK modules (ADR-044 decision 28; ADR-063 decision 43).
var servedDirs = []string{".", "sdk", "sdk/kernel", "sdk/testkit", "sdk/remote", "sdk/remotehost"}

// The builder serves the six modules, and the served copy of the go.mod of each, the
// root module's and the five SDK modules', names the version in its require lines of
// the repository's modules and holds no replace line, and differs from the repository's
// file in nothing else (ADR-060 decision 21; ADR-044 decisions 23 and 28).
func TestServedGoMod(t *testing.T) {
	const version = "v0.2.0-s2a.1"
	marks := expectfail.Set{
		"sdk/remote":     "S2b makes them release modules (ADR-044 decisions 28 and 29)",
		"sdk/remotehost": "S2b makes them release modules (ADR-044 decisions 28 and 29)",
	}
	for _, dir := range servedDirs {
		marks.Run(t, dir, func(t testing.TB) {
			if m := strings.TrimSuffix(rootModule+"/"+dir, "/."); !slices.Contains(sdkModules, m) {
				t.Errorf("the builder does not serve %s", m)
			}
			orig, err := os.ReadFile(filepath.Join("..", "..", dir, "go.mod"))
			if err != nil {
				t.Fatal(err)
			}
			served, err := Served(orig, version)
			if err != nil {
				t.Fatal(err)
			}
			f, err := modfile.Parse("go.mod", served, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(f.Replace) > 0 {
				t.Errorf("%s: the served copy keeps %d replace lines", dir, len(f.Replace))
			}
			for _, r := range f.Require {
				if strings.HasPrefix(r.Mod.Path+"/", rootModule+"/") && r.Mod.Version != version {
					t.Errorf("%s: the served copy requires %s %s", dir, r.Mod.Path, r.Mod.Version)
				}
			}
			if a, b := rest(string(orig)), rest(string(served)); a != b {
				t.Errorf("%s: the served copy differs outside its repository requirements and replace lines:\n%s\n----\n%s", dir, a, b)
			}
		})
	}
}

// One serving of the tree writes six zips that share no file, and a directory that
// holds a go.mod is in the zip of no module above it (ADR-044 decision 29). So from S2b
// the zip of sdk holds nothing under remote/ or remotehost/, and the handshake proto
// with its freeze test travels in the zip of sdk/remote, in the directory it has. The
// files are listed as a serving zips them, and no zip is written.
func TestServedModuleFiles(t *testing.T) {
	root := filepath.Join("..", "..")
	zips := map[string][]string{} // a module's directory, to the repository paths of the files of its zip
	in := map[string]string{}     // a repository path, to the directory of the module whose zip holds it
	for _, dir := range servedDirs {
		if !fileExists(filepath.Join(root, dir, "go.mod")) {
			continue // no module: its case below fails
		}
		files, err := moduleFiles(filepath.Join(root, dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			p := path.Join(dir, f.Path())
			if have, ok := in[p]; ok {
				t.Errorf("%s is in the zips of %s and of %s", p, have, dir)
			}
			in[p], zips[dir] = dir, append(zips[dir], p)
		}
	}
	under := func(p, dir string) bool { return dir == "." || p == dir || strings.HasPrefix(p, dir+"/") }
	marks := expectfail.Set{
		"sdk/remote":     "S2b makes them release modules (ADR-044 decisions 28 and 29)",
		"sdk/remotehost": "S2b makes them release modules (ADR-044 decisions 28 and 29)",
	}
	for _, dir := range servedDirs {
		marks.Run(t, dir, func(t testing.TB) {
			if len(zips[dir]) == 0 {
				t.Fatalf("%s holds no go.mod: it is no module", dir)
			}
			for p, m := range in {
				if under(p, dir) && m != dir && under(dir, m) {
					t.Errorf("%s, of the module %s, is in the zip of %s", p, dir, m)
				}
			}
			for _, p := range zips[dir] {
				for d := path.Dir(p); d != dir && d != "."; d = path.Dir(d) {
					if fileExists(filepath.Join(root, d, "go.mod")) {
						t.Errorf("the zip of %s holds %s, under %s, which holds a go.mod", dir, p, d)
					}
				}
			}
			if dir != "sdk/remote" {
				return
			}
			for _, p := range []string{"sdk/remote/handshake/handshake.proto", "sdk/remote/handshake/handshake_test.go"} {
				if in[p] != dir {
					t.Errorf("%s is in the zip of %q, not of sdk/remote", p, in[p])
				}
			}
		})
	}
}

// The comparison of TestServedGoMod sees any change of a served copy but the versions
// of its repository requirements and its replace lines: another module line, a comment
// that names the repository, another go line and another requirement each differ
// (ADR-060 decision 21).
func TestServedComparison(t *testing.T) {
	orig, err := os.ReadFile(filepath.Join("..", "..", "sdk", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Served(orig, "v0.2.0-s2a.1")
	if err != nil {
		t.Fatal(err)
	}
	served := string(b)
	if rest(string(orig)) != rest(served) {
		t.Fatalf("the served copy differs:\n%s", served)
	}
	for _, bad := range []string{
		strings.Replace(served, "module "+rootModule+"/sdk\n", "module "+rootModule+"/sdk/evil\n", 1),
		served + "\n// served from " + rootModule + "/sdk\n",
		strings.Replace(served, "\ngo ", "\ngo 1.99\n// go ", 1),
		served + "\nrequire example.test/extra v1.0.0\n",
	} {
		if bad == served || rest(string(orig)) == rest(bad) {
			t.Errorf("the comparison does not see:\n%s", bad)
		}
	}
}

// rest returns a go.mod as it parses, formatted, with no replace directive and the
// version of each requirement of a module of the repository set to v0.0.0, so that a
// repository file and its served copy compare in everything else: the module line,
// the go and toolchain lines, every other requirement, exclude and retract, and the
// comments.
func rest(gomod string) string {
	f, err := modfile.Parse("go.mod", []byte(gomod), nil)
	if err != nil {
		return "does not parse: " + err.Error()
	}
	for _, r := range slices.Clone(f.Replace) {
		_ = f.DropReplace(r.Old.Path, r.Old.Version)
	}
	for _, r := range f.Require {
		if slices.Contains(sdkModules, r.Mod.Path) {
			_ = f.AddRequire(r.Mod.Path, "v0.0.0")
		}
	}
	f.Cleanup()
	b, err := f.Format()
	if err != nil {
		return "does not format: " + err.Error()
	}
	return string(b)
}
