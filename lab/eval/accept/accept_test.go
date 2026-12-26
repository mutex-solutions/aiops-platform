// SPDX-License-Identifier: Apache-2.0

package accept_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
	"github.com/mutex-solutions/aiops-platform/lab/eval/accept"
)

// lab is a set of cases of each target, the first of a workload with the tag of leg A.
func lab(t testing.TB, workloads, hosts, none int) *eval.Set {
	t.Helper()
	m := fstest.MapFS{}
	add := func(id, target, path, need, tag, cause string) {
		dir := "eval/cases/" + id
		m[dir+"/x.sh"] = &fstest.MapFile{Data: []byte("true\n")}
		m[dir+"/case.yaml"] = &fstest.MapFile{Data: fmt.Appendf(nil, "version: 1\nid: %s\ntarget: %s\ntags: [%s]\nneeds: [%s]\npath: %s\n"+
			"inject: {run: x.sh, timeout: 1m}\ntookHold: {run: x.sh, timeout: 1m}\nheal: {run: x.sh, timeout: 1m}\nhealed: {run: x.sh, timeout: 1m}\n", id, target, tag, need, path)}
		m["eval/truth/"+id+".yaml"] = &fstest.MapFile{Data: fmt.Appendf(nil, "version: 1\ncase: %s\nrootCause: %s\nrule: a-rule\nfirstAlert: {from: 0s, to: 9m}\n", id, cause)}
	}
	for i := range workloads {
		tag := ""
		if i == 0 {
			tag = "leg-a"
		}
		add(fmt.Sprintf("work-%d", i), "workload", "git", "cluster", tag, "workload:east/shop/Deployment/a")
	}
	for i := range hosts {
		add(fmt.Sprintf("machine-%d", i), "host", "host", "host", "", "host:agent/web")
	}
	for i := range none {
		add(fmt.Sprintf("quiet-%d", i), "none", "app", "cluster", "", "none")
	}
	s, err := eval.Load(m)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// reading is a whole one that leg E accepts: 144 rows, with wrong answers in both arms.
func reading(s *eval.Set) (rows []eval.Result) {
	for _, arm := range []string{accept.Default, "open"} {
		for id := range s.Cases {
			for run := 1; run <= 3; run++ {
				r := eval.Result{Run: eval.Run{Reading: "r1", Case: id, Run: run, Arm: arm,
					Product: eval.Product{Commit: strings.Repeat("a1", 20), Digest: "sha256:" + strings.Repeat("b2", 32)}, Harness: eval.Harness{ID: "h", Version: "1"},
					Model: eval.Model{Repository: "one/a-27b", Revision: strings.Repeat("c3", 20), Licence: "MIT", Quantisation: "none", Server: "s", ServerVersion: "1"}},
					Outcome: eval.Right, StoppedBy: "done", CaseSet: s.Hash, Grader: eval.GraderVersion}
				if arm == "open" {
					r.Model.Repository, r.NoEgress = "two/b-31b", true
				}
				if run == 2 && id != "work-0" {
					r.Outcome, r.StoppedBy = eval.Wrong, "repeat"
				}
				rows = append(rows, r)
			}
		}
	}
	return rows
}

func TestLegEAcceptsASmokeBaseline(t *testing.T) {
	s := lab(t, 12, 8, 4)
	rows := reading(s)
	if len(rows) != 144 {
		t.Fatalf("the reading has %d rows", len(rows))
	}
	for i := range rows { // a fault of a rule, which its column shows
		if rows[i].Case == "quiet-2" {
			rows[i].Outcome, rows[i].StoppedBy = eval.NoAlert, ""
		}
	}
	text, err := accept.LegE(s, rows)
	if err != nil || strings.Contains(text, "NOT") || strings.Count(text, "- met: ") != 4 || !strings.Contains(text, "the case of leg A is right in 3 of 3 on the default binding (3)") {
		t.Fatalf("LegE = %v:\n%s", err, text)
	}
}

// Each condition of decision 9 by itself. No rate is one of them.
func TestLegERefuses(t *testing.T) {
	first := func(rows []eval.Result, arm, id string) *eval.Result {
		for i := range rows {
			if rows[i].Arm == arm && rows[i].Case == id {
				return &rows[i]
			}
		}
		panic("no row")
	}
	for name, c := range map[string]struct {
		lab    [3]int
		change func([]eval.Result)
		want   string
	}{
		"too few cases of a host":    {[3]int{13, 7, 4}, nil, "7 cases of the target host, and 8 are asked for"},
		"no case without a fault":    {[3]int{12, 8, 0}, nil, "0 cases of the target none"},
		"the harness failed":         {[3]int{12, 8, 4}, func(r []eval.Result) { first(r, "open", "machine-1").StoppedBy = "failed" }, `machine-1, run 1, arm open: stopped by "failed"`},
		"a cap ended a right run":    {[3]int{12, 8, 4}, func(r []eval.Result) { first(r, "default", "machine-1").StoppedBy = "steps" }, `stopped by "steps"`},
		"a reason that nobody knows": {[3]int{12, 8, 4}, func(r []eval.Result) { first(r, "default", "machine-1").StoppedBy = "" }, `stopped by ""`},
		"no answer":                  {[3]int{12, 8, 4}, func(r []eval.Result) { first(r, "default", "quiet-1").Outcome = eval.NoAnswer }, "no answer"},
		"another incident failed":    {[3]int{12, 8, 4}, func(r []eval.Result) { first(r, "default", "work-3").Others = []string{"done", "failed"} }, "the investigation of another incident"},
		"an estate that lacks a host": {[3]int{12, 8, 4}, func(r []eval.Result) {
			x := first(r, "open", "machine-0")
			x.Outcome, x.Reason = eval.Skipped, "the estate has no host"
		}, "skipped, the estate has no host"},
		"the case of leg A is wrong once": {[3]int{12, 8, 4}, func(r []eval.Result) { first(r, "default", "work-0").Outcome = eval.Wrong }, "work-0, run 1, arm default: wrong"},
		"the case of leg A had no alert":  {[3]int{12, 8, 4}, func(r []eval.Result) { first(r, "default", "work-0").Outcome = eval.NoAlert }, "work-0, run 1, arm default: no-alert"},
		"two arms of one publisher":       {[3]int{12, 8, 4}, func(r []eval.Result) { each(r, func(x *eval.Result) { x.Model.Repository = "One/x" }) }, "both arms are weights of one"},
		"a way out that nobody closed":    {[3]int{12, 8, 4}, func(r []eval.Result) { first(r, "open", "work-0").NoEgress = false }, "nobody showed that the arm open reached no public address"},
		"no default arm": {[3]int{12, 8, 4}, func(r []eval.Result) {
			each(r, func(x *eval.Result) { x.Arm = strings.Replace(x.Arm, "default", "hosted", 1) })
		}, "no arm is called default"},
	} {
		s := lab(t, c.lab[0], c.lab[1], c.lab[2])
		rows := reading(s)
		if c.change != nil {
			c.change(rows)
		}
		if text, err := accept.LegE(s, rows); !errors.Is(err, accept.ErrNot) || !strings.Contains(text, "- NOT MET: ") || !strings.Contains(text, c.want) {
			t.Errorf("%s: %v; want a refusal with %q:\n%s", name, err, c.want, text)
		}
	}
	// One arm alone is no baseline of both, and rows that are no reading are none.
	s := lab(t, 12, 8, 4)
	if text, err := accept.LegE(s, reading(s)[:72]); !errors.Is(err, accept.ErrNot) || !strings.Contains(text, "the reading has 1 arms") {
		t.Errorf("one arm: %v:\n%s", err, text)
	}
	if text, err := accept.LegE(s, reading(s)[:71]); err == nil || errors.Is(err, accept.ErrNot) || text != "" {
		t.Errorf("a run that is missing: %v, %q", err, text)
	}
}

// A case-run whose rule never fired has no investigation of its own, and those of its other incidents count
// all the same: one that the harness failed, the first one of the record too, and one that never came to a
// harness or did not end, which has no transcript.
func TestLegEReadsEveryInvestigation(t *testing.T) {
	s := lab(t, 12, 8, 4)
	for name, c := range map[string]struct{ first, more, want string }{
		"the only one failed":     {`{"alerts":[{"rule":"other-rule","after":70}],"answer":{"kind":"","flags":["incomplete"],"doubt":[],"digest":true,"stoppedBy":"failed"},"transcript":[{"kind":"first-message","text":"x"}]}`, "", `stopped by "failed"`},
		"the only one was denied": {`{"alerts":[{"rule":"other-rule","after":70}],"ended":"denied"}`, "", `stopped by "denied"`},
		"another one goes on":     {`{"alerts":[{"rule":"other-rule","after":70}]}`, `{"alerts":[{"rule":"other-rule","after":80}],"ended":"running"}`, `stopped by "running"`},
	} {
		rows := reading(s)
		for i := range rows {
			if x := &rows[i]; x.Arm == "open" && x.Case == "work-3" && x.Run.Run == 1 {
				r := eval.Record{Run: x.Run, Signals: []string{}}
				if err := json.Unmarshal([]byte(c.first), &r); err != nil {
					t.Fatal(err)
				}
				if c.more != "" {
					r.More = make([]eval.Investigated, 1)
					if err := json.Unmarshal([]byte(c.more), &r.More[0]); err != nil {
						t.Fatal(err)
					}
				}
				row, err := s.Row(r)
				if err != nil || row.Outcome != eval.NoAlert {
					t.Fatalf("%s: Row = %+v, %v; want no-alert", name, row, err)
				}
				*x = row
			}
		}
		if text, err := accept.LegE(s, rows); !errors.Is(err, accept.ErrNot) || !strings.Contains(text, c.want) {
			t.Errorf("%s: %v; want a refusal with %q:\n%s", name, err, c.want, text)
		}
	}
}

// An arm that measured little is no baseline: more than one in ten of its case-runs with no alert is as many
// voids (decision 8), whatever the others say.
func TestLegERefusesAnArmWithoutAlerts(t *testing.T) {
	s := lab(t, 12, 8, 4)
	for _, cases := range []int{2, 3, 23} { // of 24, each three times
		rows, quiet := reading(s), map[string]bool{}
		for i := range rows {
			if x := &rows[i]; x.Arm == "open" && x.Case != "work-0" && (quiet[x.Case] || len(quiet) < cases) {
				quiet[x.Case] = true
				x.Outcome, x.StoppedBy = eval.NoAlert, ""
			}
		}
		text, err := accept.LegE(s, rows)
		if want := cases > 2; errors.Is(err, accept.ErrNot) != want || want && !strings.Contains(text, fmt.Sprintf("%d of the 72 case-runs of the arm open had no alert", 3*cases)) {
			t.Errorf("%d cases with no alert: %v:\n%s", cases, err, text)
		}
	}
}

func each(rows []eval.Result, f func(*eval.Result)) {
	for i := range rows {
		f(&rows[i])
	}
}
