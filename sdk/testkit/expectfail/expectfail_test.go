// SPDX-License-Identifier: Apache-2.0

package expectfail

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// outer stands for the test that carries a mark, and records what Run tells it.
type outer struct {
	testing.TB
	errors, logs, skips []string
}

func (o *outer) Helper()                   {}
func (o *outer) Log(a ...any)              { o.logs = append(o.logs, fmt.Sprint(a...)) }
func (o *outer) Logf(f string, a ...any)   { o.logs = append(o.logs, fmt.Sprintf(f, a...)) }
func (o *outer) Error(a ...any)            { o.errors = append(o.errors, fmt.Sprint(a...)) }
func (o *outer) Errorf(f string, a ...any) { o.errors = append(o.errors, fmt.Sprintf(f, a...)) }
func (o *outer) Skip(a ...any)             { o.skips = append(o.skips, fmt.Sprint(a...)) }
func (o *outer) Skipf(f string, a ...any)  { o.skips = append(o.skips, fmt.Sprintf(f, a...)) }

const why = "the code is not written"

// The six ways a test fails: none of them fails the test that carries the mark, and
// the log says that the failure was expected, why, and what the failure was.
func TestAFailingBodyDoesNotFailTheTest(t *testing.T) {
	for _, tc := range []struct {
		name string
		body func(testing.TB)
		text string
	}{
		{"Error", func(t testing.TB) { t.Error("got ", 7) }, "got 7"},
		{"Errorf", func(t testing.TB) { t.Errorf("got %d", 7) }, "got 7"},
		{"Fail", func(t testing.TB) { t.Fail() }, ""},
		{"Fatal", func(t testing.TB) { t.Fatal("got ", 7) }, "got 7"},
		{"Fatalf", func(t testing.TB) { t.Fatalf("got %d", 7) }, "got 7"},
		{"FailNow", func(t testing.TB) { t.FailNow() }, ""},
	} {
		o := &outer{TB: t}
		Run(o, why, tc.body)
		logs := strings.Join(o.logs, "\n")
		if len(o.errors) != 0 || len(o.skips) != 0 {
			t.Errorf("%s: the test was told errors %q and skips %q", tc.name, o.errors, o.skips)
		}
		if !strings.Contains(logs, "expected to fail ("+why+")") || !strings.Contains(logs, tc.text) {
			t.Errorf("%s: the log is %q", tc.name, logs)
		}
	}
}

// Error lets the body go on and Fatal ends it, as on a test of the testing package, and
// the body reads its own failure.
func TestFatalEndsTheBodyAndErrorDoesNot(t *testing.T) {
	var seen []string
	Run(&outer{TB: t}, why, func(t testing.TB) {
		seen = append(seen, fmt.Sprint("failed=", t.Failed()))
		t.Error("first")
		seen = append(seen, fmt.Sprint("failed=", t.Failed()))
		t.Fatal("second")
		seen = append(seen, "after Fatal")
	})
	if want := []string{"failed=false", "failed=true"}; !slices.Equal(seen, want) {
		t.Errorf("the body went %q, want %q", seen, want)
	}
}

// A marked test that passes fails, and the failure says to remove the mark.
func TestAPassingBodyFailsTheTest(t *testing.T) {
	o := &outer{TB: t}
	Run(o, why, func(testing.TB) {})
	if len(o.errors) != 1 || !strings.Contains(o.errors[0], "remove the mark") || !strings.Contains(o.errors[0], why) {
		t.Errorf("the test was told errors %q", o.errors)
	}
}

// A body that skips neither failed nor passed: the test is skipped with the body's
// reason.
func TestASkippedBodySkipsTheTest(t *testing.T) {
	for _, tc := range []struct {
		name string
		body func(testing.TB)
		text string
	}{
		{"Skip", func(t testing.TB) { t.Skip("no runtime") }, "no runtime"},
		{"Skipf", func(t testing.TB) { t.Skipf("no %s", "runtime") }, "no runtime"},
		{"SkipNow", func(t testing.TB) { t.SkipNow() }, ""},
	} {
		o := &outer{TB: t}
		after := false
		Run(o, why, func(t testing.TB) {
			tc.body(t)
			after = true
		})
		if after || len(o.errors) != 0 || len(o.skips) != 1 || !strings.Contains(o.skips[0], tc.text) {
			t.Errorf("%s: after=%v, errors %q, skips %q", tc.name, after, o.errors, o.skips)
		}
	}
}

// A Set marks the cases it names and leaves every other case as it is.
func TestSet(t *testing.T) {
	s := Set{"marked": why}
	fails, passes := func(t testing.TB) { t.Error("wrong") }, func(testing.TB) {}
	for _, tc := range []struct {
		name   string
		body   func(testing.TB)
		errors string
	}{
		{"marked", fails, ""},
		{"marked", passes, "remove the mark"},
		{"other", fails, "wrong"},
		{"other", passes, ""},
	} {
		o := &outer{TB: t}
		s.Run(o, tc.name, tc.body)
		got := strings.Join(o.errors, "\n")
		if (tc.errors == "") != (got == "") || !strings.Contains(got, tc.errors) {
			t.Errorf("case %q: errors %q, want %q", tc.name, got, tc.errors)
		}
	}
}
