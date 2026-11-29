// SPDX-License-Identifier: Apache-2.0

// Package expectfail is the mark of ADR-063 decision 29: a commit that adds a failing
// test marks it as expected to fail, and the commit that makes it pass removes the mark,
// so no commit fails make check.
package expectfail

import "testing"

// Set marks the named cases of a table test: the name of a case, and why it fails.
type Set map[string]string

// Run is a stub of the mark of a case of a table test: it does nothing.
func (s Set) Run(t testing.TB, name string, body func(testing.TB)) {}

// Run is a stub of the mark of a test that is expected to fail: it does nothing.
func Run(t testing.TB, reason string, body func(testing.TB)) {}
