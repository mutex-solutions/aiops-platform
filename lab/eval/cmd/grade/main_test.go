// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/lab/eval/accept"
)

var update = flag.Bool("update", false, "rewrite golden files")

const lab = "../../testdata/lab"

// The three commands over a set of three cases, from the records of a runner to the reading. The
// golden rows hold the version of the grader: where an outcome in them moves, GraderVersion moves
// with it (ADR-027 decision 8).
func TestFromRecordsToAReading(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var out bytes.Buffer
	do := func(in string, args ...string) string {
		out.Reset()
		if err := run(args, strings.NewReader(in), &out); err != nil {
			t.Fatalf("grade %q: %v", args, err)
		}
		return out.String()
	}
	if got := do("", "lint", lab); !strings.HasPrefix(got, "3 cases, case set ") {
		t.Errorf("lint: %s", got)
	}
	rows := do(read("records.jsonl"), "run", lab)
	table := do(rows, "table", lab)
	if *update {
		for name, text := range map[string]string{"results.golden.jsonl": rows, "table.golden.md": table} {
			if err := os.WriteFile("testdata/"+name, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if want := read("results.golden.jsonl"); rows != want {
		t.Errorf("the rows are\n%swant\n%s", rows, want)
	}
	if want := read("table.golden.md"); table != want {
		t.Errorf("the table is\n%swant\n%s", table, want)
	}
	// Three cases are no reading of a release, and the refusal comes with its reasons.
	out.Reset()
	if err := run([]string{"accept", lab}, strings.NewReader(rows), &out); !errors.Is(err, accept.ErrNot) || !strings.Contains(out.String(), "- NOT MET: the case set has at least") {
		t.Errorf("accept: %v, and it wrote %s", err, out.String())
	}
}

func TestGradeWritesNothingAfterAnError(t *testing.T) {
	b, err := os.ReadFile("testdata/records.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		in   string
		args []string
		want string
	}{
		"no command":           {"", nil, "usage"},
		"another command":      {"", []string{"score", lab}, "usage"},
		"a lab with no case":   {"", []string{"lint", t.TempDir()}, "holds no case"},
		"a record of no case":  {string(b) + strings.Replace(strings.SplitN(string(b), "\n", 2)[0], "checkout-bad-image", "web-gone", 1), []string{"run", lab}, `no case "web-gone"`},
		"a record cut off":     {string(b)[:200], []string{"run", lab}, "line 1"},
		"rows that are no one": {"", []string{"table", lab}, "no row"},
	} {
		var out bytes.Buffer
		if err := run(tc.args, strings.NewReader(tc.in), &out); err == nil || !strings.Contains(err.Error(), tc.want) || out.Len() > 0 {
			t.Errorf("%s: %v, and it wrote %q; want an error with %q", name, err, out.String(), tc.want)
		}
	}
}
