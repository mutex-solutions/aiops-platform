// Package pynames is the one implementation of the Python name rule of ADR-048 decision
// 31, which the adapter generator and the definition lint share (G4-D10): the name of a
// method of a base class, of the object of a key or of a hook, of the module of a
// definition and of the attribute that the call context gives a callback key, and the
// refusals that the rule makes. Its keywords are keyword.kwlist of CPython 3.12.16,
// embedded as keywords.txt and proven against the pinned interpreter by make python.
//
// The rule stands in until it is written (lane G4 of group 4): every name is the name
// that its declaration gives, and no name is refused. The cases of pynames_test.go expect
// the rule.
package pynames

import (
	_ "embed"
	"errors"
	"fmt"
)

// kwlist is keyword.kwlist of CPython 3.12.16, one keyword to a line under comments.
//
//go:embed keywords.txt
var kwlist string

// Keyword reports whether name is a keyword of CPython 3.12.16.
func Keyword(name string) bool { return false }

// Method returns the Python name of the proto name of a call, which is the name of the
// method of a base class that serves it.
func Method(proto string) string { return proto }

// Object returns the Python name of the object of a key or of a hook.
func Object(name string) string { return name }

// Attribute returns the name of the attribute that the call context gives a callback
// key: the object's name in lower case (G4-D12).
func Attribute(key string) string { return "" }

// ModuleName returns the name of the Python module of a definition at a major:
// <name>_v<N>, for sdk/def/<name>/v<N>.
func ModuleName(name string, major int) string { return fmt.Sprintf("%s_v%d", name, major) }

// Module collects the names that one generated module declares, and applies the rule to
// each of them as it is added.
type Module struct {
	name string
	seen map[string]string // the Python name, and the declaration that gave it
	errs []error
}

// New returns the module named name, which is the <name>_v<N> of its file, with the
// fixed names that every generated module declares.
func New(name string) *Module { return &Module{name: name, seen: map[string]string{}} }

// Add records the name that Python writes for the declaration that kind names, as a
// message class, a base class, a key object or a hook object, and returns the refusal of
// the rule, or nil.
func (m *Module) Add(kind, name string) error { return nil }

// Call records the name of the method of a base class that the proto call name gives,
// through Method, and returns the refusal of the rule, or nil.
func (m *Module) Call(kind, proto string) error { return nil }

// Field records the name of a field of a request or of a reply, which a method of a base
// class or a listener takes as the parameter after the context, and returns the refusal
// of the rule, or nil.
func (m *Module) Field(kind, name string) error { return nil }

// Attribute records the attribute that the call context gives the callback key of kind
// name, through Attribute, and returns the refusal of the rule, or nil.
func (m *Module) Attribute(kind, key string) error { return nil }

// Err returns the refusals that the rule made, in the order in which they were made.
func (m *Module) Err() error { return errors.Join(m.errs...) }
