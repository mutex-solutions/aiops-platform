// SPDX-License-Identifier: Apache-2.0

package eval_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
)

// reading is a whole one of two arms over the three cases of the sample: in the first five right,
// two wrong, an unresolved, an unread and a void that ran again, and in the second no answer at all.
func reading(t testing.TB) []eval.Result {
	t.Helper()
	base, err := load(t).Row(record(t, "checkout-bad-image"))
	if err != nil {
		t.Fatal(err)
	}
	var rows []eval.Result
	add := func(arm, id string, run int, o eval.Outcome, change func(*eval.Result)) {
		r := base
		r.Arm, r.Case, r.Run.Run, r.Outcome = arm, id, run, o
		if arm == "open" {
			r.Model.Repository = "another-publisher/example-31b"
		}
		if change != nil {
			change(&r)
		}
		rows = append(rows, r)
	}
	missed := func(r *eval.Result) { r.MissedRead = true }
	none := func(r *eval.Result) { r.Reason = "the estate has no cluster" }
	const one, two, three = "checkout-bad-image", "orders-planned-load", "web-root-full"
	add("default", one, 1, eval.Right, missed)
	add("default", one, 2, eval.Void, func(r *eval.Result) { r.Reason = "leak: the events hold chaos" })
	add("default", one, 2, eval.Right, nil)
	add("default", one, 3, eval.Wrong, missed)
	add("default", two, 1, eval.Wrong, func(r *eval.Result) { r.Doubt = []string{"no evidence"} })
	add("default", two, 2, eval.Unresolved, missed)
	add("default", two, 3, eval.Unread, nil)
	for run := 1; run <= 3; run++ {
		add("default", three, run, eval.Right, nil)
		add("open", one, run, eval.Skipped, none)
		add("open", two, run, eval.NoAlert, nil)
		add("open", three, run, eval.Skipped, none)
	}
	return rows
}

func TestATableIsOneReading(t *testing.T) {
	rows := reading(t)
	got, err := eval.Table(load(t), rows)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Smoke baseline, reading r1.", "roughly 20 points",
		"Case set " + rows[0].CaseSet + ", grader " + eval.GraderVersion + ", product " + rows[0].Product.Commit,
		"| Arm | Rate | right | wrong | unresolved | unread | no-answer | no-alert | skipped | void | Right where that is not the answer | void by a leak | Wrong with no doubt signal | Not right after a missed read |",
		"| default | 5 of 9 (56 %) | 5 | 2 | 1 | 1 | 0 | 0 | 0 | 1 | 0 of 3 (0 %) | 1 | 1 of 2 (50 %) | 2 of 4 (50 %) |",
		"| open | none | 0 | 0 | 0 | 0 | 0 | 3 | 6 | 0 | none | 0 | none | none |",
		"- default: example-publisher/example-27b at " + rows[0].Model.Revision + ", Apache-2.0, quantisation none, on example-server 1.0.0; harness aiops/harness-native 0.1.0.",
		"- open: another-publisher/example-31b at ",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the table holds no %q:\n%s", want, got)
		}
	}
}

func TestATableNeverMixes(t *testing.T) {
	for name, tc := range map[string]struct {
		change func([]eval.Result) []eval.Result
		want   string
	}{
		"two versions of the grader": {func(r []eval.Result) []eval.Result { r[5].Grader = "0"; return r }, "another reading, case set, grader or product"},
		"two case sets":              {func(r []eval.Result) []eval.Result { r[5].CaseSet = strings.Repeat("0", 64); return r }, "another reading, case set, grader or product"},
		"two readings":               {func(r []eval.Result) []eval.Result { r[5].Reading = "r2"; return r }, "another reading, case set, grader or product"},
		"two products":               {func(r []eval.Result) []eval.Result { r[5].Product.Commit = strings.Repeat("d", 40); return r }, "another reading, case set, grader or product"},
		"two models in one arm":      {func(r []eval.Result) []eval.Result { r[5].Model.Quantisation = "w4a16"; return r }, "another model or harness"},
		"a run that counts twice":    {func(r []eval.Result) []eval.Result { return append(r, r[0]) }, "a second row"},
		"more than one void in ten":  {func(r []eval.Result) []eval.Result { return append(r, r[1], r[1]) }, "3 of 21 rows are void: this is no reading"},
		"the case set of another lab": {func(r []eval.Result) []eval.Result {
			for i := range r {
				r[i].CaseSet = strings.Repeat("0", 64)
			}
			return r
		}, "that of the lab is"},
		"a fourth run": {func(r []eval.Result) []eval.Result { r[0].Run.Run = 4; return r }, "no run of a reading"},
		"a model that nobody pinned": {func(r []eval.Result) []eval.Result {
			for i := range r {
				if r[i].Arm == "open" {
					r[i].Model = eval.Model{Unpinned: true, Repository: "example/model-a", Server: "hosted"}
				}
			}
			return r
		}, "an unpinned model is in no reading"},
		"weights with no licence":        {func(r []eval.Result) []eval.Result { r[0].Model.Licence = ""; return r }, "model.licence"},
		"an outcome of no list":          {func(r []eval.Result) []eval.Result { r[0].Outcome = "partly"; return r }, `unknown outcome "partly"`},
		"a skip with no reason":          {func(r []eval.Result) []eval.Result { r[8].Reason = ""; return r }, "skipped with the reason"},
		"a void with no reason of three": {func(r []eval.Result) []eval.Result { r[1].Reason = "odd"; return r }, "void with the reason"},
		"no row":                         {func([]eval.Result) []eval.Result { return nil }, "no row"},
	} {
		if got, err := eval.Table(load(t), tc.change(reading(t))); err == nil || !strings.Contains(err.Error(), tc.want) || got != "" {
			t.Errorf("%s: %v; want an error with %q", name, err, tc.want)
		}
	}
}

// A run that is not there, and a void that did not run again, would raise the rate unseen.
func TestATableIsAWholeReading(t *testing.T) {
	if got, err := eval.Table(load(t), reading(t)[:1]); err == nil || !strings.Contains(err.Error(), "missing") || got != "" {
		t.Errorf("one row: %v; want an error that says what is missing", err)
	}
	rows := reading(t)
	if got, err := eval.Table(load(t), append(rows[:2:2], rows[3:]...)); err == nil || !strings.Contains(err.Error(), "run 2, arm default: missing") || got != "" {
		t.Errorf("a void that did not run again: %v; want an error that names it", err)
	}
}

func TestReadRefusesAKeyThatItDoesNotKnow(t *testing.T) {
	rows, err := eval.Read[eval.Alert](strings.NewReader("{\"rule\":\"a\",\"after\":1}\n{\"rule\":\"b\",\"after\":2.5}\n"))
	if err != nil || fmt.Sprint(rows) != "[{a 1} {b 2.5}]" {
		t.Errorf("Read = %v, %v", rows, err)
	}
	if _, err := eval.Read[eval.Alert](strings.NewReader("{\"rule\":\"a\"}\n{\"rule\":\"b\",\"score\":1}\n")); err == nil || !strings.Contains(err.Error(), `line 2: json: unknown field "score"`) {
		t.Errorf("Read = %v", err)
	}
}

// Most cases alert where their cause is, so an answer that reads nothing and repeats the entity of the alert is
// right in them. The table says how often, and gives the rate of the other cases apart (decision 31).
func TestTheTableShowsWhatNamingTheAlertIsWorth(t *testing.T) {
	got, err := eval.Table(load(t), reading(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"An answer that reads nothing and names what alerts is right in 2 of the 3 cases (67 %).",
		"| Right where that is not the answer |", "| 0 of 3 (0 %) |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the table holds no %q:\n%s", want, got)
		}
	}
}
