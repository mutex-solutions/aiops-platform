// SPDX-License-Identifier: Apache-2.0

package oncallreplay

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// document is the operations of a GraphQL document by name. It knows as much of the language as the one
// document of the plugin uses: named operations with variables, fields, aliases, arguments and selections.
type document map[string]operation

type operation struct {
	mutation bool
	takes    []string // the variables that must have a value
	fields   []field
}

type field struct {
	as, name string
	args     map[string]any // a value of JSON, or a variable
	sub      []field
}

type variable string

// object is a value with fields, each a value, or a func(args) (any, error) where the field takes some or
// is dear. args are those of one field.
type object map[string]any

type args map[string]any

func (a args) text(name string) string { s, _ := a[name].(string); return s }

var token = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*|-?[0-9]+|"[^"]*"|[^\s,]`)

type parser struct{ left []string }

func (p *parser) next() string {
	if len(p.left) == 0 {
		return ""
	}
	t := p.left[0]
	p.left = p.left[1:]
	return t
}

func (p *parser) is(t string) bool {
	if len(p.left) > 0 && p.left[0] == t {
		p.left = p.left[1:]
		return true
	}
	return false
}

// broken is what the parser panics with, and parse returns.
type broken struct{ error }

func (p *parser) want(t string) {
	if got := p.next(); got != t {
		panic(broken{fmt.Errorf("%q in the place of %q", got, t)})
	}
}

func parse(text string) (doc document, err error) {
	defer func() {
		if b, is := recover().(broken); is {
			err = b.error
		}
	}()
	doc = document{}
	for p := (&parser{token.FindAllString(text, -1)}); len(p.left) > 0; {
		kind, name := p.next(), p.next()
		if kind != "query" && kind != "mutation" || doc[name].fields != nil {
			return nil, fmt.Errorf("%s %s is no operation, or one of two with that name", kind, name)
		}
		op := operation{mutation: kind == "mutation"}
		if p.is("(") {
			for !p.is(")") {
				p.want("$")
				op.takes = append(op.takes, p.next())
				p.want(":")
				p.next()
				p.want("!")
			}
		}
		op.fields = p.selection()
		used := map[string]bool{}
		uses(op.fields, used)
		for _, v := range op.takes { // the upstream makes no key for a document that breaks this rule
			if !used[v] {
				return nil, fmt.Errorf("%s does not use $%s", name, v)
			}
			delete(used, v)
		}
		if len(used) > 0 {
			return nil, fmt.Errorf("%s uses %v and does not take it", name, used)
		}
		doc[name] = op
	}
	return doc, nil
}

func (p *parser) selection() (out []field) {
	p.want("{")
	for !p.is("}") {
		f := field{name: p.next()}
		f.as = f.name
		if p.is(":") {
			f.name = p.next()
		}
		if p.is("(") {
			f.args = p.members(")")
		}
		if len(p.left) > 0 && p.left[0] == "{" {
			f.sub = p.selection()
		}
		if f.name == "" {
			panic(broken{fmt.Errorf("a selection has no end")})
		}
		out = append(out, f)
	}
	return out
}

func (p *parser) members(end string) map[string]any {
	out := map[string]any{}
	for !p.is(end) {
		name := p.next()
		p.want(":")
		out[name] = p.value()
	}
	return out
}

func (p *parser) value() any {
	switch t := p.next(); {
	case t == "$":
		return variable(p.next())
	case t == "{":
		return p.members("}")
	case t == "[":
		out := []any{}
		for !p.is("]") {
			out = append(out, p.value())
		}
		return out
	case strings.HasPrefix(t, `"`):
		return strings.Trim(t, `"`)
	case t == "":
		panic(broken{fmt.Errorf("a value has no end")})
	default:
		if n, err := strconv.ParseFloat(t, 64); err == nil {
			return n
		}
		return t // of an enum
	}
}

// uses adds the variables of the fields to used.
func uses(v any, used map[string]bool) {
	switch x := v.(type) {
	case []field:
		for _, f := range x {
			uses(f.args, used)
			uses(f.sub, used)
		}
	case map[string]any:
		for _, e := range x {
			uses(e, used)
		}
	case []any:
		for _, e := range x {
			uses(e, used)
		}
	case variable:
		used[string(x)] = true
	}
}

// run answers the operation from root with the fields that it selects, and no others.
func (o operation) run(root object, with map[string]any) (any, error) {
	for name := range with {
		if !slices.Contains(o.takes, name) {
			return nil, fmt.Errorf("the variable %s is not taken", name)
		}
	}
	for _, name := range o.takes {
		if with[name] == nil {
			return nil, fmt.Errorf("the variable %s has no value", name)
		}
	}
	return selects(root, o.fields, with)
}

func selects(v any, fields []field, with map[string]any) (any, error) {
	switch x := v.(type) {
	case object:
		if len(fields) == 0 {
			return nil, fmt.Errorf("an object has no selection")
		}
		out := map[string]any{}
		for _, f := range fields {
			got, ok := x[f.name]
			if !ok {
				return nil, fmt.Errorf("there is no field %s", f.name)
			}
			call, takes := got.(func(args) (any, error))
			if !takes && f.args != nil {
				return nil, fmt.Errorf("the field %s takes no argument", f.name)
			}
			var err error
			if takes {
				a, _ := bound(f.args, with).(map[string]any)
				got, err = call(a)
			}
			if err == nil {
				out[f.as], err = selects(got, f.sub, with)
			}
			if err != nil {
				return nil, err
			}
		}
		return out, nil
	case []any:
		out := []any{}
		for _, e := range x {
			got, err := selects(e, fields, with)
			if err != nil {
				return nil, err
			}
			out = append(out, got)
		}
		return out, nil
	case nil:
		return nil, nil
	}
	if len(fields) > 0 {
		return nil, fmt.Errorf("a value has the selection %v", fields)
	}
	return v, nil
}

// bound is v with the values of the variables.
func bound(v any, with map[string]any) any {
	switch x := v.(type) {
	case variable:
		return with[string(x)]
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = bound(e, with)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = bound(e, with)
		}
		return out
	}
	return v
}
