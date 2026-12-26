// SPDX-License-Identifier: Apache-2.0

// Package agentloop is the loop of the first-party harness as its rows see it (ADR-052;
// 05-c3-pillars.md section 5.4). Before each request to the model the loop asks the listeners of
// PreStep what the request will carry, and after each call of a tool those of ToolResult what the
// model sees of the result. A listener keeps nothing of a run: the Plan and the Outcome hold all that
// happened in it. It can only tighten, and the loop compares what it changed with what stood there.
//
// This file has what a listener gets and does, course.go what a loop does around it: the comparison,
// the notes and the state of a run, which the real loop and the scripted driver of the tests share.
package agentloop

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the agentLoop key, class `-`: the harness with the loop provides it, and owns both hooks.
var Key = kernel.NewKey[Loop]("agentLoop", 0)

// Loop is what Key serves. It has no method: a row that needs the key listens on its hooks.
type Loop interface{}

// The errors of a loop.
var (
	// ErrLoosened is in the error of a run one of whose listeners did more than tighten. The
	// *kernel.ListenerError around it names the row.
	ErrLoosened = errors.New("agentloop: a listener can only tighten")
	// ErrPillar is in the error of a run whose pillar says of the loop what nobody can read.
	ErrPillar = errors.New("agentloop: what the pillar says of the loop is not valid")
)

// The stages of PreStep, in their order: what one takes away is gone before the next one counts.
const (
	StageFailures   = "failures"
	StageRepeat     = "repeat"
	StageBudget     = "budget"
	StageCompaction = "compaction"
)

// Stages returns the stages of PreStep.
func Stages() []string { return []string{StageFailures, StageRepeat, StageBudget, StageCompaction} }

// The two hooks. A listener joins by OnPreStep and OnToolResult, which hand its function to the
// round: the loop then asks one listener after another, over every audience of the tenant in the order
// of the stages, and looks at the plan between two of them, which no dispatch of the kernel shows.
var (
	PreStep    = kernel.NewWaterfall[*Round[Plan], struct{}]("loop/pre-step", kernel.OwnedBy(Key), kernel.Stages(Stages()...))
	ToolResult = kernel.NewWaterfall[*Round[Outcome], struct{}]("loop/tool-result", kernel.OwnedBy(Key))
)

// OnPreStep registers fn as a listener of PreStep at stage. fn changes the plan that it gets. Its
// error fails the run, and so does a change that is no tightening.
func OnPreStep(c *kernel.Context, stage string, fn func(context.Context, *Plan) error) {
	join(PreStep, c, stage, slices.Index(Stages(), stage), fn)
}

// OnToolResult registers fn as a listener of ToolResult. It is asked for one result after another, in
// the order of the calls.
func OnToolResult(c *kernel.Context, fn func(context.Context, *Outcome) error) {
	join(ToolResult, c, kernel.DefaultStage, 0, fn)
}

// Of is the run that a hook hears of. What a listener writes here changes nothing.
type Of struct {
	Run, Pillar string
	Kind        harnesses.Kind
	// Loop is what the group of the pillar says of the loop: under "notices" the words of the notices,
	// and under the name of a row what the row overrides (Say, Settings).
	Loop    json.RawMessage
	Offered []string // the tools that the run began with
	Budget  harnesses.Budget
	Limits  llm.Limits // of the model that the next request goes to
}

// Say returns the words of the pillar for the notice name, with the facts, pairs of a name and a
// value, in the places that the words have for them, such as {tool}. For a notice that the pillar has
// no words for it returns the facts alone, "[budget: cap tool-calls, used 20, limit 25]": the words
// are content, and no code has them.
func (o *Of) Say(name string, facts ...string) string {
	var says struct {
		Notices map[string]string `json:"notices"`
	}
	_ = json.Unmarshal(o.Loop, &says) // which NewCourse has read
	var plain, places []string
	for i := 0; i+1 < len(facts); i += 2 {
		places = append(places, "{"+facts[i]+"}", facts[i+1])
		if facts[i+1] != "" {
			plain = append(plain, facts[i]+" "+facts[i+1])
		}
	}
	if words := says.Notices[name]; strings.TrimSpace(words) != "" {
		return strings.NewReplacer(places...).Replace(words)
	}
	if len(plain) == 0 {
		return "[" + name + "]"
	}
	return "[" + name + ": " + strings.Join(plain, ", ") + "]"
}

// Settings reads into cfg, the config of the row, what the pillar overrides of it. An error matches
// ErrPillar: a field that the row does not have is one.
func (o *Of) Settings(row string, cfg any) error {
	var all map[string]json.RawMessage
	if len(o.Loop) > 0 {
		if err := json.Unmarshal(o.Loop, &all); err != nil {
			return fmt.Errorf("%w: %w", ErrPillar, err)
		}
	}
	if all[row] == nil {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(all[row]))
	d.DisallowUnknownFields()
	if err := d.Decode(cfg); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrPillar, row, err)
	}
	return nil
}

// Spent is what a run has used, as the loop counts it: every call that the model asked for, also one
// that was refused, and the tokens of the model, or their estimate where it gave none.
type Spent struct {
	Steps, ToolCalls          int
	InputTokens, OutputTokens int64
}

// Plan is what the next request will carry. A listener takes tools away, shortens or pins results in
// the History, adds a notice and moves the Directive on, by the methods or by hand.
type Plan struct {
	Of
	Spent     Spent // read-only, like Of
	Tools     []string
	History   HistoryView
	Notices   []Notice // of the whole run; a listener adds one at a time
	Directive Directive
	// Why goes with a Directive that is not Continue: the reason of the answer (harnesses.StoppedBy).
	Why   harnesses.StoppedBy
	Tier  harnesses.Tier // in Tiers
	Tiers harnesses.TierRange
}

// HistoryView is what the run did, as the request shows it.
type HistoryView struct {
	// Bytes is the size of what stands before the steps in each request: the rules, the persona, the
	// tools, the turns before this one and the first message.
	Bytes int64
	// First is the first message, the answer keys among its blocks. No listener touches it, nor the
	// last two steps.
	First []harnesses.Block
	Steps []Past
}

// Past is one answer of the model, with the calls that it asked for.
type Past struct {
	Text  string
	Calls []Call
}

// Call is a call with what came of it. A listener may shorten Seen and set Pinned.
type Call struct {
	ID   string // of the InvokeRequest
	Tool string
	Args json.RawMessage // one JSON object, "{}" where the model wrote none
	// Refused says that the loop did not make the call: the name, arguments or call limit ruled
	// it out. Seen then says why, and no field below it is set.
	Refused bool
	Seen    string // what the model sees of the result
	Pinned  bool   // no listener shortens Seen any more

	Result    string // the id of the result, such as r7
	Status    tools.Status
	Reference *tools.Reference
	Bytes     int    // of the result as the tool set returned it
	Hash      string // of that text without its id
}

// Same reports whether both ask the same tool with the same arguments, in whatever order their keys
// are.
func (c *Call) Same(o *Call) bool { return c.Tool == o.Tool && canonical(c.Args) == canonical(o.Args) }

func canonical(args json.RawMessage) string {
	d := json.NewDecoder(bytes.NewReader(args))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return string(args)
	}
	if _, end := d.Token(); end != io.EOF {
		return string(args)
	}
	b, _ := json.Marshal(v) // which sorts the keys, and v came from JSON
	return string(b)
}

const longest = 200 // bytes of a query and of a line

// Short is what stands in the place of a result that is shortened: its id, by which an answer still cites
// it, the tool, how the call ended, what it read, how long it was and its first line.
func (c *Call) Short() string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s]\n%s: %s", c.Result, c.Tool, c.Status)
	if r := c.Reference; r != nil {
		for _, s := range []string{r.Operation, cut(r.Query), when(r.From, r.To), r.Link} {
			if s != "" {
				b.WriteString(", " + s)
			}
		}
	}
	_, text, _ := strings.Cut(c.Seen, "\n")
	fmt.Fprintf(&b, ", %d bytes: %s", c.Bytes, cut(text))
	return b.String()
}

// cut is the first line of s, up to longest bytes.
func cut(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > longest {
		s = strings.ToValidUTF8(s[:longest], "") + "..."
	}
	return s
}

func when(from, to time.Time) string {
	if from.IsZero() && to.IsZero() {
		return ""
	}
	return from.UTC().Format(time.RFC3339) + "/" + to.UTC().Format(time.RFC3339)
}

// Notice is a text for the model behind the steps that were there when it came. It stays there.
type Notice struct {
	By    string // the row that added it; the loop sets it
	About string // for the row itself, which finds its notices by it: Told
	Text  string
	After int // how many steps stood before it; the loop sets it
}

// Directive says how the loop goes on. It only moves forward.
type Directive int

// The directives.
const (
	Continue  Directive = iota
	AnswerNow           // the next request is the last one, with no tools
	Stop                // there is no other request, and the run ends with no answer
)

func (d Directive) String() string {
	return [...]string{"continue", "answer-now", "stop"}[min(max(d, 0), Stop)]
}

// Withdraw takes a tool away for the rest of the run.
func (p *Plan) Withdraw(tool string) {
	p.Tools = slices.DeleteFunc(slices.Clone(p.Tools), func(t string) bool { return t == tool })
}

// Tell adds a notice.
func (p *Plan) Tell(about, text string) {
	p.Notices = append(p.Notices, Notice{About: about, Text: text})
}

// Told reports whether the run has a notice about about.
func (p *Plan) Told(about string) bool {
	return slices.ContainsFunc(p.Notices, func(n Notice) bool { return n.About == about })
}

// Answer has the loop ask for the answer now, for the reason why. The notice that says so is the
// loop's.
func (p *Plan) Answer(why harnesses.StoppedBy) {
	if p.Directive < AnswerNow {
		p.Directive, p.Why = AnswerNow, why
	}
}

// Calls returns the calls that were made, the oldest first.
func (p *Plan) Calls() []*Call { return made(p.History.Steps) }

func made(steps []Past) (out []*Call) {
	for i := range steps {
		for j := range steps[i].Calls {
			if c := &steps[i].Calls[j]; !c.Refused {
				out = append(out, c)
			}
		}
	}
	return out
}

// Estimate is that of the tokens of the next request (ADR-012 decision 3).
func (p *Plan) Estimate() int64 {
	n := p.History.Bytes
	for _, s := range p.History.Steps {
		n += int64(len(s.Text))
		for _, c := range s.Calls {
			n += int64(2*len(c.ID) + len(c.Tool) + len(c.Args) + len(c.Seen))
		}
	}
	for _, x := range p.Notices {
		n += int64(len(x.Text))
	}
	return llm.Estimate(n)
}

// maxLast is the most tokens of a last answer (ADR-052 decision 12).
const maxLast = 8192

// LastTokens is the bound of the last answer: maxLast, or that of the model where it is lower.
func (o *Of) LastTokens() int64 { return min(maxLast, cmp.Or(max(o.Limits.OutputTokens, 0), maxLast)) }

// Usable returns the caps on the tokens of the run without the room that its last request needs, which
// a request past them would not find: in input the next request and one more of its size, and in
// output the bound of the last answer, or a quarter of a cap that is small.
func (p *Plan) Usable() (input, output int64) {
	return p.Budget.InputTokens - 2*p.Estimate(), p.Budget.OutputTokens - min(p.LastTokens(), p.Budget.OutputTokens/4)
}

// Outcome is a call that was made, with its result.
type Outcome struct {
	Of
	// Steps are those of the run, the last one that of the call, with the results that came before it.
	Steps []Past
	Call  Call
	// Stored is what is kept of the result, and no listener changes it. Seen is what the model sees: a
	// listener may give it another Body, whose first line stays the id of the result.
	Stored, Seen *tools.InvokeResult
}

// Replace has the model see text behind the id of the result.
func (o *Outcome) Replace(text string) {
	id, _ := split(o.Stored.Body)
	o.Seen.Body = id + text
}

// Earlier returns the calls that were made before this one, the oldest first.
func (o *Outcome) Earlier() []*Call {
	all := made(o.Steps)
	at := slices.IndexFunc(all, func(c *Call) bool { return c.ID == o.Call.ID })
	return all[:max(at, 0)]
}

// split cuts the first line of a result, "[r7]" with its end, from the rest. A text with no such line
// has none.
func split(body string) (id, text string) {
	if line, rest, ok := strings.Cut(body, "\n"); ok && strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
		return line + "\n", rest
	}
	return "", body
}
