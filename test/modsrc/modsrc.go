// SPDX-License-Identifier: Apache-2.0

// Package modsrc writes the module sources of the tests that build with the builder: a
// directory in the download layout of the module proxy protocol, which the builder reads
// through file:// and which the S2a exit serves as its module proxy (ADR-044 decisions 7
// and 9; ADR-060 decisions 21 and 40). It is test code: no shipped distribution links it.
package modsrc

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/sumdb/dirhash"
	modzip "golang.org/x/mod/zip"

	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/templates"
)

// Fill copies into the module source src, from the download cache of the Go module
// cache of the host, what a site that builds on the release fills its module cache with
// (ADR-044 decision 9): the .info and .mod of every module version of the module graph
// of the repository at repo, since go list -m all of a build reads them for whichever
// version that build selects; the zip of every module of the build list; and the
// toolchain module. It fetches the others into the module cache first, from the module
// proxy when the cache is cold, skips when it cannot, and fails, naming them, when it
// still lacks any.
func Fill(tb testing.TB, repo, src string) {
	tb.Helper()
	gomodcache, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		tb.Fatal(err)
	}
	download := filepath.Join(strings.TrimSpace(string(gomodcache)), "cache", "download")
	repoGo := func(args ...string) []string {
		cmd := exec.Command("go", args...)
		cmd.Dir, cmd.Env = repo, append(os.Environ(), "GOFLAGS=-mod=readonly")
		out, err := cmd.Output()
		if err != nil {
			tb.Fatal(err)
		}
		var mvs []string
		for _, f := range strings.Fields(string(out)) {
			if p, _, ok := strings.Cut(f, "@"); ok && strings.Contains(p, ".") && !strings.HasPrefix(p, "github.com/mutex-solutions/aiops-platform") {
				mvs = append(mvs, f)
			}
		}
		slices.Sort(mvs)
		return slices.Compact(mvs)
	}
	graph, list := repoGo("mod", "graph"), repoGo("list", "-m", "-f", "{{.Path}}@{{.Version}}", "all")
	// go mod download writes the three files of each module of the build list, and go
	// list -m the .info and .mod of each module version of the graph; both run outside
	// the module, so that the repository's go.sum is never written.
	for _, args := range [][]string{append([]string{"mod", "download"}, list...), append([]string{"list", "-m"}, graph...)} {
		cmd := exec.Command("go", args...)
		cmd.Dir = tb.TempDir()
		if out, err := cmd.CombinedOutput(); err != nil {
			tb.Skipf("go %s fails (%v): the case needs the modules of the build list in the module cache or a module proxy that serves them; the CI jobs that run it have one\n%s", args[0]+" "+args[1], err, out)
		}
	}
	type file struct{ mv, ext string }
	want := map[file]bool{}
	for _, ext := range []string{".info", ".mod", ".zip"} {
		want[file{builder.Toolchain + "@" + builder.ToolchainVersion, ext}] = true
	}
	for _, mv := range graph {
		want[file{mv, ".info"}], want[file{mv, ".mod"}] = true, true
	}
	for _, mv := range list {
		want[file{mv, ".zip"}] = true
	}
	var missing []string
	for f := range want {
		path, version, _ := strings.Cut(f.mv, "@")
		esc, err := module.EscapePath(path)
		from, to := filepath.Join(download, esc, "@v", version+f.ext), filepath.Join(src, esc, "@v", version+f.ext)
		if _, serr := os.Stat(from); serr != nil {
			missing = append(missing, f.mv+f.ext)
			continue
		}
		if err := errors.Join(err, os.MkdirAll(filepath.Dir(to), 0o755), Link(from, to)); err != nil {
			tb.Fatal(err)
		}
	}
	if slices.Sort(missing); len(missing) > 0 {
		tb.Fatalf("the module cache lacks %d files of the module source: %s", len(missing), strings.Join(missing, ", "))
	}
	List(tb, src)
}

// Merge links into the module source src each .info, .mod and .zip of the download
// layout from that src does not hold yet, and writes the list files again.
func Merge(tb testing.TB, from, src string) {
	tb.Helper()
	err := filepath.WalkDir(from, func(p string, e os.DirEntry, err error) error {
		rel, _ := filepath.Rel(from, p)
		to := filepath.Join(src, rel)
		switch ext := filepath.Ext(p); {
		case err != nil || e.IsDir() || filepath.Base(filepath.Dir(p)) != "@v" || ext != ".info" && ext != ".mod" && ext != ".zip":
			return err
		case fileExists(to):
			return nil
		}
		return errors.Join(os.MkdirAll(filepath.Dir(to), 0o755), Link(p, to))
	})
	if err != nil {
		tb.Fatal(err)
	}
	List(tb, src)
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// List writes the list file of each module of the module source src, the versions of
// which it holds a zip, as a module proxy answers a query: go mod tidy asks it for the
// module of a package that the tests of a dependency import.
func List(tb testing.TB, src string) {
	tb.Helper()
	err := filepath.WalkDir(src, func(p string, e os.DirEntry, err error) error {
		if err != nil || !e.IsDir() || e.Name() != "@v" {
			return err
		}
		zips, _ := filepath.Glob(filepath.Join(p, "*.zip"))
		var versions []string
		for _, z := range zips {
			versions = append(versions, strings.TrimSuffix(filepath.Base(z), ".zip"))
		}
		slices.Sort(versions)
		list := strings.Join(versions, "\n")
		if list != "" {
			list += "\n"
		}
		return os.WriteFile(filepath.Join(p, "list"), []byte(list), 0o644)
	})
	if err != nil {
		tb.Fatal(err)
	}
}

// Zip writes the module path at version from the directory dir into the module source
// src, its zip, .mod and .info, and returns the h1 sum of the zip, as go mod download
// records it.
func Zip(tb testing.TB, src, path, version, dir string) string {
	tb.Helper()
	esc, _ := module.EscapePath(path)
	at := filepath.Join(src, esc, "@v")
	if err := os.MkdirAll(at, 0o755); err != nil {
		tb.Fatal(err)
	}
	f, err := os.Create(filepath.Join(at, version+".zip"))
	if err != nil {
		tb.Fatal(err)
	}
	err = errors.Join(modzip.CreateFromDir(f, module.Version{Path: path, Version: version}, dir), f.Close())
	gomod, rerr := os.ReadFile(filepath.Join(dir, "go.mod"))
	info, _ := json.Marshal(map[string]string{"Version": version})
	if err = errors.Join(err, rerr, os.WriteFile(filepath.Join(at, version+".mod"), gomod, 0o644), os.WriteFile(filepath.Join(at, version+".info"), info, 0o644)); err != nil {
		tb.Fatal(err)
	}
	sum, err := dirhash.HashZip(filepath.Join(at, version+".zip"), dirhash.Hash1)
	if err != nil {
		tb.Fatal(err)
	}
	return sum
}

// Sum returns the h1 sum of the zip of the module path at version that the module source src
// holds.
func Sum(src, path, version string) (string, error) {
	esc, err := module.EscapePath(path)
	if err != nil {
		return "", err
	}
	return dirhash.HashZip(filepath.Join(src, esc, "@v", version+".zip"), dirhash.Hash1)
}

// Contrib writes into dir the module contrib/<name> of the repository, the plugin
// contrib/<name>, as plugin new commands --contrib writes it for the release version and
// its author fills it in: it contributes the command example, which ends at once. edit
// changes its files before they are resolved through the module source src, with a module
// cache beside dir, and its generated half is written. It returns the module path.
func Contrib(tb testing.TB, src, dir, name, version string, edit func(files map[string]string)) string {
	tb.Helper()
	data, err := templates.NewData("acme/"+name, version, true)
	var rendered map[string][]byte
	if err == nil {
		rendered, err = templates.Render("commands", data)
	}
	if err != nil {
		tb.Fatal(err)
	}
	files := map[string]string{"fixtures/commands/paths.json": `[{"path": "example", "summary": "An example command."}]` + "\n"}
	for p, b := range rendered {
		files[p] = string(b)
	}
	files["internal/command/command.go"] = strings.Replace(files["internal/command/command.go"], "return ErrNotImplemented", "return ctx.Err()", 1)
	if edit != nil {
		edit(files)
	}
	for p, s := range files {
		at := filepath.Join(dir, filepath.FromSlash(p))
		if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.WriteFile(at, []byte(s), 0o644)); err != nil {
			tb.Fatal(err)
		}
	}
	for k, v := range map[string]string{"GOPROXY": "file://" + filepath.ToSlash(src), "GOSUMDB": "off", "GOFLAGS": "-mod=mod -modcacherw", "GOWORK": "off",
		"GOMODCACHE": filepath.Join(filepath.Dir(dir), "mod"), "GONOSUMDB": "", "GOPRIVATE": "", "GOTOOLCHAIN": "local"} {
		defer tb.Setenv(k, os.Getenv(k)) // plugingen reads the environment of the process
		tb.Setenv(k, v)
	}
	resolve := func(args ...string) {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			tb.Fatalf("go %s of %s: %v\n%s", strings.Join(args, " "), data.ID, err, b)
		}
	}
	resolve("mod", "tidy")
	if err := plugingen.Write(dir); err != nil {
		tb.Fatal(err)
	}
	resolve("list", "-deps", "-test", "./...") // the modules of the generated tests, with their go.sum lines
	return data.Module
}

// Tree returns a copy of the repository at repo that holds the Go module contrib/<name> of
// Contrib as a contributor's pull request adds it: resolved through the module source src
// of a release at version, then with a replace line of each SDK module, required and
// replaced by the root module's go.mod, and listed in dist/contrib.yaml. The copy leaves
// out docs/, python/ and every hidden directory.
func Tree(tb testing.TB, repo, src, name, version string) string {
	tb.Helper()
	root := filepath.Join(tb.TempDir(), "tree")
	err := filepath.WalkDir(repo, func(p string, e os.DirEntry, err error) error {
		rel, _ := filepath.Rel(repo, p)
		to := filepath.Join(root, rel)
		switch {
		case err != nil:
			return err
		case e.IsDir() && (rel == "docs" || rel == "python" || rel != "." && strings.HasPrefix(e.Name(), ".")):
			return filepath.SkipDir
		case e.IsDir():
			return os.MkdirAll(to, 0o755)
		case !e.Type().IsRegular():
			return nil
		}
		b, err := os.ReadFile(p) // a copy and no link: the go.mod of the tree is written again
		return errors.Join(err, os.WriteFile(to, b, 0o644))
	})
	if err != nil {
		tb.Fatal(err)
	}
	dir := filepath.Join(root, "contrib", name)
	path := Contrib(tb, src, dir, name, version, nil)
	edit := func(file string, change func(f *modfile.File) error) {
		data, err := os.ReadFile(file)
		var f *modfile.File
		if err == nil {
			f, err = modfile.Parse(file, data, nil)
		}
		if err == nil {
			err = change(f)
		}
		if err == nil {
			f.Cleanup()
			data, err = f.Format()
		}
		if err = errors.Join(err, os.WriteFile(file, data, 0o644)); err != nil {
			tb.Fatal(err)
		}
	}
	edit(filepath.Join(dir, "go.mod"), func(f *modfile.File) error {
		var errs []error
		for _, r := range f.Require {
			if sub, ok := strings.CutPrefix(r.Mod.Path, dist.ModulePath+"/"); ok {
				errs = append(errs, f.AddRequire(r.Mod.Path, "v0.0.0"), f.AddReplace(r.Mod.Path, "", "../../"+sub, ""))
			}
		}
		return errors.Join(errs...)
	})
	edit(filepath.Join(root, "go.mod"), func(f *modfile.File) error {
		return errors.Join(f.AddRequire(path, "v0.0.0"), f.AddReplace(path, "", "./contrib/"+name, ""))
	})
	if err := os.WriteFile(filepath.Join(root, "dist", "contrib.yaml"), []byte("extends: dist.yaml\ncontrib: ["+path+"]\n"), 0o644); err != nil {
		tb.Fatal(err)
	}
	return root
}

// Raise writes into the module source src the module path at the version raised, a copy of
// its zip and its go.mod at version, which the source holds.
func Raise(tb testing.TB, src, path, version, raised string) {
	tb.Helper()
	esc, _ := module.EscapePath(path)
	at, dir := filepath.Join(src, esc, "@v"), tb.TempDir()
	if err := modzip.Unzip(dir, module.Version{Path: path, Version: version}, filepath.Join(at, version+".zip")); err != nil {
		tb.Fatal(err)
	}
	Zip(tb, src, path, raised, dir)
}

// LinkTree links every file under from into to, at the same path.
func LinkTree(tb testing.TB, from, to string) {
	tb.Helper()
	err := filepath.WalkDir(from, func(p string, e os.DirEntry, err error) error {
		rel, _ := filepath.Rel(from, p)
		switch {
		case err != nil:
			return err
		case e.IsDir():
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		}
		return Link(p, filepath.Join(to, rel))
	})
	if err != nil {
		tb.Fatal(err)
	}
}

// Link hard-links from at to, or copies it where a link cannot be made.
func Link(from, to string) error {
	if os.Link(from, to) == nil {
		return nil
	}
	r, err := os.Open(from)
	if err != nil {
		return err
	}
	defer r.Close()
	w, err := os.Create(to)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r)
	return errors.Join(err, w.Close())
}
