// SPDX-License-Identifier: Apache-2.0

package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// MaxArgs is the most bytes that the arguments of one call have.
const MaxArgs = 64 << 10

// schema is a compiled JSON Schema, in the keywords of ADR-052 decision 2.
type schema struct {
	typ      string
	props    map[string]*schema
	required []string
	more     *schema // additionalProperties as a schema
	closed   bool    // additionalProperties: false
	items    *schema
	enum     []any
	min, max *float64
	pattern  *regexp.Regexp
}

var types = []string{"object", "array", "string", "integer", "number", "boolean"}

// compile reads a schema. It refuses a keyword that it does not know, since a rule that nobody
// checks is no rule. The validator of sdk/plugin reads the schemas that a config type gives, which
// have no required and no enum, and trees that tell an integer from a float.
func compile(raw json.RawMessage) (*schema, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, errors.New("a schema is not a JSON object")
	}
	s := &schema{}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		v, err := m[k], error(nil)
		switch k {
		case "type":
			if err = json.Unmarshal(v, &s.typ); err == nil && !slices.Contains(types, s.typ) {
				err = fmt.Errorf("%q is none of %v", s.typ, types)
			}
		case "properties":
			var props map[string]json.RawMessage
			err = json.Unmarshal(v, &props)
			s.props = map[string]*schema{}
			for _, p := range slices.Sorted(maps.Keys(props)) {
				if s.props[p], err = compile(props[p]); err != nil {
					err = fmt.Errorf("%s: %w", p, err)
					break
				}
			}
		case "required":
			err = json.Unmarshal(v, &s.required)
		case "additionalProperties":
			if open := true; json.Unmarshal(v, &open) == nil {
				s.closed = !open
			} else {
				s.more, err = compile(v)
			}
		case "items":
			s.items, err = compile(v)
		case "enum":
			var list any
			if list, err = decode(v); err == nil {
				if s.enum, _ = list.([]any); len(s.enum) == 0 {
					err = errors.New("it is no list with an entry")
				}
			}
		case "minimum":
			err = json.Unmarshal(v, &s.min)
		case "maximum":
			err = json.Unmarshal(v, &s.max)
		case "pattern":
			var p string
			if err = json.Unmarshal(v, &p); err == nil {
				s.pattern, err = regexp.Compile(p)
			}
		case "$schema", "$comment", "title", "description", "default", "examples", "deprecated", "readOnly", "writeOnly": // annotations
		default:
			err = errors.New("nothing checks this keyword")
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
	}
	return s, nil
}

// decode reads one JSON value, with its numbers as they are written.
func decode(raw []byte) (v any, err error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err = d.Decode(&v); err == nil {
		if _, end := d.Token(); end != io.EOF {
			err = errors.New("there is text after the value")
		}
	}
	return v, err
}

func (s *schema) lists(v any) bool {
	return slices.ContainsFunc(s.enum, func(e any) bool { return reflect.DeepEqual(e, v) })
}

// CheckArgs returns an error that matches ErrArguments unless args is one JSON object that the
// params allow, with every field that its operation needs. The loop of a harness calls it before it
// makes a call a step, and the dispatcher before the call. A tool checks what is left: that a time
// is one, that a range is no longer than its bound.
func (s *ToolSpec) CheckArgs(args json.RawMessage) error {
	params, err := compile(s.Params)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSpec, err)
	}
	refused := func(what string) error { return fmt.Errorf("%w %s: %s", ErrArguments, s.Name, what) }
	if len(args) > MaxArgs {
		return refused(fmt.Sprintf("they are longer than %d bytes", MaxArgs))
	}
	v, err := decode(args)
	fields, ok := v.(map[string]any)
	if err != nil || !ok {
		return refused("they are not one JSON object")
	}
	var found []string
	params.check("", fields, &found)
	if op, _ := fields[operation].(string); len(found) == 0 {
		for _, o := range s.Operations {
			var missing []string
			for _, f := range o.Needs {
				if _, there := fields[f]; !there && o.Name == op {
					missing = append(missing, f)
				}
			}
			if len(missing) > 0 {
				found = append(found, fmt.Sprintf("the operation %s needs %s, and there is no %s", op, strings.Join(o.Needs, ", "), strings.Join(missing, ", ")))
			}
		}
	}
	if len(found) == 0 {
		return nil
	}
	if most := 5; len(found) > most {
		found = append(found[:most], "and more")
	}
	return refused(strings.Join(found, "; "))
}

// Operation returns the operation that args choose, "" for a tool that has none. The args fit the
// spec.
func (s *ToolSpec) Operation(args json.RawMessage) string {
	var a struct{ Operation string }
	if len(s.Operations) == 0 || json.Unmarshal(args, &a) != nil {
		return ""
	}
	return a.Operation
}

// check adds to found what is wrong with v at the path at, by the field and the rule and never by
// the value.
func (s *schema) check(at string, v any, found *[]string) {
	where := at
	if at == "" {
		where = "the arguments"
	}
	bad := func(format string, a ...any) { *found = append(*found, where+" "+fmt.Sprintf(format, a...)) }
	if !s.admits(v) {
		bad("is not of the type %s", s.typ)
		return
	}
	if s.enum != nil && !s.lists(v) {
		list, _ := json.Marshal(s.enum)
		bad("is none of %s", list)
	}
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		switch {
		case err != nil:
			bad("is out of range")
		case s.min != nil && f < *s.min:
			bad("is below the minimum of %v", *s.min)
		case s.max != nil && f > *s.max:
			bad("is above the maximum of %v", *s.max)
		}
	case string:
		if s.pattern != nil && !s.pattern.MatchString(x) {
			bad("does not match %s", s.pattern)
		}
	case []any:
		for i, e := range x {
			if s.items != nil {
				s.items.check(at+"["+strconv.Itoa(i)+"]", e, found)
			}
		}
	case map[string]any:
		for _, k := range s.required {
			if _, ok := x[k]; !ok {
				*found = append(*found, join(at, k)+" is required and missing")
			}
		}
		for _, k := range slices.Sorted(maps.Keys(x)) {
			switch p := s.props[k]; {
			case p != nil:
				p.check(join(at, k), x[k], found)
			case slices.ContainsFunc(slices.Collect(maps.Keys(s.props)), func(p string) bool { return strings.EqualFold(p, k) }):
				// A tool in Go would read it as the field, past the rules of that one.
				*found = append(*found, fmt.Sprintf("there is a field %.40q, which differs from one of the tool by its capitals", k))
			case s.more != nil:
				s.more.check(join(at, k), x[k], found)
			case s.closed:
				*found = append(*found, fmt.Sprintf("there is a field %.40q, and the fields are %s", k, strings.Join(slices.Sorted(maps.Keys(s.props)), ", ")))
			}
		}
	}
}

func join(at, k string) string {
	if at == "" {
		return k
	}
	return at + "." + k
}

// admits reports whether v is of the type of s. An integer is written with no fraction and no
// exponent, as the tool that decodes it wants it.
func (s *schema) admits(v any) bool {
	var is string
	switch x := v.(type) {
	case map[string]any:
		is = "object"
	case []any:
		is = "array"
	case string:
		is = "string"
	case bool:
		is = "boolean"
	case json.Number:
		is = "number"
		if _, err := strconv.ParseInt(x.String(), 10, 64); err == nil && s.typ == "integer" {
			is = "integer"
		}
	}
	return s.typ == "" || s.typ == is
}
