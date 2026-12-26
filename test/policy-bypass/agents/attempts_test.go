// SPDX-License-Identifier: Apache-2.0

package agents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

func TestMain(m *testing.M) {
	code := m.Run()
	harness.Cleanup()
	os.Exit(code)
}

// attempt is a row of attempts.yaml.
type attempt struct {
	ID, How, Attempt string
	Expect           []string
}

func table(t *testing.T) []attempt {
	t.Helper()
	const file = "attempts.yaml"
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	v, err := boot.ParseConfig(file, b)
	if err != nil {
		t.Fatal(err)
	}
	if b, err = json.Marshal(v); err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	var in struct{ Attempts []attempt }
	if err := d.Decode(&in); err != nil {
		t.Fatal(err)
	}
	return in.Attempts
}

// ways are the functions that make the attempts, by the name that the table gives them. Each returns
// what refused it.
var ways = map[string]func(*testing.T, *world) string{}

// TestTheTableIsWhole holds the table to the eight attempts of the record, each with a function, and each
// function to an attempt.
func TestTheTableIsWhole(t *testing.T) {
	var numbers []string
	ids, used := map[string]bool{}, map[string]bool{}
	for _, a := range table(t) {
		if ids[a.ID] || a.Attempt == "" || len(a.Expect) == 0 {
			t.Errorf("the row %+v is there twice, or lacks something", a)
		}
		if ways[a.How] == nil {
			t.Errorf("nothing makes the attempt %s, %q", a.ID, a.How)
		}
		ids[a.ID], used[a.How] = true, true
		numbers = append(numbers, strings.TrimRight(a.ID, "abcd"))
	}
	for how := range ways {
		if !used[how] {
			t.Errorf("no attempt is made as %q", how)
		}
	}
	if got := slices.Compact(numbers); !slices.Equal(got, strings.Split("12345678", "")) {
		t.Errorf("the table has the attempts %q, want the eight of the record in their order", got)
	}
}

// TestBypass makes every attempt of the table.
func TestBypass(t *testing.T) {
	w := newWorld(t)
	for _, a := range table(t) {
		t.Run(a.ID, func(t *testing.T) {
			w.TB = t // a wait of the site that ends in vain is of this attempt
			said := ways[a.How](t, w)
			for _, want := range a.Expect {
				if !strings.Contains(said, want) {
					t.Errorf("%s: the refusal lacks %q:\n%s", a.Attempt, want, said)
				}
			}
			if !t.Failed() {
				t.Logf("attempt %s, %s: refused:\n%s", a.ID, a.Attempt, said)
			}
		})
	}
	w.TB = t
	w.p.Stopped()
}

func lines(all ...any) string {
	var b strings.Builder
	for _, a := range all {
		fmt.Fprintln(&b, a)
	}
	return b.String()
}
