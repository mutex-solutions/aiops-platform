// SPDX-License-Identifier: Apache-2.0

// Package expectfail is the mark of ADR-063 decision 29: a commit that adds a failing
// test marks it as expected to fail, and the commit that makes it pass removes the mark,
// so no commit fails make check.
//
//	expectfail.Run(t, "the proxy is not written", func(t testing.TB) { /* the test */ })
//
// The body runs on every commit. While it fails, the test passes and logs the failure;
// once it passes, the test fails and says to remove the mark. make check lists and
// counts the marks (kernelcheck expectfail) from the source: a mark is a direct call of
// Run or Test or a case of a Set literal, with its reason and its name as string literals.
package expectfail

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// Set marks the named cases of a table test: the name of a case, and why it fails.
type Set map[string]string

// Run runs body for the case name, as expected to fail when s names the case.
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
// skips t. The body has a testing.TB, so it starts no subtest: Test marks one that does.
func Run(t testing.TB, reason string, body func(testing.TB)) {
	t.Helper()
	b := &marked{TB: t}
	// FailNow and SkipNow end the goroutine that calls them, so the body has its own. A
	// panic of the body is not a failure that was expected: it ends the test binary.
	var wg sync.WaitGroup
	wg.Go(func() { body(b) })
	wg.Wait()
	switch {
	case b.failed.Load():
		t.Logf("expected to fail (%s): it fails", reason)
	case b.Skipped():
		t.Skip(b.skip.Load())
	default:
		t.Errorf("marked expected to fail (%s) and it passes: remove the mark", reason)
	}
}

// testEnv names the test that a second process of the test binary runs alone.
const testEnv = "AIOPS_EXPECTFAIL_TEST"

// Test is Run for a body that needs a *testing.T, as a suite run does. It is called from
// a top-level test, which it runs once more, alone, in a second process of the test
// binary, where the body runs on t. A run that ends in any way but as a failed or a
// passed test, a panic among them, fails t; a test that skips there has passed.
func Test(t *testing.T, reason string, body func(*testing.T)) {
	t.Helper()
	if os.Getenv(testEnv) == t.Name() {
		body(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1")
	cmd.Env = append(os.Environ(), testEnv+"="+t.Name())
	switch out, err := cmd.CombinedOutput(); {
	case cmd.ProcessState.ExitCode() == 1: // a failed test, and no panic
		t.Logf("expected to fail (%s): it fails\n%s", reason, out)
	case err != nil:
		t.Fatalf("marked expected to fail (%s) and its run ended with %v, which is no failed test\n%s", reason, err, out)
	default:
		t.Errorf("marked expected to fail (%s) and it passes: remove the mark\n%s", reason, out)
	}
}

// Case marks one case of a suite, a subtest that conformance.Run starts: the subject's
// mount calls it with the t of the case. A case that s names, by the name that the suite
// gives it, runs once more, alone, in a second process of the test binary, as Test runs
// its test, and is skipped in this one; there, and for a case that s does not name, Case
// does nothing and the case runs in place.
func (s Set) Case(t *testing.T) {
	t.Helper()
	name := t.Name()[strings.LastIndex(t.Name(), "/")+1:]
	for c, why := range s {
		if strings.ReplaceAll(c, " ", "_") == name && os.Getenv(testEnv) != t.Name() {
			Test(t, why, nil)
			t.SkipNow()
		}
	}
}

// marked is the testing.TB of a body: it keeps a failure and a skip to itself, logs
// what the body reports, and leaves everything else to the test.
type marked struct {
	testing.TB
	failed atomic.Bool
	skip   atomic.Value // why the body skipped, a string, once it has
}

func (m *marked) Fail()                     { m.failed.Store(true) }
func (m *marked) Failed() bool              { return m.failed.Load() }
func (m *marked) FailNow()                  { m.Fail(); runtime.Goexit() }
func (m *marked) Error(a ...any)            { m.TB.Helper(); m.TB.Log(a...); m.Fail() }
func (m *marked) Errorf(f string, a ...any) { m.TB.Helper(); m.TB.Logf(f, a...); m.Fail() }
func (m *marked) Fatal(a ...any)            { m.TB.Helper(); m.TB.Log(a...); m.FailNow() }
func (m *marked) Fatalf(f string, a ...any) { m.TB.Helper(); m.TB.Logf(f, a...); m.FailNow() }
func (m *marked) Skipped() bool             { return m.skip.Load() != nil }
func (m *marked) SkipNow()                  { m.Skip("the body skipped") }
func (m *marked) Skipf(f string, a ...any)  { m.Skip(fmt.Sprintf(f, a...)) }
func (m *marked) Skip(a ...any)             { m.skip.Store(fmt.Sprint(a...)); runtime.Goexit() }
