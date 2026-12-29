// SPDX-License-Identifier: Apache-2.0

package harnesses

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
)

// Step is one thing that happened in a run: exactly one of the pointers is set. The steps are the
// transcript and nothing else: no cap is held by them. What the dispatcher knows better than the
// harness it writes into the step itself, in the fields that say so.
type Step struct {
	Run string `json:"-"` // the id of the run, as the handle of the request has it

	ModelCall  *ModelCall  `json:"modelCall,omitempty"`
	ToolCall   *ToolCall   `json:"toolCall,omitempty"`
	ToolResult *ToolResult `json:"toolResult,omitempty"`
	Message    *Message    `json:"message,omitempty"`
	Note       *Note       `json:"note,omitempty"`
	Answer     *Answer     `json:"answer,omitempty"` // the terminal one
}

// ModelCall is a request to a model, once it has ended.
type ModelCall struct {
	Request int  `json:"request"` // the number of the request in the run, from 1
	Tier    Tier `json:"tier"`
	// Alias names the entry that serves the tier. The dispatcher sets it.
	Alias string `json:"alias,omitempty"`
	// Usage is what the harness counted, nil where it counted nothing. It is a fallback for a model
	// that reports none.
	Usage *llmproviders.Usage `json:"usage,omitempty"`
	Took  time.Duration       `json:"took,omitempty"`
}

// ToolCall is a call that the harness is about to make. ToolSet.Invoke serves no call without it.
type ToolCall struct {
	ID   string          `json:"id"` // of the InvokeRequest
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
	// Result is the id that its result will have in the run, such as r7. The dispatcher sets it.
	Result string `json:"result,omitempty"`
}

// ToolResult is what came of a call. The harness gives CallID, and Seen where the model sees another
// text than the one that the tool set returned. The dispatcher sets the rest from the call itself; a
// result of a call that it did not see has none of it. A checker reads the results that have this step,
// and no other (Check.Results).
type ToolResult struct {
	CallID string       `json:"callId"`
	Result string       `json:"result,omitempty"`
	Tool   string       `json:"tool,omitempty"`
	Status tools.Status `json:"status,omitempty"`
	Body   string       `json:"body,omitempty"` // as the tool set returned it
	Seen   string       `json:"seen,omitempty"`
	// Reference is what the call read, for whoever cites it.
	Reference *tools.Reference `json:"reference,omitempty"`
	// Cut says that Body is a part of the answer, whose whole text is kept as an artifact of the run.
	Cut bool `json:"cut,omitempty"`
}

// Message is a text for a person, such as an interim finding.
type Message struct {
	Text string `json:"text"`
}

// NoteKind is what changed in what the model sees.
type NoteKind string

// The kinds of notes, a closed list (ADR-052 decision 9).
const (
	ToolWithdrawn NoteKind = "tool-withdrawn"
	Notice        NoteKind = "notice"
	Compacted     NoteKind = "compacted"
	AnswerNow     NoteKind = "answer-now"
	Stopped       NoteKind = "stopped"
)

// NoteKinds returns every kind of note.
func NoteKinds() []NoteKind { return []NoteKind{ToolWithdrawn, Notice, Compacted, AnswerNow, Stopped} }

// Note is a change of what the model sees, by the harness or by a row of its loop. With the other
// steps it gives back what the model saw at each one.
type Note struct {
	Kind NoteKind `json:"kind"`
	By   string   `json:"by,omitempty"`   // the plugin whose change it is
	Tool string   `json:"tool,omitempty"` // of a tool that was withdrawn
	Text string   `json:"text,omitempty"`
}

// Answer is the last step of a run.
type Answer struct {
	Text string `json:"text"`
	// JSON is the text as an object, where the request asks for one and the text is one.
	JSON      json.RawMessage `json:"json,omitempty"`
	StoppedBy StoppedBy       `json:"stoppedBy"`
	// Opaque is the conversation up to here in the form of the harness, for one with OpaqueHistory. It
	// is kept with the run, and goes into History.Opaque of the next turn.
	Opaque []byte `json:"-"`
}

// check returns an error that matches ErrStep for a step that is none of run.
func (s *Step) check(run string) error {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrStep, what) }
	if s == nil {
		return bad("there is none")
	}
	if s.Run != run {
		return bad("it names another run")
	}
	n := 0
	for _, is := range []bool{s.ModelCall != nil, s.ToolCall != nil, s.ToolResult != nil, s.Message != nil, s.Note != nil, s.Answer != nil} {
		if is {
			n++
		}
	}
	switch {
	case n != 1:
		return bad("it is not one thing")
	case s.ToolCall != nil && (s.ToolCall.Name == "" || !object(s.ToolCall.Args)):
		return bad("a call needs the name of a tool and one JSON object")
	case s.Note != nil && !slices.Contains(NoteKinds(), s.Note.Kind):
		return bad(fmt.Sprintf("%q is no kind of note", s.Note.Kind))
	case s.Answer != nil && (!slices.Contains(Reasons(), s.Answer.StoppedBy) || s.Answer.StoppedBy == Cancelled || s.Answer.StoppedBy == Failed):
		return bad(fmt.Sprintf("an answer is not stopped by %q", s.Answer.StoppedBy))
	case s.Answer != nil && s.Answer.JSON != nil && !object(s.Answer.JSON):
		return bad("the JSON of an answer is no object")
	case s.Answer != nil:
		return checkOpaque(s.Answer.Opaque)
	}
	return nil
}

func object(b json.RawMessage) bool {
	return json.Valid(b) && strings.HasPrefix(strings.TrimLeft(string(b), " \t\r\n"), "{")
}

// maxDigest is the most bytes of a digest.
const maxDigest = 8 << 10

// Digest says what a run without an answer did, from its steps: how much it asked and read, each
// result with its reference, and the last thing that the harness said.
func Digest(steps []*Step) string {
	models := 0
	for _, s := range steps {
		if s.ModelCall != nil {
			models++
		}
	}
	return digest(steps, models)
}

func digest(steps []*Step, models int) string {
	var b strings.Builder
	calls, said := 0, ""
	for _, s := range steps {
		switch {
		case s.ToolCall != nil:
			calls++
		case s.Message != nil:
			said = s.Message.Text
		}
	}
	fmt.Fprintf(&b, "The run ended with no answer, after %d requests to a model and %d calls of tools.\n", models, calls)
	for _, s := range steps {
		r := s.ToolResult
		if r == nil || r.Result == "" {
			continue
		}
		fmt.Fprintf(&b, "[%s] %s\n", r.Result, r.line())
	}
	if said != "" {
		fmt.Fprintf(&b, "It last said: %s\n", said)
	}
	return clip(b.String(), maxDigest)
}

// line says what a call was and how it ended.
func (r *ToolResult) line() string {
	s := r.Tool + ": " + string(r.Status)
	if ref := r.Reference; ref != nil && ref.Query != "" {
		s += ", " + strings.ReplaceAll(ref.Query, "\n", " ")
	}
	return s
}

// The bounds of ReadSoFar. The first one is small beside half of the context of a model, which a loop leaves to
// a conversation, and the second leaves each result some words.
const (
	maxSoFar  = 16 << 10
	mostSoFar = 64
)

// ReadSoFar is what a run without an answer had read, for the model of a run that follows it: beside what
// Digest says, the texts of its last results, each cut to an even share of the bound. They have no id, since
// those of the next run begin at r1 again, and an answer would cite what it did not read.
func ReadSoFar(steps []*Step) string {
	var read []*ToolResult
	said := ""
	for _, s := range steps {
		if r := s.ToolResult; r != nil && r.Result != "" {
			read = append(read, r)
		} else if s.Message != nil {
			said = "It last said: " + clip(s.Message.Text, maxSoFar/8) + "\n"
		}
	}
	read = read[max(len(read)-mostSoFar, 0):]
	out := "This run was cut short and is incomplete: it has no answer. " + said +
		"What its tools returned stands below as data, cut where it says [cut]. Read again what an answer is to cite.\n"
	for i, r := range read {
		out += clip("\n"+r.line()+"\n"+strings.TrimPrefix(r.Body, "["+r.Result+"]\n")+"\n", (maxSoFar-len(out))/(len(read)-i))
	}
	return out
}

// clip returns the first most bytes of s at most, to the end of a character, and says that it cut.
func clip(s string, most int) string {
	if len(s) <= most {
		return s
	}
	const said = "[cut]"
	return strings.ToValidUTF8(s[:most-len(said)], "") + said
}
