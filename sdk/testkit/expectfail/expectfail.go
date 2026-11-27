// SPDX-License-Identifier: Apache-2.0

// Package expectfail is the mark of ADR-063 decision 29: a commit that adds a failing
// test marks it as expected to fail, and the commit that makes it pass removes the mark,
// so no commit fails make check.
//
//	func TestDial(t *testing.T) {
//		expectfail.Run(t, "the proxy is not written", func(t testing.TB) {
//			// the test, as it will stand once the mark is removed
//		})
//	}
//
// The body still runs on every commit. While it fails, the test passes and logs the
// failure; once it passes, the test fails and says to remove the mark. make check lists
// and counts the marks of the repository (kernelcheck expectfail), which reads the
// source: the reason of Run, and each name and reason of a Set, is a string literal.
package expectfail

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
)

// Set marks the named cases of a table test: the name of a case, and why it fails.
type Set map[string]string

// Run runs body for the case name: as expected to fail when s names it, and on t as it
// is when s does not.
func (s Set) Run(t testing.TB, name string, body func(testing.TB)) {
	t.Helper()
	if why, ok := s[name]; ok {
		Run(t, why, body)
		return
	}
	body(t)
}

// Run runs body as a test that is expected to fail, for the reason given. A body that
// fails does not fail t; a body that passes does; a body that skips and did not fail
// skips t.
//
// ponytail: the body has a testing.TB, so it starts no subtest and is not parallel; mark
// each subtest inside its own t.Run. Run the body in a test binary of its own if a
// marked test ever needs a *testing.T.
func Run(t testing.TB, reason string, body func(testing.TB)) {
	t.Helper()
	b := &marked{TB: t}
	done := make(chan struct{})
	// FailNow and SkipNow end the goroutine that calls them, so the body has its own. A
	// panic of the body is not a failure that was expected: it ends the test binary.
	go func() {
		defer close(done)
		body(b)
	}()
	<-done
	switch {
	case b.failed.Load():
		t.Logf("expected to fail (%s): it fails", reason)
	case b.skipped.Load():
		t.Skip(b.skip.Load())
	default:
		t.Errorf("marked expected to fail (%s) and it passes: remove the mark", reason)
	}
}

// Test is a stub of the mark of a body that needs a *testing.T: it runs the body in
// place.
func Test(t *testing.T, reason string, body func(*testing.T)) { body(t) }

// marked is the testing.TB of a body: it keeps a failure and a skip to itself, logs
// what the body reports, and leaves everything else to the test.
type marked struct {
	testing.TB
	failed, skipped atomic.Bool
	skip            atomic.Value
}

func (m *marked) Fail()                     { m.failed.Store(true) }
func (m *marked) Failed() bool              { return m.failed.Load() }
func (m *marked) FailNow()                  { m.Fail(); runtime.Goexit() }
func (m *marked) Error(a ...any)            { m.TB.Helper(); m.TB.Log(a...); m.Fail() }
func (m *marked) Errorf(f string, a ...any) { m.TB.Helper(); m.TB.Logf(f, a...); m.Fail() }
func (m *marked) Fatal(a ...any)            { m.TB.Helper(); m.TB.Log(a...); m.FailNow() }
func (m *marked) Fatalf(f string, a ...any) { m.TB.Helper(); m.TB.Logf(f, a...); m.FailNow() }
func (m *marked) Skipped() bool             { return m.skipped.Load() }
func (m *marked) SkipNow()                  { m.Skip("the body skipped") }
func (m *marked) Skipf(f string, a ...any)  { m.Skip(fmt.Sprintf(f, a...)) }
func (m *marked) Skip(a ...any) {
	m.skip.Store(fmt.Sprint(a...))
	m.skipped.Store(true)
	runtime.Goexit()
}
