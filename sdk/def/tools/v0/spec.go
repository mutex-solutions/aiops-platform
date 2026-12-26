// SPDX-License-Identifier: Apache-2.0

package tools

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// The most bytes of the two texts that the footer shows (ADR-047 decision 75).
const (
	MaxDialect   = 40
	MaxScopeNote = 120
)

// operation is the parameter that chooses the operation of a tool.
const operation = "operation"

// named is the form of a name that every model server takes for a function.
var named = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// people are the roles that a person has in a tenant.
var people = []tenants.Role{tenants.Viewer, tenants.Operator, tenants.Approver, tenants.TenantAdmin}

// line reports whether s is at most most bytes of printable characters.
func line(s string, most int) bool {
	return len(s) <= most && !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

// Check returns an error that matches ErrSpec for a spec that no registry takes, or nil.
func (s *ToolSpec) Check() error {
	bad := func(format string, a ...any) error { return fmt.Errorf("%w: "+format, append([]any{ErrSpec}, a...)...) }
	if s == nil {
		return bad("there is none")
	}
	params, err := compile(s.Params)
	switch {
	case !named.MatchString(s.Name):
		return bad("the name %q is not 1 to 64 letters, digits, underscores and hyphens", s.Name)
	case s.Description == "":
		return bad("%s has no description", s.Name)
	case err != nil:
		return bad("the params of %s: %w", s.Name, err)
	case params.typ != "object":
		return bad("the params of %s are no schema of an object", s.Name)
	case s.Effects != Read && s.Effects != Write:
		return bad("the effects of %s are %q and neither read nor write", s.Name, s.Effects)
	case s.Permission != "" && !slices.ContainsFunc(people, func(r tenants.Role) bool { return r.Allows(s.Permission) }):
		return bad("%s asks for the permission %q, which no role of a tenant gives", s.Name, s.Permission)
	case s.Signal != "" && !slices.Contains(Signals(), s.Signal):
		return bad("the signal of %s is %q and none of %v", s.Name, s.Signal, Signals())
	case !line(s.Dialect, MaxDialect) || !line(s.ScopeNote, MaxScopeNote):
		return bad("the dialect and the scope note of %s are one line of %d and %d bytes at most", s.Name, MaxDialect, MaxScopeNote)
	case !line(s.Runbook, 512):
		return bad("the runbook of %s is no path", s.Name)
	case slices.ContainsFunc(s.Prerequisites, func(p string) bool { return p == "" || !line(p, 200) }):
		return bad("a prerequisite of %s is no line of 200 bytes at most", s.Name)
	}
	if len(s.Operations) == 0 {
		return nil
	}
	op := params.props[operation]
	if op == nil || !slices.Contains(params.required, operation) || len(op.enum) != len(s.Operations) {
		return bad("%s has operations, and its params do not require one of the same list", s.Name)
	}
	for i, o := range s.Operations {
		if !op.lists(o.Name) || slices.ContainsFunc(s.Operations[:i], func(b Operation) bool { return b.Name == o.Name }) {
			return bad("the operation %q of %s is not in its params, or is there twice", o.Name, s.Name)
		}
		for _, f := range o.Needs {
			if params.props[f] == nil {
				return bad("the operation %q of %s needs %q, which is no parameter", o.Name, s.Name, f)
			}
		}
	}
	return nil
}

// Offered returns the spec as a run gets it: with its permission, and with a description that says
// what each operation needs. A schema cannot say it, and a model that is not told leaves fields out.
func (s ToolSpec) Offered() ToolSpec {
	s.Permission = cmp.Or(s.Permission, tenants.IncidentsView)
	var ops []string
	for _, o := range s.Operations {
		if len(o.Needs) > 0 {
			ops = append(ops, o.Name+" needs "+strings.Join(o.Needs, ", "))
		}
	}
	if len(ops) > 0 {
		s.Description = strings.TrimRight(s.Description, " \n") + "\nBy " + operation + ": " + strings.Join(ops, "; ") + "."
	}
	return s
}

// Check returns an error that matches ErrOptions for a pillar with no id or one that is there twice.
func (o Options) Check() error {
	for i, p := range o.Pillars {
		if p == "" || slices.Contains(o.Pillars[:i], p) {
			return fmt.Errorf("%w: pillars[%d] is empty or there twice", ErrOptions, i)
		}
	}
	return nil
}
