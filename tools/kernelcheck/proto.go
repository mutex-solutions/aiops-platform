// SPDX-License-Identifier: Apache-2.0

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
	"strconv"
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

// The tokens of a .proto file that the clause reads as the compiler does: a comment; a
// string literal, in either quote; what may stand between two tokens, blanks and
// comments, a blank being any of the six that the tokenizer of the compiler reads as one,
// the vertical tab among them, which \s of RE2 leaves out; and an import statement, plain,
// public, weak or, in edition 2024, option, whose path is one or more adjacent literals,
// which the compiler joins. protoToken matches, from the left, a comment, an import
// statement or a literal, so that neither a comment nor a literal hides an import or
// holds one; protoPart, a comment or a literal of the path of an import.
const (
	protoComment = `//[^\n]*|/\*(?s:.*?)\*/`
	protoLiteral = `"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'`
	protoGap     = `(?:[\t\n\v\f\r ]|` + protoComment + `)*`
)

var (
	protoToken = regexp.MustCompile(protoComment + `|\bimport\b` + protoGap + `(?:(?:public|weak|option)\b` + protoGap + `)?((?:` + protoLiteral + `)(?:` +
		protoGap + `(?:` + protoLiteral + `))*)` + protoGap + `;|` + protoLiteral)
	protoPart = regexp.MustCompile(protoComment + `|` + protoLiteral)
)

// protoUnquote is the text of the string literal lit as the compiler decodes it: an
// octal escape of one to three digits, a hex escape of one or two, \u and \U of four and
// eight hex digits, and any other escaped character as C reads it.
func protoUnquote(lit string) string {
	s := lit[1 : len(lit)-1]
	var b strings.Builder
	digits := func(from, most int, set string) int { // the end of the digits of set from from
		end := from
		for end < len(s) && end < from+most && strings.IndexByte(set, s[end]) >= 0 {
			end++
		}
		return end
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch c := s[i]; {
		case '0' <= c && c <= '7':
			end := digits(i, 3, "01234567")
			n, _ := strconv.ParseUint(s[i:end], 8, 16)
			b.WriteByte(byte(n))
			i = end - 1
		case c == 'x' || c == 'X':
			end := digits(i+1, 2, "0123456789abcdefABCDEF")
			n, _ := strconv.ParseUint(s[i+1:end], 16, 8)
			b.WriteByte(byte(n))
			i = end - 1
		case c == 'u' || c == 'U':
			width := map[byte]int{'u': 4, 'U': 8}[c]
			if end := digits(i+1, width, "0123456789abcdefABCDEF"); end == i+1+width {
				n, _ := strconv.ParseUint(s[i+1:end], 16, 32)
				b.WriteRune(rune(n))
				i = end - 1
			} else {
				b.WriteByte(c)
			}
		default:
			if k := strings.IndexByte("abfnrtv", c); k >= 0 {
				c = "\a\b\f\n\r\t\v"[k]
			}
			b.WriteByte(c)
		}
	}
	return b.String()
}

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
			if err == nil && skipped(root, p) {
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
		text := string(src)
		for _, m := range protoToken.FindAllStringSubmatchIndex(text, -1) {
			if m[2] < 0 {
				continue // a comment or a literal outside an import
			}
			var imp strings.Builder
			for _, part := range protoPart.FindAllString(text[m[2]:m[3]], -1) {
				if part[0] == '"' || part[0] == '\'' {
					imp.WriteString(protoUnquote(part))
				}
			}
			if why := protoReason(root, roots, reg.Entries, rel, imp.String()); why != "" {
				bad = append(bad, fmt.Sprintf("%s:%d: imports %q: %s", rel, strings.Count(text[:m[0]], "\n")+1, imp.String(), why))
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
	case !fs.ValidPath(imp) || imp == "." || strings.Contains(imp, `\`):
		return "an import must be a clean slash path relative to a proto root (ADR-054 decision 39)"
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
