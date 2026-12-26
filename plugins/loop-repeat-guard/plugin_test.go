// SPDX-License-Identifier: Apache-2.0

package looprepeatguard_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	looprepeatguard "github.com/mutex-solutions/aiops-platform/plugins/loop-repeat-guard"
	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func play(t *testing.T, loop string, steps []*harnesses.Step) *fake.Played {
	t.Helper()
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	if err := root.Context().Intercept(composition.Key, composition.RowInfo{ID: looprepeatguard.Row}).Plugin(looprepeatguard.Plugin, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := f.Play(t.Context(), fake.Script{Of: agentloop.Of{Loop: []byte(loop)}, Tools: []string{"look", "read"}, Steps: steps})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func notices(got *fake.Played) (out []string) {
	for _, n := range got.Notes(harnesses.Notice) {
		out = append(out, n.Text)
	}
	return out
}

// The same call is reminded at the third and withheld from the fifth on, in one answer as over many,
// whatever the order of its keys. What is new each time keeps the run going.
func TestTheSameCall(t *testing.T) {
	same := []string{`{"q":"up","n":1}`, `{"n":1,"q":"up"}`, `{ "q": "up", "n": 1 }`, `{"q":"up","n":1}`, `{"n":1,"q":"up"}`, `{"q":"up","n":1}`}
	var each, once [][]fake.Did
	var all []fake.Did
	for i, args := range same {
		d := fake.Did{Tool: "look", Args: args, Body: fmt.Sprint("body ", i)}
		each, all = append(each, []fake.Did{d, {Tool: "read", Args: fmt.Sprintf(`{"q":%d}`, i), Body: fmt.Sprint(i)}}), append(all, d)
	}
	once = [][]fake.Did{all}
	for name, turns := range map[string][][]fake.Did{"one answer after another": each, "one answer": once} {
		t.Run(name, func(t *testing.T) {
			got := play(t, "", fake.Turns(turns...))
			told := []string{"[repeat: tool look, times 3]"}
			if name == "one answer" {
				told = []string{"[repeat: tool look, times 6]"}
			}
			if !slices.Equal(notices(got), told) {
				t.Errorf("the notices are %q, want %q", notices(got), told)
			}
			var seen []string
			for _, c := range got.Last().Calls() {
				if c.Tool == "look" {
					_, text, _ := strings.Cut(c.Seen, "\n")
					seen = append(seen, text)
				}
			}
			if want := []string{"body 0", "body 1", "body 2", "body 3", "[withheld: tool look, times 5]", "[withheld: tool look, times 6]"}; !slices.Equal(seen, want) || got.Last().Directive != agentloop.Continue {
				t.Errorf("the model sees %q, want %q", seen, want)
			}
		})
	}
}

func TestFourStepsWithNothingNew(t *testing.T) {
	did := func(n int, body string) []fake.Did {
		return []fake.Did{{Tool: "look", Args: fmt.Sprintf(`{"q":%d}`, n), Body: body}}
	}
	for name, c := range map[string]struct {
		loop  string
		turns [][]fake.Did
		plans int // until the answer, 0 for a run that goes on
	}{
		"four":                  {"", [][]fake.Did{did(1, "a"), did(2, "a"), did(3, "a"), did(4, "a"), did(5, "a"), did(6, "a")}, 6},
		"something new between": {"", [][]fake.Did{did(1, "a"), did(2, "a"), did(3, "a"), did(4, "a"), did(5, "b"), did(6, "a"), did(7, "b")}, 0},
		"as the pillar has it":  {`{"loop-repeat-guard": {"idleSteps": 1}}`, [][]fake.Did{did(1, "a"), did(2, "a"), did(3, "a")}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			got := play(t, c.loop, fake.Turns(c.turns...))
			last := got.Last()
			if ends := last.Directive == agentloop.AnswerNow; ends != (c.plans > 0) || ends && (last.Why != harnesses.NoProgress || len(got.Plans) != c.plans) {
				t.Errorf("after %d requests the directive is %s, %s; want an end after %d", len(got.Plans), last.Directive, last.Why, c.plans)
			}
		})
	}
	// Calls that the loop refuses bring nothing new either.
	var steps []*harnesses.Step
	for i := range 4 {
		steps = append(append(steps, fake.Turns(nil)...), &harnesses.Step{Note: &harnesses.Note{Kind: harnesses.Notice, By: "x", Tool: "look", Text: fmt.Sprint("fault ", i)}})
	}
	if last := play(t, "", steps).Last(); last.Directive != agentloop.AnswerNow {
		t.Errorf("after four answers with refused calls alone the directive is %s, want answer-now", last.Directive)
	}
}

// Two calls that repeat at once have a notice each, one for a request, and none has two.
func TestOneNoticeForEachCall(t *testing.T) {
	var turns [][]fake.Did
	for i := range 6 {
		turns = append(turns, []fake.Did{{Tool: "look", Body: fmt.Sprint("l", i)}, {Tool: "read", Body: fmt.Sprint("r", i)}})
	}
	if got, want := notices(play(t, `{"notices": {"repeat": "{tool}"}}`, fake.Turns(turns...))), []string{"look", "read"}; !slices.Equal(got, want) {
		t.Errorf("the notices are %q, want %q", got, want)
	}
}
