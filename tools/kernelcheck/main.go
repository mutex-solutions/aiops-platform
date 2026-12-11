// Command kernelcheck enforces structural rules on the kernel module. Its imports and
// pluginvet commands run the package internal/vet, which aiopsctl plugin check shares
// (ADR-060 decision 23).
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/mutex-solutions/aiops-platform/internal/vet"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "kernelcheck:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	usage := fmt.Errorf("usage: kernelcheck modfile <dir> [allowed-module]... | vocab <dir> <wordlist> | lines <dir>[:<dir>] <cap> [provisional] [lang=go|python] [generated=<pattern>]... [subpackage-dir]... | coverage <profile> <import-path> | testctor <repo-root> | seam <repo-root> | expectfail <repo-root> | imports <repo-root> <register> | pluginvet <dir>...")
	if len(args) == 0 {
		return usage
	}
	if args[0] == "expectfail" && len(args) == 2 {
		marks, err := expectFailMarks(args[1])
		for _, m := range marks {
			fmt.Println("expected to fail:", m)
		}
		fmt.Printf("%6d marked expected to fail (ADR-063 decision 29)\n", len(marks))
		return err
	}
	if args[0] == "pluginvet" {
		if len(args) < 2 {
			return usage
		}
		return vet.PluginVet(os.Stdout, args[1:])
	}
	need := map[string]int{"modfile": 2, "vocab": 3, "lines": 3, "coverage": 3, "testctor": 2, "seam": 2, "imports": 3}
	n, ok := need[args[0]]
	if (args[0] == "lines" || args[0] == "modfile") && len(args) > n {
		n = len(args)
	}
	if !ok || len(args) != n {
		return usage
	}
	switch args[0] {
	case "modfile":
		return checkModfile(args[1], args[2:]...)
	case "vocab":
		return checkVocab(args[1], args[2])
	case "lines":
		c, err := strconv.Atoi(args[2])
		if err != nil || c < 0 {
			return fmt.Errorf("invalid cap %q", args[2])
		}
		subs := args[3:]
		provisional := len(subs) > 0 && subs[0] == "provisional"
		if provisional {
			subs = subs[1:]
		}
		// lang=python counts the Python files of a directory and skips the directories
		// that the caller names; lang=go, the default, holds one Go package to its cap.
		lang := "go"
		subs = slices.DeleteFunc(slices.Clone(subs), func(a string) bool {
			l, ok := strings.CutPrefix(a, "lang=")
			if ok {
				lang = l
			}
			return ok
		})
		// generated=<pattern> names, by its base name, a file that a parity check writes
		// again; every other argument is a subpackage directory of Go, or a directory
		// that the count of Python skips.
		var generated []string
		subs = slices.DeleteFunc(slices.Clone(subs), func(a string) bool {
			pat, ok := strings.CutPrefix(a, "generated=")
			if ok {
				generated = append(generated, pat)
			}
			return ok
		})
		switch lang {
		case "go":
			return checkLines(args[1], c, provisional, generated, subs...)
		case "python":
			return checkPythonLines(args[1], c, provisional, generated, subs...)
		default:
			return fmt.Errorf("invalid lang %q", lang)
		}
	case "testctor":
		return checkTestCtor(args[1])
	case "seam":
		return checkSeams(args[1])
	case "imports":
		reg, err := vet.ReadRegister(args[2])
		if err != nil {
			return err
		}
		// U2 over Go files with the analyzer that aiopsctl shares, then over the imports of
		// .proto files and of the Python under python/, which is code of tools/ alone
		// (ADR-054 decisions 38 and 39).
		return errors.Join(vet.Imports(args[1], reg, vet.GoListDeps), checkProtoImports(args[1], args[2]),
			checkPythonImports(args[1], args[2]))
	default:
		return checkCoverage(args[1], args[2])
	}
}

// expectFailMarks lists the tests under root that are marked expected to fail (ADR-063
// decision 29), one line each: each call of Run or of Test of sdk/testkit/expectfail
// with the function that holds it, and each case of a Set literal, with the reason. It
// reads the source of every Go file, a suite or a harness among them, and fails on a
// mark that the source does not show: a reason or a case name that is not a string
// literal, the package under the name "." or "_", Run or Test in any place but a direct
// call, Set in any place but the type of a literal, and a case written into a variable
// that holds a Set literal, in any file of its directory or, through the name of its
// package, a dot import or an alias, of any directory. It fails on any import of the
// mark under testdata, where nothing is a test of the repository and a package runs
// when a test builds it. Under python/ it lists and counts each pytest mark
// @pytest.mark.xfail(strict=True, reason="expectfail: ..."), and refuses an xfail
// without strict=True (ADR-063 decision 29; G4-D21).
//
// ponytail: it reads no types, so a Set that reaches a map under another name, as an
// argument or through a conversion to map[string]string, can still gain a case unseen.
// Read the types (go/types) if a test ever does that.
func expectFailMarks(root string) ([]string, error) {
	root = filepath.Clean(root)
	var marks []string
	var errs []error
	type place struct{ dir, name string }
	sets, written := map[place]bool{}, map[place][]string{} // the variables of a Set literal; the index writes, by position
	clauses := map[string][]string{}                        // the names of the package clauses of a directory
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipped(root, p) && d.Name() != "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".py") {
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			if !strings.HasPrefix(filepath.ToSlash(rel), "python/") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			ms, es := pythonMarks(filepath.ToSlash(rel), b)
			marks = append(marks, ms...)
			errs = append(errs, es...)
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		fset := token.NewFileSet()
		if slices.Contains(strings.Split(filepath.ToSlash(rel), "/"), "testdata") {
			// A file there that does not parse is no Go that a build compiles.
			f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly|parser.SkipObjectResolution)
			if err == nil && len(importNames(f, "sdk/testkit/expectfail", "expectfail")) > 0 {
				errs = append(errs, fmt.Errorf("%s:%d: the mark is imported under testdata, where nothing is a test of the repository, and the report reads no mark there", filepath.ToSlash(rel), fset.Position(f.Name.Pos()).Line))
			}
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		pos := func(n ast.Node) string {
			return fmt.Sprintf("%s:%d", filepath.ToSlash(rel), fset.Position(n.Pos()).Line)
		}
		// A write through an index is kept whatever the file imports: the literal of the
		// variable may stand in another file of the directory, or in a package of the
		// repository that the file imports, by its name or by a dot import.
		pkgs := repoImports(root, f, clauses)
		ast.Inspect(f, func(n ast.Node) bool {
			if as, ok := n.(*ast.AssignStmt); ok {
				for _, l := range as.Lhs {
					ix, ok := l.(*ast.IndexExpr)
					if !ok {
						continue
					}
					switch x := ix.X.(type) {
					case *ast.Ident:
						for _, dir := range append([]string{filepath.Dir(p)}, pkgs["."]...) {
							written[place{dir, x.Name}] = append(written[place{dir, x.Name}], pos(as))
						}
					case *ast.SelectorExpr:
						if id, ok := x.X.(*ast.Ident); ok && id.Name != "." {
							for _, dir := range pkgs[id.Name] {
								written[place{dir, x.Sel.Name}] = append(written[place{dir, x.Sel.Name}], pos(as))
							}
						}
					}
				}
			}
			return true
		})
		names := importNames(f, "sdk/testkit/expectfail", "expectfail")
		if len(names) == 0 {
			return nil
		}
		if names["."] || names["_"] {
			errs = append(errs, fmt.Errorf("%s: the mark is imported under a name, which the report reads: not \".\" and not \"_\"", pos(f.Name)))
		}
		// of is whether e names sel of the package: expectfail.Run, expectfail.Set.
		of := func(e ast.Expr, sels ...string) bool {
			x, ok := e.(*ast.SelectorExpr)
			if !ok {
				return false
			}
			id, ok := x.X.(*ast.Ident)
			return ok && slices.Contains(sels, x.Sel.Name) && names[id.Name]
		}
		mark := func(at ast.Node, name string, reason ast.Expr) {
			lit, ok := reason.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING || name == "" {
				errs = append(errs, fmt.Errorf("%s: a mark stands in a function and gives its reason, and a Set each case, as string literals, which the report reads", pos(at)))
				return
			}
			text, _ := strconv.Unquote(lit.Value)
			marks = append(marks, fmt.Sprintf("%s: %s: %s", pos(at), name, text))
		}
		read := map[ast.Expr]bool{} // the places where the package is named as a mark that is read
		bind := func(names []ast.Expr, values []ast.Expr) {
			for i, v := range values {
				if lit, ok := v.(*ast.CompositeLit); ok && lit.Type != nil && of(lit.Type, "Set") && i < len(names) {
					if id, ok := names[i].(*ast.Ident); ok {
						sets[place{filepath.Dir(p), id.Name}] = true
					}
				}
			}
		}
		for _, decl := range f.Decls {
			holder := ""
			if fn, ok := decl.(*ast.FuncDecl); ok {
				holder = fn.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					if of(x.Fun, "Run", "Test") && len(x.Args) == 3 {
						read[x.Fun] = true
						mark(x, holder, x.Args[1])
					}
				case *ast.ValueSpec:
					var ids []ast.Expr
					for _, id := range x.Names {
						ids = append(ids, id)
					}
					bind(ids, x.Values)
				case *ast.AssignStmt:
					bind(x.Lhs, x.Rhs)
				case *ast.CompositeLit:
					if x.Type == nil || !of(x.Type, "Set") {
						break
					}
					read[x.Type] = true
					for _, el := range x.Elts {
						kv, ok := el.(*ast.KeyValueExpr)
						if !ok { // not a map literal, so not Go that compiles
							continue
						}
						name := ""
						if k, ok := kv.Key.(*ast.BasicLit); ok && k.Kind == token.STRING {
							name = k.Value
						}
						mark(kv, name, kv.Value)
					}
				case *ast.SelectorExpr:
					if of(x, "Run", "Test", "Set") && !read[x] {
						errs = append(errs, fmt.Errorf("%s: %s of the mark is named where the report does not read it: a mark is a direct call of Run or Test with its three arguments, or a case of a Set literal", pos(x), x.Sel.Name))
					}
				}
				return true
			})
		}
		return nil
	})
	for k := range sets {
		for _, where := range written[k] {
			errs = append(errs, fmt.Errorf("%s: a case is written into %s, which holds a Set: the report reads the cases of the literal alone", where, k.name))
		}
	}
	slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	return marks, errors.Join(append([]error{err}, errs...)...)
}

// importNames returns the names under which f imports the package whose path is suffix
// or ends in "/"+suffix; std are the names that an import with no name gives it.
func importNames(f *ast.File, suffix string, std ...string) map[string]bool {
	names := map[string]bool{}
	for _, im := range f.Imports {
		path, _ := strconv.Unquote(im.Path.Value)
		if path != suffix && !strings.HasSuffix(path, "/"+suffix) {
			continue
		}
		if im.Name != nil {
			names[im.Name.Name] = true
			continue
		}
		for _, n := range std {
			names[n] = true
		}
	}
	return names
}

// linksInto reports whether target, the target of a //go:linkname directive, names a
// symbol of the package whose path is pkg or ends in "/"+pkg, or of a package below it,
// which reaches the code of that package with no call of its API: the package path is
// what stands before the first dot after the last slash.
func linksInto(target, pkg string) bool {
	slash := strings.LastIndex(target, "/")
	dot := strings.Index(target[slash+1:], ".")
	if dot < 0 {
		return false
	}
	p := target[:slash+1+dot] + "/"
	return strings.HasPrefix(p, pkg+"/") || strings.Contains(p, "/"+pkg+"/")
}

// repoImports returns, for each name under which f imports a package of the repository,
// the directory under root of that package, and under "." those of its dot imports. An
// import with no name binds the name of the package clause (clauseNames); cache keeps the
// names of each directory read.
func repoImports(root string, f *ast.File, cache map[string][]string) map[string][]string {
	out := map[string][]string{}
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		if !hasPath(p, mp) {
			continue
		}
		dir := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(p, mp)))
		names := []string{"_"}
		if im.Name != nil {
			names = []string{im.Name.Name}
		} else if names = cache[dir]; names == nil {
			names = clauseNames(dir, path.Base(p))
			cache[dir] = names
		}
		for _, n := range names {
			out[n] = append(out[n], dir)
		}
	}
	return out
}

// clauseNames returns the names that the package clauses of the non-test Go files of dir
// give, the name that an import with no name binds, or def when dir holds none.
func clauseNames(dir, def string) []string {
	files, _ := sourceFiles(dir)
	var out []string
	for _, p := range files {
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.PackageClauseOnly)
		if err == nil && !slices.Contains(out, f.Name.Name) {
			out = append(out, f.Name.Name)
		}
	}
	if len(out) == 0 {
		return []string{def}
	}
	return out
}

// testCtorHomes are the only directories, relative to the repository root, that
// may reference kernel.NewForTest (ADR-034 owner decision 1).
var testCtorHomes = []string{"sdk/kernel", "sdk/testkit/kerneltest"}

// skipDirs are the directories that the walks skip, at any depth: .git, and testdata,
// whose packages U2 refuses to import, where the report of the marks reads the imports
// alone. An import path can name a directory whose name begins with a dot, so a directory
// named .claude is read as any other, but at the root of the repository, where it may
// hold other working copies of the repository (skipped).
var skipDirs = map[string]bool{".git": true, "testdata": true}

// skipped says whether a walk of the repository at root skips the directory p.
func skipped(root, p string) bool {
	return p != root && (skipDirs[filepath.Base(p)] || p == filepath.Join(root, ".claude"))
}

// checkTestCtor fails when a .go file outside testCtorHomes references NewForTest
// of a package imported from a path ending in sdk/kernel.
func checkTestCtor(root string) error {
	bad, err := refs(root, "sdk/kernel", "NewForTest", func(dir string) bool {
		return slices.ContainsFunc(testCtorHomes, func(h string) bool { return dir == h || strings.HasPrefix(dir, h+"/") })
	})
	if err != nil {
		return err
	}
	if len(bad) > 0 {
		return fmt.Errorf("kernel.NewForTest outside %s:\n%s", strings.Join(testCtorHomes, " and "), strings.Join(bad, "\n"))
	}
	return nil
}

// seams are the seams of ADR-044 decision 32, each the directory of a package that takes
// its connection from its caller and the exported function that does: Over of the kernel
// side and Over of the proxy plugin (its note of 2026-12-05; the owner answers of
// 2026-12-05 on group 2, answer G2-Q4, under ADR-041 decision 35).
// seams are the functions of ADR-044 decision 32 that only their own package and the
// directories that also lists may reference. The cross tests of serve() in test/remotewire
// drive the kernel side through kernelside.Over (the addition of 2026-12-11 under
// ADR-044 decision 37; G4-D22).
var seams = []struct {
	dir, name string
	also      []string
}{
	{"sdk/remote/kernelside", "Over", []string{"internal/remotesuite", "test/remotewire"}},
	{"plugins/remote", "Over", []string{"internal/remotesuite"}},
}

// checkSeams fails when a .go file, tests included, references a seam outside the
// directory of the seam's package and internal/remotesuite (ADR-044 decisions 32 and 37).
func checkSeams(root string) error {
	var bad []string
	for _, s := range seams {
		home := append([]string{s.dir}, s.also...)
		b, err := refs(root, s.dir, s.name, func(dir string) bool { return slices.Contains(home, dir) })
		if err != nil {
			return err
		}
		bad = append(bad, b...)
	}
	if len(bad) > 0 {
		return fmt.Errorf("a seam of ADR-044 decision 32 outside its own package and internal/remotesuite:\n%s", strings.Join(bad, "\n"))
	}
	return nil
}

// refs lists each reference to the function name of the package whose import path ends
// in pkg, in the .go files under root whose directory, relative to root, home does not
// admit. The package name is taken from the file's own import, and when the import names
// none from the package clause of the package's non-test files in root/pkg, as Go binds
// it, so an alias or a renamed clause does not hide a use. A //go:linkname directive that
// names any symbol of the package, or of a package below it, reaches past its API with no
// import, and is listed too.
// ponytail: a local variable shadowing the import name is still flagged.
func refs(root, pkg, name string, home func(dir string) bool) ([]string, error) {
	root = filepath.Clean(root)
	std := clauseNames(filepath.Join(root, filepath.FromSlash(pkg)), path.Base(pkg))
	var bad []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipped(root, p) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if home(path.Dir(rel)) {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.SkipObjectResolution|parser.ParseComments)
		if err != nil {
			return err
		}
		for _, g := range f.Comments {
			for _, c := range g.List {
				if w := strings.Fields(c.Text); len(w) == 3 && w[0] == "//go:linkname" && linksInto(w[2], pkg) {
					bad = append(bad, rel+": links "+w[2]+" by //go:linkname")
				}
			}
		}
		names := importNames(f, pkg, std...)
		if len(names) == 0 {
			return nil
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && x.Sel.Name == name && names[id.Name] {
					bad = append(bad, rel+": references "+name)
				}
			case *ast.Ident:
				if names["."] && x.Name == name {
					bad = append(bad, rel+": references "+name)
				}
			}
			return true
		})
		return nil
	})
	return bad, err
}

// checkModfile fails on a require or replace directive for a module not in allowed, and
// on any directive but module, go, toolchain, require and replace: an exclude, a tool, an
// ignore, a godebug or a retract would change what the module builds or which of its
// packages its step tests, and no decision admits one. With no allowed module, as for
// sdk/kernel, every require and replace line fails. The go command parses the file, so
// the block and single-line forms read alike. A module of the repository, under the path
// of the root module, is required with a replace to its own directory, as the layout of
// the repository has it, and to no copy and no module version; a module outside the
// repository is replaced by nothing, which the build would take in place of its pin
// (ADR-054 decisions 6 and 28). A required module of the repository fails too when no
// package or test of the module imports it, as go mod why reads it: the list gains a
// line only with the code that needs it (ADR-063 decisions 7 and 43).
func checkModfile(dir string, allowed ...string) error {
	out, err := exec.Command("go", "mod", "edit", "-json", filepath.Join(dir, "go.mod")).Output()
	if err != nil {
		msg := err.Error()
		if ee, ok := err.(*exec.ExitError); ok {
			msg = strings.TrimSpace(string(ee.Stderr))
		}
		return fmt.Errorf("%s/go.mod: %s", dir, msg)
	}
	type replace struct {
		Old, New struct{ Path, Version string }
	}
	var m struct {
		Module  struct{ Path string }
		Require []struct{ Path string }
		Replace []replace
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(out, &m); err != nil {
		return err
	}
	if err := json.Unmarshal(out, &all); err != nil {
		return err
	}
	if !hasPath(m.Module.Path, mp) {
		return fmt.Errorf("%s/go.mod: module %s is not a module of the repository", dir, m.Module.Path)
	}
	// dirOf is the directory below the root of a module of the repository, by its path.
	dirOf := func(p string) string { return filepath.FromSlash(path.Join(".", strings.TrimPrefix(p, mp))) }
	var bad, local []string
	for _, k := range slices.Sorted(maps.Keys(all)) {
		if !slices.Contains([]string{"Module", "Go", "Toolchain", "Require", "Replace"}, k) && string(all[k]) != "null" {
			bad = append(bad, fmt.Sprintf("%s %s, a directive that no decision admits", strings.ToLower(k), all[k]))
		}
	}
	for _, r := range m.Replace {
		want, err := filepath.Rel(dirOf(m.Module.Path), dirOf(r.Old.Path))
		switch {
		case !slices.Contains(allowed, r.Old.Path):
			bad = append(bad, "replace "+r.Old.Path)
		case !hasPath(r.Old.Path, mp):
			bad = append(bad, "replace "+r.Old.Path+", a module outside the repository, which the build would take in place of its pin")
		case err != nil || r.New.Version != "" || filepath.Clean(filepath.FromSlash(r.New.Path)) != want:
			bad = append(bad, fmt.Sprintf("replace %s => %s %s, which is not the module's own directory %s", r.Old.Path, r.New.Path, r.New.Version, want))
		default:
			local = append(local, r.Old.Path)
		}
	}
	var req []string
	for _, r := range m.Require {
		req = append(req, r.Path)
		switch {
		case !slices.Contains(allowed, r.Path):
			bad = append(bad, "require "+r.Path)
		case hasPath(r.Path, mp) && !slices.ContainsFunc(m.Replace, func(q replace) bool { return q.Old.Path == r.Path }):
			bad = append(bad, "require "+r.Path+" with no replace to its own directory")
		}
	}
	local = slices.DeleteFunc(local, func(p string) bool { return !slices.Contains(req, p) })
	if len(bad) == 0 && len(local) > 0 {
		why := exec.Command("go", append([]string{"mod", "why", "-m"}, local...)...)
		why.Dir = dir
		out, err := why.Output()
		if err != nil {
			msg := err.Error()
			if ee, ok := err.(*exec.ExitError); ok {
				msg = strings.TrimSpace(string(ee.Stderr))
			}
			return fmt.Errorf("%s: go mod why: %s", dir, msg)
		}
		for _, p := range local {
			if strings.Contains(string(out), "(main module does not need module "+p+")") {
				bad = append(bad, "require "+p+", which no package or test of the module imports")
			}
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("%s/go.mod: forbidden directives (allowed modules: %q):\n%s", dir, allowed, strings.Join(bad, "\n"))
	}
	return nil
}

// sourceFiles lists non-test .go files directly in dir.
func sourceFiles(dir string) ([]string, error) {
	all, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range all {
		if !strings.HasSuffix(p, "_test.go") {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out, nil
}

var wordToken = regexp.MustCompile(`[A-Za-z0-9]+`)

// splitCamel splits "tenantID" into "tenant", "ID", "HTTPServer" into "HTTP",
// "Server" and "Kafka3" into "Kafka", "3".
func splitCamel(s string) []string {
	r := []rune(s)
	var parts []string
	start := 0
	for i := 1; i < len(r); i++ {
		prev, cur := r[i-1], r[i]
		boundary := unicode.IsLower(prev) && unicode.IsUpper(cur) || unicode.IsDigit(prev) != unicode.IsDigit(cur) ||
			unicode.IsUpper(prev) && unicode.IsUpper(cur) && i+1 < len(r) && unicode.IsLower(r[i+1])
		if boundary {
			parts = append(parts, string(r[start:i]))
			start = i
		}
	}
	return append(parts, string(r[start:]))
}

// readWords returns the words of a word list, one per line and lower-cased; "#"
// starts a comment.
func readWords(wordlist string) (map[string]bool, error) {
	data, err := os.ReadFile(wordlist)
	if err != nil {
		return nil, err
	}
	words := map[string]bool{}
	for _, l := range strings.Split(string(data), "\n") {
		if i := strings.Index(l, "#"); i >= 0 {
			l = l[:i]
		}
		if l = strings.ToLower(strings.TrimSpace(l)); l != "" {
			words[l] = true
		}
	}
	return words, nil
}

// citations are the document names that the checked code cites. A citation names a
// document, not a concept of the code, so its words are not checked.
var citations = []string{"08-profiles-roadmap-adrs.md"}

// inflections are the endings a banned word may carry and still be the word:
// "tenants", "aliases", "tenanted", "tenanting".
var inflections = []string{"", "s", "es", "ed", "ing"}

// banned reports whether the lower-cased part w is a word of the list, as it is or
// with one of the inflections.
func banned(words map[string]bool, w string) bool {
	for _, end := range inflections {
		if stem, ok := strings.CutSuffix(w, end); ok && words[stem] {
			return true
		}
	}
	return false
}

func checkVocab(dir, wordlist string) error {
	words, err := readWords(wordlist)
	if err != nil {
		return err
	}
	files, err := sourceFiles(dir)
	if err != nil {
		return err
	}
	var bad []string
	for _, p := range files {
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for n, line := range strings.Split(string(src), "\n") {
			for _, c := range citations {
				line = strings.ReplaceAll(line, c, "")
			}
			// Underscores are not token characters, so they split too.
			for _, tok := range wordToken.FindAllString(line, -1) {
				for _, part := range splitCamel(tok) {
					if w := strings.ToLower(part); banned(words, w) {
						bad = append(bad, fmt.Sprintf("%s:%d: forbidden word %q", p, n+1, w))
					}
				}
			}
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("vocabulary violations:\n%s", strings.Join(bad, "\n"))
	}
	return nil
}

// checkLines holds dir to one package and a line cap. A provisional cap is
// printed as such: it stands until the budget is fixed at the exit of the step (ADR-059
// decision 11; ADR-063 decision 36). Under a provisional cap a directory that is not in
// the tree yet holds no line, so a package has its cap before its first commit.
// Each of subs names a subdirectory that is a package of its own with a cap of its own,
// as the fake and the suite of a definition are (ADR-060 decision 35): it is neither
// counted nor refused. A sub is a pattern of path.Match over the slash path of a
// directory below dir, element by element, but that an element v* names a major version
// alone, v and a number with no leading zero, as deflint holds sdk/def to: a direct
// subdirectory is named by its name and each sdk/remote/def/<name>/v<N> by def/*/v*
// (ADR-063 decision 36, note of 2026-11-30); a Go file anywhere else below dir, as in
// sdk/remote/def/<name>/vtools, is refused. dirs may name more than one directory, a list of
// paths as PATH is, each held to one package, whose lines add up under the one cap.
// A generated file counts against no cap: it is listed and summed apart (ADR-063
// decision 53). It is a file that says it is generated (isGenerated) and whose base name
// matches one of the patterns of generated, by which the caller names the files that a
// parity check holds to their source. The words alone lift no cap: a file that says it
// is generated and that no pattern names is counted, and the output says so.
func checkLines(dirs string, limit int, provisional bool, generated []string, subs ...string) error {
	for _, s := range subs {
		if _, err := path.Match(s, ""); err != nil {
			return fmt.Errorf("subpackage %s: %w", s, err)
		}
	}
	var files []string
	for _, dir := range filepath.SplitList(dirs) {
		clean := filepath.Clean(dir)
		if _, err := os.Stat(clean); provisional && errors.Is(err, fs.ErrNotExist) {
			fmt.Printf("%6d %s (not in the tree yet)\n", 0, dir)
			continue
		}
		err := filepath.WalkDir(clean, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(clean, p)
			if err != nil {
				return err
			}
			sub := slices.ContainsFunc(subs, func(s string) bool { return ofSub(s, filepath.ToSlash(rel)) })
			if d.IsDir() && p != clean && (d.Name() == "testdata" || sub) {
				return filepath.SkipDir
			}
			if !d.IsDir() && filepath.Dir(p) != clean && strings.HasSuffix(p, ".go") {
				return fmt.Errorf("%s: .go file in subdirectory; a second package needs an ADR", p)
			}
			return nil
		})
		if err != nil {
			return err
		}
		fs, err := sourceFiles(dir)
		if err != nil {
			return err
		}
		files = append(files, fs...)
	}
	total, lifted, apart := 0, 0, ""
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		n := strings.Count(string(b), "\n")
		if len(b) > 0 && b[len(b)-1] != '\n' {
			n++
		}
		named := false
		for _, pat := range generated {
			ok, err := filepath.Match(pat, filepath.Base(p))
			if err != nil {
				return fmt.Errorf("generated=%s: %w", pat, err)
			}
			named = named || ok
		}
		says := isGenerated(p, b)
		if says && named {
			apart += fmt.Sprintf("%6d %s (generated)\n", n, p)
			lifted += n
			continue
		}
		note := ""
		if says {
			note = " (says it is generated, and no parity check is named for it: counted)"
		}
		fmt.Printf("%6d %s%s\n", n, p, note)
		total += n
	}
	kind := "cap"
	if provisional {
		kind = "provisional cap"
	}
	fmt.Printf("%6d total (%s %d)\n", total, kind, limit)
	if apart != "" {
		fmt.Printf("%s%6d generated, against no cap\n", apart, lifted)
	}
	if total > limit {
		return fmt.Errorf("total %d lines exceeds cap %d", total, limit)
	}
	return nil
}

// major is the name of a directory of a major version of a definition (deflint).
var major = regexp.MustCompile(`^v(0|[1-9][0-9]*)$`)

// ofSub reports whether rel, a slash path, is of the sub pattern s of checkLines.
func ofSub(s, rel string) bool {
	ps, rs := strings.Split(s, "/"), strings.Split(rel, "/")
	if len(ps) != len(rs) {
		return false
	}
	for i, p := range ps {
		if ok, _ := path.Match(p, rs[i]); !ok || p == "v*" && !major.MatchString(rs[i]) {
			return false
		}
	}
	return true
}

// isGenerated says whether the Go source src of the file p says that it is generated,
// in the form that go generate fixes: a line "// Code generated ... DO NOT EDIT." before
// the package clause. A file that does not parse is a file written by hand.
func isGenerated(p string, src []byte) bool {
	f, err := parser.ParseFile(token.NewFileSet(), p, src, parser.PackageClauseOnly|parser.ParseComments)
	return err == nil && ast.IsGenerated(f)
}

func checkCoverage(profile, importPath string) error {
	f, err := os.Open(profile)
	if err != nil {
		return err
	}
	defer f.Close()
	type cnt struct{ stmts, covered int }
	files := map[string]*cnt{}
	prefix := strings.TrimSuffix(importPath, "/") + "/"
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if (n == 1 && strings.HasPrefix(line, "mode:")) || line == "" {
			continue
		}
		// name.go:l.c,l.c stmts count
		colon := strings.LastIndex(line, ":")
		fields := strings.Fields(line)
		if colon < 0 || len(fields) != 3 {
			return fmt.Errorf("%s:%d: malformed line %q", profile, n, line)
		}
		stmts, err1 := strconv.Atoi(fields[1])
		hits, err2 := strconv.Atoi(fields[2])
		if err1 != nil || err2 != nil {
			return fmt.Errorf("%s:%d: malformed counts %q", profile, n, line)
		}
		name := line[:colon]
		if !strings.HasPrefix(name, prefix) || strings.HasSuffix(name, "_test.go") {
			continue
		}
		c := files[name]
		if c == nil {
			c = &cnt{}
			files[name] = c
		}
		c.stmts += stmts
		if hits > 0 {
			c.covered += stmts
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no files under %s in %s", importPath, profile)
	}
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)
	var bad []string
	for _, k := range names {
		c := files[k]
		pct := 100.0
		if c.stmts > 0 {
			pct = 100 * float64(c.covered) / float64(c.stmts)
		}
		fmt.Printf("%6.1f%% %s\n", pct, k)
		if c.covered < c.stmts {
			bad = append(bad, k)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("incomplete coverage: %s", strings.Join(bad, ", "))
	}
	return nil
}
