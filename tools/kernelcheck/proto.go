package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/internal/vet"
)

// mp is the path of the root module.
const mp = "github.com/mutex-solutions/aiops-platform"

// rootsFile lists the roots against which an import of a .proto file resolves, one
// directory of the repository per line, "#" starting a comment. U2 reads it, and the
// adapter generator gives the same roots to the compiler (ADR-054 decision 39).
const rootsFile = "tools/proto-roots.txt"

// protoImport matches an import statement of a .proto file whose comments are blanked,
// in either quote and with or without a blank after a keyword, as the compiler reads it;
// protoComment matches a comment.
var (
	protoImport  = regexp.MustCompile(`\bimport\b\s*(?:(?:public|weak)\b\s*)?(?:"([^"]*)"|'([^']*)')\s*;`)
	protoComment = regexp.MustCompile(`//[^\n]*|(?s:/\*.*?\*/)`)
)

func hasPath(p, prefix string) bool { return p == prefix || strings.HasPrefix(p, prefix+"/") }

// protoEntry is what the clause reads of an entry of the register.
type protoEntry struct {
	ID        string
	Importers []vet.ImportDir
	Imports   struct{ Proto []string }
}

// checkProtoImports is the clause of U2 over the import statements of every .proto file
// under root outside a testdata directory (ADR-054 decisions 39 and 44), with the
// register at register. A file under sdk/def and the frozen handshake file import
// nothing. An import resolves against the roots of rootsFile: a file of the repository
// passes where the table of 07 §1.1 lets the directory of the importing file import the
// directory of the imported one; any other path names a file that an upstream publishes
// and passes only under a prefix of imports.proto, on whole path segments, of an entry
// whose importers list the directory of the importing file. A root outside the
// repository fails, and so does an import that resolves under no root and has no prefix.
func checkProtoImports(root, register string) error {
	var reg struct{ Entries []protoEntry }
	b, err := os.ReadFile(register)
	if err == nil {
		err = yaml.Unmarshal(b, &reg)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", register, err)
	}
	roots, err := protoRoots(root)
	if err != nil {
		return err
	}
	var bad []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			if err == nil && p != root && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return err
		}
		if !strings.HasSuffix(p, ".proto") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		// A comment is blanked to its line ends, so a line number reads as written.
		text := protoComment.ReplaceAllStringFunc(string(src), func(c string) string { return strings.Repeat("\n", strings.Count(c, "\n")) })
		for _, m := range protoImport.FindAllStringSubmatchIndex(text, -1) {
			if m[2] < 0 {
				m[2], m[3] = m[4], m[5]
			}
			imp := text[m[2]:m[3]]
			if why := protoReason(root, roots, reg.Entries, rel, imp); why != "" {
				bad = append(bad, fmt.Sprintf("%s:%d: imports %q: %s", rel, strings.Count(text[:m[0]], "\n")+1, imp, why))
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(bad) > 0 {
		return fmt.Errorf("import boundary violations over .proto files (ADR-054 decision 39):\n%s", strings.Join(bad, "\n"))
	}
	return nil
}

// protoReason is why the import imp of the .proto file rel fails, or "".
func protoReason(root string, roots []string, entries []protoEntry, rel, imp string) string {
	switch {
	case strings.HasPrefix(rel, "sdk/def/"):
		return "a .proto file under sdk/def imports nothing (ADR-063 decision 44)"
	case rel == "sdk/remote/handshake/handshake.proto":
		return "the handshake file imports nothing (ADR-063 decision 6)"
	}
	for _, r := range roots {
		target := path.Join(r, imp)
		if st, err := os.Stat(filepath.Join(root, filepath.FromSlash(target))); err == nil && st.Mode().IsRegular() {
			dir := mp
			if d := path.Dir(target); d != "." {
				dir += "/" + d
			}
			return strings.Join(vet.TableReasons(rel, dir), "; ")
		}
	}
	var ids []string
	for _, e := range entries {
		if slices.ContainsFunc(e.Imports.Proto, func(p string) bool { return hasPath(imp, path.Clean(p)) }) {
			if slices.ContainsFunc(e.Importers, func(i vet.ImportDir) bool { return !i.Tests && hasPath(rel, i.Dir) }) {
				return ""
			}
			ids = append(ids, e.ID)
		}
	}
	if len(ids) > 0 {
		return "outside the importers of its register entry " + strings.Join(ids, ", ") + " (ADR-054 decision 39)"
	}
	return "it resolves under no root and has no prefix of imports.proto of an entry (ADR-054 decision 39)"
}

// protoRoots reads the roots of rootsFile under root, each a clean slash path that must
// lie inside the repository; a tree without the file has none.
func protoRoots(root string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(root, rootsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil // no root: an import of a file of the repository resolves under none
	}
	if err != nil {
		return nil, err
	}
	var roots []string
	var errs []error
	for _, l := range strings.Split(string(b), "\n") {
		l, _, _ = strings.Cut(l, "#")
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		c := path.Clean(l)
		if path.IsAbs(c) || c == ".." || strings.HasPrefix(c, "../") {
			errs = append(errs, fmt.Errorf("%s: the root %q is outside the repository (ADR-054 decision 39)", rootsFile, l))
		}
		roots = append(roots, c)
	}
	return roots, errors.Join(errs...)
}
