// SPDX-License-Identifier: Apache-2.0

package core

import (
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
)

func TestWhatIsShownOfAText(t *testing.T) {
	for name, c := range map[string]struct{ text, shown, note string }{
		"short":         {"a\nb\n", "a\nb", ""},
		"none":          {"", "", ""},
		"many lines":    {strings.Repeat("a\n", 41), strings.TrimSuffix(strings.Repeat("a\n", 40), "\n"), "Only the first 40 of 41 lines are shown."},
		"a long line":   {strings.Repeat("é", 3000), strings.Repeat("é", 2048), "Only the beginning is shown: 4096 of 6000 bytes."},
		"cut in a rune": {"a" + strings.Repeat("é", 3000), "a" + strings.Repeat("é", 2047), "Only the beginning is shown: 4095 of 6001 bytes."},
		"no text":       {"a\xff", "a\ufffd", ""},
	} {
		shown, note := bounded(c.text)
		if shown != c.shown || note != c.note || !utf8.ValidString(shown) {
			t.Errorf("%s: %d bytes and %q; want %d and %q", name, len(shown), note, len(c.shown), c.note)
		}
	}
}

func TestHowACallCameBack(t *testing.T) {
	for name, c := range map[string]struct {
		r    harnesses.ToolResult
		want string
	}{
		"one line":      {harnesses.ToolResult{Result: "r1", Status: tools.OK, Body: "[r1]\na"}, "1 line came back."},
		"no status":     {harnesses.ToolResult{Result: "r1", Body: "[r1]\na\nb\n"}, "2 lines came back."},
		"a part":        {harnesses.ToolResult{Body: "a\nb", Cut: true}, "2 lines of a longer answer came back."},
		"nothing":       {harnesses.ToolResult{Body: tools.Nothing + "\nThe range is short."}, "Nothing matched."},
		"no body":       {harnesses.ToolResult{Result: "r1"}, "There is no record of what came back."},
		"its own tool":  {harnesses.ToolResult{Tool: "own", Seen: "what the model saw"}, "What came back is not shown here: the agent read it with a tool of its own."},
		"refused":       {harnesses.ToolResult{Status: tools.Refused, Body: "a"}, "The call was refused."},
		"too late":      {harnesses.ToolResult{Status: tools.Timeout, Body: "a"}, "No answer came in time."},
		"not there":     {harnesses.ToolResult{Status: tools.Unavailable, Body: "a"}, "It could not be read."},
		"it went wrong": {harnesses.ToolResult{Status: tools.Failed}, "It could not be read."},
	} {
		s := step{Going: true}
		if s.reads(&c.r, false); s.Came != c.want || s.Going || s.Back != "" {
			t.Errorf("%s: %+v; want %q and nothing of the text", name, s, c.want)
		}
	}
}

func TestTheResultsThatAnAnswerNames(t *testing.T) {
	r1, r2 := &step{Ref: "r1"}, &step{Ref: "r2"}
	out, named, none := paragraphs("\n\nA [r2] and [r1][r2].\r\nB\r\n\r\n [r9], [x1] and [r9]\n\n\n", map[string]*step{"r1": r1, "r2": r2})
	want := [][]piece{{{Text: "A "}, {Ref: "r2"}, {Text: " and "}, {Ref: "r1"}, {}, {Ref: "r2"}, {Text: ".\nB"}}, {{Text: "[r9], [x1] and [r9]"}}}
	if !slices.EqualFunc(out, want, slices.Equal[[]piece]) {
		t.Errorf("the paragraphs are %q", out)
	}
	if !slices.Equal(named, []*step{r2, r1}) || !slices.Equal(none, []string{"r9"}) {
		t.Errorf("it names %v, and %q that the run has not", named, none)
	}
}

func TestTheLastStepThatABrowserHas(t *testing.T) {
	for _, c := range []struct {
		header, query string
		want          int64
	}{{"", "", 0}, {"", "7", 7}, {"9", "7", 9}, {"-1", "", 0}, {"x", "7", 0}, {"99999999999999999999", "", 0}} {
		q, _ := nethttp.NewRequest("GET", "/ui/ask/run-0001/steps?after="+c.query, nil)
		if c.header != "" {
			q.Header.Set("Last-Event-ID", c.header)
		}
		if got := seen(q); got != c.want {
			t.Errorf("Last-Event-ID %q, after %q = %d, want %d", c.header, c.query, got, c.want)
		}
	}
}

// The id of a run says nothing of who asked, and another person, question or form has another one.
func TestTheRunOfAForm(t *testing.T) {
	is := runOf("ONCE", "acme", "alice", "why?")
	if !runID.MatchString(is) || is != runOf("ONCE", "acme", "alice", "why?") {
		t.Errorf("the run is %q", is)
	}
	for _, other := range [][]string{{"TWICE", "acme", "alice", "why?"}, {"ONCE", "globex", "alice", "why?"}, {"ONCE", "acme", "bob", "why?"}, {"ONCE", "acme", "alice", "how?"}, {"ONCEa", "cme", "alice", "why?"}} {
		if runOf(other...) == is {
			t.Errorf("%q has the run of another form", other)
		}
	}
}

// timed is a writer that keeps the deadline of its writes.
type timed struct {
	*httptest.ResponseRecorder
	till time.Time
}

func (w *timed) SetWriteDeadline(at time.Time) error { w.till = at; return nil }

// HTTP/2 ends a stream at the deadline of its writes, also one that waits for its next beat.
func TestTheDeadlineOfAStreamIsBehindItsNextBeat(t *testing.T) {
	w := &timed{ResponseRecorder: httptest.NewRecorder()}
	send := sends(w)
	if !send(": a\n\n") || w.Body.String() != ": a\n\n" || !w.Flushed {
		t.Fatalf("the writer has %q", w.Body.String())
	}
	if left := time.Until(w.till); left < beat+patient {
		t.Errorf("the stream ends %s after a write, and the next beat comes after %s", left, beat)
	}
}

func TestSeats(t *testing.T) {
	var s seats
	var leave []func()
	for range perPerson {
		leave = append(leave, s.take("alice"))
	}
	if s.take("alice") != nil {
		t.Error("one person has more places than perPerson")
	}
	for i := perPerson; i < perProcess; i++ {
		if s.take(strings.Repeat("b", i)) == nil {
			t.Fatalf("no place is free after %d", i)
		}
	}
	if s.take("carol") != nil {
		t.Error("the process has more places than perProcess")
	}
	for _, f := range leave {
		f()
	}
	if s.by["alice"] != 0 || s.take("carol") == nil {
		t.Error("a place that was given back is not free")
	}
}

// However many ask at once, one person gets four places and the process 256, and all of them come back.
func TestSeatsAtOnce(t *testing.T) {
	var s seats
	for people, want := range map[int]int{1: perPerson, 100: perProcess} {
		var mu sync.Mutex
		var leave []func()
		got := map[string]int{}
		var all sync.WaitGroup
		for i := range 800 {
			who := strconv.Itoa(i % people)
			all.Go(func() {
				if back := s.take(who); back != nil {
					mu.Lock()
					defer mu.Unlock()
					got[who]++
					leave = append(leave, back)
				}
			})
		}
		all.Wait()
		for who, n := range got {
			if n > perPerson {
				t.Errorf("one of %d people has %d places: %s", people, n, who)
			}
		}
		if len(leave) != want {
			t.Errorf("%d people have %d places, want %d", people, len(leave), want)
		}
		for _, back := range leave {
			all.Go(back)
		}
		all.Wait()
		if s.all != 0 || len(s.by) != 0 {
			t.Errorf("%d places and %d people are left", s.all, len(s.by))
		}
	}
}
