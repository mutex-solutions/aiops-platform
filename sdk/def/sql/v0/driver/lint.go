// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"fmt"
	"slices"
	"strings"
)

// Diagnostic is one finding of LintMigration: a line of the file and what it says there.
type Diagnostic struct {
	Line int
	Text string
}

// LintMigration reports each statement of a migration file that names an object outside
// schema and pg_catalog, or that alters row-level security or a policy, which the applier
// writes (ADR-064 decision 27). It reads the bodies of functions and of DO blocks as well.
// It is a lint and no boundary: it reads the text with no catalog, takes a qualifier that
// the statement introduces for a table or an alias, and sees neither a name in a string nor
// a statement that a body puts together. CheckMigrationSQL and the applier refuse what a
// file may not do.
func LintMigration(schema, file string) []Diagnostic {
	l := linter{own: schema}
	var stmt []lexeme
	for _, t := range append(lex(file, 1), lexeme{kind: symbol, text: ";"}) {
		if t.kind != symbol || t.text != ";" {
			stmt = append(stmt, t)
			continue
		}
		l.statement(stmt, nil)
		stmt = nil
	}
	return l.found
}

type linter struct {
	own   string
	found []Diagnostic
}

func (l *linter) report(line int, format string, a ...any) {
	d := Diagnostic{line, fmt.Sprintf(format, a...) + " (ADR-064 decision 27)"}
	if !slices.Contains(l.found, d) {
		l.found = append(l.found, d)
	}
}

func (l *linter) foreign(schema string) bool { return schema != l.own && schema != "pg_catalog" }

// name is a qualified name of a statement: its parts, and the lexemes that hold it.
type name struct {
	parts      []string
	start, end int
}

// statement reads one statement, or the whole body of a function, whose variables and
// parameters are names of every statement in it. outer are the names around a body.
func (l *linter) statement(ts []lexeme, outer map[string]int) {
	at := func(i int) lexeme {
		if i < 0 || i >= len(ts) {
			return lexeme{}
		}
		return ts[i]
	}
	// known counts what can qualify a column: each name that stands alone, and the last part
	// of each qualified one.
	known := map[string]int{"new": 1, "old": 1, "excluded": 1, "toast": 1}
	for n := range outer {
		known[n]++
	}
	var names []name
	for i := 0; i < len(ts); i++ {
		if !ts[i].named() || at(i-1).is(".") {
			continue
		}
		n := name{parts: []string{ts[i].text}, start: i, end: i + 1}
		for at(n.end).is(".") {
			n.end++
			if at(n.end).named() {
				n.parts = append(n.parts, at(n.end).text)
				n.end++
			} else {
				n.parts = append(n.parts, "") // t.* or an operator of a schema
			}
		}
		if last := n.parts[len(n.parts)-1]; len(n.parts) > 1 || last != "public" { // PUBLIC is every role
			known[last]++
		}
		if len(n.parts) > 1 {
			names = append(names, n)
		}
		i = n.end - 1
	}
	for _, n := range names {
		if l.foreign(n.parts[0]) && !column(at, n, known) {
			l.report(ts[n.start].line, "the migration names %s, an object outside the schema %s of the plugin", strings.TrimSuffix(strings.Join(n.parts, "."), "."), l.own)
		}
	}
	extension := false // whose schema is an option after its name
	for i, t := range ts {
		extension = !t.is(";") && (extension || t.word("extension") && at(i-1).word("create", "alter"))
		switch {
		case t.word("policy") && at(i-1).word("create", "alter", "drop"):
			l.report(at(i-1).line, "the migration writes a policy; the applier writes those of the schema")
		case t.word("row") && at(i+1).word("level") && at(i+2).word("security"):
			l.report(t.line, "the migration alters row-level security, which the applier writes")
		case t.word("schema") && at(i-1).word("create", "drop", "alter", "set", "in", "on") || extension && t.word("schema"):
			l.schemas(at, i+1, "names")
		case t.word("search_path") && at(i-1).word("set", "local", "session") && (at(i+1).is("=") || at(i+1).word("to")):
			l.schemas(at, i+2, "puts in the search path")
		case t.kind == text && at(i-1).word("as", "do", "execute", "plpgsql", "sql"):
			l.statement(lex(t.text, t.line), known)
		}
	}
}

// schemas reports the foreign ones of the list of schemas at i.
func (l *linter) schemas(at func(int) lexeme, i int, does string) {
	for at(i).word("if", "not", "exists") {
		i++
	}
	for ; at(i).named() || at(i).kind == text; i += 2 {
		if t := at(i); l.foreign(t.text) && t.text != "" && t.text != "pg_temp" && !t.word("authorization", "default") {
			l.report(t.line, "the migration %s the schema %s, which is not the schema %s of the plugin", does, t.text, l.own)
		}
		if !at(i + 1).is(",") {
			return
		}
	}
}

// column reports whether the qualified name n is one of a column or of a setting, and so
// names no schema.
func column(at func(int) lexeme, n name, known map[string]int) bool {
	before := at(n.start - 1)
	for i := n.start - 2; before.word("only", "exists", "if", "not", "concurrently"); i-- {
		before = at(i)
	}
	switch {
	case len(n.parts) > 2 || at(n.end).is("(") || before.is("::"): // an object of a schema, a call, a type
		return false
	case before.word("set", "local", "session", "reset", "show"):
		return true
	case before.word("column") || before.word("by") && at(n.start-2).word("owned"), at(n.end).is("%") && at(n.end+1).word("type"):
		return true
	case before.word("table", "join", "update", "references", "truncate", "view", "index", "sequence", "function", "procedure", "domain"),
		before.word("into") && at(n.start-2).word("insert", "merge"), before.word("from") && !within(at, n.start-1):
		return false
	}
	others := known[n.parts[0]]
	if n.parts[0] == n.parts[len(n.parts)-1] {
		others-- // itself
	}
	return others > 0
}

// within reports whether the FROM at i belongs to a function such as extract(x FROM y) or
// to IS DISTINCT FROM, and so introduces no table.
func within(at func(int) lexeme, i int) bool {
	if at(i-1).word("distinct") && at(i-2).word("is", "not") {
		return true
	}
	for depth := 0; i > 0; i-- {
		switch {
		case at(i).is(")"):
			depth++
		case at(i).is("(") && depth > 0:
			depth--
		case at(i).is("("):
			return at(i-1).word("extract", "substring", "trim", "overlay")
		}
	}
	return false
}

type lexKind int

const (
	symbol lexKind = iota // also a number
	word                  // unquoted, in lower case
	quoted                // a quoted identifier
	text                  // a string or a dollar-quoted one
)

// lexeme is one word, name, string or symbol of SQL, with the line that it starts on.
type lexeme struct {
	kind lexKind
	text string
	line int
}

func (t lexeme) named() bool      { return t.kind == word || t.kind == quoted }
func (t lexeme) is(s string) bool { return t.kind == symbol && t.text == s }
func (t lexeme) word(any ...string) bool {
	return t.kind == word && slices.Contains(any, t.text)
}

func identByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
}

// lex reads src, which starts at line, without its comments.
func lex(src string, line int) (out []lexeme) {
	for i := 0; i < len(src); {
		start, kind, body := i, symbol, ""
		c := src[i]
		// till moves i past the next end and returns what stands before it.
		till := func(end string) string {
			from := i
			if n := strings.Index(src[i:], end); n >= 0 {
				i += n + len(end)
				return src[from : i-len(end)]
			}
			i = len(src)
			return src[from:]
		}
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
			kind = -1
		case strings.HasPrefix(src[i:], "--"):
			till("\n")
			kind = -1
		case strings.HasPrefix(src[i:], "/*"):
			i += 2
			for depth := 1; depth > 0 && i < len(src); {
				switch {
				case strings.HasPrefix(src[i:], "/*"):
					depth, i = depth+1, i+2
				case strings.HasPrefix(src[i:], "*/"):
					depth, i = depth-1, i+2
				default:
					i++
				}
			}
			kind = -1
		case c == '\'' || c == '"':
			q := string(c)
			escaped := c == '\'' && len(out) > 0 && out[len(out)-1].word("e") && i > 0 && identByte(src[i-1])
			var b []byte
			for i++; i < len(src); i++ {
				if escaped && src[i] == '\\' && i+1 < len(src) {
					i++
				} else if src[i] == c && !strings.HasPrefix(src[i+1:], q) {
					break
				} else if src[i] == c {
					i++
				}
				b = append(b, src[i])
			}
			i = min(i+1, len(src))
			if kind, body = text, string(b); c == '"' {
				kind = quoted
			}
		case c == '$':
			j := i + 1
			for j < len(src) && identByte(src[j]) {
				j++
			}
			if i = j; j < len(src) && src[j] == '$' {
				i++
				kind, body = text, till(src[start:i])
			}
		case c >= '0' && c <= '9':
			for i < len(src) && (identByte(src[i]) || src[i] == '.' && i+1 < len(src) && src[i+1] >= '0' && src[i+1] <= '9') {
				i++
			}
		case identByte(c):
			for i < len(src) && (identByte(src[i]) || src[i] == '$') {
				i++
			}
			kind, body = word, strings.ToLower(src[start:i])
		case strings.HasPrefix(src[i:], "::"):
			i, body = i+2, "::"
		default:
			i, body = i+1, string(c)
		}
		if kind >= 0 {
			out = append(out, lexeme{kind, body, line})
		}
		line += strings.Count(src[start:i], "\n")
	}
	return out
}
