// SPDX-License-Identifier: Apache-2.0

// Package accept is the gate of the release over a reading, leg E (ADR-027 decision 9; 00-decisions.md
// section 7.1). It is a pure function of the case set and the rows of the grader, as the grader is one of
// a record, and sets no floor of accuracy: that is the owner's to choose after the first reading.
package accept

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
)

// Default is the name of the arm on the default model binding.
const Default = "default"

const legA = "leg-a"

// least is how many cases of each target a reading of the release has.
var least = []struct {
	target string
	n      int
}{{"workload", 12}, {"host", 8}, {"none", 4}}

// ErrNot reports a reading that leg E does not accept. The text that comes with it says why.
var ErrNot = errors.New("leg E does not accept the reading")

// LegE says of each condition whether the reading meets it, and returns ErrNot when it misses one. Rows
// that are no reading are the error of eval.Table.
func LegE(set *eval.Set, rows []eval.Result) (string, error) {
	if _, err := eval.Table(set, rows); err != nil {
		return "", err
	}
	var b strings.Builder
	met := true
	say := func(what string, against []string) {
		word := "met"
		if len(against) > 0 {
			met, word = false, "NOT MET"
		}
		fmt.Fprintf(&b, "- %s: %s\n", word, what)
		for _, a := range against {
			fmt.Fprintf(&b, "  - %s\n", a)
		}
	}
	fmt.Fprintf(&b, "Leg E, reading %s.\n\n", rows[0].Reading)

	var few []string
	for _, t := range least {
		n := 0
		for _, c := range set.Cases {
			if c.Target == t.target {
				n++
			}
		}
		if n < t.n {
			few = append(few, fmt.Sprintf("%d cases of the target %s, and %d are asked for", n, t.target, t.n))
		}
	}
	say("the case set has at least 12 cases of a workload, 8 of a host and 4 with no fault", few)

	arms := map[string]eval.Run{}
	for _, r := range rows {
		arms[r.Arm] = r.Run
	}
	say("a baseline of two arms is recorded, one on the default binding and one on the weights of another publisher with no way out", append(twoArms(arms, rows), quiet(rows)...))

	var ended, demo []string
	right := 0
	for _, r := range rows {
		if r.Outcome == eval.Void { // it ran again, or the table would have refused the rows
			continue
		}
		at := fmt.Sprintf("%s, run %d, arm %s", r.Case, r.Run.Run, r.Arm)
		if why := unfinished(r); why != "" {
			ended = append(ended, at+": "+why)
		}
		if r.Arm == Default && slices.Contains(set.Cases[r.Case].Tags, legA) {
			if r.Outcome == eval.Right {
				right++
			} else {
				demo = append(demo, at+": "+string(r.Outcome))
			}
		}
	}
	say("every case-run ends without an error of the harness and inside its caps", ended)
	if right+len(demo) == 0 {
		demo = []string{"no case has the tag " + legA + ", or the arm " + Default + " has no run of it"}
	}
	say(fmt.Sprintf("the case of leg A is right in 3 of 3 on the default binding (%d)", right), demo)
	if !met {
		return b.String(), ErrNot
	}
	return b.String(), nil
}

// twoArms is what is wrong with the arms of the reading.
func twoArms(arms map[string]eval.Run, rows []eval.Result) (out []string) {
	first, ok := arms[Default]
	if !ok {
		out = append(out, "no arm is called "+Default)
	}
	if len(arms) != 2 {
		return append(out, fmt.Sprintf("the reading has %d arms", len(arms)))
	}
	for name, other := range arms {
		if name == Default {
			continue
		}
		if publisher(first) == publisher(other) {
			out = append(out, "both arms are weights of "+publisher(other))
		}
		if slices.ContainsFunc(rows, func(r eval.Result) bool { return r.Arm == name && !r.NoEgress }) {
			out = append(out, "nobody showed that the arm "+name+" reached no public address")
		}
	}
	return out
}

// quiet names the arms in which more than one case-run in ten had no alert, the bound that a reading has for
// its voids (ADR-027 decisions 8 and 36): the rate of such an arm is of the few cases that are left.
func quiet(rows []eval.Result) (out []string) {
	silent, all := map[string]int{}, map[string]int{}
	for _, r := range rows {
		if r.Outcome == eval.Void {
			continue
		}
		if all[r.Arm]++; r.Outcome == eval.NoAlert {
			silent[r.Arm]++
		}
	}
	for _, arm := range slices.Sorted(maps.Keys(all)) {
		if 10*silent[arm] > all[arm] {
			out = append(out, fmt.Sprintf("%d of the %d case-runs of the arm %s had no alert", silent[arm], all[arm], arm))
		}
	}
	return out
}

func publisher(r eval.Run) string {
	who, _, _ := strings.Cut(r.Model.Repository, "/")
	return strings.ToLower(who)
}

// unfinished says why a case-run did not end as leg E asks, "" where it did. A run with no alert of its rule
// has no investigation of its own, and its column in the table shows it: those of its other incidents count. The words are those of
// harnesses.StoppedBy: done, and repeat where the harness saw that it went round in circles.
func unfinished(r eval.Result) string {
	switch r.Outcome {
	case eval.Skipped:
		return "skipped, " + r.Reason
	case eval.NoAlert:
	case eval.NoAnswer:
		return "no answer, stopped by " + fmt.Sprintf("%q", r.StoppedBy)
	default:
		if !whole(r.StoppedBy) {
			return "stopped by " + fmt.Sprintf("%q", r.StoppedBy)
		}
	}
	for _, o := range r.Others {
		if !whole(o) {
			return "the investigation of another incident was stopped by " + fmt.Sprintf("%q", o)
		}
	}
	return ""
}

func whole(stoppedBy string) bool { return stoppedBy == "done" || stoppedBy == "repeat" }
