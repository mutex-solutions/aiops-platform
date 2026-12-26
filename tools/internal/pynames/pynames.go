// SPDX-License-Identifier: Apache-2.0

// Package pynames is the one implementation of the Python name rule of ADR-048 decision
// 31, which the adapter generator and the definition lint share (G4-D10): the name of a
// method of a base class, of the object of a key or of a hook, of the module of a
// definition and of the attribute that the call context gives a callback key; the
// declarations of a generated module of a definition, which both tools fill from their own
// reading of the definition; and the refusals that the rule makes. Its keywords are
// keyword.kwlist of CPython 3.12.16, embedded as keywords.txt and proven against the
// pinned interpreter by make python.
package pynames

import (
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// kwlist is keyword.kwlist of CPython 3.12.16, one keyword to a line under comments.
//
//go:embed keywords.txt
var kwlist string

// Keywords are the keywords of CPython 3.12.16, sorted.
var Keywords = keywords()

// keywords reads the embedded list.
func keywords() []string {
	var out []string
	for _, l := range strings.Split(kwlist, "\n") {
		if i := strings.IndexByte(l, '#'); i >= 0 {
			l = l[:i]
		}
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// Keyword reports whether name is a keyword of CPython 3.12.16.
func Keyword(name string) bool { return slices.Contains(Keywords, name) }

// Method returns the Python name of the proto name of a call, which is the name of the
// method of a base class that serves it (07-c4-plugin-sdk.md:1223 and :1226): lower case,
// with an underscore before each capital that is not the first character and that either
// follows a lower-case letter or a digit or stands before a lower-case letter. So
// Describe gives describe, RunOnce run_once, HTTPGet http_get and Run_Once run__once,
// where Run_once, whose letter after the underscore is lower case, gives run_once.
func Method(proto string) string {
	var b strings.Builder
	for i := 0; i < len(proto); i++ {
		c := proto[i]
		if 'A' <= c && c <= 'Z' {
			prev, next := byte(0), byte(0)
			if i > 0 {
				prev = proto[i-1]
			}
			if i+1 < len(proto) {
				next = proto[i+1]
			}
			if i > 0 && (lower(prev) || digit(prev) || lower(next)) {
				b.WriteByte('_')
			}
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// Object returns the Python name of the object of a key or of a hook: that mapping in
// upper case, with each run of characters other than letters and digits as one
// underscore, a run of underscores among them, at either end of the name too. So
// stampers gives STAMPERS, probe/seen PROBE_SEEN, toy.spine TOY_SPINE and run__once
// RUN_ONCE. A name that begins with a separator keeps one underscore, so the attribute
// of a key that names a private attribute of the context still begins with one and the
// refusal of a private attribute stands (G4-D12).
func Object(name string) string {
	s := strings.ToUpper(Method(name))
	var b strings.Builder
	run := false
	for i := 0; i < len(s); i++ {
		if c := s[i]; lower(c) || digit(c) || 'A' <= c && c <= 'Z' {
			if run {
				run = false
				b.WriteByte('_')
			}
			b.WriteByte(c)
			continue
		}
		run = true
	}
	if run {
		b.WriteByte('_')
	}
	return b.String()
}

// Attribute returns the name of the attribute that the call context gives a callback key:
// the object's name in lower case (G4-D12).
func Attribute(key string) string { return strings.ToLower(Object(key)) }

// Errors returns the names of the errors that the enum Error of the proto of a definition
// declares, from its values but the one numbered 0, which is every other error: payload for
// ERROR_PAYLOAD. An error crosses under that name in the trailer aiops-error (ADR-041 decision 10).
func Errors(values []string) ([]string, error) {
	var out []string
	for _, v := range values {
		name, ok := strings.CutPrefix(v, "ERROR_")
		if !ok || name == "" || name != strings.ToUpper(name) {
			return nil, fmt.Errorf("the value %s of the enum Error is not ERROR_ and a name in upper case (ADR-041 decision 10)", v)
		}
		out = append(out, strings.ToLower(name))
	}
	return out, nil
}

// ErrorClass returns the name of the exception of an error of Errors: PayloadError for payload.
func ErrorClass(name string) string {
	var b strings.Builder
	for _, w := range strings.Split(name, "_") {
		if w != "" {
			b.WriteString(strings.ToUpper(w[:1]) + w[1:])
		}
	}
	return b.String() + "Error"
}

// ModuleName returns the name of the Python module of a definition at a major:
// <name>_v<N>, for sdk/def/<name>/v<N>.
func ModuleName(name string, major int) string { return fmt.Sprintf("%s_v%d", name, major) }

// fixed are the names that every generated module of a definition declares beside the
// names that the definition gives: the module holds a DEFINITION, a METHODS table and the
// handler that serve() serves its calls with, and the duplicate check counts them
// (ADR-048 decision 31; G4-D10).
var fixed = []string{"DEFINITION", "METHODS", "handler"}

// reserved are the names that a method of the base class of a contrib definition may
// not take: the methods that the base class gives a default of (G4-D11), and the
// attribute key that names its registry key, which a method of that name shadows
// (ADR-048 decision 31).
var reserved = map[string]string{
	"registration_name": "reserved, and the base class gives it a default (G4-D11)",
	"config_updated":    "reserved, and the base class gives it a default (G4-D11)",
	"registration_spec": "reserved for the spec of a registration (ADR-066, the addition on P17)",
	"key":               "the attribute of the base class that names its registry key, which a method of that name shadows (ADR-048 decision 31)",
}

// envelope are the public methods of the callback envelope that the client of a callback
// definition derives from, whose other names begin with an underscore (ADR-041 decision 13).
var envelope = []string{"call", "with_handle"}

// attributes are the names that the call context holds, which a callback key's attribute
// may not take (G4-D12).
var attributes = []string{"config", "time_remaining", "cancelled", "activation", "log"}

// Call is one call of the service of a definition: its proto name, and the fields of its
// request in the order of their numbers, which the method of the base class takes as the
// parameters after the context (G4-D8).
type Call struct {
	Name   string
	Fields []string
}

// Definition names the declarations of the generated module of one definition and major,
// which the adapter generator reads from the compiler's descriptor set and the definition
// lint from the source of the proto, so that one check reads both.
type Definition struct {
	Module   string   // the name of the module: <name>_v<N>
	Mark     string   // the remote mark of definition.yaml: contrib, callback, both or no
	Service  string   // the service of the proto, which the base class of a contrib definition is named as
	Messages []string // the message classes that the module re-exports
	Calls    []Call   // the calls of the service, of one marked both those of the contribution
	Called   []Call   // of one marked both, the calls of its second service, which a plugin calls back
	Keys     []string // the keys that definition.yaml declares
	Hooks    []string // the hooks whose definition.yaml marks remote
	Errors   []string // the names of the errors that the proto declares (Errors)
}

// Check returns the refusals that the rule makes of the names of the module that d
// declares, joined: a keyword of Python, two names of one module that are equal, a name
// that the module's fixed names or imports already hold, a method of a base class named key,
// registration_name, registration_spec or config_updated, a method of a client named call or
// with_handle or with a leading underscore, a request field named self or ctx, and a key whose context attribute
// the call context holds, for every definition whose module declares keys (ADR-048
// decision 31; G4-D8, G4-D10 to G4-D12).
func Check(d Definition) error {
	m := New(d.Module)
	// The generated module imports these names into its own namespace: grpc, Definition
	// and Method always, Key when it declares keys, Hook when it declares remote hooks,
	// DefinitionError when its proto declares errors,
	// Contribution for a contrib definition and CallbackEnvelope for a callback one. A
	// message class or a base class of one of those names shadows the import (ADR-048 decision 31; ADR-063 decision 13).
	imported := []string{"Definition", "Method", "grpc"}
	if len(d.Keys) > 0 {
		imported = append(imported, "Key")
	}
	if len(d.Hooks) > 0 {
		imported = append(imported, "Hook")
	}
	if len(d.Errors) > 0 {
		imported = append(imported, "DefinitionError")
	}
	contrib, called := d.Mark == "contrib" || d.Mark == "both", d.Called
	if contrib {
		imported = append(imported, "Contribution")
	}
	if d.Mark == "callback" {
		called = d.Calls
	}
	if callback := d.Mark == "callback" || d.Mark == "both"; callback {
		imported = append(imported, "CallbackEnvelope")
	}
	for _, name := range imported {
		_ = m.add("the import "+name, name)
	}
	for _, msg := range d.Messages {
		_ = m.Add("the message "+msg, msg)
	}
	if contrib {
		// All registry keys would use the one service name unchanged for
		// their base classes (ADR-048 decisions 31 and 44).
		_ = m.Add("the base class "+d.Service, d.Service)
		if len(d.Keys) > 1 {
			_ = m.refuse(fmt.Errorf("the base class names for keys %s are equal: the definition has one service %s (ADR-048 decisions 31 and 44)", strings.Join(d.Keys, ", "), d.Service))
		}
		for _, c := range d.Calls {
			_ = m.Call("the method "+c.Name, c.Name)
		}
	}
	if d.Mark == "callback" || d.Mark == "both" {
		client := m
		if contrib { // the methods of the base class are not those of the client, whose table is a second one
			client = New(d.Module)
			_ = m.add("the module's own CALLBACKS", "CALLBACKS")
		}
		_ = m.Add("the client of the definition", "Client")
		for _, c := range called {
			switch name := Method(c.Name); {
			case slices.Contains(envelope, name) || strings.HasPrefix(name, "_"):
				_ = m.refuse(fmt.Errorf("the method %s: %s is a name of the callback envelope, which a method of the client shadows (ADR-041 decision 13)", c.Name, name))
			default:
				if err := client.Add("the method "+c.Name, name); err != nil && client != m {
					_ = m.refuse(err)
				}
			}
		}
	}
	for _, k := range d.Keys {
		_ = m.Add("the key "+Object(k), Object(k))
		_ = m.Attribute("the key "+k, k)
	}
	for _, h := range d.Hooks {
		_ = m.Add("the hook "+Object(h), Object(h))
	}
	for _, e := range d.Errors {
		_ = m.Add("the error "+e, ErrorClass(e))
	}
	for _, c := range append(slices.Clone(d.Calls), d.Called...) {
		for _, f := range c.Fields {
			_ = m.Field("the field "+f+" of the call "+c.Name, f)
		}
	}
	return m.Err()
}

// Module collects the names that one generated module declares, and applies the rule to
// each of them as it is added.
type Module struct {
	name  string
	seen  map[string]string // the Python name, and the declaration that gave it
	attrs map[string]string // the call context's attribute name, and the key that gave it
	errs  []error
}

// New returns the module named name, with the fixed names that every generated module of
// a definition declares already held: DEFINITION, METHODS and handler (G4-D10).
func New(name string) *Module {
	m := &Module{name: name, seen: map[string]string{}, attrs: map[string]string{}}
	for _, f := range fixed {
		m.seen[f] = "the module's own " + f
	}
	return m
}

// Add records the name that Python writes for the declaration that kind names, as a
// message class, a base class, a key object or a hook object, and returns the refusal of
// the rule, or nil.
func (m *Module) Add(kind, name string) error { return m.add(kind, name) }

// Call records the name of the method of a base class that the proto call name gives,
// through Method, and returns the refusal of the rule, or nil.
func (m *Module) Call(kind, proto string) error {
	name := Method(proto)
	if why, ok := reserved[name]; ok {
		return m.refuse(fmt.Errorf("%s: %s is %s", kind, name, why))
	}
	return m.add(kind, name)
}

// Field checks the name of a field of a request, which the method of a base class or a
// listener takes as the parameter after the context: a keyword, self and ctx are refused.
// A field is a parameter of one method, not a name of the module, so two calls may take
// one field name, and the field is recorded in no set of the module's names (G4-D8).
func (m *Module) Field(kind, name string) error {
	switch {
	case name == "":
		return m.refuse(fmt.Errorf("%s: no name", kind))
	case name == "self":
		return m.refuse(fmt.Errorf("%s: self is the receiver of the method", kind))
	case name == "ctx":
		return m.refuse(fmt.Errorf("%s: ctx is the call context of the method", kind))
	case Keyword(name):
		return m.refuse(fmt.Errorf("%s: %s is a keyword of Python 3.12.16 (ADR-048 decision 31)", kind, name))
	}
	return nil
}

// Attribute records the attribute that the call context gives the callback key of kind
// name, through Attribute, and returns the refusal of the rule, or nil. The attribute is
// a name of the call context, not a name of the module: it has its own slot, so a key
// named echo or handler does not collide with the method echo or the module's handler,
// while two keys that map to one attribute still do.
func (m *Module) Attribute(kind, key string) error {
	name := Attribute(key)
	switch {
	case name == "":
		return m.refuse(fmt.Errorf("%s: no name", kind))
	case strings.HasPrefix(name, "_"):
		return m.refuse(fmt.Errorf("%s: %s begins with an underscore, and the call context gives a callback key a public attribute (G4-D12)", kind, name))
	case slices.Contains(attributes, name):
		return m.refuse(fmt.Errorf("%s: %s is an attribute of the call context (G4-D12)", kind, name))
	case Keyword(name):
		return m.refuse(fmt.Errorf("%s: %s is a keyword of Python 3.12.16 (ADR-048 decision 31)", kind, name))
	case m.attrs[name] != "":
		return m.refuse(fmt.Errorf("%s: %s is the attribute of %s too, and two keys may not name one attribute (G4-D12)", kind, name, m.attrs[name]))
	}
	m.attrs[name] = kind
	return nil
}

// add records a module name. Object maps separators to underscores, but a
// leading digit still cannot start a Python identifier.
func (m *Module) add(kind, name string) error {
	switch {
	case name == "":
		return m.refuse(fmt.Errorf("%s: no name", kind))
	case digit(name[0]):
		return m.refuse(fmt.Errorf("%s: %s starts with a digit and is not a Python identifier (ADR-048 decision 31)", kind, name))
	case Keyword(name):
		return m.refuse(fmt.Errorf("%s: %s is a keyword of Python 3.12.16 (ADR-048 decision 31)", kind, name))
	case m.seen[name] != "":
		return m.refuse(fmt.Errorf("%s: %s is the name of %s too, and two names of one module are equal (ADR-048 decision 31)", kind, name, m.seen[name]))
	}
	m.seen[name] = kind
	return nil
}

// refuse keeps the refusal and returns it.
func (m *Module) refuse(err error) error {
	m.errs = append(m.errs, err)
	return err
}

// Err returns the refusals that the rule made, in the order in which they were made.
func (m *Module) Err() error { return errors.Join(m.errs...) }

// lower reports whether c is a lower-case letter of ASCII.
func lower(c byte) bool { return 'a' <= c && c <= 'z' }

// digit reports whether c is a digit of ASCII.
func digit(c byte) bool { return '0' <= c && c <= '9' }
