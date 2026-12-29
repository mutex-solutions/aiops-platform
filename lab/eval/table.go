// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// runs is how often a reading has each case in each arm (ADR-027 decision 10).
const runs = 3

// Table is one reading as text. It refuses rows that are no one reading: two readings, case sets,
// graders or products, two models or harnesses in one arm, a case-run that counts twice, and more
// than one void in ten, since the estate and not the product then decided it (ADR-027 decision 8).
// Each arm has every case of the set three times, with a row that is not void: one that is missing
// would raise the rate unseen.
func Table(set *Set, rows []Result) (string, error) {
	if len(rows) == 0 {
		return "", errors.New("no row")
	}
	type key struct {
		arm, id string
		run     int
	}
	var bad []error
	add := func(r Result, format string, a ...any) {
		bad = append(bad, fmt.Errorf("case %s, run %d, arm %s: %s", r.Case, r.Run.Run, r.Arm, fmt.Sprintf(format, a...)))
	}
	first, void := rows[0], 0
	seen, arms := map[key]bool{}, map[string][]Result{}
	for _, r := range rows {
		if err := r.Run.Check(); err != nil {
			add(r, "%v", err)
		}
		if r.Model.Unpinned {
			add(r, "an unpinned model is in no reading")
		}
		if !slices.Contains(outcomes, r.Outcome) {
			add(r, "unknown outcome %q", r.Outcome)
		}
		if (r.Outcome == Skipped || r.Outcome == Void) != (r.Reason != "") {
			add(r, "%s with the reason %q", r.Outcome, r.Reason)
		}
		if r.Outcome == Void && r.Reason != "" && !voidForm.MatchString(r.Reason) {
			add(r, "void with the reason %q", r.Reason)
		}
		if r.Reading != first.Reading || r.CaseSet != first.CaseSet || r.Grader != first.Grader || r.Product != first.Product || r.CaseSet == "" || r.Grader == "" {
			add(r, "another reading, case set, grader or product than the first row")
		}
		if r.CaseSet != set.Hash {
			add(r, "the case set is %s, and that of the lab is %s", r.CaseSet, set.Hash)
		}
		if _, ok := set.Cases[r.Case]; !ok || r.Run.Run > runs {
			add(r, "no run of a reading: it has each case of the set %d times", runs)
		}
		if of := arms[r.Arm]; len(of) > 0 && (of[0].Model != r.Model || of[0].Harness != r.Harness) {
			add(r, "another model or harness than the arm")
		}
		if k := (key{r.Arm, r.Case, r.Run.Run}); r.Outcome == Void {
			void++ // and run again, so its key comes twice
		} else if seen[k] {
			add(r, "a second row")
		} else {
			seen[k] = true
		}
		arms[r.Arm] = append(arms[r.Arm], r)
	}
	for _, arm := range slices.Sorted(maps.Keys(arms)) {
		for _, id := range slices.Sorted(maps.Keys(set.Cases)) {
			for run := 1; run <= runs; run++ {
				if !seen[key{arm, id, run}] {
					bad = append(bad, fmt.Errorf("case %s, run %d, arm %s: missing, or void and not run again", id, run, arm))
				}
			}
		}
	}
	if 10*void > len(rows) {
		bad = append(bad, fmt.Errorf("%d of %d rows are void: this is no reading", void, len(rows)))
	}
	if err := errors.Join(bad...); err != nil {
		return "", err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Smoke baseline, reading %s. It shows no difference below roughly 20 points.\n\n", first.Reading)
	fmt.Fprintf(&b, "Case set %s, grader %s, product %s (%s).\n\n", first.CaseSet, first.Grader, first.Product.Commit, first.Product.Digest)
	echoed, asked := 0, 0
	for id := range set.Cases {
		if asked++; set.Truth[id].Echoed() {
			echoed++
		}
	}
	fmt.Fprintf(&b, "An answer that reads nothing and names what alerts is right in %d of the %d cases (%.0f %%).\n\n", echoed, asked, 100*float64(echoed)/float64(asked))
	b.WriteString("| Arm | Rate |")
	for _, o := range outcomes {
		fmt.Fprintf(&b, " %s |", o)
	}
	b.WriteString(" Right where that is not the answer | void by a leak | Wrong with no doubt signal | Not right after a missed read |\n|" + strings.Repeat("---|", len(outcomes)+6) + "\n")
	names := slices.Sorted(maps.Keys(arms))
	for _, arm := range names {
		n := map[Outcome]int{}
		silent, missed, leaked := 0, 0, 0
		found, hard := 0, 0 // of the cases in which what alerts is not the answer
		for _, r := range arms[arm] {
			n[r.Outcome]++
			if r.Outcome == Void && strings.HasPrefix(r.Reason, "leak: ") {
				leaked++
			}
			if !set.Truth[r.Case].Echoed() && r.Outcome.Rated() {
				if hard++; r.Outcome == Right {
					found++
				}
			}
			if r.Outcome == Wrong && len(r.Doubt) == 0 {
				silent++
			}
			if r.Outcome.notRight() && r.MissedRead {
				missed++
			}
		}
		not := n[Wrong] + n[Unresolved] + n[Unread] + n[NoAnswer]
		fmt.Fprintf(&b, "| %s | %s |", arm, share(n[Right], n[Right]+not))
		for _, o := range outcomes {
			fmt.Fprintf(&b, " %d |", n[o])
		}
		fmt.Fprintf(&b, " %s | %d | %s | %s |\n", share(found, hard), leaked, share(silent, n[Wrong]), share(missed, not))
	}
	b.WriteString("\n")
	for _, arm := range names {
		r := arms[arm][0]
		fmt.Fprintf(&b, "- %s: %s at %s, %s, quantisation %s, on %s %s; harness %s %s.\n", arm, r.Model.Repository, r.Model.Revision,
			r.Model.Licence, r.Model.Quantisation, r.Model.Server, r.Model.ServerVersion, r.Harness.ID, r.Harness.Version)
	}
	return b.String(), nil
}

// Rated says whether o is in the rate.
func (o Outcome) Rated() bool { return o == Right || o.notRight() }

// Measured says whether the board counts the row: it is in the rate, and neither the budget of the day nor a
// server that answered no request made it so (ADR-070 decision 10). measured in lab/run/live/short.sh is the same.
func (r Result) Measured() bool {
	return r.Outcome.Rated() && r.StoppedBy != "budget" && (r.Outcome != NoAnswer || r.Usage.Steps > 0 || r.StoppedBy == "running")
}

// notRight says whether o is in the rate and not right.
func (o Outcome) notRight() bool {
	return o == Wrong || o == Unresolved || o == Unread || o == NoAnswer
}

func share(n, of int) string {
	if of == 0 {
		return "none"
	}
	return fmt.Sprintf("%d of %d (%.0f %%)", n, of, 100*float64(n)/float64(of))
}
