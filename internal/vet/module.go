// SPDX-License-Identifier: Apache-2.0

// Package vet is the import analyzer and plugin vet: step 3 of plugin check, T0
// static, and the import boundary and plugin vet of make check (ADR-060 decision 23;
// 07-c4-plugin-sdk.md:1569). tools/kernelcheck runs Imports and PluginVet on this
// repository; aiopsctl runs Module on the plugin of an author, in any module, with no
// checkout of this repository.
package vet

import (
	"bufio"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// skipDirs are the directories that no walk reads, at any depth: .git, and testdata,
// whose packages U2 refuses to import. An import path can name a directory whose name
// begins with a dot, so a directory named .claude is read as any other, but at the root
// of the repository, where it may hold other working copies of the repository (walkGo).
var skipDirs = map[string]bool{".git": true, "testdata": true}

// Finding is one finding of step 3: its file, relative to the plugin directory, its
// line and its text.
type Finding struct {
	File string
	Line int
	Text string
}

func (f Finding) String() string { return fmt.Sprintf("%s:%d: %s", f.File, f.Line, f.Text) }

// findingOf reads a report line of this package, "<file>:<line>: <text>".
func findingOf(s string) Finding {
	file, rest, _ := strings.Cut(s, ":")
	n, text, _ := strings.Cut(rest, ": ")
	line, _ := strconv.Atoi(n)
	return Finding{File: file, Line: line, Text: text}
}

// moduleOf returns the root of the module that holds dir and its path, read from the
// module line of its go.mod.
func moduleOf(dir string) (root, path string, err error) {
	for d := dir; ; d = filepath.Dir(d) {
		f, err := os.Open(filepath.Join(d, "go.mod"))
		if errors.Is(err, os.ErrNotExist) {
			if filepath.Dir(d) == d {
				return "", "", fmt.Errorf("%s: no go.mod at or above it", dir)
			}
			continue
		}
		if err != nil {
			return "", "", err
		}
		defer f.Close()
		s := bufio.NewScanner(f)
		for s.Scan() {
			if p, ok := strings.CutPrefix(strings.TrimSpace(s.Text()), "module "); ok {
				return d, strings.Trim(strings.TrimSpace(p), `"`), nil
			}
		}
		return "", "", fmt.Errorf("%s: no module line", filepath.Join(d, "go.mod"))
	}
}

// moduleImport is the import rule of a plugin outside this repository: the standard
// library, the SDK and any module outside this repository, and of its own module the
// packages of the plugin and those of no other plugin; a fake or sdk/testkit package in
// tests only. The main of a remote Go plugin also imports sdk/remotehost and the
// generated adapters, its tests included (remoteMain). U2 reads the register of this
// repository and judges no other module.
func moduleImport(root, mod, dir string, test, main bool, imp string) []string {
	var out []string
	add := func(rule, doc string) { out = append(out, rule+" ("+doc+")") }
	pkg := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(imp, mod)))
	own := hasPath(imp, mod) && (pkg == dir || strings.HasPrefix(pkg, dir+string(filepath.Separator)))
	other := false
	switch {
	case own: // the plugin's own packages, in this repository too
	case hasPath(imp, modPath):
		// The proxy plugin of this repository imports the module sdk/remote, tests
		// included, and never sdk/remotehost, as U2 has it (ADR-054 decision 57).
		proxy := mod == modPath && dir == filepath.Join(root, "plugins", "remote") && (remoteLib(imp) || hasPath(imp, modPath+"/sdk/remote/def"))
		// The tests of the two sql rows mount them together for their suite.
		pair := mod == modPath && filepath.Dir(dir) == filepath.Join(root, "plugins") && farEnd(filepath.Base(dir), test, imp)
		host := main && (isHost(imp) || hasPath(imp, modPath+"/sdk/remote/def"))
		other = !(isKernel(imp) || isDef(imp) || isSDKPlugin(imp) || isGate(imp) || isGuard(imp) || isReadtool(imp) || isEntity(imp) || isAPI(imp) || test && isTestkit(imp) || proxy || pair || host)
	case hasPath(imp, mod):
		_, err := os.Stat(filepath.Join(pkg, "plugin.yaml"))
		other = err == nil
	}
	if other {
		add("a plugin imports the SDK, its own packages and modules outside the platform only; never another plugin, boot, loader, cmd, test, dist", docPlugin)
	}
	if !test && isFakePath(imp) {
		add("no fake or sdk/testkit package in a non-test file", docFake)
	}
	return out
}

// entryForm reads the manifest in dir: whether its runtimes hold remote, and the
// entrypoint as written; false and "" where it reads neither.
func entryForm(dir string) (remote bool, entry string) {
	var m struct {
		Runtimes   []string
		Entrypoint string
	}
	b, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if err != nil || yaml.Unmarshal(b, &m) != nil {
		return false, ""
	}
	return slices.Contains(m.Runtimes, "remote"), m.Entrypoint
}

// mainOf returns cmd/<name> where the first word of entry carries the prefix form and
// the name that follows is one bare name; "" otherwise.
func mainOf(entry, prefix string) string {
	first, _, _ := strings.Cut(entry, " ")
	name, ok := strings.CutPrefix(first, prefix)
	if !ok || name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return ""
	}
	return "cmd/" + name
}

// remoteMain returns cmd/<name>, the directory of the main package of a remote Go plugin,
// where the manifest in dir lists the runtime remote and ./<name> is the first word of
// its entrypoint; "" otherwise. Step 3 admits that main beside plugin.go and internal/,
// with its imports of sdk/remotehost and sdk/remote/def/<name>/v<N>, and there alone
// signal.NotifyContext and os.Exit; every other rule reads it as plugin code, and a
// remote manifest whose entrypoint names no main in that form gets one finding that names
// the form (ADR-061 decision 51, its notes of 2026-12-07 and 2026-12-11; G3-D35;
// 07-c4-plugin-sdk.md:34).
func remoteMain(dir string) string {
	remote, entry := entryForm(dir)
	if !remote {
		return ""
	}
	return mainOf(entry, "./")
}

// Module runs step 3 on the plugin in dir, a directory of any Go module: the import rule
// of a plugin, read against the path of the module that holds dir, the layout rule, and
// plugin vet with the listener list of the plugin's id, on every Go file under dir
// outside testdata, the standard library type-checked with std. A file that does not
// parse is an error, and so is a standard library that std cannot type-check, which
// would leave the goMethods check silent.
func Module(dir string, std Std) ([]Finding, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root, mod, err := moduleOf(dir)
	if err != nil {
		return nil, err
	}
	imp := &treeImporter{root: dir, pkgs: map[string]*types.Package{}, std: std.importer()}
	if _, err := imp.Import("sync"); err != nil {
		return nil, fmt.Errorf("plugin vet type-checks no standard library: %w", err)
	}
	id, main := manifestID(dir, dir), remoteMain(dir)
	var out []Finding
	// One wrong form of the entrypoint is one finding, not the findings that the main
	// under cmd/, which the form names, gives as plugin code (ADR-061 decision 51, its
	// note of 2026-12-11).
	if remote, entry := entryForm(dir); remote && main == "" {
		first, _, _ := strings.Cut(entry, " ")
		out = append(out, Finding{File: "plugin.yaml", Text: fmt.Sprintf("entrypoint %s: the first word of a remote Go plugin is ./<name>, which names cmd/<name>", first)})
		main = mainOf(entry, "/")
		if main == "" {
			main = mainOf(entry, "")
		}
	}
	pkgs := map[string]map[string]string{}
	var files []vetResult
	err = walkGo(dir, "", func(p, rel string, test bool) error {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly|parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		inMain := main != "" && path.Dir(rel) == main && f.Name.Name == "main"
		for _, im := range f.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			for _, r := range moduleImport(root, mod, dir, test, inMain, path) {
				out = append(out, Finding{File: rel, Line: fset.Position(im.Pos()).Line, Text: "imports " + path + ": " + r})
			}
		}
		if test {
			return nil
		}
		if rel != "plugin.go" && !strings.HasPrefix(rel, "internal/") && !inMain {
			out = append(out, Finding{File: rel, Line: 1, Text: "everything of a plugin but plugin.go is under internal/ (" + docPlugin + ")"})
		}
		var allow []string // the main ends its context on a signal and exits 1 when Serve fails
		if inMain {
			allow = []string{"os/signal.NotifyContext", "os.Exit"}
		}
		r, err := vetFile(p, rel, false, id, allow...)
		r.root = !strings.Contains(rel, "/")
		files = append(files, r)
		for _, v := range r.violations {
			out = append(out, findingOf(v))
		}
		d := filepath.Dir(p)
		if pkgs[d] == nil {
			pkgs[d] = map[string]string{}
		}
		pkgs[d][p] = rel
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, pkg := range pkgs {
		r, err := vetMethods(pkg, imp, false, id)
		if err != nil {
			return nil, err
		}
		files = append(files, r)
		for _, v := range r.violations {
			out = append(out, findingOf(v))
		}
	}
	for _, v := range unlisted(id, files) {
		out = append(out, findingOf(v))
	}
	return out, nil
}
