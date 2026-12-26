// SPDX-License-Identifier: Apache-2.0

package main

// The Python name rule of the definition lint (ADR-048 decision 31; ADR-063 decision 13;
// G4-D10): a definition whose Python names break the rule fails, and so does the adapter
// generator that writes the module. The lint reads definition.yaml, which marks the
// definition and names its keys and hooks, and the source of the proto beside it, which
// names its service, its calls and its messages; the rule itself is tools/internal/pynames,
// which the generator reads on the compiler's descriptor set.

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/tools/internal/pynames"
)

// protoField is one field of a message.
type protoField struct {
	name   string
	number int
}

// protoCall is one rpc of the service of a definition's proto: its name, and the message
// of its request.
type protoCall struct {
	name    string
	request string
}

// protoDecls are the names that the Python module of a definition derives from its proto:
// its services, their calls, the fields of its messages and its errors.
type protoDecls struct {
	services []string
	calls    [][]protoCall // of each service
	messages map[string][]protoField
	errors   []string // the values of the enum Error, but the one numbered 0
}

// pythonNames returns the problems of the Python names of the definition d (ADR-048
// decision 31; G4-D10), or nil. A definition that the generator writes no Python module
// for is no problem of this rule.
func pythonNames(d *definition) []string {
	cfg, err := os.ReadFile(filepath.Join(d.dir, "definition.yaml"))
	if err != nil {
		return nil // layout reports it
	}
	var f file
	if err := yaml.Unmarshal(cfg, &f); err != nil {
		return nil // layout reports it
	}
	var keys, hooks []string
	if f.singleClass() {
		if f.Key != "" {
			keys = append(keys, f.Key)
		}
	} else {
		keys = sortedKeys(f.Class)
	}
	for _, h := range sortedKeys(f.Hooks) {
		if oneOf(f.Hooks[h]["remote"].Value, "yes", "raw") {
			hooks = append(hooks, h)
		}
	}
	if !oneOf(f.Remote, "contrib", "callback", "both") && len(hooks) == 0 {
		return nil // the generator writes no Python module for it
	}
	if f.Remote == "no" {
		keys = nil // a plugin listens on its hooks through no key
	}
	src, err := os.ReadFile(filepath.Join(d.dir, d.name+".proto"))
	if err != nil {
		if oneOf(f.Remote, "contrib", "both") {
			return nil // contrib reports the missing proto of a contrib definition
		}
		return []string{"no proto beside the definition, " + d.name + ".proto, whose service names the Python module of its definition (ADR-048 decision 31; ADR-041 decision 35)"}
	}
	p := readProto(string(src))
	switch n := len(p.services); {
	case n == 0:
		return []string{"the proto declares no service, whose name the Python module of its definition takes (ADR-048 decision 31; ADR-041 decision 35)"}
	case f.Remote == "both" && n != 2:
		return []string{fmt.Sprintf("the proto declares %d services, and that of a definition marked both the one of its contribution and then the one of its callbacks (ADR-048 decision 16)", n)}
	case f.Remote != "both" && n > 1:
		return []string{fmt.Sprintf("the proto declares %d services, and the Python module of a definition serves one (ADR-048 decision 31; ADR-041 decision 35)", len(p.services))}
	}
	errs, err := pynames.Errors(p.errors)
	if err != nil {
		return []string{err.Error()}
	}
	decl := pynames.Definition{Module: pynames.ModuleName(d.name, d.major), Mark: f.Remote, Service: p.services[0], Keys: keys, Hooks: hooks, Errors: errs}
	for _, m := range sortedKeys(p.messages) {
		decl.Messages = append(decl.Messages, m)
	}
	for i, of := range []*[]pynames.Call{&decl.Calls, &decl.Called}[:len(p.calls)] {
		for _, c := range p.calls[i] {
			*of = append(*of, pynames.Call{Name: c.name, Fields: fieldNamesOf(p.messages[c.request])})
		}
	}
	if err := pynames.Check(decl); err != nil {
		return strings.Split(err.Error(), "\n")
	}
	return nil
}

// fieldNamesOf returns the names of the fields of a message in the order of their
// numbers, which the method of a base class takes as the parameters after the context
// (G4-D8).
func fieldNamesOf(fields []protoField) []string {
	sorted := slices.Clone(fields)
	slices.SortStableFunc(sorted, func(a, b protoField) int { return a.number - b.number })
	names := make([]string, len(sorted))
	for i, f := range sorted {
		names[i] = f.name
	}
	return names
}

// readProto reads the declarations of a .proto file of a definition: its services, the
// calls of each service, the top-level messages with their fields, and the enum Error.
func readProto(src string) protoDecls {
	toks := protoTokens(src)
	out := protoDecls{messages: map[string][]protoField{}}
	for i := 0; i < len(toks); i++ {
		if i+2 >= len(toks) || toks[i+2] != "{" {
			continue
		}
		name := toks[i+1]
		var body []string
		switch toks[i] {
		case "service":
			out.services = append(out.services, name)
			body, i = protoBody(toks, i+2)
			out.calls = append(out.calls, protoCalls(body))
		case "message":
			body, i = protoBody(toks, i+2)
			out.messages[name] = protoFields(body)
		case "enum":
			body, i = protoBody(toks, i+2)
			for _, v := range protoFields(body) {
				if name == "Error" && v.number != 0 {
					out.errors = append(out.errors, v.name)
				}
			}
		}
	}
	return out
}

// protoCalls returns the calls of the body of a service: each rpc's name, and the last
// segment of the name of its request, which a fully qualified name writes.
func protoCalls(body []string) []protoCall {
	var out []protoCall
	for i := 0; i+2 < len(body); i++ {
		if body[i] != "rpc" || body[i+2] != "(" {
			continue
		}
		close := i + 3
		for close < len(body) && body[close] != ")" {
			close++
		}
		if close == len(body) {
			break
		}
		out = append(out, protoCall{name: body[i+1], request: protoType(strings.Join(body[i+3:close], ""))})
		i = close
	}
	return out
}

// protoType returns the name of a type as the proto writes it: the last segment of a
// fully qualified name.
func protoType(t string) string {
	if i := strings.LastIndexByte(t, '.'); i >= 0 {
		return t[i+1:]
	}
	return t
}

// protoFields returns the fields of the body of a message: for each statement at the
// body's own depth that ends "<name> = <number>", the name and the number, with the
// options after the number left out, and the fields of a oneof at that depth, which are
// fields of the message. A nested message or enum keeps its own fields out (G4-D8).
func protoFields(body []string) []protoField {
	body = withoutOptions(body)
	var out []protoField
	depth, start := 0, 0
	for i := 0; i <= len(body); i++ {
		if i < len(body) {
			switch body[i] {
			case "{":
				if depth == 0 && i >= 2 && body[i-2] == "oneof" {
					inner, close := protoBody(body, i)
					out = append(out, protoFields(inner)...)
					start, i = close+1, close
					continue
				}
				depth++
			case "}":
				depth--
			}
			if !(depth == 0 && body[i] == ";") {
				continue
			}
		}
		stmt, next := body[start:i], i+1
		start = next
		if n := len(stmt); n >= 3 && stmt[n-2] == "=" && identToken(stmt[n-3]) {
			if number, err := strconv.Atoi(stmt[n-1]); err == nil {
				out = append(out, protoField{name: stmt[n-3], number: number})
			}
		}
	}
	return out
}

// withoutOptions returns the tokens with each field option left out: the run from "[" to
// its matching "]", which holds no token of a field's name or number.
func withoutOptions(toks []string) []string {
	out := make([]string, 0, len(toks))
	for i := 0; i < len(toks); i++ {
		if toks[i] != "[" {
			out = append(out, toks[i])
			continue
		}
		depth := 1
		for i++; i < len(toks) && depth > 0; i++ {
			switch toks[i] {
			case "[":
				depth++
			case "]":
				depth--
			}
		}
		i--
	}
	return out
}

// protoBody returns the tokens between the braces that open at toks[open], and the index
// of the closing brace.
func protoBody(toks []string, open int) ([]string, int) {
	depth := 1
	for i := open + 1; i < len(toks); i++ {
		switch toks[i] {
		case "{":
			depth++
		case "}":
			depth--
			if depth == 0 {
				return toks[open+1 : i], i
			}
		}
	}
	return toks[min(open+1, len(toks)):], len(toks) - 1
}

// protoTokens returns the tokens of a .proto file: its identifiers and numbers, each
// string literal as one token, and each other character that is no blank as a token of its
// own. A comment is no token.
func protoTokens(src string) []string {
	var toks []string
	for i := 0; i < len(src); i++ {
		switch c := src[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f':
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i += 2
			for i+1 < len(src) && (src[i] != '*' || src[i+1] != '/') {
				i++
			}
			i++
		case c == '"' || c == '\'':
			j := i + 1
			for j < len(src) && src[j] != c {
				if src[j] == '\\' {
					j++
				}
				j++
			}
			toks = append(toks, src[i:min(j+1, len(src))])
			i = j
		case identByte(c):
			j := i
			for j < len(src) && identByte(src[j]) {
				j++
			}
			toks = append(toks, src[i:j])
			i = j - 1
		default:
			toks = append(toks, src[i:i+1])
		}
	}
	return toks
}

// identByte reports whether c may stand in a name of a .proto file: a letter, a digit or
// an underscore.
func identByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_'
}

// identToken reports whether t is one name of a .proto file.
func identToken(t string) bool {
	if t == "" {
		return false
	}
	for i := 0; i < len(t); i++ {
		if !identByte(t[i]) {
			return false
		}
	}
	return true
}

// pythonProblems returns the problems of the Python names of every definition that the
// adapter generator writes a module for, each prefixed with the directory of its definition
// (ADR-048 decision 31; ADR-063 decision 13; G4-D10): the definitions of sdk/def, and those
// of test/dist/def, which no release distribution holds and whose Python names the lint
// reads beside the others.
func pythonProblems(root string) []string {
	var out []string
	if defs, err := find(root); err == nil {
		for _, d := range defs {
			out = append(out, prefix(d, pythonNames(d))...)
		}
	}
	for _, d := range testDefinitions(root) {
		out = append(out, prefix(d, pythonNames(d))...)
	}
	return out
}

// testDefinitions lists the definitions under test/dist/def, the fixtures of the test
// distributions (ADR-060 decision 28; ADR-063 decision 51). They hold no suite and no
// deftest.Agree test, so the lint reads their Python names alone.
func testDefinitions(root string) []*definition {
	base := filepath.Join(root, "test", "dist", "def")
	names, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []*definition
	for _, n := range names {
		if !n.IsDir() {
			continue
		}
		versions, err := os.ReadDir(filepath.Join(base, n.Name()))
		if err != nil {
			continue
		}
		for _, v := range versions {
			m := majorDir.FindStringSubmatch(v.Name())
			if !v.IsDir() || m == nil {
				continue
			}
			major, _ := strconv.Atoi(m[1])
			rel := "test/dist/def/" + n.Name() + "/" + v.Name()
			out = append(out, &definition{name: n.Name(), major: major, dir: filepath.Join(root, filepath.FromSlash(rel)), rel: rel})
		}
	}
	return out
}
