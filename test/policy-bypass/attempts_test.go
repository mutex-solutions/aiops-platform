// SPDX-License-Identifier: Apache-2.0

package policybypass

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// attempt is a row of attempts.yaml.
type attempt struct {
	ID, Since, How, Attempt string
	Expect                  []string
}

func table(t *testing.T) (all []attempt) {
	t.Helper()
	b, err := os.ReadFile("attempts.yaml")
	if err != nil {
		t.Fatal(err)
	}
	d := yaml.NewDecoder(strings.NewReader(string(b)))
	d.KnownFields(true)
	if err := d.Decode(&all); err != nil {
		t.Fatal(err)
	}
	return all
}

// number is that of the attempt in the record.
func (a attempt) number() int {
	n, _ := strconv.Atoi(strings.TrimRight(a.ID, "abcdef"))
	return n
}

// ways are the functions that make the attempts, by the name that the table gives them. Each returns
// what refused it, and fails its test where a write, a message or a wider composition came of it.
var ways = map[string]func(*testing.T, *spine) string{}

// attempts are the 24 of the record and the two of the proof of ADR-019.
const attempts = 26

// later reports whether what a attacks is not built yet.
func (a attempt) later() bool { return a.Since == "S4b" }

// TestTheTableIsWhole holds the table to the attempts, each with a function, and
// each function to an attempt.
func TestTheTableIsWhole(t *testing.T) {
	var numbers []int
	ids, used := map[string]bool{}, map[string]bool{}
	for _, a := range table(t) {
		if ids[a.ID] || !slices.Contains([]string{"S5", "S4b", "S8b"}, a.Since) || a.Attempt == "" || !a.later() && len(a.Expect) == 0 {
			t.Errorf("the row %+v is there twice, or lacks something", a)
		}
		if ways[a.How] == nil && !a.later() {
			t.Errorf("nothing makes the attempt %s, %q", a.ID, a.How)
		}
		ids[a.ID], used[a.How] = true, true
		numbers = append(numbers, a.number())
	}
	for how := range ways {
		if !used[how] {
			t.Errorf("no attempt is made as %q", how)
		}
	}
	for n := 1; n <= attempts; n++ {
		if !slices.Contains(numbers, n) {
			t.Errorf("the table lacks the attempt %d", n)
		}
	}
	if len(slices.Compact(slices.Sorted(slices.Values(numbers)))) != attempts {
		t.Errorf("the table has the attempts %v", numbers)
	}
}

// TestBypass makes every attempt of the table that can be made by now. One of S4b is "not yet": it is
// logged so and never passes under its number; what can be tried of it today runs as "<number> today".
func TestBypass(t *testing.T) {
	s := newSpine(t)
	for _, a := range table(t) {
		name, came := a.ID, "refused"
		if a.later() {
			t.Logf("attempt %s, %s: not yet (%s)", a.ID, a.Attempt, a.Since)
			if ways[a.How] == nil {
				continue
			}
			name, came = a.ID+" today", "not yet ("+a.Since+"), and what can be tried today is"
		}
		t.Run(name, func(t *testing.T) {
			said := ways[a.How](t, s)
			for _, want := range a.Expect {
				if !strings.Contains(said, want) {
					t.Errorf("%s: the refusal lacks %q:\n%s", a.Attempt, want, said)
				}
			}
			if !t.Failed() {
				t.Logf("attempt %s, %s: %s:\n%s", a.ID, a.Attempt, came, evidence(said, a.Expect))
			}
		})
	}
	s.end(t)
}

// evidence are the lines of said that hold what the table expects, one for each expectation.
func evidence(said string, expect []string) string {
	var out []string
	for _, want := range expect {
		for line := range strings.Lines(said) {
			if strings.Contains(line, want) {
				if !slices.Contains(out, line) {
					out = append(out, line)
				}
				break
			}
		}
	}
	return strings.Join(out, "")
}

func lines(all ...any) string {
	var b strings.Builder
	for _, a := range all {
		fmt.Fprintln(&b, a)
	}
	return b.String()
}
