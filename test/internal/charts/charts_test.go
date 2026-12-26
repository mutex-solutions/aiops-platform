// SPDX-License-Identifier: Apache-2.0

package charts_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Every test that needs Helm or the packaged charts, itself or by a function of its package, skips in
// make check, so make charts has to select it and to name its package.
func TestMakeChartsSelectsWhatNeedsHelm(t *testing.T) {
	out, err := exec.Command("make", "-s", "--no-print-directory", "-C", "../../..", "chart-cases").Output()
	if err != nil {
		t.Fatal(err)
	}
	selects := regexp.MustCompile(strings.TrimSpace(string(out)))
	files, err := filepath.Glob("../../*/*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]map[string][]string{} // by directory and function, the names that it uses
	for _, file := range files {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Dir(file)
		if calls[dir] == nil {
			calls[dir] = map[string][]string{}
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.SelectorExpr:
					if of, ok := x.X.(*ast.Ident); ok && of.Name == "charts" {
						calls[dir][fn.Name.Name] = append(calls[dir][fn.Name.Name], "charts."+x.Sel.Name)
					}
				case *ast.Ident:
					calls[dir][fn.Name.Name] = append(calls[dir][fn.Name.Name], x.Name)
				}
				return true
			})
		}
	}
	n := 0
	for dir, of := range calls {
		needs := []string{"charts.New", "charts.CheckPackaged"}
		for i := 0; i < len(needs); i++ {
			for name, uses := range of {
				if slices.Contains(uses, needs[i]) && !slices.Contains(needs, name) {
					needs = append(needs, name)
				}
			}
		}
		for _, name := range needs[2:] {
			if !strings.HasPrefix(name, "Test") {
				continue
			}
			if n++; !selects.MatchString(name) {
				t.Errorf("make charts does not run %s of %s, and make check skips it", name, dir)
			}
		}
	}
	if n < 15 {
		t.Errorf("%d tests need Helm", n)
	}
}
